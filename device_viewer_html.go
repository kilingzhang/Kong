package main

// deviceViewerHTML is the self-contained interactive iOS Simulator / Android Emulator
// stream viewer loaded inside Kong's embedded WKWebView over the loopback deviceViewBridge.
// It speaks expo-device-hub's exact serve-sim (AVCC / WebRTC / MJPEG + binary HID WS + AX + SSE)
// and serve-emu (SEMU H.264 WS / WebRTC + JSON input + AX + fold) protocols, aligned with T3 Code.
const deviceViewerHTML = `<!doctype html>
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
  const SOFT_DECODE_QUEUE = 8;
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
  let peer = null;
  let firstFrame = false;
  let frameTimer = null;
  let retryTimers = {};
  let lastHomePress = -Infinity;
  const webCodecsOK = typeof VideoDecoder !== "undefined" && typeof EncodedVideoChunk !== "undefined";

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
  function closeDecoder() {
    decoderEpoch++;
    try { videoDecoder?.close(); } catch {}
    videoDecoder = null;
    awaitingKeyframe = true;
  }
  function scheduleRetry(key, fn) {
    if (stopped || retryTimers[key]) return;
    retryTimers[key] = setTimeout(() => { delete retryTimers[key]; fn(); }, 1000);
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
  function requestKeyframe() {
    if (!isIOS && socket && socket.readyState === WebSocket.OPEN) {
      socket.send(JSON.stringify({ type: "reset-video", ack: false }));
    }
  }
  function recoverDecoder() {
    if (isIOS) fallBackToMjpeg();
    else {
      closeDecoder();
      connecting("Video decoder restarted.");
      requestKeyframe();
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
  async function configureDecoder(cfg, isCurrent, fg) {
    const epoch = decoderEpoch;
    const full = { ...cfg, optimizeForLatency: true };
    const sup = await VideoDecoder.isConfigSupported(full).catch(() => ({ supported: false }));
    if (!isCurrent() || epoch !== decoderEpoch) return false;
    if (!sup.supported) {
      if (!isIOS) fail("Browser cannot decode " + cfg.codec);
      return false;
    }
    try {
      if (!videoDecoder || videoDecoder.state === "closed") videoDecoder = makeDecoder(fg);
      videoDecoder.configure(full);
      return true;
    } catch (e) {
      if (!isIOS) fail("Video decoder error: " + e.message);
      return false;
    }
  }
  function decodeChunk(isKey, data, pts) {
    if (!videoDecoder || videoDecoder.state !== "configured") return;
    if (awaitingKeyframe) {
      if (!isKey) return;
      awaitingKeyframe = false;
    }
    if (videoDecoder.decodeQueueSize > SOFT_DECODE_QUEUE) {
      if (!isIOS) { recoverDecoder(); return; }
      videoAbort?.abort();
      closeDecoder();
      return;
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
    const isCurrent = () => !stopped && generation === gen && videoGen === fg && videoAbort === ac;
    let detail;
    try {
      const resp = await fetch(hubHttp("/helper/" + encDev + "/stream.avcc"), { signal: ac.signal });
      if (!isCurrent()) { resp.body?.cancel(); return; }
      if (resp.status === 409) {
        const body = await resp.json().catch(() => null);
        if (body && body.error === "stream_transport_locked" && body.transport === "webrtc") {
          videoAbort = null;
          void startWebRtc({ transport: "webrtc" });
          return;
        }
      }
      if (!resp.ok || !resp.body) throw new Error("stream HTTP " + resp.status);
      const reader = resp.body.getReader();
      for (;;) {
        const timer = setTimeout(() => { if (isCurrent()) { detail = "Video stalled. Reconnecting…"; ac.abort(); } }, 15000);
        let res;
        try { res = await reader.read(); } finally { clearTimeout(timer); }
        if (!isCurrent()) return;
        if (res.done) break;
        for (const chunk of demux.push(res.value)) {
          if (ac.signal.aborted) break;
          if (chunk.type === "seed") {
            createImageBitmap(new Blob([chunk.payload], { type: "image/jpeg" })).then((bmp) => {
              try { if (isCurrent() && decodedGen !== fg) paint(bmp, bmp.width, bmp.height); }
              finally { bmp.close(); }
            }).catch(() => {});
          } else if (chunk.type === "description") {
            awaitingKeyframe = true;
            const ok = await configureDecoder({ codec: avcCodecString(chunk.payload), description: chunk.payload }, isCurrent, fg);
            if (!isCurrent()) return;
            if (!ok) { await reader.cancel().catch(() => {}); fallBackToMjpeg(); return; }
          } else if (chunk.type === "keyframe" || chunk.type === "delta") {
            decodeChunk(chunk.type === "keyframe", chunk.payload);
          } else if (chunk.type === "end") {
            fail("Device stream ended.");
            return;
          }
        }
      }
    } catch (e) {
      if (!isCurrent()) return;
      detail = detail || (ac.signal.aborted ? "Video decoder fell behind. Reconnecting…" : e.message);
    }
    if (isCurrent()) {
      videoAbort = null;
      closeDecoder();
      connecting(detail);
      scheduleRetry("video", () => void readIosVideo());
    }
  }

  function closePeer() {
    if (!peer) return;
    const cur = peer;
    peer = null;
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
    const isCurrent = () => !stopped && generation === gen && videoGen === fg && peer === cur;
    const present = () => {
      if (!isCurrent()) return;
      if (video.videoWidth > 0 && video.videoHeight > 0) paint(video, video.videoWidth, video.videoHeight);
      if (video.requestVideoFrameCallback) video.requestVideoFrameCallback(present);
      else requestAnimationFrame(present);
    };
    conn.addTransceiver("video", { direction: "recvonly" });
    conn.ontrack = (ev) => {
      if (!isCurrent()) return;
      video.srcObject = ev.streams[0] || new MediaStream([ev.track]);
      video.play().catch(() => {});
      if (video.requestVideoFrameCallback) video.requestVideoFrameCallback(present);
      else requestAnimationFrame(present);
    };
    try {
      await conn.setLocalDescription(await conn.createOffer());
      await new Promise((resolve) => {
        if (conn.iceGatheringState === "complete") return resolve();
        const t = setTimeout(resolve, 2000);
        conn.onicegatheringstatechange = () => { if (conn.iceGatheringState === "complete") { clearTimeout(t); resolve(); } };
      });
      if (!isCurrent()) return;
      const offerPath = isIOS ? ("/helper/" + encDev + "/webrtc/offer") : ("/webrtc/offer?device=" + encDev);
      const resp = await fetch(hubHttp(offerPath), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ type: "offer", sdp: conn.localDescription.sdp, sessionId: sid, codec: "h264" }),
      });
      if (!isCurrent()) return;
      if (!resp.ok) throw new Error("WebRTC offer HTTP " + resp.status);
      const ans = await resp.json();
      await conn.setRemoteDescription(ans);
    } catch (e) {
      if (!isCurrent()) return;
      closePeer();
      connecting(e.message);
      scheduleRetry("video", () => void startWebRtc(settings));
    }
  }

  // iPhone Duo fold & stance control queue (matches t3code duoControl.ts)
  let duoNextReqId = 1;
  let duoActive = null;
  let duoQueued = null;
  let duoTimer = null;
  let duoError = "";
  let duoPendingOrient = null;
  let duoSettledVertical = true;
  let duoStandVertical = true;
  let rotationCursor = null;

  function duoFoldState(sc) {
    const angle = (typeof sc.hingeAngle === "number") ? sc.hingeAngle : (sc.screenId === 1 ? 0 : 180);
    const landscape = String(sc.orientation || "").startsWith("landscape");
    const fold = angle === 0 ? "closed" : angle === 180 ? "open" : "half";
    const stand = sc.hingePose === "laptop" || sc.hingePose === "tent";
    const phoneVertical = sc.screenId === 1 ? !landscape : landscape;
    const settled = (sc.screenId === 1) === (angle === 0);
    return { fold, stand, phoneVertical, settled };
  }
  function duoHoldOrientation(vertical, screenId) {
    if (screenId === 1) return vertical ? "portrait" : "landscape_left";
    return vertical ? "landscape_left" : "portrait_upside_down";
  }
  function duoClear(err) {
    if (duoTimer) { clearTimeout(duoTimer); duoTimer = null; }
    duoActive = null;
    duoQueued = null;
    duoPendingOrient = null;
    duoError = err || "";
    updateDuoControlsUI();
  }
  function duoSendRequest(req) {
    if (!iosAdmitted || iosInputUnavailable || !socket || socket.readyState !== WebSocket.OPEN || !screen?.supportsHingeAngle) {
      return false;
    }
    try {
      duoPendingOrient = null;
      if (req.command.control === "orientation") {
        duoPendingOrient = { requestId: req.requestId };
        rotationCursor = req.command.value;
        socket.send(taggedJson(IOS_MSG_ORIENTATION, { orientation: req.command.value }));
      } else {
        socket.send(taggedJson(IOS_MSG_DUO_CONTROL, req));
      }
      return true;
    } catch { return false; }
  }
  function duoDrain() {
    if (duoActive || !duoQueued) return;
    duoActive = { requestId: duoNextReqId++, command: duoQueued };
    duoQueued = null;
    const id = duoActive.requestId;
    duoError = "";
    duoTimer = setTimeout(() => {
      if (duoActive && duoActive.requestId === id) {
        duoClear("Device control timed out. Its position is unknown.");
      }
    }, 5000);
    updateDuoControlsUI();
    if (!duoSendRequest(duoActive)) duoClear("Device is disconnected.");
  }
  function duoEnqueue(command) {
    if (command.control === "angle" && (!Number.isFinite(command.value) || command.value < 0 || command.value > 180)) return;
    duoQueued = command;
    if (duoActive) updateDuoControlsUI();
    else duoDrain();
  }
  function duoReceiveReply(reply) {
    if (!duoActive || reply.requestId !== duoActive.requestId) return;
    if (duoTimer) { clearTimeout(duoTimer); duoTimer = null; }
    duoActive = null;
    duoPendingOrient = null;
    if (!reply.ok) {
      duoClear(reply.error || "Device control failed. Its position is unknown.");
      return;
    }
    if (duoQueued) duoDrain();
    else { duoError = ""; updateDuoControlsUI(); }
  }
  function updateDuoControlsUI() {
    if (!isIOS || isFloating || !screen || screen.supportsHingeAngle !== true) {
      duoBar.classList.add("hidden");
      return;
    }
    duoBar.classList.remove("hidden");
    const st = duoFoldState(screen);
    if (st.settled) duoSettledVertical = st.phoneVertical;
    const phoneVertical = st.stand ? duoStandVertical : duoSettledVertical;
    const pending = !!duoActive;
    const requested = duoQueued || duoActive?.command || null;
    const foldWaits = pending && (st.stand || requested?.control === "pose");
    const halfLabel = phoneVertical ? "Book" : "Laptop";
    duoHalfBtn.textContent = halfLabel;
    duoHalfBtn.title = halfLabel;

    duoClosedBtn.classList.toggle("active", !st.stand && st.fold === "closed");
    duoHalfBtn.classList.toggle("active", !st.stand && st.fold === "half");
    duoOpenBtn.classList.toggle("active", !st.stand && st.fold === "open");
    duoLaptopBtn.classList.toggle("active", screen.hingePose === "laptop");
    duoTentBtn.classList.toggle("active", screen.hingePose === "tent");

    const disFold = !inputConnected || foldWaits;
    duoClosedBtn.disabled = disFold;
    duoHalfBtn.disabled = disFold;
    duoOpenBtn.disabled = disFold;
    duoLaptopBtn.disabled = !inputConnected;
    duoTentBtn.disabled = !inputConnected;

    if (duoError) {
      duoErrEl.classList.remove("hidden");
      duoErrEl.title = duoError;
    } else {
      duoErrEl.classList.add("hidden");
    }
  }
  function clickDuoFold(angle) {
    if (!screen) return;
    const st = duoFoldState(screen);
    if (st.stand) {
      duoEnqueue({ control: "orientation", value: duoHoldOrientation(duoStandVertical, screen.screenId) });
    }
    duoEnqueue({ control: "angle", value: angle });
  }
  function clickDuoStand(pose) {
    if (!screen) return;
    const st = duoFoldState(screen);
    if (!st.stand) duoStandVertical = duoSettledVertical;
    duoEnqueue({ control: "pose", value: pose });
  }
  duoClosedBtn.onclick = () => clickDuoFold(0);
  duoHalfBtn.onclick = () => clickDuoFold(90);
  duoOpenBtn.onclick = () => clickDuoFold(180);
  duoLaptopBtn.onclick = () => clickDuoStand("laptop");
  duoTentBtn.onclick = () => clickDuoStand("tent");

  async function connectIosInput() {
    if (stopped) return;
    const gen = generation;
    await primeIosHelper(gen);
    if (stopped || generation !== gen) return;
    const ws = new WebSocket(hubWs("/helper/ws?device=" + encDev));
    ws.binaryType = "arraybuffer";
    socket = ws;
    iosAdmitted = false;
    iosInputUnavailable = false;
    ws.onmessage = (ev) => {
      if (stopped || socket !== ws || !(ev.data instanceof ArrayBuffer)) return;
      const bytes = new Uint8Array(ev.data);
      if (bytes.length < 1) return;
      if (bytes[0] === IOS_TAG_INPUT_ADMITTED) {
        iosAdmitted = true;
        setInputState(!iosInputUnavailable);
        return;
      }
      if (bytes[0] === IOS_TAG_CONTROL_REPLY) {
        try {
          const reply = JSON.parse(decoder.decode(bytes.subarray(1)));
          if (reply && typeof reply.requestId === "number" && typeof reply.ok === "boolean") {
            duoReceiveReply(reply);
          }
        } catch {}
        return;
      }
      if (bytes[0] === IOS_TAG_SCREEN_CONFIG) {
        try {
          const cfg = JSON.parse(decoder.decode(bytes.subarray(1)));
          iosInputUnavailable = cfg.inputUnavailable === true;
          setInputState(iosAdmitted && !iosInputUnavailable, iosInputUnavailable ? "Simulator input is unavailable" : "");
          const prev = screen;
          screen = cfg;
          if (cfg.hingePose && cfg.hingePose !== prev?.hingePose) {
            rotationCursor = cfg.hingePose === "laptop" ? "landscape_left" : "portrait";
          } else if (cfg.orientation !== prev?.orientation) {
            rotationCursor = cfg.orientation;
          }
          postEvent({ type: "screen", width: cfg.width, height: cfg.height, orientation: cfg.orientation });
          layoutFrame();
          updateDuoControlsUI();
          if (cfg.supportsPhysicalOrientation && prev && cfg.screenId !== prev.screenId && !mjpegMode && webCodecsOK) {
            videoAbort?.abort();
            videoAbort = null;
            closeDecoder();
            void readIosVideo();
          }
          if (duoPendingOrient) {
            const receipt = duoPendingOrient;
            duoPendingOrient = null;
            duoReceiveReply({ requestId: receipt.requestId, ok: true });
          }
        } catch {}
      }
    };
    ws.onclose = (ev) => {
      if (socket !== ws) return;
      socket = null;
      iosAdmitted = false;
      duoClear();
      rotationCursor = null;
      if (stopped) return;
      setInputState(false, ev.reason || ("closed " + ev.code));
      scheduleRetry("input", () => void connectIosInput());
    };
    ws.onerror = () => ws.close();
  }

  function connectAndroid(inputOnly) {
    if (stopped) return;
    const ws = new WebSocket(hubWs("/ws?device=" + encDev + "&" + (inputOnly ? "video=0" : "frame-meta=1")));
    ws.binaryType = "arraybuffer";
    socket = ws;
    const fg = ++videoGen;
    ws.onopen = () => {
      if (stopped || socket !== ws) return;
      if (!inputOnly) connecting();
      setInputState(true);
    };
    ws.onmessage = (ev) => {
      if (stopped || socket !== ws || inputOnly) return;
      if (typeof ev.data === "string") {
        try {
          const msg = JSON.parse(ev.data);
          if (msg && msg.type === "video-session") {
            closeDecoder();
            configuring = false;
            connecting();
            requestKeyframe();
          }
        } catch {}
        return;
      }
      if (!(ev.data instanceof ArrayBuffer)) return;
      const pkt = parseSemuPacket(ev.data);
      const needsScan = pkt.isKey === null || (pkt.isKey && (!videoDecoder || videoDecoder.state !== "configured"));
      const scanned = needsScan ? scanAccessUnit(pkt.data) : null;
      const isKey = pkt.isKey ?? scanned?.isKey ?? false;
      if (scanned?.sps && (!videoDecoder || videoDecoder.state !== "configured")) {
        if (configuring) return;
        configuring = true;
        const ep = decoderEpoch;
        const isCurrent = () => !stopped && socket === ws;
        configureDecoder({ codec: avcCodecString(scanned.sps) }, isCurrent, fg).then((ok) => {
          if (!isCurrent() || ep !== decoderEpoch) return;
          configuring = false;
          awaitingKeyframe = true;
          if (ok) requestKeyframe();
        });
        return;
      }
      if (!videoDecoder || videoDecoder.state !== "configured") {
        if (!isKey) requestKeyframe();
        return;
      }
      decodeChunk(isKey, pkt.data, pkt.timestamp);
    };
    ws.onclose = (ev) => {
      if (socket !== ws) return;
      socket = null;
      closeDecoder();
      if (stopped) return;
      setInputState(false, ev.reason || ("closed " + ev.code));
      if (!inputOnly) { configuring = false; connecting(ev.reason || undefined); }
      scheduleRetry("input", () => (inputOnly ? connectAndroid(true) : void startAndroid()));
    };
    ws.onerror = () => ws.close();
  }

  // Android foldable posture controls (exact wire format from t3code deviceFold.ts)
  let androidFold = null;
  let androidFoldBusy = false;
  let androidFoldErr = "";

  function updateAndroidFoldUI() {
    if (isIOS || isFloating || !androidFold || !androidFold.supported) {
      foldBar.classList.add("hidden");
      return;
    }
    foldBar.classList.remove("hidden");
    foldBtn.classList.toggle("active", androidFold.posture === "closed");
    unfoldBtn.classList.toggle("active", androidFold.posture === "opened");
    const dis = androidFoldBusy || !hasFrame;
    foldBtn.disabled = dis;
    unfoldBtn.disabled = dis;
    if (androidFoldErr) {
      foldErrEl.classList.remove("hidden");
      foldErrEl.title = androidFoldErr;
    } else {
      foldErrEl.classList.add("hidden");
    }
  }
  async function probeAndroidFoldable() {
    if (isIOS || isFloating || androidFoldBusy) return;
    try {
      const resp = await fetch(hubHttp("/api/fold?device=" + encDev), { cache: "no-store" });
      if (!resp.ok) return;
      const data = await resp.json();
      if (data && data.ok === true && data.fold && typeof data.fold.supported === "boolean") {
        androidFold = data.fold;
        androidFoldErr = "";
        updateAndroidFoldUI();
      }
    } catch {}
  }
  async function setAndroidFoldPosture(posture) {
    if (isIOS || androidFoldBusy) return;
    androidFoldBusy = true;
    androidFoldErr = "";
    updateAndroidFoldUI();
    const ac = new AbortController();
    const timer = setTimeout(() => ac.abort(), 12000);
    try {
      const resp = await fetch(hubHttp("/api/fold?device=" + encDev), {
        method: "POST",
        cache: "no-store",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ posture }),
        signal: ac.signal,
      });
      if (!resp.ok) {
        const body = await resp.json().catch(() => null);
        throw new Error((body && typeof body.error === "string") ? body.error : ("Fold command failed (" + resp.status + ")."));
      }
      const data = await resp.json();
      if (data && data.ok === true && data.fold && typeof data.fold.supported === "boolean") {
        androidFold = data.fold;
      }
    } catch (e) {
      androidFoldErr = ac.signal.aborted ? "Fold command timed out." : (e?.message || "Could not change fold posture.");
    } finally {
      clearTimeout(timer);
      androidFoldBusy = false;
      updateAndroidFoldUI();
    }
  }
  foldBtn.onclick = () => void setAndroidFoldPosture("closed");
  unfoldBtn.onclick = () => void setAndroidFoldPosture("opened");

  async function startAndroid() {
    const gen = generation;
    let rtc = null;
    try {
      const resp = await fetch(hubHttp("/api?device=" + encDev));
      if (resp.ok) {
        const api = await resp.json();
        const s = api.streamSettings || api.stream;
        if (s && s.transport === "webrtc") rtc = s;
      }
    } catch {}
    if (stopped || generation !== gen) return;
    void probeAndroidFoldable();
    if (rtc) {
      connectAndroid(true);
      void startWebRtc(rtc);
    } else if (webCodecsOK) {
      connectAndroid(false);
    } else {
      fail("This WebView cannot decode the Android stream (WebCodecs unavailable).");
    }
  }

  function startSSE() {
    stopSSE();
    if (!isIOS) return;
    try {
      fgSource = new EventSource(hubHttp("/appstate?device=" + encDev));
      fgSource.onmessage = (ev) => {
        try {
          const d = JSON.parse(String(ev.data));
          if (!d || typeof d !== "object") return;
          if (!d.bundleId) postEvent({ type: "foreground", foregroundApp: null });
          else postEvent({ type: "foreground", foregroundApp: { id: String(d.bundleId) } });
        } catch {}
      };
    } catch {}
  }
  function stopSSE() {
    if (fgSource) { fgSource.close(); fgSource = null; }
    if (eventLogSource) { eventLogSource.close(); eventLogSource = null; }
  }

  function startStream() {
    if (!stopped) return;
    stopped = false;
    generation++;
    mjpegMode = false;
    configuring = false;
    canvas.classList.remove("hidden");
    mjpegImg.classList.add("hidden");
    connecting();
    startSSE();
    if (isIOS) {
      void connectIosInput();
      if (webCodecsOK) void readIosVideo();
      else fallBackToMjpeg();
    } else {
      void startAndroid();
    }
  }
  function stopStream() {
    if (stopped) return;
    stopped = true;
    generation++;
    videoGen++;
    clearFrameTimer();
    Object.values(retryTimers).forEach(clearTimeout);
    retryTimers = {};
    videoAbort?.abort();
    videoAbort = null;
    closePeer();
    stopSSE();
    if (socket) { const s = socket; socket = null; s.close(); }
    closeDecoder();
    mjpegImg.removeAttribute("src");
  }

  function sendWS(payload) {
    if (stopped || !socket || socket.readyState !== WebSocket.OPEN) return;
    if (isIOS && (!iosAdmitted || iosInputUnavailable)) return;
    socket.send(payload);
  }
  function rawPoint(x, y) {
    if (!isIOS || !screen || screen.width > screen.height) return { x, y };
    if (screen.orientation === "landscape_left") return { x: y, y: 1 - x };
    if (screen.orientation === "landscape_right") return { x: 1 - y, y: x };
    if (screen.orientation === "portrait_upside_down") return { x: 1 - x, y: 1 - y };
    return { x, y };
  }
  function sendTouch(phase, x, y) {
    if (isIOS) {
      sendWS(taggedJson(IOS_MSG_TOUCH, { type: phase, ...rawPoint(x, y) }));
      return;
    }
    const action = phase === "begin" ? "down" : phase === "move" ? "move" : "up";
    sendWS(JSON.stringify({ type: "touch", action, x, y }));
  }

  // Pointer input on screen vs 3D orbit drag outside screen
  let activeTouch = null;
  let orbitDrag = null;
  function normPt(ev) {
    const r = screenFrame.getBoundingClientRect();
    return {
      x: Math.min(1, Math.max(0, (ev.clientX - r.left) / r.width)),
      y: Math.min(1, Math.max(0, (ev.clientY - r.top) / r.height)),
    };
  }
  screenFrame.addEventListener("pointerdown", (ev) => {
    if (ev.button !== 0 || ev.altKey || !inputConnected || activeTouch !== null) return;
    ev.stopPropagation();
    screenFrame.setPointerCapture(ev.pointerId);
    stage.focus();
    const pt = normPt(ev);
    activeTouch = { id: ev.pointerId, x: pt.x, y: pt.y };
    sendTouch("begin", pt.x, pt.y);
  });
  screenFrame.addEventListener("pointermove", (ev) => {
    if (!activeTouch || activeTouch.id !== ev.pointerId) return;
    const pt = normPt(ev);
    activeTouch.x = pt.x; activeTouch.y = pt.y;
    sendTouch("move", pt.x, pt.y);
  });
  function endTouch(ev) {
    if (!activeTouch || activeTouch.id !== ev.pointerId) return;
    const pt = ev.type === "lostpointercapture" ? activeTouch : normPt(ev);
    activeTouch = null;
    sendTouch("end", pt.x, pt.y);
  }
  screenFrame.addEventListener("pointerup", endTouch);
  screenFrame.addEventListener("pointercancel", endTouch);
  screenFrame.addEventListener("lostpointercapture", endTouch);

  stage.addEventListener("pointerdown", (ev) => {
    if (presentation !== "phone" || ev.button !== 0) return;
    orbitDrag = { id: ev.pointerId, startX: ev.clientX, startY: ev.clientY, baseX: tiltX, baseY: tiltY };
    stage.setPointerCapture(ev.pointerId);
    stage.classList.add("orbiting");
    chassisWrap.classList.add("dragging");
  });
  stage.addEventListener("pointermove", (ev) => {
    if (!orbitDrag || orbitDrag.id !== ev.pointerId) return;
    tiltY = Math.max(-38, Math.min(38, orbitDrag.baseY + (ev.clientX - orbitDrag.startX) * 0.28));
    tiltX = Math.max(-28, Math.min(28, orbitDrag.baseX - (ev.clientY - orbitDrag.startY) * 0.28));
    chassisWrap.style.transform = "rotateX(" + tiltX.toFixed(2) + "deg) rotateY(" + tiltY.toFixed(2) + "deg)";
  });
  function endOrbit(ev) {
    if (!orbitDrag || orbitDrag.id !== ev.pointerId) return;
    orbitDrag = null;
    stage.classList.remove("orbiting");
    chassisWrap.classList.remove("dragging");
  }
  stage.addEventListener("pointerup", endOrbit);
  stage.addEventListener("pointercancel", endOrbit);
  stage.addEventListener("dblclick", (ev) => {
    if (ev.target === stage || ev.target === chassis) {
      tiltX = 0; tiltY = 0; applyChassisMode();
    }
  });

  // Keyboard & Paste
  stage.addEventListener("keydown", (ev) => {
    if (ev.metaKey && !["r", "R"].includes(ev.key)) return;
    if ((ev.ctrlKey && (ev.key === "v" || ev.key === "V")) || (ev.shiftKey && ev.key === "Insert")) return;
    ev.preventDefault();
    if (isIOS) {
      const usage = hidUsageForCode(ev.code);
      if (usage !== null) sendWS(taggedJson(IOS_MSG_KEY, { type: "down", usage }));
      return;
    }
    if (ev.key === "Escape") return sendWS(JSON.stringify({ type: "back" }));
    const kc = ANDROID_KEYCODE[ev.key];
    if (kc !== undefined) return sendWS(JSON.stringify({ type: "key", keycode: kc }));
    if (ev.key.length === 1 && !ev.metaKey && !ev.ctrlKey) {
      sendWS(JSON.stringify({ type: "text", text: ev.key }));
    }
  });
  stage.addEventListener("keyup", (ev) => {
    if (!isIOS) return;
    const usage = hidUsageForCode(ev.code);
    if (usage !== null) sendWS(taggedJson(IOS_MSG_KEY, { type: "up", usage }));
  });
  stage.addEventListener("paste", (ev) => {
    ev.preventDefault();
    if (isIOS) return;
    const text = ev.clipboardData?.getData("text/plain") || "";
    let chunk = "", bytes = 0, sent = 0;
    for (const ch of text) {
      const cp = ch.codePointAt(0);
      const b = cp <= 0x7f ? 1 : cp <= 0x7ff ? 2 : cp <= 0xffff ? 3 : 4;
      if (bytes + b > 300) {
        sendWS(JSON.stringify({ type: "text", text: chunk }));
        if (++sent >= 64) return;
        chunk = ""; bytes = 0;
      }
      chunk += ch; bytes += b;
    }
    if (chunk) sendWS(JSON.stringify({ type: "text", text: chunk }));
  });

  // Accessibility overlay polling
  async function refreshAx() {
    if (!axEnabled || stopped) return;
    try {
      const url = isIOS ? hubHttp("/helper/" + encDev + "/ax") : hubHttp("/api/accessibility?device=" + encDev);
      const resp = await fetch(url, { cache: "no-store" });
      if (!resp.ok) return;
      const payload = await resp.json();
      const elems = [];
      if (isIOS && Array.isArray(payload)) {
        const rootFrame = payload[0]?.frame;
        const sw = Math.max(1, Number(rootFrame?.width) || 1);
        const sh = Math.max(1, Number(rootFrame?.height) || 1);
        const visit = (n) => {
          if (elems.length >= 400 || !n || typeof n !== "object" || !n.frame) return;
          const f = n.frame;
          const w = Number(f.width) || 0, h = Number(f.height) || 0;
          if (w > 0 && h > 0 && !(Math.abs(w - sw) < 0.5 && Math.abs(h - sh) < 0.5)) {
            elems.push({ x: (Number(f.x) || 0) / sw, y: (Number(f.y) || 0) / sh, w: w / sw, h: h / sh, label: n.AXLabel || "" });
          }
          if (Array.isArray(n.children)) n.children.forEach(visit);
        };
        payload.forEach(visit);
      } else if (!isIOS && payload && Array.isArray(payload.nodes)) {
        const nodes = payload.nodes.filter((n) => n && n.bounds);
        const root = nodes[0]?.bounds;
        const sw = Math.max(1, Number(root?.right) || 1);
        const sh = Math.max(1, Number(root?.bottom) || 1);
        for (const n of nodes.slice(1)) {
          const b = n.bounds;
          const l = Number(b.left) || 0, t = Number(b.top) || 0;
          const w = ((Number(b.right) || l) - l) / sw;
          const h = ((Number(b.bottom) || t) - t) / sh;
          const label = n.text || n.contentDescription || "";
          if ((w >= 0.95 && h >= 0.9) || (!label && n.clickable !== true)) continue;
          elems.push({ x: l / sw, y: t / sh, w, h, label });
        }
      }
      axLayer.innerHTML = "";
      for (const el of elems) {
        const div = document.createElement("div");
        div.className = "ax-box";
        div.style.left = (el.x * 100) + "%";
        div.style.top = (el.y * 100) + "%";
        div.style.width = (el.w * 100) + "%";
        div.style.height = (el.h * 100) + "%";
        if (el.label) {
          const sp = document.createElement("span");
          sp.className = "ax-label";
          sp.textContent = el.label;
          div.append(sp);
        }
        axLayer.append(div);
      }
    } catch {}
  }

  reconnectBtn.onclick = () => { stopStream(); startStream(); };

  // Public Go -> JS control API
  window.__kongDevice = {
    sendAction(action) {
      if (action === "rotate") {
        this.rotate();
        return;
      }
      this.pressButton(action);
    },
    pressButton(pressed) {
      const now = Date.now();
      const doubleHome = pressed === "home" && (now - lastHomePress) < 400;
      lastHomePress = (pressed === "home" && !doubleHome) ? now : -Infinity;
      const btn = doubleHome ? "appSwitcher" : pressed;
      if (isIOS) {
        const map = { home: "home", appSwitcher: "app_switcher", recents: "app_switcher", power: "lock" };
        if (map[btn]) sendWS(taggedJson(IOS_MSG_BUTTON, { button: map[btn] }));
      } else {
        const t = btn === "appSwitcher" ? "recents" : btn;
        if (["home", "back", "recents", "power"].includes(t)) sendWS(JSON.stringify({ type: t }));
      }
    },
    rotate() {
      if (!isIOS) return;
      const cur = rotationCursor || screen?.orientation || "portrait";
      const next = IOS_ORIENTATIONS[(IOS_ORIENTATIONS.indexOf(cur) + 1) % IOS_ORIENTATIONS.length];
      rotationCursor = next;
      sendWS(taggedJson(IOS_MSG_ORIENTATION, { orientation: next }));
    },
    setOrientation(orientation) {
      if (isIOS) {
        rotationCursor = orientation;
        sendWS(taggedJson(IOS_MSG_ORIENTATION, { orientation }));
      }
    },
    setPresentation(mode) {
      preferredPresentation = mode === "flat" ? "flat" : "phone";
      applyChassisMode();
    },
    resetView() {
      if (isIOS && !screen?.supportsHingeAngle && screen?.orientation && screen.orientation !== "portrait") {
        this.setOrientation("portrait");
      }
      tiltX = 0; tiltY = 0;
      applyChassisMode();
    },
    setAxOverlay(enabled) {
      axEnabled = !!enabled;
      applyChassisMode();
      axLayer.classList.toggle("hidden", !axEnabled);
      if (axTimer) { clearInterval(axTimer); axTimer = null; }
      if (axEnabled) {
        void refreshAx();
        axTimer = setInterval(() => void refreshAx(), 1200);
      } else {
        axLayer.innerHTML = "";
      }
    },
    setEventLogOpen(open) {
      if (eventLogSource) { eventLogSource.close(); eventLogSource = null; }
      if (!open || !isIOS) return;
      try {
        eventLogSource = new EventSource(hubHttp("/api/event-log/events?device=" + encDev + "&limit=100"));
        eventLogSource.onmessage = (ev) => {
          try {
            const d = JSON.parse(String(ev.data));
            const mapOne = (r) => (r && typeof r.id === "number") ? ({
              id: r.id,
              timestamp: String(r.timestamp || ""),
              kind: String(r.kind || ""),
              summary: String(r.summary || r.msg || ""),
            }) : null;
            if (Array.isArray(d.events)) {
              postEvent({ type: "eventLog", eventLogReset: true, eventLogItems: d.events.map(mapOne).filter(Boolean) });
            } else if (d.event) {
              const one = mapOne(d.event);
              if (one) postEvent({ type: "eventLog", eventLogReset: false, eventLogItems: [one] });
            }
          } catch {}
        };
      } catch {}
    },
    setTheme(nextTheme, nextAccent) {
      if (nextTheme) document.documentElement.dataset.theme = nextTheme;
      if (nextAccent) document.documentElement.style.setProperty("--accent", nextAccent);
    },
    reconnect() { stopStream(); startStream(); },
    pause() { stopStream(); },
    resume() { startStream(); },
  };

  applyChassisMode();
  startStream();
})();
</script>
</body>
</html>
`
