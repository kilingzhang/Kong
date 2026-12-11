// Model test for session search rollout indexing.
//
// The daemon ingests Codex rollout files incrementally: each refresh parses
// only the bytes appended since the last one, and the parse state is rebuilt
// from the saved segment cursor. The model asserts the same rollout produces
// the same outline whether it is ingested in one pass or across an append
// boundary, and that every user prompt stays searchable.
import { assert, expect, g, generated, host, knownBug, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Variant = "turn" | "local";

interface Act {
  op: "resume";
  variant: Variant;
}

interface RawTurn {
  turnID?: string;
  user?: string;
  reply?: string;
}

interface Reply {
  incremental?: RawTurn[];
  control?: RawTurn[];
  incrementalHits?: string[];
  controlHits?: string[];
  error?: string;
}

interface State {
  pending: Variant | null;
}

const sessionSearchHost = host<BridgeProc, Act, Record<string, never>, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "sessionsearch"),
  act: (app, action) => app.request(action.op, action),
  observe: async () => ({}),
  close: (app) => app.close(),
});

function users(turns: RawTurn[] | undefined): string[] {
  return (turns ?? []).map((t) => t.user ?? "").filter((u) => u !== "");
}

export default test<Act, State, { search: typeof sessionSearchHost }>({
  id: "sessionsearch-resume-index",
  maxSteps: 8,
  hosts: { search: sessionSearchHost },
  state: () => ({ pending: null }),
  choices(): Choice<Act>[] {
    return [
      generated<Act>(
        "resume",
        g.object({
          op: g.constant("resume"),
          variant: g.element<Variant>(["turn", "local"]),
        }),
        1,
      ),
    ];
  },
  act(w, action) {
    w.state.pending = action.variant;
    w.hosts.search.send(action);
  },
  reply(w, _sent, raw) {
    const r = raw as Reply;
    const variant = w.state.pending;
    if (variant === null) return;
    assert(!r.error, "op-error", `${variant}: ${r.error ?? ""}`);

    const controlUsers = users(r.control);
    const incrementalUsers = users(r.incremental);
    expect(controlUsers, "control-users").toEqual(["alpha", "beta"]);
    expect(r.controlHits ?? [], "control-hits").toEqual(["s1"]);

    // The outline must not depend on where the ingest boundary fell.
    if (incrementalUsers.join("\u0000") !== controlUsers.join("\u0000")) {
      knownBug("sessionsearch-resume-drops-user-prompt");
    }
    expect(incrementalUsers, "incremental-users").toEqual(controlUsers);
    if ((r.incrementalHits ?? []).length === 0) {
      knownBug("sessionsearch-resume-drops-user-prompt");
    }
    expect(r.incrementalHits ?? [], "incremental-search").toEqual(["s1"]);
    w.state.pending = null;
  },
  check() {},
});
