# Chaguzi Operational Guide

This guide walks through setting up Chaguzi locally and running a complete institutional election from start to finish.

---

## 1. Local Development Setup

### Prerequisites
- Go 1.23+ (`go version`)
- `templ` CLI (`go install github.com/a-h/templ/cmd/templ@v0.3.1020`)
- PostgreSQL 16+ (or Docker Desktop running `docker compose up -d`)
- Optional: Node.js 20+ (used by `internal/crypto/interop_test.go` to test browser/Go cryptography)

### Step-by-Step Local Run

1. Start PostgreSQL, Redis, and MinIO (if using Docker):
   ```powershell
   docker compose up -d
   ```
   Or point `DATABASE_URL` in `.env` to a local PostgreSQL 16/18 database you created (`CREATE DATABASE chaguzi;`).

2. Create `.env` from `.env.example` and configure your environment variables:
   - In local dev, `EMAIL_PROVIDER=console` and `STORAGE_PROVIDER=local` require no external accounts.
   - To send real verification emails during testing, set `EMAIL_PROVIDER=resend` (with `RESEND_API_KEY`) or `EMAIL_PROVIDER=brevo` (with `BREVO_API_KEY`).

3. Generate Go template files and run the test suite:
   ```powershell
   templ generate
   go test ./...
   ```

4. Start the server:
   ```powershell
   go run ./cmd/chaguzi
   ```
   On startup, Chaguzi automatically runs embedded SQL migrations (`internal/db/migrations/001` through `005`), initializes Row-Level Security policies and triggers, and starts the background PII purge worker.

---

## 2. Onboarding an Organization

1. Open `http://localhost:8080`.
2. Fill out **Register an Organization**:
   - **Organization Name:** e.g. `St. Andrew's Academy`
   - **Portal Slug:** lowercase URL slug, e.g. `st-andrews`
   - **Official Email Domain (optional):** e.g. `standrews.ac.ke`
   - **Administrator Name, Email, and Password** (minimum 8 characters)
3. You are redirected to `/o/st-andrews/admin/login`.
4. Sign in with your email and password, then enter the 6-digit 2FA security code sent to your email.

---

## 3. Running an Election (Step by Step)

### Phase 1: Configure in `DRAFT`
1. From the **Admin Control Panel**, click **New Election**.
   - Choose a title, URL slug (e.g. `guild-2026`), and eligibility mode:
     - `ROLL_ONLY`: only emails listed in your uploaded CSV can vote (recommended for real elections).
     - `HYBRID`: voter must be in the CSV *and* match your organization's email domain.
     - `DOMAIN_ONLY`: anyone with a verified `@yourdomain` email can vote.
   - To practice first, check **Mark as Sandbox Test Election**.
2. Click **Configure Ballot & Roll**:
   - **Add Categories:** Create whatever divisions fit your organization (e.g., *Executive Council*, *Faculty Representatives*, *Board of Directors*).
   - **Add Posts / Positions:** Inside each category, create posts. To restrict a post to a specific group (such as `group:pwd` or `faculty:computing`), enter those tags in **Required Eligibility Tags**.
   - **Add Candidates:** Upload JPEG/PNG photos (automatically resized and EXIF-stripped) along with department and motto.
   - **Import Voter Roll:** Upload a CSV file formatted as:
     ```csv
     email,full_name,tags
     jane@standrews.ac.ke,Jane Wanjiku,"faculty:computing; group:pwd"
     john@standrews.ac.ke,John Omondi,faculty:engineering
     ```

### Phase 2: Lock & Open
1. Before opening polls, invite any **Returning Officers** or **Read-Only Observers** from the **Team** page so duties are separated.
2. On the dashboard, click **Lock & Generate Keys**.
   - Chaguzi computes and saves the SHA-256 hash of your voter roll (`voter_roll_hash`).
   - Categories, positions, candidates, and the voter roll are now permanently frozen.
   - Per-position blind-signing keys and the election sealing key are generated.
3. Share the frozen voter-roll hash with observers/agents if needed, then click **Open Polls**.
4. Share the voter link (`/o/st-andrews/e/guild-2026`) with voters.

### Phase 3: Voting Day
- Voters open `/o/st-andrews/e/guild-2026`, enter their email, and enter the 6-digit OTP sent to their inbox.
- Each voter sees only the positions their tags qualify them for, selects candidates (or chooses **Abstain**), reviews their summary, and submits.
- They receive a **Ballot Vault Receipt Hash** confirming participation without exposing their choices.
- Administrators can monitor **Eligible Voters**, **Ballots Issued**, and **Turnout %**, plus inspect the **Audit Log** — candidate vote counts remain hidden until certification.

### Phase 4: Close & Certify
1. When voting time ends, click **Close Polls**.
   - Blind-signing private keys are immediately erased from the database so no new ballot tokens can ever be signed.
2. Click **Decrypt & Certify**.
   - Chaguzi unseals the ballots, shuffles them in memory, counts votes and abstentions, computes the `manifest_hash`, and publishes `/o/st-andrews/e/guild-2026/results`.
3. Download the official **Certified PDF** (`results.pdf`) and **Turnout CSV** (`turnout.csv`) for institutional records.
4. Once the configured PII retention period expires (default 30 days), the background purge worker clears raw voter emails and names while keeping the roll hash, tallies, and audit log intact.
