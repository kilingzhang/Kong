// Model test for internal/ui/chat/gitpanel: a real Controller driven by a
// scripted host. It covers pane lifecycle, summary modes (ok/async/error),
// early-return rules, branch and diff fetches, held callbacks (including stale
// generation and stale cache-entry guards), selection fallback, and
// InvalidateRepo clearing diffs before a forced refresh.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Op =
  | "set_target"
  | "clear_target"
  | "ensure_pane"
  | "destroy_pane"
  | "pane"
  | "refresh"
  | "invalidate_repo"
  | "set_summary_mode"
  | "set_branch_mode"
  | "set_diff_mode"
  | "hold_branches"
  | "hold_diffs"
  | "flush_branch"
  | "flush_diff"
  | "snapshot";

interface Act {
  op: Op;
  blockId: string;
  serverId: string;
  rootPath: string;
  baseRef: string;
  force: boolean;
  on: boolean;
  root: string;
  file: string;
  mode: string;
}

interface FileView {
  path: string;
  status: string;
}

interface DiffView {
  path: string;
  binary: boolean;
  hasData: boolean;
  dataFiles: number;
}

interface PaneView {
  blockId: string;
  serverId: string;
  rootPath: string;
  baseRef: string;
  hasLoaded: boolean;
  summaryLoading: boolean;
  summaryErr: string;
  summaryRoot: string;
  summaryBranch: string;
  summaryFiles: FileView[];
  selectedPath: string;
  diffs: DiffView[];
  branches: string[] | null;
}

interface Counters {
  summary: number;
  branches: number;
  diffs: number;
  invalidates: number;
}

interface Reply {
  panes?: PaneView[];
  pane?: PaneView;
  found?: boolean;
  flushed?: boolean;
  counters?: Counters;
  pendingBranches?: number;
  pendingDiffs?: number;
  error?: string;
}

interface Observed {
  panes?: PaneView[];
}

interface DiffPred {
  entry: number;
  loading: boolean;
  hasData: boolean;
  binary: boolean;
  dataFiles: number;
  errCache: boolean;
}

interface SummaryPred {
  root: string;
  branch: string;
  files: FileView[];
}

interface PanePred {
  serverId: string;
  rootPath: string;
  baseRef: string;
  gen: number;
  hasLoaded: boolean;
  summaryLoading: boolean;
  summaryErr: string;
  summary: SummaryPred;
  selectedPath: string;
  diffs: Record<string, DiffPred>;
  branches: string[] | null;
  branchesRoot: string;
  branchesLoading: boolean;
}

interface BranchPayload {
  kind: "ok" | "norepo" | "error";
  names: string[];
}

interface DiffPayload {
  error: boolean;
  binary: boolean;
}

interface PendingBranch {
  blockId: string;
  gen: number;
  root: string;
  payload: BranchPayload;
}

interface PendingDiff {
  blockId: string;
  gen: number;
  file: string;
  entry: number;
  payload: DiffPayload;
}

interface Target {
  serverId: string;
  rootPath: string;
  baseRef: string;
}

interface Pending {
  op: Op;
  blockId: string;
  force: boolean;
  serverId: string;
  rootPath: string;
  baseRef: string;
  root: string;
  file: string;
  mode: string;
  on: boolean;
}

interface State {
  targets: Record<string, Target>;
  panes: Record<string, PanePred>;
  summaryModes: Record<string, string>;
  branchModes: Record<string, string>;
  diffModes: Record<string, string>;
  holdBranches: boolean;
  holdDiffs: boolean;
  pendingBranches: PendingBranch[];
  pendingDiffs: PendingDiff[];
  counters: Counters;
  entrySeq: number;
  pending: Pending | null;
}

const gitpanel = host<BridgeProc, Act, Observed, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "gitpanel"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function baseAct(op: Op): Act {
  return {
    op,
    blockId: "",
    serverId: "",
    rootPath: "",
    baseRef: "",
    force: false,
    on: false,
    root: "",
    file: "",
    mode: "",
  };
}

function newPanePred(): PanePred {
  return {
    serverId: "local",
    rootPath: "",
    baseRef: "HEAD",
    gen: 0,
    hasLoaded: false,
    summaryLoading: false,
    summaryErr: "",
    summary: { root: "", branch: "", files: [] },
    selectedPath: "",
    diffs: {},
    branches: null,
    branchesRoot: "",
    branchesLoading: false,
  };
}

function summaryFiles(root: string): FileView[] {
  switch (root) {
    case "rootA":
      return [
        { path: "a.txt", status: "M" },
        { path: "b.txt", status: "A" },
        { path: "art.bin", status: "M" },
        { path: "u.txt", status: "U" },
      ];
    case "rootB":
      return [{ path: "c.txt", status: "D" }];
    default:
      return [{ path: "x.txt", status: "M" }];
  }
}

function summaryFor(root: string): SummaryPred {
  return { root, branch: `branch-${root}`, files: summaryFiles(root) };
}

function branchPayload(s: State, root: string): BranchPayload {
  switch (s.branchModes[root] ?? "ok") {
    case "norepo":
      return { kind: "norepo", names: [] };
    case "error":
      return { kind: "error", names: [] };
    default:
      if (root === "rootA") return { kind: "ok", names: ["main", "feat"] };
      if (root === "rootB") return { kind: "ok", names: ["dev"] };
      return { kind: "ok", names: ["main"] };
  }
}

function diffPayload(s: State, file: string): DiffPayload {
  const mode = s.diffModes[file];
  if (mode === "error") return { error: true, binary: false };
  if (mode === "binary") return { error: false, binary: true };
  if (mode === "ok") return { error: false, binary: false };
  return { error: false, binary: file.endsWith(".bin") };
}

function cleanPath(p: string): string {
  let s = p.trim();
  if (s === "") return ".";
  while (s.length > 1 && s.endsWith("/")) s = s.slice(0, -1);
  while (s.startsWith("./")) s = s.slice(2);
  return s === "" ? "." : s;
}

function applyDiff(s: State, p: PendingDiff): void {
  const gp = s.panes[p.blockId];
  if (gp === undefined || gp.gen !== p.gen) return;
  const cur = gp.diffs[p.file];
  if (cur === undefined || cur.entry !== p.entry) return;
  if (p.payload.error) {
    cur.loading = false;
    cur.errCache = true;
    s.counters.invalidates++;
    return;
  }
  cur.loading = false;
  cur.hasData = true;
  cur.binary = p.payload.binary;
  cur.dataFiles = 1;
  s.counters.invalidates++;
}

function ensureDiff(s: State, blockId: string, gp: PanePred, path: string): void {
  if (gp.rootPath === "" || path === "") return;
  const existing = gp.diffs[path];
  if (existing !== undefined && (existing.loading || existing.hasData || existing.binary || existing.errCache)) {
    return;
  }
  const entry = ++s.entrySeq;
  gp.diffs[path] = { entry, loading: true, hasData: false, binary: false, dataFiles: 0, errCache: false };
  s.counters.diffs++;
  const p: PendingDiff = { blockId, gen: gp.gen, file: path, entry, payload: diffPayload(s, path) };
  if (s.holdDiffs) s.pendingDiffs.push(p);
  else applyDiff(s, p);
}

function syncSelection(s: State, blockId: string, gp: PanePred): void {
  if (gp.summary.files.length === 0) {
    gp.selectedPath = "";
    return;
  }
  const current = gp.summary.files.find((f) => f.path === gp.selectedPath);
  if (current !== undefined) {
    ensureDiff(s, blockId, gp, current.path);
    return;
  }
  const first = gp.summary.files[0]!;
  gp.selectedPath = first.path;
  ensureDiff(s, blockId, gp, first.path);
}

function applyBranch(s: State, p: PendingBranch): void {
  const gp = s.panes[p.blockId];
  if (gp === undefined || gp.gen !== p.gen) return;
  gp.branchesLoading = false;
  if (p.payload.kind === "ok") {
    gp.branchesRoot = p.root;
    gp.branches = p.payload.names.slice();
  }
  s.counters.invalidates++;
}

function applyRefresh(s: State, blockId: string, force: boolean): void {
  const t = s.targets[blockId];
  if (t === undefined) return;
  const gp = s.panes[blockId] ?? (s.panes[blockId] = newPanePred());
  const sidTrim = t.serverId.trim();
  const normSID = sidTrim === "" ? "local" : sidTrim;
  const baseTrim = t.baseRef.trim();
  const base = baseTrim === "" ? "HEAD" : baseTrim;
  const rootChanged = gp.rootPath !== t.rootPath || gp.serverId !== normSID || gp.baseRef !== base;
  if (rootChanged) {
    gp.gen++;
    gp.serverId = normSID;
    gp.rootPath = t.rootPath;
    gp.baseRef = base;
    gp.diffs = {};
    gp.hasLoaded = false;
    gp.summaryErr = "";
    gp.branchesLoading = false;
    gp.branchesRoot = "";
    gp.branches = null;
  }
  if (gp.rootPath === "") {
    gp.summary = { root: "", branch: "", files: [] };
    gp.hasLoaded = true;
    gp.summaryLoading = false;
    return;
  }
  if (!force && gp.hasLoaded && !gp.summaryLoading) return;

  gp.summaryLoading = true;
  s.counters.summary++;
  const mode = s.summaryModes[gp.rootPath] ?? "ok";
  if (mode === "async") {
    gp.summary = summaryFor(gp.rootPath);
    // SummaryLoading stays true until a later refresh sees ok/error.
  } else {
    gp.summaryLoading = false;
    if (mode === "error") {
      gp.summaryErr = "summary failed";
    } else {
      gp.summaryErr = "";
      gp.hasLoaded = true;
      gp.summary = summaryFor(gp.rootPath);
      syncSelection(s, blockId, gp);
    }
  }
  if (gp.branchesRoot !== gp.rootPath && !gp.branchesLoading) {
    gp.branchesLoading = true;
    s.counters.branches++;
    const p: PendingBranch = { blockId, gen: gp.gen, root: gp.rootPath, payload: branchPayload(s, gp.rootPath) };
    if (s.holdBranches) s.pendingBranches.push(p);
    else applyBranch(s, p);
  }
}

function applyInvalidate(s: State, serverId: string, rootPath: string): void {
  const sidTrim = serverId.trim();
  const normSID = sidTrim === "" ? "local" : sidTrim;
  const clean = rootPath.trim();
  const matches = Object.keys(s.panes).filter((id) => {
    const gp = s.panes[id]!;
    return gp.serverId === normSID && (clean === "" || cleanPath(gp.rootPath) === cleanPath(clean));
  });
  for (const id of matches) {
    s.panes[id]!.diffs = {};
    applyRefresh(s, id, true);
  }
}

function paneViewSlice(gp: PanePred): PaneView {
  const diffs: DiffView[] = Object.keys(gp.diffs)
    .sort()
    .map((path) => {
      const d = gp.diffs[path]!;
      return { path, binary: d.binary, hasData: d.hasData, dataFiles: d.dataFiles };
    });
  return {
    blockId: "",
    serverId: gp.serverId,
    rootPath: gp.rootPath,
    baseRef: gp.baseRef,
    hasLoaded: gp.hasLoaded,
    summaryLoading: gp.summaryLoading,
    summaryErr: gp.summaryErr,
    summaryRoot: gp.summary.root,
    summaryBranch: gp.summary.branch,
    summaryFiles: gp.summary.files,
    selectedPath: gp.selectedPath,
    diffs,
    branches: gp.branches === null ? null : gp.branches.slice(),
  };
}

function checkPaneView(v: PaneView, gp: PanePred, label: string): void {
  expect(v.serverId, label).toEqual(gp.serverId);
  expect(v.rootPath, label).toEqual(gp.rootPath);
  expect(v.baseRef, label).toEqual(gp.baseRef);
  expect(v.hasLoaded, label).toEqual(gp.hasLoaded);
  expect(v.summaryLoading, label).toEqual(gp.summaryLoading);
  expect(v.summaryErr, label).toEqual(gp.summaryErr);
  expect(v.summaryRoot, label).toEqual(gp.summary.root);
  expect(v.summaryBranch, label).toEqual(gp.summary.branch);
  expect(JSON.stringify(v.summaryFiles ?? []), label).toEqual(JSON.stringify(gp.summary.files));
  expect(v.selectedPath, label).toEqual(gp.selectedPath);
  const want = paneViewSlice(gp);
  expect(JSON.stringify(v.diffs ?? []), label).toEqual(JSON.stringify(want.diffs));
  expect(JSON.stringify(v.branches ?? null), label).toEqual(JSON.stringify(want.branches));
}

function checkPanes(list: PaneView[] | undefined, s: State, label: string): void {
  const got = list ?? [];
  const want = Object.keys(s.panes).sort();
  expect(got.length, label).toEqual(want.length);
  for (const v of got) {
    const gp = s.panes[v.blockId];
    assert(gp !== undefined, label, `unexpected pane ${v.blockId}`);
    checkPaneView(v, gp!, label);
  }
  for (const id of want) {
    assert(got.some((v) => v.blockId === id), label, `pane ${id} missing from reply`);
  }
}

function checkCounters(rep: Reply, s: State, label: string): void {
  const c = rep.counters;
  assert(c !== undefined, label, "reply missing counters");
  expect(c!.summary, label).toEqual(s.counters.summary);
  expect(c!.branches, label).toEqual(s.counters.branches);
  expect(c!.diffs, label).toEqual(s.counters.diffs);
  expect(c!.invalidates, label).toEqual(s.counters.invalidates);
  expect(rep.pendingBranches ?? -1, label).toEqual(s.pendingBranches.length);
  expect(rep.pendingDiffs ?? -1, label).toEqual(s.pendingDiffs.length);
}

export default test<Act, State, { gitpanel: typeof gitpanel }>({
  id: "gitpanel",
  description: "Git changes pane refresh, async guards, and repo invalidation state machine",
  maxSteps: 40,
  hosts: { gitpanel },
  state: () => ({
    targets: {},
    panes: {},
    summaryModes: {},
    branchModes: {},
    diffModes: {},
    holdBranches: false,
    holdDiffs: false,
    pendingBranches: [],
    pendingDiffs: [],
    counters: { summary: 0, branches: 0, diffs: 0, invalidates: 0 },
    entrySeq: 0,
    pending: null,
  }),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    for (const blockId of ["b1", "b2"]) {
      out.push(choice({ ...baseAct("set_target"), blockId, serverId: "local", rootPath: "rootA" }, 2));
      out.push(choice({ ...baseAct("set_target"), blockId, serverId: "local", rootPath: "rootB", baseRef: "HEAD" }, 2));
      out.push(choice({ ...baseAct("set_target"), blockId, serverId: "local", rootPath: "rootA", baseRef: "dev" }, 1));
      out.push(choice({ ...baseAct("set_target"), blockId, serverId: "remote", rootPath: "rootA" }, 1));
      out.push(choice({ ...baseAct("set_target"), blockId, serverId: "", rootPath: "rootB" }, 1));
      out.push(choice({ ...baseAct("set_target"), blockId, serverId: "local", rootPath: "" }, 1));
      out.push(choice({ ...baseAct("clear_target"), blockId }, 1));
      out.push(choice({ ...baseAct("ensure_pane"), blockId }, 1));
      out.push(choice({ ...baseAct("destroy_pane"), blockId }, 1));
      out.push(choice({ ...baseAct("pane"), blockId }, 1));
      out.push(choice({ ...baseAct("refresh"), blockId, force: false }, 3));
      out.push(choice({ ...baseAct("refresh"), blockId, force: true }, 1));
    }
    out.push(choice({ ...baseAct("pane"), blockId: "ghost" }, 1));

    for (const root of ["rootA", "rootB"]) {
      for (const mode of ["ok", "async", "error"]) {
        out.push(choice({ ...baseAct("set_summary_mode"), root, mode }, 1));
      }
      for (const mode of ["ok", "norepo", "error"]) {
        out.push(choice({ ...baseAct("set_branch_mode"), root, mode }, 1));
      }
    }
    for (const file of ["a.txt", "u.txt", "art.bin", "c.txt"]) {
      for (const mode of ["ok", "binary", "error"]) {
        out.push(choice({ ...baseAct("set_diff_mode"), file, mode }, 1));
      }
    }
    out.push(choice({ ...baseAct("hold_branches"), on: true }, 1));
    out.push(choice({ ...baseAct("hold_branches"), on: false }, 1));
    out.push(choice({ ...baseAct("hold_diffs"), on: true }, 1));
    out.push(choice({ ...baseAct("hold_diffs"), on: false }, 1));
    out.push(choice({ ...baseAct("flush_branch") }, 2));
    out.push(choice({ ...baseAct("flush_diff") }, 2));

    // InvalidateRepo iterates a map, so only offer cases touching at most one
    // pane; that keeps fetch order (and flush order) predictable.
    for (const serverId of ["local", "remote", ""]) {
      for (const rootPath of ["", "rootA", "rootB"]) {
        const sidTrim = serverId.trim();
        const normSID = sidTrim === "" ? "local" : sidTrim;
        const clean = rootPath.trim();
        const matches = Object.keys(s.panes).filter((id) => {
          const gp = s.panes[id]!;
          return gp.serverId === normSID && (clean === "" || cleanPath(gp.rootPath) === cleanPath(clean));
        }).length;
        if (matches <= 1) {
          out.push(choice({ ...baseAct("invalidate_repo"), serverId, rootPath }, 1));
        }
      }
    }
    out.push(choice({ ...baseAct("snapshot") }, 1));
    return out;
  },
  act: (w, a) => {
    const p: Pending = {
      op: a.op,
      blockId: a.blockId,
      force: a.force,
      serverId: a.serverId,
      rootPath: a.rootPath,
      baseRef: a.baseRef,
      root: a.root,
      file: a.file,
      mode: a.mode,
      on: a.on,
    };
    w.state.pending = p;
    w.hosts.gitpanel.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const p = s.pending;
    s.pending = null;
    assert(p !== null, "reply-pending", "reply without a pending action");
    const rep = raw as Reply;

    switch (p!.op) {
      case "set_target":
        s.targets[p!.blockId] = { serverId: p!.serverId, rootPath: p!.rootPath, baseRef: p!.baseRef };
        break;
      case "clear_target":
        delete s.targets[p!.blockId];
        break;
      case "ensure_pane":
        if (s.panes[p!.blockId] === undefined) s.panes[p!.blockId] = newPanePred();
        break;
      case "destroy_pane":
        delete s.panes[p!.blockId];
        break;
      case "pane": {
        const gp = p!.blockId === "" ? undefined : s.panes[p!.blockId];
        expect(rep.found ?? false, "pane-found").toEqual(gp !== undefined);
        if (gp !== undefined) {
          assert(rep.pane !== undefined, "pane-view", "found pane missing from reply");
          checkPaneView(rep.pane!, gp, "pane-view");
        }
        break;
      }
      case "refresh":
        applyRefresh(s, p!.blockId, p!.force);
        break;
      case "invalidate_repo":
        applyInvalidate(s, p!.serverId, p!.rootPath);
        break;
      case "set_summary_mode":
        s.summaryModes[p!.root] = p!.mode;
        break;
      case "set_branch_mode":
        s.branchModes[p!.root] = p!.mode;
        break;
      case "set_diff_mode":
        s.diffModes[p!.file] = p!.mode;
        break;
      case "hold_branches":
        s.holdBranches = p!.on;
        break;
      case "hold_diffs":
        s.holdDiffs = p!.on;
        break;
      case "flush_branch": {
        const pend = s.pendingBranches.shift();
        expect(rep.flushed ?? false, "flush-branch").toEqual(pend !== undefined);
        if (pend !== undefined) applyBranch(s, pend);
        break;
      }
      case "flush_diff": {
        const pend = s.pendingDiffs.shift();
        expect(rep.flushed ?? false, "flush-diff").toEqual(pend !== undefined);
        if (pend !== undefined) applyDiff(s, pend);
        break;
      }
      case "snapshot":
        break;
    }

    checkPanes(rep.panes, s, `panes-${p!.op}`);
    checkCounters(rep, s, `counters-${p!.op}`);
  },
  check: (w) => {
    checkPanes(w.snapshots.gitpanel.panes, w.state, "observe-panes");
  },
});
