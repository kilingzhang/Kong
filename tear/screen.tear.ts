// Model test for agentproto.TerminalOutputScreenState, the incremental screen
// reducer applied to command output that contains carriage returns or ANSI
// escapes. It checks that writing the same bytes in chunks produces the same
// screen as writing them at once, that the screen stays bounded, and that no
// control characters leak into the visible text.
import { assert, choice, expect, g, generated, host, knownBug, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Kind = "text" | "control" | "csi-g" | "csi-a" | "csi-k" | "esc-prefix" | "osc" | "reset";

interface Act {
  kind: Kind;
  text?: string;
  n?: number;
  mode?: number;
}

interface Snap {
  text: string;
  freshText: string;
  lines: number;
  maxWidth: number;
  totalRunes: number;
  inputBytes: number;
}

const screen = host<BridgeProc, Act, Snap, Snap>({
  open: () => BridgeProc.start(bridgeBin(), "screen"),
  act: async (app, action) => {
    if (action.kind === "reset") await app.request("reset");
    else await app.request("write", { text: textFor(action) });
    return app.request("snapshot");
  },
  observe: (app) => app.request("snapshot"),
  close: (app) => app.close(),
});

function textFor(a: Act): string {
  switch (a.kind) {
    case "text":
    case "control":
    case "esc-prefix":
      return a.text ?? "";
    case "csi-g":
      return `\x1b[${a.n}Gx`;
    case "csi-a":
      return `\x1b[${a.n}Ay`;
    case "csi-k":
      return `\x1b[${a.mode}K`;
    case "osc":
      return "\x1b]8;;https://example.com\x07link\x1b]8;;\x07";
    default:
      return "";
  }
}

const columnCap = 8192;

export default test<Act, undefined, { screen: typeof screen }>({
  id: "terminal-screen",
  maxSteps: 14,
  hosts: { screen },
  choices(): Choice<Act>[] {
    return [
      generated<Act>(
        "text",
        g.object({
          kind: g.constant("text"),
          text: g.oneOf(
            g.string({ charset: "alphanumeric", minLen: 0, maxLen: 8 }),
            g.element(["中文", "🙂", "é", "a中🙂", ""]),
          ),
        }),
        4,
      ),
      generated<Act>(
        "control",
        g.object({
          kind: g.constant("control"),
          text: g.element(["\r", "\n", "\r\n", "\b", "\t"]),
        }),
        3,
      ),
      generated<Act>("csi-g", g.object({ kind: g.constant("csi-g"), n: g.int(0, 100000) }), 1),
      generated<Act>("csi-a", g.object({ kind: g.constant("csi-a"), n: g.int(0, 8) }), 1),
      generated<Act>("csi-k", g.object({ kind: g.constant("csi-k"), mode: g.int(0, 2) }), 1),
      choice<Act>({ kind: "esc-prefix", text: "\x1b[" }, 1),
      choice<Act>({ kind: "esc-prefix", text: "\x1b" }, 1),
      choice<Act>({ kind: "osc" }, 1),
      choice<Act>({ kind: "reset" }, 1),
    ];
  },
  act(w, a) {
    w.hosts.screen.send(a);
  },
  check(w) {
    const snap = w.snapshots.screen;

    // The reducer bounds lines (4096) but must also keep columns bounded.
    assert(snap.lines <= 4096, "line-cap", `${snap.lines} lines retained`);
    if (snap.maxWidth > columnCap) {
      knownBug("unbounded-cursor-columns");
    }
    assert(
      snap.maxWidth <= columnCap,
      "column-cap",
      `one input line expanded to ${snap.maxWidth} columns from ${snap.inputBytes} input bytes`,
    );

    // Writing the same input in pieces must reduce to the same screen.
    if (snap.text !== snap.freshText) {
      knownBug("chunk-split-escape");
    }
    expect(snap.text, "chunk-transparent").toEqual(snap.freshText);

    // Visible text carries no C0 controls besides newline and tab.
    for (const ch of snap.text) {
      const code = ch.codePointAt(0)!;
      assert(
        code === 0x0a || code === 0x09 || code >= 0x20,
        "no-control-chars",
        `control U+${code.toString(16).padStart(4, "0")} leaked into ${JSON.stringify(snap.text.slice(0, 60))}`,
      );
    }
  },
});
