# AGENTS.md — ShowAndTell Inbox

Org-wide rules: [divmora/.github AGENTS.md](https://github.com/divmora/.github/blob/main/AGENTS.md).
License: **Elastic License 2.0** (one license for the whole repo). Paid features are protected by
licence keys, and ELv2 forbids circumventing them. The SDK it receives from,
[`show-and-tell`](https://github.com/divmora/show-and-tell), is Apache 2.0; never copy Inbox code into
the SDK repo.

## Layout

```
cmd/inbox/            serve, version
internal/config/      INBOX_* environment configuration
internal/license/     Divmora licence keys (license-go DIV1): plan limits + paid features;
                      licensetest/ issues keys signed by a throwaway key for tests
internal/ingest/      the SDK-facing API: multipart upload, presigned URL + PUT, signed tickets,
                      origin allowlist (CORS), rate limit, plan limits
internal/server/      admin API (bearer token), file downloads, retention sweeper, routing
internal/store/       metadata: Store interface, Memory (dev/tests), Postgres (pgx) with embedded
                      migrations applied under an advisory lock
internal/blob/        recording files on local disk under server-generated keys
internal/httpx/       JSON helpers, client IP, fixed-window rate limiter
```

## The SDK contract

The Inbox accepts what the SDK already sends; changing that means changing the SDK too.
- **Multipart** (`uploadEndpoint`): form files `recording` (also sent as `video`), `camera`,
  `diagnostics`; fields `id`, `mode`, `duration`, `mimeType`, `discontinueReason`.
- **Presigned** (`upload.getPresignedUrl`): the request body is the SDK's `PresignedUploadContext`;
  the response is a `PresignedUrlTarget` (`url`, `method: "PUT"`, `headers`).
- One recording per (project, SDK session `id`); later files for the same session join it.

## Invariants

- **Server-generated storage keys only**: `projects/<project>/<recording>/<fileType><ext>`, with the
  extension from the allowlist in `ingest/mime.go`. Nothing from a request reaches a path.
  `blob.Local` also rejects any key that would leave its root.
- **Presigned tickets** are HMAC-signed with `INBOX_SECRET`, expire (`INBOX_TICKET_TTL`) and fix the
  stored type; the PUT request's own `Content-Type` is not trusted.
- **Downloads are never rendered inline**: `Content-Disposition: attachment` and
  `Content-Security-Policy: sandbox`. DOM replays are HTML written by the recorded page.
- **Recordings are never locked by licensing**: when limits drop (expired key), projects past the
  limit stop accepting uploads but stay readable; retention follows the plan.
- **Free tier needs no key** (1 project, 3 users, 30 days). Plan defaults live in `license.planLimits`;
  a key's `limits` claim overrides them.
- **Admin token** compared in constant time; the admin API is off when `INBOX_ADMIN_TOKEN` is unset.

## Verification

```bash
make test       # go test -race ./...
make test-db    # plus PostgreSQL store tests in Docker
make build
```
