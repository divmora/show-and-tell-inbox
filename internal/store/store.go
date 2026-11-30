// Package store keeps project and recording metadata.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// ErrNotFound is returned when a record does not exist.
var ErrNotFound = errors.New("store: not found")

// File types the SDK uploads.
const (
	FileRecording   = "recording"
	FileCamera      = "camera"
	FileDiagnostics = "diagnostics"
)

// ValidFileType reports whether t is a file type the Inbox accepts.
func ValidFileType(t string) bool {
	return t == FileRecording || t == FileCamera || t == FileDiagnostics
}

// Project groups recordings from one application. Its ingest key is public:
// it identifies the project to the SDK and is paired with allowed origins.
type Project struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	IngestKey      string    `json:"ingest_key"`
	AllowedOrigins []string  `json:"allowed_origins"`
	CreatedAt      time.Time `json:"created_at"`
}

// Recording is one recording session uploaded by the SDK.
type Recording struct {
	ID                string    `json:"id"`
	ProjectID         string    `json:"project_id"`
	SessionID         string    `json:"session_id"`
	Mode              string    `json:"mode,omitempty"`
	MimeType          string    `json:"mime_type,omitempty"`
	DurationSeconds   float64   `json:"duration_seconds"`
	DiscontinueReason string    `json:"discontinue_reason,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	Files             []File    `json:"files"`
}

// File is one stored file of a recording.
type File struct {
	Type      string    `json:"type"`
	Key       string    `json:"-"`
	MimeType  string    `json:"mime_type"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// RecordingMeta is what an upload says about its recording.
type RecordingMeta struct {
	ProjectID         string
	SessionID         string
	Mode              string
	MimeType          string
	DurationSeconds   float64
	DiscontinueReason string
}

// Store is the metadata store.
type Store interface {
	CreateProject(ctx context.Context, p Project) (Project, error)
	GetProject(ctx context.Context, id string) (Project, error)
	GetProjectByIngestKey(ctx context.Context, key string) (Project, error)
	// ListProjects returns all projects, oldest first.
	ListProjects(ctx context.Context) ([]Project, error)

	// UpsertRecording finds the recording for (ProjectID, SessionID), creating
	// it if needed, and fills in any metadata fields set in m.
	UpsertRecording(ctx context.Context, m RecordingMeta) (Recording, error)
	// AddFile stores f on the recording, replacing a file of the same type.
	AddFile(ctx context.Context, recordingID string, f File) error
	GetRecording(ctx context.Context, id string) (Recording, error)
	// ListRecordings returns a project's recordings, newest first.
	ListRecordings(ctx context.Context, projectID string, limit, offset int) ([]Recording, error)
	// ListRecordingsBefore returns up to limit recordings created before t, oldest first.
	ListRecordingsBefore(ctx context.Context, t time.Time, limit int) ([]Recording, error)
	// DeleteRecording removes a recording and returns it, so its files can be deleted.
	DeleteRecording(ctx context.Context, id string) (Recording, error)

	Close()
}

// NewIngestKey returns a random public ingest key.
func NewIngestKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "sat_" + hex.EncodeToString(b), nil
}

func mergeMeta(r *Recording, m RecordingMeta) {
	if m.Mode != "" {
		r.Mode = m.Mode
	}
	if m.MimeType != "" {
		r.MimeType = m.MimeType
	}
	if m.DurationSeconds > 0 {
		r.DurationSeconds = m.DurationSeconds
	}
	if m.DiscontinueReason != "" {
		r.DiscontinueReason = m.DiscontinueReason
	}
}
