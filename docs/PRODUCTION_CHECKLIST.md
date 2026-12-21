# Production Launch Checklist & Registration Guide

Follow this guide to move Chaguzi from local development to a live, production-grade election platform.

---

## 1. Accounts & Services to Register

| Service | Why You Need It | Free / Starter Tier |
| --- | --- | --- |
| **Domain + Cloudflare DNS** | HTTPS, DDoS shielding, WAF, and `vote.yourdomain.com` | Cloudflare Free |
| **Cloudflare Turnstile** | Invisible anti-bot check on voter OTP requests & org registration | Free |
| **Supabase (or AWS RDS / Cloud SQL / Neon)** | Managed PostgreSQL 15–18 with automated backups & RLS support | Supabase Free/Pro |
| **Upstash Redis (or managed Redis)** | Shared OTP cache & rate limits across restarts and multiple instances | Upstash Free/Pay-as-you-go |
| **Brevo (Email + optional SMS)** | Sends 6-digit OTP verification codes; verify your sending domain (SPF/DKIM/DMARC) | Free (300 emails/day); upgrade for 4,000+ voter election days |
| **Backblaze B2 or Cloudflare R2** | Durable S3-compatible storage for candidate photos and avatars | R2 10 GB free / B2 free starter |
| **Compute Host** | Runs the Chaguzi Docker container (Oracle Cloud Free VM, Fly.io, Railway, Render, or VPS) | Oracle Always Free or low-cost Linux VM |

> **Important Brevo tip for real elections:** Do **not** rely on a personal `@gmail.com` sender on election day. Add and verify your own domain (e.g. `no-reply@vote.yourdomain.com`) in Brevo with **SPF**, **DKIM**, and **DMARC** DNS records so OTP codes land in school/corporate inboxes instead of spam. If using Brevo SMS, buy SMS credits and register/verify your `BREVO_SMS_SENDER` name (max 11 alphanumeric characters).

---

## 2. Generate Fresh Production Secrets

Run these once on your machine and store them safely in your password manager + host environment variables (never commit them to Git):

```bash
# SESSION_SECRET (64 hex chars)
openssl rand -hex 32

# KEY_ENCRYPTION_KEY (exact 64 hex chars = 32-byte AES-256 key)
openssl rand -hex 32

# OTP_PEPPER (64 hex chars)
openssl rand -hex 32

# SETUP_ACCESS_CODE (private onboarding code for verified institutions)
openssl rand -hex 16
```

> **Never rotate `KEY_ENCRYPTION_KEY` during an active election** — it decrypts stored election/position keys. Keep a secure offline backup of all secrets.

---

## 3. Exact Production Environment Variables

| Variable | Example Production Value | Notes |
| --- | --- | --- |
| `CHAGUZI_ENV` | `production` | Enables JSON logs, blocks `console` mailer, enforces secret length checks |
| `PORT` | `8080` | Internal listen port |
| `BASE_URL` | `https://vote.yourdomain.com` | Public HTTPS URL |
| `MEDIA_BASE_URL` | `https://media.yourdomain.com` | Public URL for R2/B2 media bucket |
| `MAINTENANCE_MODE` | `false` | Set `true` during DB migrations to show clean 503 page |
| `DATABASE_URL` | `postgres://...pooler.supabase.com:6543/postgres?sslmode=require` | Use Transaction Pooler (`:6543`) for app traffic; `:5432` for `pg_dump` |
| `DB_MAX_CONNS` | `30` | Adjust to `25–50` per instance based on DB plan |
| `REDIS_URL` | `rediss://default:...@...upstash.io:6379` | Use TLS `rediss://` in production |
| `SESSION_SECRET` | *(64 hex chars)* | Required, min 32 chars |
| `KEY_ENCRYPTION_KEY` | *(64 hex chars)* | Required, exact 32 bytes (64 hex) |
| `OTP_PEPPER` | *(64 hex chars)* | Required, min 32 chars |
| `SETUP_ACCESS_CODE` | *(private code)* | Gates `POST /setup` so only approved institutions can create workspaces |
| `COOKIE_SECURE` | `true` | Requires HTTPS |
| `TRUST_PROXY_HEADERS` | `true` | Enable when behind Cloudflare / Nginx / ALB |
| `ALLOWED_HOSTS` | `vote.yourdomain.com,www.yourdomain.com` | Blocks forged `Host` headers |
| `MAX_INFLIGHT_REQUESTS` | `1024` | App-layer DDoS bulkhead (`503` + `Retry-After` if saturated) |
| `VOTER_IP_RATE_LIMIT` | `1500` | Per-IP / 5 min (campus Wi-Fi NAT safe) |
| `EMAIL_PROVIDER` | `brevo` | Or `resend` (`console` is blocked in production) |
| `BREVO_API_KEY` | `xkeysib-...` | Brevo transactional API key |
| `BREVO_SMS_SENDER` | `Chaguzi` | Max 11 chars |
| `EMAIL_FROM` | `no-reply@vote.yourdomain.com` | Verified sender in Brevo |
| `EMAIL_FROM_NAME` | `Chaguzi Voting Portal` | Display name in inbox |
| `STORAGE_PROVIDER` | `s3` | Use `s3` for Cloudflare R2 or Backblaze B2 |
| `S3_BUCKET` | `chaguzi-media` | Bucket name |
| `S3_REGION` | `auto` | `auto` for R2; region code for B2 (e.g. `us-west-004`) |
| `S3_ENDPOINT` | `https://<account>.r2.cloudflarestorage.com` | S3-compatible endpoint URL |
| `S3_ACCESS_KEY` | *(access key)* | Write-scoped bucket credential |
| `S3_SECRET_KEY` | *(secret key)* | Bucket secret |
| `TURNSTILE_SITE_KEY` | `0x4AAA...` | Public widget key |
| `TURNSTILE_SECRET_KEY` | `0x4AAA...` | Private server-side verification key |
| `PII_PURGE_INTERVAL_MINUTES` | `60` | Background cleanup interval |

---

## 4. Pre-Election Day Checklist

1. **Test OTP delivery** on real Gmail, Outlook, and institutional student email accounts (plus SMS if enabled).
2. **Confirm `GET /readyz`** returns HTTP `200` with `"database": "ok"`, `"cache": "ok"`, `"email_provider": "brevo"`, `"storage_provider": "s3"`.
3. **Run one full practice/sandbox election** (marked as sandbox) from voter roll upload through results PDF download.
4. **Verify Brevo sending quota** covers at least **2×** your eligible voter count (retries + admin 2FA codes).
5. **Confirm daily encrypted `pg_dump` backups** are configured (see [MIGRATION_SUPABASE.md](./MIGRATION_SUPABASE.md)).
6. **Confirm CI pipeline** (`.github/workflows/ci.yml`) is green on `main`.
