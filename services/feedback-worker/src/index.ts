/**
 * Stateless Feedback & Crash Report Relay for Kong (Cloudflare Worker).
 *
 * Architecture & privacy invariants:
 * - Zero database / KV / D1 / R2 maintenance: forwards validated reports directly to a
 *   private GitHub repository's Issues API using a fine-grained PAT stored in Worker secrets.
 * - Automatic crash deduplication: open crash issues carrying the same
 *   `<!-- kong-crash-sig:<hex> -->` marker receive a concise occurrence comment instead of
 *   creating duplicate issues.
 * - Never exposes the private repository URL or upstream GitHub token details to clients.
 * - Strict schema limits + sliding-window per-IP rate limiting + optional constant-time token auth.
 */

export interface Env {
  GITHUB_TOKEN: string;
  GITHUB_REPO?: string;
  GITHUB_API_BASE_URL?: string;
  GITHUB_UPLOADS_BASE_URL?: string;
  FEEDBACK_APP_TOKEN?: string;
}

const DEFAULT_GITHUB_API_BASE = "https://api.github.com";
const DEFAULT_GITHUB_UPLOADS_BASE = "https://uploads.github.com";
const INLINE_CONTENTS_IMAGE_MAX_BYTES = 15 * 1024 * 1024;
const FEEDBACK_ASSETS_RELEASE_TAG = "feedback-assets";
const IP_LIMIT_PER_MIN = 10;
const IP_LIMIT_PER_HOUR = 40;
const ATTACH_IP_LIMIT_PER_MIN = 120;
const ATTACH_IP_LIMIT_PER_HOUR = 600;
// The Go client truncates crash traces to 40 KiB and diagnostics to 32 KiB, so its JSON
// reports stay well below 100 KiB. The legacy inline-attachment path may carry base64
// data, so the body cap still allows the 10 MiB total attachment limit plus base64 overhead.
const MAX_FEEDBACK_JSON_BYTES = 16 * 1024 * 1024;
const MAX_INLINE_ATTACHMENTS = 10;
const MAX_INLINE_ATTACHMENT_BYTES = 4 * 1024 * 1024;
const MAX_INLINE_ATTACHMENTS_TOTAL_BYTES = 10 * 1024 * 1024;
const GITHUB_PER_PAGE = 100;
// Safety bound so a malformed upstream cannot keep us paginating forever.
const MAX_GITHUB_LIST_PAGES = 20;
const ALLOWED_KINDS = new Set(["feedback", "bug", "crash"]);
const ALLOWED_PLATFORMS = new Set(["macos", "ios", "ipados", "android", "windows", "linux"]);
const INLINE_IMAGE_MIMES = new Set(["image/png", "image/jpeg", "image/webp", "image/gif"]);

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

  reset(): void {
    this.hits.clear();
  }
}

const ipMinLimiter = new SlidingLimiter(IP_LIMIT_PER_MIN, 60_000);
const ipHourLimiter = new SlidingLimiter(IP_LIMIT_PER_HOUR, 60 * 60_000);
const attachMinLimiter = new SlidingLimiter(ATTACH_IP_LIMIT_PER_MIN, 60_000);
const attachHourLimiter = new SlidingLimiter(ATTACH_IP_LIMIT_PER_HOUR, 60 * 60_000);

export function resetFeedbackLimitersForTests(): void {
  ipMinLimiter.reset();
  ipHourLimiter.reset();
  attachMinLimiter.reset();
  attachHourLimiter.reset();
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

function truncateText(raw: unknown, maxChars: number): string {
  if (typeof raw !== "string") return "";
  const cleaned = raw.replace(/\r\n/g, "\n").trim();
  const chars = Array.from(cleaned);
  if (chars.length <= maxChars) return cleaned;
  return chars.slice(0, maxChars - 1).join("") + "…";
}

function sanitizeLabelSegment(raw: string, maxLen = 32): string {
  const cleaned = raw.toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "");
  return cleaned.slice(0, maxLen);
}

function sanitizeCrashSignature(raw: unknown): string {
  if (typeof raw !== "string") return "";
  const s = raw.trim().toLowerCase();
  if (!/^[a-f0-9]{8,64}$/.test(s)) return "";
  return s;
}

function sanitizeCrashIncidentID(raw: unknown): string {
  if (typeof raw !== "string") return "";
  const s = raw.trim().toLowerCase();
  if (!/^[a-z0-9][a-z0-9._-]{7,127}$/.test(s)) return "";
  return s;
}

function escapeFence(s: string): string {
  return s.replace(/```/g, "`\u200b``");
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

function parseRepoSlug(raw: string): { owner: string; repo: string } | null {
  const parts = raw.trim().split("/");
  if (parts.length !== 2) return null;
  const [owner, repo] = parts;
  if (!/^[A-Za-z0-9_.-]+$/.test(owner) || !/^[A-Za-z0-9_.-]+$/.test(repo)) {
    return null;
  }
  return { owner, repo };
}

interface NormalizedAttachment {
  displayName: string;
  safePathName: string;
  mimeType: string;
  contentBase64: string;
  sizeBytes: number;
  isImage: boolean;
}

interface UploadedAttachment {
  displayName: string;
  mimeType: string;
  sizeBytes: number;
  isImage: boolean;
  repoPath: string;
  blobUrl: string;
  rawUrl: string;
}

interface NormalizedReport {
  kind: "feedback" | "bug" | "crash";
  trigger: string;
  title: string;
  message: string;
  contact: string;
  platform: string;
  appVersion: string;
  coreBuildID: string;
  osVersion: string;
  arch: string;
  locale: string;
  deviceModel: string;
  crashSignature: string;
  crashIncidentID: string;
  crashSource: string;
  crashTrace: string;
  diagnosticsSummary: string;
  attachments: NormalizedAttachment[];
  preUploadedAttachments: UploadedAttachment[];
}

function inferMimeFromName(name: string): string {
  const idx = name.lastIndexOf(".");
  if (idx < 0) return "application/octet-stream";
  const ext = name.slice(idx + 1).toLowerCase();
  switch (ext) {
    case "png":
      return "image/png";
    case "jpg":
    case "jpeg":
      return "image/jpeg";
    case "webp":
      return "image/webp";
    case "gif":
      return "image/gif";
    case "heic":
    case "heif":
      return "image/heic";
    case "svg":
      return "image/svg+xml";
    case "mp4":
    case "m4v":
      return "video/mp4";
    case "mov":
      return "video/quicktime";
    case "pdf":
      return "application/pdf";
    case "zip":
      return "application/zip";
    case "json":
    case "jsonl":
      return "application/json";
    case "txt":
    case "log":
    case "md":
    case "ips":
    case "crash":
    case "diff":
    case "patch":
      return "text/plain";
    default:
      return "application/octet-stream";
  }
}

function sanitizeAttachmentNames(rawName: unknown, index: number): { displayName: string; safePathName: string } {
  const fallback = `attachment-${index + 1}`;
  let base = typeof rawName === "string" ? rawName.trim() : "";
  base = base.replace(/\\/g, "/");
  const slashIdx = base.lastIndexOf("/");
  if (slashIdx >= 0) base = base.slice(slashIdx + 1);
  base = base.replace(/[\x00-\x1f\x7f]/g, "").replace(/^\.+/, "").trim();
  const displayName = truncateText(base || fallback, 80).replace(/[\[\]()<>`]/g, "_");

  const dotIdx = displayName.lastIndexOf(".");
  let stem = dotIdx > 0 ? displayName.slice(0, dotIdx) : displayName;
  let ext = dotIdx > 0 ? displayName.slice(dotIdx + 1) : "";
  stem = stem.replace(/[^A-Za-z0-9_-]+/g, "_").replace(/^_+|_+$/g, "").slice(0, 48);
  ext = ext.replace(/[^A-Za-z0-9]+/g, "").toLowerCase().slice(0, 12);
  if (!stem) stem = fallback;
  const safePathName = ext ? `${stem}.${ext}` : stem;
  return { displayName: displayName || fallback, safePathName };
}

function normalizeAttachments(raw: unknown): { ok: true; items: NormalizedAttachment[] } | { ok: false; reason: string } {
  if (raw === undefined || raw === null) {
    return { ok: true, items: [] };
  }
  if (!Array.isArray(raw)) {
    return { ok: false, reason: "invalid_attachments" };
  }
  if (raw.length > MAX_INLINE_ATTACHMENTS) {
    return { ok: false, reason: "too_many_attachments" };
  }
  const items: NormalizedAttachment[] = [];
  let totalBytes = 0;
  for (let i = 0; i < raw.length; i++) {
    const entry = raw[i];
    if (!entry || typeof entry !== "object") {
      return { ok: false, reason: "invalid_attachment" };
    }
    const rawB64 = typeof (entry as any).content_base64 === "string" ? (entry as any).content_base64 : "";
    const cleanB64 = rawB64.replace(/\s+/g, "");
    if (!cleanB64 || cleanB64.length % 4 !== 0 || !/^[A-Za-z0-9+/]+={0,2}$/.test(cleanB64)) {
      return { ok: false, reason: "invalid_attachment_base64" };
    }
    const pad = cleanB64.endsWith("==") ? 2 : cleanB64.endsWith("=") ? 1 : 0;
    const sizeBytes = Math.floor((cleanB64.length * 3) / 4) - pad;
    if (sizeBytes <= 0) {
      return { ok: false, reason: "empty_attachment" };
    }
    if (sizeBytes > MAX_INLINE_ATTACHMENT_BYTES) {
      return { ok: false, reason: "attachment_too_large" };
    }
    totalBytes += sizeBytes;
    if (totalBytes > MAX_INLINE_ATTACHMENTS_TOTAL_BYTES) {
      return { ok: false, reason: "attachments_total_too_large" };
    }
    const { displayName, safePathName } = sanitizeAttachmentNames((entry as any).name, i);
    const rawMime = typeof (entry as any).mime_type === "string" ? (entry as any).mime_type.trim().toLowerCase() : "";
    const mimeType = /^[a-z0-9][a-z0-9.+-]*\/[a-z0-9][a-z0-9.+_-]*$/.test(rawMime)
      ? rawMime
      : inferMimeFromName(displayName);
    items.push({
      displayName,
      safePathName,
      mimeType,
      contentBase64: cleanB64,
      sizeBytes,
      isImage: INLINE_IMAGE_MIMES.has(mimeType),
    });
  }
  return { ok: true, items };
}

function normalizePreUploadedAttachments(
  raw: unknown,
  owner: string,
  repo: string,
): { ok: true; items: UploadedAttachment[] } | { ok: false; reason: string } {
  if (raw === undefined || raw === null) {
    return { ok: true, items: [] };
  }
  if (!Array.isArray(raw)) {
    return { ok: false, reason: "invalid_uploaded_attachments" };
  }
  const allowedPrefix = `https://github.com/${owner}/${repo}/`;
  const items: UploadedAttachment[] = [];
  for (let i = 0; i < raw.length; i++) {
    const entry = raw[i];
    if (!entry || typeof entry !== "object") {
      return { ok: false, reason: "invalid_uploaded_attachment" };
    }
    const url = typeof (entry as any).url === "string" ? (entry as any).url.trim() : "";
    const rawUrl = typeof (entry as any).raw_url === "string" && (entry as any).raw_url.trim()
      ? (entry as any).raw_url.trim()
      : url;
    if (!url.startsWith(allowedPrefix) || !rawUrl.startsWith(allowedPrefix)) {
      return { ok: false, reason: "invalid_uploaded_attachment_url" };
    }
    const { displayName } = sanitizeAttachmentNames((entry as any).name, i);
    const rawMime = typeof (entry as any).mime_type === "string" ? (entry as any).mime_type.trim().toLowerCase() : "";
    const mimeType = /^[a-z0-9][a-z0-9.+-]*\/[a-z0-9][a-z0-9.+_-]*$/.test(rawMime)
      ? rawMime
      : inferMimeFromName(displayName);
    const sizeBytes = typeof (entry as any).size_bytes === "number" && Number.isFinite((entry as any).size_bytes) && (entry as any).size_bytes >= 0
      ? Math.floor((entry as any).size_bytes)
      : 0;
    const isImage = typeof (entry as any).is_image === "boolean"
      ? (entry as any).is_image && INLINE_IMAGE_MIMES.has(mimeType)
      : INLINE_IMAGE_MIMES.has(mimeType);
    items.push({
      displayName,
      mimeType,
      sizeBytes,
      isImage,
      repoPath: "",
      blobUrl: url,
      rawUrl,
    });
  }
  return { ok: true, items };
}

function uint8ArrayToBase64(bytes: Uint8Array): string {
  const chunkSize = 0x8000;
  let binary = "";
  for (let i = 0; i < bytes.length; i += chunkSize) {
    const sub = bytes.subarray(i, Math.min(i + chunkSize, bytes.length));
    binary += String.fromCharCode(...sub);
  }
  return btoa(binary);
}

async function ensureFeedbackAssetsRelease(
  apiBase: string,
  owner: string,
  repo: string,
  token: string,
  fetchImpl: typeof fetch,
): Promise<{ ok: true; id: number; uploadBase: string } | { ok: false; status: number; reason: string }> {
  const getResp = await fetchImpl(
    `${apiBase}/repos/${owner}/${repo}/releases/tags/${encodeURIComponent(FEEDBACK_ASSETS_RELEASE_TAG)}`,
    { method: "GET", headers: githubHeaders(token) },
  );
  if (getResp.ok) {
    const rel: any = await getResp.json();
    if (typeof rel?.id === "number" && rel.id > 0) {
      const uploadUrl = typeof rel.upload_url === "string" ? rel.upload_url.replace(/\{.*$/, "") : "";
      return { ok: true, id: rel.id, uploadBase: uploadUrl };
    }
  } else if (getResp.status !== 404) {
    const status = getResp.status === 429 ? 429 : 502;
    return { ok: false, status, reason: `github_release_status_${getResp.status}` };
  }

  const createResp = await fetchImpl(`${apiBase}/repos/${owner}/${repo}/releases`, {
    method: "POST",
    headers: githubHeaders(token),
    body: JSON.stringify({
      tag_name: FEEDBACK_ASSETS_RELEASE_TAG,
      name: "Feedback Attachments",
      body: "Private storage for Kong feedback attachments and recordings.",
      draft: false,
      prerelease: true,
    }),
  });
  if (createResp.ok) {
    const rel: any = await createResp.json();
    if (typeof rel?.id === "number" && rel.id > 0) {
      const uploadUrl = typeof rel.upload_url === "string" ? rel.upload_url.replace(/\{.*$/, "") : "";
      return { ok: true, id: rel.id, uploadBase: uploadUrl };
    }
  }
  // Handle concurrent race where another request created the tag at the exact same moment.
  if (createResp.status === 422) {
    const retryResp = await fetchImpl(
      `${apiBase}/repos/${owner}/${repo}/releases/tags/${encodeURIComponent(FEEDBACK_ASSETS_RELEASE_TAG)}`,
      { method: "GET", headers: githubHeaders(token) },
    );
    if (retryResp.ok) {
      const rel: any = await retryResp.json();
      if (typeof rel?.id === "number" && rel.id > 0) {
        const uploadUrl = typeof rel.upload_url === "string" ? rel.upload_url.replace(/\{.*$/, "") : "";
        return { ok: true, id: rel.id, uploadBase: uploadUrl };
      }
    }
  }
  const status = createResp.status === 429 ? 429 : 502;
  return { ok: false, status, reason: `github_release_create_status_${createResp.status}` };
}

async function handleAttachmentUpload(
  request: Request,
  env: Env,
  owner: string,
  repo: string,
  ghToken: string,
  now: number,
  fetchImpl: typeof fetch,
): Promise<Response> {
  const rawHeaderName = request.headers.get("x-kong-filename") ?? "";
  let decodedName = rawHeaderName;
  try {
    decodedName = decodeURIComponent(rawHeaderName);
  } catch {
    decodedName = rawHeaderName;
  }
  const { displayName, safePathName } = sanitizeAttachmentNames(decodedName, 0);
  const rawContentType = (request.headers.get("content-type") ?? "").split(";")[0]?.trim().toLowerCase() ?? "";
  const mimeType =
    rawContentType && rawContentType !== "application/octet-stream" && /^[a-z0-9][a-z0-9.+-]*\/[a-z0-9][a-z0-9.+_-]*$/.test(rawContentType)
      ? rawContentType
      : inferMimeFromName(displayName);
  const isImage = INLINE_IMAGE_MIMES.has(mimeType);
  const contentLenHdr = request.headers.get("content-length");
  const declaredBytes = contentLenHdr && /^\d+$/.test(contentLenHdr.trim()) ? Number(contentLenHdr.trim()) : -1;

  const apiBase = (env.GITHUB_API_BASE_URL ?? "").trim().replace(/\/+$/, "") || DEFAULT_GITHUB_API_BASE;
  const dt = new Date(now);
  const yyyy = String(dt.getUTCFullYear());
  const mm = String(dt.getUTCMonth() + 1).padStart(2, "0");
  const stamp = `${dt.getUTCFullYear()}${mm}${String(dt.getUTCDate()).padStart(2, "0")}-${String(dt.getUTCHours()).padStart(2, "0")}${String(dt.getUTCMinutes()).padStart(2, "0")}${String(dt.getUTCSeconds()).padStart(2, "0")}`;

  // Inline images <= 15 MiB go into repo contents so GitHub Issues render them inline via ?raw=1.
  if (isImage && declaredBytes > 0 && declaredBytes <= INLINE_CONTENTS_IMAGE_MAX_BYTES) {
    const buf = new Uint8Array(await request.arrayBuffer());
    if (buf.byteLength === 0) {
      return jsonResponse({ ok: false, reason: "empty_attachment" }, 400);
    }
    const repoPath = `attachments/${yyyy}/${mm}/${stamp}-${randomHex(4)}/${safePathName}`;
    const encodedPath = encodeRepoPath(repoPath);
    const putResp = await fetchImpl(`${apiBase}/repos/${owner}/${repo}/contents/${encodedPath}`, {
      method: "PUT",
      headers: githubHeaders(ghToken),
      body: JSON.stringify({
        message: `feedback: upload image ${safePathName}`,
        content: uint8ArrayToBase64(buf),
      }),
    });
    if (!putResp.ok) {
      const status = putResp.status === 429 ? 429 : 502;
      return jsonResponse({ ok: false, reason: `github_attachment_status_${putResp.status}` }, status);
    }
    const blobUrl = `https://github.com/${owner}/${repo}/blob/main/${encodedPath}`;
    return jsonResponse(
      {
        ok: true,
        name: displayName,
        mime_type: mimeType,
        size_bytes: buf.byteLength,
        is_image: true,
        url: blobUrl,
        raw_url: `${blobUrl}?raw=1`,
      },
      201,
    );
  }

  // All other files (videos, recordings, archives, logs, or >15 MiB images) stream raw binary
  // directly to a private GitHub Release asset (up to 2 GB per file, zero Worker JSON/base64 RAM overhead).
  const rel = await ensureFeedbackAssetsRelease(apiBase, owner, repo, ghToken, fetchImpl);
  if (!rel.ok) {
    return jsonResponse({ ok: false, reason: rel.reason }, rel.status);
  }
  const uploadsBaseOverride = (env.GITHUB_UPLOADS_BASE_URL ?? "").trim().replace(/\/+$/, "");
  const uploadEndpoint = uploadsBaseOverride
    ? `${uploadsBaseOverride}/repos/${owner}/${repo}/releases/${rel.id}/assets`
    : rel.uploadBase || `${DEFAULT_GITHUB_UPLOADS_BASE}/repos/${owner}/${repo}/releases/${rel.id}/assets`;

  const assetName = `${stamp}-${randomHex(4)}-${safePathName}`;
  const uploadHeaders: Record<string, string> = {
    authorization: `Bearer ${ghToken}`,
    accept: "application/vnd.github+json",
    "content-type": mimeType || "application/octet-stream",
    "user-agent": "kong-feedback-worker/1.0",
    "x-github-api-version": "2022-11-28",
  };
  if (declaredBytes > 0) {
    uploadHeaders["content-length"] = String(declaredBytes);
  }
  const assetResp = await fetchImpl(`${uploadEndpoint}?name=${encodeURIComponent(assetName)}`, {
    method: "POST",
    headers: uploadHeaders,
    body: request.body,
    // @ts-expect-error Node fetch requires duplex for streaming bodies; Cloudflare Workers ignores it.
    duplex: "half",
  });
  if (!assetResp.ok) {
    const status = assetResp.status === 429 ? 429 : 502;
    return jsonResponse({ ok: false, reason: `github_asset_status_${assetResp.status}` }, status);
  }
  const created: any = await assetResp.json();
  const downloadUrl =
    typeof created?.browser_download_url === "string" && created.browser_download_url.startsWith(`https://github.com/${owner}/${repo}/`)
      ? created.browser_download_url
      : `https://github.com/${owner}/${repo}/releases/download/${encodeURIComponent(FEEDBACK_ASSETS_RELEASE_TAG)}/${encodeURIComponent(assetName)}`;
  const uploadedSize =
    typeof created?.size === "number" && created.size >= 0
      ? created.size
      : Math.max(0, declaredBytes);

  return jsonResponse(
    {
      ok: true,
      name: displayName,
      mime_type: mimeType,
      size_bytes: uploadedSize,
      is_image: isImage,
      url: downloadUrl,
      raw_url: downloadUrl,
    },
    201,
  );
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function randomHex(bytesLen = 4): string {
  const buf = new Uint8Array(bytesLen);
  crypto.getRandomValues(buf);
  return Array.from(buf, (b) => b.toString(16).padStart(2, "0")).join("");
}

function encodeRepoPath(repoPath: string): string {
  return repoPath.split("/").map((seg) => encodeURIComponent(seg)).join("/");
}

function renderAttachmentsMarkdown(uploaded: UploadedAttachment[]): string[] {
  if (uploaded.length === 0) return [];
  const lines: string[] = ["## Attachments", ""];
  for (let i = 0; i < uploaded.length; i++) {
    const att = uploaded[i];
    const safeLabel = att.displayName.replace(/[\[\]`|]/g, "_");
    const sizeText = formatBytes(att.sizeBytes);
    if (att.isImage) {
      lines.push(`### ${i + 1}. \`${safeLabel}\` (${sizeText})`);
      lines.push(`![${safeLabel}](${att.rawUrl})`);
      lines.push("");
    } else {
      lines.push(`- [\`${safeLabel}\` (${sizeText}, \`${att.mimeType}\`)](${att.blobUrl})`);
    }
  }
  if (!uploaded[uploaded.length - 1].isImage) {
    lines.push("");
  }
  return lines;
}

async function uploadAttachmentsToGitHub(
  apiBase: string,
  owner: string,
  repo: string,
  token: string,
  attachments: NormalizedAttachment[],
  now: number,
  fetchImpl: typeof fetch,
): Promise<{ ok: true; uploaded: UploadedAttachment[] } | { ok: false; status: number; reason: string }> {
  if (attachments.length === 0) {
    return { ok: true, uploaded: [] };
  }
  const dt = new Date(now);
  const yyyy = String(dt.getUTCFullYear());
  const mm = String(dt.getUTCMonth() + 1).padStart(2, "0");
  const stamp = `${dt.getUTCFullYear()}${mm}${String(dt.getUTCDate()).padStart(2, "0")}-${String(dt.getUTCHours()).padStart(2, "0")}${String(dt.getUTCMinutes()).padStart(2, "0")}${String(dt.getUTCSeconds()).padStart(2, "0")}`;
  const folder = `attachments/${yyyy}/${mm}/${stamp}-${randomHex(4)}`;
  const uploaded: UploadedAttachment[] = [];

  for (let i = 0; i < attachments.length; i++) {
    const att = attachments[i];
    const idx = String(i + 1).padStart(2, "0");
    const repoPath = `${folder}/${idx}-${att.safePathName}`;
    const encodedPath = encodeRepoPath(repoPath);
    const resp = await fetchImpl(`${apiBase}/repos/${owner}/${repo}/contents/${encodedPath}`, {
      method: "PUT",
      headers: githubHeaders(token),
      body: JSON.stringify({
        message: `feedback: upload attachment ${att.safePathName}`,
        content: att.contentBase64,
      }),
    });
    if (!resp.ok) {
      const status = resp.status === 429 ? 429 : 502;
      return { ok: false, status, reason: `github_attachment_status_${resp.status}` };
    }
    const blobUrl = `https://github.com/${owner}/${repo}/blob/main/${encodedPath}`;
    uploaded.push({
      displayName: att.displayName,
      mimeType: att.mimeType,
      sizeBytes: att.sizeBytes,
      isImage: att.isImage,
      repoPath,
      blobUrl,
      rawUrl: `${blobUrl}?raw=1`,
    });
  }
  return { ok: true, uploaded };
}

function buildIssueTitle(r: NormalizedReport): string {
  const kindTag = r.kind === "crash" ? "Crash" : r.kind === "bug" ? "Bug" : "Feedback";
  const prefix = `[${kindTag}][${r.platform}]`;
  const ver = r.appVersion ? ` v${r.appVersion}` : "";
  let summary = r.title;
  if (!summary && r.message) {
    summary = r.message.split("\n")[0]?.trim() ?? "";
  }
  if (!summary && r.crashTrace) {
    summary = r.crashTrace.split("\n").find((line) => line.trim() !== "")?.trim() ?? "";
  }
  const totalAtts = r.preUploadedAttachments.length + r.attachments.length;
  if (!summary && totalAtts > 0) {
    const firstName =
      r.preUploadedAttachments.length > 0
        ? r.preUploadedAttachments[0].displayName
        : r.attachments[0].displayName;
    summary =
      totalAtts === 1
        ? `User attachment (${firstName})`
        : `User report (${totalAtts} attachments)`;
  }
  if (!summary) {
    summary = r.kind === "crash" ? "Crash report" : "User feedback";
  }
  return truncateText(`${prefix}${ver} ${summary}`, 140);
}

function buildIssueBody(r: NormalizedReport, receivedAtISO: string, uploadedAttachments: UploadedAttachment[] = []): string {
  const lines: string[] = [];
  if (r.crashSignature) {
    lines.push(`<!-- kong-crash-sig:${r.crashSignature} -->`);
  }
  if (r.crashIncidentID) {
    lines.push(`<!-- kong-crash-incident:${r.crashIncidentID} -->`);
  }
  const meta = {
    kind: r.kind,
    trigger: r.trigger || undefined,
    platform: r.platform,
    app_version: r.appVersion,
    core_build_id: r.coreBuildID,
    os_version: r.osVersion,
    arch: r.arch,
    locale: r.locale,
    device_model: r.deviceModel,
    crash_signature: r.crashSignature || undefined,
    crash_incident_id: r.crashIncidentID || undefined,
    crash_source: r.crashSource || undefined,
    attachments_count: uploadedAttachments.length || undefined,
    received_at: receivedAtISO,
  };
  lines.push(`<!-- kong-report-meta ${JSON.stringify(meta)} -->`, "");

  lines.push("## Summary");
  lines.push(r.message || "_No additional description provided._");
  lines.push("");

  if (uploadedAttachments.length > 0) {
    lines.push(...renderAttachmentsMarkdown(uploadedAttachments));
  }

  lines.push("## Environment");
  lines.push("| Field | Value |");
  lines.push("| --- | --- |");
  lines.push(`| Kind | \`${r.kind}\` |`);
  if (r.trigger) lines.push(`| Trigger | \`${r.trigger}\` |`);
  lines.push(`| Platform | \`${r.platform}\` |`);
  if (r.appVersion) lines.push(`| App Version | \`${r.appVersion}\` |`);
  if (r.coreBuildID) lines.push(`| Core Build | \`${r.coreBuildID}\` |`);
  if (r.osVersion) lines.push(`| OS Version | \`${r.osVersion}\` |`);
  if (r.arch) lines.push(`| Arch | \`${r.arch}\` |`);
  if (r.deviceModel) lines.push(`| Device | \`${r.deviceModel}\` |`);
  if (r.locale) lines.push(`| Locale | \`${r.locale}\` |`);
  if (r.contact) lines.push(`| Contact | ${r.contact.replace(/\|/g, "\\|")} |`);
  if (r.crashSignature) lines.push(`| Crash Signature | \`${r.crashSignature}\` |`);
  if (r.crashIncidentID) lines.push(`| Crash Incident | \`${r.crashIncidentID}\` |`);
  if (r.crashSource) lines.push(`| Crash Source | \`${r.crashSource}\` |`);
  if (uploadedAttachments.length > 0) lines.push(`| Attachments | \`${uploadedAttachments.length}\` |`);
  lines.push(`| Received At | \`${receivedAtISO}\` |`);
  lines.push("");

  if (r.crashTrace) {
    lines.push("## Crash Trace");
    lines.push("<details>");
    lines.push("<summary>Redacted crash trace</summary>");
    lines.push("");
    lines.push("```text");
    lines.push(escapeFence(r.crashTrace));
    lines.push("```");
    lines.push("</details>");
    lines.push("");
  }

  if (r.diagnosticsSummary) {
    lines.push("## Diagnostics Summary");
    lines.push("<details>");
    lines.push("<summary>Redacted diagnostics</summary>");
    lines.push("");
    lines.push("```text");
    lines.push(escapeFence(r.diagnosticsSummary));
    lines.push("```");
    lines.push("</details>");
    lines.push("");
  }

  return lines.join("\n");
}

function buildDeduplicatedComment(r: NormalizedReport, receivedAtISO: string, uploadedAttachments: UploadedAttachment[] = []): string {
  const lines = [];
  if (r.crashIncidentID) {
    lines.push(`<!-- kong-crash-incident:${r.crashIncidentID} -->`, "");
  }
  lines.push(
    `### Additional Crash Occurrence (\`${receivedAtISO}\`)`,
    "",
    `- **Platform**: \`${r.platform}\`${r.osVersion ? ` (${r.osVersion})` : ""}`,
    `- **App Version**: \`${r.appVersion || "unknown"}\`${r.arch ? ` / \`${r.arch}\`` : ""}`,
  );
  if (r.deviceModel) lines.push(`- **Device**: \`${r.deviceModel}\``);
  if (r.contact) lines.push(`- **Contact**: ${r.contact}`);
  if (r.message) {
    lines.push("", "**User note:**", r.message);
  }
  if (uploadedAttachments.length > 0) {
    lines.push("", ...renderAttachmentsMarkdown(uploadedAttachments));
  }
  if (r.crashTrace) {
    lines.push(
      "",
      "<details><summary>Redacted crash trace</summary>",
      "",
      "```text",
      escapeFence(truncateText(r.crashTrace, 12_000)),
      "```",
      "</details>",
    );
  }
  return lines.join("\n");
}

function githubHeaders(token: string): Record<string, string> {
  return {
    authorization: `Bearer ${token}`,
    accept: "application/vnd.github+json",
    "content-type": "application/json",
    "user-agent": "kong-feedback-worker/1.0",
    "x-github-api-version": "2022-11-28",
  };
}

function parseNextLink(linkHeader: string | null): string | null {
  if (!linkHeader) return null;
  for (const part of linkHeader.split(",")) {
    const match = /<([^>]+)>\s*;\s*rel\s*=\s*"?next"?/i.exec(part);
    if (match && match[1]) {
      return match[1].trim();
    }
  }
  return null;
}

function pageNumberFromUrl(rawUrl: string): number {
  try {
    const page = Number(new URL(rawUrl).searchParams.get("page"));
    return Number.isInteger(page) && page > 0 ? page : 1;
  } catch {
    return 1;
  }
}

function withPageParam(listUrl: string, page: number): string {
  const next = new URL(listUrl);
  next.searchParams.set("page", String(page));
  return next.toString();
}

/**
 * Returns the next page URL from a GitHub Link header, or falls back to the next
 * numbered page while the current page is full. A short page ends pagination.
 */
function nextListPage(
  listUrl: string,
  currentUrl: string,
  itemCount: number,
  linkHeader: string | null,
): string | null {
  const linkNext = parseNextLink(linkHeader);
  if (linkNext) return linkNext;
  if (itemCount < GITHUB_PER_PAGE) return null;
  return withPageParam(listUrl, pageNumberFromUrl(currentUrl) + 1);
}

interface CrashIssueMatch {
  number: number;
  incidentMatch: boolean;
}

async function findOpenCrashIssue(
  apiBase: string,
  owner: string,
  repo: string,
  token: string,
  crashSignature: string,
  crashIncidentID: string,
  fetchImpl: typeof fetch,
): Promise<{ ok: true; match: CrashIssueMatch | null } | { ok: false }> {
  if (!crashSignature && !crashIncidentID) {
    return { ok: true, match: null };
  }
  const signatureMarker = crashSignature ? `<!-- kong-crash-sig:${crashSignature} -->` : "";
  const incidentMarker = crashIncidentID ? `<!-- kong-crash-incident:${crashIncidentID} -->` : "";
  const listUrl = `${apiBase}/repos/${owner}/${repo}/issues?state=open&labels=type:crash&per_page=${GITHUB_PER_PAGE}&sort=updated&direction=desc`;
  let signatureMatch: number | null = null;
  let nextUrl: string | null = listUrl;
  let fetchedPages = 0;
  while (nextUrl && fetchedPages < MAX_GITHUB_LIST_PAGES) {
    fetchedPages += 1;
    const resp = await fetchImpl(nextUrl, { method: "GET", headers: githubHeaders(token) });
    if (!resp.ok) return { ok: false };
    const issues: any = await resp.json();
    if (!Array.isArray(issues)) return { ok: false };
    for (const issue of issues) {
      if (!issue || issue.pull_request || typeof issue.body !== "string") continue;
      if (typeof issue.number !== "number" || issue.number <= 0) continue;
      if (incidentMarker && issue.body.includes(incidentMarker)) {
        return { ok: true, match: { number: issue.number, incidentMatch: true } };
      }
      if (signatureMarker && issue.body.includes(signatureMarker) && signatureMatch === null) {
        signatureMatch = issue.number;
      }
    }
    nextUrl = nextListPage(listUrl, nextUrl, issues.length, resp.headers.get("link"));
  }
  return {
    ok: true,
    match: signatureMatch === null ? null : { number: signatureMatch, incidentMatch: false },
  };
}

async function issueCommentsContainMarker(
  apiBase: string,
  owner: string,
  repo: string,
  token: string,
  issueNumber: number,
  marker: string,
  fetchImpl: typeof fetch,
): Promise<boolean | null> {
  if (!marker) return false;
  const listUrl = `${apiBase}/repos/${owner}/${repo}/issues/${issueNumber}/comments?per_page=${GITHUB_PER_PAGE}`;
  let nextUrl: string | null = listUrl;
  let fetchedPages = 0;
  while (nextUrl && fetchedPages < MAX_GITHUB_LIST_PAGES) {
    fetchedPages += 1;
    const resp = await fetchImpl(nextUrl, { method: "GET", headers: githubHeaders(token) });
    if (!resp.ok) return null;
    const comments: any = await resp.json();
    if (!Array.isArray(comments)) return null;
    if (comments.some((comment) => comment && typeof comment.body === "string" && comment.body.includes(marker))) {
      return true;
    }
    nextUrl = nextListPage(listUrl, nextUrl, comments.length, resp.headers.get("link"));
  }
  return false;
}

export async function handleRequest(
  request: Request,
  env: Env,
  deps: { fetchImpl?: typeof fetch; nowMs?: () => number } = {},
): Promise<Response> {
  const url = new URL(request.url);
  const fetchImpl = deps.fetchImpl ?? fetch;
  const nowMs = deps.nowMs ?? (() => Date.now());
  const repoRaw = (env.GITHUB_REPO ?? "").trim();
  const parsedRepo = parseRepoSlug(repoRaw);
  const ghToken = (env.GITHUB_TOKEN ?? "").trim();

  if (url.pathname === "/healthz") {
    return jsonResponse(
      {
        ok: true,
        configured: Boolean(ghToken && parsedRepo),
        repoConfigured: Boolean(parsedRepo),
      },
      200,
    );
  }

  const isFeedbackPath = url.pathname === "/v1/feedback";
  const isCrashPath = url.pathname === "/v1/crash";
  const isAttachmentPath = url.pathname === "/v1/attachments";
  if (!isFeedbackPath && !isCrashPath && !isAttachmentPath) {
    return jsonResponse({ ok: false, reason: "not_found" }, 404);
  }
  if (request.method !== "POST") {
    return jsonResponse({ ok: false, reason: "method_not_allowed" }, 405);
  }

  const expectedAppToken = (env.FEEDBACK_APP_TOKEN ?? "").trim();
  if (expectedAppToken) {
    const hdrToken = (request.headers.get("x-kong-feedback-token") ?? "").trim();
    const authHdr = (request.headers.get("authorization") ?? "").trim();
    const bearer = authHdr.startsWith("Bearer ") ? authHdr.slice(7).trim() : "";
    const provided = hdrToken || bearer;
    if (!provided || !timingSafeEqualString(provided, expectedAppToken)) {
      return jsonResponse({ ok: false, reason: "unauthorized" }, 401);
    }
  }

  const now = nowMs();
  const ip =
    (request.headers.get("cf-connecting-ip") ?? "").trim() ||
    (request.headers.get("x-forwarded-for") ?? "").split(",")[0]?.trim() ||
    "unknown";

  if (isAttachmentPath) {
    if (!attachMinLimiter.allow(ip, now) || !attachHourLimiter.allow(ip, now)) {
      return jsonResponse({ ok: false, reason: "rate_limited" }, 429);
    }
    if (!ghToken || !parsedRepo) {
      return jsonResponse({ ok: false, reason: "relay_not_configured" }, 503);
    }
    try {
      return await handleAttachmentUpload(request, env, parsedRepo.owner, parsedRepo.repo, ghToken, now, fetchImpl);
    } catch {
      return jsonResponse({ ok: false, reason: "github_upstream_unreachable" }, 502);
    }
  }

  if (!ipMinLimiter.allow(ip, now) || !ipHourLimiter.allow(ip, now)) {
    return jsonResponse({ ok: false, reason: "rate_limited" }, 429);
  }

  const rawBytes = await readBodyWithinLimit(request, MAX_FEEDBACK_JSON_BYTES);
  if (rawBytes === null) {
    return jsonResponse({ ok: false, reason: "body_too_large" }, 413);
  }
  let body: any;
  try {
    body = JSON.parse(new TextDecoder().decode(rawBytes));
  } catch {
    return jsonResponse({ ok: false, reason: "invalid_json" }, 400);
  }
  if (!body || typeof body !== "object") {
    return jsonResponse({ ok: false, reason: "invalid_body" }, 400);
  }

  const defaultKind = isCrashPath ? "crash" : "feedback";
  const kindRaw = typeof body.kind === "string" && body.kind.trim() ? body.kind.trim().toLowerCase() : defaultKind;
  if (!ALLOWED_KINDS.has(kindRaw)) {
    return jsonResponse({ ok: false, reason: "invalid_kind" }, 400);
  }
  const kind = kindRaw as "feedback" | "bug" | "crash";

  const platformRaw = typeof body.platform === "string" ? body.platform.trim().toLowerCase() : "";
  if (!ALLOWED_PLATFORMS.has(platformRaw)) {
    return jsonResponse({ ok: false, reason: "invalid_platform" }, 400);
  }

  const parsedAttachments = normalizeAttachments(body.attachments);
  if (!parsedAttachments.ok) {
    return jsonResponse({ ok: false, reason: parsedAttachments.reason }, 400);
  }

  if (!ghToken || !parsedRepo) {
    return jsonResponse({ ok: false, reason: "relay_not_configured" }, 503);
  }

  const parsedPreUploaded = normalizePreUploadedAttachments(body.uploaded_attachments, parsedRepo.owner, parsedRepo.repo);
  if (!parsedPreUploaded.ok) {
    return jsonResponse({ ok: false, reason: parsedPreUploaded.reason }, 400);
  }

  const report: NormalizedReport = {
    kind,
    trigger: sanitizeLabelSegment(truncateText(body.trigger, 32), 32),
    title: truncateText(body.title, 120),
    message: truncateText(body.message, 4000),
    contact: truncateText(body.contact, 120),
    platform: platformRaw,
    appVersion: truncateText(body.app_version, 48),
    coreBuildID: truncateText(body.core_build_id, 48),
    osVersion: truncateText(body.os_version, 64),
    arch: truncateText(body.arch, 32),
    locale: truncateText(body.locale, 32),
    deviceModel: truncateText(body.device_model, 64),
    crashSignature: sanitizeCrashSignature(body.crash_signature),
    crashIncidentID: sanitizeCrashIncidentID(body.crash_incident_id),
    crashSource: truncateText(body.crash_source, 96),
    crashTrace: truncateText(body.crash_trace, 48_000),
    diagnosticsSummary: truncateText(body.diagnostics_summary, 32_000),
    attachments: parsedAttachments.items,
    preUploadedAttachments: parsedPreUploaded.items,
  };

  const hasAnyAttachment = report.attachments.length > 0 || report.preUploadedAttachments.length > 0;
  if (report.kind !== "crash" && !report.message && !report.title && !hasAnyAttachment) {
    return jsonResponse({ ok: false, reason: "message_required" }, 400);
  }
  if (report.kind === "crash" && !report.crashTrace && !report.message && !hasAnyAttachment) {
    return jsonResponse({ ok: false, reason: "crash_trace_or_message_required" }, 400);
  }

  const apiBase = (env.GITHUB_API_BASE_URL ?? "").trim().replace(/\/+$/, "") || DEFAULT_GITHUB_API_BASE;
  const receivedAtISO = new Date(now).toISOString();

  try {
    const uploadRes = await uploadAttachmentsToGitHub(
      apiBase,
      parsedRepo.owner,
      parsedRepo.repo,
      ghToken,
      report.attachments,
      now,
      fetchImpl,
    );
    if (!uploadRes.ok) {
      return jsonResponse({ ok: false, reason: uploadRes.reason }, uploadRes.status);
    }
    const uploadedAttachments = [...report.preUploadedAttachments, ...uploadRes.uploaded];

    if (report.kind === "crash" && (report.crashSignature || report.crashIncidentID)) {
      const lookup = await findOpenCrashIssue(
        apiBase,
        parsedRepo.owner,
        parsedRepo.repo,
        ghToken,
        report.crashSignature,
        report.crashIncidentID,
        fetchImpl,
      );
      if (!lookup.ok) {
        return jsonResponse({ ok: false, reason: "github_crash_lookup_failed" }, 502);
      }
      const existing = lookup.match;
      if (existing?.incidentMatch) {
        return jsonResponse(
          {
            ok: true,
            id: `GH-${existing.number}`,
            issueNumber: existing.number,
            deduplicated: true,
          },
          200,
        );
      }
      if (existing !== null) {
        const incidentMarker = report.crashIncidentID
          ? `<!-- kong-crash-incident:${report.crashIncidentID} -->`
          : "";
        if (incidentMarker) {
          const duplicateIncident = await issueCommentsContainMarker(
            apiBase,
            parsedRepo.owner,
            parsedRepo.repo,
            ghToken,
            existing.number,
            incidentMarker,
            fetchImpl,
          );
          if (duplicateIncident === null) {
            return jsonResponse({ ok: false, reason: "github_crash_lookup_failed" }, 502);
          }
          if (duplicateIncident) {
            return jsonResponse(
              {
                ok: true,
                id: `GH-${existing.number}`,
                issueNumber: existing.number,
                deduplicated: true,
              },
              200,
            );
          }
        }
        const commentResp = await fetchImpl(
          `${apiBase}/repos/${parsedRepo.owner}/${parsedRepo.repo}/issues/${existing.number}/comments`,
          {
            method: "POST",
            headers: githubHeaders(ghToken),
            body: JSON.stringify({ body: buildDeduplicatedComment(report, receivedAtISO, uploadedAttachments) }),
          },
        );
        if (!commentResp.ok) {
          // Never create a second issue when an existing signature match was
          // found but its occurrence comment could not be written.
          return jsonResponse({ ok: false, reason: "github_crash_comment_failed" }, 502);
        }
        const payload: Record<string, unknown> = {
          ok: true,
          id: `GH-${existing.number}`,
          issueNumber: existing.number,
          deduplicated: true,
        };
        if (uploadedAttachments.length > 0) {
          payload.uploadedAttachments = uploadedAttachments.length;
        }
        return jsonResponse(payload, 200);
      }
    }

    const labels = [`type:${report.kind}`, `platform:${report.platform}`];
    const verLabel = sanitizeLabelSegment(report.appVersion, 28);
    if (verLabel) {
      labels.push(`ver:${verLabel}`);
    }

    const createResp = await fetchImpl(`${apiBase}/repos/${parsedRepo.owner}/${parsedRepo.repo}/issues`, {
      method: "POST",
      headers: githubHeaders(ghToken),
      body: JSON.stringify({
        title: buildIssueTitle(report),
        body: buildIssueBody(report, receivedAtISO, uploadedAttachments),
        labels,
      }),
    });

    if (!createResp.ok) {
      const status = createResp.status === 429 ? 429 : 502;
      return jsonResponse({ ok: false, reason: `github_status_${createResp.status}` }, status);
    }

    const created: any = await createResp.json();
    const issueNumber = typeof created?.number === "number" ? created.number : 0;
    const payload: Record<string, unknown> = {
      ok: true,
      id: issueNumber > 0 ? `GH-${issueNumber}` : "accepted",
      issueNumber,
      deduplicated: false,
    };
    if (uploadedAttachments.length > 0) {
      payload.uploadedAttachments = uploadedAttachments.length;
    }
    return jsonResponse(payload, 201);
  } catch {
    return jsonResponse({ ok: false, reason: "github_upstream_unreachable" }, 502);
  }
}

export default {
  fetch(request: Request, env: Env): Promise<Response> {
    return handleRequest(request, env);
  },
};
