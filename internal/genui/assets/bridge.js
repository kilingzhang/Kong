/*
 * Runtime for a generative UI card's own document. It runs before the
 * fragment's scripts, provides the window.openai surface fragments are
 * written against, reports the content height to the shell above it, and
 * implements the tab and tooltip behaviors of the base styles.
 */
(() => {
  const root = document.documentElement;
  const media = globalThis.matchMedia("(prefers-color-scheme: dark)");
  const encoder = new TextEncoder();

  const globalsElement = document.getElementById("kong-card-globals");
  let initial = {};
  try {
    initial = JSON.parse(globalsElement?.textContent ?? "{}");
  } catch {
    initial = {};
  }
  globalsElement?.remove();

  let state = initial.widgetState ?? null;
  const statePersistence = initial.statePersistence ?? "none";
  const fixedTheme = initial.theme === "dark" || initial.theme === "light" ? initial.theme : null;
  let hostPort = null;

  const toHost = (message) => {
    if (hostPort != null) hostPort.postMessage(message);
  };
  const theme = () => fixedTheme ?? (media.matches ? "dark" : "light");

  const persistenceError = () =>
    Object.assign(
      new Error("The card host does not store widget state"),
      { code: -32000, data: { code: "widget_state_persistence_failed", retryable: false } },
    );

  const syncGlobals = () => {
    globalThis.openai = {
      ...(globalThis.openai ?? {}),
      theme: theme(),
      visualizationTheme: theme(),
      widgetState: state,
      statePersistence,
      stateModelContext: "none",
      visualizationStyleVariables: {},
      openExternal,
      sendFollowUpMessage,
      setWidgetState,
    };
    root.dataset.theme = theme();
  };

  const openExternal = ({ href } = {}) => {
    if (typeof href !== "string") return;
    if (globalThis.navigator.userActivation?.isActive !== true) return;
    toHost({ type: "open-external", href });
  };

  const sendFollowUpMessage = ({ prompt, title } = {}) => {
    if (globalThis.navigator.userActivation?.isActive === true && typeof prompt === "string") {
      toHost({ type: "follow-up", prompt, title: typeof title === "string" ? title : "" });
    }
    return Promise.resolve();
  };

  const setWidgetState = async (next) => {
    const value = typeof next === "function" ? next(state) : next;
    if (value == null || typeof value !== "object" || Array.isArray(value)) {
      throw new TypeError("Widget state must be a JSON object");
    }
    if (encoder.encode(JSON.stringify(value)).length > 16 * 1024) {
      throw new TypeError("Widget state must be a JSON object of at most 16 KiB");
    }
    state = value;
    syncGlobals();
    globalThis.dispatchEvent(
      new CustomEvent("openai:set_globals", { detail: { globals: globalThis.openai } }),
    );
    if (statePersistence === "none") throw persistenceError();
  };

  syncGlobals();
  globalThis.dispatchEvent(
    new CustomEvent("openai:set_globals", { detail: { globals: globalThis.openai } }),
  );
  media.addEventListener("change", () => {
    syncGlobals();
    globalThis.dispatchEvent(
      new CustomEvent("openai:set_globals", { detail: { globals: globalThis.openai } }),
    );
  });

  const sendHeight = () => {
    const body = document.body;
    // Skip zero-width frames (such as a web view still waiting for its first
    // layout): wrapping content into 0 px would report a bogus tall height.
    if (body == null || globalThis.innerWidth <= 0) return;
    // The shell sizes this frame from the height reported here, so the
    // document element's scroll height would include the frame's viewport
    // and could only grow. The body box follows the card's content, so it
    // can shrink when the content does; include body's own margins and
    // bottom offset so explicit body margins or collapsed margins are never
    // clipped.
    const rect = body.getBoundingClientRect();
    const cs = globalThis.getComputedStyle?.(body);
    const mt = parseFloat(cs?.marginTop ?? "0") || 0;
    const mb = parseFloat(cs?.marginBottom ?? "0") || 0;
    const scrollY = globalThis.scrollY || 0;
    const height = Math.ceil(
      Math.max(
        body.scrollHeight + mt,
        rect.bottom + scrollY,
      ) + mb,
    );
    toHost({ type: "height", height });
  };

  globalThis.addEventListener(
    "message",
    (event) => {
      const data = event.data;
      if (hostPort == null) {
        if (
          event.source !== globalThis.parent ||
          data == null ||
          data.type !== "kong-card-initialize" ||
          !Array.isArray(event.ports) ||
          event.ports.length !== 1
        ) {
          return;
        }
        event.stopImmediatePropagation();
        const port = event.ports[0];
        port.addEventListener("message", (message) => {
          if (message.data?.type === "kong-card-measure") sendHeight();
        });
        port.start();
        hostPort = port;
        sendHeight();
        return;
      }
      if (data != null && data.type === "kong-card-measure") sendHeight();
    },
    { capture: true },
  );

  if (typeof ResizeObserver === "function") {
    new ResizeObserver(sendHeight).observe(document.body);
  }
  document.fonts?.ready?.then(sendHeight).catch(() => {});
  // A table wider than the card scrolls sideways in a box of its own rather
  // than pushing the card wider: every table not already inside a box that
  // scrolls sideways gets one, now and as the card adds tables later.
  const scrollsSideways = (el) => {
    for (let node = el.parentElement; node != null && node !== document.body; node = node.parentElement) {
      const overflow = globalThis.getComputedStyle?.(node)?.overflowX;
      if (overflow === "auto" || overflow === "scroll") return true;
    }
    return false;
  };
  const fitTables = (root) => {
    const tables = root instanceof HTMLTableElement ? [root] : (root.querySelectorAll?.("table") ?? []);
    for (const table of tables) {
      if (table.parentElement == null || table.parentElement.closest("table") || scrollsSideways(table)) continue;
      const box = document.createElement("div");
      box.className = "table-responsive";
      table.before(box);
      box.append(table);
    }
  };
  // The card gives a fragment its inner spacing. A fragment written for a
  // host without it (an older card, or one from another app) pads its one
  // outer block itself; the card then drops its own spacing rather than
  // doubling the room. Styles a CDN script adds at load count too.
  const fitGutter = () => {
    const blocks = Array.from(document.body.children).filter((el) => {
      if (/^(SCRIPT|STYLE|LINK|META|TEMPLATE)$/.test(el.tagName) || el.classList.contains("tooltip")) return false;
      const cs = globalThis.getComputedStyle?.(el);
      return cs != null && cs.display !== "none" && cs.position !== "absolute" && cs.position !== "fixed";
    });
    const only = blocks.length === 1 ? blocks[0] : null;
    const cs = only == null || only.classList.contains("bleed") ? null : globalThis.getComputedStyle?.(only);
    const selfPadded = cs != null && parseFloat(cs.paddingLeft) >= 8 && parseFloat(cs.paddingRight) >= 8;
    if (selfPadded) root.dataset.gutter = "self";
    else delete root.dataset.gutter;
  };
  // A tab row too wide for the card scrolls sideways; it fades on the side
  // with more tabs past it, as the native cards' tabs do.
  const markNavMore = (nav) => {
    const max = nav.scrollWidth - nav.clientWidth;
    const start = nav.scrollLeft > 1;
    const end = max > 1 && nav.scrollLeft < max - 1;
    const more = start && end ? "both" : start ? "start" : end ? "end" : "";
    if (more) nav.dataset.more = more;
    else delete nav.dataset.more;
  };
  const fitNavs = () => {
    for (const nav of document.querySelectorAll(".nav")) markNavMore(nav);
  };
  document.addEventListener(
    "scroll",
    (event) => {
      if (event.target instanceof Element && event.target.matches(".nav")) markNavMore(event.target);
    },
    { capture: true, passive: true },
  );
  if (typeof ResizeObserver === "function") {
    new ResizeObserver(fitNavs).observe(document.documentElement);
  }
  const notifyReady = () => {
    fitGutter();
    fitNavs();
    fitTables(document.body);
    if (typeof MutationObserver === "function") {
      new MutationObserver((records) => {
        for (const record of records) {
          for (const node of record.addedNodes) {
            if (node instanceof Element) fitTables(node);
          }
        }
      }).observe(document.body, { childList: true, subtree: true });
    }
    globalThis.parent?.postMessage({ type: "kong-card-ready" }, "*");
  };
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", notifyReady, { once: true });
  } else {
    notifyReady();
  }
  globalThis.addEventListener("load", () => {
    fitGutter();
    fitNavs();
    sendHeight();
  });

  globalThis.addEventListener("click", (event) => {
    if (event.defaultPrevented) return;
    const target = event.target instanceof Element ? event.target : event.target?.parentElement;
    if (!(target instanceof Element)) return;
    const link = target.closest("a[href]");
    const href = link?.getAttribute("href");
    if (href == null || href.startsWith("#")) return;
    event.preventDefault();
    openExternal({ href });
  });

  document.addEventListener("click", (event) => {
    const tab = event.target instanceof Element ? event.target.closest('[role="tab"]') : null;
    const list = tab?.closest('[role="tablist"]');
    if (list == null) return;
    event.preventDefault();
    tab.scrollIntoView({ block: "nearest", inline: "nearest" });
    for (const item of list.querySelectorAll('[role="tab"]')) {
      const selected = item === tab;
      item.classList.toggle("active", selected);
      item.setAttribute("aria-selected", selected ? "true" : "false");
      const panelID = item.getAttribute("aria-controls");
      const panel = panelID ? document.getElementById(panelID) : null;
      if (panel == null) continue;
      if (selected) panel.removeAttribute("hidden");
      else panel.setAttribute("hidden", "");
    }
  });

  let tip = null;
  let tipTarget = null;
  const hideTip = () => {
    tip?.remove();
    tip = null;
    tipTarget = null;
  };
  const showTip = (target) => {
    hideTip();
    const text = target.getAttribute("data-tooltip");
    if (!text) return;
    tipTarget = target;
    tip = document.createElement("div");
    tip.className = "tooltip";
    tip.setAttribute("role", "tooltip");
    tip.textContent = text;
    document.body.appendChild(tip);
    const anchor = target.getBoundingClientRect();
    const box = tip.getBoundingClientRect();
    const placement = target.getAttribute("data-tooltip-placement") ?? "top";
    let x = anchor.left + anchor.width / 2 - box.width / 2;
    let y = anchor.top - box.height - 6;
    if (placement === "bottom") y = anchor.bottom + 6;
    else if (placement === "left") {
      x = anchor.left - box.width - 6;
      y = anchor.top + anchor.height / 2 - box.height / 2;
    } else if (placement === "right") {
      x = anchor.right + 6;
      y = anchor.top + anchor.height / 2 - box.height / 2;
    }
    x = Math.max(4, Math.min(globalThis.innerWidth - box.width - 4, x));
    y = Math.max(4, Math.min(globalThis.innerHeight - box.height - 4, y));
    tip.style.left = `${x}px`;
    tip.style.top = `${y}px`;
  };
  const tipTargetOf = (event) =>
    event.target instanceof Element ? event.target.closest("[data-tooltip]") : null;
  document.addEventListener("pointerover", (event) => {
    const target = tipTargetOf(event);
    if (target != null && target !== tipTarget) showTip(target);
  });
  document.addEventListener("pointerout", (event) => {
    if (tipTarget != null && !tipTarget.contains(event.relatedTarget)) hideTip();
  });
  document.addEventListener("focusin", (event) => {
    const target = tipTargetOf(event);
    if (target != null) showTip(target);
  });
  document.addEventListener("focusout", hideTip);
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") hideTip();
  });
  globalThis.addEventListener("scroll", hideTip, true);
})();
