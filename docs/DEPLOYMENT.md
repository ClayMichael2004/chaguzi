# Production Deployment Guide (Zero-Cost Launch Stack)

This guide covers deploying Chaguzi for $0/month infrastructure cost using **Cloudflare** at the edge and **Oracle Cloud Always Free** for compute and PostgreSQL, with **Resend** or **Brevo** for OTP emails and **Backblaze B2** for off-host encrypted database backups.

---

## Architecture

```
Voters & Admins
       |
  [ Cloudflare ]  (DNS, WAF, DDoS, Turnstile, R2 Media CDN)
       |  Outbound encrypted Cloudflare Tunnel (zero open inbound ports on OCI)
       v
[ Oracle Cloud ARM64 VM(s) ]
  - chaguzi Go binary (linux/arm64)
  - Redis 7
  - PostgreSQL 16+ (with Row-Level Security)
       |
       +---> Resend or Brevo (HTTPS port 443 for OTP emails)
       +---> Cloudflare R2 (Candidate photos & avatars, S3 API)
       +---> Backblaze B2 (Scheduled encrypted pg_dump backups)
```

---

## 1. Oracle Cloud Always Free Setup

1. Create an Oracle Cloud account and **upgrade to Pay-As-You-Go (PAYG)** with a $1 budget alert. Staying within Always Free limits (`4 ARM64 OCPUs`, `24 GB RAM`, `200 GB block storage`, `10 TB/month` egress) keeps your bill at $0 while preventing idle-VM reclamation and unlocking ARM capacity.
2. Launch an Ubuntu 24.04 `VM.Standard.A1.Flex` instance (or split into two VMs: App+Redis in one subnet, PostgreSQL in a private subnet).
3. Keep all inbound firewall ports closed except SSH from your IP (Cloudflare Tunnel handles all public HTTP/HTTPS traffic outbound).
4. Install PostgreSQL 16+ and Redis 7+:
   ```bash
   sudo apt update && sudo apt install -y postgresql redis-server age
   sudo -u postgres createuser -P chaguzi
   sudo -u postgres createdb -O chaguzi chaguzi
   ```

---

## 2. Cloudflare (DNS, Tunnel, R2, Turnstile)

1. **DNS & SSL:** Add your domain (e.g., `chaguzi.app`) to Cloudflare Free. Set SSL/TLS mode to **Full (Strict)** and enable **Bot Fight Mode** + rate-limiting rules on `/o/*/request-otp` and `/o/*/admin/login`.
2. **Cloudflare Tunnel (`cloudflared`):**
   - Create a tunnel in Cloudflare Zero Trust pointing `chaguzi.app` -> `http://127.0.0.1:8080`.
   - Install and run `cloudflared` as a systemd service on your OCI VM. No port 80/443 needs to be exposed on your OCI Security List.
3. **Cloudflare R2 (Media Storage):**
   - Create an R2 bucket (e.g., `chaguzi-media`) and attach a custom domain `media.chaguzi.app`.
   - Create an R2 API token (`Access Key` + `Secret Key`) and set:
     - `STORAGE_PROVIDER=s3`
     - `S3_BUCKET=chaguzi-media`
     - `S3_ENDPOINT=https://<account-id>.r2.cloudflarestorage.com`
     - `S3_REGION=auto`
     - `MEDIA_BASE_URL=https://media.chaguzi.app`
   - *(Alternatively, use Backblaze B2 directly with its S3 endpoint — `STORAGE_PROVIDER=s3` works with both.)*
4. **Cloudflare Turnstile (Anti-Bot):**
   - Create a Turnstile widget for your domain and set `TURNSTILE_SITE_KEY` and `TURNSTILE_SECRET_KEY`.

---

## 3. Transactional OTP Email (Resend or Brevo)

Oracle Cloud blocks outbound port 25, so Chaguzi uses HTTPS APIs on port 443.

1. Add a dedicated sending subdomain such as `mail.chaguzi.app` in **Resend** (recommended for sub-2-second OTP inbox placement) or **Brevo**.
2. Publish the **SPF**, **DKIM**, and **DMARC** DNS records provided in Cloudflare DNS.
3. Configure `.env`:
   ```env
   EMAIL_PROVIDER=resend
   RESEND_API_KEY=re_xxxxxxxxx
   EMAIL_FROM=no-reply@mail.chaguzi.app
   EMAIL_FROM_NAME=Chaguzi Voting Portal
   ```

---

## 4. Build and Run the Go Binary on ARM64

Build natively on the OCI ARM64 VM (or cross-compile from any machine with `GOOS=linux GOARCH=arm64`):

```bash
templ generate
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /usr/local/bin/chaguzi ./cmd/chaguzi
```

Run under systemd (`/etc/systemd/system/chaguzi.service`) with `/etc/chaguzi/.env` (`chmod 600`), `CHAGUZI_ENV=production`, `COOKIE_SECURE=true`, and `TRUST_PROXY_HEADERS=true`.

---

## 5. Automated Encrypted Backups to Backblaze B2

Never rely on a single cloud VM for live election records. Schedule a cron/systemd timer every 30 minutes during active elections (and daily otherwise) to dump PostgreSQL, encrypt with `age` or `gpg`, and upload to a private Backblaze B2 bucket:

```bash
pg_dump "$DATABASE_URL" | gzip | age -r <public-key> > chaguzi-$(date -u +%Y%m%dT%H%M%SZ).sql.gz.age
```

Because Chaguzi uses standard Go, PostgreSQL, and S3-compatible storage, you can restore and launch on any other Linux VPS in minutes.
