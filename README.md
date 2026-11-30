# ShowAndTell Inbox

Self-hosted backend for [ShowAndTell](https://github.com/divmora/show-and-tell) recordings. The ShowAndTell SDK records screens, tabs and DOM sessions in the browser; the Inbox receives those recordings, stores them **on your own infrastructure**, and serves them back to your team.

> **Status: early development.** This first release covers ingest, storage, retention and the admin API. The dashboard (replay, share links, comments) and connectors come next; see [ROADMAP.md](ROADMAP.md).

## Why self-hosted

Recordings of your product often show customer data. The Inbox runs as one Go binary with PostgreSQL and local disk, so recordings never leave your network. DIVMORA never hosts or processes them.

## Quick start (Docker Compose)

```bash
cat > .env <<'ENV'
INBOX_ADMIN_TOKEN=change-me-admin-token
INBOX_SECRET=change-me-to-32-or-more-random-characters
ENV
docker compose up -d
```

Create a project. The response contains its public **ingest key**:

```bash
curl -s -X POST http://localhost:8080/api/v1/projects \
  -H "Authorization: Bearer change-me-admin-token" \
  -H "Content-Type: application/json" \
  -d '{"name": "Web app", "allowed_origins": ["https://app.example.com"]}'
```

## Connect the SDK

The Inbox speaks both upload contracts the SDK already has, so no SDK changes are needed.

**Multipart upload:**

```js
ShowAndTell.startRecording({
  uploadEndpoint: 'https://inbox.example.com/api/v1/ingest/<ingest key>/upload'
});
```

**Presigned upload** (streams each file straight to the Inbox):

```js
const INBOX = 'https://inbox.example.com/api/v1/ingest/<ingest key>';

ShowAndTell.startRecording({
  upload: {
    getPresignedUrl: async (context) => {
      const res = await fetch(`${INBOX}/presigned-url`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(context)
      });
      if (!res.ok) throw new Error(`Inbox: HTTP ${res.status}`);
      return res.json(); // { url, method: 'PUT', headers }
    }
  }
});
```

The ingest key is public: it only lets the listed `allowed_origins` upload to that project. Use `["*"]` to accept any origin.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `INBOX_ADDR` | `:8080` | Listen address. |
| `INBOX_PUBLIC_URL` | derived from the request | External base URL, used in presigned upload URLs. Set it behind a proxy. |
| `INBOX_DATABASE_URL` | *(in-memory)* | PostgreSQL URL. Without it, metadata is kept in memory and lost on restart (development only). Migrations run on start. |
| `INBOX_DATA_DIR` | `./data` (`/data` in Docker) | Where recording files are stored. |
| `INBOX_ADMIN_TOKEN` | *(admin API off)* | Bearer token for the admin API. |
| `INBOX_SECRET` | *(generated)* | 32+ characters; signs presigned upload URLs. Set it so URLs survive restarts. |
| `INBOX_LICENSE_KEY` / `INBOX_LICENSE_FILE` | *(free tier)* | Divmora licence key, or a file containing it. |
| `INBOX_MAX_UPLOAD_MB` | `500` | Largest single file. |
| `INBOX_RETENTION_DAYS` | `0` (licence decides) | Delete recordings older than this. The shorter of this and the licence's limit applies. |
| `INBOX_TICKET_TTL` | `15m` | How long a presigned upload URL stays valid. |
| `INBOX_INGEST_RATE_PER_MINUTE` | `120` | Ingest requests per client IP per minute. |

## Admin API

All admin routes need `Authorization: Bearer $INBOX_ADMIN_TOKEN`.

| Method and path | Purpose |
| --- | --- |
| `GET /api/v1/license` | Licence state, plan, limits and features. |
| `GET /api/v1/projects` | List projects. |
| `POST /api/v1/projects` | Create a project: `{"name", "allowed_origins"}`. |
| `GET /api/v1/projects/{id}/recordings?limit=&offset=` | List a project's recordings, newest first. |
| `GET /api/v1/recordings/{id}` | One recording and its files. |
| `GET /api/v1/recordings/{id}/files/{recording\|camera\|diagnostics}` | Download a file (always as an attachment). |
| `DELETE /api/v1/recordings/{id}` | Delete a recording and its files. |
| `GET /healthz` | Liveness and version (no auth). |

## Plans

The Inbox runs free with no key. A Divmora licence key raises the limits and unlocks paid features.

| | Free | Pro | Enterprise |
| --- | --- | --- | --- |
| Projects | 1 | Unlimited | Unlimited |
| Users | 3 | 25 | Unlimited |
| Retention | 30 days | 1 year | Custom |
| Comments, Jira / Linear / GitHub / Slack connectors | — | ✓ | ✓ |
| Zendesk / Freshdesk / Intercom, SSO, audit log, redaction | — | — | ✓ |

Pricing: [show-and-tell.divmora.com/pricing.html](https://show-and-tell.divmora.com/pricing.html). Keys are checked offline. An expired key keeps working for a 14-day grace period; after that the Inbox returns to free-tier limits. Recordings are never locked: projects past the limit stay readable but stop accepting new uploads.

## Development

```bash
make build      # bin/show-and-tell-inbox
make test       # unit tests with the race detector
make test-db    # also runs the store tests against PostgreSQL in Docker
make run        # build and serve with INBOX_* from the environment
```

Contributions need a signed [CLA](CLA.md); see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[Elastic License 2.0](LICENSE). You may run, modify and self-host the Inbox freely. You may not offer it to others as a hosted or managed service, or bypass the licence-key checks. The [ShowAndTell SDK](https://github.com/divmora/show-and-tell) is separately licensed under Apache 2.0.

Commercial licences: [sales@divmora.com](mailto:sales@divmora.com). Licence keys: [licensing@divmora.com](mailto:licensing@divmora.com).
