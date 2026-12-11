// Model test for agentsvc.BinaryOpTracker, the state machine behind provider
// CLI install/update/check/remove. It drives begin, progress, finish, cancel
// and reset actions and checks that stale op ids never mutate state, cancel is
// idempotent, and every finish path lands in the phase its contract promises.
import { assert, choice, expect, g, generated, host, knownBug, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type TermVariant = "plain" | "cancel_ctx" | "err_canceled" | "deadline_no_detail" | "deadline_with_detail";

interface Act {
  op:
    | "begin"
    | "begin_sync"
    | "update_phase"
    | "update_total"
    | "update_progress"
    | "finish_success"
    | "finish_err"
    | "mark_adopted"
    | "complete_check"
    | "fail"
    | "clear_cancel"
    | "take_cancel"
    | "cancel"
    | "reset_idle"
    | "reset_failed_to_idle";
  opID?: string;
  phase?: string;
  target?: string;
  detail?: string;
  total?: number;
  downloaded?: number;
  finalBytes?: number;
  variant?: TermVariant;
  kind?: string;
  timeoutDetail?: string;
  cancelDetail?: string;
}

interface TrackerSnap {
  phase: string;
  effectivePhase: string;
  operationID: string;
  targetVersion: string;
  downloaded: number;
  totalBytes: number;
  progressLine: string;
  errorKind: string;
  errorDetail: string;
  hasCancel: boolean;
  isActive: boolean;
}

interface BinopReply {
  opID?: string;
  ok?: boolean;
  returned?: boolean;
  error?: { kind: string; detail: string } | null;
  snapshot: TrackerSnap;
}

interface State {
  current: string;
  last: { action: Act; before: TrackerSnap } | null;
}

const activePhases = ["downloading", "extracting", "verifying", "updating", "checking", "removing"];
const isActivePhase = (phase: string): boolean => activePhases.includes(phase);

const binop = host<BridgeProc, Act, BinopReply, TrackerSnap>({
  open: () => BridgeProc.start(bridgeBin(), "binop"),
  act: (app, action) => app.request(action.op, action),
  observe: async (app) => (await app.request("snapshot")).snapshot,
  close: (app) => app.close(),
});

const chars = { charset: "alphanumeric" as const, minLen: 0, maxLen: 6 };

function fields(s: TrackerSnap) {
  return {
    phase: s.phase,
    operationID: s.operationID,
    targetVersion: s.targetVersion,
    downloaded: s.downloaded,
    totalBytes: s.totalBytes,
    progressLine: s.progressLine,
    errorKind: s.errorKind,
    errorDetail: s.errorDetail,
    hasCancel: s.hasCancel,
  };
}

export default test<Act, State, { binop: typeof binop }>({
  id: "binary-op-tracker",
  maxSteps: 12,
  hosts: { binop },
  state: () => ({ current: "", last: null }),
  choices(w): Choice<Act>[] {
    const id = w.state.current === "" ? "stale" : w.state.current;
    const opIDs = g.element([id, "stale"]);
    return [
      generated<Act>(
        "begin",
        g.object({
          op: g.constant("begin"),
          phase: g.element(["downloading", "updating"]),
          target: g.string(chars),
          total: g.int(0, 1000),
        }),
        3,
      ),
      generated<Act>(
        "begin-sync",
        g.object({
          op: g.constant("begin_sync"),
          phase: g.element(["checking", "removing"]),
          detail: g.string(chars),
        }),
        1,
      ),
      generated<Act>(
        "update-phase",
        g.object({
          op: g.constant("update_phase"),
          opID: opIDs,
          phase: g.element(["extracting", "verifying", "downloading", "updating", "succeeded", "failed", "idle"]),
          detail: g.string(chars),
        }),
        2,
      ),
      generated<Act>(
        "update-total",
        g.object({ op: g.constant("update_total"), opID: opIDs, total: g.int(0, 5000) }),
        1,
      ),
      generated<Act>(
        "update-progress",
        g.object({
          op: g.constant("update_progress"),
          opID: opIDs,
          downloaded: g.int(0, 5000),
          total: g.int(0, 5000),
        }),
        2,
      ),
      generated<Act>(
        "finish-success",
        g.object({ op: g.constant("finish_success"), opID: opIDs, finalBytes: g.int(0, 5000) }),
        2,
      ),
      generated<Act>(
        "finish-err",
        g.object({
          op: g.constant("finish_err"),
          opID: opIDs,
          variant: g.element<TermVariant>([
            "plain",
            "cancel_ctx",
            "err_canceled",
            "deadline_no_detail",
            "deadline_with_detail",
          ]),
          kind: g.element(["install_failed", "update_command_failed"]),
          detail: g.string(chars),
          timeoutDetail: g.string(chars),
          cancelDetail: g.string(chars),
        }),
        3,
      ),
      generated<Act>(
        "cancel",
        g.object({
          op: g.constant("cancel"),
          opID: g.element([id, "stale", ""]),
          cancelDetail: g.string(chars),
        }),
        2,
      ),
      generated<Act>("take-cancel", g.object({ op: g.constant("take_cancel") }), 1),
      generated<Act>("clear-cancel", g.object({ op: g.constant("clear_cancel"), opID: opIDs }), 1),
      generated<Act>(
        "mark-adopted",
        g.object({ op: g.constant("mark_adopted") }),
        1,
      ),
      generated<Act>("complete-check", g.object({ op: g.constant("complete_check") }), 1),
      generated<Act>(
        "fail",
        g.object({ op: g.constant("fail"), kind: g.string(chars), detail: g.string(chars) }),
        1,
      ),
      generated<Act>("reset-idle", g.object({ op: g.constant("reset_idle") }), 1),
      generated<Act>("reset-failed-to-idle", g.object({ op: g.constant("reset_failed_to_idle") }), 1),
    ];
  },
  act(w, a) {
    // A deadline without a display string is the shape the codex and
    // antigravity install/update paths actually build.
    const sent = a.variant === "deadline_no_detail" ? { ...a, timeoutDetail: "" } : a;
    w.state.last = { action: sent, before: w.snapshots.binop };
    w.hosts.binop.send(sent);
  },
  reply(w, sent, reply) {
    const out = reply as BinopReply | undefined;
    if (sent.action.op === "begin" && out?.opID) {
      w.state.current = out.opID;
    }
  },
  check(w) {
    const last = w.state.last;
    if (!last) return;
    const a = last.action;
    const before = last.before;
    const after = w.snapshots.binop;
    const currentAtStart = before.operationID;
    const addressed = a.opID ?? "";
    const isCurrent = addressed !== "" && addressed === currentAtStart;
    const active = isActivePhase(before.phase);
    const unchanged = () => expect(fields(after), "stale-unchanged").toEqual(fields(before));

    switch (a.op) {
      case "begin": {
        assert(after.operationID !== "", "begin-opid", "Begin must assign an operation id");
        expect(after.phase, "begin-phase").toEqual(a.phase ?? "");
        expect(after.downloaded, "begin-progress-reset").toEqual(0);
        expect(after.totalBytes, "begin-total").toEqual(a.total ?? 0);
        expect(after.targetVersion, "begin-target").toEqual((a.target ?? "").trim());
        expect(after.errorKind, "begin-error-reset").toEqual("");
        expect(after.errorDetail, "begin-error-reset").toEqual("");
        expect(after.hasCancel, "begin-cancel").toEqual(true);
        return;
      }
      case "begin_sync": {
        expect(after.phase, "sync-phase").toEqual(a.phase ?? "");
        expect(after.progressLine, "sync-progress").toEqual(a.detail ?? "");
        expect(after.errorKind, "sync-error-reset").toEqual("");
        expect(after.errorDetail, "sync-error-reset").toEqual("");
        expect(after.operationID, "sync-opid").toEqual(before.operationID);
        expect(after.downloaded, "sync-bytes").toEqual(before.downloaded);
        expect(after.totalBytes, "sync-bytes").toEqual(before.totalBytes);
        return;
      }
      case "update_total": {
        if (!isCurrent) unchanged();
        return;
      }
      case "update_phase":
      case "update_progress":
      case "finish_success":
      case "finish_err": {
        if (!isCurrent || !active) {
          // Stale ids and cancelled operations must never move. Terminal
          // phases other than cancelled are left unconstrained here.
          if (!isCurrent || before.phase === "cancelled") unchanged();
          return;
        }
        if (a.op === "update_phase") {
          expect(after.phase, "update-phase").toEqual(a.phase ?? "");
          if ((a.detail ?? "") !== "") {
            expect(after.progressLine, "update-phase-progress").toEqual(a.detail);
          }
          return;
        }
        if (a.op === "update_progress") {
          expect(after.downloaded, "update-progress").toEqual(a.downloaded ?? 0);
          if ((a.total ?? 0) > 0) expect(after.totalBytes, "update-progress-total").toEqual(a.total);
          return;
        }
        if (a.op === "finish_success") {
          expect(after.phase, "finish-success-phase").toEqual("succeeded");
          expect(after.progressLine, "finish-success-progress").toEqual("");
          expect(after.errorKind, "finish-success-error").toEqual("");
          const final = a.finalBytes ?? 0;
          if (final > 0) {
            expect(after.downloaded, "finish-success-bytes").toEqual(final);
            expect(after.totalBytes, "finish-success-bytes").toEqual(final);
          }
          return;
        }
        const kind = a.kind ?? "";
        const detail = a.detail ?? "";
        switch (a.variant) {
          case "plain":
            expect(after.phase, "finish-err-plain").toEqual("failed");
            expect(after.errorKind, "finish-err-plain-kind").toEqual(kind);
            expect(after.errorDetail, "finish-err-plain-detail").toEqual(detail);
            break;
          case "cancel_ctx":
          case "err_canceled":
            expect(after.phase, "finish-err-cancel").toEqual("cancelled");
            expect(after.errorKind, "finish-err-cancel-kind").toEqual("cancelled");
            expect(after.errorDetail, "finish-err-cancel-detail").toEqual(a.cancelDetail ?? "");
            break;
          case "deadline_with_detail":
            expect(after.phase, "finish-err-deadline").toEqual("failed");
            expect(after.errorKind, "finish-err-deadline-kind").toEqual(kind);
            expect(after.errorDetail, "finish-err-deadline-detail").toEqual(a.timeoutDetail ?? "");
            break;
          case "deadline_no_detail":
            // FinishErr documents "failed (including deadline exceeded)": a
            // deadline without a display string is still a failure, never a
            // user cancellation.
            if (after.phase !== "failed") {
              knownBug("deadline-timeout-reported-as-cancel");
            }
            expect(after.phase, "finish-err-deadline-nodetail").toEqual("failed");
            expect(after.errorKind, "finish-err-deadline-nodetail-kind").toEqual(kind);
            expect(after.errorDetail, "finish-err-deadline-nodetail-detail").toEqual(detail);
            break;
        }
        return;
      }
      case "cancel": {
        if (before.isActive) {
          if (addressed === "" || isCurrent) {
            expect(after.phase, "cancel-phase").toEqual("cancelled");
            expect(after.errorKind, "cancel-kind").toEqual("cancelled");
            expect(after.errorDetail, "cancel-detail").toEqual(a.cancelDetail ?? "");
            expect(after.progressLine, "cancel-progress").toEqual("");
            expect(after.hasCancel, "cancel-handle").toEqual(false);
          } else {
            unchanged();
          }
        } else {
          unchanged();
        }
        return;
      }
      case "take_cancel": {
        expect(after.hasCancel, "take-cancel").toEqual(false);
        expect(after.phase, "take-cancel-phase").toEqual(before.phase);
        return;
      }
      case "clear_cancel": {
        if (addressed === currentAtStart) {
          expect(after.hasCancel, "clear-cancel").toEqual(false);
          expect(after.phase, "clear-cancel-phase").toEqual(before.phase);
        } else {
          unchanged();
        }
        return;
      }
      case "mark_adopted": {
        expect(after.phase, "adopted-phase").toEqual("succeeded");
        expect(after.operationID, "adopted-opid").toEqual("");
        expect(after.downloaded, "adopted-bytes").toEqual(0);
        expect(after.totalBytes, "adopted-bytes").toEqual(0);
        expect(after.progressLine, "adopted-progress").toEqual("");
        expect(after.errorKind, "adopted-error").toEqual("");
        return;
      }
      case "complete_check": {
        expect(after.phase, "check-idle").toEqual("idle");
        expect(after.errorKind, "check-error").toEqual("");
        expect(after.errorDetail, "check-error").toEqual("");
        expect(after.operationID, "check-opid").toEqual(before.operationID);
        return;
      }
      case "fail": {
        expect(after.phase, "fail-phase").toEqual("failed");
        expect(after.progressLine, "fail-progress").toEqual("");
        expect(after.errorKind, "fail-kind").toEqual(a.kind ?? "");
        expect(after.errorDetail, "fail-detail").toEqual(a.detail ?? "");
        return;
      }
      case "reset_idle": {
        expect(after.phase, "reset-idle").toEqual("idle");
        expect(after.operationID, "reset-idle-opid").toEqual("");
        expect(after.targetVersion, "reset-idle-target").toEqual("");
        expect(after.downloaded, "reset-idle-bytes").toEqual(0);
        expect(after.totalBytes, "reset-idle-bytes").toEqual(0);
        expect(after.progressLine, "reset-idle-progress").toEqual("");
        expect(after.errorKind, "reset-idle-error").toEqual("");
        return;
      }
      case "reset_failed_to_idle": {
        if (before.phase === "failed") {
          expect(after.phase, "reset-failed").toEqual("idle");
          expect(after.errorKind, "reset-failed-error").toEqual("");
          expect(after.errorDetail, "reset-failed-error").toEqual("");
        } else {
          unchanged();
        }
        return;
      }
    }
  },
});
