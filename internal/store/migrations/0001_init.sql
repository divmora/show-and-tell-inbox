CREATE TABLE projects (
    id              UUID PRIMARY KEY,
    name            TEXT NOT NULL,
    ingest_key      TEXT NOT NULL UNIQUE,
    allowed_origins TEXT[] NOT NULL DEFAULT '{}',
    created_at      TIMESTAMPTZ NOT NULL
);

CREATE TABLE recordings (
    id                 UUID PRIMARY KEY,
    project_id         UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    session_id         TEXT NOT NULL,
    mode               TEXT NOT NULL DEFAULT '',
    mime_type          TEXT NOT NULL DEFAULT '',
    duration_seconds   DOUBLE PRECISION NOT NULL DEFAULT 0,
    discontinue_reason TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL,
    updated_at         TIMESTAMPTZ NOT NULL,
    UNIQUE (project_id, session_id)
);

CREATE INDEX recordings_project_created ON recordings (project_id, created_at DESC);
CREATE INDEX recordings_created ON recordings (created_at);

CREATE TABLE recording_files (
    recording_id UUID NOT NULL REFERENCES recordings (id) ON DELETE CASCADE,
    type         TEXT NOT NULL,
    storage_key  TEXT NOT NULL,
    mime_type    TEXT NOT NULL DEFAULT '',
    size_bytes   BIGINT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (recording_id, type)
);
