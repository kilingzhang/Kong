/**
 * Stateless APNs push relay for Kong (Cloudflare Worker): Live Activity
 * updates and the alerts of bots.
 *
 * Security & privacy invariants:
 * - Apple's .p8 APNs signing key lives strictly in Worker secrets; it is never shipped to clients.
 * - Zero persistence: no KV/D1/R2 storage of tokens, prompts, or session content.
 * - Strict schema validation: enforces KongAgentActivityAttributes, kong:// deep links, <=4KB payload.
 * - Sliding-window per-IP and per-token rate limits + optional constant-time Bearer token check.
 */

export interface Env {
  APNS_PRIVATE_KEY_P8: string;
  APNS_KEY_ID: string;
  APNS_TEAM_ID: string;
  APNS_BUNDLE_ID?: string;
  APNS_RELAY_TOKEN?: string;
  ALLOW_SANDBOX?: string;
  APNS_PROD_BASE_URL?: string;
  APNS_SANDBOX_BASE_URL?: string;
}

const DEFAULT_BUNDLE_ID = "app.kong";
const DEFAULT_PROD_BASE = "https://api.push.apple.com";
const DEFAULT_SANDBOX_BASE = "https://api.sandbox.push.apple.com";
const JWT_CACHE_MS = 45 * 60 * 1000;
const MAX_PAYLOAD_BYTES = 4096;
const MAX_REQUEST_BYTES = 16 * 1024;
const MAX_ROWS = 5;
const IP_LIMIT_PER_MIN = 60;
const TOKEN_LIMIT_PER_MIN = 30;
const APNS_UPDATE_EXPIRATION_SEC = 300;
const APNS_END_EXPIRATION_SEC = 60;
// A phone that is off still gets a bot's alert when it comes back the same day.
const APNS_ALERT_EXPIRATION_SEC = 24 * 60 * 60;
const ALLOWED_PHASES = new Set([
  "waiting_for_approval",
  "waiting_for_input",
  "failed",
  "running",
  "completed",
  "idle",
]);

interface CachedJWT {
  fingerprint: string;
  token: string;
  issuedAtMs: number;
}

interface CachedKey {
  pem: string;
  key: CryptoKey;
}

let cachedJWT: CachedJWT | null = null;
let cachedCryptoKey: CachedKey | null = null;

class SlidingLimiter {
  private readonly hits = new Map<string, number[]>();
  private readonly limit: number;
  private readonly windowMs: number;

  constructor(limit: number, windowMs: number) {
    this.limit = limit;
    this.windowMs = windowMs;
  }

  allow(key: string, nowMs: number): boolean {
    if (!key || this.limit <= 0) return true;
    const cutoff = nowMs - this.windowMs;
    const prev = this.hits.get(key) ?? [];
    const kept = prev.filter((ts) => ts > cutoff);
    if (kept.length >= this.limit) {
      this.hits.set(key, kept);
      return false;
    }
    kept.push(nowMs);
    this.hits.set(key, kept);
    if (this.hits.size > 4096) {
      for (const [k, list] of this.hits) {
        if (list.length === 0 || list[list.length - 1] <= cutoff) {
          this.hits.delete(k);
        }
      }
    }
    return true;
  }
}

const ipLimiter = new SlidingLimiter(IP_LIMIT_PER_MIN, 60_000);
const tokenLimiter = new SlidingLimiter(TOKEN_LIMIT_PER_MIN, 60_000);

export function resetRelayCachesForTests(): void {
  cachedJWT = null;
  cachedCryptoKey = null;
}

function base64UrlEncode(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function base64UrlEncodeText(text: string): string {
  return base64UrlEncode(new TextEncoder().encode(text));
}

function decodePemToDer(pemText: string): Uint8Array {
  const normalized = pemText.replace(/\\n/g, "\n").trim();
  const body = normalized
    .replace(/-----BEGIN [^-]+-----/g, "")
    .replace(/-----END [^-]+-----/g, "")
    .replace(/\s+/g, "");
  if (!body) {
    throw new Error("empty_private_key");
  }
  const bin = atob(body);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

async function importSigningKey(pemText: string): Promise<CryptoKey> {
  if (cachedCryptoKey && cachedCryptoKey.pem === pemText) {
    return cachedCryptoKey.key;
  }
  const der = decodePemToDer(pemText);
  const key = await crypto.subtle.importKey(
    "pkcs8",
    der,
    { name: "ECDSA", namedCurve: "P-256" },
    false,
    ["sign"],
  );
  cachedCryptoKey = { pem: pemText, key };
  return key;
}

async function sha256Hex(text: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
  return Array.from(new Uint8Array(digest), (b) => b.toString(16).padStart(2, "0")).join("");
}

export async function getAPNSProviderJWT(env: Env, nowMs = Date.now()): Promise<string> {
  const keyId = (env.APNS_KEY_ID ?? "").trim();
  const teamId = (env.APNS_TEAM_ID ?? "").trim();
  const pem = env.APNS_PRIVATE_KEY_P8 ?? "";
  if (!keyId || !teamId || !pem.trim()) {
    throw new Error("apns_not_configured");
  }
  // Hash the full PEM so two different signing keys of equal length never share a cache entry.
  const fingerprint = `${keyId}:${teamId}:${await sha256Hex(pem)}`;
  if (cachedJWT && cachedJWT.fingerprint === fingerprint && nowMs - cachedJWT.issuedAtMs < JWT_CACHE_MS) {
    return cachedJWT.token;
  }
  const header = base64UrlEncodeText(JSON.stringify({ alg: "ES256", kid: keyId }));
  const claims = base64UrlEncodeText(JSON.stringify({ iss: teamId, iat: Math.floor(nowMs / 1000) }));
  const input = `${header}.${claims}`;
  const key = await importSigningKey(pem);
  // WebCrypto ECDSA returns raw 64-byte IEEE P1363 (r || s), matching JWT ES256 directly.
  const sigBuf = await crypto.subtle.sign(
    { name: "ECDSA", hash: "SHA-256" },
    key,
    new TextEncoder().encode(input),
  );
  const token = `${input}.${base64UrlEncode(new Uint8Array(sigBuf))}`;
  cachedJWT = { fingerprint, token, issuedAtMs: nowMs };
  return token;
}

function timingSafeEqualString(a: string, b: string): boolean {
  const aBytes = new TextEncoder().encode(a);
  const bBytes = new TextEncoder().encode(b);
  if (aBytes.length !== bBytes.length) return false;
  let diff = 0;
  for (let i = 0; i < aBytes.length; i++) {
    diff |= aBytes[i] ^ bBytes[i];
  }
  return diff === 0;
}

function truncate(s: unknown, maxLen: number): string {
  if (typeof s !== "string") return "";
  const trimmed = s.trim();
  const chars = Array.from(trimmed);
  if (chars.length <= maxLen) return trimmed;
  return chars.slice(0, maxLen - 1).join("") + "…";
}

function isValidHexToken(tok: string): boolean {
  return tok.length >= 64 && tok.length <= 512 && tok.length % 2 === 0 && /^[0-9a-f]+$/.test(tok);
}

function isAllowedDeepLink(raw: unknown): boolean {
  if (raw == null || raw === "") return true;
  if (typeof raw !== "string") return false;
  const s = raw.trim();
  if (s === "") return true;
  if (s.length > 256 || /\s/.test(s)) return false;
  return s.startsWith("kong://session/") || s.startsWith("kong://thread/");
}

function sanitizeContentState(raw: any): { ok: true; state: Record<string, unknown> } | { ok: false; reason: string } {
  if (!raw || typeof raw !== "object") {
    return { ok: false, reason: "invalid_content_state" };
  }
  if (typeof raw.phase !== "string" || !ALLOWED_PHASES.has(raw.phase)) {
    return { ok: false, reason: "invalid_phase" };
  }
  if (!isAllowedDeepLink(raw.deepLink)) {
    return { ok: false, reason: "invalid_deep_link" };
  }
  const rowsIn = Array.isArray(raw.rows) ? raw.rows.slice(0, MAX_ROWS) : [];
  const rows: Record<string, unknown>[] = [];
  for (const row of rowsIn) {
    if (!row || typeof row !== "object") continue;
    if (typeof row.phase !== "string" || !ALLOWED_PHASES.has(row.phase)) {
      return { ok: false, reason: "invalid_row_phase" };
    }
    if (!isAllowedDeepLink(row.deepLink)) {
      return { ok: false, reason: "invalid_row_deep_link" };
    }
    rows.push({
      sessionID: truncate(row.sessionID, 128),
      title: truncate(row.title, 96),
      project: truncate(row.project, 48),
      phase: row.phase,
      statusLabel: truncate(row.statusLabel, 32),
      deepLink: typeof row.deepLink === "string" ? row.deepLink.trim() : "",
    });
  }
  return {
    ok: true,
    state: {
      activeCount: Math.max(0, Math.trunc(Number(raw.activeCount) || 0)),
      attentionCount: Math.max(0, Math.trunc(Number(raw.attentionCount) || 0)),
      phase: raw.phase,
      headline: truncate(raw.headline, 120),
      subtitle: truncate(raw.subtitle, 160),
      sessionID: truncate(raw.sessionID, 128),
      deepLink: typeof raw.deepLink === "string" ? raw.deepLink.trim() : "",
      startedAtUnix: Math.max(0, Math.trunc(Number(raw.startedAtUnix) || 0)),
      updatedAtUnix: Math.max(0, Math.trunc(Number(raw.updatedAtUnix) || 0)),
      headerTitle: truncate(raw.headerTitle, 64),
      attentionLabel: truncate(raw.attentionLabel, 48),
      compactLabel: truncate(raw.compactLabel, 32),
      staleLabel: truncate(raw.staleLabel, 48),
      doneLabel: truncate(raw.doneLabel, 32),
      rows,
    },
  };
}

function jsonResponse(body: Record<string, unknown>, status: number): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: {
      "content-type": "application/json",
      "cache-control": "no-store",
    },
  });
}

function declaredContentLength(request: Request): number | null {
  const raw = (request.headers.get("content-length") ?? "").trim();
  if (!/^\d+$/.test(raw)) return null;
  const value = Number(raw);
  return Number.isSafeInteger(value) ? value : null;
}

/**
 * Reads the request body without buffering more than `maxBytes`.
 * Returns null when the declared or actual body size exceeds the limit.
 */
async function readBodyWithinLimit(request: Request, maxBytes: number): Promise<Uint8Array | null> {
  const declared = declaredContentLength(request);
  if (declared !== null && declared > maxBytes) {
    return null;
  }
  if (!request.body) {
    return new Uint8Array(0);
  }
  const reader = request.body.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      if (!value || value.byteLength === 0) continue;
      total += value.byteLength;
      if (total > maxBytes) {
        try {
          await reader.cancel();
        } catch {
          // The body may already be closed or cancelled by the runtime.
        }
        return null;
      }
      chunks.push(value);
    }
  } finally {
    try {
      reader.releaseLock();
    } catch {
      // Ignore a lock that the runtime already released.
    }
  }
  const body = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    body.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return body;
}

/** What goes to Apple, or why it does not. */
type Push =
  | {
      ok: true;
      payload: string;
      pushType: "liveactivity" | "alert";
      topicSuffix: string;
      priority: "5" | "10";
      expiration: number;
      collapseId?: string;
    }
  | { ok: false; reason: string };

/** A bot's message: its name, what it says, and the chat it opens. */
function buildAlertPush(body: any, now: number): Push {
  const title = truncate(body?.title, 96);
  const text = truncate(body?.body, 240);
  if (!title || !text) {
    return { ok: false, reason: "invalid_alert" };
  }
  if (!isAllowedDeepLink(body?.link)) {
    return { ok: false, reason: "invalid_deep_link" };
  }
  const collapseId = typeof body?.collapseId === "string" ? body.collapseId.trim() : "";
  if (!/^[A-Za-z0-9_-]{0,64}$/.test(collapseId)) {
    return { ok: false, reason: "invalid_collapse_id" };
  }
  const aps: Record<string, unknown> = { alert: { title, body: text }, sound: "default" };
  if (collapseId) aps["thread-id"] = collapseId;
  const message: Record<string, unknown> = { aps };
  if (typeof body?.link === "string" && body.link.trim()) message.link = body.link.trim();
  return {
    ok: true,
    payload: JSON.stringify(message),
    pushType: "alert",
    topicSuffix: "",
    priority: "10",
    expiration: Math.floor(now / 1000) + APNS_ALERT_EXPIRATION_SEC,
    collapseId: collapseId || undefined,
  };
}

function buildLiveActivityPush(body: any, now: number): Push {
  const event = typeof body?.event === "string" ? body.event.trim().toLowerCase() : "";
  if (event !== "start" && event !== "update" && event !== "end") {
    return { ok: false, reason: "invalid_event" };
  }

  const sanitized = sanitizeContentState(body?.contentState);
  if (!sanitized.ok) {
    return { ok: false, reason: sanitized.reason };
  }

  const timestamp = Number(body?.timestamp) > 0 ? Math.trunc(Number(body.timestamp)) : Math.floor(now / 1000);
  const aps: Record<string, unknown> = {
    timestamp,
    event,
    "content-state": sanitized.state,
  };
  if (event !== "end" && Number(body?.staleDate) > 0) {
    aps["stale-date"] = Math.trunc(Number(body.staleDate));
  }
  if (event === "end" && Number(body?.dismissalDate) > 0) {
    aps["dismissal-date"] = Math.trunc(Number(body.dismissalDate));
  }
  if (event === "start") {
    const attrType =
      typeof body?.attributesType === "string" && body.attributesType.trim()
        ? body.attributesType.trim()
        : "KongAgentActivityAttributes";
    if (attrType !== "KongAgentActivityAttributes") {
      return { ok: false, reason: "unsupported_attributes_type" };
    }
    const label = truncate(body?.attributes?.label, 32) || "Kong";
    aps["attributes-type"] = attrType;
    aps["attributes"] = { label };
    if (body?.alert && typeof body.alert === "object") {
      const title = truncate(body.alert.title, 96);
      const alertBody = truncate(body.alert.body, 180);
      if (title || alertBody) {
        aps["alert"] = { title, body: alertBody };
      }
    }
  }
  let expiration = event === "end" ? timestamp + APNS_END_EXPIRATION_SEC : timestamp + APNS_UPDATE_EXPIRATION_SEC;
  if (event !== "end" && Number(body?.staleDate) > timestamp) {
    expiration = Math.min(expiration, Math.trunc(Number(body.staleDate)));
  }
  return {
    ok: true,
    payload: JSON.stringify({ aps }),
    pushType: "liveactivity",
    topicSuffix: ".push-type.liveactivity",
    priority: body?.priority === 5 ? "5" : "10",
    expiration,
  };
}

export async function handleRequest(
  request: Request,
  env: Env,
  deps: { fetchImpl?: typeof fetch; nowMs?: () => number } = {},
): Promise<Response> {
  const url = new URL(request.url);
  const fetchImpl = deps.fetchImpl ?? fetch;
  const nowMs = deps.nowMs ?? (() => Date.now());
  const bundleId = (env.APNS_BUNDLE_ID ?? "").trim() || DEFAULT_BUNDLE_ID;
  const allowSandbox = (env.ALLOW_SANDBOX ?? "true").toLowerCase() !== "false";

  if (url.pathname === "/healthz") {
    const configured = Boolean(
      (env.APNS_PRIVATE_KEY_P8 ?? "").trim() &&
        (env.APNS_KEY_ID ?? "").trim() &&
        (env.APNS_TEAM_ID ?? "").trim(),
    );
    return jsonResponse({ ok: true, apns: configured, bundleId, sandboxAllowed: allowSandbox }, 200);
  }

  const isAlert = url.pathname === "/v1/apns/alert";
  if (!isAlert && url.pathname !== "/v1/apns/live-activity") {
    return jsonResponse({ ok: false, reason: "not_found" }, 404);
  }
  if (request.method !== "POST") {
    return jsonResponse({ ok: false, reason: "method_not_allowed" }, 405);
  }

  const expectedToken = (env.APNS_RELAY_TOKEN ?? "").trim();
  if (expectedToken) {
    const auth = (request.headers.get("authorization") ?? "").trim();
    if (!auth.startsWith("Bearer ") || !timingSafeEqualString(auth.slice(7).trim(), expectedToken)) {
      return jsonResponse({ ok: false, reason: "unauthorized" }, 401);
    }
  }

  const now = nowMs();
  const ip =
    (request.headers.get("cf-connecting-ip") ?? "").trim() ||
    (request.headers.get("x-forwarded-for") ?? "").split(",")[0]?.trim() ||
    "unknown";
  if (!ipLimiter.allow(ip, now)) {
    return jsonResponse({ ok: false, reason: "rate_limited_ip" }, 429);
  }

  const rawBytes = await readBodyWithinLimit(request, MAX_REQUEST_BYTES);
  if (rawBytes === null) {
    return jsonResponse({ ok: false, reason: "request_too_large" }, 413);
  }

  let body: any;
  try {
    body = JSON.parse(new TextDecoder().decode(rawBytes));
  } catch {
    return jsonResponse({ ok: false, reason: "invalid_json" }, 400);
  }

  const tokenHex = typeof body?.token === "string" ? body.token.trim().toLowerCase() : "";
  if (!isValidHexToken(tokenHex)) {
    return jsonResponse({ ok: false, reason: "invalid_token" }, 400);
  }
  const environment =
    typeof body?.environment === "string" && body.environment.trim()
      ? body.environment.trim().toLowerCase()
      : "production";
  if (environment !== "production" && environment !== "sandbox") {
    return jsonResponse({ ok: false, reason: "invalid_environment" }, 400);
  }
  if (environment === "sandbox" && !allowSandbox) {
    return jsonResponse({ ok: false, reason: "sandbox_disabled" }, 400);
  }

  const push = isAlert ? buildAlertPush(body, now) : buildLiveActivityPush(body, now);
  if (!push.ok) {
    return jsonResponse({ ok: false, reason: push.reason }, 400);
  }
  if (new TextEncoder().encode(push.payload).byteLength > MAX_PAYLOAD_BYTES) {
    return jsonResponse({ ok: false, reason: "payload_too_large" }, 400);
  }

  if (!tokenLimiter.allow(tokenHex, now)) {
    return jsonResponse({ ok: false, reason: "rate_limited_token" }, 429);
  }

  let jwt: string;
  try {
    jwt = await getAPNSProviderJWT(env, now);
  } catch (err: any) {
    return jsonResponse({ ok: false, reason: err?.message ?? "jwt_sign_failed" }, 503);
  }

  const prodBase = (env.APNS_PROD_BASE_URL ?? "").trim().replace(/\/+$/, "") || DEFAULT_PROD_BASE;
  const sandboxBase = (env.APNS_SANDBOX_BASE_URL ?? "").trim().replace(/\/+$/, "") || DEFAULT_SANDBOX_BASE;
  const targetUrl = `${environment === "sandbox" ? sandboxBase : prodBase}/3/device/${tokenHex}`;

  let apnsResp: Response;
  try {
    apnsResp = await fetchImpl(targetUrl, {
      method: "POST",
      headers: {
        authorization: `bearer ${jwt}`,
        "apns-push-type": push.pushType,
        "apns-topic": bundleId + push.topicSuffix,
        "apns-priority": push.priority,
        "apns-expiration": String(push.expiration),
        ...(push.collapseId ? { "apns-collapse-id": push.collapseId } : {}),
        "content-type": "application/json",
      },
      body: push.payload,
    });
  } catch {
    return jsonResponse({ ok: false, reason: "apns_upstream_unreachable" }, 502);
  }

  const apnsId = (apnsResp.headers.get("apns-id") ?? "").trim();
  if (apnsResp.status === 200) {
    return jsonResponse({ ok: true, apnsId, apnsStatus: 200 }, 200);
  }

  let reason = `apns_status_${apnsResp.status}`;
  try {
    const errJson: any = await apnsResp.json();
    if (typeof errJson?.reason === "string" && errJson.reason.trim()) {
      reason = errJson.reason.trim();
    }
  } catch {
    // ignore non-JSON error body
  }

  const unregistered =
    apnsResp.status === 410 ||
    reason === "Unregistered" ||
    reason === "BadDeviceToken" ||
    reason === "DeviceTokenNotForTopic";
  const outStatus = unregistered
    ? 410
    : apnsResp.status === 429
      ? 429
      : apnsResp.status >= 400 && apnsResp.status < 500
        ? 400
        : 502;
  return jsonResponse({ ok: false, apnsId, apnsStatus: apnsResp.status, reason, unregistered }, outStatus);
}

export default {
  fetch(request: Request, env: Env): Promise<Response> {
    return handleRequest(request, env);
  },
};
