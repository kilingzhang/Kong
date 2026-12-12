// Model test for internal/client/gateway ProfileSync: hydration, live
// MeshProfile application, local preference pushes, dirty retry, and gateway
// switch reset. The bridge runs the real ProfileSync against an inline fake
// gateway that accepts (assigning the next revision), fails, or ignores the
// pushed font size like an older server.
//
// The model tracks both the projected client profile and the ProfileSync
// server base, because a dirty live update reconciles against the previous
// server base before deciding whether to push. All profile content except the
// interface font size stays at its default, so visual equality reduces to font
// equality, which keeps the reconciliation predictions exact.
import { assert, choice, expect, host, test, type Choice } from "@anomaly/tear/mbt";
import { BridgeProc, bridgeBin } from "./lib/bridge";

type Mode = "accept" | "fail" | "reconcile";

type Op = "set_pref" | "apply_live" | "push" | "flush" | "reset" | "set_mode";

interface Act {
  op: Op;
  revision: number;
  font: number;
  mode: Mode;
}

interface ProfileView {
  revision: number;
  fontSize: number;
}

interface Reply {
  loaded: boolean;
  current: ProfileView;
  prefs: { fontSize: number };
  server: ProfileView;
  applied: number;
  calls: number;
  invalidated: number;
  mode: Mode;
}

interface Pending {
  op: Op;
  revision: number;
  font: number;
  mode: Mode;
  loaded: boolean;
  currentRev: number;
  currentFont: number;
  prefsFont: number;
  serverRev: number;
  serverFont: number;
  spRev: number;
  spFont: number;
  dirty: boolean;
  applied: number;
  calls: number;
}

interface State {
  mode: Mode;
  loaded: boolean;
  currentRev: number;
  currentFont: number;
  prefsFont: number;
  // server* is the fake gateway's current profile (the reply's server view);
  // sp* is ProfileSync's private server base used for reconciliation.
  serverRev: number;
  serverFont: number;
  spRev: number;
  spFont: number;
  dirty: boolean;
  applied: number;
  calls: number;
  pending: Pending | null;
}

const profilesync = host<BridgeProc, Act, Reply, Reply>({
  open: () => BridgeProc.start(bridgeBin(), "profilesync"),
  act: (app, action) => app.request(action.op, action),
  observe: (app) => app.request("snapshot", { op: "snapshot" }),
  close: (app) => app.close(),
});

function otherFont(font: number): number {
  return font === 13 ? 17 : 13;
}

function actOf(op: Op, revision: number, font: number, mode: Mode): Act {
  return { op, revision, font, mode };
}

function verify(rep: Reply, s: State, label: string): void {
  expect(rep.loaded, label).toEqual(s.loaded);
  expect(rep.current.revision, label).toEqual(s.currentRev);
  expect(rep.current.fontSize, label).toEqual(s.currentFont);
  expect(rep.prefs.fontSize, label).toEqual(s.prefsFont);
  expect(rep.server.revision, label).toEqual(s.serverRev);
  expect(rep.server.fontSize, label).toEqual(s.serverFont);
  expect(rep.applied, label).toEqual(s.applied);
  expect(rep.calls, label).toEqual(s.calls);
  expect(rep.mode, label).toEqual(s.mode);
}

// Profiles in this model differ only by interface font size; revision and
// timestamp metadata are excluded from both visual and content equality.
function sameContent(revA: number, fontA: number, revB: number, fontB: number): boolean {
  return revA === revB && fontA === fontB;
}

export default test<Act, State, { profilesync: typeof profilesync }>({
  id: "profilesync",
  description: "MeshProfile hydration, push, retry, reconcile, and gateway switch",
  maxSteps: 30,
  hosts: { profilesync },
  state: () => ({
    mode: "accept",
    loaded: false,
    currentRev: 0,
    currentFont: 0,
    prefsFont: 14,
    serverRev: 0,
    serverFont: 14,
    spRev: 0,
    spFont: 0,
    dirty: false,
    applied: 0,
    calls: 0,
    pending: null,
  }),
  choices: (w) => {
    const s = w.state;
    const out: Choice<Act>[] = [];
    for (const font of [13, 14, 17]) {
      out.push(choice(actOf("set_pref", 0, font, s.mode), 1));
    }
    out.push(choice(actOf("push", 0, 0, s.mode)));
    out.push(choice(actOf("flush", 0, 0, s.mode), 1));
    if (!s.loaded) {
      out.push(choice(actOf("apply_live", 1, 13, s.mode)));
      out.push(choice(actOf("apply_live", 1, 14, s.mode), 1));
      out.push(choice(actOf("apply_live", 2, 17, s.mode), 1));
    } else {
      const next = s.serverRev + 1;
      const same = s.serverRev;
      out.push(choice(actOf("apply_live", next, 13, s.mode)));
      out.push(choice(actOf("apply_live", next, 17, s.mode)));
      out.push(choice(actOf("apply_live", next, 14, s.mode), 1));
      out.push(choice(actOf("apply_live", same, s.currentFont, s.mode), 1));
      out.push(choice(actOf("apply_live", same, otherFont(s.currentFont), s.mode), 1));
      out.push(choice(actOf("apply_live", 1, s.prefsFont, s.mode), 1));
    }
    if (s.loaded || s.serverRev > 0 || s.calls > 0) {
      out.push(choice(actOf("reset", 0, 0, s.mode), 1));
    }
    for (const mode of ["accept", "fail", "reconcile"] as Mode[]) {
      out.push(choice(actOf("set_mode", 0, 0, mode), 1));
    }
    return out;
  },
  act: (w, a) => {
    const s = w.state;
    s.pending = {
      op: a.op,
      revision: a.revision,
      font: a.font,
      mode: a.mode,
      loaded: s.loaded,
      currentRev: s.currentRev,
      currentFont: s.currentFont,
      prefsFont: s.prefsFont,
      serverRev: s.serverRev,
      serverFont: s.serverFont,
      spRev: s.spRev,
      spFont: s.spFont,
      dirty: s.dirty,
      applied: s.applied,
      calls: s.calls,
    };
    w.hosts.profilesync.send(a);
  },
  reply: (w, _sent, raw) => {
    const s = w.state;
    const p = s.pending;
    s.pending = null;
    assert(p !== null, "reply-pending", "reply without a pending action");
    const rep = raw as Reply;

    switch (p!.op) {
      case "set_pref":
        s.prefsFont = p!.font;
        break;
      case "set_mode":
        s.mode = p!.mode;
        break;
      case "reset":
        s.loaded = false;
        s.currentRev = 0;
        s.currentFont = 0;
        s.dirty = false;
        s.serverRev = 0;
        s.serverFont = 14;
        s.spRev = 0;
        s.spFont = 0;
        break;
      case "push":
      case "flush": {
        if (!p!.loaded) {
          if (p!.op === "push") s.dirty = true;
          break;
        }
        const send = p!.op === "flush" ? p!.dirty : p!.dirty || p!.prefsFont !== p!.currentFont;
        if (!send) break;

        let currentRev = p!.currentRev;
        let currentFont = p!.currentFont;
        let prefsFont = p!.prefsFont;
        let gwRev = p!.serverRev;
        let gwFont = p!.serverFont;
        let spRev = p!.spRev;
        let spFont = p!.spFont;
        // Every attempted push marks the profile dirty before the RPC, so a
        // failure or an ignored field keeps it queued for the next retry.
        let dirty = p!.op === "push" ? true : p!.dirty;
        let applied = p!.applied;
        const calls = p!.calls + 1;

        // PushMeshProfileAsync projects prefs into the client profile before
        // pushing; FlushPending pushes the profile already held in memory.
        let pushedRev = currentRev;
        let pushedFont = p!.op === "flush" ? currentFont : p!.prefsFont;
        if (p!.op === "push") {
          currentFont = p!.prefsFont;
          pushedFont = p!.prefsFont;
        }

        if (p!.mode === "accept") {
          const outRev = Math.max(gwRev, pushedRev) + 1;
          gwRev = outRev;
          gwFont = pushedFont;
          if (outRev >= spRev) {
            spRev = outRev;
            spFont = pushedFont;
          }
          dirty = false;
          if (outRev >= currentRev) {
            currentRev = outRev;
            currentFont = pushedFont;
          }
        } else if (p!.mode === "reconcile") {
          if (gwRev >= spRev) {
            spRev = gwRev;
            spFont = gwFont;
          }
          if (gwFont !== pushedFont) {
            // applyReconciledServerProfile replaces the projection only when
            // the server response is at least as new as the server base.
            if (gwRev >= spRev) {
              currentRev = gwRev;
              currentFont = gwFont;
              spRev = gwRev;
              spFont = gwFont;
              prefsFont = gwFont;
              dirty = false;
              applied += 1;
            }
          } else {
            dirty = false;
            if (gwRev >= currentRev) {
              currentRev = gwRev;
              currentFont = gwFont;
            }
          }
        }
        // fail: the RPC error leaves the dirty flag and projection untouched.

        s.currentRev = currentRev;
        s.currentFont = currentFont;
        s.prefsFont = prefsFont;
        s.serverRev = gwRev;
        s.serverFont = gwFont;
        s.spRev = spRev;
        s.spFont = spFont;
        s.dirty = dirty;
        s.applied = applied;
        s.calls = calls;
        break;
      }
      case "apply_live": {
        const R = p!.revision;
        const F = p!.font;

        // The bridge seeds the fake server before applying, mirroring the live
        // push that carried this profile.
        let gwRev = p!.serverRev;
        let gwFont = p!.serverFont;
        if (R >= gwRev) {
          gwRev = R;
          gwFont = F;
        }

        // ApplyServerLive updates the server base first (newer revision, or a
        // visually different profile at the same revision).
        let spRev = p!.spRev;
        let spFont = p!.spFont;
        if (!p!.loaded || R > spRev || (R === spRev && F !== spFont)) {
          spRev = R;
          spFont = F;
        }

        let currentRev = p!.currentRev;
        let currentFont = p!.currentFont;
        let prefsFont = p!.prefsFont;
        let dirty = p!.dirty;
        let applied = p!.applied;
        let calls = p!.calls;
        let loaded = true;

        if (!p!.dirty) {
          if (p!.loaded && currentFont === F && R <= currentRev) {
            // Repeated or older visually identical profile: no projection or
            // callback, but the server base update above still happened.
            loaded = p!.loaded;
          } else {
            currentRev = R;
            currentFont = F;
            prefsFont = F;
            applied += 1;
          }
        } else {
          // Reconcile the pending local edit against the incoming profile.
          let reconciledRev: number;
          let reconciledFont: number;
          if (!p!.loaded) {
            // Pre-hydration edits are projected from prefs with a zero base,
            // so the reconciled revision is zero.
            reconciledRev = 0;
            reconciledFont = p!.prefsFont;
          } else if (sameContent(p!.spRev, p!.spFont, R, F)) {
            // Server base already matches the incoming content: the client
            // profile wins wholesale, including its revision.
            reconciledRev = p!.currentRev;
            reconciledFont = p!.currentFont;
          } else {
            // Three-way merge keeps the incoming revision and applies client
            // changes made against the previous server base.
            reconciledRev = R;
            reconciledFont = p!.currentFont !== p!.spFont ? p!.currentFont : F;
          }
          currentRev = reconciledRev;
          currentFont = reconciledFont;
          prefsFont = reconciledFont;
          const alreadySynced = reconciledFont === F;
          dirty = !alreadySynced;
          applied += 1;
          if (!alreadySynced) {
            calls += 1;
            if (p!.mode === "accept") {
              const outRev = Math.max(gwRev, reconciledRev) + 1;
              gwRev = outRev;
              gwFont = reconciledFont;
              if (outRev >= spRev) {
                spRev = outRev;
                spFont = reconciledFont;
              }
              if (outRev >= currentRev) {
                currentRev = outRev;
                currentFont = reconciledFont;
              }
              dirty = false;
            } else if (p!.mode === "reconcile") {
              if (gwRev >= spRev) {
                spRev = gwRev;
                spFont = gwFont;
              }
              if (gwFont !== reconciledFont) {
                if (gwRev >= spRev) {
                  currentRev = gwRev;
                  currentFont = gwFont;
                  spRev = gwRev;
                  spFont = gwFont;
                  prefsFont = gwFont;
                  dirty = false;
                  applied += 1;
                }
              } else {
                dirty = false;
                if (gwRev >= currentRev) {
                  currentRev = gwRev;
                  currentFont = gwFont;
                }
              }
            }
          }
        }

        s.loaded = loaded;
        s.currentRev = currentRev;
        s.currentFont = currentFont;
        s.prefsFont = prefsFont;
        s.serverRev = gwRev;
        s.serverFont = gwFont;
        s.spRev = spRev;
        s.spFont = spFont;
        s.dirty = dirty;
        s.applied = applied;
        s.calls = calls;
        break;
      }
    }
    verify(rep, s, `after-${p!.op}`);
  },
  check: (w) => {
    verify(w.snapshots.profilesync, w.state, "observe");
  },
});
