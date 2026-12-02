package viewerhtml

const deviceViewerWebRTCAndInputHTML = `    const isCurrent = () => !stopped && generation === gen && videoGen === fg && peer === cur;
    let disconnectTimer = null;
    const clearDisconnectTimer = () => {
      if (disconnectTimer) { clearTimeout(disconnectTimer); disconnectTimer = null; }
    };
    cur.cleanup = clearDisconnectTimer;
    const onPeerDrop = (reason) => {
      clearDisconnectTimer();
      if (!isCurrent()) return;
      closePeer();
      connecting(reason);
      scheduleRetry("video", () => void startWebRtc(settings));
    };
    const handlePeerState = () => {
      if (!isCurrent()) return;
      const cs = conn.connectionState;
      const is = conn.iceConnectionState;
      if (cs === "failed" || cs === "closed" || is === "failed" || is === "closed") {
        onPeerDrop("WebRTC " + (cs === "failed" || cs === "closed" ? cs : is));
        return;
      }
      if (cs === "disconnected" || is === "disconnected") {
        if (!disconnectTimer) {
          disconnectTimer = setTimeout(() => {
            disconnectTimer = null;
            onPeerDrop("WebRTC disconnected");
          }, 3000);
        }
        return;
      }
      if (cs === "connected" || is === "connected" || is === "completed") {
        clearDisconnectTimer();
      }
    };
    conn.onconnectionstatechange = handlePeerState;
    conn.oniceconnectionstatechange = handlePeerState;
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
    if (!mjpegMode) await primeIosHelper(gen);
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
        resetRetry("input");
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
            videoAbortReason = "";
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
      resetRetry("input");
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
            connecting();
            requestKeyframe(true);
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
          if (socket === ws && ep === decoderEpoch) configuring = false;
          if (!isCurrent() || ep !== decoderEpoch) return;
          awaitingKeyframe = true;
          if (ok) requestKeyframe(true);
        });
        return;
      }
      if (!videoDecoder || videoDecoder.state !== "configured") {
        if (!isKey) requestKeyframe(false);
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
    iosBehindEvents = [];
    videoAbortReason = "";
    lastKeyframeReqMs = -Infinity;
    resetRetry();
    clearKeyframeRecovery();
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
    clearKeyframeRecovery();
    Object.values(retryTimers).forEach(clearTimeout);
    retryTimers = {};
    resetRetry();
    lastKeyframeReqMs = -Infinity;
    videoAbortReason = "";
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
