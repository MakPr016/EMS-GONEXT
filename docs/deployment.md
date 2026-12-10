# Deployment guide

For the people who deploy and run gonext in production. It assumes you can run shell commands on a Linux host and have access to the MongoDB cluster, the object storage account and the Cashfree dashboard. Related documents: [migrations](migrations.md), [backups](backups.md), the [restore runbook](runbooks/restore.md), the [Atlas PITR runbook](runbooks/atlas-pitr.md) and [SECURITY.md](../SECURITY.md).

## 1. Topology

```text
Internet ─► reverse proxy / CDN (TLS, overwrites X-Forwarded-For)
              ─► next start on 127.0.0.1:3000   (one or more app hosts; Go routes run in-process)
                   ├─► MongoDB replica set or Atlas cluster   (this app only, never shared)
                   ├─► media bucket   (cover images; scoped credentials)
                   └─► Cashfree, mail provider, Sentry, Turnstile
Ops host ─► cmd/migrate · backup · restore · doctor · ops · purge-payloads
              ├─► backup bucket   (separate account; app hosts have no credentials)
              └─► POST /api/ops/cron every minute
```

**Requirements:**
- MongoDB **must be a replica set** (transactions) and **must not be shared** with other applications, because backups dump the whole deployment.
- The reverse proxy **must overwrite** `X-Forwarded-For` with the real client address. Next.js passes through a value the client sends, and rate limits are keyed on it. With nginx: `proxy_set_header X-Forwarded-For $remote_addr;`.
- Go 1.27 and Node.js are needed on the build machine only. The ops host needs the MongoDB Database Tools (`mongodump`, `mongorestore`) and Docker (or a `RESTORE_SCRATCH_URI`) for restores.

## 2. Database users

Create these once per database. Run `go run ./cmd/migrate roles` to print the role definitions. **The app never connects as a privileged user.**

| User | Role | Used by | Where its credentials live |
|---|---|---|---|
| `app` | `gonextApp` (created by migration m0001; can't create indexes, change validators or modify append-only collections) | the app | app hosts |
| `migrator` | `readWrite` + `dbAdmin` + `userAdmin` on the app database | `cmd/migrate`, `cmd/seed`, `cmd/ops` | ops host, during deploys |
| `backup` | built-in `backup` **at cluster scope** (needed by `--oplog`) + `find`/`insert` on `backups` | `cmd/backup` | ops host |
| `restorer` | built-in `restore` + user admin, on the restore target only | `cmd/restore`, `cmd/ops post-restore` | secrets manager; fetched per incident |
| `doctor` | `read` on the app database | `cmd/doctor` | ops host |
| `maint` | `find` + `update` on `payment_events` only | `cmd/purge-payloads` | ops host |

`dev/mongo-init/01-users.js` creates all of them for development and is the reference for their roles. Create the `app` user after the first migration:

```bash
openssl rand -hex 24 | tee app-password.txt | go run ./cmd/migrate app-user --password-stdin
```

## 3. Configuration

The app reads only the variables in the "App" section of [`.env.example`](../.env.example), and it fails fast on invalid values. Production essentials:

| Variable | Production value |
|---|---|
| `APP_ENV` | `production`: refuses the mock payment gateway and `http` `APP_URL` |
| `APP_URL` | the public `https://` origin; CSRF checks compare against it |
| `INTERNAL_APP_URL` | `http://127.0.0.1:3000`, so server-rendered pages call the API without going through the proxy (otherwise every visitor shares this host's rate-limit bucket) |
| `MONGODB_URI` / `MONGODB_DB` | the `app` user's connection string |
| `TRUSTED_PROXY_CIDRS` | the proxy or load balancer address ranges |
| `JWT_ACCESS_SECRETS`, `TICKET_QR_SECRETS`, `DATA_ENC_KEY`, `CRON_SECRET`, `REVALIDATE_SECRET` | random secrets: `openssl rand -hex 32` (`DATA_ENC_KEY`: `openssl rand -base64 32`) |
| `CASHFREE_MODE` | `production`, with production keys; set the webhook in Cashfree to `https://<host>/api/payments/cashfree/webhook` |
| `MAIL_PROVIDER` | `resend` or `smtp`; `console` is development only |
| `ORG_NAME`, `ORG_ADDRESS`, `ORG_GSTIN`, `GST_PERCENT` | invoice details, **only after the CA review** ([ca-review.md](ca-review.md)) |
| `ALERT_WEBHOOK_URL`, `SENTRY_DSN` | where alerts and server errors go |
| `TURNSTILE_SECRET` | optional bot check; see below |

**Build-time variables.** `next build` bakes these into the build, so set them **on the build machine**:
- `APP_URL`: an `https://` value adds `upgrade-insecure-requests` to the public pages' CSP.
- `NEXT_PUBLIC_TURNSTILE_SITE_KEY`: shows the Turnstile widget and allows its origin in the CSP.

Set `NEXT_PUBLIC_TURNSTILE_SITE_KEY` and `TURNSTILE_SECRET` **together or not at all**. With only the secret, every sign-up is refused; with only the site key, the widget appears but nothing checks it.

Ops variables (`MIGRATE_*`, `BACKUP_*`, `RESTORE_*`, `DOCTOR_*`, `MAINT_*`) never go on app hosts.

## 4. Build

```bash
npm ci
go mod download
APP_URL=https://events.example.com NEXT_PUBLIC_TURNSTILE_SITE_KEY=<optional> npx next build
```

The build never connects to MongoDB or the API: public pages fetch data only at request time. Ship the whole directory (`.next`, `node_modules`, `package.json`, `public`), or use `output: 'standalone'`.

## 5. Every deploy: migrate first, then the app

1. **Migrate,** with a verified backup taken first (production refuses `up` without one):
   ```bash
   go run ./cmd/migrate plan
   go run ./cmd/migrate up --backup        # or --backup-id <verified, <1 h old> / --atlas-snapshot-ack <id>
   ```
2. **Deploy the new build** and restart instances one at a time. Each instance must answer:
   ```bash
   curl -s https://<host>/api/health/ready      # 200; 503 schema_behind means step 1 was skipped
   ```
3. **Contract migrations** (removing old fields or indexes) run in a later deploy with `--contract`, once every live instance in `app_instances` runs the new version. See [migrations.md](migrations.md).

**Rollback:** redeploy the previous build. Expand migrations are backward compatible, so the previous build keeps working. If data is damaged, follow the [restore runbook](runbooks/restore.md).

## 6. Scheduled jobs (ops host)

| When | Command | Notes |
|---|---|---|
| Every minute | `curl -fsS -X POST -H "Authorization: Bearer $CRON_SECRET" https://<host>/api/ops/cron` | reconcile, expire, invoice numbering, jobs, mail, retention, daily doctor |
| Every 6 h | `backup create --reason scheduled` | |
| Hourly | `backup check --max-age 7h` | alerts `backup_stale` |
| Daily | `backup prune` | retention policy in [backups.md](backups.md) |
| Daily | `purge-payloads` (as `maint`) | clears payment payloads older than `PAYMENT_PAYLOAD_RETENTION_DAYS` (default 180) |
| Daily | `doctor` (as `doctor`) | full integrity checks; cron already runs the cheap subset |
| Weekly | `restore drill` (restore host) | alerts `restore_drill_failed`; keep the output as RTO evidence |

Alert kinds to route: `backup_failed`, `backup_stale`, `restore_drill_failed`, `doctor_failed`, `purge_failed`, `job_failed`, `outbox_failed`, `payment_mismatch`, `payment_needs_refund`.

## 7. Reverse proxy example (nginx)

```nginx
server {
  listen 443 ssl http2;
  server_name events.example.com;
  # ssl_certificate …; ssl_certificate_key …;
  client_max_body_size 12m;                     # cover uploads are capped at 10 MB
  location / {
    proxy_pass http://127.0.0.1:3000;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $remote_addr;   # overwrite, never append
    proxy_set_header X-Forwarded-Proto https;
    proxy_read_timeout 70s;                     # cron runs up to 60 s
  }
}
server { listen 80; server_name events.example.com; return 301 https://$host$request_uri; }
```

The app already sends HSTS, CSP, `X-Frame-Options`, `nosniff`, `Referrer-Policy` and `Permissions-Policy`; don't add conflicting copies at the proxy. Cache only `/_next/static/*` at a CDN. Pages and `/api/*` must not be cached by shared caches.

## 8. First production launch checklist

- [ ] CA review answered and `GST_PERCENT`, `ORG_*` set ([ca-review.md](ca-review.md)).
- [ ] The six database users exist; the app connects as `app`.
- [ ] `migrate up --backup` done; `/api/health/ready` returns 200.
- [ ] First super-admin created with `cmd/seed` (interactive) and 2FA enrolled.
- [ ] Cashfree production keys set, webhook URL registered, one real ₹1 test event bought and refunded by hand.
- [ ] Mail sends from the real domain (SPF, DKIM, DMARC set up).
- [ ] Cron, backups, backup check, prune, purge, doctor and the weekly drill all scheduled; the first drill has passed.
- [ ] `ALERT_WEBHOOK_URL` tested (for example, by running `backup check --max-age 1s` once).
- [ ] The response headers on `/`, `/manage` and `/api/health` match [SECURITY.md](../SECURITY.md#content-security-policy-and-headers-phase-7).

## 9. Rotating secrets

| Secret | How |
|---|---|
| `JWT_ACCESS_SECRETS`, `TICKET_QR_SECRETS` | Prepend a new `kid:secret`, deploy, and remove the old key later: after 15 min for JWT, and after every event with printed tickets has ended for QR. |
| `CASHFREE_CLIENT_SECRET` | Set the new one, and put the old one in `CASHFREE_PREVIOUS_CLIENT_SECRET` until Cashfree has switched. |
| `CRON_SECRET` | Update the scheduler and the app together. Outstanding maintenance bypass tokens stop working. |
| `DATA_ENC_KEY` | Not rotatable in place: it encrypts TOTP secrets and pending email links. Changing it means every super-admin enrols 2FA again. |
| Database passwords | `migrate app-user --password-stdin` for `app`, then a rolling restart. |
