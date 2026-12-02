package viewerhtml_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/client/viewerhtml"
)

func findNodeBinary(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("node"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".n", "bin", "node"),
		"/opt/homebrew/bin/node",
		"/usr/local/bin/node",
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	t.Skip("node binary not available")
	return ""
}

func extractViewerScript(t *testing.T) string {
	t.Helper()
	const startTag = "<script>"
	const endTag = "</script>"
	start := strings.Index(viewerhtml.PageHTML, startTag)
	if start < 0 {
		t.Fatalf("missing <script> tag in viewerhtml.PageHTML")
	}
	rest := viewerhtml.PageHTML[start+len(startTag):]
	end := strings.LastIndex(rest, endTag)
	if end < 0 {
		t.Fatalf("missing </script> tag in viewerhtml.PageHTML")
	}
	return rest[:end]
}

func runViewerScenario(t *testing.T, searchQuery, scenarioJS string) {
	t.Helper()
	nodeBin := findNodeBinary(t)
	viewerScript := extractViewerScript(t)

	harness := fmt.Sprintf(`import assert from "node:assert/strict";

// Virtual clock for deterministic timer/window testing
let nowMs = 1_000_000;
let nextTimerId = 1;
const timers = new Map();

const RealDate = Date;
class FakeDate extends RealDate {
  constructor(...args) {
    if (args.length === 0) super(nowMs);
    else super(...args);
  }
  static now() { return nowMs; }
}
globalThis.Date = FakeDate;

globalThis.setTimeout = (fn, delay = 0, ...args) => {
  const id = nextTimerId++;
  timers.set(id, { id, at: nowMs + Math.max(0, Number(delay) || 0), interval: null, fn, args });
  return id;
};
globalThis.clearTimeout = (id) => { timers.delete(id); };
globalThis.setInterval = (fn, delay = 0, ...args) => {
  const id = nextTimerId++;
  const d = Math.max(1, Number(delay) || 1);
  timers.set(id, { id, at: nowMs + d, interval: d, fn, args });
  return id;
};
globalThis.clearInterval = (id) => { timers.delete(id); };
globalThis.requestAnimationFrame = (cb) => setTimeout(cb, 16);

async function flushMicrotasks(rounds = 8) {
  for (let i = 0; i < rounds; i++) {
    await Promise.resolve();
  }
}

async function advanceTime(ms) {
  const target = nowMs + ms;
  await flushMicrotasks();
  for (;;) {
    let earliest = null;
    for (const t of timers.values()) {
      if (t.at <= target && (!earliest || t.at < earliest.at || (t.at === earliest.at && t.id < earliest.id))) {
        earliest = t;
      }
    }
    if (!earliest) break;
    nowMs = earliest.at;
    if (earliest.interval !== null) {
      earliest.at = nowMs + earliest.interval;
    } else {
      timers.delete(earliest.id);
    }
    earliest.fn(...earliest.args);
    await flushMicrotasks();
  }
  nowMs = target;
  await flushMicrotasks();
}

// DOM & browser API mocks
const elements = new Map();
function makeClassList(el) {
  return {
    add(...names) { for (const n of names) el._classes.add(n); },
    remove(...names) { for (const n of names) el._classes.delete(n); },
    toggle(name, force) {
      if (force === undefined) {
        if (el._classes.has(name)) { el._classes.delete(name); return false; }
        el._classes.add(name); return true;
      }
      if (force) el._classes.add(name);
      else el._classes.delete(name);
      return Boolean(force);
    },
    contains(name) { return el._classes.has(name); },
  };
}
function makeElement(id = "") {
  const el = {
    id,
    _classes: new Set(),
    _src: "",
    style: { setProperty() {} },
    width: 0,
    height: 0,
    naturalWidth: 0,
    naturalHeight: 0,
    videoWidth: 100,
    videoHeight: 200,
    clientWidth: 400,
    clientHeight: 800,
    play() { return Promise.resolve(); },
    textContent: "",
    innerHTML: "",
    title: "",
    disabled: false,
    onload: null,
    onerror: null,
    addEventListener() {},
    setPointerCapture() {},
    focus() {},
    append() {},
    remove() {},
    removeAttribute(attr) { if (attr === "src") el._src = ""; },
    getBoundingClientRect() { return { left: 0, top: 0, width: 400, height: 800 }; },
    getContext() {
      return { drawImage() { testState.drawnFrames++; } };
    },
  };
  Object.defineProperty(el, "src", {
    get() { return el._src; },
    set(v) {
      el._src = String(v);
      testState.mjpegSrcs.push(el._src);
      if (testState.onMjpegSrc) testState.onMjpegSrc(el, el._src);
    },
  });
  el.classList = makeClassList(el);
  return el;
}

const testState = {
  events: [],
  avccStreams: [],
  mjpegSrcs: [],
  mjpegFetches: [],
  drawnFrames: 0,
  isConfigSupportedCalls: [],
  decoders: [],
  decodeCalls: [],
  configureCalls: [],
  wsInstances: [],
  webrtcPeers: [],
  webrtcOffers: 0,
  webrtcCloses: 0,
  apiSettings: null,
  isConfigSupportedImpl: async (cfg) => ({ supported: true, config: cfg }),
  onConfigure: null,
  onDecode: null,
  onAvccConnect: null,
  onMjpegSrc: null,
  onWebrtcCreate: null,
};

globalThis.location = {
  search: %q,
  origin: "http://localhost:9999",
  protocol: "http:",
  host: "localhost:9999",
};
globalThis.window = globalThis;
globalThis.document = {
  documentElement: { dataset: {}, style: { setProperty() {} } },
  body: { append() {} },
  getElementById(id) {
    if (!elements.has(id)) elements.set(id, makeElement(id));
    return elements.get(id);
  },
  createElement(tag) { return makeElement(tag); },
};
globalThis.ResizeObserver = class ResizeObserver {
  observe() {}
  disconnect() {}
};
globalThis.EventSource = class EventSource {
  constructor(url) { this.url = url; }
  close() {}
};
globalThis.createImageBitmap = async () => ({ width: 100, height: 200, close() {} });

class MockWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  constructor(url) {
    this.url = url;
    this.readyState = MockWebSocket.OPEN;
    this.binaryType = "blob";
    this.sent = [];
    this.onopen = null;
    this.onmessage = null;
    this.onclose = null;
    this.onerror = null;
    testState.wsInstances.push(this);
  }
  send(data) { this.sent.push(data); }
  close(code = 1000, reason = "") {
    if (this.readyState === MockWebSocket.CLOSED) return;
    this.readyState = MockWebSocket.CLOSED;
    if (this.onclose) this.onclose({ code, reason });
  }
}
globalThis.WebSocket = MockWebSocket;

globalThis.EncodedVideoChunk = class EncodedVideoChunk {
  constructor(init) { Object.assign(this, init); }
};
globalThis.MediaStream = class MediaStream {
  constructor(tracks = []) { this.tracks = tracks; }
};
globalThis.RTCPeerConnection = class RTCPeerConnection {
  constructor() {
    this.connectionState = "new";
    this.iceConnectionState = "new";
    this.iceGatheringState = "complete";
    this.localDescription = null;
    this.remoteDescription = null;
    this.ontrack = null;
    this.onconnectionstatechange = null;
    this.oniceconnectionstatechange = null;
    this.onicegatheringstatechange = null;
    this.closedCount = 0;
    testState.webrtcPeers.push(this);
    if (testState.onWebrtcCreate) testState.onWebrtcCreate(this);
  }
  addTransceiver() {}
  async createOffer() { return { type: "offer", sdp: "v=0" }; }
  async setLocalDescription(desc) { this.localDescription = desc; }
  async setRemoteDescription(desc) { this.remoteDescription = desc; }
  emitState(connState, iceState = this.iceConnectionState) {
    this.connectionState = connState;
    this.iceConnectionState = iceState;
    if (this.onconnectionstatechange) this.onconnectionstatechange();
    if (this.oniceconnectionstatechange) this.oniceconnectionstatechange();
  }
  close() {
    if (this.connectionState === "closed") return;
    this.connectionState = "closed";
    this.iceConnectionState = "closed";
    this.closedCount++;
  }
};

globalThis.VideoDecoder = class VideoDecoder {
  static async isConfigSupported(cfg) {
    testState.isConfigSupportedCalls.push({
      codec: cfg.codec,
      optimizeForLatency: cfg.optimizeForLatency,
      hardwareAcceleration: cfg.hardwareAcceleration,
      hasDescription: Boolean(cfg.description),
    });
    return testState.isConfigSupportedImpl(cfg);
  }
  constructor(init) {
    this._output = init.output;
    this._error = init.error;
    this.state = "unconfigured";
    this.decodeQueueSize = 0;
    this.closedCount = 0;
    testState.decoders.push(this);
  }
  configure(cfg) {
    testState.configureCalls.push({
      codec: cfg.codec,
      optimizeForLatency: cfg.optimizeForLatency,
      hardwareAcceleration: cfg.hardwareAcceleration,
      hasDescription: Boolean(cfg.description),
    });
    if (testState.onConfigure) testState.onConfigure(cfg, this);
    this.state = "configured";
  }
  decode(chunk) {
    testState.decodeCalls.push({ type: chunk.type, timestamp: chunk.timestamp, byteLength: chunk.data.length });
    if (testState.onDecode) testState.onDecode(chunk, this);
  }
  close() {
    this.state = "closed";
    this.closedCount++;
  }
  emitOutputFrame(w = 1206, h = 2622) {
    this._output({ displayWidth: w, displayHeight: h, close() {} });
  }
};

function createStreamController(signal) {
  const queue = [];
  const waiters = [];
  let closed = false;
  let errored = null;
  let cancelled = false;
  const abortErr = () => Object.assign(new Error("The operation was aborted"), { name: "AbortError" });
  const cancel = async () => {
    cancelled = true;
    closed = true;
    while (waiters.length) waiters.shift().resolve({ done: true, value: undefined });
  };
  if (signal) {
    if (signal.aborted) errored = abortErr();
    else {
      signal.addEventListener("abort", () => {
        errored = abortErr();
        while (waiters.length) waiters.shift().reject(errored);
      }, { once: true });
    }
  }
  return {
    get aborted() { return Boolean(signal && signal.aborted); },
    get cancelled() { return cancelled; },
    push(bytes) {
      if (closed || errored) return;
      if (waiters.length) waiters.shift().resolve({ done: false, value: bytes });
      else queue.push(bytes);
    },
    close() {
      closed = true;
      while (waiters.length) waiters.shift().resolve({ done: true, value: undefined });
    },
    body: {
      getReader() {
        return {
          read() {
            if (errored) return Promise.reject(errored);
            if (queue.length) return Promise.resolve({ done: false, value: queue.shift() });
            if (closed) return Promise.resolve({ done: true, value: undefined });
            return new Promise((resolve, reject) => waiters.push({ resolve, reject }));
          },
          cancel,
        };
      },
      cancel,
    },
  };
}

globalThis.fetch = async (url, opts = {}) => {
  const sUrl = String(url);
  if (sUrl === "/_kong/event") {
    testState.events.push(JSON.parse(opts.body));
    return { ok: true, status: 204 };
  }
  if (sUrl.includes("/stream.mjpeg")) {
    testState.mjpegFetches.push(sUrl);
    return {
      ok: true,
      status: 200,
      body: { getReader: () => ({ read: async () => ({ done: true, value: undefined }), cancel: async () => {} }) },
    };
  }
  if (sUrl.includes("/stream.avcc")) {
    const ctrl = createStreamController(opts.signal);
    testState.avccStreams.push(ctrl);
    if (testState.onAvccConnect) testState.onAvccConnect(ctrl, testState.avccStreams.length);
    return { ok: true, status: 200, body: ctrl.body };
  }
  if (sUrl.includes("/webrtc/offer")) {
    testState.webrtcOffers++;
    return { ok: true, status: 200, json: async () => ({ type: "answer", sdp: "v=0" }) };
  }
  if (sUrl.includes("/webrtc/close")) {
    testState.webrtcCloses++;
    return { ok: true, status: 204 };
  }
  if (sUrl.includes("/api?device=")) {
    return { ok: true, status: 200, json: async () => (testState.apiSettings || {}) };
  }
  return { ok: false, status: 404, json: async () => ({}) };
};

function avccChunk(tag, payload) {
  const data = payload instanceof Uint8Array ? payload : Uint8Array.from(payload);
  const out = new Uint8Array(5 + data.length);
  new DataView(out.buffer).setUint32(0, 1 + data.length, false);
  out[4] = tag;
  out.set(data, 5);
  return out;
}
function concatBytes(...parts) {
  const total = parts.reduce((n, p) => n + p.length, 0);
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) { out.set(p, off); off += p.length; }
  return out;
}
function semuPacket(isKey, pts, payload) {
  const data = payload instanceof Uint8Array ? payload : Uint8Array.from(payload);
  const out = new Uint8Array(16 + data.length);
  const dv = new DataView(out.buffer);
  dv.setUint32(0, 0x53454d55, false);
  out[4] = 1;
  out[5] = isKey ? 1 : 0;
  dv.setBigUint64(8, BigInt(pts), false);
  out.set(data, 16);
  return out.buffer;
}

// Run extracted viewer script
%s

await flushMicrotasks();

// Scenario assertions
await (async () => {
%s
})();

// Clean up any pending timers so node exits cleanly
window.__kongDevice.pause();
`, searchQuery, viewerScript, scenarioJS)

	scriptPath := filepath.Join(t.TempDir(), "viewer_test.mjs")
	if err := os.WriteFile(scriptPath, []byte(harness), 0o600); err != nil {
		t.Fatalf("write harness: %v", err)
	}
	cmd := exec.Command(nodeBin, scriptPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("viewer script scenario failed: %v\nOutput:\n%s", err, string(out))
	}
}

func TestViewerHTML(t *testing.T) {
	iosQuery := "?viewId=v1&hostId=local&deviceId=SIM-1&platform=ios&name=iPhone%2018%20Pro"
	androidQuery := "?viewId=v2&hostId=local&deviceId=emu-5554&platform=android&name=Pixel%209"

	t.Run("HardwareAccelAndConfigCache", func(t *testing.T) {
		runViewerScenario(t, iosQuery, `
			assert.equal(testState.avccStreams.length, 1);
			const descA = Uint8Array.from([0x01, 0x64, 0x00, 0x2a, 0xff, 0xe1]);
			const descB = Uint8Array.from([0x01, 0x4d, 0x40, 0x1f, 0xff, 0xe1]);
			testState.isConfigSupportedImpl = async (cfg) => {
				if (cfg.codec === "avc1.64002a") {
					return { supported: cfg.hardwareAcceleration === "prefer-hardware" };
				}
				return { supported: cfg.hardwareAcceleration !== "prefer-hardware" };
			};

			const s = testState.avccStreams[0];
			s.push(avccChunk(1, descA));
			await flushMicrotasks();
			s.push(avccChunk(2, [0x01, 0x02]));
			s.push(avccChunk(3, [0x03, 0x04]));
			s.push(avccChunk(1, descA));
			await flushMicrotasks();

			assert.equal(testState.isConfigSupportedCalls.length, 1);
			assert.equal(testState.isConfigSupportedCalls[0].hardwareAcceleration, "prefer-hardware");
			assert.equal(testState.isConfigSupportedCalls[0].optimizeForLatency, true);
			assert.equal(testState.configureCalls.length, 2);
			assert.equal(testState.configureCalls[0].hardwareAcceleration, "prefer-hardware");
			assert.equal(testState.configureCalls[1].hardwareAcceleration, "prefer-hardware");

			s.push(avccChunk(1, descB));
			await flushMicrotasks();
			s.push(avccChunk(1, descB));
			await flushMicrotasks();

			assert.equal(testState.isConfigSupportedCalls.length, 3);
			assert.equal(testState.isConfigSupportedCalls[1].hardwareAcceleration, "prefer-hardware");
			assert.equal(testState.isConfigSupportedCalls[2].hardwareAcceleration, undefined);
			assert.equal(testState.configureCalls[2].hardwareAcceleration, undefined);
			assert.equal(testState.configureCalls[3].hardwareAcceleration, undefined);
		`)
	})

	t.Run("SoftQueueShedResumesOnKeyframe", func(t *testing.T) {
		runViewerScenario(t, iosQuery, `
			const desc = Uint8Array.from([0x01, 0x64, 0x00, 0x2a, 0xff]);
			let activeDec = null;
			testState.onConfigure = (_cfg, dec) => { activeDec = dec; };
			const s = testState.avccStreams[0];
			s.push(avccChunk(1, desc));
			await flushMicrotasks();
			s.push(avccChunk(2, [0x10]));
			await flushMicrotasks();
			activeDec.emitOutputFrame();
			assert.equal(testState.decodeCalls.length, 1);

			activeDec.decodeQueueSize = 26;
			s.push(avccChunk(3, [0x11]));
			s.push(avccChunk(3, [0x12]));
			s.push(avccChunk(3, [0x13]));
			await flushMicrotasks();

			assert.equal(testState.avccStreams.length, 1);
			assert.equal(s.aborted, false);
			assert.equal(testState.decodeCalls.length, 1);
			assert.equal(testState.events.some((e) => e.detail && e.detail.includes("fell behind")), false);

			activeDec.decodeQueueSize = 2;
			s.push(avccChunk(3, [0x14]));
			await flushMicrotasks();
			assert.equal(testState.decodeCalls.length, 1);

			s.push(avccChunk(2, [0x15]));
			s.push(avccChunk(3, [0x16]));
			await flushMicrotasks();
			assert.equal(testState.avccStreams.length, 1);
			assert.equal(s.aborted, false);
			assert.equal(testState.decodeCalls.length, 3);
			assert.equal(testState.decodeCalls[1].type, "key");
			assert.equal(testState.decodeCalls[2].type, "delta");
		`)
	})

	t.Run("BurstCoalescing", func(t *testing.T) {
		runViewerScenario(t, iosQuery, `
			const desc = Uint8Array.from([0x01, 0x64, 0x00, 0x2a, 0xff]);
			const parts = [avccChunk(1, desc), avccChunk(2, [0xaa])];
			for (let i = 0; i < 30; i++) parts.push(avccChunk(3, [i & 0xff]));
			parts.push(avccChunk(2, [0xbb, 0xcc]));
			parts.push(avccChunk(3, [0xdd, 0xee, 0xff]));

			testState.avccStreams[0].push(concatBytes(...parts));
			await flushMicrotasks();

			assert.equal(testState.configureCalls.length, 1);
			assert.equal(testState.decodeCalls.length, 2);
			assert.deepEqual(testState.decodeCalls.map((c) => [c.type, c.byteLength]), [
				["key", 2],
				["delta", 3],
			]);
		`)
	})

	t.Run("MjpegFallbackBreaksLoop", func(t *testing.T) {
		runViewerScenario(t, iosQuery, `
			const desc = Uint8Array.from([0x01, 0x64, 0x00, 0x2a, 0xff]);
			testState.onDecode = (chunk, dec) => {
				if (chunk.type === "key") dec.decodeQueueSize = 65;
			};
			testState.onAvccConnect = (ctrl) => {
				ctrl.push(concatBytes(
					avccChunk(4, [0xff, 0xd8, 0xff, 0xd9]),
					avccChunk(1, desc),
					avccChunk(2, [0x01]),
					avccChunk(3, [0x02]),
				));
			};
			testState.avccStreams[0].push(concatBytes(
				avccChunk(4, [0xff, 0xd8, 0xff, 0xd9]),
				avccChunk(1, desc),
				avccChunk(2, [0x01]),
				avccChunk(3, [0x02]),
			));

			await flushMicrotasks();
			assert.equal(testState.avccStreams.length, 1);
			assert.equal(testState.avccStreams[0].aborted, true);
			assert.equal(testState.mjpegSrcs.length, 0);

			await advanceTime(1000);
			assert.equal(testState.avccStreams.length, 2);
			assert.equal(testState.avccStreams[1].aborted, true);
			assert.equal(testState.mjpegSrcs.length, 0);

			await advanceTime(1000);
			assert.equal(testState.avccStreams.length, 3);
			assert.equal(testState.mjpegSrcs.length, 1);
			assert.match(testState.mjpegSrcs[0], /\/helper\/SIM-1\/stream\.mjpeg/);
			const lastStatus = [...testState.events].reverse().find((e) => e.type === "status");
			assert.equal(lastStatus.mjpegMode, true);

			await advanceTime(5000);
			assert.equal(testState.avccStreams.length, 3);

			// Verify reconnect() resets the behind counter and keyframe recovery timer works
			testState.onDecode = (_chunk, dec) => { dec.decodeQueueSize = 30; };
			testState.onAvccConnect = (ctrl) => {
				ctrl.push(concatBytes(avccChunk(1, desc), avccChunk(2, [0x01])));
			};
			window.__kongDevice.reconnect();
			await flushMicrotasks();
			assert.equal(testState.avccStreams.length, 4);
			const s4 = testState.avccStreams[3];
			s4.push(avccChunk(3, [0x09]));
			await flushMicrotasks();
			assert.equal(s4.aborted, false);

			await advanceTime(4000);
			assert.equal(s4.aborted, true);
			const behindEv = [...testState.events].reverse().find((e) => e.type === "status" && e.detail);
			assert.equal(behindEv.detail, "Video decoder fell behind. Reconnecting…");
		`)
	})

	t.Run("AndroidSoftQueueResetsVideo", func(t *testing.T) {
		runViewerScenario(t, androidQuery, `
			assert.equal(testState.wsInstances.length, 1);
			const ws = testState.wsInstances[0];
			ws.onopen();
			await flushMicrotasks();

			// SPS NAL configures decoder and requests keyframe
			ws.onmessage({ data: semuPacket(true, 1000, [0, 0, 0, 1, 0x67, 0x42, 0xe0, 0x1e]) });
			await flushMicrotasks();
			assert.equal(testState.configureCalls.length, 1);
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 1);

			let activeDec = testState.decoders[0];
			ws.onmessage({ data: semuPacket(true, 2000, [0, 0, 0, 1, 0x65, 0x01]) });
			await flushMicrotasks();
			assert.equal(testState.decodeCalls.length, 1);

			// Above SOFT_DECODE_QUEUE (24) but <= HARD_DECODE_QUEUE (64): soft-shed without closing decoder
			await advanceTime(600);
			activeDec.decodeQueueSize = 25;
			ws.onmessage({ data: semuPacket(false, 3000, [0, 0, 0, 1, 0x41, 0x01]) });
			await flushMicrotasks();

			assert.equal(activeDec.closedCount, 0);
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 2);
			assert.equal(testState.events.filter((e) => e.detail === "Video decoder restarted.").length, 0);

			// Still awaiting keyframe even once queue drains; non-keyframes drop, keyframe resumes playback
			activeDec.decodeQueueSize = 5;
			ws.onmessage({ data: semuPacket(false, 4000, [0, 0, 0, 1, 0x41, 0x02]) });
			await flushMicrotasks();
			assert.equal(testState.decodeCalls.length, 1);

			ws.onmessage({ data: semuPacket(true, 5000, [0, 0, 0, 1, 0x65, 0x02]) });
			await flushMicrotasks();
			assert.equal(testState.decodeCalls.length, 2);
			assert.equal(activeDec.closedCount, 0);

			// If no keyframe arrives within 4000ms after soft-shedding, recoverDecoder resets the decoder
			await advanceTime(600);
			activeDec.decodeQueueSize = 26;
			ws.onmessage({ data: semuPacket(false, 6000, [0, 0, 0, 1, 0x41, 0x03]) });
			await flushMicrotasks();
			assert.equal(activeDec.closedCount, 0);

			await advanceTime(3999);
			assert.equal(activeDec.closedCount, 0);
			await advanceTime(1);
			assert.equal(activeDec.closedCount, 1);
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 4);
			const restarted = [...testState.events].reverse().find((e) => e.type === "status" && e.detail === "Video decoder restarted.");
			assert.ok(restarted);

			// Reconfigure and hit HARD_DECODE_QUEUE (> 64): immediate decoder restart
			ws.onmessage({ data: semuPacket(true, 7000, [0, 0, 0, 1, 0x67, 0x42, 0xe0, 0x1e]) });
			await flushMicrotasks();
			const dec2 = testState.decoders[1];
			assert.ok(dec2);
			dec2.decodeQueueSize = 65;
			ws.onmessage({ data: semuPacket(false, 8000, [0, 0, 0, 1, 0x41, 0x04]) });
			await flushMicrotasks();
			assert.equal(dec2.closedCount, 1);
			assert.equal(testState.mjpegSrcs.length, 0);
		`)
	})

	t.Run("AndroidConfiguringDeadlock", func(t *testing.T) {
		runViewerScenario(t, androidQuery, `
			let resolveFirst;
			testState.isConfigSupportedImpl = () => new Promise((resolve) => { resolveFirst = resolve; });
			const ws = testState.wsInstances[0];
			ws.onopen();
			await flushMicrotasks();

			ws.onmessage({ data: semuPacket(true, 1000, [0, 0, 0, 1, 0x67, 0x42, 0xe0, 0x1e]) });
			ws.onmessage({ data: semuPacket(true, 2000, [0, 0, 0, 1, 0x67, 0x42, 0xe0, 0x1e]) });
			await flushMicrotasks();
			assert.equal(testState.isConfigSupportedCalls.length, 1);

			// New video session bumps decoderEpoch while first isConfigSupported is in flight
			ws.onmessage({ data: JSON.stringify({ type: "video-session" }) });
			await flushMicrotasks();
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 1);

			resolveFirst({ supported: true, config: { codec: "avc1.42e01e" } });
			await flushMicrotasks();
			assert.equal(testState.configureCalls.length, 0);
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 1);

			// Subsequent SPS must not be stuck behind configuring=true
			testState.isConfigSupportedImpl = async (cfg) => ({ supported: true, config: cfg });
			ws.onmessage({ data: semuPacket(true, 3000, [0, 0, 0, 1, 0x67, 0x64, 0x00, 0x2a]) });
			await flushMicrotasks();
			assert.equal(testState.isConfigSupportedCalls.length, 2);
			assert.equal(testState.configureCalls.length, 1);
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 2);
		`)
	})

	t.Run("AndroidResetVideoThrottle", func(t *testing.T) {
		runViewerScenario(t, androidQuery, `
			const ws = testState.wsInstances[0];
			ws.onopen();
			await flushMicrotasks();

			for (let i = 0; i < 5; i++) {
				ws.onmessage({ data: semuPacket(false, 1000 + i * 10, [0, 0, 0, 1, 0x41, i]) });
			}
			await flushMicrotasks();
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 1);

			await advanceTime(499);
			ws.onmessage({ data: semuPacket(false, 2000, [0, 0, 0, 1, 0x41, 9]) });
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 1);

			await advanceTime(1);
			ws.onmessage({ data: semuPacket(false, 2500, [0, 0, 0, 1, 0x41, 10]) });
			assert.equal(ws.sent.filter((m) => String(m).includes("reset-video")).length, 2);
		`)
	})

	t.Run("WebRTCDisconnectAndFailedReconnect", func(t *testing.T) {
		runViewerScenario(t, androidQuery, `
			window.__kongDevice.pause();
			testState.apiSettings = { streamSettings: { transport: "webrtc" } };
			window.__kongDevice.reconnect();
			await flushMicrotasks();

			assert.equal(testState.webrtcPeers.length, 1);
			assert.equal(testState.webrtcOffers, 1);
			const p1 = testState.webrtcPeers[0];
			p1.emitState("connected", "connected");
			p1.ontrack({ streams: [new MediaStream([{}])] });
			await flushMicrotasks();

			// Transient disconnect that recovers before 3s must not reconnect
			p1.emitState("disconnected", "disconnected");
			await advanceTime(1500);
			assert.equal(p1.closedCount, 0);
			p1.emitState("connected", "connected");
			await advanceTime(3000);
			assert.equal(p1.closedCount, 0);
			assert.equal(testState.webrtcPeers.length, 1);

			// Mixed state (connectionState=connected, iceConnectionState=disconnected) must arm the 3s timer
			p1.emitState("connected", "disconnected");
			await advanceTime(1500);
			assert.equal(p1.closedCount, 0);
			p1.emitState("connected", "connected");
			await advanceTime(3000);
			assert.equal(p1.closedCount, 0);
			assert.equal(testState.webrtcPeers.length, 1);

			// Persistent disconnect drops after 3s and retries after 1s
			p1.emitState("disconnected", "disconnected");
			await advanceTime(2999);
			assert.equal(p1.closedCount, 0);
			await advanceTime(1);
			assert.equal(p1.closedCount, 1);
			assert.equal(testState.webrtcCloses, 1);
			const dropEv = [...testState.events].reverse().find((e) => e.type === "status" && e.detail);
			assert.equal(dropEv.detail, "WebRTC disconnected");

			await advanceTime(999);
			assert.equal(testState.webrtcPeers.length, 1);
			await advanceTime(1);
			assert.equal(testState.webrtcPeers.length, 2);

			// failed state drops immediately and uses backed-off 2s video retry
			const p2 = testState.webrtcPeers[1];
			p2.emitState("failed", "failed");
			assert.equal(p2.closedCount, 1);
			await advanceTime(1999);
			assert.equal(testState.webrtcPeers.length, 2);
			await advanceTime(1);
			assert.equal(testState.webrtcPeers.length, 3);
		`)
	})

	t.Run("RetryExponentialBackoff", func(t *testing.T) {
		runViewerScenario(t, androidQuery, `
			window.__kongDevice.pause();
			testState.apiSettings = { streamSettings: { transport: "webrtc" } };
			window.__kongDevice.reconnect();
			await flushMicrotasks();

			assert.equal(testState.webrtcPeers.length, 1);
			assert.equal(testState.wsInstances.length, 2);
			// Deliver one video frame so the initial 15s connect frameTimer clears
			testState.webrtcPeers[0].ontrack({ streams: [new MediaStream([{}])] });
			await flushMicrotasks();

			const delays = [1000, 2000, 4000, 8000, 15000];
			for (let i = 0; i < delays.length; i++) {
				const idx = i + 1;
				testState.wsInstances[idx].close(1006, "refused");
				await advanceTime(delays[i] - 1);
				assert.equal(testState.wsInstances.length, idx + 1);
				await advanceTime(1);
				assert.equal(testState.wsInstances.length, idx + 2);
			}
			// Successful open resets the input retry backoff back to 1000ms
			const last = testState.wsInstances[testState.wsInstances.length - 1];
			last.onopen();
			last.close(1006, "dropped");
			await advanceTime(999);
			assert.equal(testState.wsInstances.length, delays.length + 2);
			await advanceTime(1);
			assert.equal(testState.wsInstances.length, delays.length + 3);
		`)
	})

	t.Run("IosInputSkipsMjpegPrimeInMjpegMode", func(t *testing.T) {
		runViewerScenario(t, iosQuery, `
			assert.equal(testState.mjpegFetches.length, 1);
			assert.equal(testState.wsInstances.length, 1);
			const desc = Uint8Array.from([0x01, 0x64, 0x00, 0x2a, 0xff, 0xe1]);
			testState.onDecode = (_chunk, dec) => { dec.decodeQueueSize = 70; };
			testState.onAvccConnect = (ctrl) => {
				ctrl.push(concatBytes(
					avccChunk(4, [0xff, 0xd8, 0xff, 0xd9]),
					avccChunk(1, desc),
					avccChunk(2, [0x01]),
					avccChunk(3, [0x02]),
				));
			};
			testState.avccStreams[0].push(concatBytes(
				avccChunk(4, [0xff, 0xd8, 0xff, 0xd9]),
				avccChunk(1, desc),
				avccChunk(2, [0x01]),
				avccChunk(3, [0x02]),
			));
			await flushMicrotasks();
			await advanceTime(1000);
			await advanceTime(2000);
			assert.equal(testState.mjpegSrcs.length, 1);

			// Close iOS input socket while already in mjpegMode -> retries WS without calling primeIosHelper (/stream.mjpeg) again
			testState.wsInstances[0].close(1006, "lost");
			await advanceTime(1000);
			assert.equal(testState.wsInstances.length, 2);
			assert.equal(testState.mjpegFetches.length, 1);
		`)
	})
}
