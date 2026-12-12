// Model test for internal/agentsvc/sched/orchestrator: the planner/executor
// phase machine. It checks phase transitions driven by plan_exit/plan_enter,
// the review cadence and two-failure soft gates, the tool gate that closes the
// handoff window, user-interjection handbacks, approval interception, turn
// start context injection (including crash recovery), and settlement resets.
//
// The bridge drives the real orchestrator.Module over a fake SchedulerHost and
// exposes the persisted session state, the runtime soft gate, the gateway tool
// gate, scheduler events, and internal steers.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const SESSION = "sess-orc";
const CADENCE = 4;

type Phase = "plan" | "execute" | "plan_review" | "";
type GateKind = "" | "two_failures" | "cadence" | "user_interjection" | "force_review";

type Op =
  | "enable"
  | "disable"
  | "force_review"
  | "interject"
  | "reset_state"
  | "exit_plan"
  | "enter_plan"
  | "step"
  | "settled"
  | "before_turn"
  | "approval"
  | "restart"
  | "snapshot";

interface Act {
  op: Op;
  plannerSlot: string;
  executorSlot: string;
  plan: string;
  handoff: string;
  reason: string;
  text: string;
  kind: string;
  toolName: string;
  itemId: string;
  command: string;
  exitCode: number | null;
  changes: string[];
  turnId: string;
  status: string;
  signal: string;
  payload: { plan?: string; reason?: string; handoff?: string } | null;
  isSchedulerTurn: boolean;
  approvalKind: string;
  isUserInput: boolean;
}

interface EvView {
  session?: string;
  module?: string;
  kind?: string;
  reasonCode?: string;
  fromPhase?: string;
  toPhase?: string;
  fromSlot?: string;
  toSlot?: string;
  failureCount?: number;
  stepCount?: number;
  stepCadence?: number;
  targetTurnId?: string;
}

interface SessionView {
  id: string;
  orchestratorEnabled: boolean;
  phase: string;
  plannerSlot: string;
  executorSlot: string;
  activePlan: string;
  invocationsSinceHandoff: number;
  consecutiveCmdFailures: number;
}

interface Reply {
  session: SessionView;
  softGate: { active: boolean; kind: string; notice: string };
  gateway: { gated: boolean; allowed: string[] | null; gate: number; clear: number; notify: number };
  events: EvView[];
  steers: string[];
  steerKinds: string[];
  ack?: { accepted: boolean; fromPhase: string; nextPhase: string; message: string } | null;
  action?: {
    kind: string;
    tier: number;
    guardPriority: number;
    stateSeq: number;
    nextPromptKind: string;
    nextPrompt: string;
    profileId: string;
    handoffInstruction: string;
    eventKind: string;
    eventReason: string;
    eventFromPhase: string;
    eventToPhase: string;
    userTurnContexts: number;
  } | null;
  plan?: {
    profileId: string;
    isSchedulerTurn: boolean;
    appendKinds: string[];
    userTurnKinds: string[];
    allowedTools: string[] | null;
    abortReason: string;
    abortAsPaused: boolean;
  } | null;
  decision?: { action: string; reason: string; handledBy: string } | null;
  error?: string;
  errorKind?: string;
  exposeExit: boolean;
  exposeEnter: boolean;
}

interface Ev {
  kind: string;
  reasonCode: string;
  fromPhase: string;
  toPhase: string;
  fromSlot: string;
  toSlot: string;
  failureCount: number;
  stepCount: number;
  stepCadence: number;
  targetTurnId: string;
}

interface State {
  enabled: boolean;
  phase: Phase;
  plannerSlot: string;
  executorSlot: string;
  activePlan: string;
  invocations: number;
  failures: number;
  hasRuntime: boolean;
  gateActive: boolean;
  gateKind: GateKind;
  pending: "" | "plan_exit" | "plan_enter";
  pendingPlan: string;
  pendingReason: string;
  pendingHandoff: string;
  seenSteps: string[];
  seenCmdResults: string[];
  seenCompactions: string[];
  lastFailedCmd: string;
  consecutive: number;
  queuedDelta: string[];
  gwGated: boolean;
  gwAllowed: string[];
  gateCalls: number;
  clearCalls: number;
  notifyCalls: number;
  events: Ev[];
  steers: string[];
  pendingAct: Act | null;
}

const orchestrator = host<BridgeProc, Act, Reply, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "orchestrator"),
  act: (app, action) => app.request(action.op === "snapshot" ? "status" : action.op, action),
  observe: (app) => app.request("status", { op: "snapshot" }),
  close: (app) => app.close(),
});

function baseAct(op: Op): Act {
  return {
    op,
    plannerSlot: "",
    executorSlot: "",
    plan: "",
    handoff: "",
    reason: "",
    text: "",
    kind: "",
    toolName: "",
    itemId: "",
    command: "",
    exitCode: null,
    changes: [],
    turnId: "",
    status: "",
    signal: "",
    payload: null,
    isSchedulerTurn: false,
    approvalKind: "",
    isUserInput: false,
  };
}

function initState(): State {
  return {
    enabled: false,
    phase: "",
    plannerSlot: "",
    executorSlot: "",
    activePlan: "",
    invocations: 0,
    failures: 0,
    hasRuntime: false,
    gateActive: false,
    gateKind: "",
    pending: "",
    pendingPlan: "",
    pendingReason: "",
    pendingHandoff: "",
    seenSteps: [],
    seenCmdResults: [],
    seenCompactions: [],
    lastFailedCmd: "",
    consecutive: 0,
    queuedDelta: [],
    gwGated: false,
    gwAllowed: [],
    gateCalls: 0,
    clearCalls: 0,
    notifyCalls: 0,
    events: [],
    steers: [],
    pendingAct: null,
  };
}

function slotOrDefault(slot: string, fallback: string): string {
  const t = slot.trim();
  return t === "" ? fallback : t;
}

function baseTool(name: string): string {
  let lower = name.trim().toLowerCase();
  for (const pfx of [
    "mcp__kong__",
    "mcp__kong-ctrlmcp__",
    "kong-ctrlmcp:",
    "kong-ctrlmcp/",
    "kong-ctrlmcp.",
    "mcp_kong-ctrlmcp_",
  ]) {
    if (lower.startsWith(pfx)) {
      lower = lower.slice(pfx.length);
      break;
    }
  }
  return lower;
}

function normalizeCommand(cmd: string): string {
  return cmd.trim().split(/\s+/).filter((v) => v !== "").join(" ");
}

function isProbeCommand(norm: string): boolean {
  let seg = norm;
  for (const sep of ["|", "&&", "||", ";"]) {
    const idx = seg.lastIndexOf(sep);
    if (idx >= 0) seg = seg.slice(idx + sep.length);
  }
  for (const tok of seg.trim().split(/\s+/)) {
    if (tok === "") continue;
    if (tok.includes("=") && !tok.startsWith("-")) continue;
    let base = tok;
    const slash = base.lastIndexOf("/");
    if (slash >= 0) base = base.slice(slash + 1);
    if (base === "env" || base === "command") continue;
    return ["rg", "grep", "egrep", "fgrep", "diff", "cmp"].includes(base);
  }
  return false;
}

function pushEvent(s: State, ev: Partial<Ev>): void {
  s.events.push({
    kind: ev.kind ?? "",
    reasonCode: ev.reasonCode ?? "",
    fromPhase: ev.fromPhase ?? "",
    toPhase: ev.toPhase ?? "",
    fromSlot: ev.fromSlot ?? "",
    toSlot: ev.toSlot ?? "",
    failureCount: ev.failureCount ?? 0,
    stepCount: ev.stepCount ?? 0,
    stepCadence: ev.stepCadence ?? 0,
    targetTurnId: ev.targetTurnId ?? "",
  });
}

function gwGate(s: State, allowed: string[]): void {
  s.gwGated = true;
  s.gwAllowed = allowed.slice();
  s.gateCalls++;
  s.notifyCalls++;
}

function gwClear(s: State): void {
  s.gwGated = false;
  s.gwAllowed = [];
  s.clearCalls++;
  s.notifyCalls++;
}

function clearSeen(s: State): void {
  s.seenSteps = [];
  s.seenCmdResults = [];
  s.seenCompactions = [];
  s.lastFailedCmd = "";
  s.consecutive = 0;
  s.queuedDelta = [];
}

function resetRuntime(s: State): void {
  s.gateActive = false;
  s.gateKind = "";
  s.pending = "";
  s.pendingPlan = "";
  s.pendingReason = "";
  s.pendingHandoff = "";
  clearSeen(s);
}

function resetPhaseToPlan(s: State): void {
  s.phase = "plan";
  s.invocations = 0;
  s.failures = 0;
  s.hasRuntime = true;
  resetRuntime(s);
  gwClear(s);
}

function engageSoftGate(s: State, kind: "force_review" | "user_interjection"): void {
  s.hasRuntime = true;
  if (!s.gateActive) {
    s.gateActive = true;
    s.gateKind = kind;
    gwGate(s, ["plan_enter"]);
    pushEvent(s, {
      kind: "soft_gate",
      reasonCode: kind === "force_review" ? "manual_review" : "user_interjection",
      fromPhase: "execute",
    });
    return;
  }
  if (s.gateKind === "two_failures") {
    // The mandatory two-failure reason is never downgraded; the user notice is
    // appended in the real module, which does not change the tracked reason.
    return;
  }
  s.gateActive = true;
  s.gateKind = kind;
}

function isCodexExecutor(slot: string): boolean {
  const id = slotOrDefault(slot, "executor");
  return id === "executor" || id === "inherit";
}

interface OutcomeRule {
  errorKind: string;
  action: Reply["action"];
}

function applyStep(s: State, a: Act): OutcomeRule {
  if (!s.enabled) return { errorKind: "", action: null };
  const phase = s.phase;
  if (a.kind === "compaction") {
    s.hasRuntime = true;
    const id = a.itemId.trim();
    let already = false;
    if (id !== "") {
      already = s.seenCompactions.includes(id);
      if (!already) s.seenCompactions.push(id);
    }
    if (!already && !isCodexExecutor(s.executorSlot) && phase === "execute" && !s.gateActive && s.activePlan !== "") {
      s.steers.push("reanchor");
    }
    return { errorKind: "", action: null };
  }
  if (phase !== "execute") return { errorKind: "", action: null };
  const tool = baseTool(a.toolName);
  if (a.kind === "control_tool" || tool === "plan_enter" || tool === "plan_exit") {
    return { errorKind: "", action: null };
  }
  s.hasRuntime = true;
  let counted = ["tool_call", "command", "file_change"].includes(a.kind);
  if (counted) {
    const id = a.itemId.trim();
    if (id !== "") {
      if (s.seenSteps.includes(id)) {
        counted = false;
      } else {
        s.seenSteps.push(id);
      }
    }
  }
  if (counted) s.invocations++;

  let updatedFailures = -1;
  if (a.kind === "command" && a.exitCode !== null) {
    const id = a.itemId.trim();
    let duplicate = false;
    if (id !== "") {
      duplicate = s.seenCmdResults.includes(id);
      if (!duplicate) s.seenCmdResults.push(id);
    }
    const norm = normalizeCommand(a.command);
    if (!duplicate && norm !== "") {
      const exit = a.exitCode;
      if (exit === 0) {
        if (norm === s.lastFailedCmd) {
          s.lastFailedCmd = "";
          s.consecutive = 0;
          updatedFailures = 0;
        }
      } else if (!(exit === 1 && isProbeCommand(norm))) {
        if (norm === s.lastFailedCmd) {
          s.consecutive++;
        } else {
          s.lastFailedCmd = norm;
          s.consecutive = 1;
        }
        updatedFailures = s.consecutive;
        if (s.consecutive >= 2) {
          const alreadyTwo = s.gateActive && s.gateKind === "two_failures";
          s.gateActive = true;
          s.gateKind = "two_failures";
          if (!alreadyTwo) {
            gwGate(s, ["plan_enter"]);
            pushEvent(s, {
              kind: "two_failure_escalation",
              reasonCode: "two_failures",
              fromPhase: "execute",
              toPhase: "plan_review",
              fromSlot: slotOrDefault(s.executorSlot, "executor"),
              toSlot: slotOrDefault(s.plannerSlot, "planner"),
              failureCount: s.consecutive,
              targetTurnId: a.turnId,
            });
            s.steers.push("two_failures");
          }
        }
      }
    }
  }
  if (updatedFailures >= 0) s.failures = updatedFailures;

  if (s.invocations >= CADENCE && !s.gateActive) {
    s.gateActive = true;
    s.gateKind = "cadence";
    gwGate(s, ["plan_enter"]);
    pushEvent(s, {
      kind: "soft_gate",
      reasonCode: "review_cadence",
      fromPhase: "execute",
      fromSlot: slotOrDefault(s.executorSlot, "executor"),
      toSlot: slotOrDefault(s.plannerSlot, "planner"),
      stepCount: s.invocations,
      stepCadence: CADENCE,
      targetTurnId: a.turnId,
    });
    s.steers.push("cadence");
  }
  return { errorKind: "", action: null };
}

function applySettled(s: State, a: Act): OutcomeRule {
  if (!s.enabled) return { errorKind: "", action: null };
  s.hasRuntime = true;
  const phase = s.phase;
  const pending = s.pending;
  const pendingPlan = s.pendingPlan;
  const pendingReason = s.pendingReason;
  const gateActive = s.gateActive;
  const gateKind = s.gateKind;
  s.pending = "";
  s.pendingPlan = "";
  s.pendingReason = "";
  s.pendingHandoff = "";

  const status = (a.status || "").trim();
  if (status === "interrupted") {
    if (phase === "execute" || phase === "plan_review") {
      resetPhaseToPlan(s);
    } else if (pending !== "") {
      gwClear(s);
    }
    return { errorKind: "", action: null };
  }

  let signal = a.signal;
  if (signal !== "plan_exit" && signal !== "plan_enter") signal = pending;

  const payloadPlan = (a.payload?.plan ?? "").trim();
  const payloadReason = (a.payload?.reason ?? "").trim();

  if (signal === "plan_exit" && (phase === "plan" || phase === "plan_review")) {
    const planText = payloadPlan !== "" ? payloadPlan : pendingPlan.trim();
    if (planText === "") return { errorKind: "invalid_args", action: null };
    s.activePlan = planText;
    s.phase = "execute";
    s.invocations = 0;
    s.failures = 0;
    resetRuntime(s);
    gwClear(s);
    pushEvent(s, {
      kind: "phase_handoff",
      reasonCode: "plan_to_execute",
      fromPhase: phase,
      toPhase: "execute",
      fromSlot: slotOrDefault(s.plannerSlot, "planner"),
      toSlot: slotOrDefault(s.executorSlot, "executor"),
      targetTurnId: a.turnId,
    });
    return {
      errorKind: "",
      action: {
        kind: "continue_turn",
        tier: 20,
        guardPriority: 0,
        stateSeq: 0,
        nextPromptKind: "execute_plan",
        nextPrompt: "Execute the approved plan and verify your changes.",
        profileId: slotOrDefault(s.executorSlot, "executor"),
        handoffInstruction: "",
        eventKind: "phase_handoff",
        eventReason: "plan_to_execute",
        eventFromPhase: phase,
        eventToPhase: "execute",
        userTurnContexts: 0,
      },
    };
  }

  if (signal === "plan_enter" && phase === "execute") {
    const reason = payloadReason !== "" ? payloadReason : pendingReason.trim() || "execution review requested";
    const queued = s.queuedDelta.slice();
    s.phase = "plan_review";
    s.invocations = 0;
    s.failures = 0;
    resetRuntime(s);
    gwClear(s);
    pushEvent(s, {
      kind: "phase_handoff",
      reasonCode: "execute_to_review",
      fromPhase: "execute",
      toPhase: "plan_review",
      fromSlot: slotOrDefault(s.executorSlot, "executor"),
      toSlot: slotOrDefault(s.plannerSlot, "planner"),
      targetTurnId: a.turnId,
    });
    return {
      errorKind: "",
      action: {
        kind: "continue_turn",
        tier: 20,
        guardPriority: 0,
        stateSeq: 0,
        nextPromptKind: queued.length > 0 ? "plan_review_user" : "plan_review",
        nextPrompt: "",
        profileId: slotOrDefault(s.plannerSlot, "planner"),
        handoffInstruction: "",
        eventKind: "phase_handoff",
        eventReason: "execute_to_review",
        eventFromPhase: "execute",
        eventToPhase: "plan_review",
        userTurnContexts: 1,
      },
    };
  }

  if (phase === "execute" && gateActive && status !== "failed") {
    const queued = s.queuedDelta.slice();
    s.phase = "plan_review";
    s.invocations = 0;
    s.failures = 0;
    resetRuntime(s);
    gwClear(s);
    pushEvent(s, {
      kind: "phase_handoff",
      reasonCode: "execute_to_review",
      fromPhase: "execute",
      toPhase: "plan_review",
      fromSlot: slotOrDefault(s.executorSlot, "executor"),
      toSlot: slotOrDefault(s.plannerSlot, "planner"),
      targetTurnId: a.turnId,
    });
    return {
      errorKind: "",
      action: {
        kind: "continue_turn",
        tier: 20,
        guardPriority: 0,
        stateSeq: 0,
        nextPromptKind: queued.length > 0 ? "plan_review_user" : "plan_review",
        nextPrompt: "",
        profileId: slotOrDefault(s.plannerSlot, "planner"),
        handoffInstruction: "",
        eventKind: "phase_handoff",
        eventReason: "execute_to_review",
        eventFromPhase: "execute",
        eventToPhase: "plan_review",
        userTurnContexts: 1,
      },
    };
  }

  if ((phase === "execute" || phase === "plan_review") && (status === "completed" || status === "failed")) {
    resetPhaseToPlan(s);
  }
  return { errorKind: "", action: null };
}

interface PlanRule {
  errorKind: string;
  plan: Reply["plan"];
}

function applyBeforeTurn(s: State, a: Act): PlanRule {
  if (!s.enabled) {
    return {
      errorKind: "",
      plan: { profileId: "", isSchedulerTurn: a.isSchedulerTurn, appendKinds: [], userTurnKinds: [], allowedTools: [], abortReason: "", abortAsPaused: false },
    };
  }
  let phase = s.phase;
  if (!a.isSchedulerTurn && (phase === "execute" || phase === "plan_review") && !s.hasRuntime) {
    resetPhaseToPlan(s);
    phase = "plan";
  }
  const slot = phase === "execute" ? slotOrDefault(s.executorSlot, "executor") : slotOrDefault(s.plannerSlot, "planner");
  const plan: NonNullable<Reply["plan"]> = {
    profileId: slot,
    isSchedulerTurn: a.isSchedulerTurn,
    appendKinds: [],
    userTurnKinds: [],
    allowedTools: [],
    abortReason: "",
    abortAsPaused: false,
  };
  if (phase === "plan") {
    if (s.gateActive) {
      s.gateActive = false;
      s.gateKind = "";
      gwClear(s);
    }
    s.hasRuntime = true;
    plan.appendKinds.push("planner_initial");
  } else if (phase === "plan_review") {
    if (s.gateActive) {
      s.gateActive = false;
      s.gateKind = "";
      gwClear(s);
    }
    plan.userTurnKinds.push("planner_review");
  } else {
    plan.appendKinds.push("executor_plan");
    if (s.gateActive) {
      plan.allowedTools = ["plan_enter"];
      plan.appendKinds.push("gate_notice");
    }
  }
  return { errorKind: "", plan };
}

function applyApproval(s: State, a: Act): string {
  if (a.isUserInput || a.approvalKind === "userInput") return "";
  if (!s.enabled) return "";
  if (s.pending !== "") return "deny";
  const tool = baseTool(a.toolName);
  const phase = s.phase;
  if (tool === "plan_exit" && phase === "execute") return "deny";
  if (tool === "plan_enter" && phase !== "execute") return "deny";
  if (phase !== "execute") {
    if (a.approvalKind === "fileChange" || a.changes.length > 0) return "deny";
    return "";
  }
  if (s.gateActive) {
    return tool === "plan_enter" ? "" : "deny";
  }
  if (s.gwGated && tool !== "plan_enter") return "deny";
  return "";
}

function apply(s: State, a: Act, rep: Reply): { errorKind: string; action: Reply["action"]; plan: Reply["plan"]; decision: string } {
  let out: { errorKind: string; action: Reply["action"]; plan: Reply["plan"]; decision: string } = {
    errorKind: "",
    action: null,
    plan: null,
    decision: "",
  };
  switch (a.op) {
    case "enable": {
      const planner = slotOrDefault(a.plannerSlot, "planner");
      const executor = slotOrDefault(a.executorSlot, "executor");
      const preserve = s.enabled && s.phase !== "";
      if (preserve) {
        s.plannerSlot = planner;
        s.executorSlot = executor;
      } else {
        s.enabled = true;
        s.phase = "plan";
        s.plannerSlot = planner;
        s.executorSlot = executor;
        s.activePlan = "";
        s.invocations = 0;
        s.failures = 0;
        resetRuntime(s);
      }
      s.hasRuntime = true;
      gwClear(s);
      pushEvent(s, {
        kind: "orchestrator_enabled",
        reasonCode: "enabled",
        toPhase: "plan",
        fromSlot: planner,
        toSlot: executor,
      });
      break;
    }
    case "disable": {
      const prevPhase = s.enabled ? s.phase : "";
      s.enabled = false;
      s.phase = "";
      s.plannerSlot = "";
      s.executorSlot = "";
      s.activePlan = "";
      s.invocations = 0;
      s.failures = 0;
      s.hasRuntime = false;
      resetRuntime(s);
      gwClear(s);
      pushEvent(s, { kind: "orchestrator_disabled", reasonCode: "disabled", fromPhase: prevPhase });
      break;
    }
    case "force_review": {
      if (!s.enabled) {
        out.errorKind = "inactive";
        break;
      }
      if (s.phase === "execute") {
        engageSoftGate(s, "force_review");
        s.steers.push("force_review");
      } else if (s.phase === "plan") {
        s.phase = "plan_review";
      }
      break;
    }
    case "interject": {
      if (!s.enabled || s.phase !== "execute") break;
      if (a.text.trim() !== "") s.queuedDelta.push(a.text.trim());
      engageSoftGate(s, "user_interjection");
      break;
    }
    case "reset_state": {
      s.hasRuntime = false;
      resetRuntime(s);
      break;
    }
    case "restart": {
      s.hasRuntime = false;
      resetRuntime(s);
      break;
    }
    case "exit_plan": {
      const plan = a.plan.trim();
      if (plan === "") {
        out.errorKind = "invalid_args";
        break;
      }
      if (!s.enabled || (s.phase !== "plan" && s.phase !== "plan_review")) {
        out.errorKind = "capability_denied";
        break;
      }
      s.hasRuntime = true;
      s.pending = "plan_exit";
      s.pendingPlan = plan;
      s.pendingHandoff = a.handoff.trim();
      gwGate(s, []);
      break;
    }
    case "enter_plan": {
      const reason = a.reason.trim();
      if (reason === "") {
        out.errorKind = "invalid_args";
        break;
      }
      if (!s.enabled || s.phase !== "execute") {
        out.errorKind = "capability_denied";
        break;
      }
      s.hasRuntime = true;
      s.pending = "plan_enter";
      s.pendingReason = reason;
      s.pendingHandoff = a.handoff.trim();
      gwGate(s, []);
      break;
    }
    case "step": {
      out = { ...out, ...applyStep(s, a) };
      break;
    }
    case "settled": {
      out = { ...out, ...applySettled(s, a) };
      break;
    }
    case "before_turn": {
      const rule = applyBeforeTurn(s, a);
      out.plan = rule.plan;
      out.errorKind = rule.errorKind;
      break;
    }
    case "approval": {
      out.decision = applyApproval(s, a);
      break;
    }
    case "snapshot":
      break;
  }
  return out;
}

function sameStrings(got: string[] | null | undefined, want: string[], label: string): void {
  const g = got ?? [];
  expect(g.length, `${label}-length`).toEqual(want.length);
  for (let i = 0; i < want.length; i++) {
    expect(g[i] ?? "", `${label}-${i}`).toEqual(want[i]);
  }
}

function checkEvents(rep: Reply, s: State): void {
  const got = rep.events ?? [];
  expect(got.length, "event-count").toEqual(s.events.length);
  for (let i = 0; i < s.events.length; i++) {
    const g = got[i]!;
    const w = s.events[i]!;
    expect(g.session ?? "", `event-${i}-session`).toEqual(SESSION);
    expect(g.module ?? "", `event-${i}-module`).toEqual("orchestrator");
    expect(g.kind ?? "", `event-${i}-kind`).toEqual(w.kind);
    expect(g.reasonCode ?? "", `event-${i}-reason`).toEqual(w.reasonCode);
    expect(g.fromPhase ?? "", `event-${i}-from-phase`).toEqual(w.fromPhase);
    expect(g.toPhase ?? "", `event-${i}-to-phase`).toEqual(w.toPhase);
    expect(g.fromSlot ?? "", `event-${i}-from-slot`).toEqual(w.fromSlot);
    expect(g.toSlot ?? "", `event-${i}-to-slot`).toEqual(w.toSlot);
    expect(g.failureCount ?? 0, `event-${i}-failures`).toEqual(w.failureCount);
    expect(g.stepCount ?? 0, `event-${i}-steps`).toEqual(w.stepCount);
    expect(g.stepCadence ?? 0, `event-${i}-cadence`).toEqual(w.stepCadence);
    expect(g.targetTurnId ?? "", `event-${i}-turn`).toEqual(w.targetTurnId);
  }
}

function checkBase(rep: Reply, s: State): void {
  expect(rep.session.id, "session-id").toEqual(SESSION);
  expect(rep.session.orchestratorEnabled, "enabled").toEqual(s.enabled);
  expect(rep.session.phase, "phase").toEqual(s.phase);
  expect(rep.session.plannerSlot ?? "", "planner-slot").toEqual(s.plannerSlot);
  expect(rep.session.executorSlot ?? "", "executor-slot").toEqual(s.executorSlot);
  expect(rep.session.activePlan ?? "", "active-plan").toEqual(s.activePlan);
  expect(rep.session.invocationsSinceHandoff, "invocations").toEqual(s.invocations);
  expect(rep.session.consecutiveCmdFailures, "cmd-failures").toEqual(s.failures);
  expect(rep.softGate.active, "gate-active").toEqual(s.gateActive);
  expect(rep.softGate.kind ?? "", "gate-kind").toEqual(s.gateKind);
  expect(rep.gateway.gated, "gateway-gated").toEqual(s.gwGated);
  sameStrings(rep.gateway.allowed, s.gwAllowed, "gateway-allowed");
  expect(rep.gateway.gate, "gateway-gate").toEqual(s.gateCalls);
  expect(rep.gateway.clear, "gateway-clear").toEqual(s.clearCalls);
  expect(rep.gateway.notify, "gateway-notify").toEqual(s.notifyCalls);
  checkEvents(rep, s);
  sameStrings(rep.steerKinds, s.steers, "steer-kinds");
  expect(rep.exposeExit, "expose-exit").toEqual(s.enabled && (s.phase === "plan" || s.phase === "plan_review"));
  expect(rep.exposeEnter, "expose-enter").toEqual(s.enabled && s.phase === "execute");
}

function withSlots(a: Act, planner: string, executor: string): Act {
  return { ...a, plannerSlot: planner, executorSlot: executor };
}

export default test<Act, State, { orchestrator: typeof orchestrator }>({
  id: "orchestrator",
  description: "Planner/executor phase machine, soft gates, and approval interception",
  maxSteps: 42,
  hosts: { orchestrator },
  state: () => initState(),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    out.push(choice(withSlots(baseAct("enable"), "", "")));
    out.push(choice(withSlots(baseAct("enable"), "planner", "executor")));
    out.push(choice(withSlots(baseAct("enable"), "executor", "executor"), 1));
    out.push(choice(withSlots(baseAct("enable"), "planner", "planner"), 1));
    out.push(choice({ ...baseAct("disable") }, 1));
    out.push(choice({ ...baseAct("force_review") }, 1));
    out.push(choice({ ...baseAct("interject"), text: "focus on tests" }, 1));
    out.push(choice({ ...baseAct("interject"), text: "" }, 1));
    out.push(choice({ ...baseAct("reset_state") }, 1));
    out.push(choice({ ...baseAct("restart") }, 1));

    for (const plan of ["plan-a", "plan-b", ""]) {
      out.push(choice({ ...baseAct("exit_plan"), plan, handoff: plan === "plan-a" ? "brief-a" : "" }, plan === "" ? 1 : 2));
    }
    for (const reason of ["done", "blocked", ""]) {
      out.push(choice({ ...baseAct("enter_plan"), reason, handoff: reason === "done" ? "brief-done" : "" }, reason === "" ? 1 : 2));
    }

    // Steps: unique and duplicate item ids, counted and ignored kinds,
    // command successes/failures/probes, and compaction.
    out.push(choice({ ...baseAct("step"), kind: "tool_call", toolName: "shell", itemId: "t1" }, 2));
    out.push(choice({ ...baseAct("step"), kind: "tool_call", toolName: "shell", itemId: "t2" }, 2));
    out.push(choice({ ...baseAct("step"), kind: "tool_call", toolName: "shell", itemId: "t1" }, 1));
    out.push(choice({ ...baseAct("step"), kind: "file_change", itemId: "f1", changes: ["a.go"] }, 1));
    out.push(choice({ ...baseAct("step"), kind: "message", itemId: "m1" }, 1));
    out.push(choice({ ...baseAct("step"), kind: "control_tool", toolName: "plan_exit", itemId: "c1" }, 1));
    out.push(choice({ ...baseAct("step"), kind: "tool_call", toolName: "mcp__kong__plan_enter", itemId: "c2" }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd1", command: "go test ./...", exitCode: 0 }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd2", command: "go test ./...", exitCode: 1 }, 2));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd3", command: "go test ./...", exitCode: 2 }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd4", command: "go build ./...", exitCode: 1 }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd5", command: "grep -r foo .", exitCode: 1 }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd6", command: "go test ./...", exitCode: null, turnId: "turn-1" }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd1", command: "go test ./...", exitCode: 0 }, 1));
    out.push(choice({ ...baseAct("step"), kind: "command", toolName: "", itemId: "cmd7", command: "  go   test   ./...  ", exitCode: 1 }, 1));
    out.push(choice({ ...baseAct("step"), kind: "compaction", itemId: "cmp1" }, 1));
    out.push(choice({ ...baseAct("step"), kind: "compaction", itemId: "cmp1" }, 1));

    for (const status of ["completed", "failed", "interrupted"]) {
      out.push(choice({ ...baseAct("settled"), status, turnId: `turn-${status}` }, 2));
    }
    out.push(choice({ ...baseAct("settled"), status: "completed", signal: "plan_exit", payload: { plan: "payload-plan" }, turnId: "turn-px" }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", signal: "plan_exit", payload: null, turnId: "turn-px2" }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", signal: "plan_enter", payload: { reason: "payload-reason" }, turnId: "turn-pe" }, 1));
    out.push(choice({ ...baseAct("settled"), status: "completed", signal: "plan_enter", payload: null, turnId: "turn-pe2" }, 1));

    out.push(choice({ ...baseAct("before_turn"), isSchedulerTurn: true }, 2));
    out.push(choice({ ...baseAct("before_turn"), isSchedulerTurn: false }, 2));

    for (const name of ["plan_enter", "plan_exit", "mcp__kong__plan_enter", "shell"]) {
      out.push(choice({ ...baseAct("approval"), toolName: name, approvalKind: "commandExecution" }, 1));
    }
    out.push(choice({ ...baseAct("approval"), toolName: "shell", approvalKind: "fileChange", changes: ["a.go"] }, 1));
    out.push(choice({ ...baseAct("approval"), toolName: "ask", approvalKind: "userInput", isUserInput: true }, 1));
    out.push(choice({ ...baseAct("snapshot") }, 1));

    // Keep a couple of setup actions reachable in any phase.
    if (!s.enabled) out.push(choice(withSlots(baseAct("enable"), "", ""), 3));
    return out;
  },
  act: (w, a) => {
    w.state.pendingAct = a;
    w.hosts.orchestrator.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const a = s.pendingAct;
    s.pendingAct = null;
    const rep = raw as Reply;
    assert(a !== null, "pending-act", "reply without a pending action");
    const rule = apply(s, a!, rep);

    checkBase(rep, s);

    const wantErrorKind = rule.errorKind;
    const gotErrorKind = rep.errorKind ?? "";
    expect(gotErrorKind, "error-kind").toEqual(wantErrorKind);
    if (wantErrorKind !== "") {
      assert((rep.error ?? "") !== "", "error-text", `expected an error for ${a!.op}`);
    } else {
      expect(rep.error ?? "", "no-error").toEqual("");
    }

    switch (a!.op) {
      case "exit_plan":
      case "enter_plan": {
        if (wantErrorKind === "") {
          assert(rep.ack !== undefined && rep.ack !== null, "ack", "missing ack");
          expect(rep.ack!.accepted, "ack-accepted").toEqual(true);
          expect(rep.ack!.fromPhase, "ack-from").toEqual(a!.op === "exit_plan" ? s.phase : "execute");
          expect(rep.ack!.nextPhase, "ack-next").toEqual(a!.op === "exit_plan" ? "execute" : "plan_review");
        }
        break;
      }
      case "settled": {
        if (rule.action === null) {
          expect(rep.action?.kind ?? "", "action-kind-empty").toEqual("");
        } else {
          assert(rep.action !== undefined && rep.action !== null, "action", "missing settled action");
          expect(rep.action!.kind ?? "", "action-kind").toEqual(rule.action.kind);
          expect(rep.action!.tier ?? 0, "action-tier").toEqual(rule.action.tier);
          expect(rep.action!.guardPriority ?? 0, "action-priority").toEqual(rule.action.guardPriority);
          expect(rep.action!.stateSeq ?? 0, "action-state-seq").toEqual(rule.action.stateSeq);
          expect(rep.action!.nextPromptKind ?? "", "action-prompt").toEqual(rule.action.nextPromptKind);
          expect(rep.action!.profileId ?? "", "action-profile").toEqual(rule.action.profileId);
          expect(rep.action!.eventKind ?? "", "action-event").toEqual(rule.action.eventKind);
          expect(rep.action!.eventReason ?? "", "action-event-reason").toEqual(rule.action.eventReason);
          expect(rep.action!.eventFromPhase ?? "", "action-event-from").toEqual(rule.action.eventFromPhase);
          expect(rep.action!.eventToPhase ?? "", "action-event-to").toEqual(rule.action.eventToPhase);
          sameStrings(rep.action!.userTurnContexts, rule.action.userTurnContexts, "action-contexts");
        }
        break;
      }
      case "before_turn": {
        assert(rep.plan !== undefined && rep.plan !== null, "plan", "missing turn plan");
        expect(rep.plan!.profileId ?? "", "plan-profile").toEqual(rule.plan!.profileId);
        expect(rep.plan!.isSchedulerTurn ?? false, "plan-scheduler-turn").toEqual(rule.plan!.isSchedulerTurn);
        sameStrings(rep.plan!.appendKinds, rule.plan!.appendKinds, "plan-append");
        sameStrings(rep.plan!.userTurnKinds, rule.plan!.userTurnKinds, "plan-user-turns");
        sameStrings(rep.plan!.allowedTools, rule.plan!.allowedTools, "plan-tools");
        expect(rep.plan!.abortReason ?? "", "plan-abort").toEqual(rule.plan!.abortReason);
        expect(rep.plan!.abortAsPaused ?? false, "plan-abort-paused").toEqual(rule.plan!.abortAsPaused);
        break;
      }
      case "approval": {
        expect(rep.decision?.action ?? "", "decision").toEqual(rule.decision);
        if (rule.decision !== "") {
          expect(rep.decision?.handledBy ?? "", "decision-handler").toEqual("orchestrator");
        }
        break;
      }
      default:
        break;
    }
  },
  check: (w) => {
    const rep = w.snapshots.orchestrator as unknown as Reply;
    checkBase(rep, w.state);
  },
});
