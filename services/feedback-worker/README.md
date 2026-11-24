# Kong Feedback & Crash Report Relay (Cloudflare Worker)

Stateless, zero-database relay that accepts redacted feedback and crash reports from Kong clients (**macOS, iOS, and iPadOS**) and writes them into a **private GitHub repository's Issues**.

- **Zero backend maintenance**: no database, KV, R2, or server to patch.
- **Private by default**: client binaries never receive a GitHub token and never learn the private repo URL.
- **Automatic crash dedup**: repeated crashes sharing the same `crash_signature` append a comment to the existing open crash issue instead of creating duplicates.
- **Built-in handled tracking**: closing an issue (with a fix comment) automatically marks it handled in `./script/check-feedback.py`.

---

## 3-Step One-Time Setup

### 1. Create a private GitHub repository for feedback & crashes

```bash
gh repo create kilingzhang/kong-feedback --private --description "Private Kong user feedback and crash reports"
```

Create a GitHub **Fine-grained Personal Access Token** scoped **only** to `kilingzhang/kong-feedback` with permission:
- **Issues**: Read and write

### 2. Deploy the Cloudflare Worker

```bash
cd services/feedback-worker
NODE_EXTRA_CA_CERTS=/etc/ssl/cert.pem npx wrangler secret put GITHUB_TOKEN
# Optional: restrict submissions with a shared client token
# NODE_EXTRA_CA_CERTS=/etc/ssl/cert.pem npx wrangler secret put FEEDBACK_APP_TOKEN
NODE_EXTRA_CA_CERTS=/etc/ssl/cert.pem npx wrangler deploy
```

Verify health:

```bash
curl https://kong-feedback-worker.kylecianchi.workers.dev/healthz
# {"ok":true,"configured":true,"repoConfigured":true}
```

### 3. Bake the Worker URL into Kong builds

Set `KONG_FEEDBACK_URL` (and optional `KONG_FEEDBACK_TOKEN`) when building macOS or iOS releases, or pass `-ldflags`:

```bash
export KONG_FEEDBACK_URL="https://<your-worker>.workers.dev"
# Optional:
# export KONG_FEEDBACK_TOKEN="..."
```

For local testing without rebuilding, Kong also honors `KONG_FEEDBACK_URL` and `KONG_FEEDBACK_TOKEN` at runtime.

---

## Pulling & Closing Reports

```bash
# Pull BOTH TestFlight (iOS/iPadOS) + Private GitHub Issues (macOS/iOS/iPadOS):
./script/check-feedback.py

# Show only unhandled items:
./script/check-feedback.py --unhandled-only

# Mark a GitHub Issue as resolved (posts comment + closes issue on GitHub):
./script/check-feedback.py resolve GH-42 --note "Fixed in v0.2.27"

# Mark a TestFlight submission as resolved (records in docs/testflight-triage.json):
./script/check-feedback.py resolve AGvy_FDJnVb2DvhOoC_viEg --kind feedback --status fixed --note "Fixed in v0.2.27"
```
