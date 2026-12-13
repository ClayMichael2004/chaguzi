# Concepts and System Design

This document explains how Chaguzi works in plain language, why each piece was built the way it was, and what problem each rule solves.

---

## 1. Why Go + PostgreSQL + templ Instead of Flask + SQLite

An earlier prototype used Python (Flask) with SQLite and M-Pesa pay-per-vote. That worked for a single awards event, but institutional elections (schools, universities, SACCOs, associations) have very different requirements:

- **One person, one vote:** Institutional elections cannot allow buying extra votes or resetting tallies mid-election.
- **Traffic bursts:** When a university opens polls at 8:00 AM, thousands of students open the same page at once. Go handles thousands of concurrent connections in tens of megabytes of memory, and PostgreSQL handles concurrent row locks cleanly where SQLite locks the whole database file.
- **Single-language templates:** `templ` compiles HTML templates directly into Go functions. Missing fields fail at compile time instead of crashing in front of voters, and HTML output is escaped automatically.
- **Lightweight pages on campus Wi-Fi:** Server-rendered HTML plus small vanilla JavaScript files keep pages small so students on slow mobile connections can load the ballot quickly.

---

## 2. Keeping Schools Strictly Separate (Multi-Tenancy)

If ten schools use Chaguzi at the same time, School A must never see School B's candidates, voters, or results. Instead of relying on developers remembering to add `WHERE tenant_id = ...` to every SQL query, Chaguzi enforces isolation inside PostgreSQL itself:

1. **Tenant Resolution:** Every organization URL begins with `/o/{org-slug}/...` (or uses its own subdomain). Middleware loads that organization before any handler runs.
2. **Row-Level Security (RLS):** Every table holding organization data has a `tenant_id` column and a PostgreSQL policy requiring `tenant_id = current_setting('app.current_tenant_id')`. At the start of every database transaction, `WithTenantTx` sets `app.current_tenant_id` locally for that transaction only. Even if a SQL query forgot a `WHERE` clause, PostgreSQL refuses to return another school's rows.
3. **Composite Foreign Keys:** Links between tables (for example, connecting a candidate to a position, or a ballot to a candidate) include `tenant_id` in the foreign key itself. It is structurally impossible for a ballot in School A to point to a position in School B.
4. **Scoped Cookies and Storage Paths:** Admin cookies only work on `/o/{org-slug}`, voter cookies only work on `/o/{org-slug}/e/{election-slug}`, and uploaded images are stored under `tenants/{tenant_id}/...`.

---

## 3. Passwordless Email + OTP Verification

Voters rarely remember passwords they create once a year for an election. Skipping passwords increases turnout, as long as three common traps are handled:

1. **Email Domain vs. Voter Roll:** Having an `@school.ac.ke` email does not always prove voting eligibility (lecturers, staff, and alumni often keep school addresses, while some high schools or SACCOs do not issue school emails at all). Chaguzi supports three modes per election:
   - `ROLL_ONLY` (recommended): Only emails imported in the CSV voter roll can vote.
   - `DOMAIN_ONLY`: Any verified email matching the organization's domain can vote.
   - `HYBRID`: The email must match both the domain and the voter roll.
2. **Anti-Enumeration:** If an outsider types random emails to guess who is enrolled, Chaguzi always responds with the same neutral screen ("If that email is eligible and has not voted, a code was sent"). It never confirms or denies whether an email is on the list.
3. **OTP Hygiene:** Verification codes are 6-digit numbers generated with `crypto/rand`, stored as keyed `HMAC-SHA256` hashes (never plaintext, never inside cookies), expire in 10 minutes, lock out after 5 wrong guesses, and are rate-limited by both IP address and email address.

---

## 4. Separating Eligibility From Identity (Server-Side Tags)

Some elections have seats meant only for specific groups, such as a Faculty Representative or a Persons with Disabilities (PWD) Representative.

Trusting a checkbox on the voter's screen ("I confirm I am a PWD voter") is insecure because anyone can click it or edit the request. Instead, eligibility tags (`faculty:computing`, `group:pwd`, `year:3`) are attached to each voter row when the Returning Officer uploads the voter roll CSV in `DRAFT`.

After a voter verifies their email OTP, the server checks their tags against each position's `required_tags` and builds a personalized ballot showing only the seats they qualify for. When they request blind tokens, the server checks those tags again before signing.

---

## 5. True Ballot Secrecy and One-Person-One-Vote

Voting systems face a core tension: you must know *who* voted so nobody votes twice, yet nobody (not admins, not database owners, not the server operator) should ever know *how* a person voted.

Simply deleting `voter_id` from the `votes` table is not enough. If `voters` records `voted_at = 10:04:12` and `votes` records `created_at = 10:04:12`, anyone inspecting the database can match timestamps and de-anonymize voters.

Chaguzi solves this in four steps:

### Step A: Per-Position Blind Signatures (RFC 9474)
When the voter clicks **Confirm & Cast Ballot**, their browser generates a random 32-byte token for each position they are voting in, scrambles ("blinds") each token mathematically using that position's RSA public key, and sends only the blinded numbers to `/ballot/issue-tokens`.

The server checks that the voter has not already been issued tokens, marks `voters.token_issued = true` inside a row-locked transaction, signs the blinded numbers with each position's private key, and returns the blind signatures. Because the tokens were blinded, the server never sees the real tokens.

If the voter's Wi-Fi drops right before the response reaches their phone, they can retry with the exact same blinded values during their active session (`voter_token_issuances` caches the response idempotently) without losing their vote or being allowed to mint a second set of tokens.

### Step B: Unblinding and Anonymous Casting
The voter's browser mathematically removes the blinding factor ("unblinds") to obtain valid RSA signatures on the real random tokens. It then posts `(position_id, token, signature, sealed_ballot)` to `/ballot/cast` using `credentials: 'omit'` (no cookies).

The `/ballot/cast` endpoint runs behind `AnonymousCastGuard`, which strips cookies, IP headers, `User-Agent`, and `Referer` before the handler runs. The database `ballots` table has **no `voter_id`, no `email`, and no `created_at` column**. Each ballot is checked for a valid RSA signature and a unique `token_hash` so no token can be replayed.

### Step C: Sealed Ballots Until Close
Before leaving the browser, each choice is encrypted with the election's P-256 public key using ECDH + HKDF-SHA256 + AES-256-GCM (`ballot-crypto.js`). While polls are open, nobody can read individual ballots or view live candidate totals—only overall turnout (`token_issued` count) is visible.

### Step D: Key Destruction and Shuffled Tallying
The moment polls move from `OPEN` to `CLOSED`, Chaguzi wipes all `position_keys.rsa_private_enc` values from the database. Without those signing keys, nobody—not even a server administrator—can mint new valid ballot tokens after polls close.

During certification, the server unseals the ballots, shuffles them in memory with `crypto/rand` so insertion order cannot leak anything, counts votes and explicit abstentions, hashes the final totals into a `manifest_hash`, and publishes the certified results.

---

## 6. Strict Election State Machine

Administrators have complete freedom to add categories, posts, candidates, photos, and voters in `DRAFT`. Once an election moves forward, database triggers (`004_rls_and_guards.sql`) reject backwards steps or late edits:

- **`DRAFT`**: Full freedom to create/edit/delete categories, positions, candidates, settings, and voter roll rows.
- **`LOCKED`**: Voter roll is hashed with SHA-256 (`voter_roll_hash`), sealing/signing keys are created, and ballot config + voter list are frozen.
- **`OPEN`**: Verified voters can obtain blind tokens and cast sealed ballots.
- **`CLOSED`**: Blind-signing keys are destroyed; no more ballots can enter the box.
- **`CERTIFIED`**: Tallies, turnout, and PDF/CSV reports are published.
- **`ARCHIVED`**: Post-election state after voter PII has been purged.

There is no "Reset Votes" button. To test an election setup, admins create a `Sandbox Test Election`, which is visibly badged `SANDBOX TEST`.

---

## 7. Web Security Defenses (XSS, SQLi, CSRF, Media Uploads)

- **SQL Injection:** Every database query uses bound parameters (`$1, $2, ...`) via `pgx/v5`. User input is never concatenated into SQL strings.
- **Cross-Site Scripting (XSS):** `templ` auto-escapes all values, `templ.Raw` is never used on input, zero inline `onclick`/`onsubmit`/`onerror` attributes exist in templates, and every response carries a strict `Content-Security-Policy` blocking inline scripts and `object`/`frame` embeds.
- **CSRF:** All state-changing forms and fetch calls carry a signed synchronizer CSRF token matching an `HttpOnly; SameSite=Strict` cookie plus `Sec-Fetch-Site` checks. Only `/ballot/cast` is exempt because it carries no cookies or ambient session credentials.
- **Image Uploads:** SVG uploads are blocked (SVGs can execute embedded `<script>` tags). Accepted JPEG/PNG/GIF files are decoded in Go, resized to at most 512x512, and re-encoded as clean JPEG—stripping all EXIF metadata (like phone GPS coordinates) and neutralizing polyglot payloads.
- **CSV Formula Injection:** Exported turnout CSVs neutralize leading `=`, `+`, `-`, `@` characters so spreadsheet programs cannot execute formulas when opened.
- **Pure-Go PDF Reports:** Official PDF reports are built directly in Go from structured database values (`go-pdf/fpdf`), avoiding headless browsers and Server-Side Request Forgery (SSRF) risks.
