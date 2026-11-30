package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Postgres is the PostgreSQL Store.
type Postgres struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// OpenPostgres connects to url and applies pending migrations.
func OpenPostgres(ctx context.Context, url string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	p := &Postgres{pool: pool, now: time.Now}
	if err := p.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return p, nil
}

// migrate applies embedded migrations in order, once each, under an advisory
// lock so several Inbox instances can start together.
func (p *Postgres) migrate(ctx context.Context) error {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	const lockID = 0x5a7_1b0c // arbitrary, stable
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, lockID); err != nil {
		return fmt.Errorf("store: migration lock: %w", err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockID) //nolint:errcheck

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}

	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		base := strings.TrimPrefix(name, "migrations/")
		version, err := strconv.Atoi(strings.SplitN(base, "_", 2)[0])
		if err != nil {
			return fmt.Errorf("store: migration %s has no numeric prefix", base)
		}
		var applied bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&applied); err != nil {
			return err
		}
		if applied {
			continue
		}
		sql, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			tx.Rollback(ctx) //nolint:errcheck
			return fmt.Errorf("store: migration %s: %w", base, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version); err != nil {
			tx.Rollback(ctx) //nolint:errcheck
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) ts() time.Time { return p.now().UTC().Truncate(time.Microsecond) }

func (p *Postgres) CreateProject(ctx context.Context, pr Project) (Project, error) {
	pr.ID = uuid.NewString()
	pr.CreatedAt = p.ts()
	if pr.AllowedOrigins == nil {
		pr.AllowedOrigins = []string{}
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO projects (id, name, ingest_key, allowed_origins, created_at) VALUES ($1, $2, $3, $4, $5)`,
		pr.ID, pr.Name, pr.IngestKey, pr.AllowedOrigins, pr.CreatedAt)
	if err != nil {
		return Project{}, fmt.Errorf("store: create project: %w", err)
	}
	return pr, nil
}

const projectCols = `id::text, name, ingest_key, allowed_origins, created_at`

func scanProject(row pgx.Row) (Project, error) {
	var pr Project
	err := row.Scan(&pr.ID, &pr.Name, &pr.IngestKey, &pr.AllowedOrigins, &pr.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	return pr, err
}

func (p *Postgres) GetProject(ctx context.Context, id string) (Project, error) {
	if uuid.Validate(id) != nil {
		return Project{}, ErrNotFound
	}
	return scanProject(p.pool.QueryRow(ctx, `SELECT `+projectCols+` FROM projects WHERE id = $1`, id))
}

func (p *Postgres) GetProjectByIngestKey(ctx context.Context, key string) (Project, error) {
	return scanProject(p.pool.QueryRow(ctx, `SELECT `+projectCols+` FROM projects WHERE ingest_key = $1`, key))
}

func (p *Postgres) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+projectCols+` FROM projects ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		pr, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, rows.Err()
}

const recordingCols = `id::text, project_id::text, session_id, mode, mime_type, duration_seconds, discontinue_reason, created_at, updated_at`

func scanRecording(row pgx.Row) (Recording, error) {
	var r Recording
	err := row.Scan(&r.ID, &r.ProjectID, &r.SessionID, &r.Mode, &r.MimeType, &r.DurationSeconds, &r.DiscontinueReason, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Recording{}, ErrNotFound
	}
	r.Files = []File{}
	return r, err
}

func (p *Postgres) UpsertRecording(ctx context.Context, m RecordingMeta) (Recording, error) {
	if uuid.Validate(m.ProjectID) != nil {
		return Recording{}, ErrNotFound
	}
	now := p.ts()
	// Empty or zero fields in m leave the stored values unchanged.
	row := p.pool.QueryRow(ctx, `
		INSERT INTO recordings (id, project_id, session_id, mode, mime_type, duration_seconds, discontinue_reason, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)
		ON CONFLICT (project_id, session_id) DO UPDATE SET
			mode               = COALESCE(NULLIF(EXCLUDED.mode, ''), recordings.mode),
			mime_type          = COALESCE(NULLIF(EXCLUDED.mime_type, ''), recordings.mime_type),
			duration_seconds   = CASE WHEN EXCLUDED.duration_seconds > 0 THEN EXCLUDED.duration_seconds ELSE recordings.duration_seconds END,
			discontinue_reason = COALESCE(NULLIF(EXCLUDED.discontinue_reason, ''), recordings.discontinue_reason),
			updated_at         = EXCLUDED.updated_at
		RETURNING `+recordingCols,
		uuid.NewString(), m.ProjectID, m.SessionID, m.Mode, m.MimeType, m.DurationSeconds, m.DiscontinueReason, now)
	r, err := scanRecording(row)
	if err != nil {
		var pgErr interface{ SQLState() string }
		if errors.As(err, &pgErr) && pgErr.SQLState() == "23503" { // foreign_key_violation
			return Recording{}, ErrNotFound
		}
		return Recording{}, err
	}
	return p.withFiles(ctx, r)
}

func (p *Postgres) AddFile(ctx context.Context, recordingID string, f File) error {
	if uuid.Validate(recordingID) != nil {
		return ErrNotFound
	}
	now := p.ts()
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO recording_files (recording_id, type, storage_key, mime_type, size_bytes, created_at)
		SELECT id, $2, $3, $4, $5, $6 FROM recordings WHERE id = $1
		ON CONFLICT (recording_id, type) DO UPDATE SET
			storage_key = EXCLUDED.storage_key, mime_type = EXCLUDED.mime_type,
			size_bytes = EXCLUDED.size_bytes, created_at = EXCLUDED.created_at`,
		recordingID, f.Type, f.Key, f.MimeType, f.Size, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	_, err = p.pool.Exec(ctx, `UPDATE recordings SET updated_at = $2 WHERE id = $1`, recordingID, now)
	return err
}

func (p *Postgres) withFiles(ctx context.Context, r Recording) (Recording, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT type, storage_key, mime_type, size_bytes, created_at FROM recording_files WHERE recording_id = $1 ORDER BY type`, r.ID)
	if err != nil {
		return Recording{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.Type, &f.Key, &f.MimeType, &f.Size, &f.CreatedAt); err != nil {
			return Recording{}, err
		}
		r.Files = append(r.Files, f)
	}
	return r, rows.Err()
}

func (p *Postgres) GetRecording(ctx context.Context, id string) (Recording, error) {
	if uuid.Validate(id) != nil {
		return Recording{}, ErrNotFound
	}
	r, err := scanRecording(p.pool.QueryRow(ctx, `SELECT `+recordingCols+` FROM recordings WHERE id = $1`, id))
	if err != nil {
		return Recording{}, err
	}
	return p.withFiles(ctx, r)
}

func (p *Postgres) listRecordings(ctx context.Context, sql string, args ...any) ([]Recording, error) {
	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	var list []Recording
	for rows.Next() {
		r, err := scanRecording(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Recording, 0, len(list))
	for _, r := range list {
		r, err := p.withFiles(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (p *Postgres) ListRecordings(ctx context.Context, projectID string, limit, offset int) ([]Recording, error) {
	if uuid.Validate(projectID) != nil {
		return []Recording{}, nil
	}
	if limit <= 0 {
		limit = 100
	}
	return p.listRecordings(ctx,
		`SELECT `+recordingCols+` FROM recordings WHERE project_id = $1 ORDER BY created_at DESC, id LIMIT $2 OFFSET $3`,
		projectID, limit, max(offset, 0))
}

func (p *Postgres) ListRecordingsBefore(ctx context.Context, t time.Time, limit int) ([]Recording, error) {
	if limit <= 0 {
		limit = 100
	}
	return p.listRecordings(ctx,
		`SELECT `+recordingCols+` FROM recordings WHERE created_at < $1 ORDER BY created_at, id LIMIT $2`, t, limit)
}

func (p *Postgres) DeleteRecording(ctx context.Context, id string) (Recording, error) {
	r, err := p.GetRecording(ctx, id)
	if err != nil {
		return Recording{}, err
	}
	if _, err := p.pool.Exec(ctx, `DELETE FROM recordings WHERE id = $1`, id); err != nil {
		return Recording{}, err
	}
	return r, nil
}

func (p *Postgres) Close() { p.pool.Close() }
