# Chaguzi

Chaguzi is a multi-tenant e-voting platform for schools, universities, SACCOs, clubs, and organizations.

Each institution gets an isolated workspace where administrators set up their own categories, positions, candidates, and voter rolls. Voters do not create accounts or remember passwords: they enter their institutional email, verify a 6-digit one-time code, vote on the positions they qualify for, and submit an anonymous sealed ballot.

## What Chaguzi Does

- **Multi-institution isolation:** Multiple schools or organizations share one server while PostgreSQL Row-Level Security and tenant-scoped foreign keys keep each organization's data strictly separate.
- **Passwordless voter verification:** Voters verify using a 6-digit email code (sent via Resend, Brevo, or the local console logger during development).
- **Eligible-only ballots:** Positions can be open to everyone or restricted by voter-roll tags (for example, `faculty:computing` or `group:pwd`). Eligibility is checked on the server, not in the browser.
- **Anonymous, non-linkable voting:** Chaguzi uses blind-signed tokens (RFC 9474) and encrypted ballots (ECIES P-256 + AES-256-GCM). Even a database administrator cannot tell which voter picked which candidate.
- **Strict election lifecycle:** Administrators have full freedom to edit categories, posts, candidates, and voter lists while an election is in `DRAFT`. Once `LOCKED`, configuration freezes, cryptographic keys are generated, and votes can never be edited or wiped.
- **Role separation:** Organizations separate duties between Owners, Returning Officers, and Read-Only Observers.
- **Official results and audit log:** When polls close, signing keys are permanently wiped. Results are decrypted, shuffled, tallied, and exported as a signed PDF or formula-safe CSV, backed by a SHA-256 hash-chained audit log.

## Tech Stack

- **Backend:** Go (`net/http`), `pgx/v5`, `cloudflare/circl`, `go-redis/v9`, `aws-sdk-go-v2`, `codeberg.org/go-pdf/fpdf`
- **Database & Cache:** PostgreSQL 16+ (Row-Level Security, triggers, composite foreign keys) and Redis 7+ (with an in-memory fallback for local dev)
- **Frontend:** `templ` server-rendered HTML templates, plain CSS (`web/static/css/style.css`), minimal vanilla JavaScript (`app.js`, `ballot-crypto.js`, `ballot-booth.js`)
- **Email:** Pluggable `EmailSender` supporting Resend, Brevo, and console logging
- **Media Storage:** S3-compatible client supporting Cloudflare R2, Backblaze B2, MinIO, and local disk fallback

## Quick Start (Local Development)

1. Start PostgreSQL, Redis, and MinIO (or point `.env` at an existing PostgreSQL instance):

```powershell
docker compose up -d
```

2. Copy `.env.example` to `.env` and load the environment variables:

```powershell
copy .env.example .env
```

3. Generate templates, run tests, and start the server:

```powershell
templ generate
go test ./...
go run ./cmd/chaguzi
```

4. Open `http://localhost:8080` in your browser to register your first organization. In development (`EMAIL_PROVIDER=console`), 6-digit OTP codes are printed as masked events in the terminal or captured by tests. For real inbox testing, set `EMAIL_PROVIDER=resend` or `EMAIL_PROVIDER=brevo`.

## Documentation

- [CONCEPTS.md](CONCEPTS.md) — Plain-English explanation of every technical, cryptographic, and database idea used in Chaguzi.
- [GUIDE.md](GUIDE.md) — Step-by-step operational manual from local setup to running a live institutional election.
- [SECURITY.md](SECURITY.md) — Threat model, data protection rules, and privacy retention policy.
- [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) — Free-tier production deployment guide using Oracle Cloud Always Free, Cloudflare Tunnel/WAF/R2/Turnstile, Resend/Brevo, and Backblaze B2 backups.
