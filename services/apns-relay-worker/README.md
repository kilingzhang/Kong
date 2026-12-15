# Kong APNs Relay

Stateless push relay between a user's computers (`kongd`) and Apple APNs (`api.push.apple.com` / `api.sandbox.push.apple.com`). It forwards two things to the iPhone:

- `POST /v1/apns/live-activity`: ActivityKit Live Activity updates (`start`, `update`, `end`).
- `POST /v1/apns/alert`: a bot's message as a notification (`token`, `environment`, `title`, `body`, `link`, `collapseId`). A newer alert with the same `collapseId` replaces the last one, and `link` must be a `kong://` address.

Apple's `.p8` APNs private key lives **only** on this relay server and is never shipped in client binaries or stored in git. The relay stores and logs nothing it forwards.

Kong supports **two interchangeable relay deployments** speaking the exact same protocol. Deploy the relay again after an update of its source: an older one answers `404` to alerts, and `kongd` then leaves them out.

---

## Option 1: Cloudflare Worker (Recommended — Zero Maintenance)

1. In [Apple Developer → Keys](https://developer.apple.com/account/resources/authkeys/list), create a key with **Apple Push Notifications service (APNs)** enabled and download `AuthKey_<KEYID>.p8`.
2. Deploy from `services/apns-relay-worker/`:

```bash
cd services/apns-relay-worker
npx wrangler secret put APNS_PRIVATE_KEY_P8 < /path/to/AuthKey_XXXXXXXXXX.p8
npx wrangler secret put APNS_KEY_ID          # 10-char Key ID
npx wrangler secret put APNS_TEAM_ID         # e.g. SD58V5WA54
# Optional: omit for public App Store/TestFlight relay (rate-limited + Apple token validated)
# npx wrangler secret put APNS_RELAY_TOKEN
npx wrangler deploy
```

3. Verify health:

```bash
curl https://<your-worker>.workers.dev/healthz
# {"ok":true,"apns":true,"bundleId":"app.kong","sandboxAllowed":true}
```

---

## Option 2: Self-Hosted Go Relay (`kong relay serve`)

Run on any VPS / Docker / Fly.io host, for example beside your Iroh relay:

```bash
kong relay serve \
  --listen :443 \
  --host relay.yourdomain.com \
  --cert /etc/letsencrypt/live/relay.yourdomain.com/fullchain.pem \
  --key  /etc/letsencrypt/live/relay.yourdomain.com/privkey.pem \
  --apns-key /etc/kong/AuthKey_XXXXXXXXXX.p8 \
  --apns-key-id XXXXXXXXXX \
  --apns-team-id SD58V5WA54 \
  --apns-bundle-id app.kong \
  --apns-public
```

(Drop `--apns-public` or pass `--apns-token <secret>` if you want private Bearer auth.)

---

## Connecting Kong (`kongd` + iOS)

- **For all shipped builds**: bake the relay URL at build time via `-ldflags "-X kong/internal/kongd.DefaultAPNSRelayURL=https://<your-relay>/v1/apns/live-activity"` (or set `KONG_APNS_RELAY_URL` on `kongd`).
- **Per-Mac override**: configure `apns_relay_url` (and optional `apns_relay_token`) in `kongd` Server Settings or env `KONG_APNS_RELAY_URL` / `KONG_APNS_RELAY_TOKEN`.
- **Automatic token sync**: once iPhone pairs with Mac over Kong's existing LAN / Iroh P2P mesh, Kong iOS automatically registers its `pushToStartToken` (iOS 17.2+ remote start), its active `activityPushToken`, and, once the user allows notifications, the app's own push token with `kongd`.
