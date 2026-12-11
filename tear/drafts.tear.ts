// Model test for the agentsvc server-side composer draft store.
//
// Desktop and mobile clients push unsent composer state to the shared server,
// so every device can pick up the same draft. The store rejects a put whose
// timestamp is older than the stored one, treats identical content as a
// no-op, deletes the entry when the incoming draft is empty, derives
// sess:/proj: keys from scope ids, caps the store at 256 entries by dropping
// the oldest, and persists everything across service restarts.
//
// The model tracks the exact draft map and asserts that a write the store
// reports as changed is immediately readable with the content it returned.
// Once the 260-entry burst has filled the store the model tracks the entry
// count and the drafts it explicitly wrote, and probes the oldest and newest
// burst entries directly.
import { assert, expect, g, generated, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const START_MS = 1796990400000; // 2026-12-11T12:00:00Z, the bridge's clock
const MAX_ENTRIES = 256;
const BULK_COUNT = 260;
const KEYS = ["k0", "k1", "k2"];
const TEXTS = ["", "alpha", "beta", "hello world"];
const ENGINES = ["", "claude", "codex"];
const MODELS = ["", "opus", "sonnet"];
const ALWAYS: (boolean | null)[] = [null, true, false];
const ATTACH: string[][] = [[], ["/tmp/a.txt"]];

type Op =
  | "put"
  | "put_derived"
  | "put_same"
  | "put_stale"
  | "put_empty"
  | "put_ancient"
  | "put_fresh"
  | "delete"
  | "get"
  | "get_bulk"
  | "advance"
  | "restart"
  | "fill_bulk"
  | "snapshot";

interface Act {
  op: Op;
  keyIdx: number;
  textIdx: number;
  engineIdx: number;
  modelIdx: number;
  alwaysIdx: number;
  attachIdx: number;
  tsClass: number;
  derivedIdx: number;
  bulkIdx: number;
  advanceMs: number;
}

interface DraftContent {
  text: string;
  engine: string;
  model: string;
  alwaysThinking: boolean | null;
  attachments: string[];
}

interface Draft extends DraftContent {
  key: string;
  sessionId: string;
  projectId: string;
  updatedAtMs: number;
}

interface Bulk {
  prefix: string;
  text: string;
  startAt: number;
  entries: number;
  newestKey: string;
  oldestKey: string;
}

interface Pending {
  kind: Op;
  key: string;
  changed: boolean;
  // The draft the service returns: put result, or the draft a get must find.
  returned: Draft | null;
  // Whether the store must still contain that draft after the call.
  readable: boolean;
  // The filled-store probe that writes the oldest draft.
  probe: boolean;
  nowMs: number;
}

interface State {
  nowMs: number;
  seq: number;
  drafts: Record<string, Draft>;
  // The "late" draft only exists while the store had room for it; it is the
  // oldest entry, so the next insert into a full store evicts it again.
  probeDraft: Draft | null;
  bulk: Bulk | null;
  pending: Pending | null;
}

interface RawDraft {
  key?: string;
  sessionId?: string;
  projectId?: string;
  text?: string;
  engine?: string;
  model?: string;
  alwaysThinking?: boolean;
  attachments?: string[];
  updatedAtMs?: number;
}

interface Reply {
  changed?: boolean;
  found?: boolean;
  draft?: RawDraft;
  retrieved?: RawDraft;
  retrievedOK?: boolean;
  drafts?: RawDraft[];
  count?: number;
  nowMs?: number;
  put?: number;
  error?: string;
}

interface Observed {
  count?: number;
  nowMs?: number;
  drafts?: RawDraft[];
}

const drafts = host<BridgeProc, Act, Observed, Reply>({
  open: () =>
    BridgeProc.start(bridgeBin(), "drafts", {
      KONG_TEAR_STATE: `${process.cwd()}/.bin/drafts-state`,
    }),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot"),
  close: (app) => app.close(),
});

function emptyContent(): DraftContent {
  return { text: "", engine: "", model: "", alwaysThinking: null, attachments: [] };
}

function contentFor(a: Act): DraftContent {
  return {
    text: TEXTS[a.textIdx % TEXTS.length]!,
    engine: ENGINES[a.engineIdx % ENGINES.length]!,
    model: MODELS[a.modelIdx % MODELS.length]!,
    alwaysThinking: ALWAYS[a.alwaysIdx % ALWAYS.length]!,
    attachments: [...ATTACH[a.attachIdx % ATTACH.length]!],
  };
}

function contentFrom(d: Draft): DraftContent {
  return {
    text: d.text,
    engine: d.engine,
    model: d.model,
    alwaysThinking: d.alwaysThinking,
    attachments: [...d.attachments],
  };
}

// IsEmpty in agentproto ignores scope ids and timestamps: only composer
// content counts.
function isContentEmpty(c: DraftContent): boolean {
  return (
    c.text === "" &&
    c.engine.trim() === "" &&
    c.model.trim() === "" &&
    c.alwaysThinking === null &&
    c.attachments.length === 0
  );
}

function draftFor(key: string, sessionId: string, projectId: string, c: DraftContent, ts: number): Draft {
  return {
    key,
    sessionId,
    projectId,
    text: c.text,
    engine: c.engine,
    model: c.model,
    alwaysThinking: c.alwaysThinking,
    attachments: [...c.attachments],
    updatedAtMs: ts,
  };
}

// draftContentEqual ignores only UpdatedAtMs.
function contentEqual(a: Draft, b: Draft): boolean {
  return (
    a.key === b.key &&
    a.sessionId === b.sessionId &&
    a.projectId === b.projectId &&
    a.text === b.text &&
    a.engine === b.engine &&
    a.model === b.model &&
    a.alwaysThinking === b.alwaysThinking &&
    a.attachments.length === b.attachments.length &&
    a.attachments.every((v, i) => v === b.attachments[i])
  );
}

function norm(v: RawDraft | null | undefined): Draft | null {
  if (v === null || v === undefined) return null;
  return {
    key: v.key ?? "",
    sessionId: v.sessionId ?? "",
    projectId: v.projectId ?? "",
    text: v.text ?? "",
    engine: v.engine ?? "",
    model: v.model ?? "",
    alwaysThinking: v.alwaysThinking ?? null,
    attachments: [...(v.attachments ?? [])],
    updatedAtMs: v.updatedAtMs ?? 0,
  };
}

function trackedKeys(st: State): string[] {
  return Object.keys(st.drafts).sort();
}

function keyPool(st: State): string[] {
  const pool = [...KEYS];
  for (const key of Object.keys(st.drafts).sort()) {
    if (!pool.includes(key)) pool.push(key);
  }
  return pool;
}

function bulkDraft(bulk: Bulk, i: number): Draft {
  return draftFor(bulk.prefix + String(i), "", "", { ...emptyContent(), text: bulk.text + String(i) }, bulk.startAt + i);
}

function tsFor(st: State, cls: number): number {
  switch (cls % 4) {
    case 0:
      return st.nowMs;
    case 1:
      return 0;
    case 2:
      return st.nowMs - 5000;
    default:
      return st.nowMs + 5000;
  }
}

// predictPut mirrors PutDraft: stale rejection, content-equality no-op, empty
// delete, server-side timestamp assignment. It returns the exact reply the
// service must produce. A probe put is not written into the tracked map: the
// model follows the observed read-back instead, so the same model works
// whether or not the eviction is fixed.
function predictPut(
  st: State,
  key: string,
  sessionId: string,
  projectId: string,
  c: DraftContent,
  ts: number,
  probe: boolean,
): Pending {
  const existed = probe ? st.probeDraft !== null : Object.prototype.hasOwnProperty.call(st.drafts, key);
  if (!isContentEmpty(c)) {
    const prev = probe ? st.probeDraft : (st.drafts[key] ?? null);
    if (prev && ts > 0 && prev.updatedAtMs > 0 && ts < prev.updatedAtMs) {
      return { kind: "put", key, changed: false, returned: prev, readable: true, probe: false, nowMs: 0 };
    }
    const incoming = draftFor(key, sessionId, projectId, c, ts);
    if (prev && contentEqual(prev, incoming)) {
      return { kind: "put", key, changed: false, returned: prev, readable: true, probe: false, nowMs: 0 };
    }
    const stored = draftFor(key, sessionId, projectId, c, ts > 0 ? ts : st.nowMs);
    if (probe) {
      // Trim protects the key just written. With room left the probe simply
      // joins the store; when full it displaces the oldest other entry and
      // the count stays at the cap.
      st.probeDraft = stored;
      if (st.bulk !== null && st.bulk.entries < MAX_ENTRIES) st.bulk.entries++;
    } else {
      if (st.bulk !== null && st.bulk.entries < MAX_ENTRIES) {
        if (!existed) st.bulk.entries++;
      } else if (st.bulk !== null && !existed) {
        // Inserting into a full store trims the oldest entry, and the probe
        // draft is older than every burst draft.
        st.probeDraft = null;
      }
      st.drafts[key] = stored;
    }
    return { kind: "put", key, changed: true, returned: stored, readable: true, probe, nowMs: 0 };
  }
  if (existed) {
    delete st.drafts[key];
    if (st.bulk !== null) st.bulk.entries--;
  }
  return {
    kind: "put",
    key,
    changed: existed,
    returned: draftFor(key, "", "", emptyContent(), 0),
    readable: false,
    probe: false,
    nowMs: 0,
  };
}

// assertList checks the store contents against the model. Before the burst
// the model owns every entry; afterwards it owns the entry count, the drafts
// it wrote, and the oldest/newest burst entries.
function assertList(st: State, reply: { count?: number; drafts?: RawDraft[] }): void {
  const got = (reply.drafts ?? []).map((v) => norm(v)!).sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
  if (st.bulk === null) {
    expect(got, "list").toEqual(trackedKeys(st).map((key) => st.drafts[key]!));
    return;
  }
  expect(got.length, "bulk-list-len").toEqual(st.bulk.entries);
  expect(reply.count ?? got.length, "bulk-count").toEqual(st.bulk.entries);
  for (const key of Object.keys(st.drafts)) {
    const found = got.find((d) => d.key === key);
    assert(found !== undefined, "bulk-tracked-missing", `${key} missing from the draft list`);
    expect(found, "bulk-tracked").toEqual(st.drafts[key]);
  }
  const newest = got.find((d) => d.key === st.bulk!.newestKey);
  expect(newest ?? null, "bulk-newest").toEqual(bulkDraft(st.bulk, BULK_COUNT - 1));
  assert(
    !got.some((d) => d.key === st.bulk!.oldestKey),
    "bulk-oldest",
    `${st.bulk.oldestKey} should have been trimmed out of the store`,
  );
}

export default test<Act, State, { drafts: typeof drafts }>({
  id: "composer-drafts",
  maxSteps: 24,
  hosts: { drafts },
  state: () => ({
    nowMs: START_MS,
    seq: 0,
    drafts: {},
    probeDraft: null,
    bulk: null,
    pending: null,
  }),
  choices(w): Choice<Act>[] {
    const st = w.state;
    const common = {
      keyIdx: g.constant(0),
      textIdx: g.constant(0),
      engineIdx: g.constant(0),
      modelIdx: g.constant(0),
      alwaysIdx: g.constant(0),
      attachIdx: g.constant(0),
      tsClass: g.constant(0),
      derivedIdx: g.constant(0),
      bulkIdx: g.constant(0),
      advanceMs: g.constant(10000),
    };
    const out: Choice<Act>[] = [];
    out.push(
      generated<Act>(
        "put",
        g.object({
          ...common,
          op: g.constant("put"),
          keyIdx: g.int(0, KEYS.length - 1),
          textIdx: g.int(0, TEXTS.length - 1),
          engineIdx: g.int(0, ENGINES.length - 1),
          modelIdx: g.int(0, MODELS.length - 1),
          alwaysIdx: g.int(0, ALWAYS.length - 1),
          attachIdx: g.int(0, ATTACH.length - 1),
          tsClass: g.int(0, 3),
        }),
        5,
      ),
    );
    if (st.bulk === null) {
      out.push(
        generated<Act>(
          "put-derived",
          g.object({ ...common, op: g.constant("put_derived"), derivedIdx: g.int(0, 1) }),
          2,
        ),
      );
      out.push(
        generated<Act>(
          "put-empty",
          g.object({ ...common, op: g.constant("put_empty"), keyIdx: g.int(0, KEYS.length - 1) }),
          1,
        ),
      );
    } else {
      out.push(generated<Act>("put-ancient", g.object({ ...common, op: g.constant("put_ancient") }), 3));
      out.push(
        generated<Act>(
          "put-fresh",
          g.object({
            ...common,
            op: g.constant("put_fresh"),
            keyIdx: g.int(0, KEYS.length - 1),
            textIdx: g.int(0, TEXTS.length - 1),
          }),
          2,
        ),
      );
      out.push(
        generated<Act>("get-bulk", g.object({ ...common, op: g.constant("get_bulk"), bulkIdx: g.int(0, 1) }), 2),
      );
    }
    const tracked = trackedKeys(st);
    if (tracked.length > 0) {
      out.push(
        generated<Act>(
          "put-same",
          g.object({ ...common, op: g.constant("put_same"), keyIdx: g.int(0, tracked.length - 1) }),
          2,
        ),
      );
      out.push(
        generated<Act>(
          "put-stale",
          g.object({ ...common, op: g.constant("put_stale"), keyIdx: g.int(0, tracked.length - 1) }),
          2,
        ),
      );
    }
    const pool = keyPool(st);
    out.push(
      generated<Act>(
        "get",
        g.object({ ...common, op: g.constant("get"), keyIdx: g.int(0, pool.length - 1) }),
        2,
      ),
    );
    out.push(
      generated<Act>(
        "delete",
        g.object({ ...common, op: g.constant("delete"), keyIdx: g.int(0, pool.length - 1) }),
        1,
      ),
    );
    out.push(
      generated<Act>(
        "advance",
        g.object({ ...common, op: g.constant("advance"), advanceMs: g.int(1000, 20000) }),
        1,
      ),
    );
    out.push(generated<Act>("restart", g.object({ ...common, op: g.constant("restart") }), 1));
    out.push(generated<Act>("snapshot", g.object({ ...common, op: g.constant("snapshot") }), 1));
    if (st.bulk === null && tracked.length === 0) {
      out.push(generated<Act>("fill-bulk", g.object({ ...common, op: g.constant("fill_bulk") }), 2));
    }
    return out;
  },
  act(w, action) {
    const st = w.state;
    const app = w.hosts.drafts;
    switch (action.op) {
      case "put": {
        const key = KEYS[action.keyIdx % KEYS.length]!;
        const content = contentFor(action);
        const ts = tsFor(st, action.tsClass);
        st.pending = predictPut(st, key, "", "", content, ts, false);
        app.send({
          op: "put",
          key,
          text: content.text,
          engine: content.engine,
          model: content.model,
          alwaysThinking: content.alwaysThinking,
          attachments: content.attachments,
          updatedAtMs: ts,
        });
        return;
      }
      case "put_derived": {
        const session = action.derivedIdx % 2 === 0;
        const scopeID = session ? "S1" : "P1";
        const key = (session ? "sess:" : "proj:") + scopeID;
        const content = { ...emptyContent(), text: `derived${st.seq++}` };
        st.pending = predictPut(st, key, session ? scopeID : "", session ? "" : scopeID, content, 0, false);
        app.send({
          op: "put",
          key: "",
          sessionId: session ? scopeID : "",
          projectId: session ? "" : scopeID,
          text: content.text,
        });
        return;
      }
      case "put_empty": {
        const key = KEYS[action.keyIdx % KEYS.length]!;
        st.pending = predictPut(st, key, "", "", emptyContent(), 0, false);
        app.send({ op: "put", key });
        return;
      }
      case "put_same": {
        const tracked = trackedKeys(st);
        const key = tracked[action.keyIdx % tracked.length]!;
        const prev = st.drafts[key]!;
        st.pending = predictPut(st, key, prev.sessionId, prev.projectId, contentFrom(prev), st.nowMs, false);
        app.send({
          op: "put",
          key,
          sessionId: prev.sessionId,
          projectId: prev.projectId,
          text: prev.text,
          engine: prev.engine,
          model: prev.model,
          alwaysThinking: prev.alwaysThinking,
          attachments: prev.attachments,
          updatedAtMs: st.nowMs,
        });
        return;
      }
      case "put_stale": {
        const tracked = trackedKeys(st);
        const key = tracked[action.keyIdx % tracked.length]!;
        const prev = st.drafts[key]!;
        const ts = Math.max(1, prev.updatedAtMs - 5000);
        const content = { ...contentFrom(prev), text: `stale${st.seq++}` };
        st.pending = predictPut(st, key, prev.sessionId, prev.projectId, content, ts, false);
        app.send({
          op: "put",
          key,
          sessionId: prev.sessionId,
          projectId: prev.projectId,
          text: content.text,
          engine: content.engine,
          model: content.model,
          alwaysThinking: content.alwaysThinking,
          attachments: content.attachments,
          updatedAtMs: ts,
        });
        return;
      }
      case "put_ancient": {
        const content = { ...emptyContent(), text: "late" };
        st.pending = predictPut(st, "late", "", "", content, 1, true);
        app.send({ op: "put", key: "late", text: "late", updatedAtMs: 1 });
        return;
      }
      case "put_fresh": {
        const key = KEYS[action.keyIdx % KEYS.length]!;
        const content = { ...contentFor(action), text: TEXTS[action.textIdx % TEXTS.length]! || `fresh${st.seq++}` };
        st.pending = predictPut(st, key, "", "", content, 0, false);
        app.send({
          op: "put",
          key,
          text: content.text,
          engine: content.engine,
          model: content.model,
          alwaysThinking: content.alwaysThinking,
          attachments: content.attachments,
        });
        return;
      }
      case "delete": {
        const pool = keyPool(st);
        const key = pool[action.keyIdx % pool.length]!;
        const existed = Object.prototype.hasOwnProperty.call(st.drafts, key);
        if (existed) {
          delete st.drafts[key];
          if (st.bulk !== null) st.bulk.entries--;
        }
        st.pending = { kind: "delete", key, changed: existed, returned: null, readable: false, probe: false, nowMs: 0 };
        app.send({ op: "delete", key });
        return;
      }
      case "get": {
        const pool = keyPool(st);
        const key = pool[action.keyIdx % pool.length]!;
        const want = st.drafts[key] ?? null;
        st.pending = { kind: "get", key, changed: false, returned: want, readable: want !== null, probe: false, nowMs: 0 };
        app.send({ op: "get", key });
        return;
      }
      case "get_bulk": {
        const bulk = st.bulk!;
        if (action.bulkIdx % 2 === 1) {
          const want = bulkDraft(bulk, BULK_COUNT - 1);
          st.pending = { kind: "get", key: want.key, changed: false, returned: want, readable: true, probe: false, nowMs: 0 };
          app.send({ op: "get", key: want.key });
        } else {
          const key = bulk.prefix + "0";
          st.pending = { kind: "get", key, changed: false, returned: null, readable: false, probe: false, nowMs: 0 };
          app.send({ op: "get", key });
        }
        return;
      }
      case "advance": {
        const next = st.nowMs + Math.max(1, action.advanceMs);
        st.nowMs = next;
        st.pending = { kind: "advance", key: "", changed: false, returned: null, readable: false, probe: false, nowMs: next };
        app.send({ op: "set_now", nowMs: next });
        return;
      }
      case "restart": {
        st.pending = { kind: "restart", key: "", changed: false, returned: null, readable: false, probe: false, nowMs: 0 };
        app.send({ op: "restart" });
        return;
      }
      case "snapshot": {
        st.pending = { kind: "snapshot", key: "", changed: false, returned: null, readable: false, probe: false, nowMs: 0 };
        app.send({ op: "snapshot" });
        return;
      }
      case "fill_bulk": {
        const bulk: Bulk = {
          prefix: "b",
          text: "bulk",
          startAt: 1,
          entries: MAX_ENTRIES,
          newestKey: "b" + String(BULK_COUNT - 1),
          oldestKey: "b0",
        };
        st.bulk = bulk;
        st.pending = { kind: "fill_bulk", key: "", changed: false, returned: null, readable: false, probe: false, nowMs: 0 };
        app.send({ op: "put_burst", prefix: bulk.prefix, text: bulk.text, count: BULK_COUNT, startAt: bulk.startAt });
        return;
      }
    }
  },
  reply(w, _sent, raw) {
    const r = raw as Reply;
    const st = w.state;
    const p = st.pending;
    if (p === null) return;
    assert(!r.error, "op-error", `${p.kind}: ${r.error ?? ""}`);

    switch (p.kind) {
      case "put": {
        expect(!!r.changed, "put-changed").toEqual(p.changed);
        expect(norm(r.draft), "put-returned").toEqual(p.returned);
        const retrieved = r.retrievedOK ? norm(r.retrieved) : null;
        // A put reported as changed must be readable with exactly the content
        // the service returned, including the oldest draft written into a
        // full store.
        if (p.readable) {
          expect(retrieved, "put-readable").toEqual(p.returned);
        } else {
          expect(retrieved, "put-deleted").toEqual(null);
        }
        // Follow the observed read-back for the probe draft: it exists only
        // when the store had room or the eviction is fixed.
        if (p.probe) st.probeDraft = retrieved;
        break;
      }
      case "delete": {
        expect(!!r.changed, "delete-changed").toEqual(p.changed);
        break;
      }
      case "get": {
        expect(!!r.found, "get-found").toEqual(p.readable);
        expect(norm(r.draft), "get-draft").toEqual(p.returned);
        break;
      }
      case "advance": {
        expect(r.nowMs ?? 0, "now").toEqual(p.nowMs);
        break;
      }
      case "restart":
      case "snapshot": {
        assertList(st, r);
        break;
      }
      case "fill_bulk": {
        expect(r.put ?? 0, "burst-put").toEqual(BULK_COUNT);
        assertList(st, r);
        break;
      }
    }
    st.pending = null;
  },
  check(w) {
    const snap = w.snapshots.drafts;
    assert(snap !== undefined, "quiet-snapshot", "no snapshot");
    assertList(w.state, snap);
  },
});
