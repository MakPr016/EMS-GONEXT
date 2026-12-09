# Security

This file is written phase by phase. It is final at Phase 7 (hardening). Status: **Phase 0 (foundation)**.

## Threat model (summary)

| Asset | Threats | Primary controls |
|---|---|---|
| Payments and orders | Forged webhooks, amount tampering, double fulfilment, lost orders | Signature and timestamp checks, payload assertions, idempotent transactional state machine, order persisted before checkout, reconcile (Phase 3) |
| Attendee personal data | Cross-tenant leaks, bulk export abuse, backups leaking | Per-event roles with 404 for non-members, audited and rate-limited exports, encrypted backups with the private key held offline |
| Accounts | Credential stuffing, session theft, takeover through stub accounts | bcrypt plus common-password list, rate limits, refresh rotation with reuse detection, TOTP for super-admins, email-link-only claim of stub accounts (Phase 1) |
| Audit trail | Tampering | Append-only collections enforced by **database privileges**, not only by code |
| Availability | Bad migrations, data loss | Locked, checksummed and verified migrations; backup gate; tested restores; maintenance mode |

## Controls in place (Phase 0)

- **Database privileges** (`gonextApp`, created by migration `m0001`):
  - `event_revisions`, `payment_events`, `audit_logs`: `find` and `insert` only.
  - `counters`: `find`, `insert` and `update` (no remove).
  - `schema_migrations`, `system`: read only.
  - No `createIndex` and no `collMod`.
  - Tested in `internal/migrate/integration_test.go` (`TestIT_AppRolePermissions`).
- **Request pipeline** (`internal/httpx`): request ID, panic recovery, maintenance gate, body cap (`Content-Length` checked up front, plus `MaxBytesReader`), CSRF and rate limits.
  - **CSRF:** mutating requests need `Origin` (or, failing that, `Referer`) equal to `APP_URL`. `POST`, `PUT` and `PATCH` also need `Content-Type: application/json`.
  - **Rate limits:** MongoDB TTL counters, best effort. If the database is unreachable the request is allowed and a warning is logged.
- **Secrets:** compared in constant time (`CRON_SECRET`, bypass tokens, and the revalidate secret, which also gets a length check). Secrets must be at least 32 characters. The ops tools pass database URIs to `mongodump` and `mongorestore` through a mode-0600 config file, never on the command line.
- **Hidden endpoints:** the cron and revalidate routes return 404 without the correct secret.
- **Maintenance bypass tokens:** HMAC-SHA256 (keyed with `CRON_SECRET`) over the expiry and a random ID, with a TTL of at most 4 h. Minting is audited. The Cashfree webhook will never accept one.
- **Passwords:** 8–72 bytes (longer ones are rejected rather than silently truncated by bcrypt), checked against a common-password list, bcrypt cost 12. `cmd/seed` never accepts a password as a flag or environment variable.

## Database users

| User | Role | Used by |
|---|---|---|
| `app` | `gonextApp` (above) | the running app |
| `migrator` | `readWrite` + `dbAdmin` + `userAdmin` on the app DB | `cmd/migrate`, `cmd/seed`, `cmd/ops` |
| `backup` | built-in `backup` at **cluster scope** (needed by `--oplog`), plus `find` and `insert` on `backups` | `cmd/backup` |
| `restorer` | built-in `restore`, plus user admin, on the **restore target only** | `cmd/restore`, `cmd/ops post-restore` |
| `doctor` | `read` on the app DB | `cmd/doctor` |
| `maint` | `update` on `payment_events` | `cmd/purge-payloads` (Phase 7) |

The app must never connect as a privileged user in production.

## Backups

- Encrypted with age to a public recipient. **The private key is never on app servers.**
- SHA-256 is checked **before** decryption on every restore and deep verify.
- Restores go into a new database with maintenance switched on.
- `cmd/ops post-restore` revokes all sessions, bumps every user's `tokenVersion`, deletes email tokens, and marks pre-backup pending outbox rows `skipped_restore`.

See `docs/backups.md`.

## Findings and decisions

- **`X-Forwarded-For` behind Next.js (Phase 0 finding).** Go routes always see Next.js as the peer (`127.0.0.1`). Next.js sets `X-Forwarded-For` to the real client **only if the client didn't send one**; a client-supplied value is passed through unchanged.
  - **Consequence:** if Next.js is the internet-facing edge, clients can choose the IP that rate limits are keyed on.
  - **Requirement:** production runs behind a reverse proxy or CDN that **overwrites** `X-Forwarded-For` with the real peer (for example nginx `proxy_set_header X-Forwarded-For $remote_addr;`).
  - **Code:** `internal/httpx.ClientIP` trusts loopback plus `TRUSTED_PROXY_CIDRS` and takes the right-most address that isn't trusted.
  - **Mitigation:** account-keyed limits (Phase 1) don't depend on the client IP.
- **CSP:** decided in Phase 7. A nonce from `proxy.go` on dynamic pages, `'unsafe-inline'` plus SRI on public cached pages, and a recorded fallback if nonces fail.

## Known limits (running list)

- A single event document serialises purchases for that event (the `// SCALE:` note, Phase 3).
- No offline check-in.
- Refunds are manual (the `needsRefund` flag).
- PDFs can't shape Indic scripts.
- The GST format is pending CA review (`docs/ca-review.md`).
- Invoice numbers follow `paidAt` order only within the 2-minute settle window.
