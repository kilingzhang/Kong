// Runtime of an answer UI block. Kong puts it in front of the block's
// compiled program (__body) in one module. Built-in components are names;
// a component the block defines is a function __h calls. Hooks keep their
// values in __slots by call order, which Kong carries over when a block
// still streaming in compiles again.

/*COMPONENTS*/
const __Fragment = "Fragment";

let __slots = [];
let __cursor = 0;
let __dirty = false;
let __handlers = [];
let __pendingEffects = [];

function __flat(list, out) {
  for (const x of list) {
    if (x === null || x === undefined || x === false || x === true) continue;
    if (Array.isArray(x)) __flat(x, out);
    else if (typeof x === "object" && typeof x.t === "string") out.push(x);
    else if (typeof x === "object") out.push(JSON.stringify(x));
    else out.push(String(x));
  }
  return out;
}

function __h(type, props, ...children) {
  if (typeof type === "function") {
    const p = Object.assign({}, props);
    if (children.length > 0) p.children = children.length === 1 ? children[0] : children;
    return type(p);
  }
  const p = {};
  if (props) {
    for (const k of Object.keys(props)) {
      const v = props[k];
      if (typeof v === "function") p[k] = { $fn: __handlers.push(v) - 1 };
      else if (v !== undefined) p[k] = v;
    }
  }
  return { t: String(type), p, c: __flat(children, []) };
}

function useState(initial) {
  const i = __cursor++;
  if (i >= __slots.length) __slots.push(typeof initial === "function" ? initial() : initial);
  const set = (v) => {
    const next = typeof v === "function" ? v(__slots[i]) : v;
    if (!Object.is(next, __slots[i])) {
      __slots[i] = next;
      __dirty = true;
    }
  };
  return [__slots[i], set];
}

function __sameDeps(a, b) {
  return Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((d, j) => Object.is(d, b[j]));
}

function useMemo(compute, deps) {
  const i = __cursor++;
  const slot = __slots[i];
  if (slot && slot.__memo && __sameDeps(slot.deps, deps)) return slot.value;
  const value = compute();
  __slots[i] = { __memo: true, deps, value };
  return value;
}

function useRef(initial) {
  const i = __cursor++;
  if (i >= __slots.length || __slots[i] === null || typeof __slots[i] !== "object") __slots[i] = { current: initial };
  return __slots[i];
}

function useEffect(effect, deps) {
  const i = __cursor++;
  const slot = __slots[i];
  if (slot && slot.__effect && deps !== undefined && __sameDeps(slot.deps, deps)) return;
  __pendingEffects.push({ i, effect, deps, cleanup: slot && slot.__effect ? slot.cleanup : undefined });
}

const __timers = new Map();
let __timerSeq = 0;

function setTimeout(fn, ms) {
  const id = ++__timerSeq;
  __timers.set(id, { fn, every: false });
  __schedule(id, Number(ms) || 0, false);
  return id;
}

function setInterval(fn, ms) {
  const id = ++__timerSeq;
  __timers.set(id, { fn, every: true });
  __schedule(id, Number(ms) || 0, true);
  return id;
}

function clearTimeout(id) {
  if (__timers.delete(id)) __cancel(id);
}

const clearInterval = clearTimeout;

const kong = Object.freeze({
  followUp: (prompt) => __act("followUp", String(prompt)),
  copy: (text) => __act("copy", String(text)),
  open: (url) => __act("open", String(url)),
});

const console = Object.freeze({
  log: (...args) => __log("log", args.map(String).join(" ")),
  info: (...args) => __log("log", args.map(String).join(" ")),
  warn: (...args) => __log("warn", args.map(String).join(" ")),
  error: (...args) => __log("error", args.map(String).join(" ")),
});

function __runEffects() {
  const effects = __pendingEffects;
  __pendingEffects = [];
  for (const e of effects) {
    if (typeof e.cleanup === "function") e.cleanup();
    const cleanup = e.effect();
    __slots[e.i] = { __effect: true, deps: e.deps, cleanup };
  }
}

export function __render() {
  __cursor = 0;
  __handlers = [];
  __pendingEffects = [];
  const out = [];
  __body(out);
  const nodes = __flat(out, []);
  __dirty = false;
  __runEffects();
  return JSON.stringify({ nodes, dirty: __dirty });
}

export function __event(id, arg) {
  const fn = __handlers[id];
  if (typeof fn !== "function") return false;
  __dirty = false;
  fn(arg);
  return __dirty;
}

export function __fire(id) {
  const timer = __timers.get(id);
  if (!timer) return false;
  if (!timer.every) __timers.delete(id);
  __dirty = false;
  timer.fn();
  return __dirty;
}

// __state is what the hooks hold, as JSON: memos and effects are left out
// and run again, values JSON cannot carry come back as null.
export function __state() {
  return JSON.stringify(__slots.map((s) => {
    if (s && (s.__memo || s.__effect)) return null;
    try {
      JSON.stringify(s);
      return s === undefined ? null : s;
    } catch {
      return null;
    }
  }));
}

export function __restore(json) {
  __slots = JSON.parse(json);
}
