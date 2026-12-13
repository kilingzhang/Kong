/*
 * Shell of a Kong MCP App card. It holds the app's own document in a
 * sandboxed frame with no origin of its own, binds the host bridge to that
 * exact document over a private port, and relays the JSON-RPC frames to the
 * native host over the kong-card scheme. The host decides what each frame
 * means; this page only moves messages, measures the app, and follows the
 * host's color scheme.
 */
(() => {
  const frame = document.getElementById("kong-card-frame");
  if (!(frame instanceof HTMLIFrameElement)) return;

  const PROOF = %PROOF%;
  const MAX_MESSAGE_BYTES = 256 * 1024;
  const MAX_UNCONFIRMED_MESSAGES = 256;
  const MIN_HEIGHT = 80;
  const MAX_HEIGHT = 2000;
  const TEARDOWN_TIMEOUT_MS = 2000;
  const DEFAULT_HEIGHT = %DEFAULT_HEIGHT%;
  const THEME = %THEME%;

  const encoder = new TextEncoder();
  let port;
  let disposed = false;
  let initialized = false;
  let fullscreen = false;
  let nextProbe = 0;
  let nextHostRequest = 0;
  let lastHeight = DEFAULT_HEIGHT;
  let frameHeight = DEFAULT_HEIGHT;
  let inflightHeight = false;
  let queuedHeight = -1;
  const unconfirmed = new Map();
  const hostRequests = new Map();

  const appearance = () => {
    if (THEME === "dark" || THEME === "light") return THEME;
    try {
      return globalThis.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    } catch {
      return "light";
    }
  };
  const active = () => {
    try {
      // Activation follows a click in the app; focus staying on the frame
      // keeps activation left by input elsewhere from counting here.
      if (document.activeElement !== frame) return false;
      return globalThis.navigator?.userActivation?.isActive === true;
    } catch {
      return false;
    }
  };
  const origin = () => {
    try {
      return String(globalThis.location.origin);
    } catch {
      return "null";
    }
  };
  const clampHeight = (height) => {
    const h = Math.ceil(Number(height));
    if (!Number.isFinite(h)) return lastHeight;
    return Math.max(MIN_HEIGHT, Math.min(MAX_HEIGHT, h));
  };
  const post = (action, body) => {
    try {
      return fetch(action, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
    } catch {
      return Promise.reject(new Error("card host unavailable"));
    }
  };
  const flushHeight = () => {
    if (inflightHeight || queuedHeight < 0) return;
    const height = queuedHeight;
    queuedHeight = -1;
    inflightHeight = true;
    post("height", { height })
      .catch(() => {})
      .finally(() => {
        inflightHeight = false;
        flushHeight();
      });
  };
  const report = (height) => {
    const clamped = clampHeight(height);
    frameHeight = clamped;
    if (!fullscreen) frame.style.height = `${clamped}px`;
    if (clamped === lastHeight) return;
    lastHeight = clamped;
    queuedHeight = clamped;
    flushHeight();
  };
  const hostPost = (message) => {
    if (port === undefined || disposed) return;
    port.postMessage({ message, origin: origin() });
  };
  const applyDisplayMode = (mode) => {
    fullscreen = mode === "fullscreen";
    frame.style.height = fullscreen ? "100vh" : `${frameHeight}px`;
  };
  globalThis.kongMcpSetDisplayMode = (mode) => {
    applyDisplayMode(mode);
    if (disposed || port === undefined || !initialized) return;
    hostPost({
      jsonrpc: "2.0",
      method: "ui/notifications/host-context-changed",
      params: { displayMode: fullscreen ? "fullscreen" : "inline" },
    });
  };
  const deliver = (messages) => {
    if (!Array.isArray(messages)) return;
    for (const message of messages) {
      if (
        message &&
        typeof message === "object" &&
        message.method === "ui/notifications/host-context-changed" &&
        message.params &&
        typeof message.params.displayMode === "string"
      ) {
        applyDisplayMode(message.params.displayMode);
      }
      hostPost(message);
    }
  };

  // One round trip to the native host: it runs the request and answers with
  // the frames the app should receive.
  const askHost = (message) => {
    let bytes;
    try {
      bytes = encoder.encode(JSON.stringify(message)).byteLength;
    } catch {
      bytes = MAX_MESSAGE_BYTES + 1;
    }
    if (bytes > MAX_MESSAGE_BYTES) {
      if (message && typeof message === "object" && message.id !== undefined) {
        hostPost({ jsonrpc: "2.0", id: message.id, error: { code: -32600, message: "Message too large." } });
      }
      return;
    }
    post("mcp", {
      message,
      appearance: appearance(),
      active: active(),
      width: Math.round(frame.clientWidth),
      height: frameHeight,
    })
      .then((response) => response.json())
      .then((body) => deliver(body && body.messages))
      .catch(() => {
        if (message && typeof message === "object" && message.id !== undefined) {
          hostPost({
            jsonrpc: "2.0",
            id: message.id,
            error: { code: -32000, message: "The host is not available." },
          });
        }
      });
  };

  const receive = (data) => {
    if (disposed || data == null || typeof data !== "object" || data.jsonrpc !== "2.0") return;
    const method = data.method;
    if (typeof method !== "string") {
      // A response to a host request, such as resource teardown.
      if (data.id !== undefined) {
        const finish = hostRequests.get(String(data.id));
        if (finish !== undefined) {
          hostRequests.delete(String(data.id));
          finish();
        }
      }
      return;
    }
    if (data.id === undefined) {
      if (method === "ui/notifications/initialized") initialized = true;
      if (method === "ui/notifications/size-changed") {
        const params = data.params != null && typeof data.params === "object" ? data.params : {};
        if (typeof params.height === "number") report(params.height);
        return;
      }
    }
    askHost(data);
  };

  const stop = () => {
    if (disposed) return;
    disposed = true;
    for (const finish of hostRequests.values()) finish();
    hostRequests.clear();
    if (port !== undefined) {
      port.onmessage = null;
      port.close();
      port = undefined;
    }
  };

  globalThis.addEventListener("message", (event) => {
    if (disposed || event.source === null || event.source !== frame.contentWindow) return;
    if (port === undefined) {
      const candidate = event.ports[0];
      const data = event.data;
      if (
        data == null ||
        data.kong !== "kong-mcp-app-document" ||
        data.proof !== PROOF ||
        event.ports.length !== 1 ||
        candidate === undefined
      ) {
        for (const transferred of event.ports) transferred.close();
        return;
      }
      port = candidate;
      port.onmessage = (reply) => {
        if (disposed) return;
        const body = reply.data;
        if (body != null && body.closed === true) {
          stop();
          return;
        }
        const probe = body == null ? undefined : body.alive;
        if (typeof probe !== "number" || !unconfirmed.has(probe)) return;
        const message = unconfirmed.get(probe);
        unconfirmed.delete(probe);
        receive(message);
      };
      port.start();
      return;
    }
    // A message only counts once the live document confirms it over the port,
    // so a reloaded document never receives frames meant for the old one.
    if (unconfirmed.size >= MAX_UNCONFIRMED_MESSAGES) return;
    unconfirmed.set(nextProbe, event.data);
    port.postMessage({ alive: nextProbe++ });
  });

  // The native card asks the app to wrap up before its document goes away,
  // then disposes the bridge.
  globalThis.kongMcpDispose = () =>
    new Promise((resolve) => {
      if (disposed) {
        resolve();
        return;
      }
      if (port === undefined || !initialized) {
        stop();
        resolve();
        return;
      }
      let finished = false;
      const finish = () => {
        if (finished) return;
        finished = true;
        stop();
        resolve();
      };
      const id = `kong-host-${nextHostRequest++}`;
      hostRequests.set(String(id), finish);
      setTimeout(finish, TEARDOWN_TIMEOUT_MS);
      hostPost({ jsonrpc: "2.0", id, method: "ui/resource-teardown", params: {} });
    });

  try {
    globalThis.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", () => {
      if (disposed || port === undefined || !initialized) return;
      post("mcp", {
        event: "theme",
        appearance: appearance(),
        width: Math.round(frame.clientWidth),
        height: frameHeight,
      })
        .then((response) => response.json())
        .then((body) => deliver(body && body.messages))
        .catch(() => {});
    });
  } catch {
    // Without matchMedia the app keeps its first color scheme.
  }

  const srcdoc = frame.dataset.srcdoc;
  if (srcdoc == null) return;
  frame.srcdoc = srcdoc;
  delete frame.dataset.srcdoc;
})();
