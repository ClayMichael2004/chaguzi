# Chaguzi Operations, Security & Election-Day Runbook

This runbook documents how to operate Chaguzi safely during institutional and high-assurance elections: reading logs without breaking voter anonymity, hardening PostgreSQL in production, running safe migrations, and handling feature rollouts and maintenance windows.

---

## 1. Election-Day Observability & Incident Tracing

When `CHAGUZI_ENV=production`, Chaguzi emits structured JSON logs via Go's `log/slog` to `stdout`. Every HTTP response carries an `X-Request-ID` header (reusing a validated upstream `X-Request-ID` or `CF-Ray` when present).

### Standard Log Fields
| Field | Description |
| :--- | :--- |
| `time` | UTC timestamp (RFC 3339) |
| `level` | `INFO` (2xx/3xx), `WARN` (4xx), `ERROR` (5xx, panics, DB/delivery failures) |
| `msg` | Event identifier (`http_request`, `http_panic_recovered`, `template_render_failed`, `pii_retention_sweep_failed`, etc.) |
| `request_id` | Exact reference code displayed to the user on any branded error page |
| `method` / `path` | HTTP method and route path (sanitized on anonymous routes) |
| `status` / `duration_ms` | HTTP status code and total handler time in milliseconds |

### Privacy Guarantee on Voting Endpoints
For `/ballot/cast` and `/receipt`, `StructuredLogger` logs **only** `request_id`, `method`, sanitized `route` (`/ballot/cast` or `/receipt`), `status`, and `duration_ms`. Caller IP, cookies, `User-Agent`, query strings, and ballot receipt hashes are **never** written to logs.

### Tracing an Incident During an Election
1. Ask the voter or staff member for the **Support Reference Code** shown on their error page (or inspect `X-Request-ID` in browser DevTools).
2. Filter your log aggregator (Loki, Datadog, CloudWatch, journald) by `request_id="<code-from-user>"`.
3. Inspect the paired error record (`http_panic_recovered`, `portal_list_positions_failed`, `template_render_failed`, etc.) to see the exact failing subsystem and timestamp.
4. Monitor `GET /healthz` (process liveness) and `GET /readyz` (PostgreSQL + Redis readiness JSON; returns `503` without leaking internal errors if degraded).

---

## 2. Production Database Hardening

Chaguzi enforces multi-tenant isolation and election integrity inside PostgreSQL itself (`FORCE ROW LEVEL SECURITY` + lifecycle/immutability triggers). Application code alone is not trusted as the sole boundary.

### Required Role Separation
1. **Application role (`chaguzi_app`):**
   - Must be created with `NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS`.
   - If the app connects as a superuser or role with `BYPASSRLS`, PostgreSQL silently skips RLS policies. Verify after provisioning:
     ```sql
     SELECT rolname, rolsuper, rolbypassrls FROM pg_roles WHERE rolname = 'chaguzi_app';
     -- Expected: rolsuper = f, rolbypassrls = f
     ```
2. **Migration role (`chaguzi_migrator`):**
   - Owns schema objects and runs `chaguzi --migrate-only` during deployments only; credentials are not mounted in the running web container.
3. **Transport & Backups:**
   - Enforce TLS with `sslmode=verify-full` and restrict ingress via private VPC/firewall rules (never expose port `5432` to the public internet).
   - Enable automated daily backups plus continuous WAL archiving for point-in-time recovery (PITR). Test restores to an isolated staging database before every election cycle.
   - Verify triggers remain intact before opening polls:
     ```sql
     SELECT tgname, tgrelid::regclass
     FROM pg_trigger
     WHERE tgname LIKE 'trg_%'
     ORDER BY tgrelid::regclass::text, tgname;
     ```

### Key Database Invariants (Migrations `004`–`008`)
- `trg_ballots_open_only`: Ballots can only be inserted while `elections.status = 'OPEN'`.
- `trg_ballots_no_update_delete`: Ballots are strictly append-only.
- `trg_audit_logs_no_update_delete`: Audit ledger is strictly append-only.
- `trg_categories_draft_only`, `trg_positions_draft_only`, `trg_candidates_draft_only`: Frozen once an election leaves `DRAFT`.
- `trg_voters_policy`: Additions/deletions blocked after `DRAFT` (except `DOMAIN_ONLY` inserts during `OPEN`); voter rows cannot be reparented across tenants/elections.
- `trg_position_keys_no_restore`: Wiped RSA blind-signing private keys can never be restored.
- `trg_tallies_closed_only`, `trg_manifests_closed_only`: Results can only be written while `CLOSED`; permanently frozen after `CERTIFIED`.
- `trg_elections_lifecycle`: Strictly forward-only state machine (`DRAFT -> LOCKED -> OPEN -> CLOSED -> CERTIFIED -> ARCHIVED`).

---

## 3. Safe Zero-Downtime Migrations

Chaguzi embeds SQL migrations (`001`–`008`) inside the binary and guards execution with PostgreSQL session advisory lock `7241982341`, preventing race conditions when multiple instances start concurrently.

1. **Always use Expand-and-Contract:**
   - *Release 1 (Expand):* Add nullable columns, new tables, or `CREATE INDEX IF NOT EXISTS` while keeping compatibility with the previous binary.
   - *Release 2 (Switch):* Deploy new application code that writes and reads the new schema.
   - *Release 3 (Contract):* Drop obsolete columns in a later window after confirming rollback is no longer needed.
2. **Pre-deploy step:** Run `./chaguzi --migrate-only` as a single init job using the migrator role before rolling out new application containers.
3. **Never edit an applied migration file:** Always create a new numbered forward migration (e.g., `009_description.sql`).
4. **Rollback:** Because Chaguzi migrations are forward-only and transactional per file, roll back by deploying the previous binary (compatible under expand-and-contract) or restoring from PITR in catastrophic scenarios.

---

## 4. Feature Rollouts, Maintenance & Freeze Policy

### Election-Window Freeze Policy
- **Hard Freeze:** Do **not** deploy schema migrations, cryptographic changes, auth changes, or major UI changes while any high-stakes election is in `LOCKED` or `OPEN` status.
- Run changes first on a staging environment and verify with a Practice / Test Election (`is_sandbox = true`) and full automated CI (including `go test -race ./...` on Linux).

### Planned Maintenance Mode
Set `MAINTENANCE_MODE=true` and restart/reload instances to gracefully pause traffic:
- Returns branded **HTTP 503 Scheduled Maintenance** (or JSON `503` for API callers) with `Retry-After: 300`.
- Keeps `/healthz`, `/readyz`, and `/static/` available so load balancers and monitoring stay accurate.
- Set `MAINTENANCE_MODE=false` once maintenance finishes and `/readyz` reports `{"status":"ready"}`.

### Recommended Production Rollout Order
1. Take a verified PostgreSQL snapshot / confirm PITR freshness.
2. Confirm `EMAIL_PROVIDER` (`resend` or `brevo`), `REDIS_URL`, `SESSION_SECRET` (>= 32 chars), `KEY_ENCRYPTION_KEY` (32-byte AES-256 hex), and `OTP_PEPPER` (>= 32 chars).
3. Run `./chaguzi --migrate-only` with `chaguzi_migrator`.
4. Roll out new containers via blue/green or canary deployment (`5% -> 25% -> 100%`) gated on `GET /readyz` returning `200` and zero spike in `5xx` logs.
5. Keep Cloudflare WAF/rate limiting active in front of the origin for L3/L4/L7 DDoS protection.
