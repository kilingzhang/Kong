# Kong Feedback & Crash Report Relay (Cloudflare Worker)

Stateless, zero-database relay that accepts redacted feedback and crash reports from Kong clients (**macOS, iOS, and iPadOS**) and writes them into a **private GitHub repository's Issues**.

- **Zero backend maintenance**: no database, KV, R2, or server to patch.
- **Private by default**: client binaries never receive a GitHub token and never learn the private repo URL.
- **Automatic crash dedup**: the same `crash_incident_id` is ignored if it was already reported, while a new occurrence sharing the same `crash_signature` appends a comment to the existing open crash issue.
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

# Mark a TestFlight submission as resolved by its submission ID:
./script/check-feedback.py resolve AGvy_FDJnVb2DvhOoC_viEg --note "Fixed in v0.2.27"
```

## Dispatch, Health, and Leases

The scheduled pipeline uses GitHub labels as its state machine:

- `status:queued`: accepted by the local webhook and waiting for an agent.
- `status:in-progress`: claimed by an agent. The default lease is 6 hours; a
  fresh `<!-- kong-lease {...} -->` comment renews it.
- `status:needs-human`: triage, a product decision, or a manual merge is needed.
- `status:done`: the fix was recorded as resolved. It does not mean a release
  has shipped.

Auto-fix routing is intentionally narrow. Only bugs and crashes are eligible
by default. Layout, device, network, timeout, and performance reports receive
`auto-fix:diagnose-only`; other non-code requests receive
`auto-fix:needs-human`. A maintainer can override the decision with
`auto-fix:eligible`, `auto-fix:diagnose-only`, or `auto-fix:needs-human`.

```bash
# Inspect the last run, consecutive failures, and queue counts:
./script/check-feedback.py health

# Renew a long-running agent's lease:
./script/check-feedback.py heartbeat GH-42 --note "Running focused tests"

# Dispatch without TestFlight sync (still subject to the normal state machine):
./script/check-feedback.py dispatch
```

Every non-dry-run `run`/`dispatch` writes
`~/Library/Logs/Kong/feedback-dispatch-health.json`. Setup failures, sync
errors, failed webhook delivery, and unknown delivery states now exit non-zero.
An unknown delivery state leaves the issue `status:queued` instead of rolling
back a dispatch that may already have started.

## Deterministic Local Merge

Agent prompts are not a concurrency control. After a worktree branch has been
verified, merge it with:

```bash
python3 script/merge-feedback-branch.py fix/example \
  --repo /Users/dev/Kong \
  --verify 'env -u KONG_SERVER_SOCK -u KONG_SERVER -u KONG_STATE_DIR CI=true CGO_ENABLED=0 go test ./internal/ui/shell -run "Crash|Feedback" -count=1'
```

The helper takes `/tmp/kong-feedback-merge.lock`, refuses a dirty overlap or a
non-fast-forward branch, and never resets or discards local changes. It runs
the optional `--verify` command in a clean temporary worktree at the source
commit before the fast-forward, so a verification failure leaves the target
branch untouched and returns a non-zero result with the source commit SHA.
The command must be self-contained because the temporary worktree contains
only tracked files at that commit.

## Crash Payload

Crash submissions may include `crash_incident_id` alongside `crash_signature`.
The Worker uses the incident ID to ignore an exact duplicate and uses the
signature to append a new occurrence comment when a different incident has the
same stack. A failed GitHub lookup returns `502
github_crash_lookup_failed`; a failed occurrence comment returns `502
github_crash_comment_failed` rather than creating a duplicate issue.
