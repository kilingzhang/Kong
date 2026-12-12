import assert from "node:assert/strict";
import { beforeEach, describe, it } from "node:test";
import { handleRequest, resetFeedbackLimitersForTests } from "../src/index.ts";

const baseEnv = {
  GITHUB_TOKEN: "github_pat_test_secret",
  GITHUB_REPO: "kilingzhang/kong-feedback",
  GITHUB_API_BASE_URL: "https://github-api.test",
};

beforeEach(() => {
  resetFeedbackLimitersForTests();
});

describe("kong-feedback-worker", () => {
  it("reports healthz configuration state without leaking secrets", async () => {
    const resp = await handleRequest(new Request("https://feedback.test/healthz"), baseEnv);
    assert.equal(resp.status, 200);
    const data = await resp.json();
    assert.deepEqual(data, { ok: true, configured: true, repoConfigured: true });
  });

  it("validates feedback payload and creates a private GitHub issue", async () => {
    const calls = [];
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, body: JSON.parse(init?.body ?? "{}") });
      return new Response(JSON.stringify({ number: 42 }), { status: 201 });
    };

    const req = new Request("https://feedback.test/v1/feedback", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "1.2.3.4" },
      body: JSON.stringify({
        kind: "feedback",
        platform: "macos",
        app_version: "0.2.26",
        os_version: "macOS 26.1",
        arch: "arm64",
        locale: "zh-Hans",
        message: "设置页希望支持一键反馈",
        contact: "user@example.com",
        diagnostics_summary: "Kong 0.2.26",
      }),
    });

    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 10, 23, 9, 0, 0),
    });
    assert.equal(resp.status, 201);
    const data = await resp.json();
    assert.deepEqual(data, { ok: true, id: "GH-42", issueNumber: 42, deduplicated: false });
    assert.equal(calls.length, 1);
    assert.equal(calls[0].url, "https://github-api.test/repos/kilingzhang/kong-feedback/issues");
    assert.deepEqual(calls[0].body.labels, ["type:feedback", "platform:macos", "ver:0.2.26"]);
    assert.match(calls[0].body.title, /^\[Feedback\]\[macos\] v0\.2\.26 /);
    assert.match(calls[0].body.body, /设置页希望支持一键反馈/);
  });

  it("deduplicates crash reports matching an open issue signature into a comment", async () => {
    const calls = [];
    const sig = "a1b2c3d4e5f6";
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, body: init?.body ? JSON.parse(init.body) : null });
      if (init?.method === "GET") {
        return new Response(
          JSON.stringify([
            {
              number: 17,
              body: `<!-- kong-crash-sig:${sig} -->\n## Summary\nold crash`,
            },
          ]),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ id: 999 }), { status: 201 });
    };

    const req = new Request("https://feedback.test/v1/crash", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "5.6.7.8" },
      body: JSON.stringify({
        kind: "crash",
        platform: "ios",
        app_version: "0.2.26",
        crash_signature: sig,
        crash_trace: "panic: nil pointer dereference\nmain.foo()",
      }),
    });

    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 10, 23, 9, 5, 0),
    });
    assert.equal(resp.status, 200);
    const data = await resp.json();
    assert.deepEqual(data, { ok: true, id: "GH-17", issueNumber: 17, deduplicated: true });
    assert.equal(calls.length, 2);
    assert.equal(calls[1].url, "https://github-api.test/repos/kilingzhang/kong-feedback/issues/17/comments");
    assert.match(calls[1].body.body, /Additional Crash Occurrence/);
  });

  it("deduplicates a crash incident that is already in the issue body", async () => {
    const calls = [];
    const sig = "a1b2c3d4e5f6";
    const incident = "11111111-2222-3333-4444-555555555555";
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, body: init?.body ? JSON.parse(init.body) : null });
      return new Response(
        JSON.stringify([
          {
            number: 17,
            body: `<!-- kong-crash-sig:${sig} -->\n<!-- kong-crash-incident:${incident} -->\nold crash`,
          },
        ]),
        { status: 200 },
      );
    };

    const req = new Request("https://feedback.test/v1/crash", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-incident-body" },
      body: JSON.stringify({
        kind: "crash",
        platform: "macos",
        app_version: "0.2.60",
        crash_signature: sig,
        crash_incident_id: incident,
        crash_trace: "panic: nil pointer dereference",
      }),
    });

    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 11, 9, 9, 0, 0),
    });
    assert.equal(resp.status, 200);
    assert.equal((await resp.json()).deduplicated, true);
    assert.equal(calls.length, 1);
  });

  it("adds a new occurrence for the same signature with a new incident id", async () => {
    const calls = [];
    const sig = "a1b2c3d4e5f6";
    const newIncident = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee";
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, body: init?.body ? JSON.parse(init.body) : null });
      if (init?.method === "GET" && url.includes("/comments")) {
        return new Response(JSON.stringify([{ body: "old occurrence" }]), { status: 200 });
      }
      if (init?.method === "GET") {
        return new Response(
          JSON.stringify([
            {
              number: 17,
              body: `<!-- kong-crash-sig:${sig} -->\n<!-- kong-crash-incident:old-incident -->\nold crash`,
            },
          ]),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ id: 999 }), { status: 201 });
    };

    const req = new Request("https://feedback.test/v1/crash", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-new-incident" },
      body: JSON.stringify({
        kind: "crash",
        platform: "macos",
        app_version: "0.2.60",
        crash_signature: sig,
        crash_incident_id: newIncident,
        crash_trace: "panic: nil pointer dereference",
      }),
    });

    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 11, 9, 9, 5, 0),
    });
    assert.equal(resp.status, 200);
    assert.equal((await resp.json()).deduplicated, true);
    const commentCall = calls.find((call) => call.url.endsWith("/issues/17/comments") && call.method === "POST");
    assert.ok(commentCall);
    assert.match(commentCall.body.body, new RegExp(`kong-crash-incident:${newIncident}`));
  });

  it("deduplicates an incident already recorded in occurrence comments", async () => {
    const calls = [];
    const sig = "a1b2c3d4e5f6";
    const incident = "bbbbbbbb-cccc-dddd-eeee-ffffffffffff";
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, body: init?.body ? JSON.parse(init.body) : null });
      if (init?.method === "GET" && url.includes("/comments")) {
        return new Response(
          JSON.stringify([{ body: `<!-- kong-crash-incident:${incident} -->\n### Additional Crash Occurrence` }]),
          { status: 200 },
        );
      }
      return new Response(
        JSON.stringify([
          { number: 17, body: `<!-- kong-crash-sig:${sig} -->\nold crash` },
        ]),
        { status: 200 },
      );
    };

    const req = new Request("https://feedback.test/v1/crash", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-comment-incident" },
      body: JSON.stringify({
        kind: "crash",
        platform: "macos",
        crash_signature: sig,
        crash_incident_id: incident,
        crash_trace: "panic: nil pointer dereference",
      }),
    });

    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 11, 9, 9, 10, 0),
    });
    assert.equal(resp.status, 200);
    assert.equal((await resp.json()).deduplicated, true);
    assert.equal(calls.some((call) => call.method === "POST"), false);
  });

  it("fails closed when crash deduplication lookup is unavailable", async () => {
    const fetchImpl = async () => new Response("upstream error", { status: 500 });
    const req = new Request("https://feedback.test/v1/crash", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-lookup-fail" },
      body: JSON.stringify({
        kind: "crash",
        platform: "macos",
        crash_signature: "a1b2c3d4e5f6",
        crash_incident_id: "cccccccc-dddd-eeee-ffff-111111111111",
        crash_trace: "panic: nil pointer dereference",
      }),
    });
    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 11, 9, 9, 15, 0),
    });
    assert.equal(resp.status, 502);
    assert.equal((await resp.json()).reason, "github_crash_lookup_failed");
  });

  it("does not create a duplicate issue when the occurrence comment fails", async () => {
    const sig = "a1b2c3d4e5f6";
    const fetchImpl = async (url, init) => {
      if (init?.method === "GET" && url.includes("/comments")) {
        return new Response(JSON.stringify([]), { status: 200 });
      }
      if (init?.method === "GET") {
        return new Response(
          JSON.stringify([
            { number: 17, body: `<!-- kong-crash-sig:${sig} -->\nold crash` },
          ]),
          { status: 200 },
        );
      }
      return new Response("comment failed", { status: 500 });
    };
    const req = new Request("https://feedback.test/v1/crash", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-comment-fail" },
      body: JSON.stringify({
        kind: "crash",
        platform: "macos",
        crash_signature: sig,
        crash_incident_id: "dddddddd-eeee-ffff-1111-222222222222",
        crash_trace: "panic: nil pointer dereference",
      }),
    });
    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 11, 9, 9, 20, 0),
    });
    assert.equal(resp.status, 502);
    assert.equal((await resp.json()).reason, "github_crash_comment_failed");
  });

  it("enforces optional FEEDBACK_APP_TOKEN and rejects empty feedback", async () => {
    const authedEnv = { ...baseEnv, FEEDBACK_APP_TOKEN: "top-secret-client-token" };
    const unauthResp = await handleRequest(
      new Request("https://feedback.test/v1/feedback", {
        method: "POST",
        body: JSON.stringify({ platform: "macos", message: "hello" }),
      }),
      authedEnv,
    );
    assert.equal(unauthResp.status, 401);

    const emptyResp = await handleRequest(
      new Request("https://feedback.test/v1/feedback", {
        method: "POST",
        headers: { "x-kong-feedback-token": "top-secret-client-token" },
        body: JSON.stringify({ platform: "macos", message: "   " }),
      }),
      authedEnv,
    );
    assert.equal(emptyResp.status, 400);
    const errBody = await emptyResp.json();
    assert.equal(errBody.reason, "message_required");
  });

  it("uploads multiple images and file attachments to repo contents and embeds them in the issue", async () => {
    const calls = [];
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, body: init?.body ? JSON.parse(init.body) : null });
      if (init?.method === "PUT") {
        return new Response(JSON.stringify({ content: { path: url } }), { status: 201 });
      }
      return new Response(JSON.stringify({ number: 88 }), { status: 201 });
    };

    const pngB64 = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]).toString("base64");
    const logB64 = Buffer.from("line 1: sample log\nline 2: ok\n").toString("base64");

    const req = new Request("https://feedback.test/v1/feedback", {
      method: "POST",
      headers: { "content-type": "application/json", "cf-connecting-ip": "9.8.7.6" },
      body: JSON.stringify({
        kind: "bug",
        platform: "ipados",
        app_version: "0.2.26",
        attachments: [
          { name: "../../Screenshot 1.png", mime_type: "image/png", content_base64: pngB64 },
          { name: "第二张截图.jpg", mime_type: "image/jpeg", content_base64: pngB64 },
          { name: "session-debug.log", mime_type: "text/plain", content_base64: logB64 },
        ],
      }),
    });

    const resp = await handleRequest(req, baseEnv, {
      fetchImpl,
      nowMs: () => Date.UTC(2026, 10, 23, 10, 30, 0),
    });
    assert.equal(resp.status, 201);
    const data = await resp.json();
    assert.deepEqual(data, {
      ok: true,
      id: "GH-88",
      issueNumber: 88,
      deduplicated: false,
      uploadedAttachments: 3,
    });
    // 3 sequential PUT /contents calls + 1 POST /issues
    assert.equal(calls.length, 4);
    assert.equal(calls[0].method, "PUT");
    assert.match(calls[0].url, /\/contents\/attachments\/2026\/11\/20261123-103000-[a-f0-9]{8}\/01-Screenshot_1\.png$/);
    assert.equal(calls[1].method, "PUT");
    assert.match(calls[1].url, /\/contents\/attachments\/2026\/11\/20261123-103000-[a-f0-9]{8}\/02-attachment-2\.jpg$/);
    assert.equal(calls[2].method, "PUT");
    assert.match(calls[2].url, /\/contents\/attachments\/2026\/11\/20261123-103000-[a-f0-9]{8}\/03-session-debug\.log$/);
    assert.equal(calls[3].method, "POST");
    assert.match(calls[3].body.title, /3 attachments/);
    assert.match(calls[3].body.body, /## Attachments/);
    assert.match(calls[3].body.body, /!\[Screenshot 1\.png\]\(https:\/\/github\.com\/kilingzhang\/kong-feedback\/blob\/main\/attachments\/.+\?raw=1\)/);
    assert.match(calls[3].body.body, /!\[第二张截图\.jpg\]\(https:\/\/github\.com\/kilingzhang\/kong-feedback\/blob\/main\/attachments\/.+\?raw=1\)/);
    assert.match(calls[3].body.body, /\[`session-debug\.log` \(.+, `text\/plain`\)\]\(https:\/\/github\.com\/kilingzhang\/kong-feedback\/blob\/main\/attachments\/.+\)/);
  });

  it("streams raw attachments via /v1/attachments (inline images + release asset videos) with no count limit", async () => {
    const calls = [];
    const envWithUploads = { ...baseEnv, GITHUB_UPLOADS_BASE_URL: "https://github-uploads.test" };
    const fetchImpl = async (url, init) => {
      calls.push({ url, method: init?.method, headers: init?.headers });
      if (url.includes("/contents/")) {
        return new Response(JSON.stringify({ content: { path: url } }), { status: 201 });
      }
      if (url.includes("/releases/tags/feedback-assets") && init?.method === "GET") {
        return new Response(JSON.stringify({ message: "Not Found" }), { status: 404 });
      }
      if (url.endsWith("/releases") && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            id: 777,
            upload_url: "https://github-uploads.test/repos/kilingzhang/kong-feedback/releases/777/assets{?name,label}",
          }),
          { status: 201 },
        );
      }
      if (url.includes("/releases/777/assets")) {
        const assetName = new URL(url).searchParams.get("name");
        return new Response(
          JSON.stringify({
            size: 123456,
            browser_download_url: `https://github.com/kilingzhang/kong-feedback/releases/download/feedback-assets/${assetName}`,
          }),
          { status: 201 },
        );
      }
      return new Response(JSON.stringify({ number: 99 }), { status: 201 });
    };

    const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
    const imgResp = await handleRequest(
      new Request("https://feedback.test/v1/attachments", {
        method: "POST",
        headers: {
          "content-type": "image/png",
          "content-length": String(pngBytes.byteLength),
          "x-kong-filename": encodeURIComponent("截图 1.png"),
          "cf-connecting-ip": "4.4.4.4",
        },
        body: pngBytes,
      }),
      envWithUploads,
      { fetchImpl, nowMs: () => Date.UTC(2026, 10, 23, 12, 0, 0) },
    );
    assert.equal(imgResp.status, 201);
    const imgMeta = await imgResp.json();
    assert.equal(imgMeta.ok, true);
    assert.equal(imgMeta.is_image, true);
    assert.match(imgMeta.raw_url, /^https:\/\/github\.com\/kilingzhang\/kong-feedback\/blob\/main\/attachments\/.+\?raw=1$/);

    const vidResp = await handleRequest(
      new Request("https://feedback.test/v1/attachments", {
        method: "POST",
        headers: {
          "content-type": "video/mp4",
          "content-length": "123456",
          "x-kong-filename": encodeURIComponent("screen-recording.mp4"),
          "cf-connecting-ip": "4.4.4.4",
        },
        body: new Uint8Array(64),
      }),
      envWithUploads,
      { fetchImpl, nowMs: () => Date.UTC(2026, 10, 23, 12, 0, 5) },
    );
    assert.equal(vidResp.status, 201);
    const vidMeta = await vidResp.json();
    assert.equal(vidMeta.ok, true);
    assert.equal(vidMeta.is_image, false);
    assert.match(vidMeta.url, /^https:\/\/github\.com\/kilingzhang\/kong-feedback\/releases\/download\/feedback-assets\/.+\.mp4$/);

    // Submit 12 pre-uploaded attachments (proving no 8-file cap!)
    const uploadedList = [imgMeta, vidMeta, ...Array.from({ length: 10 }, (_, i) => ({
      ...imgMeta,
      name: `extra-${i + 1}.png`,
    }))];
    const fbResp = await handleRequest(
      new Request("https://feedback.test/v1/feedback", {
        method: "POST",
        headers: { "content-type": "application/json", "cf-connecting-ip": "4.4.4.4" },
        body: JSON.stringify({
          kind: "bug",
          platform: "ios",
          uploaded_attachments: uploadedList,
        }),
      }),
      envWithUploads,
      { fetchImpl, nowMs: () => Date.UTC(2026, 10, 23, 12, 0, 10) },
    );
    assert.equal(fbResp.status, 201);
    const fbData = await fbResp.json();
    assert.equal(fbData.uploadedAttachments, 12);

    // Reject external non-repo URLs in uploaded_attachments.
    const badUrlResp = await handleRequest(
      new Request("https://feedback.test/v1/feedback", {
        method: "POST",
        headers: { "cf-connecting-ip": "4.4.4.5" },
        body: JSON.stringify({
          platform: "macos",
          uploaded_attachments: [{ name: "evil.png", url: "https://evil.example.com/a.png" }],
        }),
      }),
      envWithUploads,
    );
    assert.equal(badUrlResp.status, 400);
    assert.equal((await badUrlResp.json()).reason, "invalid_uploaded_attachment_url");

    // Still reject invalid base64 on legacy inline attachments.
    const badB64Resp = await handleRequest(
      new Request("https://feedback.test/v1/feedback", {
        method: "POST",
        headers: { "cf-connecting-ip": "3.3.3.4" },
        body: JSON.stringify({
          platform: "macos",
          message: "bad b64",
          attachments: [{ name: "a.png", content_base64: "not-valid-base64!!!" }],
        }),
      }),
      baseEnv,
    );
    assert.equal(badB64Resp.status, 400);
    assert.equal((await badB64Resp.json()).reason, "invalid_attachment_base64");
  });

  it("follows Link rel=next when deduplicating crash issues", async () => {
    const calls = [];
    const sig = "ab12cd34ef56";
    const incident = "eeeeeeee-ffff-1111-2222-333333333333";
    const listBase = "https://github-api.test/repos/kilingzhang/kong-feedback/issues";
    const fetchImpl = async (url, init) => {
      calls.push({ url: String(url), method: init?.method });
      if (init?.method === "GET" && String(url).includes("/issues?")) {
        if (String(url).includes("page=2")) {
          return new Response(
            JSON.stringify([{ number: 77, body: `<!-- kong-crash-sig:${sig} -->` }]),
            { status: 200 },
          );
        }
        return new Response(JSON.stringify([{ number: 1, body: "unrelated issue" }]), {
          status: 200,
          headers: {
            link: `<${listBase}?state=open&labels=type:crash&per_page=100&sort=updated&direction=desc&page=2>; rel="next"`,
          },
        });
      }
      if (init?.method === "GET" && String(url).includes("/comments")) {
        return new Response(JSON.stringify([]), { status: 200 });
      }
      return new Response(JSON.stringify({ id: 999 }), { status: 201 });
    };

    const resp = await handleRequest(
      new Request("https://feedback.test/v1/crash", {
        method: "POST",
        headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-link-pagination" },
        body: JSON.stringify({
          kind: "crash",
          platform: "macos",
          crash_signature: sig,
          crash_incident_id: incident,
          crash_trace: "panic: nil pointer dereference",
        }),
      }),
      baseEnv,
      { fetchImpl, nowMs: () => Date.UTC(2026, 11, 12, 9, 0, 0) },
    );
    assert.equal(resp.status, 200);
    assert.equal((await resp.json()).deduplicated, true);
    const issueGets = calls.filter((call) => call.method === "GET" && call.url.includes("/issues?"));
    assert.equal(issueGets.length, 2);
    assert.match(issueGets[1].url, /[?&]page=2(?:&|$)/);
  });

  it("pages through issue comments when checking incident markers", async () => {
    const calls = [];
    const sig = "ab12cd34ef56";
    const incident = "ffffffff-1111-2222-3333-444444444444";
    const fetchImpl = async (url, init) => {
      calls.push({ url: String(url), method: init?.method });
      if (init?.method === "GET" && String(url).includes("/issues?")) {
        return new Response(
          JSON.stringify([{ number: 17, body: `<!-- kong-crash-sig:${sig} -->\nold crash` }]),
          { status: 200 },
        );
      }
      if (init?.method === "GET" && String(url).includes("/comments")) {
        const page = Number(new URL(url).searchParams.get("page") ?? "1");
        if (page === 1) {
          return new Response(
            JSON.stringify(Array.from({ length: 100 }, (_, i) => ({ body: `comment ${i}` }))),
            { status: 200 },
          );
        }
        return new Response(
          JSON.stringify([{ body: `<!-- kong-crash-incident:${incident} -->` }]),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ id: 999 }), { status: 201 });
    };

    const resp = await handleRequest(
      new Request("https://feedback.test/v1/crash", {
        method: "POST",
        headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-comment-pagination" },
        body: JSON.stringify({
          kind: "crash",
          platform: "macos",
          crash_signature: sig,
          crash_incident_id: incident,
          crash_trace: "panic: nil pointer dereference",
        }),
      }),
      baseEnv,
      { fetchImpl, nowMs: () => Date.UTC(2026, 11, 12, 9, 5, 0) },
    );
    assert.equal(resp.status, 200);
    assert.equal((await resp.json()).deduplicated, true);
    const commentGets = calls.filter((call) => call.method === "GET" && call.url.includes("/comments"));
    assert.equal(commentGets.length, 2);
    assert.match(commentGets[1].url, /[?&]page=2(?:&|$)/);
    assert.equal(calls.some((call) => call.method === "POST"), false);
  });

  it("rejects oversized JSON bodies before buffering them", async () => {
    const limit = 16 * 1024 * 1024;
    const url = "https://feedback.test/v1/feedback";

    const declaredResp = await handleRequest(
      new Request(url, {
        method: "POST",
        headers: {
          "content-length": String(limit + 1),
          "cf-connecting-ip": "public-ip-body-declared",
        },
        body: "{}",
      }),
      baseEnv,
    );
    assert.equal(declaredResp.status, 413);
    assert.equal((await declaredResp.json()).reason, "body_too_large");

    const chunk = new Uint8Array(1024 * 1024);
    let sent = 0;
    const stream = new ReadableStream({
      pull(controller) {
        if (sent >= 20) {
          controller.close();
          return;
        }
        sent += 1;
        controller.enqueue(chunk);
      },
    });
    const streamedResp = await handleRequest(
      new Request(url, {
        method: "POST",
        headers: { "cf-connecting-ip": "public-ip-body-streamed" },
        body: stream,
        duplex: "half",
      }),
      baseEnv,
    );
    assert.equal(streamedResp.status, 413);
    assert.equal((await streamedResp.json()).reason, "body_too_large");
  });

  it("caps inline attachment count, per-file size, and total size", async () => {
    const url = "https://feedback.test/v1/feedback";
    const tiny = Buffer.from("hello").toString("base64");

    const tooManyResp = await handleRequest(
      new Request(url, {
        method: "POST",
        headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-too-many" },
        body: JSON.stringify({
          platform: "macos",
          message: "too many attachments",
          attachments: Array.from({ length: 11 }, (_, i) => ({
            name: `note-${i + 1}.txt`,
            content_base64: tiny,
          })),
        }),
      }),
      baseEnv,
    );
    assert.equal(tooManyResp.status, 400);
    assert.equal((await tooManyResp.json()).reason, "too_many_attachments");

    const oversized = Buffer.alloc(4 * 1024 * 1024 + 1).toString("base64");
    const tooLargeResp = await handleRequest(
      new Request(url, {
        method: "POST",
        headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-too-large" },
        body: JSON.stringify({
          platform: "macos",
          message: "attachment too large",
          attachments: [{ name: "large.bin", content_base64: oversized }],
        }),
      }),
      baseEnv,
    );
    assert.equal(tooLargeResp.status, 400);
    assert.equal((await tooLargeResp.json()).reason, "attachment_too_large");

    const part = Buffer.alloc(3_600_000).toString("base64");
    const totalResp = await handleRequest(
      new Request(url, {
        method: "POST",
        headers: { "content-type": "application/json", "cf-connecting-ip": "public-ip-total-large" },
        body: JSON.stringify({
          platform: "macos",
          message: "attachments total too large",
          attachments: [1, 2, 3].map((n) => ({ name: `part-${n}.bin`, content_base64: part })),
        }),
      }),
      baseEnv,
    );
    assert.equal(totalResp.status, 400);
    assert.equal((await totalResp.json()).reason, "attachments_total_too_large");
  });
});
