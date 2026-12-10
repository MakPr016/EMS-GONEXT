# Security

Written phase by phase; **final as of Phase 7 (hardening)**. Operators: see also [docs/deployment.md](docs/deployment.md).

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

## Events and media (Phase 2)

- **Per-event roles.** `event_members` is read on every management request, so removing someone takes effect immediately.
  - **Non-members get 404** for everything about an event: existence never leaks.
  - **Members lacking a capability get `403 insufficient_role`**, naming the field (for example a coordinator changing the price).
  - **Deleted events:** admins keep read-only access; coordinators lose it; only super-admins restore.
- **Last event admin:** demotions and removals write `counters{_id:"guard:event-admins:<eventId>"}` in the same transaction, the same pattern as the super-admin guard. Tested with two admins demoting each other concurrently.
- **Change log:** every event or team change runs in one transaction that bumps `version`, appends an `event_revisions` row (full snapshot plus diff) and an audit row. If the log write fails, the change fails.
  - `event_revisions` is append-only at the database level (the app role has `find` and `insert` only; tested).
  - Revisions hold user IDs, never names or emails; names are joined at read time for the team.
  - Edits carry the version being edited; a stale version gets `409 version_conflict`.
- **Input:** single-line text is NFC-normalised with control characters stripped; Markdown is capped at 50 KB.
  - Links (`venue.mapUrl`, `onlineUrl`) must be `https://` with a host, no credentials, at most 2 KB.
  - The online link is never in public responses; Phase 4 shows it to ticket holders.
- **Markdown rendering:** `react-markdown` with raw HTML disabled, then `rehype-sanitize` (GitHub schema). Links open with `rel="noopener noreferrer nofollow ugc"`. The smoke test confirms a `<script>` in a description is not rendered.
- **Cover uploads** (`POST /api/manage/events/<id>/cover`, raw body):
  - **Who:** coordinators and admins of that event, 30 uploads/hour per user and per IP.
  - **CSRF:** the body is `image/jpeg|png|webp`. These are not "simple" content types, so a cross-site form can't send them without a preflight, and the Origin check still applies. `httpx.AcceptTypes` refuses the simple types (tested).
  - **Validation:** at most 10 MB; the type is sniffed from the bytes (declared type and filename are ignored); at most 30 MP and 12,000 px per side, checked from the header before decoding (a decompression bomb is rejected without allocating); at least 800 × 450. At most two decodes run at once per process.
  - **Re-encoding:** EXIF orientation is applied, then every variant is re-encoded as a baseline JPEG. Nothing of the original file survives except pixels: EXIF (including GPS), ICC profiles, comments and appended data are dropped (tested).
  - **Storage:** a separate bucket with its own credentials, scoped to that bucket only. In dev the media identity gets 403 on the backup bucket (tested). Keys are random, 26 characters, and immutable.
  - **Serving:** `GET /api/media/<key>` only serves keys matching `covers/<id>/(lg|md|og).jpg`, as `image/jpeg` with `nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, and a one-year immutable cache.
  - **Not private:** images of drafts and deleted events stay reachable by anyone who has the URL (the keys are unguessable).
  - **Orphans:** a row is written as `pending` before storing; the transaction that links it marks it `attached`; cron deletes the objects of uploads still pending after an hour.
- **Public cache:** event pages are cached for 60 s and revalidated with immediate expiry after every change, so a cancelled or deleted event is never served as live.
- **Phase 7 CSP note:** the cover preview uses `blob:` URLs, so `img-src` on management pages needs `blob:`.

## Orders and payments (Phase 3)

- **No lost orders.** The order row (with its seats held) is committed before Cashfree is called. Every status change is in `statusHistory`. Every Cashfree payload (API responses, webhooks, reconcile results, rejected webhooks) is appended to `payment_events`, with customer email, phone, name and payment-instrument identifiers redacted.
- **Settling exactly once.** Every transition is a conditional update on the current status, inside a transaction. Webhooks, page polls, cron and owner cancels can race safely; tests cover duplicate webhooks and fifty concurrent buyers for ten seats.
- **Webhook authentication:**
  - The signature is Base64 HMAC-SHA256 of `timestamp + raw body`, keyed with the client secret (the previous secret too, during rotation), and compared in constant time.
  - The timestamp must be within 5 minutes.
  - The raw bytes are verified before parsing, and bodies are capped at 64 KB.
  - Bad or stale requests share a per-IP limit (30 per 10 min) that is checked *before* they are logged.
  - A forged event can't block the genuine one: only signature-valid webhook rows are unique per payment.
  - The webhook skips CSRF (it carries its own signature), never accepts a maintenance bypass, and returns 503 during maintenance so Cashfree retries.
- **Payload assertions.** Before any move to paid, the order ID, amount (in paise), currency (INR) and `SUCCESS` status must match. A mismatch is logged as `type: mismatch`, raises an alert, and is never applied (tested with a ₹1 payment for a ₹500 order).
- **Ownership.** Orders, ticket lists and the mock payment endpoint return 404 to anyone but the buyer. The event's online link is only returned to holders of a valid ticket. `/orders/*` is behind the proxy's sign-in check.
- **Replays and holds.** `POST /api/orders` requires an `Idempotency-Key`: a replay returns the original order, and reusing the key for a different order is refused. One unpaid order per person per event (`MAX_ACTIVE_HOLDS_PER_EVENT`), and the per-person ticket limit includes held tickets; both are enforced inside the transaction (tested with 5 parallel attempts).
- **Cashfree throttle.** Page polls and verify check Cashfree at most once per 10 s per order, via a race-free conditional update on `cf.lastCheckedAt`. During maintenance they don't call it at all.
- **Mock gateway.** `CASHFREE_MODE=mock` simulates Cashfree, including signed webhooks, for development; configuration refuses it when `APP_ENV=production`. Its state lives in `cf_mock`, which production never writes.
- **Secrets.** `CASHFREE_CLIENT_SECRET` never reaches the browser; the browser only receives the per-order `payment_session_id`.
- **Phase 7 CSP note:** checkout loads `https://sdk.cashfree.com/js/v3/cashfree.js`, which needs to be allowed in `script-src`. Cashfree doesn't document its frame and connect origins, so they must be collected from a sandbox checkout's CSP reports before the policy is finalised.

## Tickets and check-in (Phase 4)

- **Signed QR codes.** A QR code carries `GN1.<kid>.<ticketNo>.<sig>`. The signature is the first 16 bytes of HMAC-SHA256 over the ticket number and a random per-ticket `qrSecret`, keyed by `TICKET_QR_SECRETS` (`kid:secret` list: the first signs, all verify). Because `qrSecret` exists only in the database, a code can't be made from a ticket number, and changing a ticket's `qrSecret` invalidates only that ticket's code. The check is constant time.
- **Key rotation.** Prepend a new key; keep the old one until every event with tickets printed under it has ended, then remove it.
- **Holder-only access.** `GET /api/tickets/<no>`, `/qr` and `/pdf` answer 404 to anyone but the ticket's owner. The QR and PDF are served `Cache-Control: private, no-store`, and only while the ticket is usable (valid or checked in, event published); a cancelled ticket or event answers 409. The online link appears only on the holder's ticket page, never in lists or public APIs. The ticket page for someone else's ticket renders the not-found page with `noindex` but HTTP 200 (the Cache Components request-time `notFound()` behaviour, as for `/orders/*`); nothing about the ticket is rendered.
- **Check-in is atomic and audited.** `valid → checked_in` is one conditional update, so simultaneous scans on several phones record a ticket exactly once (tested with 10 parallel scans); the others see "already checked in at … by …". Every check-in and undo writes an `audit_logs` row with IDs only (`ticket_checkin`, `ticket_checkin_undo`, `manual: true` for typed numbers). Check-in never touches seat counts.
- **What a scan reveals.** A forged, unknown or unreadable code gets `invalid` with no ticket details. A genuine code for another event gets `wrong_event`, also without details. A *typed* number for another event is treated as unknown, so typing numbers can't probe other events.
- **Who.** Any team member (admin or coordinator) of the event can check in, undo and see the attendee list (with buyer emails); everyone else gets 404. Check-in is refused unless the event is published and not deleted.
- **Offline.** The scanner never queues scans. With no connection it shows "Offline — scan NOT recorded" and the person must be scanned again once it reconnects.
- **Camera.** `Permissions-Policy` sets `camera=()` on every path and `camera=(self)` only on `/manage/events/:id/checkin` (the later header entry wins; checked by the smoke test).

## Invoices, admin tickets and exports (Phase 5)

- **Numbering integrity.** Invoices and receipts are numbered only by the `assign_invoice_numbers` cron job, under its lease (one writer). Each run of a financial year is one transaction: the FY counter is incremented by the batch size and every document is updated conditionally on still being `pending_number`; if any document changed, the transaction aborts and no number is consumed. Doctor checks that numbers run 1..N per FY and that each counter equals N (tested with two runners at once).
- **Who sees documents.** A buyer downloads only their own invoice and receipt (`/api/orders/<no>/invoice|receipt`, 404 for anyone else, `409 invoice_pending` until numbered). Event admins download and reissue invoices for their events; coordinators get `403 insufficient_role`, non-members 404. PDFs are served `Cache-Control: private, no-store`.
- **Reissue keeps history.** A reissue never edits an invoice: the old one becomes `void` (with reason, time and `replacedBy`) and a new one is created with `replaces`. Buyer GSTINs are validated. Audited (`invoice_regenerated`).
- **Admin-issued tickets** (`orders/manual`): event admins only, on published events, within capacity (per-person limits don't apply). An unknown email gets a stub account the person can claim later. An optional `Idempotency-Key` makes a double submit issue once. Audited (`tickets_issued_manually`, with the quantity and payment kind only).
- **Voids** free the seat (`soldCount − 1`, `cancelSource = admin_void`), flag a paid order for refund of that ticket, email the buyer and write an audit row, all in one transaction. Admins only; a reason is required.
- **Exports** are for event admins only (403 for coordinators, 404 for non-members) and rate-limited (20 per user per 10 minutes). Each successful export writes an audit row naming the event(s) and the type, never the data. Cells starting with `= + - @`, tab or CR are prefixed with `'` so spreadsheets don't run them as formulas. CSVs carry a UTF-8 BOM so Excel shows Indian scripts correctly. "Export all" covers only events where the caller is an admin (every event for a super-admin).
- **Printable tickets** (`tickets/pdf`) are for admins only, at most 200 per PDF, audited (`tickets_printed`).

## Stats and user administration (Phase 6)

- **Stats access.** An event's dashboard (`/api/manage/events/<id>/stats`) is for its team (admins and coordinators); others get 404. The overview covers only events the caller is on the team of (every event for a super-admin, who also sees platform counts). The refunds-due list covers only events the caller administers.
- **Stampede guard.** Dashboards are cached for 60 s in `stats_cache`. When an entry is stale, one request takes a 30 s lease (a conditional update on `leaseUntil`) and recomputes; concurrent readers get the stale figures marked `stale: true` (tested: 10 concurrent readers, 1 recompute). A failed recompute releases the lease.
- **User directory** (`/api/admin/users`, `/admin/users`) is super-admin only (403 `forbidden` for anyone else, and the page renders not-found). Super-admins must have TOTP, as everywhere. Searches are literal (regex-escaped). Password hashes, recovery codes and TOTP secrets are never selected.
- **Flag changes.** Promoting, demoting and disabling need a step-up (password and TOTP within 5 minutes); "may create events" doesn't. The last active super-admin can't be demoted or disabled, and nobody can disable themselves (one transaction with a guard document against write skew). Promotion, demotion and disabling bump `tokenVersion`, so the person's access token stops working at once; disabling also revokes every refresh session. Every change is audited (`user_flags_changed`, flags only).
- **Daily integrity check.** The `doctor_lite` cron job runs the cheap doctor checks once per 24 hours (a marker in `stats_cache`; the app can't write `system`) and raises a `doctor_failed` alert for each failure. The full doctor (`cmd/doctor`) adds orphaned-record, ticket-state, refund-flag and failed-job checks.

## Content Security Policy and headers (Phase 7)

**Decision.** There are two policies built from one directive list, `internal/csp/policy.json`, which both the Go proxy and `next.config.ts` read.

| Pages | `script-src` | Set by |
|---|---|---|
| Signed-in areas: `/manage/*`, `/my/*`, `/admin/*`, `/orders/*` (checkout) | `'self' 'nonce-<per request>' 'strict-dynamic'` | `src/proxy.go` |
| Everything else (`/`, `/events/*`, auth pages, `/privacy`) | `'self' 'unsafe-inline'`, plus SRI on build-time chunks | `next.config.ts` |

**Nonce policy.** The proxy generates a 128-bit nonce for every request. It puts the policy on the downstream request (where Next.js reads the nonce and adds it to every script it renders) and on the response.
- **No static shell.** These layouts are request-time only (`instant = false` + `connection()`), so no prerendered HTML is ever served without the nonce.
- **Verified.** The smoke test loads `/manage`, an event's history and stats tabs, `/my/tickets`, `/my/account`, `/my/orders` and `/orders/<no>`. On each page there is exactly one CSP header, and every `<script>` (13–17 per page) carries that request's nonce.
- **Fallback not needed.** The decided fallback (the public policy on these paths) was not triggered.

**Public policy.** Cached pages can't carry a per-request nonce, and Next's SRI covers only build-time files, not the inline RSC payload. That is why these pages keep `'unsafe-inline'`.
- **Low risk:** Markdown is rendered without raw HTML and sanitised, so little injected markup ever reaches these pages.
- **SRI coverage (finding):** `experimental.sri` adds `integrity` to the framework chunks, but not yet to every page chunk under Turbopack. Those chunks are same-origin.

**Directives common to both policies:**
- `default-src 'self'`; `object-src 'none'`; `base-uri 'none'`; `frame-ancestors 'none'`;
- `form-action 'self'` plus Cashfree's checkout hosts;
- `img-src 'self' data: blob: https:` (cover images and previews); `style-src 'self' 'unsafe-inline'` (inline style attributes and toasts);
- `upgrade-insecure-requests` when `APP_URL` is https;
- `'unsafe-eval'` only under `next dev`.

**Cashfree origins** were read from the v3 SDK, since Cashfree doesn't document them:
- `script-src`: `sdk.cashfree.com`.
- `connect-src`: `sandbox.cashfree.com`, `api.cashfree.com`, `payments(-test).cashfree.com`.
- `frame-src`: `sdk.cashfree.com`, `sandbox.cashfree.com`, `api.cashfree.com`.
- `form-action`: `sandbox.cashfree.com`, `api.cashfree.com` (checkout posts a form there).

They are in both policies, because client-side navigation keeps the policy of the first page loaded: an event page that soft-navigates to `/orders/<no>` runs checkout under the public policy. Turnstile's origin (`challenges.cloudflare.com`) is added only when Turnstile is configured. Still to do: a browser check of the hosted checkout for console violations, which the server-side smoke tests can't see.

**Other headers, on every response:**
- `Strict-Transport-Security: max-age=63072000; includeSubDomains`;
- `X-Content-Type-Options: nosniff`; `X-Frame-Options: DENY`;
- `Referrer-Policy: strict-origin-when-cross-origin`; `Cross-Origin-Opener-Policy: same-origin`;
- no `X-Powered-By`.

`Permissions-Policy` is `camera=(), microphone=(), geolocation=(), payment=(self)` everywhere, and `camera=(self)` only on the check-in page (the later entry wins). API responses carry no page CSP; media and file responses set their own restrictive headers.

## Rate limits (Phase 7: complete matrix)

**How they work.** Fixed-window counters in MongoDB, keyed on the client IP.
- **Client IP:** the right-most untrusted `X-Forwarded-For` hop from a loopback or `TRUSTED_PROXY_CIDRS` peer.
- **Best effort:** when the database is unavailable, requests are allowed and a warning is logged.
- **Every API route has a per-IP limit, except the health checks.** Load balancers poll those, and they read nothing sensitive.

| Per IP | Limit | Routes |
|---|---|---|
| `register` | 10 / h | register |
| `login`, `login_totp` | 20 / 5 min | login, second factor |
| `email_request` | 10 / h | forgot password, resend verification |
| `email_token` | 20 / 10 min | verify email, reset password, claim |
| `account_security` | 20 / 10 min | change password, step-up, 2FA setup/enable/disable, recovery codes |
| `refresh` | 120 / min | token refresh |
| `session` | 300 / min | `auth/me`, logout |
| `account_delete` | 30 / 10 min | `me` (DELETE), `me/deletion` |
| `public_read` | 600 / min | events list, event, availability |
| `media_read` | 1200 / min | cover images |
| `order_create` | 30 / 10 min | create order, admin-issued tickets |
| `order_read` | 240 / min | orders list and order |
| `order_verify` | 60 / min | verify, cancel, mock payment |
| `webhook` / `webhook_bad` | 600 / min, and 30 / 10 min for bad or stale signatures | Cashfree webhook |
| `ticket_read` | 240 / min | tickets, ticket, QR, attendees |
| `ticket_file` / `invoice_file` | 60 / min | ticket, invoice and receipt PDFs |
| `checkin` | 1200 / min | check-in, undo, void (busy doors share one IP) |
| `event_write` | 120 / 10 min | event create/edit/publish/cancel/delete/restore, team, cover |
| `media_upload` | 30 / h | cover upload |
| `manage_read` | 600 / min | history, revisions, jobs, event orders |
| `stats` | 240 / min | event stats, overview, refunds |
| `export` | 30 / 10 min | CSV and zip exports |
| `admin_users` | 120 / min | user directory and changes |
| `ops` | 60 / min | cron, bypass cookie (wrong secrets get 404) |

| Per account or address | Limit |
|---|---|
| `login_account` | 10 failed logins / 15 min |
| `email` (per target address) | 3 emails / h for verify, reset, claim and register notices |
| `order_create_user` / `order_read_user` | 20 / 10 min, 120 / min |
| `manual_issue_user`, `media_upload_user`, `export_user`, `team_ticket_user` | 60 / 10 min, 30 / h, 20 / 10 min, 600 / min |

**Server-rendered pages.** Pages call the API from the Next.js server, so the per-IP limits saw the server's own address. That would have put every visitor in one shared bucket: the uncached availability call on each event page view alone would have hit 600 / min across the whole site.
- **Fix:** server-side calls now forward the visitor's `X-Forwarded-For`.
- **Production:** set `INTERNAL_APP_URL` (e.g. `http://127.0.0.1:3000`) so these calls don't pass through the public proxy, which would overwrite the header.
- **Cached catalogue reads** run at most once a minute per key, and are keyed on the server.

## Bot protection (Phase 7)

Cloudflare Turnstile is optional. It is on when `TURNSTILE_SECRET` (runtime) and `NEXT_PUBLIC_TURNSTILE_SITE_KEY` (build time) are both set.
- **Where:** register, forgot password, resend verification and order creation. The token travels in `X-Turnstile-Token` and is single use.
- **Order creation:** the check runs *after* sign-in, so a request retried after a token refresh doesn't spend the token on a 401. An idempotent replay of an existing order skips the check.
- **Refused:** missing, invalid or reused tokens get `403 human_check_failed`.
- **Fails open:** if Cloudflare itself is unreachable (timeout or 5xx), the request is allowed and a warning is logged. Rate limits still apply, and a Cloudflare outage must not stop sign-ups or sales.
- **Not on login:** login is covered by the per-IP and per-account limits.

## Error reporting (Phase 7)

`SENTRY_DSN` (optional) sends panics, unexpected handler errors (500s) and every `alert.Raise` to Sentry.
- **Client:** a minimal standard-library client for the envelope endpoint, with no SDK dependency and a 2 s timeout. It sends only on the error path.
- **What is sent:** message, error text, method, path (no query string), request ID, release and environment.
- **Never sent:** cookies, headers, bodies, IP addresses or user details. Alert attributes are IDs only (checked for every alert kind).
- **Browser errors** are not reported.

## Privacy and retention (DPDP; Phase 7)

**Account deletion** (`DELETE /api/me`, with a password and 2FA step-up in the last 5 minutes). The account page first shows what will happen (`GET /api/me/deletion`).

It is **refused with 409** while the person:
- has an order awaiting payment;
- is the only admin of a live event;
- is the last active super-admin.

The last-super-admin and last-event-admin checks use the same guard documents as the role changes, so concurrent changes can't skip them.

In one transaction it:
- removes the person from every live event team (a `member_removed` revision each);
- cancels tickets for events that haven't ended (`cancelSource: account_deleted`), returning the seats to sale;
- flags paid orders for refund of those tickets (`refundReason: account_deleted`, `refundPaise`);
- clears the buyer and attendee names on orders that never became financial records (failed, expired, cancelled), and the addresses on sent outbox rows;
- sets the email to `deleted+<id>@invalid` and the name to "Deleted user", removes phone, password and 2FA, disables the account, revokes every session, deletes email tokens and bumps `tokenVersion`;
- emails a confirmation to the old address and writes an `account_deleted` audit row (counts only).

**Kept as accounting records** (`docs/ca-review.md`): buyer snapshots on paid orders, invoices and receipts. Tested end to end, including strict doctor afterwards.

**Retention:**
- **Payment payloads:** `cmd/purge-payloads`, as the `maint` user, clears `payment_events.rawPayload` older than `PAYMENT_PAYLOAD_RETENTION_DAYS` (default 180, minimum 30) and keeps the row as the audit trail. The `maint` user can't delete rows or read any other collection (tested).
- **Mail:** the `outbox_retention` cron job deletes delivered mail rows after 30 days and failed or restore-skipped rows after 90.
- **Backups:** follow the retention table in `docs/backups.md`.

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
- Restores are drilled weekly (`cmd/restore drill`: newest verified backup → throwaway database → `migrate verify` + `doctor --restored` → dropped), and `cmd/backup check` alerts when the newest verified backup is older than 7 h.
- `cmd/ops post-restore` revokes all sessions, bumps every user's `tokenVersion`, deletes email tokens, and marks pre-backup pending outbox rows `skipped_restore`.

See `docs/backups.md`.

## Findings and decisions

- **`X-Forwarded-For` behind Next.js (Phase 0 finding).** Go routes always see Next.js as the peer (`127.0.0.1`). Next.js sets `X-Forwarded-For` to the real client **only if the client didn't send one**; a client-supplied value is passed through unchanged.
  - **Consequence:** if Next.js is the internet-facing edge, clients can choose the IP that rate limits are keyed on.
  - **Requirement:** production runs behind a reverse proxy or CDN that **overwrites** `X-Forwarded-For` with the real peer (for example nginx `proxy_set_header X-Forwarded-For $remote_addr;`).
  - **Code:** `internal/httpx.ClientIP` trusts loopback plus `TRUSTED_PROXY_CIDRS` and takes the right-most address that isn't trusted.
  - **Mitigation:** account-keyed limits (Phase 1) don't depend on the client IP.
- **Role updates need only database-scoped rights (Phase 2 finding).** `updateRole` requires `revokeRole` on *every* database of the cluster, which the migrator deliberately lacks; Phase 1 tests ran as root and never hit this. `RoleUpsert` now grants missing actions with `grantPrivilegesToRole`, then removes extra ones with `revokePrivilegesFromRole`. Both need rights on the app database only. A test runs it as a restricted migrator.
- **404 status for request-time lookups (Phase 2 finding).** With Cache Components the static shell is sent before a request-time `notFound()` runs, so such pages return 200 with `<meta name="robots" content="noindex">` (documented Next behaviour).
  - **Public event pages** get a real 404 from `src/proxy.go`, which checks the slug (cached per process: 10 s for hits, 5 s for misses). Right after a deletion, the page can return 200 with the not-found content for up to 10 s, never the event itself (tested).
  - **Management pages** keep the 200 + `noindex` not-found page. The API behind them returns 404.
- **CSP (Phase 7):** nonces on signed-in pages, `'unsafe-inline'` plus SRI on public pages. See "Content Security Policy and headers". The fallback was not needed.
- **Cashfree recon rows are sparse (Phase 7 finding).** In the sandbox, `POST /pg/recon` rows carry `order_tags`, `customer_id` and the payment status as null, contrary to the docs. `recover-orders` now uses recon only to find order IDs, then reads `GET /orders/{id}` and its payments. Tested with the sandbox cutover drill (`docs/runbooks/restore.md`), and the mock can return the same sparse shape for tests.
- **Restored databases need their own users.** Users are scoped to a database, so after a restore into a new database name the `app`, `migrator`, `doctor` and `maint` users must be created there (restore runbook, step 5).

## Known limits (running list)

- A single event document serialises purchases for that event (the `// SCALE:` note, Phase 3).
- No offline check-in: a scan without a connection is not recorded, and the scanner says so.
- Camera scanning needs HTTPS (or localhost). It uses the browser's Barcode Detection API where available (Chrome, Edge) and otherwise `jsQR` 1.4.0 (Apache-2.0, no dependencies), loaded only on the check-in page when the camera starts. Frames are decoded on the device and never uploaded.
- Refunds are manual (the `needsRefund` flag).
- PDFs can't shape Indic scripts: ticket PDFs use the standard Latin fonts, so names in other scripts print as "?" (the ticket page itself shows them correctly).
- The GST format is pending CA review (`docs/ca-review.md`).
- Invoice numbers follow `paidAt` order only within the 2-minute settle window. A reissued invoice is numbered in the FY of its reissue date, after invoices already numbered.
- Voiding a ticket on a paid order doesn't issue a credit note or change the invoice (`docs/ca-review.md` #6).
- Invoice and receipt PDFs use the standard Latin fonts: names in other scripts print as "?".
- Public pages allow inline scripts (`'unsafe-inline'`); client-side navigation keeps the first page's policy, so a session that starts on a public page runs signed-in pages under the public policy until a full reload.
- SRI covers framework chunks but not every page chunk (Next's experimental SRI under Turbopack).
- Turnstile fails open when Cloudflare is unreachable.
- Server errors only are reported to Sentry; browser errors are not.
- Rate limits are fixed-window counters in MongoDB: best effort, and an attacker with many IPs is limited only by the per-account rules.
