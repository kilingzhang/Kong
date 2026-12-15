import assert from "node:assert/strict";
import test from "node:test";
import { webcrypto } from "node:crypto";
import { getAPNSProviderJWT, handleRequest, resetRelayCachesForTests } from "../src/index.ts";

const subtle = webcrypto.subtle;

function toPem(derBuffer) {
  const b64 = Buffer.from(derBuffer).toString("base64");
  const lines = b64.match(/.{1,64}/g) ?? [];
  return `-----BEGIN PRIVATE KEY-----\n${lines.join("\n")}\n-----END PRIVATE KEY-----`;
}

function b64urlDecode(str) {
  const padded = str.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (str.length % 4)) % 4);
  return Buffer.from(padded, "base64");
}

async function generateTestKeyPair() {
  const kp = await subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, true, ["sign", "verify"]);
  const pkcs8 = await subtle.exportKey("pkcs8", kp.privateKey);
  return { publicKey: kp.publicKey, pem: toPem(pkcs8) };
}

test("Cloudflare Worker APNs relay signs valid ES256 JWT, caches it, handles 410, and validates schema", async () => {
  resetRelayCachesForTests();
  const { publicKey, pem } = await generateTestKeyPair();
  let now = 1763800000_000;
  const env = {
    APNS_PRIVATE_KEY_P8: pem,
    APNS_KEY_ID: "KEY1234567",
    APNS_TEAM_ID: "SD58V5WA54",
    APNS_BUNDLE_ID: "app.kong",
    APNS_RELAY_TOKEN: "worker-secret",
    ALLOW_SANDBOX: "true",
  };

  // 1. /healthz
  const health = await handleRequest(new Request("https://relay.example/healthz"), env);
  assert.equal(health.status, 200);
  const healthJson = await health.json();
  assert.equal(healthJson.ok, true);
  assert.equal(healthJson.apns, true);

  // 2. Unauthorized without bearer token
  const validToken = "cd".repeat(32);
  const payload = {
    token: validToken,
    environment: "production",
    event: "start",
    staleDate: Math.floor(now / 1000) + 600,
    alert: { title: "Kong", body: "Approval needed" },
    contentState: {
      activeCount: 1,
      attentionCount: 1,
      phase: "waiting_for_approval",
      headline: "Deploy release",
      subtitle: "Approval needed",
      sessionID: "sess-1",
      deepLink: "kong://session/sess-1",
      headerTitle: "1 active agent",
      attentionLabel: "1 needs attention",
      compactLabel: "Approval",
      staleLabel: "Out of date",
      doneLabel: "Done",
      rows: [
        {
          sessionID: "sess-1",
          title: "Deploy release",
          project: "Kong",
          phase: "waiting_for_approval",
          statusLabel: "Approval",
          deepLink: "kong://session/sess-1",
        },
      ],
    },
  };

  const unauth = await handleRequest(
    new Request("https://relay.example/v1/apns/live-activity", {
      method: "POST",
      body: JSON.stringify(payload),
    }),
    env,
  );
  assert.equal(unauth.status, 401);

  // 3. Valid start push verifies ES256 JWT signature & forwarded APNs headers/body
  let capturedUrl = "";
  let capturedInit = null;
  let upstreamStatus = 200;
  let upstreamBody = "";
  const mockFetch = async (url, init) => {
    capturedUrl = String(url);
    capturedInit = init;
    return new Response(upstreamBody, {
      status: upstreamStatus,
      headers: { "apns-id": "worker-apns-id-1" },
    });
  };

  const okResp = await handleRequest(
    new Request("https://relay.example/v1/apns/live-activity", {
      method: "POST",
      headers: {
        authorization: "Bearer worker-secret",
        "cf-connecting-ip": "203.0.113.10",
      },
      body: JSON.stringify(payload),
    }),
    env,
    { fetchImpl: mockFetch, nowMs: () => now },
  );
  assert.equal(okResp.status, 200);
  const okJson = await okResp.json();
  assert.equal(okJson.ok, true);
  assert.equal(okJson.apnsId, "worker-apns-id-1");
  assert.equal(capturedUrl, `https://api.push.apple.com/3/device/${validToken}`);
  assert.equal(capturedInit.headers["apns-push-type"], "liveactivity");
  assert.equal(capturedInit.headers["apns-topic"], "app.kong.push-type.liveactivity");
  assert.equal(capturedInit.headers["apns-priority"], "10");
  assert.equal(capturedInit.headers["apns-expiration"], String(Math.floor(now / 1000) + 300));

  const authHeader = capturedInit.headers.authorization;
  assert.ok(authHeader.startsWith("bearer "));
  const jwt = authHeader.slice(7);
  const [hdrB64, claimsB64, sigB64] = jwt.split(".");
  assert.equal(JSON.parse(b64urlDecode(hdrB64).toString("utf8")).kid, "KEY1234567");
  assert.equal(JSON.parse(b64urlDecode(claimsB64).toString("utf8")).iss, "SD58V5WA54");
  const sigOk = await subtle.verify(
    { name: "ECDSA", hash: "SHA-256" },
    publicKey,
    b64urlDecode(sigB64),
    new TextEncoder().encode(`${hdrB64}.${claimsB64}`),
  );
  assert.equal(sigOk, true);

  const forwardedBody = JSON.parse(capturedInit.body);
  assert.equal(forwardedBody.aps.event, "start");
  assert.equal(forwardedBody.aps["attributes-type"], "KongAgentActivityAttributes");

  // 4. Apple 410 Unregistered returns HTTP 410 + unregistered=true
  upstreamStatus = 410;
  upstreamBody = JSON.stringify({ reason: "Unregistered" });
  const goneResp = await handleRequest(
    new Request("https://relay.example/v1/apns/live-activity", {
      method: "POST",
      headers: {
        authorization: "Bearer worker-secret",
        "cf-connecting-ip": "203.0.113.10",
      },
      body: JSON.stringify({ ...payload, event: "update" }),
    }),
    env,
    { fetchImpl: mockFetch, nowMs: () => now },
  );
  assert.equal(goneResp.status, 410);
  const goneJson = await goneResp.json();
  assert.equal(goneJson.unregistered, true);
  assert.equal(goneJson.reason, "Unregistered");

  // 5. Rejects non-kong deep link
  const badResp = await handleRequest(
    new Request("https://relay.example/v1/apns/live-activity", {
      method: "POST",
      headers: {
        authorization: "Bearer worker-secret",
        "cf-connecting-ip": "203.0.113.10",
      },
      body: JSON.stringify({
        ...payload,
        contentState: { ...payload.contentState, deepLink: "https://phish.example" },
      }),
    }),
    env,
    { fetchImpl: mockFetch, nowMs: () => now },
  );
  assert.equal(badResp.status, 400);

  // 6. End event uses 60s expiration window (non-zero)
  upstreamStatus = 200;
  upstreamBody = "";
  const endResp = await handleRequest(
    new Request("https://relay.example/v1/apns/live-activity", {
      method: "POST",
      headers: {
        authorization: "Bearer worker-secret",
        "cf-connecting-ip": "203.0.113.10",
      },
      body: JSON.stringify({ ...payload, event: "end", dismissalDate: Math.floor(now / 1000) + 8 }),
    }),
    env,
    { fetchImpl: mockFetch, nowMs: () => now },
  );
  assert.equal(endResp.status, 200);
  assert.equal(capturedInit.headers["apns-expiration"], String(Math.floor(now / 1000) + 60));
});

test("caches APNs JWTs per signing key, not per PEM length", async () => {
  resetRelayCachesForTests();
  const first = await generateTestKeyPair();
  const second = await generateTestKeyPair();
  let firstPem = first.pem;
  let secondPem = second.pem;
  // Pad with whitespace (stripped during key import) to force the old length-only fingerprint to collide.
  while (firstPem.length < secondPem.length) firstPem += " ";
  while (secondPem.length < firstPem.length) secondPem += " ";
  assert.equal(firstPem.length, secondPem.length);
  assert.notEqual(firstPem, secondPem);

  const keyId = "KEYID12345";
  const teamId = "TEAMID1234";
  const now = 1763800000_000;
  const firstToken = await getAPNSProviderJWT(
    { APNS_PRIVATE_KEY_P8: firstPem, APNS_KEY_ID: keyId, APNS_TEAM_ID: teamId },
    now,
  );
  // A repeat request for the same key reuses the cached token.
  const firstTokenAgain = await getAPNSProviderJWT(
    { APNS_PRIVATE_KEY_P8: firstPem, APNS_KEY_ID: keyId, APNS_TEAM_ID: teamId },
    now + 60_000,
  );
  assert.equal(firstTokenAgain, firstToken);

  const secondToken = await getAPNSProviderJWT(
    { APNS_PRIVATE_KEY_P8: secondPem, APNS_KEY_ID: keyId, APNS_TEAM_ID: teamId },
    now + 120_000,
  );
  assert.notEqual(firstToken, secondToken);

  const verify = async (token, publicKey) => {
    const [hdrB64, claimsB64, sigB64] = token.split(".");
    return subtle.verify(
      { name: "ECDSA", hash: "SHA-256" },
      publicKey,
      b64urlDecode(sigB64),
      new TextEncoder().encode(`${hdrB64}.${claimsB64}`),
    );
  };
  assert.equal(await verify(firstToken, first.publicKey), true);
  assert.equal(await verify(secondToken, second.publicKey), true);
});

test("rejects oversized request bodies before buffering them", async () => {
  resetRelayCachesForTests();
  const url = "https://relay.example/v1/apns/live-activity";
  const env = {};

  // A declared Content-Length over the limit is rejected without reading the body.
  const declaredResp = await handleRequest(
    new Request(url, {
      method: "POST",
      headers: {
        "content-length": String(16 * 1024 + 1),
        "cf-connecting-ip": "203.0.113.201",
      },
      body: "{}",
    }),
    env,
  );
  assert.equal(declaredResp.status, 413);
  assert.deepEqual(await declaredResp.json(), { ok: false, reason: "request_too_large" });

  // Streamed bodies without a Content-Length stop reading once the limit is crossed.
  const chunk = new Uint8Array(8 * 1024).fill(0x61);
  let enqueued = 0;
  const stream = new ReadableStream({
    pull(controller) {
      if (enqueued >= 4 * chunk.byteLength) {
        controller.close();
        return;
      }
      enqueued += chunk.byteLength;
      controller.enqueue(chunk);
    },
  });
  const streamedResp = await handleRequest(
    new Request(url, {
      method: "POST",
      headers: { "cf-connecting-ip": "203.0.113.202" },
      body: stream,
      duplex: "half",
    }),
    env,
  );
  assert.equal(streamedResp.status, 413);
  assert.deepEqual(await streamedResp.json(), { ok: false, reason: "request_too_large" });
});

test("a bot's alert goes to the app itself, replaces the bot's last one, and opens its chat", async () => {
  resetRelayCachesForTests();
  const { pem } = await generateTestKeyPair();
  const env = { APNS_PRIVATE_KEY_P8: pem, APNS_KEY_ID: "KEY1234567", APNS_TEAM_ID: "TEAM123456" };
  const now = 1763800000_000;
  let sent;
  const post = (body) =>
    handleRequest(
      new Request("https://relay.example/v1/apns/alert", { method: "POST", body: JSON.stringify(body) }),
      env,
      {
        nowMs: () => now,
        fetchImpl: async (url, init) => {
          sent = { url, headers: init.headers, body: JSON.parse(init.body) };
          return new Response("", { status: 200, headers: { "apns-id": "id-1" } });
        },
      },
    );
  const alert = {
    token: "ab".repeat(32),
    title: "Scout",
    body: "The build failed. Want me to fix it?",
    link: "kong://session/%40home%2Fsess-1",
    collapseId: "bot_1a2b",
  };

  const ok = await post(alert);
  assert.equal(ok.status, 200);
  assert.equal(sent.url, `https://api.push.apple.com/3/device/${alert.token}`);
  assert.equal(sent.headers["apns-push-type"], "alert");
  assert.equal(sent.headers["apns-topic"], "app.kong");
  assert.equal(sent.headers["apns-collapse-id"], "bot_1a2b");
  assert.equal(sent.headers["apns-expiration"], String(now / 1000 + 86400));
  assert.deepEqual(sent.body, {
    aps: { alert: { title: "Scout", body: alert.body }, sound: "default", "thread-id": "bot_1a2b" },
    link: alert.link,
  });

  for (const [change, reason] of [
    [{ body: " " }, "invalid_alert"],
    [{ title: "" }, "invalid_alert"],
    [{ link: "https://example.com" }, "invalid_deep_link"],
    [{ collapseId: "two words" }, "invalid_collapse_id"],
    [{ token: "nope" }, "invalid_token"],
  ]) {
    const refused = await post({ ...alert, ...change });
    assert.equal(refused.status, 400);
    assert.equal((await refused.json()).reason, reason);
  }
});
