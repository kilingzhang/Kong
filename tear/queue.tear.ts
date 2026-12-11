// Model test for the agentsvc follow-up queue and client-turn dedup:
// EnqueueTurn, EnqueueTurnWithClientMessageID, RemoveQueuedTurn,
// MoveQueuedTurn, SteerQueuedTurn, ExistingClientTurn, and
// DrainNextQueuedTurn.
//
// It checks that queue order is exactly append/prepend/move/remove, that a
// repeated client_message_id returns the earlier outcome without adding a
// second queue entry, that draining or steering a queued turn upgrades its
// record to the turn id (so a later retry cannot queue a duplicate), that a
// failed lookup never invents a record, and that concurrent retries coalesce
// to one entry.
import { assert, choice, expect, g, generated, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const ttlMs = 24 * 60 * 60 * 1000;

type Op =
  | "enqueue"
  | "existing"
  | "remove"
  | "move"
  | "steer"
  | "drain"
  | "set_busy"
  | "advance"
  | "stress_concurrent";

interface Act {
  op: Op;
  key: string;
  prompt: string;
  priority: boolean;
  queueID: string;
  targetID: string;
  before: boolean;
  count: number;
  ms: number;
}

interface QItem {
  id: string;
  key: string;
  prompt: string;
  priority: boolean;
}

type Rec = { kind: "queue"; id: string; at: number } | { kind: "turn"; turnID: string; at: number };

type Mode = "replayTurn" | "replayQueue" | "append" | "prepend" | "dispatch";

interface Pending {
  kind: Op;
  key: string;
  mode: Mode;
  turnID: string;
  queueID: string;
  beforeIDs: string[];
  expectFound: boolean;
  // Steer predictions.
  steerID?: string;
  steerKey?: string;
  steerLive?: boolean;
  steerTurn?: string;
}

interface State {
  queue: QItem[];
  records: Record<string, Rec>;
  busy: boolean;
  activeTurn: string;
  clock: number;
  stressRuns: number;
  pending: Pending | null;
}

interface QSnapItem {
  id: string;
  prompt: string;
  clientMessageID: string;
  priority: boolean;
}

interface QReply {
  snapshot: {
    queue: QSnapItem[];
    status: string;
    activeTurn: string;
    busy: boolean;
  };
  error?: string;
  queuedID?: string;
  turnID?: string;
  dispatched?: boolean;
  found?: boolean;
  existingQueuedID?: string;
  existingTurnID?: string;
  removedID?: string;
  removed?: boolean;
  drainedID?: string;
  drainedKey?: string;
  drainedTurn?: string;
  steered?: boolean;
  steerLive?: boolean;
  steerKey?: string;
  steerQueueID?: string;
  steerTurnID?: string;
  steerExistingFound?: boolean;
  steerExistingTurnID?: string;
  steerExistingQueueID?: string;
  concurrent?: { queuedID?: string; turnID?: string; dispatched?: boolean; error?: string }[];
  stress?: { key: string; queueCount: number; distinctIDs: number; errors?: string[] }[];
}

const queue = host<BridgeProc, Act, unknown, QReply>({
  open: () =>
    BridgeProc.start(bridgeBin(), "queue", {
      KONG_TEAR_STATE: `${process.cwd()}/.bin/queue-state`,
    }),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot"),
  close: (app) => app.close(),
});

const keys = ["k1", "k2", "k3", "k1", " k1", "k2 ", ""];

function trimKey(key: string): string {
  return key.trim();
}

function idsOf(items: { id: string }[]): string[] {
  return items.map((item) => item.id);
}

function sameIDs(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((id, i) => id === b[i]);
}

// liveRecord is the record ExistingClientTurn would report now: expired
// records are gone, and a queued record whose item left the queue no longer
// resolves to anything.
function liveRecord(s: State, rawKey: string): Rec | undefined {
  const key = trimKey(rawKey);
  if (key === "") return undefined;
  const rec = s.records[key];
  if (rec === undefined) return undefined;
  if (s.clock - rec.at > ttlMs) return undefined;
  if (rec.kind === "queue" && !s.queue.some((item) => item.id === rec.id)) return undefined;
  return rec;
}

function modeFor(s: State, rawKey: string, priority: boolean): Mode {
  const rec = liveRecord(s, rawKey);
  if (rec?.kind === "turn") return "replayTurn";
  if (rec?.kind === "queue") return "replayQueue";
  return s.busy ? (priority ? "prepend" : "append") : "dispatch";
}

function movedIDs(ids: string[], fromID: string, targetID: string, before: boolean): string[] {
  const from = ids.indexOf(fromID);
  const to = ids.indexOf(targetID);
  if (from < 0 || to < 0 || from === to) return ids.slice();
  let at = before ? to : to + 1;
  if (from < at) at--;
  if (from === at) return ids.slice();
  const next = ids.slice();
  const [item] = next.splice(from, 1);
  next.splice(at, 0, item!);
  return next;
}

function commitQueue(s: State, r: QReply): void {
  s.queue = r.snapshot.queue.map((item) => ({
    id: item.id,
    key: trimKey(item.clientMessageID),
    prompt: item.prompt,
    priority: item.priority,
  }));
  s.busy = r.snapshot.busy;
  s.activeTurn = r.snapshot.activeTurn ?? "";
}

function noteRecord(s: State, key: string, rec: Rec | undefined): void {
  if (key === "" || rec === undefined) return;
  s.records[key] = rec;
}

function checkEnqueueResult(st: State, r: QReply, gotIDs: string[], before: string[], p: Pending): void {
  if (p.mode === "replayTurn") {
    expect(r.turnID ?? "", "dedup-replay-turn").toEqual(p.turnID);
    expect(!!r.dispatched, "dedup-replay-turn").toEqual(true);
    expect(r.queuedID ?? "", "dedup-replay-turn").toEqual("");
    assert(sameIDs(gotIDs, before), "queue-order", "turn replay changed the queue");
  } else if (p.mode === "replayQueue") {
    expect(r.queuedID ?? "", "dedup-replay-queue").toEqual(p.queueID);
    expect(r.turnID ?? "", "dedup-replay-queue").toEqual("");
    expect(!!r.dispatched, "dedup-replay-queue").toEqual(false);
    assert(sameIDs(gotIDs, before), "queue-order", "queue replay changed the queue");
  } else if (p.mode === "dispatch") {
    assert((r.turnID ?? "") !== "", "dispatch-turn", "idle enqueue did not start a turn");
    expect(r.queuedID ?? "", "dispatch-turn").toEqual("");
    expect(!!r.dispatched, "dispatch-turn").toEqual(true);
    assert(sameIDs(gotIDs, before), "dispatch-no-queue", "dispatching changed the queue");
    expect(r.snapshot.activeTurn, "dispatch-active").toEqual(r.turnID ?? "");
    noteRecord(st, p.key, { kind: "turn", turnID: r.turnID!, at: st.clock });
  } else {
    const newID = r.queuedID ?? "";
    assert(newID !== "", "queue-new-id", "enqueue did not queue");
    expect(r.turnID ?? "", "queue-new-id").toEqual("");
    expect(!!r.dispatched, "queue-new-id").toEqual(false);
    assert(!before.includes(newID), "queue-new-id", `enqueue reused id ${newID}`);
    const expected = p.mode === "prepend" ? [newID, ...before] : [...before, newID];
    assert(sameIDs(gotIDs, expected), "queue-order", `enqueue queue = ${gotIDs.join(",")}, want ${expected.join(",")}`);
    const item = r.snapshot.queue.find((q) => q.id === newID);
    assert(item !== undefined, "queue-new-id", "queued id is not in the snapshot");
    expect(item!.clientMessageID, "queue-key").toEqual(p.key);
    noteRecord(st, p.key, { kind: "queue", id: newID, at: st.clock });
  }
  commitQueue(st, r);
}

export default test<Act, State, { queue: typeof queue }>({
  id: "queue-dedup",
  maxSteps: 16,
  hosts: { queue },
  state: () => ({ queue: [], records: {}, busy: true, activeTurn: "", clock: 0, stressRuns: 0, pending: null }),
  choices(w): Choice<Act>[] {
    const st = w.state;
    const queueIDs = st.queue.map((item) => item.id);
    const pickFrom = queueIDs.length > 0 ? [...queueIDs, "missing-id"] : ["missing-id"];
    const commonG = {
      prompt: g.constant(""),
      priority: g.constant(false),
      queueID: g.constant(""),
      targetID: g.constant(""),
      before: g.constant(true),
      count: g.constant(2),
      ms: g.constant(0),
    };
    const commonA = { prompt: "", priority: false, queueID: "", targetID: "", before: true, count: 2, ms: 0 };
    const out: Choice<Act>[] = [
      generated<Act>(
        "enqueue",
        g.object({
          ...commonG,
          op: g.constant("enqueue"),
          key: g.element(keys),
          prompt: g.string({ charset: "alphanumeric", minLen: 1, maxLen: 6 }),
        }),
        5,
      ),
      generated<Act>(
        "enqueue-priority",
        g.object({
          ...commonG,
          op: g.constant("enqueue"),
          key: g.element(keys),
          prompt: g.string({ charset: "alphanumeric", minLen: 1, maxLen: 6 }),
          priority: g.constant(true),
        }),
        1,
      ),
      generated<Act>("existing", g.object({ ...commonG, op: g.constant("existing"), key: g.element(keys) }), 3),
      generated<Act>("steer", g.object({ ...commonG, op: g.constant("steer"), key: g.element(keys) }), 2),
      generated<Act>(
        "remove",
        g.object({ ...commonG, op: g.constant("remove"), queueID: g.element(pickFrom) }),
        2,
      ),
      generated<Act>(
        "move",
        g.object({
          ...commonG,
          op: g.constant("move"),
          queueID: g.element(pickFrom),
          targetID: g.element(pickFrom),
          before: g.bool(),
        }),
        2,
      ),
      generated<Act>("drain", g.object({ ...commonG, op: g.constant("drain") }), 2),
      choice<Act>({ ...commonA, op: "advance", ms: 25 * 60 * 60 * 1000 }, 1),
    ];
    if (st.busy && st.stressRuns < 2) {
      out.push(
        generated<Act>(
          "stress",
          g.object({ ...commonG, op: g.constant("stress_concurrent"), count: g.int(8, 16) }),
          1,
        ),
      );
    }
    const queuedKeys = [...new Set(st.queue.map((item) => item.key))];
    if (queuedKeys.length > 0) {
      out.push(
        generated<Act>(
          "steer-queued",
          g.object({ ...commonG, op: g.constant("steer"), key: g.element(queuedKeys) }),
          4,
        ),
      );
    }
    if (!st.busy) out.push(choice<Act>({ ...commonA, op: "set_busy" }, 1));
    return out;
  },
  act(w, a) {
    const st = w.state;
    switch (a.op) {
      case "enqueue": {
        const rec = liveRecord(st, a.key);
        st.pending = {
          kind: "enqueue",
          key: trimKey(a.key),
          mode: modeFor(st, a.key, a.priority),
          turnID: rec?.kind === "turn" ? rec.turnID : "",
          queueID: rec?.kind === "queue" ? rec.id : "",
          beforeIDs: idsOf(st.queue),
          expectFound: false,
        };
        w.hosts.queue.send(a);
        return;
      }
      case "existing": {
        const rec = liveRecord(st, a.key);
        st.pending = {
          kind: "existing",
          key: trimKey(a.key),
          mode: "append",
          turnID: rec?.kind === "turn" ? rec.turnID : "",
          queueID: rec?.kind === "queue" ? rec.id : "",
          beforeIDs: idsOf(st.queue),
          expectFound: rec !== undefined,
        };
        w.hosts.queue.send(a);
        return;
      }
      case "steer": {
        const key = trimKey(a.key);
        const target = st.queue.find((item) => item.key === key);
        st.pending = {
          kind: "steer",
          key,
          mode: "append",
          turnID: "",
          queueID: "",
          beforeIDs: idsOf(st.queue),
          expectFound: false,
          steerID: target?.id ?? "",
          steerKey: key,
          steerLive: st.activeTurn !== "",
          steerTurn: st.activeTurn,
        };
        // Steer the concrete queue entry, like the queue UI does; the key is
        // only used here to choose which entry the user clicked.
        w.hosts.queue.send({ ...a, op: "steer", queueID: target?.id ?? "" });
        return;
      }
      case "remove":
      case "move":
      case "drain":
      case "set_busy":
      case "advance":
      case "stress_concurrent": {
        st.pending = {
          kind: a.op,
          key: "",
          mode: "append",
          turnID: "",
          queueID: "",
          beforeIDs: idsOf(st.queue),
          expectFound: false,
        };
        w.hosts.queue.send(a);
        return;
      }
    }
  },
  reply(w, sent, raw) {
    const a = sent.action as Act;
    const r = raw as QReply;
    const st = w.state;
    const p = st.pending;
    if (p === null) return;
    assert(r !== undefined && r.snapshot !== undefined, "reply-shape", `${p.kind} reply has no snapshot`);
    if (r.error && p.kind !== "steer") {
      assert(false, "op-error", `${p.kind}: ${r.error}`);
    }
    const gotIDs = idsOf(r.snapshot.queue);
    const before = p.beforeIDs;

    switch (p.kind) {
      case "enqueue": {
        checkEnqueueResult(st, r, gotIDs, before, p);
        st.pending = null;
        return;
      }
      case "existing": {
        if (p.expectFound) {
          expect(!!r.found, "existing-found").toEqual(true);
          if (p.turnID !== "") {
            expect(r.existingTurnID ?? "", "existing-turn-id").toEqual(p.turnID);
          } else {
            expect(r.existingQueuedID ?? "", "existing-queue-id").toEqual(p.queueID);
            expect(r.existingTurnID ?? "", "existing-queue-id").toEqual("");
          }
        } else {
          expect(!!r.found, "existing-missing").toEqual(false);
        }
        assert(sameIDs(gotIDs, before), "queue-order", "ExistingClientTurn changed the queue");
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "steer": {
        const steerID = p.steerID ?? "";
        if (steerID === "") {
          expect(r.error ?? "", "steer-missing").toEqual("queued message not found");
          expect(!!r.steered, "steer-missing").toEqual(false);
          expect(r.steerTurnID ?? "", "steer-missing").toEqual("");
          assert(sameIDs(gotIDs, before), "steer-missing", "a failed steer changed the queue");
          commitQueue(st, r);
          st.pending = null;
          return;
        }
        assert(!r.error, "steer-error", `steer ${steerID}: ${r.error}`);
        expect(r.steerQueueID ?? "", "steer-id").toEqual(steerID);
        expect(!!r.steered, "steer-id").toEqual(true);
        const steerTurn = r.steerTurnID ?? "";
        assert(steerTurn !== "", "steer-turn", "steer did not start or join a turn");
        const expected = before.filter((id) => id !== steerID);
        assert(sameIDs(gotIDs, expected), "steer-order", `steer queue = ${gotIDs.join(",")}, want ${expected.join(",")}`);
        expect(!!r.steerLive, "steer-mode").toEqual(p.steerLive ?? false);
        if (p.steerLive) {
          // A live steer merges into the turn that is already running.
          expect(steerTurn, "steer-live").toEqual(p.steerTurn ?? "");
        }
        if ((p.steerKey ?? "") !== "") {
          // The message was delivered, so its client_message_id must resolve
          // to the turn it landed in; otherwise a weak-network retry queues
          // and delivers the same message a second time.
          expect(!!r.steerExistingFound, "steer-dedup").toEqual(true);
          expect(r.steerExistingTurnID ?? "", "steer-dedup").toEqual(steerTurn);
          expect(r.steerExistingQueueID ?? "", "steer-dedup").toEqual("");
          // The record follows the delivered message into its turn, whether
          // that turn was already running or was started by the fallback.
          noteRecord(st, p.steerKey ?? "", { kind: "turn", turnID: steerTurn, at: st.clock });
        }
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "remove": {
        const removing = a.queueID;
        const exists = before.includes(removing);
        expect(!!r.removed, "remove-flag").toEqual(exists);
        expect(r.removedID ?? "", "remove-id").toEqual(exists ? removing : "");
        const expected = exists ? before.filter((id) => id !== removing) : before.slice();
        assert(sameIDs(gotIDs, expected), "remove-order", `remove queue = ${gotIDs.join(",")}, want ${expected.join(",")}`);
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "move": {
        const expected = movedIDs(before, a.queueID, a.targetID, a.before);
        assert(sameIDs(gotIDs, expected), "move-order", `move(${a.queueID} ${a.before ? "before" : "after"} ${a.targetID}) = ${gotIDs.join(",")}, want ${expected.join(",")}`);
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "drain": {
        if (before.length === 0) {
          expect(r.drainedID ?? "", "drain-empty").toEqual("");
          expect(r.snapshot.busy, "drain-idle").toEqual(false);
          assert(sameIDs(gotIDs, before), "drain-order", "draining an empty queue changed it");
        } else {
          // Making the session idle and clearing runtime state must let the
          // drain pop the head; restoring it would never make progress.
          assert((r.drainedID ?? "") !== "", "drain-progress", `drain left ${before.length} items queued`);
          const expected = before.filter((id) => id !== r.drainedID);
          assert(sameIDs(gotIDs, expected), "drain-order", `drain queue = ${gotIDs.join(",")}, want ${expected.join(",")}`);
          assert(r.snapshot.busy, "drain-active", "drained turn did not start");
          assert((r.snapshot.activeTurn ?? "") !== "", "drain-active", "drained turn has no active turn id");
          if ((r.drainedKey ?? "") !== "") {
            expect(r.snapshot.activeTurn, "drain-active").toEqual(r.drainedTurn ?? "");
            // The dedup record must follow the queued item into the turn, or a
            // weak-network retry after dispatch queues the same message again.
            assert(
              (r.drainedTurn ?? "") !== "",
              "dedup-after-drain",
              `queued ${r.drainedKey} drained but ExistingClientTurn no longer reports a turn`,
            );
            noteRecord(st, trimKey(r.drainedKey!), { kind: "turn", turnID: r.drainedTurn!, at: st.clock });
          }
        }
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "set_busy": {
        expect(r.snapshot.busy, "busy-flag").toEqual(true);
        assert(sameIDs(gotIDs, before), "queue-order", "marking busy changed the queue");
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "advance": {
        st.clock += a.ms;
        assert(sameIDs(gotIDs, before), "queue-order", "advancing the clock changed the queue");
        commitQueue(st, r);
        st.pending = null;
        return;
      }
      case "stress_concurrent": {
        const rounds = r.stress ?? [];
        expect(rounds.length, "stress-rounds").toEqual(a.count);
        for (const round of rounds) {
          assert((round.errors ?? []).length === 0, "stress-error", `${round.key}: ${(round.errors ?? []).join("; ")}`);
          // Replay-record reads and flight registration share turnRT.runtimeMu,
          // so retries that overlap a leader's completion must coalesce.
          expect(round.queueCount, "stress-single-entry").toEqual(1);
          expect(round.distinctIDs, "stress-single-entry").toEqual(1);
        }
        assert(sameIDs(gotIDs, before), "stress-queue-restored", "stress concurrent enqueues leaked queue items");
        st.stressRuns++;
        commitQueue(st, r);
        st.pending = null;
        return;
      }
    }
  },
  check(w) {
    const snap = w.snapshots.queue;
    const ids = snap.snapshot.queue.map((item) => item.id);
    assert(new Set(ids).size === ids.length, "queue-ids-unique", `duplicate queue ids in ${ids.join(",")}`);
    assert(sameIDs(ids, idsOf(w.state.queue)), "queue-matches-state", "quiet queue does not match model");
    expect(snap.snapshot.activeTurn ?? "", "active-turn-matches-state").toEqual(w.state.activeTurn);
  },
});
