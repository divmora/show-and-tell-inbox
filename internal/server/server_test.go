package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/divmora/show-and-tell-inbox/internal/blob"
	"github.com/divmora/show-and-tell-inbox/internal/httpx"
	"github.com/divmora/show-and-tell-inbox/internal/ingest"
	"github.com/divmora/show-and-tell-inbox/internal/license"
	"github.com/divmora/show-and-tell-inbox/internal/license/licensetest"
	"github.com/divmora/show-and-tell-inbox/internal/store"
)

const adminToken = "test-admin-token"

type env struct {
	t     *testing.T
	srv   *Server
	http  *httptest.Server
	store *store.Memory
	blobs *blob.Local
	now   time.Time
}

func newEnv(t *testing.T, lic *license.Manager) *env {
	t.Helper()
	if lic == nil {
		lic = licensetest.NewKey(t).Manager(t) // no key: free tier
	}
	e := &env{t: t, store: store.NewMemory(), now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	e.store.SetClock(func() time.Time { return e.now })
	blobs, err := blob.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.blobs = blobs
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.srv = &Server{
		Store: e.store, Blobs: blobs, License: lic, AdminToken: adminToken, Log: log,
		Now: func() time.Time { return e.now },
		Ingest: &ingest.Handler{
			Store: e.store, Blobs: blobs, License: lic, Secret: []byte(strings.Repeat("s", 32)),
			TicketTTL: 15 * time.Minute, MaxUploadBytes: 1 << 20, Log: log,
			Now: func() time.Time { return e.now },
		},
	}
	e.http = httptest.NewServer(e.srv.Handler())
	t.Cleanup(e.http.Close)
	return e
}

func (e *env) do(method, path string, body io.Reader, headers map[string]string) (*http.Response, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.http.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (e *env) adminJSON(method, path string, v any) (*http.Response, []byte) {
	var body io.Reader
	if v != nil {
		b, _ := json.Marshal(v)
		body = bytes.NewReader(b)
	}
	return e.do(method, path, body, map[string]string{"Authorization": "Bearer " + adminToken, "Content-Type": "application/json"})
}

func (e *env) createProject(name string, origins ...string) store.Project {
	e.t.Helper()
	resp, body := e.adminJSON("POST", "/api/v1/projects", map[string]any{"name": name, "allowed_origins": origins})
	if resp.StatusCode != http.StatusCreated {
		e.t.Fatalf("create project: %d %s", resp.StatusCode, body)
	}
	var p store.Project
	if err := json.Unmarshal(body, &p); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// multipartBody builds the form the SDK's uploadEndpoint sends.
func multipartBody(t *testing.T, fields map[string]string, files map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for field, content := range files {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="`+field+`"; filename="`+field+`.webm"`)
		h.Set("Content-Type", "video/webm")
		part, err := w.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}

func mustJSON(t *testing.T, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
}

func TestHealthz(t *testing.T) {
	e := newEnv(t, nil)
	resp, body := e.do("GET", "/healthz", nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok"`) {
		t.Fatalf("healthz: %d %s", resp.StatusCode, body)
	}
}

func TestAdminAuth(t *testing.T) {
	e := newEnv(t, nil)
	if resp, _ := e.do("GET", "/api/v1/projects", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", "/api/v1/projects", nil, map[string]string{"Authorization": "Bearer wrong"}); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", resp.StatusCode)
	}
	e.srv.AdminToken = ""
	if resp, _ := e.adminJSON("GET", "/api/v1/projects", nil); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("disabled admin API: %d", resp.StatusCode)
	}
}

func TestCreateProjectValidationAndFreeLimit(t *testing.T) {
	e := newEnv(t, nil)
	for _, body := range []map[string]any{
		{"name": "", "allowed_origins": []string{"*"}},
		{"name": "x"},
		{"name": "x", "allowed_origins": []string{"app.example.com"}},
		{"name": "x", "allowed_origins": []string{"https://app.example.com/path"}},
	} {
		if resp, b := e.adminJSON("POST", "/api/v1/projects", body); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%v: %d %s", body, resp.StatusCode, b)
		}
	}
	p := e.createProject("Web", "https://App.Example.com/")
	if len(p.AllowedOrigins) != 1 || p.AllowedOrigins[0] != "https://app.example.com" || !strings.HasPrefix(p.IngestKey, "sat_") {
		t.Errorf("project = %+v", p)
	}
	// Free tier: one project.
	if resp, b := e.adminJSON("POST", "/api/v1/projects", map[string]any{"name": "Second", "allowed_origins": []string{"*"}}); resp.StatusCode != http.StatusPaymentRequired {
		t.Errorf("second project on free tier: %d %s", resp.StatusCode, b)
	}
}

func TestMultipartUploadFlow(t *testing.T) {
	e := newEnv(t, nil)
	p := e.createProject("Web", "https://app.example.com")
	path := "/api/v1/ingest/" + p.IngestKey + "/upload"

	body, ctype := multipartBody(t,
		map[string]string{"id": "sat_123_abc", "mode": "pixel", "duration": "12.5", "mimeType": "video/webm;codecs=vp9", "discontinueReason": "manual"},
		map[string]string{"recording": "RECORDING", "video": "RECORDING", "camera": "CAMERA"})
	resp, b := e.do("POST", path, body, map[string]string{"Content-Type": ctype, "Origin": "https://app.example.com"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d %s", resp.StatusCode, b)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("ACAO = %q", got)
	}
	var up struct {
		ID    string       `json:"id"`
		Files []store.File `json:"files"`
	}
	mustJSON(t, b, &up)
	if len(up.Files) != 2 {
		t.Fatalf("files = %+v, want recording + camera", up.Files)
	}

	rec, err := e.store.GetRecording(context.Background(), up.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.SessionID != "sat_123_abc" || rec.Mode != "pixel" || rec.DurationSeconds != 12.5 || rec.MimeType != "video/webm;codecs=vp9" || rec.DiscontinueReason != "manual" {
		t.Errorf("recording = %+v", rec)
	}

	// Download: attachment, sandboxed, original bytes.
	resp, b = e.adminJSON("GET", "/api/v1/recordings/"+up.ID+"/files/recording", nil)
	if resp.StatusCode != 200 || string(b) != "RECORDING" {
		t.Fatalf("download: %d %q", resp.StatusCode, b)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "recording.webm") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("CSP = %q", csp)
	}

	// Listing and delete (removes the files from storage too).
	resp, b = e.adminJSON("GET", "/api/v1/projects/"+p.ID+"/recordings", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), up.ID) {
		t.Fatalf("list: %d %s", resp.StatusCode, b)
	}
	key := rec.Files[0].Key
	if resp, _ := e.adminJSON("DELETE", "/api/v1/recordings/"+up.ID, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if _, err := e.blobs.Open(context.Background(), key); err != blob.ErrNotFound {
		t.Errorf("file still stored after delete: %v", err)
	}
}

func TestIngestRejections(t *testing.T) {
	e := newEnv(t, nil)
	p := e.createProject("Web", "https://app.example.com")
	path := "/api/v1/ingest/" + p.IngestKey + "/upload"

	// Unknown key.
	body, ctype := multipartBody(t, nil, map[string]string{"recording": "x"})
	if resp, _ := e.do("POST", "/api/v1/ingest/sat_unknown/upload", body, map[string]string{"Content-Type": ctype}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown key: %d", resp.StatusCode)
	}
	// Origin not on the project's list.
	body, ctype = multipartBody(t, nil, map[string]string{"recording": "x"})
	if resp, _ := e.do("POST", path, body, map[string]string{"Content-Type": ctype, "Origin": "https://evil.example"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("bad origin: %d", resp.StatusCode)
	}
	// No recording file.
	body, ctype = multipartBody(t, map[string]string{"id": "s"}, map[string]string{"camera": "x"})
	if resp, _ := e.do("POST", path, body, map[string]string{"Content-Type": ctype}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("no recording: %d", resp.StatusCode)
	}
	// Too large (limit is 1 MiB per file in tests).
	body, ctype = multipartBody(t, nil, map[string]string{"recording": strings.Repeat("x", 1<<20+1)})
	if resp, _ := e.do("POST", path, body, map[string]string{"Content-Type": ctype}); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %d", resp.StatusCode)
	}
	// Not multipart.
	if resp, _ := e.do("POST", path, strings.NewReader("{}"), map[string]string{"Content-Type": "application/json"}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("not multipart: %d", resp.StatusCode)
	}
}

func TestPreflight(t *testing.T) {
	e := newEnv(t, nil)
	p := e.createProject("Web", "https://app.example.com")
	resp, _ := e.do("OPTIONS", "/api/v1/ingest/"+p.IngestKey+"/presigned-url", nil, map[string]string{
		"Origin": "https://app.example.com", "Access-Control-Request-Method": "POST",
	})
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Methods") == "" {
		t.Errorf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
	resp, _ = e.do("OPTIONS", "/api/v1/ingest/"+p.IngestKey+"/upload", nil, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("preflight from a bad origin: %d", resp.StatusCode)
	}
}

func TestPresignedFlow(t *testing.T) {
	e := newEnv(t, nil)
	p := e.createProject("Web", "*")
	presign := func(ctx map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(ctx)
		resp, body := e.do("POST", "/api/v1/ingest/"+p.IngestKey+"/presigned-url", bytes.NewReader(b), map[string]string{"Content-Type": "application/json", "Origin": "https://anything.example"})
		var out map[string]any
		mustJSON(t, body, &out)
		return resp.StatusCode, out
	}

	status, target := presign(map[string]any{"id": "sat_9", "filename": "recording_9.webm", "mimeType": "video/webm;codecs=vp8", "size": 4, "duration": 3, "mode": "pixel", "fileType": "recording"})
	if status != 200 || target["method"] != "PUT" {
		t.Fatalf("presign: %d %v", status, target)
	}
	url := target["url"].(string)
	if !strings.HasPrefix(url, e.http.URL+"/api/v1/ingest/uploads/") {
		t.Fatalf("url = %s", url)
	}
	headers := target["headers"].(map[string]any)
	if headers["Content-Type"] != "video/webm" {
		t.Errorf("headers = %v", headers)
	}

	// PUT the file; a Content-Type lie does not change the stored type.
	path := strings.TrimPrefix(url, e.http.URL)
	if resp, b := e.do("PUT", path, strings.NewReader("DATA"), map[string]string{"Content-Type": "text/html"}); resp.StatusCode != 200 {
		t.Fatalf("put: %d %s", resp.StatusCode, b)
	}
	recs, _ := e.store.ListRecordings(context.Background(), p.ID, 10, 0)
	if len(recs) != 1 || len(recs[0].Files) != 1 || recs[0].Files[0].MimeType != "video/webm" || recs[0].Files[0].Size != 4 {
		t.Fatalf("stored = %+v", recs)
	}
	if !strings.HasSuffix(recs[0].Files[0].Key, "/recording.webm") {
		t.Errorf("key = %s", recs[0].Files[0].Key)
	}

	// A second file for the same session joins the same recording.
	status, target = presign(map[string]any{"id": "sat_9", "mimeType": "video/webm", "size": 3, "fileType": "camera"})
	if status != 200 {
		t.Fatalf("presign camera: %d", status)
	}
	e.do("PUT", strings.TrimPrefix(target["url"].(string), e.http.URL), strings.NewReader("CAM"), nil)
	if recs, _ := e.store.ListRecordings(context.Background(), p.ID, 10, 0); len(recs) != 1 || len(recs[0].Files) != 2 {
		t.Fatalf("camera did not join the recording: %+v", recs)
	}

	// Bad requests.
	if status, _ := presign(map[string]any{"id": "s", "fileType": "screenshot"}); status != http.StatusBadRequest {
		t.Errorf("bad fileType: %d", status)
	}
	if status, _ := presign(map[string]any{"id": "s", "size": 2 << 20}); status != http.StatusRequestEntityTooLarge {
		t.Errorf("declared size too large: %d", status)
	}
	if resp, _ := e.do("PUT", path+"x", strings.NewReader("DATA"), nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("tampered token: %d", resp.StatusCode)
	}
	if resp, _ := e.do("PUT", path, strings.NewReader(strings.Repeat("x", 1<<20+1)), nil); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized PUT: %d", resp.StatusCode)
	}
	e.now = e.now.Add(16 * time.Minute)
	if resp, b := e.do("PUT", path, strings.NewReader("DATA"), nil); resp.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "expired") {
		t.Errorf("expired token: %d %s", resp.StatusCode, b)
	}
}

func TestProjectsPastLimitStopAcceptingUploads(t *testing.T) {
	// Two projects under Enterprise, then the licence lapses to the free tier.
	lic, key := licensetest.Plan(t, "enterprise")
	e := newEnv(t, lic)
	first := e.createProject("First", "*")
	e.now = e.now.Add(time.Minute) // "oldest first" needs distinct creation times
	second := e.createProject("Second", "*")
	if err := lic.Install(key.Issue(t, "enterprise", -license.Grace-time.Hour), "env"); err != nil {
		t.Fatal(err)
	}
	if got := lic.Limits(); got != license.Free {
		t.Fatalf("limits = %+v, want free tier", got)
	}

	upload := func(p store.Project) int {
		body, ctype := multipartBody(t, map[string]string{"id": "s-" + p.ID}, map[string]string{"recording": "x"})
		resp, _ := e.do("POST", "/api/v1/ingest/"+p.IngestKey+"/upload", body, map[string]string{"Content-Type": ctype})
		return resp.StatusCode
	}
	if got := upload(first); got != http.StatusCreated {
		t.Errorf("oldest project: %d, want 201", got)
	}
	if got := upload(second); got != http.StatusPaymentRequired {
		t.Errorf("project past the limit: %d, want 402", got)
	}
	// Existing data stays readable.
	if resp, _ := e.adminJSON("GET", "/api/v1/projects/"+second.ID+"/recordings", nil); resp.StatusCode != 200 {
		t.Errorf("listing a project past the limit: %d", resp.StatusCode)
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t, nil)
	e.srv.Ingest.Limiter = httpx.NewRateLimiter(2, time.Minute)
	p := e.createProject("Web", "*")
	var last int
	for range 3 {
		resp, _ := e.do("POST", "/api/v1/ingest/"+p.IngestKey+"/presigned-url", strings.NewReader(`{"id":"s"}`), nil)
		last = resp.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("third request: %d, want 429", last)
	}
}

func TestRetention(t *testing.T) {
	e := newEnv(t, nil) // free tier: 30 days
	p := e.createProject("Web", "*")
	ctx := context.Background()

	old, _ := e.store.UpsertRecording(ctx, store.RecordingMeta{ProjectID: p.ID, SessionID: "old"})
	if _, err := e.blobs.Put(ctx, "projects/x/old.webm", strings.NewReader("x"), 10); err != nil {
		t.Fatal(err)
	}
	if err := e.store.AddFile(ctx, old.ID, store.File{Type: store.FileRecording, Key: "projects/x/old.webm", Size: 1}); err != nil {
		t.Fatal(err)
	}

	e.now = e.now.Add(20 * 24 * time.Hour)
	recent, _ := e.store.UpsertRecording(ctx, store.RecordingMeta{ProjectID: p.ID, SessionID: "recent"})

	e.now = e.now.Add(15 * 24 * time.Hour) // old is 35 days old, recent 15
	n, err := e.srv.SweepOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("SweepOnce = %d, %v", n, err)
	}
	if _, err := e.store.GetRecording(ctx, old.ID); err != store.ErrNotFound {
		t.Error("old recording survived")
	}
	if _, err := e.store.GetRecording(ctx, recent.ID); err != nil {
		t.Error("recent recording was deleted")
	}
	if _, err := e.blobs.Open(ctx, "projects/x/old.webm"); err != blob.ErrNotFound {
		t.Error("old recording's file survived")
	}

	// Configured retention shorter than the licence's wins; zero on both keeps forever.
	e.srv.RetentionDays = 7
	if got := e.srv.EffectiveRetentionDays(); got != 7 {
		t.Errorf("effective retention = %d, want 7", got)
	}
}

func TestLicenseStatusEndpoint(t *testing.T) {
	lic, _ := licensetest.Plan(t, "pro")
	e := newEnv(t, lic)
	resp, b := e.adminJSON("GET", "/api/v1/license", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("license: %d", resp.StatusCode)
	}
	var st license.Status
	mustJSON(t, b, &st)
	if st.State != license.Active || st.Plan != "pro" || st.Limits.Users != 25 || len(st.Features) != 2 {
		t.Errorf("status = %+v", st)
	}
}
