// Model test for internal/agentsvc/worktree.Manager: isolated lease
// acquisition against a real throwaway git repository, duplicate branch
// rejection, dirty-worktree release protection, force release, branch record
// updates, batched status sampling, orphan reclamation rules (session and
// creation leases are never reclaimed; dirty worktrees are preserved), and
// manager reload from the persisted lease store.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const DIRTY_FILE = "tear-dirty.txt";

type Op =
  | "acquire"
  | "release"
  | "touch_dirty"
  | "update_branch"
  | "reclaim"
  | "sample"
  | "restart"
  | "get"
  | "list"
  | "snapshot";

interface Act {
  op: Op;
  projectId: string;
  memberName: string;
  origin: string;
  branch: string;
  useBranchHashPath: boolean;
  noRoot: boolean;
  leaseId: string;
  force: boolean;
  activeIds: string[];
  newBranch: string;
}

interface LeaseView {
  id: string;
  projectId: string;
  sessionId?: string;
  memberName?: string;
  origin?: string;
  path: string;
  branch: string;
  baseRef?: string;
  baseSha?: string;
  createdAt: number;
}

interface StatusView {
  leaseId: string;
  path: string;
  branch: string;
  headSha?: string;
  dirty: boolean;
  touchedFiles?: string[];
}

interface Reply {
  lease?: LeaseView;
  leases: LeaseView[];
  reclaimed?: string[];
  statuses?: StatusView[];
  exists?: boolean;
  touched?: boolean;
  error?: string;
}

interface Lease {
  projectId: string;
  branch: string;
  gitBranch: string;
  origin: string;
  path: string;
  dirty: boolean;
  createdAt: number;
}

interface Pending {
  op: Op;
  expectOK: boolean;
  projectId: string;
  leaseId: string;
  force: boolean;
  exists: boolean;
  dirty: boolean;
  newBranch: string;
  removed: string[];
  activeIds: string[];
}

interface State {
  leases: Record<string, Lease>;
  pending: Pending | null;
}

const worktree = host<BridgeProc, Act, Reply, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "worktree"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function actOf(op: Op): Act {
  return {
    op,
    projectId: "",
    memberName: "",
    origin: "",
    branch: "",
    useBranchHashPath: false,
    noRoot: false,
    leaseId: "",
    force: false,
    activeIds: [],
    newBranch: "",
  };
}

function acquire(projectId: string, origin: string, branch: string, hashPath: boolean, noRoot = false): Act {
  return {
    ...actOf("acquire"),
    projectId,
    memberName: origin === "worker" ? "alpha" : "beta",
    origin,
    branch,
    useBranchHashPath: hashPath,
    noRoot,
  };
}

function leaseIDs(s: State): string[] {
  return Object.keys(s.leases);
}

function sameSet(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  const sa = a.slice().sort();
  const sb = b.slice().sort();
  return sa.every((v, i) => v === sb[i]);
}

function isSortedLeases(leases: LeaseView[]): boolean {
  for (let i = 1; i < leases.length; i++) {
    const a = leases[i - 1]!;
    const b = leases[i]!;
    if (a.createdAt > b.createdAt) return false;
    if (a.createdAt === b.createdAt && !(a.id < b.id)) return false;
  }
  return true;
}

function checkLeaseList(rep: Reply, s: State, label: string): void {
  const got = rep.leases ?? [];
  assert(isSortedLeases(got), label, "lease list is not sorted by (createdAt, id)");
  assert(sameSet(got.map((l) => l.id), leaseIDs(s)), label, "lease ids diverged from the model");
  const byID = new Map(got.map((l) => [l.id, l]));
  for (const id of leaseIDs(s)) {
    const want = s.leases[id]!;
    const view = byID.get(id);
    assert(view !== undefined, label, `missing lease ${id}`);
    expect(view!.projectId, label).toEqual(want.projectId);
    expect(view!.branch, label).toEqual(want.branch);
    expect(view!.path, label).toEqual(want.path);
    expect(view!.origin ?? "", label).toEqual(want.origin);
  }
}

function predictReclaim(s: State, activeIds: string[]): string[] {
  const active = new Set(activeIds.map((id) => id.trim()));
  const removed: string[] = [];
  for (const id of leaseIDs(s)) {
    const l = s.leases[id]!;
    const protectedOrigin = l.origin === "session" || l.origin === "creation";
    if (!protectedOrigin && !active.has(id) && !l.dirty) removed.push(id);
  }
  return removed;
}

export default test<Act, State, { worktree: typeof worktree }>({
  id: "worktree",
  description: "Worktree lease lifecycle, dirtiness, status sampling, and orphan reclamation",
  maxSteps: 24,
  hosts: { worktree },
  state: () => ({ leases: {}, pending: null }),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    out.push(choice(acquire("proj-a", "worker", "", false)));
    out.push(choice(acquire("proj-a", "worker", "shared", false), 1));
    out.push(choice(acquire("proj-b", "session", "shared", false), 1));
    out.push(choice(acquire("proj-b", "creation", "topic", true), 1));
    out.push(choice(acquire("proj-a", "worker", "topic", true), 1));
    out.push(choice(acquire("proj-a", "worker", "", false, true), 1)); // missing project root
    out.push(choice(acquire("bad/id", "worker", "", false), 1)); // invalid project id
    const liveBranch = Object.values(s.leases).find((l) => l.gitBranch !== "")?.gitBranch;
    if (liveBranch !== undefined) {
      out.push(choice(acquire("proj-a", "worker", liveBranch, false), 1)); // already checked out
    }
    for (const id of leaseIDs(s)) {
      const base = { ...actOf("release"), leaseId: id };
      out.push(choice({ ...base, force: false }));
      out.push(choice({ ...base, force: true }, 1));
      out.push(choice({ ...actOf("touch_dirty"), leaseId: id }, 1));
      out.push(choice({ ...actOf("update_branch"), leaseId: id, newBranch: "renamed" }, 1));
      out.push(choice({ ...actOf("update_branch"), leaseId: id, newBranch: "other" }, 1));
      out.push(choice({ ...actOf("get"), leaseId: id }, 1));
    }
    out.push(choice({ ...actOf("get"), leaseId: "ghost" }, 1));
    out.push(choice({ ...actOf("release"), leaseId: "ghost" }, 1));
    const ids = leaseIDs(s);
    out.push(choice({ ...actOf("reclaim"), activeIds: [] }, 1));
    if (ids.length > 0) {
      out.push(choice({ ...actOf("reclaim"), activeIds: [ids[0]!] }, 1));
      out.push(choice({ ...actOf("reclaim"), activeIds: ids.slice() }, 1));
    }
    out.push(choice({ ...actOf("sample"), projectId: "proj-a" }, 1));
    out.push(choice({ ...actOf("sample"), projectId: "proj-b" }, 1));
    out.push(choice({ ...actOf("list"), projectId: "proj-a" }, 1));
    out.push(choice({ ...actOf("restart") }, 1));
    out.push(choice({ ...actOf("snapshot") }, 1));
    return out;
  },
  act: (w, a) => {
    const s = w.state;
    const leaseId = a.leaseId.trim();
    const lease = s.leases[leaseId];
    const pending: Pending = {
      op: a.op,
      expectOK: true,
      projectId: a.projectId.trim(),
      leaseId,
      force: a.force,
      exists: lease !== undefined,
      dirty: lease?.dirty ?? false,
      newBranch: a.newBranch.trim(),
      removed: [],
      activeIds: a.activeIds.slice(),
    };
    switch (a.op) {
      case "acquire": {
        const projectId = a.projectId.trim();
        const branch = a.branch.trim();
        const invalidProject = projectId === "" || projectId.includes("/") || projectId.includes("..");
        const branchLive = branch !== "" && Object.values(s.leases).some((l) => l.gitBranch === branch);
        pending.expectOK = !invalidProject && !a.noRoot && !branchLive;
        break;
      }
      case "release":
        pending.expectOK = pending.exists && (!pending.dirty || a.force);
        break;
      case "touch_dirty":
        pending.expectOK = pending.exists;
        break;
      case "reclaim":
        pending.removed = predictReclaim(s, a.activeIds);
        break;
    }
    s.pending = pending;
    w.hosts.worktree.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const p = s.pending;
    s.pending = null;
    assert(p !== null, "reply-pending", "reply without a pending action");
    const rep = raw as Reply;

    switch (p!.op) {
      case "acquire": {
        if (!p!.expectOK) {
          assert((rep.error ?? "") !== "", "acquire-refused", "acquire that must fail succeeded");
          checkLeaseList(rep, s, "acquire-refused");
          break;
        }
        expect(rep.error ?? "", "acquire-ok").toEqual("");
        assert(rep.lease !== undefined, "acquire-ok", "successful acquire returned no lease");
        const view = rep.lease!;
        assert(view.id !== "", "acquire-id", "lease has an empty id");
        assert(s.leases[view.id] === undefined, "acquire-id", "lease id already live");
        expect(view.projectId, "acquire-project").toEqual(p!.projectId);
        assert(view.path.includes("worktrees"), "acquire-path", `lease path ${view.path} is outside a worktrees tree`);
        assert(view.branch !== "", "acquire-branch", "lease has an empty branch");
        assert(!Object.values(s.leases).some((l) => l.gitBranch === view.branch), "acquire-branch", "branch reused by a live lease");
        expect(view.createdAt > 0, "acquire-created").toEqual(true);
        s.leases[view.id] = {
          projectId: view.projectId,
          branch: view.branch,
          gitBranch: view.branch,
          origin: view.origin ?? "",
          path: view.path,
          dirty: false,
          createdAt: view.createdAt,
        };
        break;
      }
      case "release": {
        if (!p!.exists) {
          assert((rep.error ?? "") !== "", "release-missing", "releasing an unknown lease was not refused");
          break;
        }
        if (p!.dirty && !p!.force) {
          assert((rep.error ?? "") !== "", "release-dirty", "dirty worktree release was not refused");
          checkLeaseList(rep, s, "release-dirty");
          break;
        }
        expect(rep.error ?? "", "release-ok").toEqual("");
        delete s.leases[p!.leaseId];
        break;
      }
      case "touch_dirty": {
        if (!p!.exists) {
          assert((rep.error ?? "") !== "", "touch-missing", "dirtying an unknown lease was not refused");
          break;
        }
        expect(rep.error ?? "", "touch-ok").toEqual("");
        s.leases[p!.leaseId]!.dirty = true;
        break;
      }
      case "update_branch": {
        expect(rep.error ?? "", "update-branch").toEqual("");
        expect(rep.exists ?? false, "update-branch").toEqual(p!.exists);
        if (p!.exists) {
          const lease = s.leases[p!.leaseId]!;
          if (p!.newBranch !== "" && p!.newBranch !== lease.branch) {
            lease.branch = p!.newBranch;
          }
          assert(rep.lease !== undefined, "update-branch", "updated lease missing from reply");
          expect(rep.lease!.branch, "update-branch").toEqual(lease.branch);
          expect(rep.lease!.path, "update-branch").toEqual(lease.path);
        }
        break;
      }
      case "reclaim": {
        expect(rep.error ?? "", "reclaim").toEqual("");
        const got = (rep.reclaimed ?? []).slice().sort();
        const want = p!.removed.slice().sort();
        assert(sameSet(got, want), "reclaim-set", `reclaimed ${JSON.stringify(got)}, expected ${JSON.stringify(want)}`);
        for (const id of p!.removed) delete s.leases[id];
        break;
      }
      case "sample": {
        expect(rep.error ?? "", "sample").toEqual("");
        const statuses = rep.statuses ?? [];
        const projectLeases = Object.entries(s.leases).filter(([, l]) => l.projectId === p!.projectId);
        expect(statuses.length, "sample-count").toEqual(projectLeases.length);
        const byID = new Map(statuses.map((st) => [st.leaseId, st]));
        for (const [id, lease] of projectLeases) {
          const st = byID.get(id);
          assert(st !== undefined, "sample-lease", `missing status for ${id}`);
          expect(st!.path, "sample-path").toEqual(lease.path);
          expect(st!.branch, "sample-branch").toEqual(lease.gitBranch);
          expect(st!.dirty, "sample-dirty").toEqual(lease.dirty);
          assert((st!.headSha ?? "") !== "", "sample-head", `status for ${id} has no head sha`);
          const touched = st!.touchedFiles ?? [];
          if (lease.dirty) {
            assert(touched.some((f) => f.includes(DIRTY_FILE)), "sample-touched", `status for ${id} does not list ${DIRTY_FILE}`);
          }
        }
        break;
      }
      case "get": {
        expect(rep.exists ?? false, "get-exists").toEqual(p!.exists);
        if (p!.exists) {
          assert(rep.lease !== undefined, "get-exists", "existing lease missing from reply");
          expect(rep.lease!.id, "get-id").toEqual(p!.leaseId);
          expect(rep.lease!.path, "get-path").toEqual(s.leases[p!.leaseId]!.path);
          expect(rep.lease!.branch, "get-branch").toEqual(s.leases[p!.leaseId]!.branch);
        }
        break;
      }
      case "restart":
      case "snapshot":
        break;
      case "list": {
        assert(isSortedLeases(rep.leases ?? []), "list-sorted", "project lease list is not sorted");
        const want = Object.entries(s.leases)
          .filter(([, l]) => l.projectId === p!.projectId)
          .map(([id]) => id)
          .sort();
        assert(sameSet((rep.leases ?? []).map((l) => l.id), want), "list-set", "project lease list diverged");
        for (const view of rep.leases ?? []) {
          expect(view.projectId, "list-project").toEqual(p!.projectId);
        }
        return;
      }
    }
    checkLeaseList(rep, s, `after-${p!.op}`);
  },
  check: (w) => {
    checkLeaseList(w.snapshots.worktree, w.state, "observe");
    const seen = new Set<string>();
    for (const l of Object.values(w.state.leases)) {
      assert(!seen.has(l.gitBranch), "unique-branch", `two leases share branch ${l.gitBranch}`);
      seen.add(l.gitBranch);
    }
  },
});
