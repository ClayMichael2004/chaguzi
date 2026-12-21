# Starting on Supabase & Migrating to Larger PostgreSQL (Zero Data Loss)

Chaguzi runs on standard **PostgreSQL (15–18)** with Row-Level Security (RLS), integrity triggers, and standard SQL migrations. You can launch on Supabase today and later move to AWS RDS, Google Cloud SQL, Neon, Oracle Cloud, or a self-hosted PostgreSQL cluster with **zero data loss** and **no application code changes**.

---

## 1. Runtime Compatibility Built Into Chaguzi

`internal/db/db.go` configures `pgx/v5` with:

```go
cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
```

This keeps all SQL queries strictly parameterized (safe against SQL injection) while disabling client-side named prepared-statement caching. That means Chaguzi works out of the box with:

- **Supabase Transaction Pooler (port `6543`, PgBouncer)**
- **Supabase Session Pooler / Direct connection (port `5432`)**
- **AWS RDS Proxy**, **Neon Pooled Endpoints**, and **direct PostgreSQL 15–18**

### Which Supabase URL to use where

| Purpose | Supabase Endpoint | Port |
| --- | --- | --- |
| Live app traffic (`DATABASE_URL`) | Transaction Pooler (`pooler.supabase.com`) | `6543` |
| Migrations & `pg_dump` backups | Direct / Session Pooler | `5432` |

> **Keep these secrets identical during any migration:** `KEY_ENCRYPTION_KEY`, `OTP_PEPPER`, and `SESSION_SECRET`. Changing `KEY_ENCRYPTION_KEY` makes encrypted election keys unreadable; changing `OTP_PEPPER` or `SESSION_SECRET` invalidates active admin sessions and pending OTP codes.

---

## 2. Zero-Data-Loss Cutover Procedure

### Step 1 — Pause writes cleanly

Set `MAINTENANCE_MODE=true` on your running Chaguzi app and restart/reload. Visitors and admins receive a clean **503 Maintenance** page while zero writes hit the database.

### Step 2 — Take a consistent binary dump from Supabase

Use the **Direct / Session Pooler URL (port `5432`)**, never the transaction pooler, for `pg_dump`:

```bash
pg_dump \
  --format=custom \
  --no-owner \
  --no-privileges \
  --schema=public \
  --file=chaguzi_backup.dump \
  "$SUPABASE_DIRECT_URL"
```

Verify the archive is readable before touching anything:

```bash
pg_restore --list chaguzi_backup.dump | head -n 40
```

### Step 3 — Prepare the target PostgreSQL database

Create an empty database and ensure the target role owns the `public` schema (and can enable RLS/triggers). Confirm PostgreSQL major version is equal to or newer than Supabase's PostgreSQL version.

### Step 4 — Restore atomically with `--disable-triggers`

```bash
pg_restore \
  --single-transaction \
  --no-owner \
  --no-privileges \
  --disable-triggers \
  --dbname="$TARGET_DATABASE_URL" \
  chaguzi_backup.dump
```

> **Why `--disable-triggers` is required:** Chaguzi installs database-level integrity triggers — `trg_ballots_open_only`, `trg_tallies_closed_only`, and `trg_manifests_closed_only` — to guarantee that no ballot can be inserted after voting closes and no tally can be written while voting is still open. During a bulk restore of historical `CERTIFIED` elections, those triggers would reject valid archived rows unless temporarily bypassed for the restore transaction.
>
> Immediately after `pg_restore` finishes, triggers and RLS policies are active again for all live traffic.

*(If your managed provider does not allow `--disable-triggers` for a non-superuser role, run migrations on the empty target first, restore with `session_replication_role = replica` only if permitted, or contact support for the migration window. AWS RDS `rds_superuser`, Google Cloud SQL, and self-hosted Postgres allow `--disable-triggers` via `session_replication_role` or schema restoration ordering.)*

### Step 5 — Verify row-count parity across all tables

Run this query on **both** Supabase and the new PostgreSQL database and confirm every count matches identically:

```sql
SELECT 'tenants' AS table_name, COUNT(*) FROM tenants
UNION ALL SELECT 'org_users', COUNT(*) FROM org_users
UNION ALL SELECT 'org_invitations', COUNT(*) FROM org_invitations
UNION ALL SELECT 'admin_sessions', COUNT(*) FROM admin_sessions
UNION ALL SELECT 'elections', COUNT(*) FROM elections
UNION ALL SELECT 'categories', COUNT(*) FROM categories
UNION ALL SELECT 'positions', COUNT(*) FROM positions
UNION ALL SELECT 'candidates', COUNT(*) FROM candidates
UNION ALL SELECT 'voters', COUNT(*) FROM voters
UNION ALL SELECT 'voter_token_issuances', COUNT(*) FROM voter_token_issuances
UNION ALL SELECT 'election_keys', COUNT(*) FROM election_keys
UNION ALL SELECT 'position_keys', COUNT(*) FROM position_keys
UNION ALL SELECT 'ballots', COUNT(*) FROM ballots
UNION ALL SELECT 'tallies', COUNT(*) FROM tallies
UNION ALL SELECT 'certified_manifests', COUNT(*) FROM certified_manifests
UNION ALL SELECT 'audit_logs', COUNT(*) FROM audit_logs
ORDER BY table_name;
```

### Step 6 — Verify RLS policies and integrity triggers are active

```sql
SELECT schemaname, tablename, policyname
FROM pg_policies
WHERE schemaname = 'public'
ORDER BY tablename, policyname;

SELECT tgname, tgrelid::regclass AS table_name, tgenabled
FROM pg_trigger
WHERE NOT tgisinternal
  AND tgname IN (
    'trg_ballots_open_only',
    'trg_tallies_closed_only',
    'trg_manifests_closed_only',
    'trg_position_keys_no_restore'
  )
ORDER BY tgname;
```

Every trigger listed should show `tgenabled = 'O'` (enabled).

### Step 7 — Switch `DATABASE_URL`, verify readiness & audit chain

1. Point `DATABASE_URL` to the new PostgreSQL instance (keep `KEY_ENCRYPTION_KEY`, `OTP_PEPPER`, and `SESSION_SECRET` identical).
2. Set `MAINTENANCE_MODE=false` and restart Chaguzi.
3. Confirm `GET /readyz` returns HTTP `200` with `"database": "ok"`.
4. Sign in to each organization's `/admin/audit` page and confirm the SHA-256 audit log chain verifies cleanly.
5. Keep the Supabase database intact as a read-only rollback snapshot for at least **7 days** before decommissioning.

---

## 3. Routine Backups & Media Portability

- **Automated daily backups:** Schedule `pg_dump --format=custom` to encrypted object storage (Backblaze B2 / S3 / R2) and test restoring to a staging database regularly.
- **Media files:** Candidate photos and avatars live behind `storage.ObjectStore` (`STORAGE_PROVIDER=s3` / Backblaze B2 / Cloudflare R2), completely independent of PostgreSQL, so migrating the database never requires moving or re-uploading images.
