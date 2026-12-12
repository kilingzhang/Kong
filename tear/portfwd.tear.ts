// Model test for internal/transport/portfwd.ListenerManager: on-demand
// loopback listeners, duplicate/invalid rule rejection, sorted rule listing,
// per-rule and total stream counters, stream slot release after a failed
// tunnel dial, and teardown by close/close_all.
//
// The bridge owns a real manager whose tunnel dialer reaches a loopback echo
// server, so a successful connect must observe the echo, a failed dial must
// observe EOF, and every completed stream must leave zero active streams.
// Rules are checked by ID, target, and total stream count after every step.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Op = "open" | "close" | "close_all" | "connect" | "fail_dials" | "snapshot";

interface Act {
  op: Op;
  ruleId: string;
  localBind: string;
  targetHost: string;
  targetPort: number;
  payload: string;
  failDials: boolean;
}

interface RuleView {
  ruleId: string;
  localAddr: string;
  targetHost: string;
  targetPort: number;
  activeStreams: number;
  totalStreams: number;
}

interface Reply {
  rules: RuleView[];
  active: number;
  rule?: RuleView;
  data?: string;
  error?: string;
}

interface Observed {
  rules: RuleView[];
  active: number;
}

interface Rule {
  targetPort: number;
  total: number;
}

interface Pending {
  op: Op;
  ruleId: string;
  exists: boolean;
  valid: boolean;
  expectedPort: number;
  expectedHost: string;
  auto: boolean;
  failDials: boolean;
  payload: string;
  priorTotal: number;
  priorIDs: string[];
}

interface State {
  rules: Record<string, Rule>;
  failDials: boolean;
  pending: Pending | null;
  connects: number;
}

const factoryIds = ["r0", "r1", "r2"];
const validHosts = ["127.0.0.1", "localhost", ""];
const validBinds = ["127.0.0.1:0", ":0", "localhost:0"];

const portfwd = host<BridgeProc, Act, Observed, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "portfwd"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function normHost(host: string): string {
  const h = host.trim();
  return h === "" ? "127.0.0.1" : h;
}

function idsOf(rules: RuleView[]): string[] {
  return rules.map((r) => r.ruleId);
}

function sameSet(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  const sa = a.slice().sort();
  const sb = b.slice().sort();
  return sa.every((v, i) => v === sb[i]);
}

function sortedAscending(rules: RuleView[]): boolean {
  for (let i = 1; i < rules.length; i++) {
    if (!(rules[i - 1]!.ruleId < rules[i]!.ruleId)) return false;
  }
  return true;
}

function expectRuleState(rep: Reply, s: State, label: string): void {
  assert(sortedAscending(rep.rules), "rules-sorted", `${label}: rule list is not sorted by id`);
  assert(sameSet(idsOf(rep.rules), Object.keys(s.rules)), "rules-set", `${label}: rule ids diverged`);
  for (const view of rep.rules) {
    const want = s.rules[view.ruleId];
    assert(want !== undefined, "rules-set", `${label}: unexpected rule ${view.ruleId}`);
    expect(view.targetPort, label).toEqual(want!.targetPort);
    expect(view.totalStreams, label).toEqual(want!.total);
    expect(view.activeStreams, label).toEqual(0);
    assert(view.localAddr.startsWith("127.0.0.1:"), "local-loopback", `${label}: ${view.ruleId} bound ${view.localAddr}`);
  }
  expect(rep.active, label).toEqual(0);
}

export default test<Act, State, { portfwd: typeof portfwd }>({
  id: "portfwd",
  description: "ListenerManager rule lifecycle, listing, and stream accounting",
  maxSteps: 34,
  hosts: { portfwd },
  state: () => ({ rules: {}, failDials: false, pending: null, connects: 0 }),
  choices: (w) => {
    const out: Choice<Act>[] = [];
    const open = (ruleId: string, localBind: string, targetHost: string, targetPort: number): Act => ({
      op: "open",
      ruleId,
      localBind,
      targetHost,
      targetPort,
      payload: "",
      failDials: false,
    });
    for (const id of factoryIds) {
      out.push(choice(open(id, "127.0.0.1:0", "", 9)));
      out.push(choice(open(id, ":0", "localhost", 22), 1));
      out.push(choice(open(id, "0.0.0.0:0", "", 9), 1)); // invalid bind, must be refused
      out.push(choice(open(id, "127.0.0.1:0", "", 0), 1)); // invalid target port, refused
    }
    // A generated id is legal and must not collide with an existing rule.
    out.push(choice(open("", ":0", "", 80), 1));
    out.push(choice(open("", "localhost:0", "127.0.0.1", 443), 1));
    out.push(choice({ op: "close_all", ruleId: "", localBind: "", targetHost: "", targetPort: 0, payload: "", failDials: false }, 1));
    out.push(choice({ op: "fail_dials", ruleId: "", localBind: "", targetHost: "", targetPort: 0, payload: "", failDials: true }, 1));
    out.push(choice({ op: "fail_dials", ruleId: "", localBind: "", targetHost: "", targetPort: 0, payload: "", failDials: false }, 1));
    out.push(choice({ op: "snapshot", ruleId: "", localBind: "", targetHost: "", targetPort: 0, payload: "", failDials: false }, 1));
    for (const id of Object.keys(w.state.rules)) {
      const base = { op: "close" as Op, ruleId: id, localBind: "", targetHost: "", targetPort: 0, payload: "", failDials: false };
      out.push(choice(base));
      out.push(choice({ ...base, op: "connect", payload: "ping" }));
      out.push(choice({ ...base, op: "connect", payload: "pong-42" }, 1));
    }
    out.push(choice({ op: "close", ruleId: "ghost", localBind: "", targetHost: "", targetPort: 0, payload: "", failDials: false }, 1));
    out.push(choice({ op: "connect", ruleId: "ghost", localBind: "", targetHost: "", targetPort: 0, payload: "ping", failDials: false }, 1));
    return out;
  },
  act: (w, a) => {
    const s = w.state;
    const id = a.ruleId.trim();
    switch (a.op) {
      case "open": {
        const auto = id === "";
        const exists = !auto && s.rules[id] !== undefined;
        const validBind = a.localBind !== "0.0.0.0:0";
        const validPort = a.targetPort >= 1 && a.targetPort <= 65535;
        s.pending = {
          op: "open",
          ruleId: id,
          exists,
          valid: validBind && validPort,
          expectedPort: a.targetPort,
          expectedHost: normHost(a.targetHost),
          auto,
          failDials: false,
          payload: "",
          priorTotal: 0,
          priorIDs: Object.keys(s.rules),
        };
        break;
      }
      case "close": {
        s.pending = {
          op: "close",
          ruleId: id,
          exists: s.rules[id] !== undefined,
          valid: true,
          expectedPort: 0,
          expectedHost: "",
          auto: false,
          failDials: false,
          payload: "",
          priorTotal: 0,
          priorIDs: Object.keys(s.rules),
        };
        break;
      }
      case "close_all":
        s.pending = {
          op: "close_all",
          ruleId: "",
          exists: true,
          valid: true,
          expectedPort: 0,
          expectedHost: "",
          auto: false,
          failDials: false,
          payload: "",
          priorTotal: 0,
          priorIDs: Object.keys(s.rules),
        };
        break;
      case "connect": {
        const rule = s.rules[id];
        s.pending = {
          op: "connect",
          ruleId: id,
          exists: rule !== undefined,
          valid: true,
          expectedPort: 0,
          expectedHost: "",
          auto: false,
          failDials: s.failDials,
          payload: a.payload,
          priorTotal: rule?.total ?? 0,
          priorIDs: Object.keys(s.rules),
        };
        break;
      }
      case "fail_dials":
        s.pending = {
          op: "fail_dials",
          ruleId: "",
          exists: true,
          valid: true,
          expectedPort: 0,
          expectedHost: "",
          auto: false,
          failDials: a.failDials,
          payload: "",
          priorTotal: 0,
          priorIDs: Object.keys(s.rules),
        };
        break;
      case "snapshot":
        s.pending = {
          op: "snapshot",
          ruleId: "",
          exists: true,
          valid: true,
          expectedPort: 0,
          expectedHost: "",
          auto: false,
          failDials: s.failDials,
          payload: "",
          priorTotal: 0,
          priorIDs: Object.keys(s.rules),
        };
        break;
    }
    w.hosts.portfwd.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const p = s.pending;
    s.pending = null;
    assert(p !== null, "reply-pending", "reply without a pending action");
    const rep = raw as Reply;
    switch (p!.op) {
      case "open": {
        if (!p!.valid || p!.exists) {
          assert((rep.error ?? "") !== "", "open-refused", "invalid or duplicate open was not refused");
          assert(sameSet(idsOf(rep.rules), p!.priorIDs), "open-refused", "refused open changed the rule list");
          break;
        }
        expect(rep.error ?? "", "open-ok").toEqual("");
        assert(rep.rule !== undefined, "open-ok", "successful open did not return a status");
        const view = rep.rule!;
        assert(view.ruleId !== "", "open-id", "opened rule has an empty id");
        assert(s.rules[view.ruleId] === undefined, "open-id", "opened rule reused a live id");
        if (!p!.auto) expect(view.ruleId, "open-id").toEqual(p!.ruleId);
        expect(view.targetPort, "open-target").toEqual(p!.expectedPort);
        expect(view.targetHost, "open-target").toEqual(p!.expectedHost);
        expect(view.totalStreams, "open-counter").toEqual(0);
        s.rules[view.ruleId] = { targetPort: view.targetPort, total: 0 };
        break;
      }
      case "close": {
        if (!p!.exists) {
          assert((rep.error ?? "") !== "", "close-unknown", "closing an unknown rule was not refused");
          assert(sameSet(idsOf(rep.rules), p!.priorIDs), "close-unknown", "refused close changed the rule list");
          break;
        }
        expect(rep.error ?? "", "close-ok").toEqual("");
        assert(s.rules[p!.ruleId] !== undefined, "close-ok", "closed rule was not tracked");
        delete s.rules[p!.ruleId];
        break;
      }
      case "connect": {
        if (!p!.exists) {
          assert((rep.error ?? "") !== "", "connect-unknown", "connecting to an unknown rule was not refused");
          assert(sameSet(idsOf(rep.rules), p!.priorIDs), "connect-unknown", "refused connect changed the rule list");
          break;
        }
        expect(rep.error ?? "", "connect-ok").toEqual("");
        expect(rep.data ?? "", p!.failDials ? "connect-eof" : "connect-echo").toEqual(
          p!.failDials ? "" : `echo:${p!.payload}`,
        );
        const rule = s.rules[p!.ruleId]!;
        rule.total = p!.priorTotal + 1;
        s.connects++;
        break;
      }
      case "close_all":
        expect(rep.error ?? "", "close-all").toEqual("");
        s.rules = {};
        break;
      case "fail_dials":
        expect(rep.error ?? "", "fail-dials").toEqual("");
        assert(sameSet(idsOf(rep.rules), p!.priorIDs), "fail-dials", "toggling dial failure changed the rule list");
        s.failDials = p!.failDials;
        break;
      case "snapshot":
        break;
    }
    expectRuleState(rep, s, p!.op);
  },
  check: (w) => {
    const live = w.snapshots.portfwd;
    const ids = Object.keys(w.state.rules);
    assert(live !== undefined, "observe", "missing portfwd snapshot");
    assert(sortedAscending(live!.rules), "rules-sorted", "observed rule list is not sorted");
    assert(sameSet(idsOf(live!.rules), ids), "rules-set", "observed rules diverged from the model");
    for (const view of live!.rules) {
      const want = w.state.rules[view.ruleId];
      assert(want !== undefined, "rules-set", `unexpected observed rule ${view.ruleId}`);
      expect(view.targetPort, "observe-target").toEqual(want!.targetPort);
      expect(view.totalStreams, "observe-total").toEqual(want!.total);
      expect(view.activeStreams, "observe-active").toEqual(0);
    }
    expect(live!.active, "observe-active").toEqual(0);
  },
});
