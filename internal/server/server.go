// Package server assembles the Inbox HTTP API: ingest, admin and health.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/show-and-tell-inbox/internal/blob"
	"github.com/divmora/show-and-tell-inbox/internal/httpx"
	"github.com/divmora/show-and-tell-inbox/internal/ingest"
	"github.com/divmora/show-and-tell-inbox/internal/license"
	"github.com/divmora/show-and-tell-inbox/internal/store"
	"github.com/divmora/show-and-tell-inbox/internal/version"
)

// Server is the Inbox HTTP application.
type Server struct {
	Store      store.Store
	Blobs      blob.Storage
	License    *license.Manager
	AdminToken string
	// RetentionDays from configuration; 0 means "the licence decides".
	RetentionDays int
	Ingest        *ingest.Handler
	Log           *slog.Logger
	Now           func() time.Time
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Handler returns the HTTP handler for all routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Ingest.Register(mux)

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version.Version})
	})

	mux.HandleFunc("GET /api/v1/license", s.admin(s.licenseStatus))
	mux.HandleFunc("GET /api/v1/projects", s.admin(s.listProjects))
	mux.HandleFunc("POST /api/v1/projects", s.admin(s.createProject))
	mux.HandleFunc("GET /api/v1/projects/{id}/recordings", s.admin(s.listRecordings))
	mux.HandleFunc("GET /api/v1/recordings/{id}", s.admin(s.getRecording))
	mux.HandleFunc("DELETE /api/v1/recordings/{id}", s.admin(s.deleteRecording))
	mux.HandleFunc("GET /api/v1/recordings/{id}/files/{type}", s.admin(s.downloadFile))

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// admin guards a handler with the bearer admin token.
func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.AdminToken == "" {
			httpx.Error(w, http.StatusServiceUnavailable, "admin API disabled: set INBOX_ADMIN_TOKEN")
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.AdminToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="show-and-tell-inbox"`)
			httpx.Error(w, http.StatusUnauthorized, "missing or invalid admin token")
			return
		}
		next(w, r)
	}
}

func (s *Server) fail(w http.ResponseWriter, what string, err error) {
	s.Log.Error("admin: "+what, "err", err)
	httpx.Error(w, http.StatusInternalServerError, "internal error")
}

func (s *Server) licenseStatus(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, s.License.Status())
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.Store.ListProjects(r.Context())
	if err != nil {
		s.fail(w, "list projects", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"projects": projects})
}

type createProjectRequest struct {
	Name           string   `json:"name"`
	AllowedOrigins []string `json:"allowed_origins"`
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var req createProjectRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "expected JSON {\"name\": ..., \"allowed_origins\": [...]}")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		httpx.Error(w, http.StatusBadRequest, "name is required (at most 100 characters)")
		return
	}
	origins, err := normalizeOrigins(req.AllowedOrigins)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err.Error())
		return
	}

	limit := s.License.Limits().Projects
	if limit > 0 {
		projects, err := s.Store.ListProjects(r.Context())
		if err != nil {
			s.fail(w, "count projects", err)
			return
		}
		if len(projects) >= limit {
			httpx.Error(w, http.StatusPaymentRequired, fmt.Sprintf("the current plan allows %d project(s); see https://show-and-tell.divmora.com/pricing.html", limit))
			return
		}
	}

	key, err := store.NewIngestKey()
	if err != nil {
		s.fail(w, "generate ingest key", err)
		return
	}
	p, err := s.Store.CreateProject(r.Context(), store.Project{Name: req.Name, IngestKey: key, AllowedOrigins: origins})
	if err != nil {
		s.fail(w, "create project", err)
		return
	}
	httpx.JSON(w, http.StatusCreated, p)
}

// normalizeOrigins validates browser origins ("https://app.example.com") or "*".
func normalizeOrigins(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, errors.New(`allowed_origins is required: list the sites that embed the SDK, e.g. ["https://app.example.com"], or ["*"] for any`)
	}
	out := make([]string, 0, len(in))
	for _, o := range in {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if o == "*" {
			out = append(out, o)
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" {
			return nil, fmt.Errorf("allowed origin %q must look like https://app.example.com", o)
		}
		out = append(out, u.Scheme+"://"+strings.ToLower(u.Host))
	}
	return out, nil
}

func (s *Server) listRecordings(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Store.GetProject(r.Context(), r.PathValue("id")); errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "project not found")
		return
	} else if err != nil {
		s.fail(w, "get project", err)
		return
	}
	limit := clamp(atoiOr(r.URL.Query().Get("limit"), 50), 1, 200)
	offset := max(atoiOr(r.URL.Query().Get("offset"), 0), 0)
	recs, err := s.Store.ListRecordings(r.Context(), r.PathValue("id"), limit, offset)
	if err != nil {
		s.fail(w, "list recordings", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"recordings": recs, "limit": limit, "offset": offset})
}

func (s *Server) getRecording(w http.ResponseWriter, r *http.Request) {
	rec, err := s.Store.GetRecording(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "recording not found")
		return
	}
	if err != nil {
		s.fail(w, "get recording", err)
		return
	}
	httpx.JSON(w, http.StatusOK, rec)
}

func (s *Server) deleteRecording(w http.ResponseWriter, r *http.Request) {
	rec, err := s.Store.DeleteRecording(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "recording not found")
		return
	}
	if err != nil {
		s.fail(w, "delete recording", err)
		return
	}
	s.deleteFiles(r.Context(), rec)
	w.WriteHeader(http.StatusNoContent)
}

// downloadFile serves a stored file as a download. Files are never rendered
// inline: DOM replays are HTML written by the recorded page.
func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	rec, err := s.Store.GetRecording(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "recording not found")
		return
	}
	if err != nil {
		s.fail(w, "get recording", err)
		return
	}
	var file *store.File
	for i := range rec.Files {
		if rec.Files[i].Type == r.PathValue("type") {
			file = &rec.Files[i]
		}
	}
	if file == nil {
		httpx.Error(w, http.StatusNotFound, "file not found")
		return
	}
	f, err := s.Blobs.Open(r.Context(), file.Key)
	if errors.Is(err, blob.ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "file missing from storage")
		return
	}
	if err != nil {
		s.fail(w, "open file", err)
		return
	}
	defer func() { _ = f.Close() }()

	name := file.Type + fileExt(file.Key)
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, name, file.CreatedAt, f)
}

func fileExt(key string) string {
	if i := strings.LastIndexByte(key, '.'); i > strings.LastIndexByte(key, '/') {
		return key[i:]
	}
	return ""
}

func (s *Server) deleteFiles(ctx context.Context, rec store.Recording) {
	for _, f := range rec.Files {
		if err := s.Blobs.Delete(ctx, f.Key); err != nil {
			s.Log.Warn("delete file", "recording", rec.ID, "key", f.Key, "err", err)
		}
	}
}

// EffectiveRetentionDays returns the retention in force: the shorter of the configured
// value and the licence's limit. Zero means keep forever.
func (s *Server) EffectiveRetentionDays() int {
	lic := s.License.Limits().RetentionDays
	switch {
	case s.RetentionDays > 0 && lic > 0:
		return min(s.RetentionDays, lic)
	case s.RetentionDays > 0:
		return s.RetentionDays
	default:
		return lic
	}
}

// SweepOnce deletes recordings past retention and returns how many it removed.
func (s *Server) SweepOnce(ctx context.Context) (int, error) {
	days := s.EffectiveRetentionDays()
	if days <= 0 {
		return 0, nil
	}
	cutoff := s.now().Add(-time.Duration(days) * 24 * time.Hour)
	deleted := 0
	for {
		batch, err := s.Store.ListRecordingsBefore(ctx, cutoff, 100)
		if err != nil {
			return deleted, err
		}
		if len(batch) == 0 {
			return deleted, nil
		}
		for _, rec := range batch {
			gone, err := s.Store.DeleteRecording(ctx, rec.ID)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return deleted, err
			}
			s.deleteFiles(ctx, gone)
			deleted++
		}
	}
}

// RunRetention sweeps every interval until ctx is done.
func (s *Server) RunRetention(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := s.SweepOnce(ctx); err != nil {
			s.Log.Error("retention sweep", "err", err)
		} else if n > 0 {
			s.Log.Info("retention sweep", "deleted", n, "retention_days", s.EffectiveRetentionDays())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func atoiOr(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

func clamp(n, lo, hi int) int { return max(lo, min(n, hi)) }
