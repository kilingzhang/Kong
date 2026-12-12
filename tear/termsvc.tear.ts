// Model test for internal/termsvc: real /bin/sh terminal sessions driven
// through the service API. It covers creation (fixed and generated ids),
// duplicate/invalid-command/bad-cwd refusal, resize bounds, restart command
// reuse and replacement, spawn failures that leave an exited session with
// exit code -1, bad-cwd restarts that still update the stored command, agent
// binding, close-by-project/agent counts, the bounded 16-entry closed-history
// ring (oldest evicted), and service shutdown.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const MAX_HISTORIES = 16;

type Op =
  | "create"
  | "get"
  | "resize"
  | "clear"
  | "restart"
  | "bind"
  | "close_session"
  | "close_project"
  | "close_agent"
  | "closed_history"
  | "wait_exit"
  | "wait_output"
  | "fill_history"
  | "list"
  | "snapshot"
  | "service_close";

interface Act {
  op: Op;
  id: string;
  projectId: string;
  agentSessionId: string;
  command: string;
  cwd: string;
  cols: number;
  rows: number;
  marker: string;
  timeoutMs: number;
  count: number;
}

interface TermView {
  id: string;
  projectId?: string;
  agentSessionId?: string;
  title: string;
  cwd: string;
  shell: string;
  cols: number;
  rows: number;
  exited: boolean;
  exitCode: number;
  createdAtMicro: number;
}

interface Reply {
  sessions?: TermView[];
  info?: TermView;
  found?: boolean;
  cleared?: boolean;
  closed?: boolean;
  count?: number;
  exited?: boolean;
  timedOut?: boolean;
  matched?: boolean;
  text?: string;
  filled?: number;
  serviceClosed?: boolean;
  error?: string;
  errorKind?: string;
}

interface Observed {
  sessions?: TermView[];
  serviceClosed?: boolean;
}

interface Sess {
  projectId: string;
  agentSessionId: string;
  title: string;
  shell: string;
  cwd: string;
  cols: number;
  rows: number;
  command: string;
  exitKind: "running" | "exiting" | "dead3" | "spawnFailed";
  term: boolean;
  lastMarker: string;
  hasOutput: boolean;
  createdAtMicro: number;
}

interface HistoryEvent {
  ids: string[];
}

interface Pending {
  op: Op;
  id: string;
  expect: string; // "" on success, else the expected errorKind
  projectId: string;
  agentSessionId: string;
  command: string;
  cols: number;
  rows: number;
  marker: string;
  batchIds: string[];
  fillCount: number;
}

interface State {
  sessions: Record<string, Sess>;
  historyEvents: HistoryEvent[];
  histMarkers: Record<string, string>;
  closed: boolean;
  pending: Pending | null;
}

const termsvc = host<BridgeProc, Act, Observed, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "termsvc"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function baseAct(op: Op): Act {
  return {
    op,
    id: "",
    projectId: "",
    agentSessionId: "",
    command: "",
    cwd: "",
    cols: 0,
    rows: 0,
    marker: "",
    timeoutMs: 3000,
    count: 0,
  };
}

function createAct(id: string, command: string, cwd: string, projectId: string, agentSessionId: string): Act {
  return { ...baseAct("create"), id, command, cwd, projectId, agentSessionId, cols: 90, rows: 30 };
}

function exitStateOk(v: { exited: boolean; exitCode: number }, pred: Sess): boolean {
  switch (pred.exitKind) {
    case "running":
      return !v.exited && v.exitCode === 0;
    case "exiting":
      return (!v.exited && v.exitCode === 0) || (v.exited && v.exitCode === 3);
    case "dead3":
      return v.exited && v.exitCode === 3;
    case "spawnFailed":
      return v.exited && v.exitCode === -1;
  }
}

function checkView(v: TermView, pred: Sess, label: string): void {
  expect(v.projectId ?? "", label).toEqual(pred.projectId);
  expect(v.agentSessionId ?? "", label).toEqual(pred.agentSessionId);
  expect(v.title, label).toEqual(pred.title);
  expect(v.shell, label).toEqual(pred.shell);
  expect(v.cwd, label).toEqual(pred.cwd);
  expect(v.cols, label).toEqual(pred.cols);
  expect(v.rows, label).toEqual(pred.rows);
  assert(exitStateOk(v, pred), label, `session ${v.id} exit state diverged (exited=${v.exited} code=${v.exitCode} want ${pred.exitKind})`);
}

function checkSessions(list: TermView[] | undefined, s: State, label: string): void {
  const got = list ?? [];
  const want = Object.keys(s.sessions);
  expect(got.length, label).toEqual(want.length);
  const seen = new Set<string>();
  for (const v of got) {
    const pred = s.sessions[v.id];
    assert(pred !== undefined, label, `unexpected session ${v.id} in list`);
    seen.add(v.id);
    checkView(v, pred!, label);
  }
  for (const id of want) {
    assert(seen.has(id), label, `session ${id} missing from list`);
  }
  for (let i = 1; i < got.length; i++) {
    const a = got[i - 1]!;
    const b = got[i]!;
    const ordered = a.createdAtMicro < b.createdAtMicro || (a.createdAtMicro === b.createdAtMicro && a.id < b.id);
    assert(ordered, label, `session list out of order at ${a.id} / ${b.id}`);
  }
}

// historyFound predicts ClosedHistory membership for ids whose latest record
// event is a single-id close. Multi-id batch events are ambiguous because the
// service closes matching sessions in map order, so those ids are skipped.
function historyFound(s: State, id: string): boolean | null {
  let idx = -1;
  for (let i = 0; i < s.historyEvents.length; i++) {
    if (s.historyEvents[i]!.ids.includes(id)) idx = i;
  }
  if (idx < 0) return false;
  if (s.historyEvents[idx]!.ids.length !== 1) return null;
  let later = 0;
  for (let i = idx + 1; i < s.historyEvents.length; i++) later += s.historyEvents[i]!.ids.length;
  return later < MAX_HISTORIES;
}

function recordHistory(s: State, ids: string[], marker: string): void {
  const withOutput = ids.filter((id) => s.sessions[id]?.hasOutput);
  if (withOutput.length === 0) return;
  s.historyEvents.push({ ids: withOutput.slice() });
  for (const id of withOutput) s.histMarkers[id] = marker;
}

function removeSession(s: State, id: string): void {
  delete s.sessions[id];
}

export default test<Act, State, { termsvc: typeof termsvc }>({
  id: "termsvc",
  description: "Terminal service session lifecycle, restart failures, binds, and closed-history retention",
  maxSteps: 46,
  hosts: { termsvc },
  state: () => ({ sessions: {}, historyEvents: [], histMarkers: {}, closed: false, pending: null }),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    const ids = Object.keys(s.sessions).sort();

    if (!s.closed) {
      for (const slot of ["t0", "t1", "t2", "t3"]) {
        out.push(choice(createAct(slot, "long", "temp", "p1", "a1"), 2));
        out.push(choice(createAct(slot, "echoer", "temp", "p2", "a2"), 2));
        out.push(choice(createAct(slot, "invalid", "temp", "p1", ""), 1));
      }
      out.push(choice({ ...createAct("", "echoer", "temp", "p1", "a1") }, 2));
      out.push(choice({ ...createAct("", "long", "temp", "p2", "") }, 1));
      out.push(choice({ ...createAct("t9", "long", "bad", "p1", "a1") }, 1));
      out.push(choice({ ...createAct("t9", "long", "temp", "p1", "a1"), cols: 0, rows: 0 }, 1));
      if (ids.length > 0) {
        out.push(choice(createAct(ids[0]!, "long", "temp", "p1", "a1"), 1)); // duplicate id
      }

      for (const id of ids) {
        const sess = s.sessions[id]!;
        out.push(choice({ ...baseAct("get"), id }, 1));
        out.push(choice({ ...baseAct("resize"), id, cols: 120, rows: 40 }, 1));
        out.push(choice({ ...baseAct("resize"), id, cols: sess.cols, rows: sess.rows }, 1));
        out.push(choice({ ...baseAct("resize"), id, cols: 0, rows: 20 }, 1));
        out.push(choice({ ...baseAct("clear"), id }, 1));
        out.push(choice({ ...baseAct("bind"), id, agentSessionId: sess.agentSessionId === "a1" ? "a2" : "a1" }, 1));
        out.push(choice({ ...baseAct("bind"), id, agentSessionId: "" }, 1));
        out.push(choice({ ...baseAct("close_session"), id }, 1));
        out.push(choice({ ...baseAct("restart"), id, command: "keep", cwd: "keep" }, 2));
        out.push(choice({ ...baseAct("restart"), id, command: "echoer", cwd: "temp" }, 1));
        out.push(choice({ ...baseAct("restart"), id, command: "exit3", cwd: "keep" }, 1));
        out.push(choice({ ...baseAct("restart"), id, command: "invalid", cwd: "keep" }, 1));
        out.push(choice({ ...baseAct("restart"), id, command: "long", cwd: "bad" }, 1));
        if (sess.command === "exit3") {
          out.push(choice({ ...baseAct("wait_exit"), id }, 2));
        }
        if (sess.command === "echoer") {
          out.push(choice({ ...baseAct("wait_output"), id, marker: `m-${id}` }, 2));
        }
      }

      out.push(choice({ ...baseAct("close_project"), projectId: "p1" }, 1));
      out.push(choice({ ...baseAct("close_project"), projectId: "p2" }, 1));
      out.push(choice({ ...baseAct("close_agent"), agentSessionId: "a1" }, 1));
      out.push(choice({ ...baseAct("close_agent"), agentSessionId: "a2" }, 1));
      out.push(choice({ ...baseAct("fill_history"), count: 3 }, 1));
      out.push(choice({ ...baseAct("fill_history"), count: 18 }, 2));
    }

    out.push(choice({ ...baseAct("get"), id: "ghost" }, 1));
    out.push(choice({ ...baseAct("resize"), id: "ghost", cols: 50, rows: 20 }, 1));
    out.push(choice({ ...baseAct("restart"), id: "ghost", command: "keep", cwd: "keep" }, 1));
    out.push(choice({ ...baseAct("bind"), id: "ghost", agentSessionId: "a1" }, 1));
    out.push(choice({ ...baseAct("clear"), id: "ghost" }, 1));
    out.push(choice({ ...baseAct("close_session"), id: "ghost" }, 1));
    for (const id of ["hist-0", "hist-2", "hist-17", "nope"]) {
      out.push(choice({ ...baseAct("closed_history"), id }, 1));
    }
    // Probe ids whose latest history record is order-deterministic.
    for (const id of Object.keys(s.histMarkers)) {
      if (historyFound(s, id) !== null) out.push(choice({ ...baseAct("closed_history"), id }, 1));
    }
    out.push(choice({ ...baseAct("list") }, 1));
    out.push(choice({ ...baseAct("snapshot") }, 1));
    if (!s.closed) out.push(choice({ ...baseAct("service_close") }, 1));
    return out;
  },
  act: (w, a) => {
    const s = w.state;
    const id = a.id.trim();
    const sess = s.sessions[id];
    const p: Pending = {
      op: a.op,
      id,
      expect: "",
      projectId: a.projectId.trim(),
      agentSessionId: a.agentSessionId.trim(),
      command: a.command,
      cols: a.cols,
      rows: a.rows,
      marker: a.marker,
      batchIds: [],
      fillCount: a.count,
    };
    switch (a.op) {
      case "create": {
        if (s.closed) p.expect = "closed";
        else if (id !== "" && sess !== undefined) p.expect = "exists";
        else if (a.cwd === "bad") p.expect = "invalid_params";
        else if (a.command === "invalid") p.expect = "spawn";
        p.cols = a.cols > 0 ? a.cols : 80;
        p.rows = a.rows > 0 ? a.rows : 24;
        p.command = a.command;
        break;
      }
      case "get":
        break;
      case "resize":
        if (a.cols <= 0 || a.rows <= 0) p.expect = "invalid_params";
        else if (s.closed || sess === undefined) p.expect = "not_found";
        break;
      case "clear":
        if (s.closed || sess === undefined) p.expect = "not_found";
        break;
      case "restart": {
        if (s.closed || sess === undefined) {
          p.expect = "not_found";
          break;
        }
        // The service stores the new command before it resolves the cwd, so a
        // bad-cwd restart still replaces the command used by later "keep".
        p.command = a.command === "keep" ? sess.command : a.command;
        if (a.cwd === "bad") {
          p.expect = "invalid_params";
        } else if (p.command === "invalid") {
          p.expect = "spawn";
        }
        break;
      }
      case "bind":
        if (s.closed || sess === undefined) p.expect = "not_found";
        break;
      case "close_project": {
        for (const [sid, entry] of Object.entries(s.sessions)) {
          if (!s.closed && entry.projectId === p.projectId) p.batchIds.push(sid);
        }
        break;
      }
      case "close_agent": {
        for (const [sid, entry] of Object.entries(s.sessions)) {
          if (!s.closed && entry.agentSessionId === p.agentSessionId) p.batchIds.push(sid);
        }
        break;
      }
      case "fill_history":
        break;
      case "closed_history":
        break;
      case "wait_exit":
      case "wait_output":
      case "close_session":
      case "list":
      case "snapshot":
      case "service_close":
        break;
    }
    s.pending = p;
    w.hosts.termsvc.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const p = s.pending;
    s.pending = null;
    assert(p !== null, "reply-pending", "reply without a pending action");
    const rep = raw as Reply;

    switch (p!.op) {
      case "create": {
        if (p!.expect !== "") {
          assert((rep.error ?? "") !== "", "create-refused", `create expected ${p!.expect} but succeeded`);
          expect(rep.errorKind ?? "", "create-refused").toEqual(p!.expect);
          break;
        }
        expect(rep.error ?? "", "create-ok").toEqual("");
        const info = rep.info;
        assert(info !== undefined, "create-ok", "successful create returned no info");
        const newID = info!.id;
        assert(newID !== "", "create-id", "created session has an empty id");
        assert(s.sessions[newID] === undefined, "create-id", `duplicate session id ${newID}`);
        expect(info!.shell, "create-shell").toEqual("/bin/sh");
        expect(info!.title, "create-title").toEqual("sh");
        expect(info!.cwd, "create-cwd").toEqual("$WORK");
        expect(info!.cols, "create-size").toEqual(p!.cols);
        expect(info!.rows, "create-size").toEqual(p!.rows);
        expect(info!.projectId ?? "", "create-project").toEqual(p!.projectId);
        expect(info!.agentSessionId ?? "", "create-agent").toEqual(p!.agentSessionId);
        assert(!info!.exited && info!.exitCode === 0, "create-exit", "new session is not running");
        assert(info!.createdAtMicro > 0, "create-time", "session has no creation time");
        s.sessions[newID] = {
          projectId: p!.projectId,
          agentSessionId: p!.agentSessionId,
          title: "sh",
          shell: "/bin/sh",
          cwd: "$WORK",
          cols: p!.cols,
          rows: p!.rows,
          command: p!.command,
          exitKind: "running",
          term: true,
          lastMarker: "",
          hasOutput: false,
          createdAtMicro: info!.createdAtMicro,
        };
        break;
      }
      case "get": {
        const found = s.sessions[p!.id] !== undefined && !s.closed;
        expect(rep.found ?? false, "get-found").toEqual(found);
        if (found) {
          assert(rep.info !== undefined, "get-info", "found session missing from reply");
          checkView(rep.info!, s.sessions[p!.id]!, "get-info");
        }
        break;
      }
      case "resize": {
        if (p!.expect !== "") {
          expect(rep.errorKind ?? "", "resize-refused").toEqual(p!.expect);
          break;
        }
        expect(rep.error ?? "", "resize-ok").toEqual("");
        const info = rep.info;
        assert(info !== undefined, "resize-ok", "resize returned no info");
        s.sessions[p!.id]!.cols = info!.cols;
        s.sessions[p!.id]!.rows = info!.rows;
        checkView(info!, s.sessions[p!.id]!, "resize-info");
        break;
      }
      case "clear": {
        if (p!.expect !== "") {
          expect(rep.errorKind ?? "", "clear-refused").toEqual(p!.expect);
          break;
        }
        expect(rep.error ?? "", "clear-ok").toEqual("");
        expect(rep.cleared ?? false, "clear-ok").toEqual(s.sessions[p!.id]!.term);
        break;
      }
      case "restart": {
        if (p!.expect === "not_found") {
          expect(rep.errorKind ?? "", "restart-missing").toEqual("not_found");
          break;
        }
        if (p!.expect === "invalid_params") {
          // Command replacement survives the rejected cwd; nothing else moves.
          expect(rep.errorKind ?? "", "restart-bad-cwd").toEqual("invalid_params");
          s.sessions[p!.id]!.command = p!.command;
          break;
        }
        if (p!.expect === "spawn") {
          expect(rep.errorKind ?? "", "restart-spawn").toEqual("spawn");
          const entry = s.sessions[p!.id]!;
          entry.command = p!.command;
          entry.exitKind = "spawnFailed";
          entry.term = false;
          break;
        }
        expect(rep.error ?? "", "restart-ok").toEqual("");
        const info = rep.info;
        assert(info !== undefined, "restart-ok", "restart returned no info");
        const entry = s.sessions[p!.id]!;
        entry.command = p!.command;
        entry.shell = "/bin/sh";
        entry.title = "sh";
        entry.cwd = "$WORK";
        entry.term = true;
        entry.exitKind = p!.command === "exit3" ? "exiting" : "running";
        checkView(info!, entry, "restart-info");
        break;
      }
      case "bind": {
        if (p!.expect !== "") {
          expect(rep.errorKind ?? "", "bind-refused").toEqual(p!.expect);
          break;
        }
        expect(rep.error ?? "", "bind-ok").toEqual("");
        const info = rep.info;
        assert(info !== undefined, "bind-ok", "bind returned no info");
        s.sessions[p!.id]!.agentSessionId = p!.agentSessionId;
        checkView(info!, s.sessions[p!.id]!, "bind-info");
        break;
      }
      case "close_session": {
        const expected = !s.closed && s.sessions[p!.id] !== undefined;
        expect(rep.closed ?? false, "close-session").toEqual(expected);
        if (expected) {
          if (s.sessions[p!.id]!.hasOutput) recordHistory(s, [p!.id], s.sessions[p!.id]!.lastMarker);
          removeSession(s, p!.id);
        }
        break;
      }
      case "close_project":
      case "close_agent": {
        const expected = s.closed ? 0 : p!.batchIds.length;
        expect(rep.count ?? -1, `count-${p!.op}`).toEqual(expected);
        if (expected > 0) {
          // Batch order is not observable; all ids land in one record event.
          const withOutput: string[] = [];
          for (const sid of p!.batchIds) {
            if (s.sessions[sid]?.hasOutput) withOutput.push(sid);
          }
          if (withOutput.length > 0) {
            s.historyEvents.push({ ids: withOutput.slice() });
            for (const sid of withOutput) s.histMarkers[sid] = s.sessions[sid]?.lastMarker ?? "";
          }
          for (const sid of p!.batchIds) removeSession(s, sid);
        }
        break;
      }
      case "wait_exit": {
        expect(rep.error ?? "", "wait-exit").toEqual("");
        expect(rep.timedOut ?? false, "wait-exit").toEqual(false);
        expect(rep.exited ?? false, "wait-exit").toEqual(true);
        assert(rep.info !== undefined, "wait-exit", "wait_exit returned no info");
        expect(rep.info!.exitCode, "wait-exit").toEqual(3);
        s.sessions[p!.id]!.exitKind = "dead3";
        checkView(rep.info!, s.sessions[p!.id]!, "wait-exit");
        break;
      }
      case "wait_output": {
        expect(rep.error ?? "", "wait-output").toEqual("");
        expect(rep.matched ?? false, "wait-output").toEqual(true);
        assert((rep.text ?? "").includes(`got:${p!.marker}`), "wait-output", "echo output missing the marker");
        const entry = s.sessions[p!.id]!;
        entry.lastMarker = p!.marker;
        entry.hasOutput = true;
        break;
      }
      case "fill_history": {
        expect(rep.error ?? "", "fill-history").toEqual("");
        expect(rep.filled ?? 0, "fill-history").toEqual(p!.fillCount);
        for (let i = 0; i < p!.fillCount; i++) {
          const sid = `hist-${i}`;
          s.historyEvents.push({ ids: [sid] });
          s.histMarkers[sid] = `fill-${sid}`;
        }
        break;
      }
      case "closed_history": {
        const want = historyFound(s, p!.id);
        if (want !== null) expect(rep.found ?? false, "closed-history").toEqual(want);
        if (want === true) {
          const marker = s.histMarkers[p!.id] ?? "";
          assert((rep.text ?? "").includes(`got:${marker}`), "closed-history", "history text missing the recorded output");
        }
        break;
      }
      case "service_close": {
        expect(rep.serviceClosed ?? false, "service-close").toEqual(true);
        expect(s.closed, "service-close").toEqual(false);
        s.closed = true;
        s.sessions = {};
        break;
      }
      case "list":
      case "snapshot":
        break;
    }

    checkSessions(rep.sessions, s, `sessions-${p!.op}`);
  },
  check: (w) => {
    const s = w.state;
    const obs = w.snapshots.termsvc;
    checkSessions(obs.sessions, s, "observe-sessions");
    expect(obs.serviceClosed ?? false, "observe-closed").toEqual(s.closed);
  },
});
