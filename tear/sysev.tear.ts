// Model test for the agentsvc system event queue and unified drain.
//
// System notifications (session_send from another session) are queued apart
// from human follow-ups, priority inserts go to the head of their own channel,
// and DrainNextQueuedTurn picks one channel at a time: a priority system event
// beats everything, a priority user turn beats a normal system event, and a
// normal system event is drained before a normal user turn. System events
// drain as one batch, capped at 20 events and 128 KiB of joined prompts; a
// failed dispatch must put the batch back without losing anything.
//
// The model tracks both queues, predicts which channel the next drain serves
// and the exact prompt the service must send, and checks that no event is
// dropped, duplicated, or reordered.
import { assert, expect, g, generated, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const MAX_BATCH_EVENTS = 20;
const MAX_BATCH_BYTES = 128 * 1024;
const CALLER_TITLE = "Coordinator";

type Op = "send_sys" | "send_user" | "drain" | "pause" | "snapshot";
type SizeClass = "tiny" | "medium" | "boundary" | "huge";

interface Act {
  op: Op;
  sizeClass: SizeClass;
  priority: boolean;
  count: number;
  fail: boolean;
  interleave: boolean;
  interleaveUser: boolean;
}

interface SysRec {
  body: string;
  priority: boolean;
}

interface UserRec {
  prompt: string;
  priority: boolean;
}

interface Pending {
  kind: Op | "drain-fail";
  busyBefore: boolean;
  expectedDispatched: boolean;
  expectedStarted: boolean;
  expectedPrompt: string;
  // After a failed dispatch, the order the priority contract requires. Only
  // set for the interleaved-priority probe.
  desired?: string[];
  channel?: "" | "sys" | "user";
}

interface State {
  sys: SysRec[];
  user: UserRec[];
  status: string;
  active: string;
  callerID: string;
  nextSys: number;
  nextUser: number;
  pending: Pending | null;
}

interface Snap {
  sys?: { id: string; kind: string; title: string; source: string; body: string }[];
  user?: { id: string; prompt: string; priority: boolean }[];
  status: string;
  activeTurn: string;
  busy: boolean;
  callerID: string;
  callerTitle: string;
}

interface Reply {
  snapshot: Snap;
  error?: string;
  dispatched?: boolean;
  turnID?: string;
  queueLen?: number;
  started?: boolean;
  startedTurn?: string;
  startedPrompt?: string;
}

interface Observed {
  snapshot: Snap;
}

const sysev = host<BridgeProc, Act, Observed, Reply>({
  open: () =>
    BridgeProc.start(bridgeBin(), "sysev", {
      KONG_TEAR_STATE: `${process.cwd()}/.bin/sysev-state`,
    }),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot"),
  close: (app) => app.close(),
});

function envelope(body: string, callerID: string, title: string): string {
  return (
    "<kong_system_event>\n" +
    "kind: session_message\n" +
    "status: completed\n" +
    `title: ${title}\n` +
    `source_session_id: ${callerID}\n` +
    `detail: ${title}\n` +
    "\n" +
    `${body}\n` +
    "</kong_system_event>"
  );
}

// batchCount mirrors the documented cap, not the implementation internals: at
// most 20 envelopes and at most 128 KiB of joined prompts.
function batchCount(sys: SysRec[], callerID: string, title: string): number {
  if (sys.length === 0) return 0;
  let count = 1;
  let total = envelope(sys[0]!.body, callerID, title).length;
  while (count < sys.length && count < MAX_BATCH_EVENTS) {
    const next = 2 + envelope(sys[count]!.body, callerID, title).length;
    if (total + next > MAX_BATCH_BYTES) break;
    total += next;
    count++;
  }
  return count;
}

function busyNow(st: State): boolean {
  return st.status === "running" || st.active !== "" || st.sys.length > 0 || st.user.length > 0;
}

function targetSize(sizeClass: SizeClass): number {
  switch (sizeClass) {
    case "tiny":
      return 8;
    case "medium":
      return 2500;
    case "boundary":
      return 59500;
    case "huge":
      return 95000;
  }
}

// paddedBody produces a unique ASCII body of the requested byte length. The
// base tag is short, so the body differs between events even when sizes match.
function paddedBody(base: string, sizeClass: SizeClass): string {
  const size = targetSize(sizeClass);
  if (base.length >= size) return base.slice(0, size);
  return base + "x".repeat(size - base.length);
}

export default test<Act, State, { sysev: typeof sysev }>({
  id: "system-event-queue",
  maxSteps: 20,
  hosts: { sysev },
  state: () => ({
    sys: [],
    user: [],
    status: "running",
    active: "",
    callerID: "",
    nextSys: 0,
    nextUser: 0,
    pending: null,
  }),
  choices(w): Choice<Act>[] {
    const st = w.state;
    const common = {
      priority: g.constant(false),
      count: g.constant(1),
      sizeClass: g.constant("tiny" as SizeClass),
      fail: g.constant(false),
      interleave: g.constant(false),
      interleaveUser: g.constant(false),
    };
    const out: Choice<Act>[] = [
      generated<Act>(
        "send-sys-tiny",
        g.object({ ...common, op: g.constant("send_sys"), priority: g.bool(), sizeClass: g.constant("tiny" as SizeClass) }),
        4,
      ),
      generated<Act>(
        "send-sys-medium",
        g.object({ ...common, op: g.constant("send_sys"), priority: g.bool(), sizeClass: g.constant("medium" as SizeClass) }),
        2,
      ),
      generated<Act>(
        "send-sys-boundary",
        g.object({ ...common, op: g.constant("send_sys"), priority: g.bool(), sizeClass: g.constant("boundary" as SizeClass) }),
        2,
      ),
      generated<Act>(
        "send-sys-huge",
        g.object({ ...common, op: g.constant("send_sys"), priority: g.bool(), sizeClass: g.constant("huge" as SizeClass) }),
        1,
      ),
      generated<Act>(
        "send-sys-burst",
        g.object({
          ...common,
          op: g.constant("send_sys"),
          priority: g.bool(),
          count: g.int(2, 24),
          sizeClass: g.constant("tiny" as SizeClass),
        }),
        2,
      ),
      generated<Act>(
        "send-user-tiny",
        g.object({
          ...common,
          op: g.constant("send_user"),
          priority: g.bool(),
          count: g.int(1, 3),
          sizeClass: g.constant("tiny" as SizeClass),
        }),
        4,
      ),
      generated<Act>(
        "send-user-medium",
        g.object({ ...common, op: g.constant("send_user"), priority: g.bool(), sizeClass: g.constant("medium" as SizeClass) }),
        1,
      ),
      generated<Act>("drain", g.object({ ...common, op: g.constant("drain") }), 6),
    ];
    if (busyNow(st)) {
      out.push(generated<Act>("pause", g.object({ ...common, op: g.constant("pause") }), 1));
    }
    if (st.sys.length > 0 || st.user.length > 0) {
      out.push(generated<Act>("drain-fail", g.object({ ...common, op: g.constant("drain"), fail: g.constant(true) }), 1));
    }
    // A priority notification that arrives while a failed dispatch is in
    // flight must still run ahead of the batch that failed. Only generate the
    // probe when the popping rule makes the candidate unambiguous and the
    // interleaved event is strictly more urgent than the restored one.
    const sysCandidate =
      st.sys.length > 0 && (st.sys[0]!.priority || st.user.length === 0 || !st.user[0]!.priority);
    if (sysCandidate && !st.sys[0]!.priority) {
      out.push(
        generated<Act>(
          "drain-fail-sys-interleave",
          g.object({ ...common, op: g.constant("drain"), fail: g.constant(true), interleave: g.constant(true) }),
          1,
        ),
      );
    }
    // A priority user turn only wins the drain when the system channel is
    // empty or its head is a priority event, so the inversion probe needs an
    // empty system channel (and a normal user head).
    const userCandidate = st.user.length > 0 && !st.user[0]!.priority && st.sys.length === 0;
    if (userCandidate) {
      out.push(
        generated<Act>(
          "drain-fail-user-interleave",
          g.object({
            ...common,
            op: g.constant("drain"),
            fail: g.constant(true),
            interleave: g.constant(true),
            interleaveUser: g.constant(true),
          }),
          1,
        ),
      );
    }
    return out;
  },
  act(w, action) {
    const st = w.state;
    switch (action.op) {
      case "send_sys": {
        const count = Math.max(1, action.count);
        const base = `s${st.nextSys++}`;
        const bodies: string[] = [];
        for (let i = 0; i < count; i++) {
          // Bursts stay tiny so a burst can reach the 20-event cap.
          bodies.push(count > 1 ? `${base}#${i}` : paddedBody(base, action.sizeClass));
        }
        st.nextSys += count - 1;
        const busyBefore = busyNow(st);
        const expectedDispatched = !busyBefore;
        for (let i = 0; i < bodies.length; i++) {
          if (i === 0 && expectedDispatched) continue;
          const rec = { body: bodies[i]!, priority: action.priority };
          if (rec.priority) st.sys.unshift(rec);
          else st.sys.push(rec);
        }
        st.pending = {
          kind: "send_sys",
          busyBefore,
          expectedDispatched,
          expectedStarted: false,
          expectedPrompt: "",
        };
        // Send the padded body for a single event; the bridge appends "#i" to
        // the base for a burst, exactly like the model did above.
        w.hosts.sysev.send({ ...action, body: count === 1 ? bodies[0]! : base, count });
        return;
      }
      case "send_user": {
        const count = Math.max(1, action.count);
        const base = `u${st.nextUser++}`;
        const prompts: string[] = [];
        for (let i = 0; i < count; i++) {
          prompts.push(count > 1 ? `${base}#${i}` : paddedBody(base, action.sizeClass));
        }
        st.nextUser += count - 1;
        const busyBefore = busyNow(st);
        const expectedDispatched = !busyBefore;
        for (let i = 0; i < prompts.length; i++) {
          if (i === 0 && expectedDispatched) continue;
          const rec = { prompt: prompts[i]!, priority: action.priority };
          if (rec.priority) st.user.unshift(rec);
          else st.user.push(rec);
        }
        st.pending = {
          kind: "send_user",
          busyBefore,
          expectedDispatched,
          expectedStarted: false,
          expectedPrompt: "",
        };
        w.hosts.sysev.send({ ...action, body: count === 1 ? prompts[0]! : base, count });
        return;
      }
      case "drain": {
        if (action.interleave) {
          // Reproduce a failed dispatch with a priority send arriving while
          // the service is attempting to start the popped turn. The priority
          // arrival must stay ahead of the restored work.
          const body = paddedBody(action.interleaveUser ? `q${st.nextUser++}` : `p${st.nextSys++}`, "tiny");
          if (action.interleaveUser) {
            const dropped = st.user[0]!;
            const rest = st.user.slice(1);
            const priority = { prompt: body, priority: true };
            st.user = [priority, dropped, ...rest];
            st.pending = {
              kind: "drain-fail",
              busyBefore: true,
              expectedDispatched: false,
              expectedStarted: false,
              expectedPrompt: "",
              desired: [priority, dropped, ...rest].map((rec) => rec.prompt),
              channel: "user",
            };
          } else {
            const n = batchCount(st.sys, st.callerID, CALLER_TITLE);
            const batch = st.sys.slice(0, n);
            const rest = st.sys.slice(n);
            const priority = { body, priority: true };
            st.sys = [priority, ...batch, ...rest];
            st.pending = {
              kind: "drain-fail",
              busyBefore: true,
              expectedDispatched: false,
              expectedStarted: false,
              expectedPrompt: "",
              desired: [priority, ...batch, ...rest].map((rec) => rec.body),
              channel: "sys",
            };
          }
          w.hosts.sysev.send({ ...action, body, count: 1 });
          return;
        }
        if (action.fail) {
          // A failed start must leave both channels exactly as they were.
          st.pending = { kind: "drain-fail", busyBefore: true, expectedDispatched: false, expectedStarted: false, expectedPrompt: "" };
          w.hosts.sysev.send(action);
          return;
        }
        let expectedStarted = false;
        let expectedPrompt = "";
        if (st.sys.length > 0 || st.user.length > 0) {
          const pickSys =
            st.sys.length > 0 && (st.sys[0]!.priority || st.user.length === 0 || !st.user[0]!.priority);
          if (pickSys) {
            const n = batchCount(st.sys, st.callerID, CALLER_TITLE);
            const batch = st.sys.slice(0, n);
            expectedPrompt = batch.map((rec) => envelope(rec.body, st.callerID, CALLER_TITLE)).join("\n\n");
            st.sys = st.sys.slice(n);
          } else {
            expectedPrompt = st.user[0]!.prompt;
            st.user = st.user.slice(1);
          }
          expectedStarted = true;
        }
        st.pending = { kind: "drain", busyBefore: true, expectedDispatched: false, expectedStarted, expectedPrompt };
        w.hosts.sysev.send(action);
        return;
      }
      case "pause": {
        st.pending = { kind: "pause", busyBefore: true, expectedDispatched: false, expectedStarted: false, expectedPrompt: "" };
        w.hosts.sysev.send(action);
        return;
      }
      case "snapshot": {
        st.pending = { kind: "snapshot", busyBefore: false, expectedDispatched: false, expectedStarted: false, expectedPrompt: "" };
        w.hosts.sysev.send(action);
        return;
      }
    }
  },
  reply(w, sent, raw) {
    const r = raw as Reply;
    const st = w.state;
    const p = st.pending;
    if (p === null) return;
    const snap = r.snapshot;
    assert(snap !== undefined, "reply-shape", `${p.kind} reply has no snapshot`);
    if (r.error) {
      assert(false, "op-error", `${p.kind}: ${r.error}`);
    }
    st.callerID = snap.callerID || st.callerID;

    if (p.kind === "send_sys" || p.kind === "send_user") {
      expect(!!r.dispatched, "send-dispatched").toEqual(p.expectedDispatched);
      if (p.expectedDispatched) {
        assert((r.turnID ?? "") !== "", "send-direct-turn", `${p.kind} dispatched without a turn id`);
      } else {
        expect(r.turnID ?? "", "send-queued-turn").toEqual("");
      }
      const expectedQueueLen = p.kind === "send_sys" ? st.sys.length : st.user.length;
      expect(r.queueLen ?? 0, "send-queue-len").toEqual(expectedQueueLen);
    }

    if (p.kind === "drain") {
      expect(!!r.started, "drain-started").toEqual(p.expectedStarted);
      if (p.expectedStarted) {
        assert((r.startedTurn ?? "") !== "", "drain-turn", "drain started no turn id");
        expect(r.startedPrompt ?? "", "drain-prompt").toEqual(p.expectedPrompt);
        expect(snap.activeTurn ?? "", "drain-active").toEqual(r.startedTurn ?? "");
        expect(snap.status, "drain-status").toEqual("running");
      } else {
        expect(r.startedTurn ?? "", "drain-idle-turn").toEqual("");
        expect(snap.status, "drain-idle-status").toEqual("idle");
        expect(snap.activeTurn ?? "", "drain-idle-active").toEqual("");
      }
    }

    if (p.kind === "drain-fail") {
      // A failed dispatch leaves the batch queued and surfaces an error state.
      expect(!!r.started, "drain-fail-started").toEqual(false);
      expect(r.startedTurn ?? "", "drain-fail-turn").toEqual("");
      expect(snap.status, "drain-fail-status").toEqual("error");
      expect(snap.activeTurn ?? "", "drain-fail-active").toEqual("");
      if (p.desired !== undefined) {
        const got =
          p.channel === "user"
            ? (snap.user ?? []).map((item) => item.prompt)
            : (snap.sys ?? []).map((item) => item.body);
        // "priority: enqueue ahead of normal queued turns" (session_send):
        // an arrival during the failed start stays ahead of the restored work.
        expect(got, "restore-priority").toEqual(p.desired);
      }
    }

    if (p.kind === "pause") {
      expect(snap.status, "pause-status").toEqual("idle");
      expect(snap.activeTurn ?? "", "pause-active").toEqual("");
    }

    // The queues must match the model exactly: same order, same bodies, and
    // the same priority flags where a channel keeps them.
    const gotSys = snap.sys ?? [];
    expect(gotSys.length, "sys-len").toEqual(st.sys.length);
    for (let i = 0; i < st.sys.length; i++) {
      expect(gotSys[i]!.body, "sys-order").toEqual(st.sys[i]!.body);
      expect(gotSys[i]!.kind, "sys-kind").toEqual("session_message");
      expect(gotSys[i]!.title, "sys-title").toEqual(CALLER_TITLE);
      expect(gotSys[i]!.source, "sys-source").toEqual(st.callerID);
    }
    const gotUser = snap.user ?? [];
    expect(gotUser.length, "user-len").toEqual(st.user.length);
    for (let i = 0; i < st.user.length; i++) {
      expect(gotUser[i]!.prompt, "user-order").toEqual(st.user[i]!.prompt);
      expect(!!gotUser[i]!.priority, "user-priority").toEqual(st.user[i]!.priority);
    }

    // Adopt the service state observed after the operation. The next send's
    // dispatch decision depends on exactly this.
    st.status = snap.status;
    st.active = snap.activeTurn ?? "";
    st.pending = null;
  },
  check(w) {
    const snap = w.snapshots.sysev.snapshot;
    const st = w.state;
    expect((snap.sys ?? []).length, "quiet-sys-len").toEqual(st.sys.length);
    expect((snap.user ?? []).length, "quiet-user-len").toEqual(st.user.length);
    expect(snap.status, "quiet-status").toEqual(st.status);
    expect(snap.activeTurn ?? "", "quiet-active").toEqual(st.active);
  },
});
