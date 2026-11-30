# Security Policy

Report vulnerabilities privately to `security@divmora.com` or via a private advisory at
[github.com/divmora/show-and-tell-inbox/security/advisories/new](https://github.com/divmora/show-and-tell-inbox/security/advisories/new).
We acknowledge within 48 hours and coordinate disclosure with you.

## Supported versions

Security fixes go into the latest minor release. Upgrade to it to get them; older releases are not patched.

## Operating the Inbox safely

- **HTTPS**: run the Inbox behind a TLS-terminating proxy and set `INBOX_PUBLIC_URL` to its `https://` address.
- **Secrets**: set `INBOX_SECRET` (32+ random characters) and a long `INBOX_ADMIN_TOKEN`; keep them out of git.
  Consider exposing only `/api/v1/ingest/` publicly and the admin API internally.
- **Allowed origins**: list the exact sites that embed the SDK rather than `"*"`. The ingest key is public by design;
  the origin list and rate limit are what restrict who can upload.
- **Rate limiting** is per connection IP. Behind a proxy every client shares the proxy's IP, so set
  `INBOX_INGEST_RATE_PER_MINUTE` for the combined traffic, or rate-limit at the proxy.
- **Database**: TLS (`sslmode=require` or stricter) and a dedicated user.
- **Storage**: recordings can contain customer data. Restrict access to `INBOX_DATA_DIR` and its backups, and keep
  retention as short as you can.
