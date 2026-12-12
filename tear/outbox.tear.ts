// Model test for internal/ui/chat/outbox: the durable offline message queue.
// It checks FIFO dispatch (one in-flight entry per session), retryable versus
// terminal failures, retry/edit/remove semantics, gateway-host filtering,
// server online gating, platform enablement, durable reload, and the disk
// normalization of restored entries.
//
// The bridge runs the real Controller with RuntimeReady=false, so loads,
// saves, and dispatch results are synchronous and deterministic. Entries are
// observed from the outbox file the controller writes. Go slice aliasing while
// DrainForAllConnected ranges over entries during synchronous removals is
// reproduced with a backing array that only shrinks its length.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Op =
  | "enqueue"
  | "remove"
  | "edit"
  | "retry"
  | "drain_server"
  | "drain_all"
  | "list"
  | "set_gateway"
  | "set_online"
  | "set_send"
  | "set_platform"
  | "reload"
  | "reset"
  | "seed"
  | "snapshot";

interface Act {
  op: Op;
  session: string;
  prompt: string;
  blockId: string;
  clientMessageId: string;
  attachments: string[];
  id: string;
  server: string;
  gatewayHost: string;
  online: boolean;
  sendMode: string;
  desktop: boolean;
  forceEnabled: boolean;
  seedState: string;
  seedServerId: string;
  seedClientMessageId: string;
}

interface EntryView {
  id: string;
  sessionId: string;
  serverId: string;
  gatewayHostId: string;
  blockId: string;
  prompt: string;
  clientMessageId: string;
  attachments: string[];
  state: string;
  lastError: string;
  attempts: number;
}

interface HostView {
  gatewayHost: string;
  dispatched: string[];
  lastRestored?: { blockId: string; prompt: string; attachments: string[] } | null;
}

interface Reply {
  entries: EntryView[];
  created?: EntryView | null;
  listed?: EntryView[] | null;
  removed: boolean;
  edited: boolean;
  enabled: boolean;
  host: HostView;
}

interface Entry {
  id: string;
  session: string;
  server: string;
  gatewayHost: string;
  blockId: string;
  prompt: string;
  clientMessageId: string;
  attachments: string[];
  state: string;
  lastError: string;
  attempts: number;
}

// Slice mimics a Go slice header over a backing array. Removals shift elements
// left and lower the length without truncating the backing array, so a range
// captured before the removal keeps observing the shifted positions.
interface Slice {
  backing: Entry[];
  len: number;
}

interface Restored {
  blockId: string;
  prompt: string;
  attachments: string[];
}

interface State {
  entries: Slice;
  gateway: string;
  online: Record<string, boolean>;
  sendMode: string;
  desktop: boolean;
  force: boolean;
  inFlight: Record<string, boolean>;
  dispatched: string[];
  lastRestored: Restored | null;
  loaded: boolean;
  removed: boolean;
  edited: boolean;
  listed: Entry[];
  pendingAct: Act | null;
}

const SESSIONS = ["@srvA/conv-a", "conv-b", "@srvB/conv-c"];

const outboxHost = host<BridgeProc, Act, Reply, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "outbox"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function baseAct(op: Op): Act {
  return {
    op,
    session: "",
    prompt: "",
    blockId: "",
    clientMessageId: "",
    attachments: [],
    id: "",
    server: "",
    gatewayHost: "",
    online: true,
    sendMode: "",
    desktop: false,
    forceEnabled: false,
    seedState: "",
    seedServerId: "",
    seedClientMessageId: "",
  };
}

function initState(): State {
  return {
    entries: { backing: [], len: 0 },
    gateway: "",
    online: {},
    sendMode: "",
    desktop: false,
    force: false,
    inFlight: {},
    dispatched: [],
    lastRestored: null,
    loaded: false,
    removed: false,
    edited: false,
    listed: [],
    pendingAct: null,
  };
}

function normalize(id: string): string {
  const v = id.trim();
  if (v === "" || v.toLowerCase() === "local") return "local";
  return v;
}

function deriveServer(session: string): string {
  if (session.startsWith("@")) {
    const slash = session.indexOf("/");
    if (slash > 1) return session.slice(1, slash);
  }
  return "local";
}

function matches(s: State, e: Entry): boolean {
  return e.gatewayHost === "" || e.gatewayHost === s.gateway;
}

function currentEntries(s: State): Entry[] {
  const out: Entry[] = [];
  for (let i = 0; i < s.entries.len; i++) out.push(s.entries.backing[i]!);
  return out;
}

function appendEntry(s: State, e: Entry): void {
  s.entries.backing[s.entries.len] = e;
  s.entries.len++;
}

function removeEntry(s: State, id: string): boolean {
  const backing = s.entries.backing;
  for (let i = 0; i < s.entries.len; i++) {
    if (backing[i]!.id !== id) continue;
    for (let j = i; j < s.entries.len - 1; j++) backing[j] = backing[j + 1]!;
    s.entries.len--;
    return true;
  }
  return false;
}

function findEntry(s: State, id: string): Entry | null {
  for (let i = 0; i < s.entries.len; i++) {
    if (s.entries.backing[i]!.id === id) return s.entries.backing[i]!;
  }
  return null;
}

function isOffline(s: State, sid: string): boolean {
  return s.online[sid] === false;
}

function ensureLoaded(s: State): void {
  s.loaded = true;
}

function drainServer(s: State, rawSid: string): void {
  ensureLoaded(s);
  if (s.entries.len === 0) return;
  const sid = normalize(rawSid);
  if (isOffline(s, sid)) return;
  const busy: Record<string, boolean> = {};
  const captured = s.entries.len;
  for (let i = 0; i < captured; i++) {
    const e = s.entries.backing[i]!;
    if (!matches(s, e)) continue;
    if (e.state === "sending" || s.inFlight[e.id] === true) busy[e.session] = true;
  }
  const dispatched: Entry[] = [];
  for (let i = 0; i < captured; i++) {
    const e = s.entries.backing[i]!;
    if (!matches(s, e)) continue;
    if (normalize(e.server) !== sid) continue;
    if (e.state !== "queued") continue;
    if (busy[e.session] === true) continue;
    e.state = "sending";
    e.attempts++;
    e.lastError = "";
    s.inFlight[e.id] = true;
    busy[e.session] = true;
    dispatched.push({
      ...e,
      attachments: e.attachments.slice(),
    });
  }
  if (dispatched.length === 0) return;
  for (const snap of dispatched) dispatch(s, snap);
}

function dispatch(s: State, snap: Entry): void {
  s.dispatched.push(snap.prompt);
  const mode = s.sendMode;
  delete s.inFlight[snap.id];
  if (mode === "") {
    removeEntry(s, snap.id);
    drainServer(s, snap.server);
    return;
  }
  const e = findEntry(s, snap.id);
  if (e !== null) {
    if (mode === "net") {
      e.state = "queued";
      e.lastError = "";
    } else {
      e.state = "failed";
      e.lastError = mode === "fatal" ? "formatted: boom" : "formatted: translation rejected";
    }
  }
}

function drainAll(s: State): void {
  ensureLoaded(s);
  if (s.entries.len === 0) return;
  const seen: Record<string, boolean> = {};
  const captured = s.entries.len;
  for (let i = 0; i < captured; i++) {
    const e = s.entries.backing[i]!;
    if (!matches(s, e)) continue;
    const sid = normalize(e.server);
    if (seen[sid] === true) continue;
    seen[sid] = true;
    drainServer(s, sid);
  }
}

function apply(s: State, a: Act): void {
  s.removed = false;
  s.edited = false;
  s.listed = [];
  switch (a.op) {
    case "reset":
      resetState(s);
      break;
    case "seed":
      resetState(s);
      if (a.id.trim() !== "" && a.session.trim() !== "") {
        appendEntry(s, {
          id: a.id,
          session: a.session,
          server: a.seedServerId === "" ? deriveServer(a.session) : a.seedServerId,
          gatewayHost: "",
          blockId: "",
          prompt: a.prompt,
          clientMessageId: a.seedClientMessageId,
          attachments: [],
          state: a.seedState === "sending" || a.seedState === "" ? "queued" : a.seedState,
          lastError: "",
          attempts: 0,
        });
      }
      break;
    case "enqueue": {
      ensureLoaded(s);
      const sid = deriveServer(a.session);
      appendEntry(s, {
        id: "<new>",
        session: a.session,
        server: normalize(sid),
        gatewayHost: s.gateway,
        blockId: a.blockId,
        prompt: a.prompt,
        clientMessageId: a.clientMessageId,
        attachments: a.attachments.slice(),
        state: "queued",
        lastError: "",
        attempts: 0,
      });
      break;
    }
    case "remove":
      if (s.loaded) s.removed = removeEntry(s, a.id);
      break;
    case "edit": {
      if (!s.loaded) break;
      const e = findEntry(s, a.id);
      if (e === null) break;
      const target = a.blockId === "" ? e.blockId : a.blockId;
      s.lastRestored = { blockId: target, prompt: e.prompt, attachments: e.attachments.slice() };
      s.edited = removeEntry(s, a.id);
      break;
    }
    case "retry": {
      if (!s.loaded) break;
      const e = findEntry(s, a.id);
      if (e === null) break;
      e.state = "queued";
      e.lastError = "";
      drainServer(s, e.server);
      break;
    }
    case "drain_server":
      drainServer(s, a.server);
      break;
    case "drain_all":
      drainAll(s);
      break;
    case "list": {
      if (a.session === "") break;
      ensureLoaded(s);
      for (const e of currentEntries(s)) {
        if (e.session === a.session && matches(s, e)) s.listed.push(e);
      }
      break;
    }
    case "set_gateway":
      s.gateway = a.gatewayHost.trim();
      break;
    case "set_online":
      s.online[normalize(a.server)] = a.online;
      break;
    case "set_send":
      s.sendMode = a.sendMode;
      break;
    case "set_platform":
      s.desktop = a.desktop;
      s.force = a.forceEnabled;
      break;
    case "reload":
      // A fresh Controller starts with ForceEnabled=false; the Host (desktop
      // platform, gateway, online servers) survives.
      s.loaded = false;
      s.force = false;
      s.removed = false;
      s.edited = false;
      break;
    case "snapshot":
      break;
  }
}

function resetState(s: State): void {
  s.entries = { backing: [], len: 0 };
  s.gateway = "";
  s.online = {};
  s.sendMode = "";
  s.desktop = false;
  s.force = false;
  s.inFlight = {};
  s.dispatched = [];
  s.lastRestored = null;
  s.loaded = false;
  s.removed = false;
  s.edited = false;
  s.listed = [];
}

function checkEntryView(got: EntryView, want: Entry, label: string): void {
  expect(got.id, `${label}-id`).toEqual(want.id);
  expect(got.sessionId, `${label}-session`).toEqual(want.session);
  expect(got.serverId, `${label}-server`).toEqual(want.server);
  expect(got.gatewayHostId ?? "", `${label}-gateway`).toEqual(want.gatewayHost);
  expect(got.blockId ?? "", `${label}-block`).toEqual(want.blockId);
  expect(got.prompt ?? "", `${label}-prompt`).toEqual(want.prompt);
  expect(got.clientMessageId ?? "", `${label}-cmid`).toEqual(want.clientMessageId);
  expect((got.attachments ?? []).length, `${label}-att-count`).toEqual(want.attachments.length);
  for (let i = 0; i < want.attachments.length; i++) {
    expect(got.attachments[i] ?? "", `${label}-att-${i}`).toEqual(want.attachments[i]);
  }
  expect(got.state ?? "", `${label}-state`).toEqual(want.state);
  expect(got.lastError ?? "", `${label}-error`).toEqual(want.lastError);
  expect(got.attempts ?? 0, `${label}-attempts`).toEqual(want.attempts);
}

function checkEntries(rep: Reply, s: State): void {
  const got = rep.entries ?? [];
  const want = currentEntries(s);
  expect(got.length, "entries-length").toEqual(want.length);
  for (let i = 0; i < want.length; i++) {
    checkEntryView(got[i]!, want[i]!, `entry-${i}`);
  }
}

function checkHost(rep: Reply, s: State): void {
  expect(rep.host.gatewayHost ?? "", "host-gateway").toEqual(s.gateway);
  const dispatched = rep.host.dispatched ?? [];
  expect(dispatched.length, "host-dispatched-length").toEqual(s.dispatched.length);
  for (let i = 0; i < s.dispatched.length; i++) {
    expect(dispatched[i] ?? "", `host-dispatched-${i}`).toEqual(s.dispatched[i]);
  }
  const want = s.lastRestored;
  if (want === null) {
    expect(rep.host.lastRestored ?? null, "host-restored-absent").toEqual(null);
  } else {
    assert(rep.host.lastRestored !== undefined && rep.host.lastRestored !== null, "host-restored", "missing restored draft");
    expect(rep.host.lastRestored!.blockId ?? "", "host-restored-block").toEqual(want.blockId);
    expect(rep.host.lastRestored!.prompt ?? "", "host-restored-prompt").toEqual(want.prompt);
    const atts = rep.host.lastRestored!.attachments ?? [];
    expect(atts.length, "host-restored-att-count").toEqual(want.attachments.length);
    for (let i = 0; i < want.attachments.length; i++) {
      expect(atts[i] ?? "", `host-restored-att-${i}`).toEqual(want.attachments[i]);
    }
  }
}

export default test<Act, State, { outbox: typeof outboxHost }>({
  id: "outbox",
  description: "Outbox FIFO draining, retries, gateway filtering, and persistence",
  maxSteps: 40,
  hosts: { outbox: outboxHost },
  state: () => initState(),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    const entries = currentEntries(s).filter((e) => matches(s, e));
    if (s.entries.len < 4) {
      const pick = s.entries.len % 3;
      const session = SESSIONS[pick]!;
      out.push(choice({ ...baseAct("enqueue"), session, prompt: "p1", clientMessageId: "cm-1", blockId: "block-1", attachments: ["a.png"] }, 3));
      out.push(choice({ ...baseAct("enqueue"), session, prompt: "p2", clientMessageId: "cm-2" }, 2));
      out.push(choice({ ...baseAct("enqueue"), session: SESSIONS[(pick + 1) % 3]!, prompt: "p3", clientMessageId: "cm-3" }, 2));
    }
    for (const e of entries.slice(0, 2)) {
      out.push(choice({ ...baseAct("remove"), id: e.id }, 1));
      out.push(choice({ ...baseAct("edit"), id: e.id }, 1));
      out.push(choice({ ...baseAct("edit"), id: e.id, blockId: "edit-block" }, 1));
      out.push(choice({ ...baseAct("retry"), id: e.id }, 1));
    }
    out.push(choice({ ...baseAct("remove"), id: "ghost" }, 1));
    out.push(choice({ ...baseAct("edit"), id: "ghost" }, 1));
    out.push(choice({ ...baseAct("retry"), id: "ghost" }, 1));

    for (const server of ["srvA", "srvB", "local", ""]) {
      out.push(choice({ ...baseAct("drain_server"), server }, 2));
    }
    out.push(choice({ ...baseAct("drain_all") }, 2));

    for (const session of SESSIONS) {
      out.push(choice({ ...baseAct("list"), session }, 1));
    }
    out.push(choice({ ...baseAct("list"), session: "" }, 1));

    out.push(choice({ ...baseAct("set_send"), sendMode: "net" }, 1));
    out.push(choice({ ...baseAct("set_send"), sendMode: "fatal" }, 1));
    out.push(choice({ ...baseAct("set_send"), sendMode: "translation" }, 1));
    out.push(choice({ ...baseAct("set_send"), sendMode: "" }, 2));

    out.push(choice({ ...baseAct("set_online"), server: "srvA", online: false }, 1));
    out.push(choice({ ...baseAct("set_online"), server: "srvA", online: true }, 1));
    out.push(choice({ ...baseAct("set_online"), server: "srvB", online: false }, 1));
    out.push(choice({ ...baseAct("set_online"), server: "local", online: false }, 1));
    out.push(choice({ ...baseAct("set_online"), server: "local", online: true }, 1));

    out.push(choice({ ...baseAct("set_gateway"), gatewayHost: "gw-1" }, 1));
    out.push(choice({ ...baseAct("set_gateway"), gatewayHost: "gw-2" }, 1));
    out.push(choice({ ...baseAct("set_gateway"), gatewayHost: "" }, 1));
    out.push(choice({ ...baseAct("set_gateway"), gatewayHost: " gw-1 " }, 1));

    out.push(choice({ ...baseAct("set_platform"), desktop: true, forceEnabled: false }, 1));
    out.push(choice({ ...baseAct("set_platform"), desktop: true, forceEnabled: true }, 1));
    out.push(choice({ ...baseAct("set_platform"), desktop: false }, 1));

    out.push(choice({ ...baseAct("reload") }, 1));
    out.push(choice({ ...baseAct("snapshot") }, 1));
    out.push(choice({ ...baseAct("seed"), id: "seed-1", session: SESSIONS[0]!, prompt: "seeded", seedState: "sending", seedServerId: "", seedClientMessageId: "seed-cm" }, 1));
    out.push(choice({ ...baseAct("reset") }, 1));
    return out;
  },
  act: (w, a) => {
    w.state.pendingAct = a;
    w.hosts.outbox.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const a = s.pendingAct;
    s.pendingAct = null;
    assert(a !== null, "pending-act", "reply without a pending action");
    const rep = raw as Reply;
    apply(s, a!);

    if (a!.op === "enqueue") {
      assert(rep.created !== undefined && rep.created !== null, "created", "enqueue must return the created entry");
      const created = rep.created!;
      const want = s.entries.backing[s.entries.len - 1]!;
      assert((created.id ?? "") !== "", "created-id", "created entry needs an id");
      want.id = created.id;
      checkEntryView(created, want, "created");
    }
    checkEntries(rep, s);
    expect(rep.removed, "removed-flag").toEqual(s.removed);
    expect(rep.edited, "edited-flag").toEqual(s.edited);
    expect(rep.enabled, "enabled").toEqual(!s.desktop || s.force);

    const listed = rep.listed ?? [];
    expect(listed.length, "listed-length").toEqual(s.listed.length);
    for (let i = 0; i < s.listed.length; i++) {
      checkEntryView(listed[i]!, s.listed[i]!, `listed-${i}`);
    }
    checkHost(rep, s);
  },
  check: (w) => {
    const rep = w.snapshots.outbox;
    checkEntries(rep, w.state);
    checkHost(rep, w.state);
  },
});
