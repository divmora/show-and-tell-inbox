package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// stores returns the implementations under test: always the in-memory store,
// plus PostgreSQL when INBOX_TEST_DATABASE_URL is set (see `make test-db`).
func stores(t *testing.T) map[string]func(t *testing.T) (Store, func(time.Time)) {
	out := map[string]func(t *testing.T) (Store, func(time.Time)){
		"memory": func(t *testing.T) (Store, func(time.Time)) {
			m := NewMemory()
			return m, func(ts time.Time) { m.SetClock(func() time.Time { return ts }) }
		},
	}
	if url := os.Getenv("INBOX_TEST_DATABASE_URL"); url != "" {
		out["postgres"] = func(t *testing.T) (Store, func(time.Time)) {
			ctx := context.Background()
			p, err := OpenPostgres(ctx, url)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.pool.Exec(ctx, `TRUNCATE projects CASCADE`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			return p, func(ts time.Time) { p.now = func() time.Time { return ts } }
		}
	}
	return out
}

func TestStoreContract(t *testing.T) {
	for name, open := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, setClock := open(t)
			base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			setClock(base)

			// Projects
			key, err := NewIngestKey()
			if err != nil {
				t.Fatal(err)
			}
			p1, err := s.CreateProject(ctx, Project{Name: "Web app", IngestKey: key, AllowedOrigins: []string{"https://app.example.com"}})
			if err != nil {
				t.Fatal(err)
			}
			setClock(base.Add(time.Minute))
			key2, _ := NewIngestKey()
			p2, err := s.CreateProject(ctx, Project{Name: "Admin", IngestKey: key2})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.GetProjectByIngestKey(ctx, key); err != nil || got.ID != p1.ID || len(got.AllowedOrigins) != 1 {
				t.Fatalf("GetProjectByIngestKey = %+v, %v", got, err)
			}
			if _, err := s.GetProject(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
				t.Errorf("GetProject(bad id) = %v", err)
			}
			if _, err := s.GetProjectByIngestKey(ctx, "sat_missing"); !errors.Is(err, ErrNotFound) {
				t.Errorf("GetProjectByIngestKey(missing) = %v", err)
			}
			list, err := s.ListProjects(ctx)
			if err != nil || len(list) != 2 || list[0].ID != p1.ID || list[1].ID != p2.ID {
				t.Fatalf("ListProjects = %+v, %v (want oldest first)", list, err)
			}

			// Recordings: upsert merges metadata by session.
			setClock(base.Add(2 * time.Minute))
			r, err := s.UpsertRecording(ctx, RecordingMeta{ProjectID: p1.ID, SessionID: "sat_1", Mode: "pixel"})
			if err != nil {
				t.Fatal(err)
			}
			r2, err := s.UpsertRecording(ctx, RecordingMeta{ProjectID: p1.ID, SessionID: "sat_1", MimeType: "video/webm", DurationSeconds: 12.5})
			if err != nil {
				t.Fatal(err)
			}
			if r2.ID != r.ID || r2.Mode != "pixel" || r2.MimeType != "video/webm" || r2.DurationSeconds != 12.5 {
				t.Fatalf("upsert did not merge: %+v", r2)
			}
			if _, err := s.UpsertRecording(ctx, RecordingMeta{ProjectID: "00000000-0000-0000-0000-000000000000", SessionID: "x"}); !errors.Is(err, ErrNotFound) {
				t.Errorf("upsert into a missing project = %v", err)
			}

			// Files replace by type.
			if err := s.AddFile(ctx, r.ID, File{Type: FileRecording, Key: "k1", MimeType: "video/webm", Size: 10}); err != nil {
				t.Fatal(err)
			}
			if err := s.AddFile(ctx, r.ID, File{Type: FileRecording, Key: "k2", MimeType: "video/webm", Size: 20}); err != nil {
				t.Fatal(err)
			}
			if err := s.AddFile(ctx, r.ID, File{Type: FileCamera, Key: "k3", MimeType: "video/webm", Size: 5}); err != nil {
				t.Fatal(err)
			}
			if err := s.AddFile(ctx, "00000000-0000-0000-0000-000000000000", File{Type: FileCamera, Key: "k"}); !errors.Is(err, ErrNotFound) {
				t.Errorf("AddFile to a missing recording = %v", err)
			}
			got, err := s.GetRecording(ctx, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Files) != 2 {
				t.Fatalf("files = %+v, want recording + camera", got.Files)
			}
			for _, f := range got.Files {
				if f.Type == FileRecording && (f.Key != "k2" || f.Size != 20) {
					t.Errorf("recording file not replaced: %+v", f)
				}
			}

			// Listing and retention.
			setClock(base.Add(3 * time.Hour))
			newer, err := s.UpsertRecording(ctx, RecordingMeta{ProjectID: p1.ID, SessionID: "sat_2"})
			if err != nil {
				t.Fatal(err)
			}
			recs, err := s.ListRecordings(ctx, p1.ID, 10, 0)
			if err != nil || len(recs) != 2 || recs[0].ID != newer.ID {
				t.Fatalf("ListRecordings = %+v, %v (want newest first)", recs, err)
			}
			if recs, _ := s.ListRecordings(ctx, p1.ID, 1, 1); len(recs) != 1 || recs[0].ID != r.ID {
				t.Errorf("paging = %+v", recs)
			}
			old, err := s.ListRecordingsBefore(ctx, base.Add(time.Hour), 10)
			if err != nil || len(old) != 1 || old[0].ID != r.ID {
				t.Fatalf("ListRecordingsBefore = %+v, %v", old, err)
			}

			deleted, err := s.DeleteRecording(ctx, r.ID)
			if err != nil || len(deleted.Files) != 2 {
				t.Fatalf("DeleteRecording = %+v, %v (want its files back)", deleted, err)
			}
			if _, err := s.GetRecording(ctx, r.ID); !errors.Is(err, ErrNotFound) {
				t.Errorf("GetRecording after delete = %v", err)
			}
			if _, err := s.DeleteRecording(ctx, r.ID); !errors.Is(err, ErrNotFound) {
				t.Errorf("second delete = %v", err)
			}
		})
	}
}

func TestNewIngestKey(t *testing.T) {
	a, _ := NewIngestKey()
	b, _ := NewIngestKey()
	if a == b || len(a) != len("sat_")+32 {
		t.Errorf("keys %q, %q", a, b)
	}
}
