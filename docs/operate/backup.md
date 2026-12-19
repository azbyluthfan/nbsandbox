[Docs](../README.md) › [Operate](README.md) › Backup and restore

# Backup and restore

The commands use the `compose` function from [Operating nbsandbox](README.md).

Everything worth keeping is in two places: the **database** (spaces, each file's current version, runs, functions) and the **object store** (the contents of every file, run output and published version, each stored once). The host data folder holds only the working copies of runs that are active right now, so it isn't backed up.

With the bundled PostgreSQL and RustFS:

```bash
sudo scripts/backup.sh /var/backups/nbsandbox
```

It writes two files: `nbsandbox-<time>.dump`, a consistent snapshot of the database (`pg_dump`), and `objects-<time>.tar.gz`, the object store's volume. It's safe while nbsandbox runs. Copy the backups off the host.

Keep the deployment's own files too, which the script doesn't copy: `deploy/.env` (the passwords and keys), the settings file and `users.yaml` (`/etc/nbsandbox/` in the deployment guide). With connections on, `deploy/.env` holds `NBSANDBOX_CONNECTIONS_MASTER_KEY`, which encrypts every connection's stored secret: a backup without it can't read them. Store it apart from the backups, so whoever gets a backup doesn't also get the key.

With your own services instead, back up each with its own tools: a managed PostgreSQL with its snapshots or `pg_dump`, an S3 bucket with versioning or replication, Azure Blob Storage with soft delete or object replication.

## Restore

This replaces the current data. Back it up first if you might want it back (the command above).

1. Stop nbsandbox, and remove its database and object store volumes:
   ```bash
   compose down
   sudo docker volume rm nbsandbox_pgdata nbsandbox_objects
   ```
2. Create the stack without starting it (this makes empty volumes), and put the object store's files back:
   ```bash
   compose create
   sudo docker run --rm -i -v nbsandbox_objects:/data --entrypoint tar \
     postgres:17-alpine@sha256:3540c0362c809df084ffac0ae69fe794515f9de92692f02178bcdce0ef0302ac \
     -C /data -xzf - < /var/backups/nbsandbox/objects-<time>.tar.gz
   ```
3. Start PostgreSQL alone and restore the database:
   ```bash
   compose up -d --wait postgres
   compose exec -T postgres pg_restore -U nbsandbox -d nbsandbox --clean --if-exists < /var/backups/nbsandbox/nbsandbox-<time>.dump
   ```
4. Start nbsandbox: `compose up -d --wait`.

Runs that were active when the backup was taken end as `interrupted` when nbsandbox starts; everything else is as it was.

**Drilled on 2026-11-08** with the production Compose stack (`make prod-local`): a space with files in folders, a finished run with an artifact, a published function and a call; a backup; then a file deleted, another added and a run started; then the restore above. Afterwards every file (version and bytes), run (status, output, artifact, log, rendered notebook) and function version matched the backup exactly, the changes made after it were gone, and new runs, calls and uploads worked. Rehearse it on your own test host before relying on it.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · **Backup and restore** · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
