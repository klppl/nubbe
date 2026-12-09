---
title: Backup and restore
nav_order: 13
---

# Backup and restore

## Take a coordinated snapshot

1. Stop `nubbed` gracefully and stop all other writers, including maintenance
   commands. Leave them stopped until the database and files are copied.
2. Record the Nubbe version and the configured paths. Back up the configuration
   and referenced certificates, keys and external plugin files. Record file
   ownership and permissions so that you can reproduce them on restore.
3. Back up the database into a new, private snapshot directory. With SQLite,
   substitute your database path and a fresh destination below. Run the
   integrity check against the resulting copy and expect `ok`.

   ```sh
   umask 077
   sqlite3 /var/lib/nubbe/main.db "VACUUM INTO '/secure/snapshot/main.db';"
   sqlite3 /secure/snapshot/main.db 'PRAGMA integrity_check;'
   ```

   With PostgreSQL, use a libpq service configured for Nubbe's database and
   credentials supplied through your usual PostgreSQL credential mechanism.
   Record the database owner and any roles or grants that your deployment needs.

   ```sh
   umask 077
   pg_dump --dbname=service=nubbe --format=custom --file=/secure/snapshot/main.dump
   pg_restore --list /secure/snapshot/main.dump
   ```

4. Copy the complete directory configured by `message-store fs` and the
   directory configured by `file-upload fs`, if enabled. Preserve directory
   structure, ownership and permissions, for example with `cp -a`. Chat history
   in `message-store db` is part of the database snapshot. In-memory history and
   messages buffered in the upstream engine are transient.
5. Restart the writers once all copies finish. Store the snapshot with restricted
   permissions since it contains credentials, chat logs and uploaded files.

SQLite `VACUUM INTO` can also take a consistent database-only snapshot while
Nubbe is running. Use the stopped-daemon procedure when the snapshot needs to
agree with filesystem history, uploads or configuration.

## Restore

1. Stop the destination daemon and disable automatic restarts. Keep the existing
   database and directories intact as a rollback copy.
2. For SQLite, copy the snapshot database to a fresh path with no pre-existing
   SQLite journal, WAL or shared-memory files. For PostgreSQL, create an empty
   database owned by the Nubbe role and restore through a service configuration
   pointing to that database. Run under the intended owner or a role allowed to
   become that owner.

   ```sh
   pg_restore --dbname=service=nubbe_restore --exit-on-error --single-transaction \
     --no-owner --no-acl /secure/snapshot/main.dump
   ```

   Reapply any deployment-specific grants.
3. Restore the filesystem directories from the same snapshot into empty
   destinations. Restore the config and referenced files, update paths and
   database connection settings, and verify that the daemon's service account
   has the original access. To preserve upload URLs, preserve the public URL and
   its routing.
4. Start Nubbe. Verify that an account can sign in, see its networks and read
   restored history. If uploads were enabled, check a known upload URL. For a
   restore rehearsal, use separate listeners and storage and isolate outbound
   IRC traffic so the rehearsal cannot connect as production users.
