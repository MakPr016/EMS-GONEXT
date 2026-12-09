# Runbook: Atlas point-in-time restore

Use this when the deployment runs on Atlas and the data-loss window must be smaller than the 6-hour `cmd/backup` RPO.

1. Turn maintenance on in the current cluster:
   ```bash
   go run ./cmd/ops maintenance on --message "Restoring service"
   ```
2. In Atlas, choose **Backup → Restore → Point in Time**, select time **T** (just before the incident), and restore to a **new cluster**. Never restore over the live cluster.
3. Turn maintenance on in the new cluster immediately, connecting as the migrator user there:
   ```bash
   MIGRATE_MONGODB_URI=<new cluster> go run ./cmd/ops maintenance on --message "Restoring service"
   ```
4. Continue with [restore.md](restore.md) **from step 4**, using the new cluster's URIs:
   - For `post-restore`, give the cutoff as T. Until a `--cutoff` flag is added, take a `cmd/backup` backup of the new cluster first and pass its id.
   - `recover-orders --since <T − 10 min>`.
5. Users and roles are restored with the cluster. Run `go run ./cmd/migrate roles --apply` anyway to confirm `gonextApp` matches the current code.
6. Record T, the restore duration and the data-loss window in the incident document.
