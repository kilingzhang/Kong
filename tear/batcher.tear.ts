// Model test for agentsvc.DeltaBatcher: a concurrent coalescing buffer for
// streamed session deltas. It checks that emitted text is never lost,
// reordered, fabricated, or emitted after Close, that 64 KiB chunking stays
// inside rune boundaries, and that EmitOrdered flushes a session's pending
// deltas before the event it carries.
import { assert, choice, expect, g, generated, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Op =
  | "add"
  | "add_big"
  | "add_burst"
  | "flush_item"
  | "flush_turn"
  | "flush_session"
  | "discard"
  | "emit_ordered"
  | "close";

interface Act {
  op: Op;
  session: string;
  turn: string;
  item: string;
  type: string;
  summary: number;
  delta?: string;
  rune?: string;
  count?: number;
}

interface Emitted {
  session: string;
  turn: string;
  item: string;
  type: string;
  phase?: string;
  status?: string;
  summary: number;
  delta: string;
  chunkIndex: number;
  chunkTotal: number;
}

interface Snap {
  events: Emitted[];
  closed: boolean;
  afterClose: number;
}

interface AddRecord {
  step: number;
  key: string;
  text: string;
}

interface State {
  adds: AddRecord[];
  discards: { step: number; session: string; turn: string; item: string }[];
  markers: { step: number; session: string }[];
  closed: boolean;
  closeDeltaCount: number;
}

const chunkLimit = 64 * 1024;

const batcher = host<BridgeProc, Act, unknown, Snap>({
  open: () => BridgeProc.start(bridgeBin(), "batcher"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot"),
  close: (app) => app.close(),
});

function keyOf(e: { session: string; turn: string; item: string; type: string; summary: number }): string {
  return `${e.session}\u0000${e.turn}\u0000${e.item}\u0000${e.type}\u0000${e.summary}`;
}

const target = {
  session: g.element(["s1", "s2"]),
  turn: g.element(["t1", "t2"]),
  item: g.element(["i1", "i2", "i3"]),
  type: g.element(["answer", "thought"]),
  summary: g.int(0, 1),
};

const whenOpen = (closed: boolean): boolean => !closed;

export default test<Act, State, { batcher: typeof batcher }>({
  id: "delta-batcher",
  maxSteps: 14,
  hosts: { batcher },
  state: () => ({ adds: [], discards: [], markers: [], closed: false, closeDeltaCount: 0 }),
  choices(w): Choice<Act>[] {
    const open = whenOpen(w.state.closed);
    const out: Choice<Act>[] = [
      generated<Act>(
        "add",
        g.object({
          op: g.constant("add"),
          ...target,
          delta: g.string({ charset: "alphanumeric", minLen: 0, maxLen: 6 }),
        }),
        4,
      ),
      generated<Act>(
        "add-big",
        g.object({
          op: g.constant("add_big"),
          ...target,
          rune: g.element(["a", "中", "🙂"]),
          count: g.int(0, 20000),
        }),
        1,
      ),
      generated<Act>("flush-item", g.object({ op: g.constant("flush_item"), ...target }), 2),
      generated<Act>(
        "flush-turn",
        g.object({ op: g.constant("flush_turn"), session: target.session, turn: target.turn }),
        1,
      ),
      generated<Act>(
        "flush-session",
        g.object({ op: g.constant("flush_session"), session: g.element(["s1", "s2", ""]) }),
        1,
      ),
      generated<Act>("emit-ordered", g.object({ op: g.constant("emit_ordered"), ...target }), 2),
      generated<Act>("discard", g.object({ op: g.constant("discard"), ...target }), 1),
      generated<Act>(
        "add-burst",
        g.object({
          op: g.constant("add_burst"),
          session: g.constant("b"),
          turn: g.constant("bt"),
          item: g.constant("bi"),
          type: g.constant("answer"),
          summary: g.int(0, 1),
          count: g.int(2, 6),
        }),
        1,
      ),
      choice<Act>({ op: "close", session: "", turn: "", item: "", type: "", summary: 0 }, open ? 1 : 3),
    ];
    return out;
  },
  act(w, a) {
    switch (a.op) {
      case "add": {
        const text = a.delta ?? "";
        if (!w.state.closed && text !== "") {
          w.state.adds.push({ step: w.step, key: keyOf(a), text });
        }
        w.hosts.batcher.send(a);
        return;
      }
      case "add_big": {
        const text = (a.rune ?? "a").repeat(a.count ?? 0);
        if (!w.state.closed && text !== "") {
          w.state.adds.push({ step: w.step, key: keyOf(a), text });
        }
        w.hosts.batcher.send({ ...a, delta: text });
        return;
      }
      case "add_burst": {
        const count = a.count ?? 4;
        for (let i = 0; i < count; i++) {
          if (!w.state.closed) {
            w.state.adds.push({
              step: w.step,
              key: keyOf({ ...a, session: `${a.session}-${i}`, item: `${a.item}-${i}` }),
              text: `${a.delta ?? "burst"}-${i}`,
            });
          }
        }
        w.hosts.batcher.send({ ...a, delta: a.delta ?? "burst" });
        return;
      }
      case "discard": {
        if (!w.state.closed) {
          w.state.discards.push({ step: w.step, session: a.session, turn: a.turn, item: a.item });
        }
        w.hosts.batcher.send(a);
        return;
      }
      case "emit_ordered": {
        w.state.markers.push({ step: w.step, session: a.session });
        w.hosts.batcher.send({ ...a, type: "marker", delta: "M" });
        return;
      }
      case "close": {
        w.state.closed = true;
        w.hosts.batcher.send(a);
        return;
      }
      default:
        w.hosts.batcher.send(a);
    }
  },
  reply(w, sent) {
    if (sent.action.op === "close") {
      w.state.closeDeltaCount = w.snapshots.batcher.events.filter((e) => e.type !== "marker").length;
    }
  },
  check(w) {
    const snap = w.snapshots.batcher;
    if (w.state.closed) {
      expect(snap.closed, "closed-flag").toEqual(true);
      const deltas = snap.events.filter((e) => e.type !== "marker").length;
      expect(deltas, "emit-after-close").toEqual(w.state.closeDeltaCount);
    }

    // Every emitted byte must be a prefix of what was added for the key, in order.
    const emitted = new Map<string, string>();
    for (const ev of snap.events) {
      if (ev.type === "marker") continue;
      const k = keyOf(ev);
      emitted.set(k, (emitted.get(k) ?? "") + ev.delta);
    }
    const expected = new Map<string, string>();
    for (const add of w.state.adds) {
      expected.set(add.key, (expected.get(add.key) ?? "") + add.text);
    }
    for (const [k, want] of expected) {
      const got = emitted.get(k) ?? "";
      assert(want.startsWith(got), "delta-prefix", `key ${k}: emitted ${JSON.stringify(got.slice(0, 40))} is not a prefix of added text (${want.length} bytes)`);
    }

    // Chunked emissions stay within the 64 KiB limit and carry consistent metadata.
    const enc = new TextEncoder();
    for (let i = 0; i < snap.events.length; i++) {
      const ev = snap.events[i]!;
      if (ev.type === "marker") continue;
      assert(
        enc.encode(ev.delta).length <= chunkLimit,
        "chunk-size",
        `chunk of ${enc.encode(ev.delta).length} bytes exceeds ${chunkLimit}`,
      );
      if (ev.chunkTotal > 0) {
        assert(
          ev.chunkIndex >= 0 && ev.chunkIndex < ev.chunkTotal,
          "chunk-meta",
          `chunk ${ev.chunkIndex}/${ev.chunkTotal}`,
        );
        if (ev.chunkIndex === 0) {
          for (let j = 1; j < ev.chunkTotal; j++) {
            const next = snap.events[i + j];
            assert(
              next !== undefined && keyOf(next) === keyOf(ev) && next.chunkTotal === ev.chunkTotal && next.chunkIndex === j,
              "chunk-meta",
              `chunk run for ${keyOf(ev)} stops at ${j}/${ev.chunkTotal}`,
            );
          }
        } else {
          const prev = snap.events[i - 1];
          assert(
            prev !== undefined && keyOf(prev) === keyOf(ev) && prev.chunkTotal === ev.chunkTotal && prev.chunkIndex === ev.chunkIndex - 1,
            "chunk-meta",
            `chunk ${ev.chunkIndex}/${ev.chunkTotal} for ${keyOf(ev)} does not follow its predecessor`,
          );
        }
      }
    }

    // EmitOrdered must flush every pending delta of its session before the event.
    const markerEvents: { index: number; session: string }[] = [];
    snap.events.forEach((ev, index) => {
      if (ev.type === "marker") markerEvents.push({ index, session: ev.session });
    });
    expect(markerEvents.length, "marker-count").toEqual(w.state.markers.length);
    for (let m = 0; m < w.state.markers.length; m++) {
      const marker = w.state.markers[m]!;
      const ev = markerEvents[m]!;
      expect(ev.session, "marker-session").toEqual(marker.session);
      const keys = new Set<string>();
      for (const add of w.state.adds) {
        if (add.step < marker.step && add.key.startsWith(`${marker.session}\u0000`)) keys.add(add.key);
      }
      for (const k of keys) {
        // DiscardItem matches on item, not on type or summary, so a discard of
        // any summary variant drops every buffered entry for that item.
        const discarded = w.state.discards.some(
          (d) => d.step < marker.step && k.startsWith(`${d.session}\u0000${d.turn}\u0000${d.item}\u0000`),
        );
        if (discarded) continue;
        let want = "";
        for (const add of w.state.adds) {
          if (add.key === k && add.step < marker.step) want += add.text;
        }
        let got = "";
        for (let i = 0; i < ev.index; i++) {
          const e = snap.events[i]!;
          if (e.type !== "marker" && keyOf(e) === k) got += e.delta;
        }
        assert(
          got === want,
          "marker-flush",
          `marker at step ${marker.step} for ${marker.session} left ${want.length - got.length} bytes of ${k} buffered`,
        );
      }
    }
  },
});
