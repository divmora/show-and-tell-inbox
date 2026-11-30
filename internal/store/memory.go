package store

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Memory is an in-memory Store for development and tests. Metadata is lost on restart.
type Memory struct {
	mu         sync.Mutex
	now        func() time.Time
	projects   map[string]Project
	recordings map[string]Recording
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{now: time.Now, projects: map[string]Project{}, recordings: map[string]Recording{}}
}

// SetClock replaces the clock (tests).
func (m *Memory) SetClock(now func() time.Time) { m.now = now }

func (m *Memory) CreateProject(_ context.Context, p Project) (Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p.ID = uuid.NewString()
	p.CreatedAt = m.now().UTC()
	p.AllowedOrigins = slices.Clone(p.AllowedOrigins)
	m.projects[p.ID] = p
	return p, nil
}

func (m *Memory) GetProject(_ context.Context, id string) (Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[id]
	if !ok {
		return Project{}, ErrNotFound
	}
	return p, nil
}

func (m *Memory) GetProjectByIngestKey(_ context.Context, key string) (Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.projects {
		if p.IngestKey == key {
			return p, nil
		}
	}
	return Project{}, ErrNotFound
}

func (m *Memory) ListProjects(_ context.Context) ([]Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Project, 0, len(m.projects))
	for _, p := range m.projects {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *Memory) UpsertRecording(_ context.Context, meta RecordingMeta) (Recording, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.projects[meta.ProjectID]; !ok {
		return Recording{}, ErrNotFound
	}
	now := m.now().UTC()
	for id, r := range m.recordings {
		if r.ProjectID == meta.ProjectID && r.SessionID == meta.SessionID {
			mergeMeta(&r, meta)
			r.UpdatedAt = now
			m.recordings[id] = r
			return clone(r), nil
		}
	}
	r := Recording{ID: uuid.NewString(), ProjectID: meta.ProjectID, SessionID: meta.SessionID, CreatedAt: now, UpdatedAt: now, Files: []File{}}
	mergeMeta(&r, meta)
	m.recordings[r.ID] = r
	return clone(r), nil
}

func (m *Memory) AddFile(_ context.Context, recordingID string, f File) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recordings[recordingID]
	if !ok {
		return ErrNotFound
	}
	f.CreatedAt = m.now().UTC()
	files := slices.DeleteFunc(slices.Clone(r.Files), func(x File) bool { return x.Type == f.Type })
	r.Files = append(files, f)
	r.UpdatedAt = f.CreatedAt
	m.recordings[recordingID] = r
	return nil
}

func (m *Memory) GetRecording(_ context.Context, id string) (Recording, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recordings[id]
	if !ok {
		return Recording{}, ErrNotFound
	}
	return clone(r), nil
}

func (m *Memory) ListRecordings(_ context.Context, projectID string, limit, offset int) ([]Recording, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Recording
	for _, r := range m.recordings {
		if r.ProjectID == projectID {
			all = append(all, clone(r))
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	return page(all, limit, offset), nil
}

func (m *Memory) ListRecordingsBefore(_ context.Context, t time.Time, limit int) ([]Recording, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []Recording
	for _, r := range m.recordings {
		if r.CreatedAt.Before(t) {
			all = append(all, clone(r))
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.Before(all[j].CreatedAt) })
	return page(all, limit, 0), nil
}

func (m *Memory) DeleteRecording(_ context.Context, id string) (Recording, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.recordings[id]
	if !ok {
		return Recording{}, ErrNotFound
	}
	delete(m.recordings, id)
	return r, nil
}

func (m *Memory) Close() {}

func clone(r Recording) Recording {
	r.Files = slices.Clone(r.Files)
	if r.Files == nil {
		r.Files = []File{}
	}
	return r
}

func page[T any](all []T, limit, offset int) []T {
	if offset >= len(all) {
		return []T{}
	}
	all = all[offset:]
	if limit > 0 && limit < len(all) {
		all = all[:limit]
	}
	return all
}
