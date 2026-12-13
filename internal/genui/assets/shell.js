/*
 * Shell of a Kong generative UI card. It holds the card's document in a
 * sandboxed frame, gives it no origin of its own, and relays what the
 * frame measures and asks for to the native host over the kong-card
 * scheme. The frame document itself is in the iframe's data-srcdoc.
 */
(() => {
  const frame = document.getElementById("kong-card-frame");
  if (!(frame instanceof HTMLIFrameElement)) return;

  let lastHeight = -1;
  let inflightHeight = false;
  let queuedHeight = -1;
  const post = (action, body) => {
    try {
      return fetch(action, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      }).catch(() => {});
    } catch {
      // A card whose host went away has nothing left to tell.
      return Promise.resolve();
    }
  };
  const flushHeight = () => {
    if (inflightHeight || queuedHeight < 0) return;
    const height = queuedHeight;
    queuedHeight = -1;
    inflightHeight = true;
    post("height", { height }).finally(() => {
      inflightHeight = false;
      flushHeight();
    });
  };
  const report = (height) => {
    const h = Math.ceil(Number(height));
    if (!Number.isFinite(h)) return;
    const clamped = Math.max(0, Math.min(10000, h));
    frame.style.height = `${clamped}px`;
    if (clamped === lastHeight) return;
    lastHeight = clamped;
    queuedHeight = clamped;
    flushHeight();
  };

  const channel = new MessageChannel();
  channel.port1.addEventListener("message", (event) => {
    const data = event.data;
    if (data == null || typeof data !== "object") return;
    switch (data.type) {
      case "height":
        report(data.height);
        return;
      case "open-external":
        if (typeof data.href === "string") post("open-external", { href: data.href });
        return;
      case "follow-up":
        if (typeof data.prompt === "string") {
          post("follow-up", {
            prompt: data.prompt,
            title: typeof data.title === "string" ? data.title : "",
          });
        }
        return;
      default:
        // scroll-to and other frame requests have nothing to move here:
        // the card is sized to its content.
        return;
    }
  });
  channel.port1.start();

  const srcdoc = frame.dataset.srcdoc;
  if (srcdoc == null) return;
  let initialized = false;
  const initialize = () => {
    if (initialized) return;
    initialized = true;
    frame.contentWindow?.postMessage({ type: "kong-card-initialize" }, "*", [channel.port2]);
  };
  globalThis.addEventListener("message", (event) => {
    if (event.source !== frame.contentWindow) return;
    if (event.data?.type === "kong-card-ready") initialize();
  });
  frame.addEventListener("load", initialize, { once: true });
  frame.srcdoc = srcdoc;
  delete frame.dataset.srcdoc;
  globalThis.addEventListener("resize", () => {
    frame.contentWindow?.postMessage({ type: "kong-card-measure" }, "*");
  });
})();
