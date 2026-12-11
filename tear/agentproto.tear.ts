// Model test for the system event prompt envelope.
//
// Automated prompts are wrapped in <kong_system_event> so the live stream,
// history hydration and title derivation can recognize them. Format must
// sanitize and canonicalize the headers, and Parse must recover exactly the
// envelope Format wrote, for any content the body may carry.
import { assert, expect, g, generated, host, knownBug, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const OPEN = "<kong_system_event>";
const CLOSE = "</kong_system_event>";

const KINDS = ["", "scheduler_relay", "session_wake", "session_message", "a\nb", " a:b ", "x\r\ny"];
const HEADERS = ["", "running", " hello ", "a\nb", "a:b:c", "x\r", "  "];
const BODIES = [
  "",
  "hello",
  "a\nb",
  "  padded  ",
  "<kong_system_event>",
  "kind: fake",
  "line\n</kong_system_event>\ntail",
  "</kong_system_event>",
  "x</kong_system_event>y",
  "*** End of File",
  "trail\r\n",
];
// Multi-event content avoids the close-tag case on purpose; the single-event
// model covers that hazard.
const SAFE_BODIES = ["", "hello", "a\nb", "  padded  ", "<kong_system_event>", "kind: fake"];

interface Act {
  op: "roundtrip" | "multi";
  kindIdx: number;
  statusIdx: number;
  titleIdx: number;
  sourceIdx: number;
  detailIdx: number;
  bodyIdx: number;
  secondBodyIdx: number;
}

interface Env {
  Kind?: string;
  Status?: string;
  Title?: string;
  SourceSessionID?: string;
  Detail?: string;
  Body?: string;
}

interface Reply {
  formatted?: string;
  parsedOK?: boolean;
  parsed?: Env;
  parsedAll?: Env[];
  count?: number;
  is?: boolean;
  error?: string;
}

interface Pending {
  op: Act["op"];
  first: Env;
  second: Env | null;
}

interface State {
  pending: Pending | null;
}

const agentprotoHost = host<BridgeProc, Act, Record<string, never>, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "agentproto"),
  act: (app, action) => app.request(action.op, action),
  observe: async () => ({}),
  close: (app) => app.close(),
});

function sanitize(v: string): string {
  return v.replace(/\r/g, " ").replace(/\n/g, " ").trim();
}

function normalize(ev: Env): Env {
  return {
    Kind: sanitize(ev.Kind ?? "") || "scheduler_relay",
    Status: sanitize(ev.Status ?? ""),
    Title: sanitize(ev.Title ?? ""),
    SourceSessionID: sanitize(ev.SourceSessionID ?? ""),
    Detail: sanitize(ev.Detail ?? ""),
    Body: (ev.Body ?? "").trim(),
  };
}

// hazard reports a body that carries the envelope close marker at the start
// of a line, which the strict parser currently treats as the end of the block.
function hazard(body: string): boolean {
  const b = body.trim();
  return b === CLOSE || b.includes("\n" + CLOSE);
}

export default test<Act, State, { proto: typeof agentprotoHost }>({
  id: "agentproto-system-event",
  maxSteps: 20,
  hosts: { proto: agentprotoHost },
  state: () => ({ pending: null }),
  choices(): Choice<Act>[] {
    const base = {
      kindIdx: g.constant(0),
      statusIdx: g.constant(0),
      titleIdx: g.constant(0),
      sourceIdx: g.constant(0),
      detailIdx: g.constant(0),
      bodyIdx: g.constant(0),
      secondBodyIdx: g.constant(0),
    };
    return [
      generated<Act>(
        "roundtrip",
        g.object({
          ...base,
          op: g.constant("roundtrip"),
          kindIdx: g.int(0, KINDS.length - 1),
          statusIdx: g.int(0, HEADERS.length - 1),
          titleIdx: g.int(0, HEADERS.length - 1),
          sourceIdx: g.int(0, HEADERS.length - 1),
          detailIdx: g.int(0, HEADERS.length - 1),
          bodyIdx: g.int(0, BODIES.length - 1),
        }),
        8,
      ),
      generated<Act>(
        "multi",
        g.object({
          ...base,
          op: g.constant("multi"),
          kindIdx: g.int(0, KINDS.length - 1),
          statusIdx: g.int(0, HEADERS.length - 1),
          titleIdx: g.int(0, HEADERS.length - 1),
          sourceIdx: g.int(0, HEADERS.length - 1),
          detailIdx: g.int(0, HEADERS.length - 1),
          bodyIdx: g.int(0, SAFE_BODIES.length - 1),
          secondBodyIdx: g.int(0, SAFE_BODIES.length - 1),
        }),
        4,
      ),
    ];
  },
  act(w, action) {
    const status = HEADERS[action.statusIdx % HEADERS.length]!;
    const title = HEADERS[action.titleIdx % HEADERS.length]!;
    const source = HEADERS[action.sourceIdx % HEADERS.length]!;
    const detail = HEADERS[action.detailIdx % HEADERS.length]!;
    if (action.op === "multi") {
      const first: Env = {
        Kind: KINDS[action.kindIdx % KINDS.length]!,
        Status: status,
        Title: title,
        SourceSessionID: source,
        Detail: detail,
        Body: SAFE_BODIES[action.bodyIdx % SAFE_BODIES.length]!,
      };
      const second: Env = {
        Kind: "session_wake",
        Body: SAFE_BODIES[action.secondBodyIdx % SAFE_BODIES.length]!,
      };
      w.state.pending = { op: "multi", first, second };
      w.hosts.proto.send({ op: "multi", evs: [first, second] });
      return;
    }
    const first: Env = {
      Kind: KINDS[action.kindIdx % KINDS.length]!,
      Status: status,
      Title: title,
      SourceSessionID: source,
      Detail: detail,
      Body: BODIES[action.bodyIdx % BODIES.length]!,
    };
    w.state.pending = { op: "roundtrip", first, second: null };
    w.hosts.proto.send({ op: "roundtrip", ev: first });
  },
  reply(w, _sent, raw) {
    const r = raw as Reply;
    const p = w.state.pending;
    if (p === null) return;
    assert(!r.error, "op-error", `${p.op}: ${r.error ?? ""}`);
    const formatted = r.formatted ?? "";
    assert(formatted.startsWith(OPEN + "\n"), "format-open", `missing open tag: ${formatted}`);
    assert(formatted.endsWith("\n" + CLOSE), "format-close", `missing close tag: ${formatted}`);

    const wantFirst = normalize(p.first);
    if (p.op === "multi") {
      const wantSecond = normalize(p.second!);
      expect(!!r.parsedOK, "multi-ok").toEqual(true);
      expect(r.count ?? 0, "multi-count").toEqual(2);
      const parsed = (r.parsedAll ?? []).map(normalize);
      expect(parsed, "multi-first").toEqual([wantFirst, wantSecond]);
      w.state.pending = null;
      return;
    }

    const body = p.first.Body ?? "";
    if (hazard(body)) {
      // A body carrying the close marker must still round-trip instead of
      // being mistaken for the end of the envelope.
      if (!r.parsedOK) knownBug("system-event-close-tag-in-body");
      expect(!!r.parsedOK, "hazard-parsed-ok").toEqual(true);
      expect(normalize(r.parsed ?? {}), "hazard-parsed").toEqual(wantFirst);
    } else {
      expect(!!r.parsedOK, "parsed-ok").toEqual(true);
      expect(r.count ?? 0, "parsed-count").toEqual(1);
      expect(!!r.is, "parsed-is").toEqual(true);
      expect(normalize(r.parsed ?? {}), "parsed").toEqual(wantFirst);
    }
    w.state.pending = null;
  },
  check() {},
});
