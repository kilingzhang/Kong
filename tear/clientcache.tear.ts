// Model test for internal/clientcache: the disposable client mirror cache
// SQLite store. It checks that saves are readable as written, that empty or
// empty-hydrate entries never create rows, that node-scoped session deletion
// and node deletion behave exactly, that node indexes upsert by node id, that
// oversized entries are silently dropped, that reopening the store keeps the
// mirror, and that session capacity evicts the least recently accessed entry
// (loads count as access).
//
// A fill op saves sessions one at a time, so the model can predict the exact
// 64-entry survivor set from its access ticks.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const MAX_SESSIONS = 64;

type Op =
  | "save_session"
  | "load_session"
  | "delete_session"
  | "save_node"
  | "save_huge_node"
  | "delete_node"
  | "fill_sessions"
  | "reopen"
  | "snapshot";

interface Act {
  op: Op;
  sessionId: string;
  serverId: string;
  instanceId: string;
  title: string;
  text: string;
  lastSeq: number;
  updatedAtMs: number;
  emptyKind: string;
  nodeId: string;
  revision: number;
  projectId: string;
  prefix: string;
  count: number;
  pauseMs: number;
  hugeBytes: number;
}

interface SessionView {
  sessionId: string;
  serverId: string;
  instanceId?: string;
  lastSeq: number;
  updatedAtMs: number;
  title?: string;
  text?: string;
}

interface NodeView {
  nodeId: string;
  instanceId?: string;
  revision: number;
  updatedAtMs: number;
  projectIds?: string[];
  sessionIds?: string[];
}

interface Reply {
  nodes?: NodeView[] | null;
  session?: SessionView;
  found?: boolean;
  saved?: boolean;
  deleted?: boolean;
  filled?: number;
  error?: string;
}

interface Observed {
  nodes?: NodeView[] | null;
}

interface Sess {
  serverId: string;
  instanceId: string;
  lastSeq: number;
  title: string;
  text: string;
  updatedAtMs: number;
  access: number;
}

interface Node {
  instanceId: string;
  revision: number;
  projectId: string;
  sessionId: string;
}

interface Fill {
  prefix: string;
  count: number;
}

interface Pending {
  op: Op;
  // Session prediction for save/load/delete.
  key: string;
  inserts: boolean;
  exists: boolean;
  found: boolean;
  savedText: string;
  // Node prediction.
  nodeKey: string;
  nodeInserts: boolean;
  node: Node | null;
  huge: boolean;
  // Fill prediction.
  fill: Fill | null;
  priorAccess: number;
}

interface State {
  sessions: Record<string, Sess>;
  nodes: Record<string, Node>;
  access: number;
  pending: Pending | null;
}

const clientcache = host<BridgeProc, Act, Observed, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "clientcache"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function baseAct(op: Op): Act {
  return {
    op,
    sessionId: "",
    serverId: "",
    instanceId: "",
    title: "",
    text: "",
    lastSeq: 0,
    updatedAtMs: 0,
    emptyKind: "none",
    nodeId: "",
    revision: 0,
    projectId: "",
    prefix: "",
    count: 0,
    pauseMs: 2,
    hugeBytes: 0,
  };
}

function touch(s: State, id: string): void {
  const entry = s.sessions[id];
  assert(entry !== undefined, "session-track", `touch of unknown session ${id}`);
  s.access++;
  entry!.access = s.access;
}

function evict(s: State): void {
  const ids = Object.keys(s.sessions);
  if (ids.length <= MAX_SESSIONS) return;
  const ordered = ids.slice().sort((a, b) => {
    const da = s.sessions[a]!.access;
    const db = s.sessions[b]!.access;
    if (da !== db) return da - db;
    return a < b ? -1 : a > b ? 1 : 0;
  });
  for (const id of ordered.slice(0, ids.length - MAX_SESSIONS)) {
    delete s.sessions[id];
  }
}

function expectedNodes(s: State): NodeView[] {
  const out: NodeView[] = [];
  for (const id of Object.keys(s.nodes).sort()) {
    const n = s.nodes[id]!;
    out.push({
      nodeId: id,
      instanceId: n.instanceId,
      revision: n.revision,
      projectIds: [n.projectId],
      sessionIds: [n.sessionId],
    });
  }
  return out;
}

function sameStrings(a: string[] = [], b: string[] = []): boolean {
  if (a.length !== b.length) return false;
  const sa = a.slice().sort();
  const sb = b.slice().sort();
  return sa.every((v, i) => v === sb[i]);
}

function checkNodes(got: NodeView[] | null | undefined, want: NodeView[], label: string): void {
  const g = got ?? [];
  expect(g.length, label).toEqual(want.length);
  const byID = new Map(g.map((n) => [n.nodeId, n]));
  for (const w of want) {
    const n = byID.get(w.nodeId);
    assert(n !== undefined, label, `missing node ${w.nodeId}`);
    expect(n!.instanceId ?? "", label).toEqual(w.instanceId);
    expect(n!.revision, label).toEqual(w.revision);
    assert(sameStrings(n!.projectIds, w.projectIds), label, `node ${w.nodeId} projects diverged`);
    assert(sameStrings(n!.sessionIds, w.sessionIds), label, `node ${w.nodeId} sessions diverged`);
  }
}

function withSession(a: Act, id: string): Act {
  return {
    ...a,
    sessionId: id,
    serverId: "hostA",
    instanceId: "inst-1",
    title: `title-${id}`,
    text: a.text === "" ? `text-${id}` : a.text,
    lastSeq: 7,
    updatedAtMs: 1000 + (id.charCodeAt(0) || 0),
    projectId: "p1",
  };
}

export default test<Act, State, { clientcache: typeof clientcache }>({
  id: "clientcache",
  description: "Client mirror cache session/node persistence and LRU eviction",
  maxSteps: 34,
  hosts: { clientcache },
  state: () => ({ sessions: {}, nodes: {}, access: 0, pending: null }),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    const sessIDs = ["s0", "s1", "s2"];
    for (const id of sessIDs) {
      out.push(choice(withSession(baseAct("save_session"), id)));
      out.push(choice({ ...withSession(baseAct("save_session"), id), text: "rewritten" }, 1));
      const empty = withSession(baseAct("save_session"), id);
      out.push(choice({ ...empty, emptyKind: "session_id" }, 1));
      const emptyHydrate = withSession(baseAct("save_session"), id);
      out.push(choice({ ...emptyHydrate, emptyKind: "hydrate" }, 1));
      out.push(choice({ ...withSession(baseAct("load_session"), id), text: "" }, 1));
      out.push(choice({ ...withSession(baseAct("delete_session"), id), text: "" }, 1));
    }
    out.push(choice({ ...baseAct("load_session"), sessionId: "" }, 1));
    out.push(choice({ ...withSession(baseAct("load_session"), "ghost"), text: "" }, 1));
    out.push(choice({ ...withSession(baseAct("delete_session"), "ghost"), text: "" }, 1));

    for (const [nodeId, rev] of [["hostA", 1], ["hostB", 2], ["", 3]] as [string, number][]) {
      out.push(
        choice({
          ...withSession(baseAct("save_node"), "s0"),
          nodeId,
          revision: rev,
          serverId: "",
        }),
      );
    }
    out.push(choice({ ...withSession(baseAct("save_node"), "s1"), nodeId: "hostA", revision: 9, instanceId: "inst-9" } as Act, 1));
    out.push(choice({ ...baseAct("delete_node"), nodeId: "hostA" }, 1));
    out.push(choice({ ...baseAct("delete_node"), nodeId: "hostB" }, 1));
    out.push(choice({ ...baseAct("delete_node"), nodeId: "" }, 1));
    out.push(choice({ ...baseAct("save_huge_node"), nodeId: "huge", revision: 1, hugeBytes: 5 << 20 }, 1));

    for (const count of [6, 30, 70]) {
      out.push(choice({ ...baseAct("fill_sessions"), prefix: "f", count, pauseMs: 2, serverId: "hostA", projectId: "p1", instanceId: "inst-1", text: "fill" }, 1));
    }
    out.push(choice({ ...baseAct("reopen") }, 1));
    out.push(choice({ ...baseAct("snapshot") }, 1));
    // Probe the oldest and newest survivors after a fill: those loads must
    // agree with the eviction prediction.
    if (Object.keys(s.sessions).length > 0) {
      out.push(choice({ ...baseAct("load_session"), sessionId: "f0", text: "" }, 1));
      out.push(choice({ ...baseAct("load_session"), sessionId: "f69", text: "" }, 1));
    }
    return out;
  },
  act: (w, a) => {
    const s = w.state;
    const p: Pending = {
      op: a.op,
      key: a.sessionId.trim(),
      inserts: false,
      exists: false,
      found: false,
      savedText: a.text,
      nodeKey: a.nodeId.trim(),
      nodeInserts: false,
      node: null,
      huge: false,
      fill: null,
      priorAccess: s.access,
    };
    switch (a.op) {
      case "save_session": {
        const key = a.sessionId.trim();
        p.exists = s.sessions[key] !== undefined;
        p.inserts = key !== "" && a.emptyKind === "none";
        p.found = p.inserts || p.exists;
        break;
      }
      case "load_session":
      case "delete_session":
        p.key = a.sessionId.trim();
        p.exists = s.sessions[p.key] !== undefined;
        p.found = p.exists;
        break;
      case "save_node":
        p.nodeKey = a.nodeId.trim();
        p.nodeInserts = p.nodeKey !== "";
        p.node = {
          instanceId: a.instanceId.trim(),
          revision: a.revision,
          projectId: a.projectId,
          sessionId: a.sessionId,
        };
        break;
      case "save_huge_node":
        p.nodeKey = a.nodeId.trim();
        p.huge = true;
        p.nodeInserts = false; // oversized entries must be dropped
        break;
      case "delete_node":
        p.nodeKey = a.nodeId.trim();
        break;
      case "fill_sessions":
        p.fill = { prefix: a.prefix, count: a.count };
        break;
      case "reopen":
      case "snapshot":
        break;
    }
    s.pending = p;
    w.hosts.clientcache.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const p = s.pending;
    s.pending = null;
    assert(p !== null, "reply-pending", "reply without a pending action");
    const rep = raw as Reply;
    expect(rep.error ?? "", `rpc-${p!.op}`).toEqual("");

    switch (p!.op) {
      case "save_session": {
        if (p!.inserts) {
          const existing = s.sessions[p!.key];
          s.sessions[p!.key] = {
            serverId: "hostA",
            instanceId: "inst-1",
            lastSeq: 7,
            title: `title-${p!.key}`,
            text: p!.savedText,
            updatedAtMs: 1000 + (p!.key.charCodeAt(0) || 0),
            access: existing?.access ?? 0,
          };
          touch(s, p!.key);
          evict(s);
        }
        break;
      }
      case "load_session": {
        if (!p!.found) {
          expect(rep.found ?? false, "load-missing").toEqual(false);
          break;
        }
        expect(rep.found ?? false, "load-found").toEqual(true);
        assert(rep.session !== undefined, "load-found", "found session missing from reply");
        const view = rep.session!;
        const want = s.sessions[p!.key]!;
        expect(view.sessionId, "load-session").toEqual(p!.key);
        expect(view.serverId, "load-session").toEqual(want.serverId);
        expect(view.lastSeq, "load-session").toEqual(want.lastSeq);
        expect(view.title ?? "", "load-session").toEqual(want.title);
        expect(view.text ?? "", "load-session").toEqual(want.text);
        touch(s, p!.key);
        break;
      }
      case "delete_session":
        delete s.sessions[p!.key];
        break;
      case "save_node": {
        if (p!.nodeInserts) {
          s.nodes[p!.nodeKey] = p!.node!;
        }
        break;
      }
      case "save_huge_node": {
        // No state change: the oversized payload must never be stored.
        break;
      }
      case "delete_node": {
        const key = p!.nodeKey;
        if (key !== "") {
          delete s.nodes[key];
          for (const id of Object.keys(s.sessions)) {
            if (s.sessions[id]!.serverId === key) delete s.sessions[id];
          }
        }
        break;
      }
      case "fill_sessions": {
        const f = p!.fill!;
        expect(rep.filled ?? 0, "fill-count").toEqual(f.count);
        for (let i = 0; i < f.count; i++) {
          const id = `${f.prefix}${i}`;
          const existing = s.sessions[id];
          s.sessions[id] = {
            serverId: "hostA",
            instanceId: "",
            lastSeq: 0,
            title: id,
            text: "fill",
            updatedAtMs: 0,
            access: existing?.access ?? 0,
          };
          s.access++;
          s.sessions[id]!.access = s.access;
          evict(s);
        }
        break;
      }
      case "reopen":
      case "snapshot":
        break;
    }
    checkNodes(rep.nodes, expectedNodes(s), `nodes-${p!.op}`);
  },
  check: (w) => {
    checkNodes(w.snapshots.clientcache.nodes, expectedNodes(w.state), "observe-nodes");
  },
});
