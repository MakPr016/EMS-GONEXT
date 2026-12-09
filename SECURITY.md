# Security

This file is written phase by phase. It is final at Phase 7 (hardening). Status: **Phase 1 (auth)**.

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

## Authentication (Phase 1)

- **Access token:** a JWT signed with HS256, and only HS256 (`alg: none`, RS256 and HS512 are rejected).
  - `iss` and `aud` are checked, and the `kid` must be one of `JWT_ACCESS_SECRETS`. The first key signs and every listed key verifies, so keys rotate by prepending a new one.
  - Lifetime is 15 minutes. It is stored in the `__Host-at` cookie (Secure, HttpOnly, SameSite=Lax, `Path=/`).
  - Claims: `sub`, `sid`, `sa`, `tv`. Per-event roles are never in the token.
- **Refresh token:** 32 random bytes, valid 30 days, stored in the `__Secure-rt` cookie with `Path=/api/auth`. The database keeps only its SHA-256.
  - **Rotation:** each use issues a new token. A token reused within 30 s gets back the **same** successor, which is stored encrypted with AES-GCM (`DATA_ENC_KEY`, bound to the old session's ID). This stops concurrent tabs from logging each other out.
  - **Reuse detection:** reuse after the 30 s window revokes the whole session family.
- **Revocation:** every authenticated request re-checks `{disabled, tokenVersion}` through a per-process cache that is at most 10 s old.
  - A password reset, password change, disable or super-admin change bumps `tokenVersion`, so old access tokens stop working within 10 s.
  - A password reset revokes every session. A password change revokes every session except the current one.
- **Passwords:** bcrypt with cost 12, 8–72 bytes, checked against a common-password list.
  - Login takes the same path for an unknown email (it compares against a dummy hash) and returns the same error.
  - Rate limits apply per IP **and** per account, so the per-account limit still works when IP data is unreliable.
- **Generic responses:** register, forgot-password and resend-verification always return the same 202 message.
  - Registering with an existing email emails the account owner a notice instead.
  - A **stub** account (created by an admin issuing a ticket) can be claimed only through an emailed claim or reset link. Registering with its email never grants access.
- **Email tokens:** single use, stored as SHA-256 only. Lifetimes: verify 24 h, reset 30 min, claim 24 h.
  - In the outbox, the token inside each link is encrypted at rest (AES-GCM, with the email kind as associated data).
  - Each address receives at most 3 such emails per hour.
  - Link pages remove `?token=` from the address bar and set `referrer: no-referrer`.
- **TOTP:** RFC 6238 (SHA-1, 6 digits, 30 s, ±1 step), with the secret encrypted at rest.
  - **Replay protection:** `totpLastStep` is advanced with a conditional update, so a code can't be used twice, even by concurrent requests.
  - **Pending logins:** a password login that still needs a code expires after 5 min and allows at most 5 attempts.
  - **Recovery codes:** 10 single-use codes, stored hashed.
  - **Super-admins:** **must** enrol. Until they do, every API route except enrolment, `me` and `logout` returns `totp_enrolment_required`. They cannot disable TOTP.
- **Step-up:** disabling TOTP and regenerating recovery codes need the password (plus TOTP) entered within the last 5 minutes. Changing the password needs the current password (plus TOTP) in the same request.
- **Last super-admin:** the guard runs in a transaction that also writes a shared guard document (`counters{_id:"guard:superadmins"}`). Concurrent demotions therefore conflict and are retried, which prevents write skew. Tested with concurrent mutual demotions.
- **Page guards are UX, not security.**
  - `src/proxy.go` redirects signed-out visitors away from `/manage`, `/my` and `/admin`.
  - The layouts redirect expired sessions and unenrolled super-admins, sending a blocking 307.
  - Next renders the page alongside its layout, so a page's **static** markup can still appear in a redirect response. Protected data is only ever loaded through the API, which authorises every request. **Rule: pages never embed protected data at build time.**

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
