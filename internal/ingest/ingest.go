// Package ingest receives recordings from the ShowAndTell SDK.
//
// It speaks both upload contracts the SDK already has, so an SDK can point at
// the Inbox with no code change:
//
//   - multipart: uploadEndpoint = <inbox>/api/v1/ingest/<ingest key>/upload
//   - presigned: getPresignedUrl POSTs its upload context to
//     <inbox>/api/v1/ingest/<ingest key>/presigned-url and PUTs the file to the
//     returned URL.
package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/divmora/show-and-tell-inbox/internal/blob"
	"github.com/divmora/show-and-tell-inbox/internal/httpx"
	"github.com/divmora/show-and-tell-inbox/internal/license"
	"github.com/divmora/show-and-tell-inbox/internal/store"
)

// Handler serves the ingest API.
type Handler struct {
	Store          store.Store
	Blobs          blob.Storage
	License        *license.Manager
	Secret         []byte
	TicketTTL      time.Duration
	MaxUploadBytes int64
	// PublicURL is the external base URL; empty derives it from the request.
	PublicURL string
	Limiter   *httpx.RateLimiter
	Log       *slog.Logger
	Now       func() time.Time
}

// Register adds the ingest routes to mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/ingest/{key}/upload", h.withProject(h.multipartUpload))
	mux.HandleFunc("POST /api/v1/ingest/{key}/presigned-url", h.withProject(h.presign))
	mux.HandleFunc("OPTIONS /api/v1/ingest/{key}/{action}", h.withProject(func(http.ResponseWriter, *http.Request, store.Project) {}))
	mux.HandleFunc("PUT /api/v1/ingest/uploads/{token}", h.withTicket(h.put))
	mux.HandleFunc("OPTIONS /api/v1/ingest/uploads/{token}", h.withTicket(func(http.ResponseWriter, *http.Request, store.Project, Ticket) {}))
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// ---------------------------------------------------------------------------
// Access checks: rate limit, project lookup, plan limits, CORS.
// ---------------------------------------------------------------------------

func (h *Handler) rateLimited(w http.ResponseWriter, r *http.Request) bool {
	if h.Limiter != nil && !h.Limiter.Allow(httpx.ClientIP(r)) {
		w.Header().Set("Retry-After", strconv.Itoa(int(h.Limiter.Window.Seconds())))
		httpx.Error(w, http.StatusTooManyRequests, "too many requests")
		return true
	}
	return false
}

// withinLimits reports whether p is one of the projects the plan allows
// uploads to: the oldest N projects, where N is the plan's project limit.
// Projects past the limit (e.g. after a licence lapses) stay readable but stop
// accepting new recordings.
func (h *Handler) withinLimits(ctx context.Context, p store.Project) (bool, error) {
	limit := h.License.Limits().Projects
	if limit <= 0 {
		return true, nil
	}
	projects, err := h.Store.ListProjects(ctx)
	if err != nil {
		return false, err
	}
	for i, x := range projects {
		if i >= limit {
			break
		}
		if x.ID == p.ID {
			return true, nil
		}
	}
	return false, nil
}

// cors answers for the request's Origin. It returns false (and has written a
// 403) when the browser origin is not allowed for the project. Requests
// without an Origin header (servers, curl) are not browser requests and pass.
func cors(w http.ResponseWriter, r *http.Request, p store.Project) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if !slices.Contains(p.AllowedOrigins, "*") && !slices.Contains(p.AllowedOrigins, origin) {
		httpx.Error(w, http.StatusForbidden, "origin not allowed for this project")
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Add("Vary", "Origin")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "POST, PUT, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
	}
	return true
}

func (h *Handler) withProject(next func(http.ResponseWriter, *http.Request, store.Project)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.rateLimited(w, r) {
			return
		}
		p, err := h.Store.GetProjectByIngestKey(r.Context(), r.PathValue("key"))
		if errors.Is(err, store.ErrNotFound) {
			httpx.Error(w, http.StatusNotFound, "unknown ingest key")
			return
		}
		if err != nil {
			h.fail(w, "look up project", err)
			return
		}
		if !cors(w, r, p) || r.Method == http.MethodOptions {
			return
		}
		ok, err := h.withinLimits(r.Context(), p)
		if err != nil {
			h.fail(w, "check plan limits", err)
			return
		}
		if !ok {
			httpx.Error(w, http.StatusPaymentRequired, "this project is over the plan's project limit; upgrade the licence or remove projects")
			return
		}
		next(w, r, p)
	}
}

func (h *Handler) withTicket(next func(http.ResponseWriter, *http.Request, store.Project, Ticket)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.rateLimited(w, r) {
			return
		}
		t, err := verifyTicket(h.Secret, r.PathValue("token"), h.now())
		if err != nil {
			httpx.Error(w, http.StatusForbidden, err.Error())
			return
		}
		p, err := h.Store.GetProject(r.Context(), t.ProjectID)
		if errors.Is(err, store.ErrNotFound) {
			httpx.Error(w, http.StatusNotFound, "project no longer exists")
			return
		}
		if err != nil {
			h.fail(w, "look up project", err)
			return
		}
		if !cors(w, r, p) || r.Method == http.MethodOptions {
			return
		}
		next(w, r, p, t)
	}
}

func (h *Handler) fail(w http.ResponseWriter, what string, err error) {
	h.Log.Error("ingest: "+what, "err", err)
	httpx.Error(w, http.StatusInternalServerError, "internal error")
}

// ---------------------------------------------------------------------------
// Multipart upload (SDK `uploadEndpoint`)
// ---------------------------------------------------------------------------

// multipartFields maps form field names to file types. The SDK sends the
// recording as both "recording" and "video"; "recording" wins.
var multipartFields = []struct{ field, fileType string }{
	{"recording", store.FileRecording},
	{"video", store.FileRecording},
	{"camera", store.FileCamera},
	{"diagnostics", store.FileDiagnostics},
}

type uploadResponse struct {
	Success   bool         `json:"success"`
	ID        string       `json:"id"`
	SessionID string       `json:"session_id"`
	Files     []store.File `json:"files"`
}

func (h *Handler) multipartUpload(w http.ResponseWriter, r *http.Request, p store.Project) {
	// Up to three files plus small fields.
	r.Body = http.MaxBytesReader(w, r.Body, 3*h.MaxUploadBytes+(1<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "upload too large")
			return
		}
		httpx.Error(w, http.StatusBadRequest, "expected a multipart/form-data body")
		return
	}
	defer r.MultipartForm.RemoveAll() //nolint:errcheck

	files := map[string]*multipart.FileHeader{}
	for _, f := range multipartFields {
		if _, done := files[f.fileType]; done {
			continue
		}
		if fh := r.MultipartForm.File[f.field]; len(fh) > 0 {
			files[f.fileType] = fh[0]
		}
	}
	if files[store.FileRecording] == nil {
		httpx.Error(w, http.StatusBadRequest, "no recording file (form field \"recording\")")
		return
	}
	for _, fh := range files {
		if fh.Size > h.MaxUploadBytes {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "file too large")
			return
		}
	}

	duration, _ := strconv.ParseFloat(r.FormValue("duration"), 64)
	rec, err := h.Store.UpsertRecording(r.Context(), store.RecordingMeta{
		ProjectID:         p.ID,
		SessionID:         sessionID(r.FormValue("id")),
		Mode:              limitString(r.FormValue("mode"), 32),
		MimeType:          limitString(r.FormValue("mimeType"), 128),
		DurationSeconds:   duration,
		DiscontinueReason: limitString(r.FormValue("discontinueReason"), 64),
	})
	if err != nil {
		h.fail(w, "save recording", err)
		return
	}

	for fileType, fh := range files {
		contentType := fh.Header.Get("Content-Type")
		if fileType == store.FileRecording && rec.MimeType != "" {
			contentType = rec.MimeType
		}
		if err := h.storeMultipartFile(r.Context(), rec, fileType, contentType, fh); err != nil {
			if errors.Is(err, blob.ErrTooLarge) {
				httpx.Error(w, http.StatusRequestEntityTooLarge, "file too large")
				return
			}
			h.fail(w, "store file", err)
			return
		}
	}

	rec, err = h.Store.GetRecording(r.Context(), rec.ID)
	if err != nil {
		h.fail(w, "reload recording", err)
		return
	}
	httpx.JSON(w, http.StatusCreated, uploadResponse{Success: true, ID: rec.ID, SessionID: rec.SessionID, Files: rec.Files})
}

func (h *Handler) storeMultipartFile(ctx context.Context, rec store.Recording, fileType, contentType string, fh *multipart.FileHeader) error {
	f, err := fh.Open()
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	mediaType, ext := normalizeType(contentType)
	return h.save(ctx, rec, fileType, mediaType, ext, f)
}

// save writes r as the recording's file of fileType and records it.
func (h *Handler) save(ctx context.Context, rec store.Recording, fileType, mediaType, ext string, r io.Reader) error {
	key := fmt.Sprintf("projects/%s/%s/%s%s", rec.ProjectID, rec.ID, fileType, ext)
	n, err := h.Blobs.Put(ctx, key, r, h.MaxUploadBytes)
	if err != nil {
		return err
	}
	return h.Store.AddFile(ctx, rec.ID, store.File{Type: fileType, Key: key, MimeType: mediaType, Size: n})
}

// ---------------------------------------------------------------------------
// Presigned upload (SDK `upload.getPresignedUrl`)
// ---------------------------------------------------------------------------

// presignRequest mirrors the SDK's PresignedUploadContext.
type presignRequest struct {
	ID       string  `json:"id"`
	Filename string  `json:"filename"`
	MimeType string  `json:"mimeType"`
	Size     int64   `json:"size"`
	Duration float64 `json:"duration"`
	Mode     string  `json:"mode"`
	FileType string  `json:"fileType"`
}

// presignResponse mirrors the SDK's PresignedUrlTarget.
type presignResponse struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
}

func (h *Handler) presign(w http.ResponseWriter, r *http.Request, p store.Project) {
	var req presignRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		httpx.Error(w, http.StatusBadRequest, "expected a JSON upload context")
		return
	}
	if req.FileType == "" {
		req.FileType = store.FileRecording
	}
	if !store.ValidFileType(req.FileType) {
		httpx.Error(w, http.StatusBadRequest, "fileType must be recording, camera or diagnostics")
		return
	}
	if req.Size > h.MaxUploadBytes {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "file too large")
		return
	}

	mediaType, ext := normalizeType(req.MimeType)
	meta := store.RecordingMeta{
		ProjectID:       p.ID,
		SessionID:       sessionID(req.ID),
		Mode:            limitString(req.Mode, 32),
		DurationSeconds: req.Duration,
	}
	if req.FileType == store.FileRecording {
		meta.MimeType = mediaType
	}
	rec, err := h.Store.UpsertRecording(r.Context(), meta)
	if err != nil {
		h.fail(w, "save recording", err)
		return
	}

	token, err := signTicket(h.Secret, Ticket{
		ProjectID: p.ID, RecordingID: rec.ID, FileType: req.FileType,
		MimeType: mediaType, Ext: ext, Expires: h.now().Add(h.TicketTTL).Unix(),
	})
	if err != nil {
		h.fail(w, "sign ticket", err)
		return
	}
	httpx.JSON(w, http.StatusOK, presignResponse{
		URL:     h.baseURL(r) + "/api/v1/ingest/uploads/" + token,
		Method:  http.MethodPut,
		Headers: map[string]string{"Content-Type": mediaType},
	})
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request, p store.Project, t Ticket) {
	rec, err := h.Store.GetRecording(r.Context(), t.RecordingID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && rec.ProjectID != p.ID) {
		httpx.Error(w, http.StatusNotFound, "recording no longer exists")
		return
	}
	if err != nil {
		h.fail(w, "look up recording", err)
		return
	}
	if r.ContentLength > h.MaxUploadBytes {
		httpx.Error(w, http.StatusRequestEntityTooLarge, "file too large")
		return
	}
	// The ticket fixes the stored type and extension; the request's own
	// Content-Type is not trusted.
	if err := h.save(r.Context(), rec, t.FileType, t.MimeType, t.Ext, r.Body); err != nil {
		if errors.Is(err, blob.ErrTooLarge) {
			httpx.Error(w, http.StatusRequestEntityTooLarge, "file too large")
			return
		}
		h.fail(w, "store file", err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"success": true, "id": rec.ID, "file_type": t.FileType})
}

// baseURL is the configured public URL, or one derived from the request.
func (h *Handler) baseURL(r *http.Request) string {
	if h.PublicURL != "" {
		return h.PublicURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// sessionID keeps the SDK's session id when it is sensible, else makes one.
func sessionID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 {
		return "session_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return id
}

func limitString(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n]
	}
	return s
}
