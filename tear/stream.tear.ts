// Model test for the agentsvc session event replay runtime:
// EmitSessionEvent -> deliverSessionEvent assigns the per-session seq and feeds
// the replay ring; ReplayEventsSince(after) must return exactly the retained
// events newer than after, or report a gap.
//
// The model checks that seq is assigned one per event, that replay never skips
// or reorders an event it claims to serve, that returned payloads match what
// was emitted (catches wrong-slot indexing after ring wraparound), that a
// cursor that failed once keeps failing for the life of the session, and that
// the session byte limit and the global replay cache only ever drop older
// events.
import { assert, expect, g, generated, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

const MAX_REPLAY_BYTES = 2 * 1024 * 1024;
const SIDS = ["s1", "s2", "s3"];

type Op = "emit" | "emit_burst" | "replay" | "last";

interface Act {
  op: Op;
  sid: string;
  tag: string;
  size: number;
  count: number;
  after: number;
}

interface Ev {
  seq: number;
  tag: string;
  size: number;
}

interface Sess {
  events: Ev[];
  last: number;
  // Largest cursor that previously failed. Once a cursor below the retained
  // window fails, every older cursor fails forever, so any successful replay
  // must start strictly above this.
  maxFailed: number;
  nextTag: number;
}

interface State {
  sids: Record<string, Sess>;
  // Pending action predictions, keyed by op, since one host reply follows each send.
  pending: {
    kind: Op;
    sid: string;
    size: number;
    tags: string[];
    after: number;
  } | null;
}

interface Reply {
  seq?: number;
  last: number;
  lastSeq?: number;
  ok?: boolean;
  events?: { seq: number; title: string; type: string }[];
  seqs?: number[];
  tags?: string[];
}

interface Snap {
  lasts: Record<string, number>;
}

const stream = host<BridgeProc, Act, Snap, Reply>({
  open: () =>
    BridgeProc.start(bridgeBin(), "stream", {
      KONG_TEAR_STATE: `${process.cwd()}/.bin/stream-state`,
    }),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { sids: SIDS }),
  close: (app) => app.close(),
});

function payload(tag: string, size: number): string {
  if (size <= 0) return "";
  if (tag.length >= size) return tag.slice(0, size);
  return tag + "x".repeat(size - tag.length);
}

function freshState(): State {
  const sids: Record<string, Sess> = {};
  for (const sid of SIDS) sids[sid] = { events: [], last: 0, maxFailed: -1, nextTag: 0 };
  return { sids, pending: null };
}

function nextTag(sess: Sess, sid: string): string {
  const tag = `${sid}#${sess.nextTag}`;
  sess.nextTag++;
  return tag;
}

export default test<Act, State, { stream: typeof stream }>({
  id: "stream-replay",
  maxSteps: 24,
  hosts: { stream },
  state: () => freshState(),
  choices(w): Choice<Act>[] {
    const st = w.state;
    const sid = g.element(SIDS);
    const common = {
      tag: g.constant(""),
      size: g.constant(0),
      count: g.constant(1),
      after: g.constant(0),
    };
    const out: Choice<Act>[] = [      generated<Act>("emit-small", g.object({ ...common, op: g.constant("emit"), sid, size: g.int(1, 64) }), 6),
      generated<Act>(
        "emit-medium",
        g.object({ ...common, op: g.constant("emit"), sid, size: g.int(120_000, 420_000) }),
        3,
      ),
      generated<Act>(
        "emit-large",
        g.object({ ...common, op: g.constant("emit"), sid, size: g.int(1_400_000, MAX_REPLAY_BYTES + 4096) }),
        2,
      ),
      generated<Act>(
        "emit-oversized",
        g.object({
          ...common,
          op: g.constant("emit"),
          sid,
          size: g.int(MAX_REPLAY_BYTES + 1, MAX_REPLAY_BYTES + 256),
        }),
        1,
      ),
      generated<Act>(
        "emit-burst",
        g.object({
          ...common,
          op: g.constant("emit_burst"),
          sid,
          size: g.int(120_000, 520_000),
          count: g.int(2, 5),
        }),
        2,
      ),
      generated<Act>(
        "replay-random",
        g.object({ ...common, op: g.constant("replay"), sid, after: g.int(0, 1_000_000) }),
        6,
      ),
      generated<Act>(
        "replay-zero",
        g.object({ ...common, op: g.constant("replay"), sid, after: g.constant(0) }),
        2,
      ),
      generated<Act>("last", g.object({ ...common, op: g.constant("last"), sid }), 1),
    ];
    if (SIDS.some((id) => st.sids[id]!.last > 0)) {
      out.push(
        generated<Act>("replay-last", g.object({ ...common, op: g.constant("replay"), sid, after: g.constant(-1) }), 2),
      );
    }
    return out;
  },
  act(w, action) {
    const st = w.state;
    const sess = st.sids[action.sid]!;
    switch (action.op) {
      case "emit": {
        const tag = nextTag(sess, action.sid);
        st.pending = { kind: "emit", sid: action.sid, size: action.size, tags: [tag], after: 0 };
        w.hosts.stream.send({ ...action, tag });
        return;
      }
      case "emit_burst": {
        // The bridge appends "-<index>" to the tag for bursts.
        const base = nextTag(sess, action.sid);
        const tags: string[] = [];
        const count = Math.max(2, action.count);
        for (let i = 0; i < count; i++) tags.push(`${base}-${i}`);
        st.pending = { kind: "emit_burst", sid: action.sid, size: action.size, tags, after: 0 };
        w.hosts.stream.send({ ...action, tag: base, count });
        return;
      }
      case "replay": {
        const after = action.after < 0 ? sess.last : action.after % (sess.last + 1);
        st.pending = { kind: "replay", sid: action.sid, size: 0, tags: [], after };
        w.hosts.stream.send({ ...action, after });
        return;
      }
      case "last": {
        st.pending = { kind: "last", sid: action.sid, size: 0, tags: [], after: 0 };
        w.hosts.stream.send(action);
        return;
      }
    }
  },
  reply(w, sent, raw) {
    const r = raw as Reply;
    const st = w.state;
    const p = st.pending;
    if (p === null) return;
    const sess = st.sids[p.sid]!;
    if (p.kind === "emit") {
      const seq = r.seq ?? 0;
      expect(seq, "emit-seq").toEqual(sess.last + 1);
      expect(r.lastSeq ?? 0, "emit-last").toEqual(seq);
      sess.events.push({ seq, tag: p.tags[0]!, size: p.size });
      sess.last = seq;
      st.pending = null;
      return;
    }
    if (p.kind === "emit_burst") {
      const seqs = r.seqs ?? [];
      expect(seqs.length, "burst-count").toEqual(p.tags.length);
      const tags = r.tags ?? p.tags;
      for (let i = 0; i < seqs.length; i++) {
        expect(seqs[i]!, "burst-seq").toEqual(sess.last + 1);
        sess.events.push({ seq: seqs[i]!, tag: tags[i]!, size: p.size });
        sess.last = seqs[i]!;
      }
      expect(r.lastSeq ?? 0, "burst-last").toEqual(sess.last);
      st.pending = null;
      return;
    }
    if (p.kind === "last") {
      expect(r.last, "last-matches").toEqual(sess.last);
      st.pending = null;
      return;
    }

    // Replay reply.
    expect(r.last, "replay-last").toEqual(sess.last);
    const after = p.after;
    const events = r.events ?? [];
    if (after > sess.last) {
      expect(!!r.ok, "replay-future").toEqual(false);
      expect(events.length, "replay-future").toEqual(0);
      st.pending = null;
      return;
    }
    if (after === sess.last) {
      expect(!!r.ok, "replay-current").toEqual(true);
      expect(events.length, "replay-current").toEqual(0);
      st.pending = null;
      return;
    }
    if (!r.ok) {
      // A gap is allowed only when the cursor is below the retained window.
      expect(events.length, "replay-gap").toEqual(0);
      // Conservative must-serve check: when every event after the cursor is
      // small enough that ring overhead cannot push the suffix past the 2 MiB
      // session budget, the cursor has to be servable. This catches a false
      // gap that the per-cursor failure record alone cannot see.
      let suffixBytes = 0;
      let suffixCount = 0;
      let allSmall = true;
      for (const e of sess.events) {
        if (e.seq <= after) continue;
        suffixBytes += e.size;
        suffixCount++;
        if (e.size > 64) allSmall = false;
      }
      if (allSmall && suffixCount > 0 && suffixBytes + 262_144 < MAX_REPLAY_BYTES) {
        assert(false, "replay-false-gap", `cursor ${after} failed with only ${suffixBytes} bytes and ${suffixCount} events retained after it (last ${sess.last})`);
      }
      sess.maxFailed = Math.max(sess.maxFailed, after);
      st.pending = null;
      return;
    }
    // A successful replay must start right after the cursor and cover the
    // whole suffix, with the exact payloads that were emitted for those seqs.
    assert(after > sess.maxFailed, "replay-gap-reopen", `cursor ${after} served although cursor ${sess.maxFailed} failed`);
    expect(events.length, "replay-span").toEqual(sess.last - after);
    for (let i = 0; i < events.length; i++) {
      const ev = events[i]!;
      const wantSeq = after + 1 + i;
      expect(ev.seq, "replay-seq").toEqual(wantSeq);
      const known = sess.events.find((e) => e.seq === wantSeq);
      assert(known !== undefined, "replay-unknown-seq", `replay returned seq ${wantSeq} that was never emitted`);
      expect(ev.type, "replay-type").toEqual("warning");
      const want = payload(known!.tag, known!.size);
      if (want.length <= 200_000) {
        expect(ev.title, "replay-payload").toEqual(want);
      } else {
        expect(ev.title.length, "replay-payload").toEqual(want.length);
        assert(ev.title.startsWith(known!.tag), "replay-payload", `seq ${wantSeq} payload starts with ${ev.title.slice(0, 24)}, want tag ${known!.tag}`);
      }
    }
    st.pending = null;
  },
  check(w) {
    const snap = w.snapshots.stream;
    for (const sid of SIDS) {
      const sess = w.state.sids[sid]!;
      expect(snap.lasts[sid] ?? 0, "snapshot-last").toEqual(sess.last);
    }
  },
});
