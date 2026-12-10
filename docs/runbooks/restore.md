# Runbook: restore from a `cmd/backup` backup and cut over

**When to use:** data loss or corruption that a forward fix can't repair. **Owner:** on-call operator, with a second person reviewing each step.

**You need:**
- `RESTORE_MONGODB_URI` (restorer user), `BACKUP_S3_*` and `BACKUP_AGE_IDENTITY_FILE` (fetched from the secrets manager for this session only);
- `MIGRATE_MONGODB_URI` and `CRON_SECRET`;
- Docker, or a `RESTORE_SCRATCH_URI`.

Note every command and its output in the incident document.

## Steps

1. **Turn maintenance on in the source database.**
   ```bash
   go run ./cmd/ops maintenance on --message "Restoring service"
   ```
   Writes, including Cashfree webhooks, now get `503`. Cashfree retries webhooks. Reads keep working.

2. **Take a final forensic backup of the current database, even if it is damaged.**
   ```bash
   go run ./cmd/backup create --reason "pre-restore forensic"
   ```

3. **Restore into a new target.** Maintenance is switched on in the target automatically.
   ```bash
   go run ./cmd/backup list
   go run ./cmd/restore <backupId> --target-db gonext_restore_<yyyymmddhhmm>
   ```
   The tool checks integrity before decrypting, replays through a scratch mongod, re-applies the `gonextApp` role and runs `migrate verify` plus `doctor --restored`. **Stop if doctor fails** and escalate.

4. **Reset security state and de-duplicate the outbox.**
   ```bash
   go run ./cmd/ops post-restore --target-db gonext_restore_<…> --backup-id <backupId>
   ```
   This revokes every session, bumps every user's `tokenVersion`, deletes `email_tokens`, and clears `rate_limits` and `locks`. Pending outbox rows created at or before the backup time are marked `skipped_restore`, because they may already have been sent from the old database. Review the per-kind summary. Re-queue rows that you are sure were never sent:
   ```bash
   MIGRATE_MONGODB_URI=<target> go run ./cmd/ops outbox requeue --kind <kind> --ids <id1,id2>
   ```

5. **Create the database users on the target.** Users are scoped to a database, so the `app`, `migrator`, `doctor` and `maint` users of the old database don't exist on `gonext_restore_<…>`. Create them with the restorer's user-admin rights, with the roles from `go run ./cmd/migrate roles` (or restore into a new cluster under the original database name, where they come with the restore). Then point `MIGRATE_MONGODB_URI` and `DOCTOR_MONGODB_URI` at the target for the remaining steps.

   **Verify again.**
   ```bash
   MIGRATE_MONGODB_URI=<migrator on target> go run ./cmd/migrate verify
   DOCTOR_MONGODB_URI=<doctor on target> go run ./cmd/doctor --restored --db gonext_restore_<…>
   ```
   Create the app user in the target if it doesn't exist:
   ```bash
   echo "$PW" | go run ./cmd/migrate app-user --password-stdin
   ```

6. **Switch the app to the target.** Update `MONGODB_DB`, and `MONGODB_URI` if the cluster changed. **Recommended:** add a new first key to `JWT_ACCESS_SECRETS` in the same deploy (available from Phase 1).

7. **Rolling restart** of every app instance. Each instance must report ready with `maintenance: true`:
   ```bash
   curl -s https://<host>/api/health/ready
   ```

8. **Recover orders created after the backup point.** Needs `MIGRATE_MONGODB_URI` and the app's `CASHFREE_*` settings.
   ```bash
   go run ./cmd/ops recover-orders --since <manifest.createdAt − 10 min> --dry-run   # what would change
   go run ./cmd/ops recover-orders --since <manifest.createdAt − 10 min>
   ```
   - **What it does:**
     - It reads every payment since that time from Cashfree's reconciliation API (`POST /pg/recon`; rows carry the order's `order_tags` and customer details).
     - It rebuilds orders the database doesn't have, with `source: recovered`. The buyer is found by user ID, then by email, otherwise created as a **stub** account they can claim later.
     - It settles each one through the normal late-payment path, including the capacity check. An event that no longer exists gives `paid_needs_refund` with reason `event_missing_after_restore`.
     - Finally it reconciles every order still awaiting payment.
   - **Output:** a report (`scanned · recovered · stub accounts · transitioned · needs refund`). Every rebuilt order and every change is written to `audit_logs`.
   - It is idempotent, so the overlap is safe and it can be re-run.
   - **Sandbox finding (Phase 7):** Cashfree's recon rows came back with `order_tags` and the payment status set to null. The tool therefore uses recon only to find order IDs, then reads each order (`GET /orders/{id}`) and its payments. The full sequence was tested on the sandbox: back up, a new user pays, restore, `post-restore`, `recover-orders`. Result: the order came back `paid` with its 2 tickets, the buyer came back as a stub account, a second run changed nothing, and `doctor --restored` was clean.

9. **Smoke test with a bypass token.**
   ```bash
   go run ./cmd/ops maintenance bypass-token --ttl 30m   # prints the token on stdout
   ```
   In a browser, open `https://<host>/api/ops/bypass?token=<token>` once to set the cookie. Then log in, open an event page, and place a sandbox order. The Cashfree webhook never honours a bypass.

10. **Turn maintenance off.**
    ```bash
    MIGRATE_MONGODB_URI=<target> go run ./cmd/ops maintenance off
    ```

11. **Run cron once,** reconcile first and then the full run:
    ```bash
    curl -X POST -H "Authorization: Bearer $CRON_SECRET" "https://<host>/api/ops/cron?jobs=reconcile"
    curl -X POST -H "Authorization: Bearer $CRON_SECRET" "https://<host>/api/ops/cron"
    ```

> **Order note:** the plan's change request listed "run cron once" before the smoke test. It runs last here because cron refuses to do any work while maintenance is on (plan R4 §1.4).

## After the incident

- Keep the old database **read-only** until the incident review is closed. Then drop it.
- Record the actual RTO and the data-loss window in the incident document.
- Remove the age identity from the restore host.
