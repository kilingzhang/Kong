// Model test for internal/agentsvc/sched/goal: the cross-engine Goal state
// machine. It checks set/pause/resume/clear/complete lifecycle, budget guards
// at turn start and after settlement, turn and token accounting, transient
// failure retries, the (goal, stateSeq) continuation watermark, orchestrator
// review routing, and goal_complete approval gating.
//
// The bridge drives the real goal.Module over a fake SchedulerHost with a
// fixed clock plus an advance op, so deadline budgets are exercised exactly.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const ROOT = "sess-goal";
const CHILD = "sess-child";
const MAX_TRANSIENT = 3;

type Op =
  | "set"
  | "show"
  | "pause"
  | "resume"
  | "clear"
  | "before_turn"
  | "step"
  | "settled"
  | "complete"
  | "advance"
  | "approval"
  | "orc_state"
  | "swarm_state"
  | "snapshot";

interface Act {
  op: Op;
  useChild: boolean;
  objective: string;
  maxTurns: number;
  maxTokens: number;
  minutes: number;
  reason: string;
  summary: string;
  evidence: string;
  status: string;
  signal: string;
  errorText: string;
  turnId: string;
  tokensDelta: number;
  totalTokens: number;
  tokensUsed: number;
  durationMs: number;
  goalDone: boolean;
  rateLimited: boolean;
  transient: boolean;
  seconds: number;
  toolName: string;
  isUserInput: boolean;
  orcEnabled: boolean;
  orcPhase: string;
  swarmEnabled: boolean;
  swarmPending: boolean;
  delegatedWake: boolean;
}

interface EvView {
  session?: string;
  module?: string;
  kind?: string;
  fromPhase?: string;
  toPhase?: string;
  fromSlot?: string;
  toSlot?: string;
  targetTurnId?: string;
}

interface GoalView {
  present: boolean;
  status: string;
  objective: string;
  maxTurns: number;
  maxTokens: number;
  deadlineSet: boolean;
  usedTurns: number;
  usedTokens: number;
  timeUsedSeconds: number;
  resumeOnWake: boolean;
}

interface Reply {
  session: { id: string; orchestratorEnabled: boolean; phase: string; plannerSlot: string };
  goal: GoalView;
  emitted: GoalView;
  events: EvView[];
  eventCount: number;
  plan?: {
    abortReason: string;
    abortKind: string;
    abortAsPaused: boolean;
    appendKinds: string[];
  } | null;
  action?: {
    kind: string;
    tier: number;
    guardPriority: number;
    guardKey: string;
    stateSeq: number;
    nextPromptKind: string;
    eventKind: string;
    profileId: string;
    orcPhase: string;
    handoffKind: string;
  } | null;
  result?: {
    summary: string;
    startPrompt: string;
    completed: boolean;
    usedTurns: number;
    usedTokens: number;
  } | null;
  decision?: { action: string; handledBy: string } | null;
  exposed: boolean;
  error?: string;
  errorKind?: string;
}

interface Ev {
  kind: string;
  fromPhase: string;
  toPhase: string;
  fromSlot: string;
  toSlot: string;
  targetTurnId: string;
}

interface State {
  present: boolean;
  status: string;
  objective: string;
  maxTurns: number;
  maxTokens: number;
  deadlineOffset: number | null;
  usedTurns: number;
  usedTokens: number;
  timeUsedSeconds: number;
  offset: number;
  orcEnabled: boolean;
  orcPhase: string;
  swarmEnabled: boolean;
  resumeOnWake: boolean;
  activeTurnID: string;
  accounted: number;
  maxTotal: number;
  lastReconciledKey: string;
  transientFailures: number;
  lastTransientTurnID: string;
  stateSeq: number;
  hasEmitted: boolean;
  lastFingerprint: string;
  events: Ev[];
  pendingAct: Act | null;
}

const goalHost = host<BridgeProc, Act, Reply, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "goal"),
  act: (app, action) => app.request(action.op === "snapshot" ? "status" : action.op, action),
  observe: (app) => app.request("status", { op: "snapshot" }),
  close: (app) => app.close(),
});

function baseAct(op: Op): Act {
  return {
    op,
    useChild: false,
    objective: "",
    maxTurns: 0,
    maxTokens: 0,
    minutes: 0,
    reason: "",
    summary: "",
    evidence: "",
    status: "",
    signal: "",
    errorText: "",
    turnId: "",
    tokensDelta: 0,
    totalTokens: 0,
    tokensUsed: 0,
    durationMs: 0,
    goalDone: false,
    rateLimited: false,
    transient: false,
    seconds: 0,
    toolName: "",
    isUserInput: false,
    orcEnabled: false,
    orcPhase: "",
    swarmEnabled: false,
    swarmPending: false,
    delegatedWake: false,
  };
}

function initState(): State {
  return {
    present: false,
    status: "",
    objective: "",
    maxTurns: 0,
    maxTokens: 0,
    deadlineOffset: null,
    usedTurns: 0,
    usedTokens: 0,
    timeUsedSeconds: 0,
    offset: 0,
    orcEnabled: false,
    orcPhase: "",
    swarmEnabled: false,
    resumeOnWake: false,
    activeTurnID: "",
    accounted: 0,
    maxTotal: 0,
    lastReconciledKey: "",
    transientFailures: 0,
    lastTransientTurnID: "",
    stateSeq: 0,
    hasEmitted: false,
    lastFingerprint: "",
    events: [],
    pendingAct: null,
  };
}

function resetTracker(s: State): void {
  s.activeTurnID = "";
  s.accounted = 0;
  s.maxTotal = 0;
  s.lastReconciledKey = "";
  s.transientFailures = 0;
  s.lastTransientTurnID = "";
  s.stateSeq = 0;
  s.hasEmitted = false;
  s.lastFingerprint = "";
}

function pushEvent(s: State, kind: string, extra: Partial<Ev> = {}): void {
  s.events.push({
    kind,
    fromPhase: extra.fromPhase ?? "",
    toPhase: extra.toPhase ?? "",
    fromSlot: extra.fromSlot ?? "",
    toSlot: extra.toSlot ?? "",
    targetTurnId: extra.targetTurnId ?? "",
  });
}

function budgetKind(s: State): string {
  if (s.maxTurns > 0 && s.usedTurns >= s.maxTurns) return "turns";
  if (s.maxTokens > 0 && s.usedTokens >= s.maxTokens) return "tokens";
  if (s.deadlineOffset !== null && s.offset >= s.deadlineOffset) return "deadline";
  return "";
}

function pause(s: State, status: string): void {
  s.status = status;
  pushEvent(s, "goal_paused");
}

function reconcile(s: State, a: Act): void {
  const turnID = a.turnId.trim();
  const key = turnID !== "" ? `turn=${turnID}` : `used_turns=${s.usedTurns}`;
  if (s.lastReconciledKey === key) return;
  if (turnID !== "" && s.activeTurnID !== turnID) {
    s.activeTurnID = turnID;
    s.accounted = 0;
    s.maxTotal = 0;
  }
  let extra = 0;
  if (a.tokensUsed > s.accounted) {
    extra = a.tokensUsed - s.accounted;
    s.accounted = a.tokensUsed;
    if (a.tokensUsed > s.maxTotal) s.maxTotal = a.tokensUsed;
  }
  s.lastReconciledKey = key;
  const secs = Math.floor(a.durationMs / 1000);
  if (s.status === "active" || s.status === "completed") {
    if (extra > 0) s.usedTokens += extra;
    if (secs > 0) s.timeUsedSeconds += secs;
  }
}

function backTool(name: string): string {
  const lower = name.trim().toLowerCase();
  const canonical = (v: string): string => (v === "goal_complete" ? v : "");
  if (canonical(lower) !== "") return "goal_complete";
  for (const pfx of ["mcp__kong__", "mcp__kong-ctrlmcp__", "kong-ctrlmcp:", "kong-ctrlmcp/", "kong-ctrlmcp."]) {
    if (lower.startsWith(pfx) && canonical(lower.slice(pfx.length)) !== "") return "goal_complete";
  }
  return "";
}

function exposed(s: State): boolean {
  if (s.orcEnabled && s.orcPhase === "execute") return false;
  return s.present && s.status === "active";
}

function pauseAction(s: State, kind: string): NonNullable<Reply["action"]> {
  return {
    kind: "",
    tier: 30,
    guardPriority: 32,
    guardKey: "",
    stateSeq: 0,
    nextPromptKind: "",
    eventKind: kind,
    profileId: "",
    orcPhase: s.orcEnabled ? s.orcPhase : "",
    handoffKind: "",
  };
}

interface Rule {
  errorKind: string;
  action: Reply["action"];
  plan: Reply["plan"];
  decision: string;
  exposeError: boolean;
  startPromptSet: boolean;
  completedResult: boolean;
}

function emptyRule(): Rule {
  return { errorKind: "", action: null, plan: null, decision: "", exposeError: false, startPromptSet: false, completedResult: false };
}

function apply(s: State, a: Act): Rule {
  // State transitions are applied in op order; the reply only reports the
  // resulting session view, events, plan, action, and error classification.
  const rule = emptyRule();
  const isRoot = !a.useChild;
  switch (a.op) {
    case "set": {
      const objective = a.objective.trim();
      if (objective === "") {
        rule.errorKind = "invalid_command";
        break;
      }
      if (a.maxTurns < 0 || a.maxTokens < 0 || a.minutes < 0) {
        rule.errorKind = "invalid_command";
        break;
      }
      if (!isRoot) {
        rule.errorKind = "capability_denied";
        break;
      }
      s.present = true;
      s.status = "active";
      s.objective = objective;
      s.maxTurns = a.maxTurns;
      s.maxTokens = a.maxTokens;
      s.deadlineOffset = a.minutes > 0 ? s.offset + a.minutes * 60 : null;
      s.usedTurns = 0;
      s.usedTokens = 0;
      s.timeUsedSeconds = 0;
      s.resumeOnWake = false;
      resetTracker(s);
      pushEvent(s, "goal_set");
      rule.startPromptSet = true;
      break;
    }
    case "show":
      break;
    case "pause": {
      if (!isRoot || !s.present) {
        rule.errorKind = "no_goal";
        break;
      }
      if (s.status === "completed") {
        rule.errorKind = "completed";
        break;
      }
      pause(s, "paused");
      break;
    }
    case "resume": {
      if (a.maxTurns < 0 || a.maxTokens < 0 || a.minutes < 0) {
        rule.errorKind = "invalid_command";
        break;
      }
      if (!isRoot) {
        rule.errorKind = "capability_denied";
        break;
      }
      if (!s.present) {
        rule.errorKind = "no_goal";
        break;
      }
      if (s.status === "completed") {
        rule.errorKind = "completed";
        break;
      }
      if (a.maxTurns > 0) {
        s.maxTurns = a.maxTurns;
      } else if (s.maxTurns > 0 && s.usedTurns >= s.maxTurns) {
        s.maxTurns = 0;
      }
      if (a.maxTokens > 0) {
        s.maxTokens = a.maxTokens;
      } else if (s.maxTokens > 0 && s.usedTokens >= s.maxTokens) {
        s.maxTokens = 0;
      }
      if (a.minutes > 0) {
        s.deadlineOffset = s.offset + a.minutes * 60;
      } else if (s.deadlineOffset !== null && s.offset >= s.deadlineOffset) {
        s.deadlineOffset = null;
      }
      s.status = "active";
      resetTracker(s);
      pushEvent(s, "goal_resumed");
      rule.startPromptSet = true;
      break;
    }
    case "clear": {
      if (!isRoot) break;
      if (s.present) pushEvent(s, "goal_cleared");
      s.present = false;
      s.status = "";
      s.objective = "";
      s.maxTurns = 0;
      s.maxTokens = 0;
      s.deadlineOffset = null;
      s.usedTurns = 0;
      s.usedTokens = 0;
      s.timeUsedSeconds = 0;
      s.resumeOnWake = false;
      resetTracker(s);
      break;
    }
    case "before_turn": {
      rule.plan = { abortReason: "", abortKind: "", abortAsPaused: false, appendKinds: [] };
      if (!s.present || !isRoot || s.status !== "active") break;
      const kind = budgetKind(s);
      if (kind !== "") {
        pause(s, "budget_limited");
        rule.plan.abortKind = kind;
        rule.plan.abortAsPaused = true;
        break;
      }
      s.usedTurns++;
      s.activeTurnID = "";
      s.accounted = 0;
      s.maxTotal = 0;
      s.lastReconciledKey = "";
      rule.plan.appendKinds.push("goal_contract");
      break;
    }
    case "step": {
      if (!s.present || !isRoot || s.status !== "active") break;
      const turnID = a.turnId.trim();
      if (turnID !== "" && s.activeTurnID !== turnID) {
        s.activeTurnID = turnID;
        s.accounted = 0;
        s.maxTotal = 0;
      }
      let delta = 0;
      if (a.tokensDelta > 0) {
        delta = a.tokensDelta;
        s.accounted += delta;
        if (s.accounted > s.maxTotal) s.maxTotal = s.accounted;
        if (a.totalTokens > s.maxTotal) s.maxTotal = a.totalTokens;
      } else if (a.totalTokens > 0) {
        const baseline = Math.max(s.maxTotal, s.accounted);
        if (a.totalTokens > baseline) {
          delta = a.totalTokens - baseline;
          s.maxTotal = a.totalTokens;
          s.accounted += delta;
        }
      }
      if (delta > 0) s.usedTokens += delta;
      break;
    }
    case "settled": {
      if (!s.present || !isRoot) break;
      const completedInTurn = a.goalDone || a.signal === "goal_complete";
      if (completedInTurn || s.status === "completed") {
        if (completedInTurn) reconcile(s, a);
        break;
      }
      if (s.status !== "active") break;
      reconcile(s, a);
      const status = a.status.trim().toLowerCase();
      if (status === "interrupted") break;
      let transientReason = "";
      if (status === "failed") {
        const reason = a.errorText.trim() !== "" ? a.errorText.trim() : "turn failed";
        if (a.rateLimited) {
          pause(s, "usage_limited");
          rule.action = pauseAction(s, "goal_paused");
          break;
        }
        if (a.transient) {
          const turnID = a.turnId.trim();
          if (turnID === "" || s.lastTransientTurnID !== turnID) {
            s.transientFailures++;
            s.lastTransientTurnID = turnID;
          }
          if (s.transientFailures <= MAX_TRANSIENT) {
            transientReason = reason;
          } else {
            pause(s, "paused");
            rule.action = pauseAction(s, "goal_paused");
            break;
          }
        } else {
          pause(s, "paused");
          rule.action = pauseAction(s, "goal_paused");
          break;
        }
      } else {
        s.transientFailures = 0;
        s.lastTransientTurnID = "";
      }
      const kind = budgetKind(s);
      if (kind !== "") {
        pause(s, "budget_limited");
        rule.action = pauseAction(s, "goal_paused");
        break;
      }
      if (a.delegatedWake || (s.swarmEnabled && a.swarmPending)) {
        s.resumeOnWake = true;
        rule.action = {
          kind: "deferred_to_swarm_wake",
          tier: 30,
          guardPriority: 32,
          guardKey: "",
          stateSeq: 0,
          nextPromptKind: "",
          eventKind: "",
          profileId: "",
          orcPhase: s.orcEnabled ? s.orcPhase : "",
          handoffKind: "",
        };
        break;
      }
      const turnID = a.turnId.trim();
      const fingerprint =
        turnID !== ""
          ? `turn=${turnID}|used_turns=${s.usedTurns}`
          : `used_turns=${s.usedTurns}|used_tokens=${s.usedTokens}`;
      if (s.hasEmitted && s.lastFingerprint === fingerprint) break;
      s.stateSeq++;
      s.lastFingerprint = fingerprint;
      s.hasEmitted = true;
      if (s.orcEnabled && transientReason === "") {
        const fromPhase = s.orcPhase;
        s.orcPhase = "plan_review";
        pushEvent(s, "phase_handoff", {
          fromPhase,
          toPhase: "plan_review",
          toSlot: "planner",
          targetTurnId: turnID,
        });
        rule.action = {
          kind: "continue_turn",
          tier: 30,
          guardPriority: 32,
          guardKey: "goal",
          stateSeq: s.stateSeq,
          nextPromptKind: "goal_review",
          eventKind: "phase_handoff",
          profileId: "planner",
          orcPhase: "plan_review",
          handoffKind: "exec_to_review",
        };
      } else {
        rule.action = {
          kind: "continue_turn",
          tier: 30,
          guardPriority: 32,
          guardKey: "goal",
          stateSeq: s.stateSeq,
          nextPromptKind: transientReason !== "" ? "goal_transient" : "goal_continue",
          eventKind: "",
          profileId: "",
          orcPhase: s.orcPhase,
          handoffKind: "",
        };
      }
      break;
    }
    case "complete": {
      if (a.summary.trim() === "" || a.evidence.trim() === "") {
        rule.errorKind = "invalid_args";
        break;
      }
      if (!isRoot) {
        rule.errorKind = "capability_denied";
        break;
      }
      if (!s.present || s.status !== "active") {
        rule.errorKind = "capability_denied";
        break;
      }
      if (s.orcEnabled && s.orcPhase === "execute") {
        rule.errorKind = "capability_denied";
        break;
      }
      s.status = "completed";
      resetTracker(s);
      pushEvent(s, "goal_completed");
      rule.completedResult = true;
      break;
    }
    case "advance":
      s.offset += a.seconds;
      break;
    case "approval": {
      if (a.isUserInput) break;
      if (backTool(a.toolName) !== "goal_complete") break;
      rule.decision = isRoot && exposed(s) ? "allow" : "deny";
      break;
    }
    case "orc_state": {
      if (!isRoot) break;
      s.orcEnabled = a.orcEnabled;
      s.orcPhase = a.orcEnabled ? a.orcPhase.trim() || "execute" : "";
      break;
    }
    case "swarm_state": {
      if (!isRoot) break;
      s.swarmEnabled = a.swarmEnabled;
      break;
    }
    case "snapshot":
      break;
  }
  return rule;
}

function checkEvents(rep: Reply, s: State): void {
  const got = rep.events ?? [];
  expect(got.length, "event-count").toEqual(s.events.length);
  for (let i = 0; i < s.events.length; i++) {
    const g = got[i]!;
    const w = s.events[i]!;
    expect(g.session ?? "", `event-${i}-session`).toEqual(ROOT);
    expect(g.module ?? "", `event-${i}-module`).toEqual("goal");
    expect(g.kind ?? "", `event-${i}-kind`).toEqual(w.kind);
    expect(g.fromPhase ?? "", `event-${i}-from-phase`).toEqual(w.fromPhase);
    expect(g.toPhase ?? "", `event-${i}-to-phase`).toEqual(w.toPhase);
    expect(g.fromSlot ?? "", `event-${i}-from-slot`).toEqual(w.fromSlot);
    expect(g.toSlot ?? "", `event-${i}-to-slot`).toEqual(w.toSlot);
    expect(g.targetTurnId ?? "", `event-${i}-turn`).toEqual(w.targetTurnId);
  }
}

function checkView(got: GoalView, s: State, label: string): void {
  expect(got.present, `${label}-present`).toEqual(s.present);
  expect(got.status ?? "", `${label}-status`).toEqual(s.status);
  expect(got.objective ?? "", `${label}-objective`).toEqual(s.objective);
  expect(got.maxTurns ?? 0, `${label}-max-turns`).toEqual(s.maxTurns);
  expect(got.maxTokens ?? 0, `${label}-max-tokens`).toEqual(s.maxTokens);
  expect(got.deadlineSet, `${label}-deadline`).toEqual(s.deadlineOffset !== null);
  expect(got.usedTurns ?? 0, `${label}-used-turns`).toEqual(s.usedTurns);
  expect(got.usedTokens ?? 0, `${label}-used-tokens`).toEqual(s.usedTokens);
  expect(got.timeUsedSeconds ?? 0, `${label}-used-time`).toEqual(s.timeUsedSeconds);
  expect(got.resumeOnWake ?? false, `${label}-resume-on-wake`).toEqual(s.resumeOnWake);
}

function checkBase(rep: Reply, s: State, useChild: boolean): void {
  if (useChild) {
    expect(rep.session.id, "child-session-id").toEqual(CHILD);
    expect(rep.session.orchestratorEnabled, "child-orc-enabled").toEqual(false);
    expect(rep.session.phase ?? "", "child-orc-phase").toEqual("");
    checkView(rep.goal, initState(), "child-goal");
    expect((rep.events ?? []).length, "child-events").toEqual(0);
    expect(rep.eventCount, "child-event-count").toEqual(0);
    expect(rep.exposed, "child-exposed").toEqual(false);
    return;
  }
  expect(rep.session.id, "session-id").toEqual(ROOT);
  expect(rep.session.orchestratorEnabled, "orc-enabled").toEqual(s.orcEnabled);
  expect(rep.session.phase ?? "", "orc-phase").toEqual(s.orcEnabled ? s.orcPhase : "");
  checkView(rep.goal, s, "goal");
  checkEvents(rep, s);
  expect(rep.eventCount, "event-count-total").toEqual(s.events.length);
  expect(rep.exposed, "exposed").toEqual(exposed(s));
}

export default test<Act, State, { goal: typeof goalHost }>({
  id: "goal",
  description: "Goal budgets, token accounting, transient retries, and watermark routing",
  maxSteps: 44,
  hosts: { goal: goalHost },
  state: () => initState(),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    out.push(choice({ ...baseAct("set"), objective: "obj-a" }, 2));
    out.push(choice({ ...baseAct("set"), objective: "  obj-b  ", maxTurns: 2 }, 2));
    out.push(choice({ ...baseAct("set"), objective: "obj-c", maxTokens: 100 }, 2));
    out.push(choice({ ...baseAct("set"), objective: "obj-d", minutes: 60 }, 1));
    out.push(choice({ ...baseAct("set"), objective: "" }, 1));
    out.push(choice({ ...baseAct("set"), objective: "child-obj", useChild: true }, 1));
    out.push(choice({ ...baseAct("set"), objective: "neg", maxTurns: -1 }, 1));

    out.push(choice({ ...baseAct("show") }, 1));
    out.push(choice({ ...baseAct("pause"), reason: "user pause" }, 1));
    out.push(choice({ ...baseAct("resume") }, 2));
    out.push(choice({ ...baseAct("resume"), maxTurns: 3 }, 1));
    out.push(choice({ ...baseAct("resume"), maxTokens: 500, minutes: 30 }, 1));
    out.push(choice({ ...baseAct("resume"), useChild: true }, 1));
    out.push(choice({ ...baseAct("resume"), maxTurns: -1 }, 1));
    out.push(choice({ ...baseAct("clear") }, 1));

    out.push(choice({ ...baseAct("before_turn") }, 3));
    out.push(choice({ ...baseAct("before_turn"), useChild: true }, 1));
    out.push(choice({ ...baseAct("advance"), seconds: 61 }, 1));
    out.push(choice({ ...baseAct("advance"), seconds: 3600 }, 1));

    out.push(choice({ ...baseAct("step"), turnId: "t1", tokensDelta: 10 }, 2));
    out.push(choice({ ...baseAct("step"), turnId: "t1", tokensDelta: 5, totalTokens: 40 }, 2));
    out.push(choice({ ...baseAct("step"), turnId: "t1", totalTokens: 20 }, 1));
    out.push(choice({ ...baseAct("step"), turnId: "t2", tokensDelta: 50 }, 2));
    out.push(choice({ ...baseAct("step"), turnId: "", totalTokens: 80 }, 1));
    out.push(choice({ ...baseAct("step"), useChild: true, turnId: "t1", tokensDelta: 9 }, 1));

    for (const status of ["completed", "failed", "interrupted"]) {
      out.push(choice({ ...baseAct("settled"), status, turnId: "t1" }, 2));
    }
    out.push(choice({ ...baseAct("settled"), status: "failed", turnId: "t3", transient: true, errorText: "timeout" }, 2));
    out.push(choice({ ...baseAct("settled"), status: "failed", turnId: "t3", rateLimited: true, errorText: "429" }, 1));
    out.push(choice({ ...baseAct("settled"), status: "failed", turnId: "t4", errorText: "boom" }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", turnId: "t5", goalDone: true, tokensUsed: 30, durationMs: 5000 }, 2));
    out.push(choice({ ...baseAct("settled"), status: "completed", turnId: "t5", signal: "goal_complete", tokensUsed: 9, durationMs: 1500 }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", turnId: "", tokensUsed: 12, durationMs: 2000 }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", turnId: "t6", swarmPending: true }, 2));
    out.push(choice({ ...baseAct("settled"), status: "failed", turnId: "t6", transient: true, errorText: "timeout", swarmPending: true }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", turnId: "t7", delegatedWake: true }, 1));

    out.push(choice({ ...baseAct("swarm_state"), swarmEnabled: true }, 2));
    out.push(choice({ ...baseAct("swarm_state"), swarmEnabled: false }, 1));

    out.push(choice({ ...baseAct("complete"), summary: "done", evidence: "tests pass" }, 2));
    out.push(choice({ ...baseAct("complete"), summary: "", evidence: "tests pass" }, 1));
    out.push(choice({ ...baseAct("complete"), summary: "done", evidence: "tests pass", useChild: true }, 1));

    out.push(choice({ ...baseAct("orc_state"), orcEnabled: true, orcPhase: "execute" }, 1));
    out.push(choice({ ...baseAct("orc_state"), orcEnabled: true, orcPhase: "plan" }, 1));
    out.push(choice({ ...baseAct("orc_state"), orcEnabled: false }, 1));

    out.push(choice({ ...baseAct("approval"), toolName: "goal_complete" }, 1));
    out.push(choice({ ...baseAct("approval"), toolName: "mcp__kong__goal_complete" }, 1));
    out.push(choice({ ...baseAct("approval"), toolName: "shell" }, 1));
    out.push(choice({ ...baseAct("approval"), toolName: "goal_complete", isUserInput: true }, 1));
    out.push(choice({ ...baseAct("snapshot") }, 1));
    if (!s.present) out.push(choice({ ...baseAct("set"), objective: "obj-a" }, 2));
    return out;
  },
  act: (w, a) => {
    w.state.pendingAct = a;
    w.hosts.goal.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const a = s.pendingAct;
    s.pendingAct = null;
    const rep = raw as Reply;
    assert(a !== null, "pending-act", "reply without a pending action");
    const rule = apply(s, a!);
    checkBase(rep, s, a!.useChild);
    expect(rep.errorKind ?? "", "error-kind").toEqual(rule.errorKind);
    if (rule.errorKind !== "") {
      assert((rep.error ?? "") !== "", "error-text", `expected error for ${a!.op}`);
    } else {
      expect(rep.error ?? "", "no-error").toEqual("");
    }
    if (rule.startPromptSet) {
      assert((rep.result?.startPrompt ?? "") !== "", "start-prompt", "set/resume must return a start prompt");
    }
    if (rule.completedResult) {
      expect(rep.result?.completed ?? false, "result-completed").toEqual(true);
      expect(rep.result?.usedTurns ?? 0, "result-used-turns").toEqual(s.usedTurns);
      expect(rep.result?.usedTokens ?? 0, "result-used-tokens").toEqual(s.usedTokens);
    }
    if (a!.op === "settled") {
      if (rule.action === null) {
        expect(rep.action?.kind ?? "", "action-kind-empty").toEqual("");
      } else {
        assert(rep.action !== undefined && rep.action !== null, "action", "missing settled action");
        expect(rep.action!.kind, "action-kind").toEqual(rule.action.kind);
        expect(rep.action!.tier ?? 0, "action-tier").toEqual(rule.action.tier);
        expect(rep.action!.guardPriority ?? 0, "action-priority").toEqual(rule.action.guardPriority);
        expect(rep.action!.guardKey ?? "", "action-guard-key").toEqual(rule.action.guardKey);
        expect(rep.action!.stateSeq ?? 0, "action-state-seq").toEqual(rule.action.stateSeq);
        expect(rep.action!.nextPromptKind ?? "", "action-prompt").toEqual(rule.action.nextPromptKind);
        expect(rep.action!.eventKind ?? "", "action-event").toEqual(rule.action.eventKind);
        expect(rep.action!.profileId ?? "", "action-profile").toEqual(rule.action.profileId);
        expect(rep.action!.handoffKind ?? "", "action-handoff").toEqual(rule.action.handoffKind);
        expect(rep.action!.orcPhase ?? "", "action-orc-phase").toEqual(rule.action.orcPhase);
      }
    }
    if (a!.op === "before_turn") {
      assert(rep.plan !== undefined && rep.plan !== null, "plan", "missing turn plan");
      expect(rep.plan!.abortKind ?? "", "plan-abort-kind").toEqual(rule.plan!.abortKind);
      expect(rep.plan!.abortAsPaused ?? false, "plan-abort-paused").toEqual(rule.plan!.abortAsPaused);
      expect((rep.plan!.appendKinds ?? []).length, "plan-append-count").toEqual(rule.plan!.appendKinds.length);
      for (let i = 0; i < rule.plan!.appendKinds.length; i++) {
        expect(rep.plan!.appendKinds[i] ?? "", `plan-append-${i}`).toEqual(rule.plan!.appendKinds[i]);
      }
    }
    if (a!.op === "approval") {
      expect(rep.decision?.action ?? "", "decision").toEqual(rule.decision);
      if (rule.decision !== "") {
        expect(rep.decision?.handledBy ?? "", "decision-handler").toEqual("goal");
      }
    }
  },
  check: (w) => {
    checkBase(w.snapshots.goal, w.state, false);
  },
});
