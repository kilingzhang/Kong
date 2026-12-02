package viewerhtml

const deviceViewerHeadAndCanvasHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width,initial-scale=1,maximum-scale=1,user-scalable=no" />
<title>Kong Device Viewer</title>
<style>
  :root {
    --bg: #f6f7fb;
    --fg: #171926;
    --muted: rgba(23, 25, 38, 0.58);
    --surface: rgba(255, 255, 255, 0.88);
    --border: rgba(23, 25, 38, 0.12);
    --accent: #cc5f43;
    --info: #2589bd;
    --danger: #dc2626;
    --chassis: linear-gradient(145deg, #2b2f3a 0%, #171a22 55%, #0e1016 100%);
    --chassis-rim: rgba(255, 255, 255, 0.22);
    --chassis-shadow: 0 28px 64px rgba(15, 18, 28, 0.34), 0 8px 20px rgba(15, 18, 28, 0.20);
  }
  [data-theme="dark"] {
    --bg: #10131e;
    --fg: #eef0f8;
    --muted: rgba(238, 240, 248, 0.58);
    --surface: rgba(28, 32, 48, 0.88);
    --border: rgba(238, 240, 248, 0.12);
    --chassis: linear-gradient(145deg, #353b4a 0%, #1d212c 55%, #11141c 100%);
    --chassis-rim: rgba(255, 255, 255, 0.18);
    --chassis-shadow: 0 32px 72px rgba(0, 0, 0, 0.62), 0 10px 24px rgba(0, 0, 0, 0.42);
  }
  * { box-sizing: border-box; -webkit-user-select: none; user-select: none; }
  html, body {
    margin: 0; padding: 0; width: 100%; height: 100%;
    overflow: hidden; background: var(--bg); color: var(--fg);
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", sans-serif;
  }
  #stage {
    position: relative; width: 100%; height: 100%;
    display: flex; align-items: center; justify-content: center;
    outline: none; overflow: hidden;
    perspective: 1400px;
  }
  #stage.orbiting { cursor: grabbing; }
  #stage:focus-visible::after {
    content: ""; position: absolute; inset: 0; pointer-events: none;
    box-shadow: inset 0 0 0 2px var(--accent);
    z-index: 30;
  }
  #chassis-wrap {
    position: relative;
    display: flex; align-items: center; justify-content: center;
    transform-style: preserve-3d;
    transition: transform 220ms cubic-bezier(0.23, 1, 0.32, 1);
  }
  #chassis-wrap.dragging { transition: none; }
  #chassis {
    position: relative;
    display: flex; align-items: center; justify-content: center;
    transition: padding 200ms ease, border-radius 200ms ease, box-shadow 200ms ease, background 200ms ease;
  }
  #chassis.mode-phone {
    padding: 11px;
    border-radius: 36px;
    background: var(--chassis);
    box-shadow: var(--chassis-shadow), inset 0 0 0 1px var(--chassis-rim);
  }
  #chassis.mode-flat {
    padding: 0;
    border-radius: 12px;
    background: #000;
    box-shadow: 0 8px 28px rgba(0,0,0,0.22);
  }
  #screen-frame {
    position: relative;
    overflow: hidden;
    background: #000;
    touch-action: none;
    cursor: pointer;
  }
  #chassis.mode-phone #screen-frame { border-radius: 26px; }
  #chassis.mode-flat #screen-frame { border-radius: 10px; }
  #video-canvas, #mjpeg-img {
    position: absolute; top: 0; left: 0;
    display: block;
    transform-origin: center center;
  }
  #mjpeg-img { object-fit: contain; pointer-events: none; }
  .hidden { display: none !important; }
  #ax-layer {
    position: absolute; inset: 0; pointer-events: none; z-index: 12;
  }
  .ax-box {
    position: absolute;
    border: 1px solid rgba(37, 137, 189, 0.85);
    background: rgba(37, 137, 189, 0.12);
  }
  .ax-label {
    position: absolute; top: -15px; left: 0; max-width: 100%;
    overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
    background: var(--info); color: #fff; font-size: 9px; line-height: 14px;
    padding: 0 4px; border-radius: 3px;
  }
  #status-overlay {
    position: absolute; inset: 0; z-index: 25;
    display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px;
    background: var(--bg); padding: 20px; text-align: center;
  }
  #status-overlay .title { font-size: 13px; font-weight: 600; color: var(--fg); }
  #status-overlay .msg { font-size: 12px; color: var(--muted); max-width: 300px; line-height: 1.45; }
  #status-overlay.error .msg { color: var(--danger); }
  .spinner {
    width: 18px; height: 18px; border-radius: 50%;
    border: 2px solid var(--border); border-top-color: var(--accent);
    animation: spin 0.8s linear infinite;
  }
  @keyframes spin { to { transform: rotate(360deg); } }
  .btn {
    border: 1px solid var(--border); background: var(--surface); color: var(--fg);
    border-radius: 7px; padding: 5px 12px; font-size: 12px; font-weight: 500;
    cursor: pointer;
  }
  .btn:hover { filter: brightness(0.96); }
  #input-banner {
    position: absolute; left: 50%; bottom: 10px; transform: translateX(-50%);
    z-index: 20; pointer-events: none;
    background: var(--surface); border: 1px solid var(--border);
    color: var(--muted); font-size: 11px; padding: 4px 10px; border-radius: 8px;
    backdrop-filter: blur(8px);
  }
  #fold-bar, #duo-bar {
    position: absolute; bottom: 12px; left: 12px; z-index: 22;
    display: flex; align-items: center; gap: 6px;
  }
  .fold-group {
    display: flex; gap: 3px; background: var(--surface); border: 1px solid var(--border);
    padding: 3px 5px; border-radius: 9px; backdrop-filter: blur(8px);
  }
  .fold-group button {
    border: none; background: transparent; color: var(--fg); font-size: 11px;
    font-weight: 500; padding: 3px 8px; border-radius: 6px; cursor: pointer;
    transition: background 120ms ease, opacity 120ms ease;
  }
  .fold-group button:hover:not(:disabled) { background: var(--border); }
  .fold-group button.active {
    background: var(--accent); color: #fff;
  }
  .fold-group button:disabled { opacity: 0.45; cursor: default; }
  .fold-err {
    display: inline-flex; align-items: center; justify-content: center;
    width: 18px; height: 18px; border-radius: 9px;
    background: var(--danger); color: #fff; font-size: 11px; font-weight: 700;
    cursor: help;
  }
</style>
</head>
<body>
<div id="stage" tabindex="0" role="application" aria-label="Device screen">
  <div id="chassis-wrap">
    <div id="chassis" class="mode-phone">
      <div id="screen-frame">
        <canvas id="video-canvas"></canvas>
        <img id="mjpeg-img" class="hidden" alt="" draggable="false" />
        <div id="ax-layer" class="hidden"></div>
      </div>
    </div>
  </div>
  <div id="input-banner" class="hidden"></div>
  <div id="fold-bar" class="hidden" aria-label="Android fold controls">
    <div class="fold-group">
      <button id="fold-btn" type="button" title="Fold device">Fold</button>
      <button id="unfold-btn" type="button" title="Unfold device">Unfold</button>
    </div>
    <span id="fold-err" class="fold-err hidden" role="alert">!</span>
  </div>
  <div id="duo-bar" class="hidden" aria-label="iPhone Duo controls">
    <div class="fold-group" role="group" aria-label="Fold shape">
      <button id="duo-closed-btn" type="button" title="Closed">Closed</button>
      <button id="duo-half-btn" type="button" title="Book">Book</button>
      <button id="duo-open-btn" type="button" title="Open">Open</button>
    </div>
    <div class="fold-group" role="group" aria-label="Device stance">
      <button id="duo-laptop-btn" type="button" title="Laptop stand">Laptop</button>
      <button id="duo-tent-btn" type="button" title="Tent stand">Tent</button>
    </div>
    <span id="duo-err" class="fold-err hidden" role="alert">!</span>
  </div>
  <div id="status-overlay">
    <div class="spinner" id="status-spinner"></div>
    <div class="title" id="status-title"></div>
    <div class="msg" id="status-msg">Connecting video…</div>
    <button class="btn hidden" id="reconnect-btn" type="button">Reconnect</button>
  </div>
</div>
<script>
(() => {
  const params = new URLSearchParams(location.search);
  const viewId = params.get("viewId") || "";
  const hostId = params.get("hostId") || "local";
  const deviceId = params.get("deviceId") || "";
  const platform = params.get("platform") || "ios";
  const deviceName = params.get("name") || "Device";
  const isFloating = params.get("floating") === "1";
  const theme = params.get("theme") || "light";
  const accent = params.get("accent") || "";
  document.documentElement.dataset.theme = theme;
  if (accent) document.documentElement.style.setProperty("--accent", accent);

  const stage = document.getElementById("stage");
  const chassisWrap = document.getElementById("chassis-wrap");
  const chassis = document.getElementById("chassis");
  const screenFrame = document.getElementById("screen-frame");
  const canvas = document.getElementById("video-canvas");
  const ctx2d = canvas.getContext("2d");
  const mjpegImg = document.getElementById("mjpeg-img");
  const axLayer = document.getElementById("ax-layer");
  const statusOverlay = document.getElementById("status-overlay");
  const statusSpinner = document.getElementById("status-spinner");
  const statusTitle = document.getElementById("status-title");
  const statusMsg = document.getElementById("status-msg");
  const reconnectBtn = document.getElementById("reconnect-btn");
  const inputBanner = document.getElementById("input-banner");
  const foldBar = document.getElementById("fold-bar");
  const foldBtn = document.getElementById("fold-btn");
  const unfoldBtn = document.getElementById("unfold-btn");
  const foldErrEl = document.getElementById("fold-err");
  const duoBar = document.getElementById("duo-bar");
  const duoClosedBtn = document.getElementById("duo-closed-btn");
  const duoHalfBtn = document.getElementById("duo-half-btn");
  const duoOpenBtn = document.getElementById("duo-open-btn");
  const duoLaptopBtn = document.getElementById("duo-laptop-btn");
  const duoTentBtn = document.getElementById("duo-tent-btn");
  const duoErrEl = document.getElementById("duo-err");
  statusTitle.textContent = deviceName;

  const isIOS = platform === "ios";
  const vendor = isIOS ? "/vendor/serve-sim" : "/vendor/serve-emu";
  const encDev = encodeURIComponent(deviceId);
  const hubHttp = (p) => {
    const sep = p.includes("?") ? "&" : "?";
    return location.origin + "/api/device-hub" + vendor + p + sep + "hostId=" + encodeURIComponent(hostId);
  };
  const hubWs = (p) => {
    const wsProto = location.protocol === "https:" ? "wss:" : "ws:";
    const sep = p.includes("?") ? "&" : "?";
    return wsProto + "//" + location.host + "/api/device-hub" + vendor + p + sep + "hostId=" + encodeURIComponent(hostId);
  };

  function postEvent(payload) {
    fetch("/_kong/event", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ viewId, ...payload }),
      keepalive: true,
    }).catch(() => {});
  }

  // Presentation & 3D orbit state
  let preferredPresentation = isFloating ? "flat" : "phone";
  let presentation = preferredPresentation;
  let tiltX = 0, tiltY = 0;
  let axEnabled = false;
  let axTimer = null;
  let eventLogSource = null;
  let fgSource = null;

  // Screen & layout sizing
  let screen = null;
  let hasFrame = false;
  let mjpegMode = false;
  let inputConnected = false;

  function effectivePresentation() {
    if (isFloating || axEnabled || mjpegMode) return "flat";
    return preferredPresentation;
  }

  function applyChassisMode() {
    presentation = effectivePresentation();
    chassis.classList.toggle("mode-phone", presentation === "phone");
    chassis.classList.toggle("mode-flat", presentation !== "phone");
    if (presentation !== "phone") {
      tiltX = 0; tiltY = 0;
    }
    chassisWrap.style.transform = presentation === "phone"
      ? "rotateX(" + tiltX.toFixed(2) + "deg) rotateY(" + tiltY.toFixed(2) + "deg)"
      : "";
    layoutFrame();
  }

  function screenAspect() {
    if (!screen || !screen.width || !screen.height) return isIOS ? 9 / 19.5 : 9 / 20;
    const land = screen.orientation === "landscape_left" || screen.orientation === "landscape_right";
    const w = land ? Math.max(screen.width, screen.height) : Math.min(screen.width, screen.height);
    const h = land ? Math.min(screen.width, screen.height) : Math.max(screen.width, screen.height);
    return w / h;
  }
  function screenRotationDeg() {
    if (!isIOS || !screen || screen.width > screen.height) return 0;
    if (screen.orientation === "landscape_left") return 90;
    if (screen.orientation === "landscape_right") return -90;
    if (screen.orientation === "portrait_upside_down") return 180;
    return 0;
  }
  function layoutFrame() {
    const pad = presentation === "phone" ? 44 : (isFloating ? 8 : 20);
    const availW = Math.max(60, stage.clientWidth - pad);
    const availH = Math.max(80, stage.clientHeight - pad);
    const aspect = screenAspect();
    let fw = availW, fh = fw / aspect;
    if (fh > availH) { fh = availH; fw = fh * aspect; }
    fw = Math.max(40, Math.floor(fw));
    fh = Math.max(60, Math.floor(fh));
    screenFrame.style.width = fw + "px";
    screenFrame.style.height = fh + "px";
    const rot = screenRotationDeg();
    const sideways = rot === 90 || rot === -90;
    const applyMedia = (el) => {
      if (sideways) {
        el.style.width = fh + "px";
        el.style.height = fw + "px";
        el.style.left = ((fw - fh) / 2) + "px";
        el.style.top = ((fh - fw) / 2) + "px";
        el.style.transform = "rotate(" + rot + "deg)";
      } else {
        el.style.width = fw + "px";
        el.style.height = fh + "px";
        el.style.left = "0px";
        el.style.top = "0px";
        el.style.transform = rot ? ("rotate(" + rot + "deg)") : "";
      }
    };
    applyMedia(canvas);
    applyMedia(mjpegImg);
  }
  new ResizeObserver(layoutFrame).observe(stage);

  function setStatus(st, detail) {
    postEvent({ type: "status", status: st, detail: detail || "", mjpegMode });
    if (st === "streaming") {
      hasFrame = true;
      statusOverlay.classList.add("hidden");
      return;
    }
    statusOverlay.classList.remove("hidden");
    statusOverlay.classList.toggle("error", st === "error");
    statusSpinner.classList.toggle("hidden", st === "error");
    reconnectBtn.classList.toggle("hidden", st !== "error");
    statusMsg.textContent = detail || (st === "error" ? "Stream failed." : "Connecting video…");
  }

  function setInputState(connected, detail) {
    inputConnected = connected;
    postEvent({ type: "input", inputConnected: connected, detail: detail || "" });
    if (!connected && hasFrame) {
      inputBanner.textContent = detail ? ("Input disconnected (" + detail + "), reconnecting…") : "Input disconnected, reconnecting…";
      inputBanner.classList.remove("hidden");
    } else {
      inputBanner.classList.add("hidden");
    }
    updateDuoControlsUI();
  }

  // Stream protocol constants (exact match with t3code packages/client-runtime/src/device/stream.ts)
  const encoder = new TextEncoder();
  const decoder = new TextDecoder();
  const IOS_MSG_TOUCH = 0x03;
  const IOS_MSG_BUTTON = 0x04;
  const IOS_MSG_KEY = 0x06;
  const IOS_MSG_ORIENTATION = 0x07;
  const IOS_MSG_DUO_CONTROL = 0x10;
  const IOS_TAG_SCREEN_CONFIG = 0x82;
  const IOS_TAG_INPUT_ADMITTED = 0x83;
  const IOS_TAG_CONTROL_REPLY = 0x90;
  const SEMU_MAGIC = 0x53454d55;
  const SEMU_HEADER_BYTES = 16;
  const SEMU_FLAG_KEY = 1;
  const SOFT_DECODE_QUEUE = 24;
  const HARD_DECODE_QUEUE = 64;
  const KEYFRAME_RECOVERY_MS = 4000;
  const BEHIND_WINDOW_MS = 30000;
  const MAX_BEHIND_BEFORE_MJPEG = 3;
  const KEYFRAME_REQ_COOLDOWN_MS = 500;
  const RETRY_BASE_MS = 1000;
  const RETRY_MAX_MS = 15000;
  const FRAME_DURATION_US = 16667;
  const IOS_ORIENTATIONS = ["portrait", "landscape_left", "portrait_upside_down", "landscape_right"];
  const HID_USAGE = {
    Enter:0x28, Escape:0x29, Backspace:0x2a, Tab:0x2b, Space:0x2c, Minus:0x2d, Equal:0x2e,
    BracketLeft:0x2f, BracketRight:0x30, Backslash:0x31, Semicolon:0x33, Quote:0x34, Backquote:0x35,
    Comma:0x36, Period:0x37, Slash:0x38, Delete:0x4c, ArrowRight:0x4f, ArrowLeft:0x50,
    ArrowDown:0x51, ArrowUp:0x52, NumpadDivide:0x54, NumpadMultiply:0x55, NumpadSubtract:0x56,
    NumpadAdd:0x57, NumpadEnter:0x58, Numpad1:0x59, Numpad2:0x5a, Numpad3:0x5b, Numpad4:0x5c,
    Numpad5:0x5d, Numpad6:0x5e, Numpad7:0x5f, Numpad8:0x60, Numpad9:0x61, Numpad0:0x62,
    NumpadDecimal:0x63, NumpadEqual:0x67, ControlLeft:0xe0, ShiftLeft:0xe1, AltLeft:0xe2,
    MetaLeft:0xe3, ControlRight:0xe4, ShiftRight:0xe5, AltRight:0xe6, MetaRight:0xe7
  };
  const ANDROID_KEYCODE = {
    ArrowUp:19, ArrowDown:20, ArrowLeft:21, ArrowRight:22, Tab:61, Enter:66, Backspace:67,
    Delete:112, Home:122, End:123, PageUp:92, PageDown:93
  };
  function hidUsageForCode(code) {
    if (/^Key[A-Z]$/.test(code)) return 0x04 + (code.charCodeAt(3) - 65);
    if (/^Digit[1-9]$/.test(code)) return 0x1e + (code.charCodeAt(5) - 49);
    if (code === "Digit0") return 0x27;
    return HID_USAGE[code] ?? null;
  }
  function taggedJson(tag, payload) {
    const json = encoder.encode(JSON.stringify(payload));
    const out = new Uint8Array(1 + json.length);
    out[0] = tag;
    out.set(json, 1);
    return out;
  }
  function avcCodecString(bytes) {
    if (bytes.length < 4) return "avc1.42E01E";
    const h = (b) => b.toString(16).padStart(2, "0");
    return "avc1." + h(bytes[1]) + h(bytes[2]) + h(bytes[3]);
  }
  function parseSemuPacket(raw) {
    const bytes = new Uint8Array(raw);
    if (bytes.byteLength > SEMU_HEADER_BYTES) {
      const view = new DataView(raw, 0, SEMU_HEADER_BYTES);
      if (view.getUint32(0, false) === SEMU_MAGIC && view.getUint8(4) === 1) {
        const pts = view.getBigUint64(8, false);
        return {
          data: bytes.subarray(SEMU_HEADER_BYTES),
          isKey: (view.getUint8(5) & SEMU_FLAG_KEY) !== 0,
          timestamp: pts <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(pts) : null,
        };
      }
    }
    return { data: bytes, isKey: null, timestamp: null };
  }
  function scanAccessUnit(buf) {
    let isKey = false, sps = null, i = 0;
    while (i + 2 < buf.length) {
      if (buf[i] === 0 && buf[i + 1] === 0) {
        let len = 0;
        if (buf[i + 2] === 1) len = 3;
        else if (i + 3 < buf.length && buf[i + 2] === 0 && buf[i + 3] === 1) len = 4;
        if (len) {
          const nal = buf[i + len] & 0x1f;
          if (nal === 7 && !sps) sps = buf.subarray(i + len);
          if (nal === 5) isKey = true;
          i += len + 1;
          continue;
        }
      }
      i++;
    }
    return { isKey, sps };
  }
  class AvccDemuxer {
    constructor() { this.buf = new Uint8Array(65536); this.len = 0; }
    push(bytes) {
      if (this.len + bytes.length > this.buf.length) {
        let cap = this.buf.length;
        while (cap < this.len + bytes.length) cap *= 2;
        const next = new Uint8Array(cap);
        next.set(this.buf.subarray(0, this.len));
        this.buf = next;
      }
      this.buf.set(bytes, this.len);
      this.len += bytes.length;
      const chunks = [];
      const tags = { 1:"description", 2:"keyframe", 3:"delta", 4:"seed", 7:"end" };
      let off = 0;
      while (this.len - off >= 4) {
        const view = new DataView(this.buf.buffer, this.buf.byteOffset + off, 4);
        const frameLen = view.getUint32(0, false);
        if (this.len - off - 4 < frameLen) break;
        if (frameLen >= 1) {
          const type = tags[this.buf[off + 4]];
          if (type) chunks.push({ type, payload: this.buf.slice(off + 5, off + 4 + frameLen) });
        }
        off += 4 + frameLen;
      }
      if (off > 0) {
        this.buf.copyWithin(0, off, this.len);
        this.len -= off;
      }
      return chunks;
    }
  }

  let stopped = true;
  let generation = 0;
  let videoGen = 0;
  let decodedGen = -1;
  let decoderEpoch = 0;
  let videoDecoder = null;
  let awaitingKeyframe = true;
  let configuring = false;
  let ts = 0;
  let socket = null;
  let iosAdmitted = false;
  let iosInputUnavailable = false;
  let videoAbort = null;
  let videoAbortReason = "";
  let keyframeRecoveryTimer = null;
  let iosBehindEvents = [];
  const codecSupportCache = new Map();
  let peer = null;
  let firstFrame = false;
  let frameTimer = null;
  let retryTimers = {};
  let retryAttempts = {};
  let lastKeyframeReqMs = -Infinity;
  let lastHomePress = -Infinity;
  const webCodecsOK = typeof VideoDecoder !== "undefined" && typeof EncodedVideoChunk !== "undefined";

  function resetRetry(key) { if (key) delete retryAttempts[key]; else retryAttempts = {}; }
  function clearFrameTimer() { if (frameTimer) { clearTimeout(frameTimer); frameTimer = null; } }
  function connecting(detail) {
    firstFrame = false;
    if (!frameTimer) {
      frameTimer = setTimeout(() => fail("No video received from the device. Reconnect to try again."), 15000);
    }
    setStatus("connecting", detail);
  }
  function frameReceived() {
    if (firstFrame) return;
    firstFrame = true;
    clearFrameTimer();
    resetRetry("video");
    setStatus("streaming");
  }
  function paint(source, w, h) {
    if (stopped || !ctx2d || !w || !h) return;
    if (canvas.width !== w || canvas.height !== h) {
      canvas.width = w;
      canvas.height = h;
    }
    ctx2d.drawImage(source, 0, 0, w, h);
    if (!isIOS && (!screen || screen.width !== w || screen.height !== h)) {
      screen = { width: w, height: h, orientation: w > h ? "landscape_left" : "portrait" };
      postEvent({ type: "screen", width: w, height: h, orientation: screen.orientation });
      layoutFrame();
      void probeAndroidFoldable();
    }
    frameReceived();
    if (!isIOS && androidFold && androidFold.supported) updateAndroidFoldUI();
  }
  function clearKeyframeRecovery() {
    if (keyframeRecoveryTimer) {
      clearTimeout(keyframeRecoveryTimer);
      keyframeRecoveryTimer = null;
    }
  }
  function closeDecoder() {
    decoderEpoch++;
    configuring = false;
    clearKeyframeRecovery();
    try { videoDecoder?.close(); } catch {}
    videoDecoder = null;
    awaitingKeyframe = true;
  }
  function abortIosBehind() {
    if (!videoAbort || videoAbort.signal.aborted) return;
    videoAbortReason = "behind";
    videoAbort.abort();
    closeDecoder();
  }
  function armKeyframeRecovery() {
    if (stopped || keyframeRecoveryTimer) return;
    if (isIOS) {
      const ac = videoAbort;
      keyframeRecoveryTimer = setTimeout(() => {
        keyframeRecoveryTimer = null;
        if (!stopped && isIOS && awaitingKeyframe && videoAbort === ac) {
          abortIosBehind();
        }
      }, KEYFRAME_RECOVERY_MS);
      return;
    }
    const ws = socket;
    const fg = videoGen;
    keyframeRecoveryTimer = setTimeout(() => {
      keyframeRecoveryTimer = null;
      if (!stopped && !isIOS && awaitingKeyframe && socket === ws && videoGen === fg) {
        recoverDecoder();
      }
    }, KEYFRAME_RECOVERY_MS);
  }
  function scheduleRetry(key, fn) {
    if (stopped || retryTimers[key]) return;
    const attempt = retryAttempts[key] || 0;
    retryAttempts[key] = attempt + 1;
    const delay = Math.min(RETRY_MAX_MS, RETRY_BASE_MS * Math.pow(2, Math.min(attempt, 4)));
    retryTimers[key] = setTimeout(() => { delete retryTimers[key]; fn(); }, delay);
  }
  function fail(detail) {
    if (stopped) return;
    stopStream();
    setInputState(false, detail);
    setStatus("error", detail);
  }
  function fallBackToMjpeg() {
    if (stopped || mjpegMode || !isIOS) return;
    mjpegMode = true;
    applyChassisMode();
    videoAbortReason = "";
    videoAbort?.abort();
    videoAbort = null;
    closeDecoder();
    canvas.classList.add("hidden");
    mjpegImg.classList.remove("hidden");
    connecting();
    mjpegImg.onload = () => { if (mjpegImg.naturalWidth > 0) frameReceived(); };
    mjpegImg.onerror = () => { if (!stopped && mjpegMode) fail("Could not receive device MJPEG stream."); };
    mjpegImg.src = hubHttp("/helper/" + encDev + "/stream.mjpeg");
    const pollMjpeg = () => {
      if (stopped || !mjpegMode || firstFrame) return;
      if (mjpegImg.naturalWidth > 0 && mjpegImg.naturalHeight > 0) frameReceived();
      else setTimeout(pollMjpeg, 250);
    };
    pollMjpeg();
  }
  function requestKeyframe(force) {
    if (isIOS || !socket || socket.readyState !== WebSocket.OPEN) return;
    const now = Date.now();
    if (!force && now - lastKeyframeReqMs < KEYFRAME_REQ_COOLDOWN_MS) return;
    lastKeyframeReqMs = now;
    socket.send(JSON.stringify({ type: "reset-video", ack: false }));
  }
  function recoverDecoder() {
    if (isIOS) fallBackToMjpeg();
    else {
      closeDecoder();
      connecting("Video decoder restarted.");
      requestKeyframe(true);
    }
  }
  function makeDecoder(fg) {
    const dec = new VideoDecoder({
      output: (frame) => {
        try {
          if (videoDecoder === dec && (!isIOS || fg === videoGen)) {
            decodedGen = fg;
            paint(frame, frame.displayWidth, frame.displayHeight);
          }
        } finally { frame.close(); }
      },
      error: () => {
        if (stopped || videoDecoder !== dec) return;
        recoverDecoder();
      },
    });
    return dec;
  }
  function decoderConfigKey(cfg) {
    let key = cfg.codec || "";
    if (cfg.description && cfg.description.length) {
      const bytes = cfg.description instanceof Uint8Array ? cfg.description : new Uint8Array(cfg.description);
      key += ":";
      for (let i = 0; i < bytes.length; i++) {
        key += bytes[i].toString(16).padStart(2, "0");
      }
    }
    return key;
  }
  async function probeDecoderSupport(base) {
    const hwCfg = { ...base, hardwareAcceleration: "prefer-hardware" };
    const hwSup = await VideoDecoder.isConfigSupported(hwCfg).catch(() => ({ supported: false }));
    if (hwSup && hwSup.supported) return "prefer-hardware";
    const swSup = await VideoDecoder.isConfigSupported(base).catch(() => ({ supported: false }));
    return (swSup && swSup.supported) ? "no-preference" : "unsupported";
  }
  async function configureDecoder(cfg, isCurrent, fg) {
    const epoch = decoderEpoch;
    const base = { ...cfg, optimizeForLatency: true };
    const key = decoderConfigKey(cfg);
    let mode = codecSupportCache.get(key);
    if (!mode) {
      mode = await probeDecoderSupport(base);
      if (codecSupportCache.size >= 32) codecSupportCache.clear();
      codecSupportCache.set(key, mode);
    }
    if (!isCurrent() || epoch !== decoderEpoch) return false;
    if (mode === "unsupported") {
      if (!isIOS) fail("Browser cannot decode " + cfg.codec);
      return false;
    }
    const chosen = mode === "prefer-hardware" ? { ...base, hardwareAcceleration: "prefer-hardware" } : base;
    try {
      if (!videoDecoder || videoDecoder.state === "closed") videoDecoder = makeDecoder(fg);
      videoDecoder.configure(chosen);
      return true;
    } catch (e) {
      if (mode === "prefer-hardware") {
        try {
          if (!videoDecoder || videoDecoder.state === "closed") videoDecoder = makeDecoder(fg);
          videoDecoder.configure(base);
          codecSupportCache.set(key, "no-preference");
          return true;
        } catch (e2) {
          if (!isIOS) fail("Video decoder error: " + e2.message);
          return false;
        }
      }
      if (!isIOS) fail("Video decoder error: " + e.message);
      return false;
    }
  }
  function decodeChunk(isKey, data, pts) {
    if (!videoDecoder || videoDecoder.state !== "configured") return;
    const q = videoDecoder.decodeQueueSize;
    if (q > HARD_DECODE_QUEUE) {
      if (!isIOS) { recoverDecoder(); return; }
      abortIosBehind();
      return;
    }
    if (q > SOFT_DECODE_QUEUE) {
      awaitingKeyframe = true;
      armKeyframeRecovery();
      if (!isIOS) requestKeyframe(false);
      return;
    }
    if (awaitingKeyframe) {
      if (!isKey) return;
      awaitingKeyframe = false;
      clearKeyframeRecovery();
    }
    try {
      videoDecoder.decode(new EncodedVideoChunk({
        type: isKey ? "key" : "delta",
        timestamp: pts ?? ts,
        data,
      }));
      ts += FRAME_DURATION_US;
    } catch { recoverDecoder(); }
  }

  function trimIosBurst(chunks) {
    if (chunks.length <= 1) return chunks;
    let lastKeyIdx = -1;
    let videoCount = 0;
    for (let i = 0; i < chunks.length; i++) {
      const t = chunks[i].type;
      if (t === "keyframe" || t === "delta") {
        videoCount++;
        if (t === "keyframe") lastKeyIdx = i;
      }
    }
    if (lastKeyIdx <= 0) return chunks;
    const behind = awaitingKeyframe || (videoDecoder && videoDecoder.decodeQueueSize > 4) || videoCount > SOFT_DECODE_QUEUE;
    if (!behind) return chunks;
    let latestDesc = null;
    let latestSeed = null;
    const out = [];
    for (let i = 0; i < lastKeyIdx; i++) {
      const ch = chunks[i];
      if (ch.type === "description") latestDesc = ch;
      else if (ch.type === "seed") latestSeed = ch;
      else if (ch.type === "end") out.push(ch);
    }
    if (latestSeed) out.push(latestSeed);
    if (latestDesc) out.push(latestDesc);
    for (let i = lastKeyIdx; i < chunks.length; i++) {
      out.push(chunks[i]);
    }
    return out;
  }

  async function primeIosHelper(gen) {
    const ac = new AbortController();
    const t = setTimeout(() => ac.abort(), 2000);
    try {
      const resp = await fetch(hubHttp("/helper/" + encDev + "/stream.mjpeg"), { signal: ac.signal });
      if (stopped || generation !== gen) return;
      await resp.body?.getReader().read();
    } catch {} finally { clearTimeout(t); ac.abort(); }
  }

  async function readIosVideo() {
    const gen = generation;
    const fg = ++videoGen;
    const demux = new AvccDemuxer();
    const ac = new AbortController();
    videoAbort = ac;
    videoAbortReason = "";
    const isCurrent = () => !stopped && generation === gen && videoGen === fg && videoAbort === ac;
    let detail;
    try {
      const resp = await fetch(hubHttp("/helper/" + encDev + "/stream.avcc"), { signal: ac.signal });
      if (!isCurrent()) { resp.body?.cancel(); return; }
      if (resp.status === 409) {
        const body = await resp.json().catch(() => null);
        if (body && body.error === "stream_transport_locked" && body.transport === "webrtc") {
          videoAbort = null;
          videoAbortReason = "";
          void startWebRtc({ transport: "webrtc" });
          return;
        }
      }
      if (!resp.ok || !resp.body) throw new Error("stream HTTP " + resp.status);
      const reader = resp.body.getReader();
      for (;;) {
        const timer = setTimeout(() => {
          if (isCurrent()) {
            videoAbortReason = "stalled";
            detail = "Video stalled. Reconnecting…";
            ac.abort();
          }
        }, 15000);
        let res;
        try { res = await reader.read(); } finally { clearTimeout(timer); }
        if (!isCurrent()) return;
        if (res.done) break;
        for (const chunk of trimIosBurst(demux.push(res.value))) {
          if (ac.signal.aborted) break;
          if (chunk.type === "seed") {
            createImageBitmap(new Blob([chunk.payload], { type: "image/jpeg" })).then((bmp) => {
              try { if (isCurrent() && decodedGen !== fg) paint(bmp, bmp.width, bmp.height); }
              finally { bmp.close(); }
            }).catch(() => {});
          } else if (chunk.type === "description") {
            clearKeyframeRecovery();
            awaitingKeyframe = true;
            const ok = await configureDecoder({ codec: avcCodecString(chunk.payload), description: chunk.payload }, isCurrent, fg);
            if (!isCurrent()) return;
            if (ac.signal.aborted) { await reader.cancel().catch(() => {}); break; }
            if (!ok) { await reader.cancel().catch(() => {}); fallBackToMjpeg(); return; }
          } else if (chunk.type === "keyframe" || chunk.type === "delta") {
            decodeChunk(chunk.type === "keyframe", chunk.payload);
          } else if (chunk.type === "end") {
            fail("Device stream ended.");
            return;
          }
        }
        if (ac.signal.aborted) {
          await reader.cancel().catch(() => {});
          break;
        }
      }
    } catch (e) {
      if (!isCurrent()) return;
      detail = detail || (videoAbortReason === "behind" || ac.signal.aborted ? "Video decoder fell behind. Reconnecting…" : e.message);
    }
    if (isCurrent()) {
      const wasBehind = videoAbortReason === "behind";
      videoAbort = null;
      videoAbortReason = "";
      closeDecoder();
      if (wasBehind) {
        const now = Date.now();
        iosBehindEvents = iosBehindEvents.filter((t) => now - t < BEHIND_WINDOW_MS);
        iosBehindEvents.push(now);
        if (iosBehindEvents.length >= MAX_BEHIND_BEFORE_MJPEG) {
          fallBackToMjpeg();
          return;
        }
        detail = detail || "Video decoder fell behind. Reconnecting…";
      }
      connecting(detail);
      scheduleRetry("video", () => void readIosVideo());
    }
  }

  function closePeer() {
    if (!peer) return;
    const cur = peer;
    peer = null;
    try { cur.cleanup?.(); } catch {}
    try { cur.conn.close(); } catch {}
    cur.video.srcObject = null;
    cur.video.remove();
    const closePath = isIOS ? ("/helper/" + encDev + "/webrtc/close") : ("/webrtc/close?device=" + encDev);
    fetch(hubHttp(closePath), {
      method: "POST", keepalive: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ sessionId: cur.sessionId }),
    }).catch(() => {});
  }

  async function startWebRtc(settings) {
    if (typeof RTCPeerConnection === "undefined") return fail("WebRTC is unavailable in this WebView.");
    const gen = generation;
    const fg = ++videoGen;
    closePeer();
    const conn = new RTCPeerConnection({
      iceServers: settings.iceServers || [],
      iceTransportPolicy: settings.iceTransportPolicy || "all",
    });
    const video = document.createElement("video");
    video.muted = true; video.playsInline = true;
    video.style.cssText = "position:fixed;width:1px;height:1px;opacity:0;pointer-events:none;left:0;top:0";
    document.body.append(video);
    const sid = (crypto.randomUUID ? crypto.randomUUID() : String(Date.now()) + "-" + Math.random().toString(16).slice(2));
    const cur = { conn, sessionId: sid, video };
    peer = cur;
`

const PageHTML = deviceViewerHeadAndCanvasHTML + deviceViewerWebRTCAndInputHTML
