# Security Policy and Threat Model

Chaguzi is built to protect two properties that normally conflict in software systems: **eligibility integrity** (only authorized voters vote, and at most once) and **ballot secrecy** (nobody can link a voter to their choices).

---

## 1. Threat Model & Mitigations

| Threat | Defense in Chaguzi |
|---|---|
| **Cross-school data leak** (School A reads or votes in School B) | PostgreSQL Row-Level Security (`FORCE ROW LEVEL SECURITY`) keyed by `SET LOCAL app.current_tenant_id`, composite `(tenant_id, ...)` foreign keys across all tables, tenant-scoped session cookies, and `tenants/{tenant_id}/...` object prefixes. |
| **Admin tampering mid-election** (editing candidates, stuffing voter roll, wiping votes) | PostgreSQL triggers block edits to `categories`, `positions`, `candidates`, and `voters` once `status != 'DRAFT'`. Status transitions are forward-only. There is no "reset votes" feature. |
| **Post-close ballot stuffing** | When polls move `OPEN -> CLOSED`, all `position_keys.rsa_private_enc` blind-signing private keys are wiped from PostgreSQL. Even a database administrator cannot forge valid ballot tokens afterward. |
| **Early peeking at live results** | Every ballot is encrypted client-side with the election's P-256 public key (ECIES + AES-256-GCM) before hitting the server. Only turnout counts are available while `OPEN`. |
| **Voter-to-ballot correlation** | Per-position RFC 9474 RSA blind signatures unlink identity verification (`/ballot/issue-tokens`) from ballot casting (`/ballot/cast`). `/ballot/cast` runs through `AnonymousCastGuard` (strips cookies, IP headers, User-Agent, Referer), and the `ballots` table has no `voter_id` and no `created_at` column. |
| **Double voting or race conditions** | `voters.token_issued` is checked and updated with `SELECT ... FOR UPDATE` inside a single transaction, and `ballots` enforces `UNIQUE(tenant_id, position_id, token_hash)`. Network drops on `/issue-tokens` are handled idempotently using `blinded_msg_hash`. |
| **Ineligible voter accessing restricted seats** | Eligibility tags live on the server-side `voters` table, not in client forms. Per-position RSA blind keys ensure a voter without the required tag cannot obtain a valid blind signature for that seat. |
| **Voter roll enumeration via OTP form** | `RequestVoterOTP` returns the same generic message and opaque challenge cookie whether an email is on the roll, unlisted, or already voted. |
| **OTP brute forcing & email bombing** | 6-digit codes come from `crypto/rand`, are stored as HMAC-SHA256 digests with a server pepper, expire after 10 minutes, lock out after 5 invalid attempts, and are rate-limited by IP and email. Optional Cloudflare Turnstile blocks automated scripts. |
| **XSS, SQLi, CSRF, malicious media** | `templ` auto-escaping, strict per-request CSP nonces, zero inline JS handlers, 100% parameterized `pgx` SQL, signed `SameSite=Strict` CSRF tokens + `Sec-Fetch-Site` checks, SVG rejection, JPEG re-encoding (strips EXIF), and CSV formula neutralization. |
| **Audit log tampering** | `audit_logs` is protected by `BEFORE UPDATE OR DELETE` database triggers and an append-only SHA-256 hash chain verified live on `/admin/audit`. |

---

## 2. Privacy & Data Retention Policy (KDPA / GDPR Aligned)

- **Data Minimization:** Voter records store only email, optional display name, and eligibility tags. Ballot records store zero personal data.
- **No PII in Application Logs:** Mail logs mask email addresses (`al***@school.ac.ke`). Anonymous `/ballot/cast` requests strip client IP and browser metadata before processing.
- **Automated Post-Certification Purge:** Each election specifies `pii_retention_days` (default 30 days). After certification and the retention period elapse, `PurgeService` clears `voters.email_plain` and `voters.full_name` while keeping `email_hash`, `voter_roll_hash`, turnout totals, certified tallies, and the audit chain intact.

---

## 3. Production Secret Checklist

Before running `CHAGUZI_ENV=production`:
1. Generate independent random 32+ byte secrets for `SESSION_SECRET`, `KEY_ENCRYPTION_KEY` (64 hex chars), and `OTP_PEPPER`.
2. Never reuse `.env.example` keys in production.
3. Enforce `COOKIE_SECURE=true` and `TRUST_PROXY_HEADERS=true` when behind Cloudflare.
4. Restrict PostgreSQL network access to private subnet / localhost only and enable TLS (`sslmode=require`) if crossing hosts.
5. Configure automated encrypted `pg_dump` backups to an off-host vault such as Backblaze B2.
