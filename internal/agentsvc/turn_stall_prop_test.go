//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/resourcediag"

	"pgregory.net/rapid"
)

// newPropService builds a hermetic Service: its own state directory, an empty
// home directory, and background binary checks pushed out of reach.
func newPropService(t *testing.T, opts Options) *Service {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	if opts.StateDir == "" {
		opts.StateDir = t.TempDir()
	}
	opts.BinaryAutoCheckStartupDelay = 24 * time.Hour
	svc, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func propChanClosed(ch chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// stallModel is the reference lifecycle of the stall monitor: which turn is
// tracked per session and which timeout reason is waiting to be claimed.
type stallModel struct {
	tracked map[string]string
	reasons map[string][3]string // turnID, kind, reason
}

func (m *stallModel) started(sid, turnID string) {
	if rec, ok := m.reasons[sid]; ok && turnID != "" && rec[0] == turnID {
		return
	}
	delete(m.reasons, sid)
	if cur, ok := m.tracked[sid]; ok && (cur == "" || turnID == "" || cur == turnID) {
		if turnID != "" {
			m.tracked[sid] = turnID
		}
		return
	}
	m.tracked[sid] = turnID
}

func (m *stallModel) ended(sid, turnID string) {
	if cur, ok := m.tracked[sid]; ok && (turnID == "" || cur == "" || cur == turnID) {
		delete(m.tracked, sid)
	}
}

func (m *stallModel) claim(sid, turnID string) (string, string, bool) {
	rec, ok := m.reasons[sid]
	if !ok || (turnID != "" && rec[0] != "" && turnID != rec[0]) {
		return "", "", false
	}
	delete(m.reasons, sid)
	return rec[1], rec[2], true
}

// stallMachine drives a real monitor (no Service, no ticker) next to the model.
type stallMachine struct {
	mon   *turnStallMonitor
	model stallModel
	seq   int
}

func newStallMachine() *stallMachine {
	mon := newTurnStallMonitor(nil, nil)
	mon.checkInterval = 0 // never start the ticker goroutine
	return &stallMachine{
		mon:   mon,
		model: stallModel{tracked: map[string]string{}, reasons: map[string][3]string{}},
	}
}

func (sm *stallMachine) trackerChan(sid string) chan struct{} {
	sm.mon.mu.Lock()
	defer sm.mon.mu.Unlock()
	if cur := sm.mon.sessions[sid]; cur != nil {
		return cur.endedCh
	}
	return nil
}

// lastActivity returns the tracker's activity stamp, as an evaluation snapshot would.
func (sm *stallMachine) lastActivity(sid string) time.Time {
	sm.mon.mu.Lock()
	defer sm.mon.mu.Unlock()
	if cur := sm.mon.sessions[sid]; cur != nil {
		return cur.lastActivityAt
	}
	return time.Time{}
}

func (sm *stallMachine) check(t *rapid.T) {
	sm.mon.mu.Lock()
	defer sm.mon.mu.Unlock()
	if len(sm.mon.sessions) != len(sm.model.tracked) {
		t.Fatalf("tracked sessions = %d, model = %d", len(sm.mon.sessions), len(sm.model.tracked))
	}
	for sid, want := range sm.model.tracked {
		cur := sm.mon.sessions[sid]
		if cur == nil || cur.turnID != want {
			t.Fatalf("session %s tracks %+v, model turn %q", sid, cur, want)
		}
		// The signal may already be gone (a timeout record that shared it fired it),
		// but a tracker must never keep a closed one: ending the turn would close it again.
		if propChanClosed(cur.endedCh) {
			t.Fatalf("session %s is tracked but still holds a fired turn-ended signal", sid)
		}
	}
	if len(sm.mon.timeoutReasons) != len(sm.model.reasons) {
		t.Fatalf("pending timeout reasons = %d, model = %d", len(sm.mon.timeoutReasons), len(sm.model.reasons))
	}
}

// TestProp_StallMonitorLifecycleMatchesModel drives every monitor entry point
// in random order. It proves, for the generated sequences, that no call panics
// (a turn-ended signal is closed at most once), that tracking and pending
// timeout reasons follow the reference lifecycle, that a reason is claimed at
// most once, and that ending or untracking a turn fires the signal it holds.
func TestProp_StallMonitorLifecycleMatchesModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sm := newStallMachine()
		sidGen := rapid.SampledFrom([]string{"s1", "s2"})
		turnGen := rapid.SampledFrom([]string{"", "t1", "t2"})
		t.Repeat(map[string]func(*rapid.T){
			"turnStarted": func(t *rapid.T) {
				sid, turn := sidGen.Draw(t, "sid"), turnGen.Draw(t, "turn")
				sm.mon.noteTurnStarted(sid, turn)
				sm.model.started(sid, turn)
			},
			"turnEnded": func(t *rapid.T) {
				sid, turn := sidGen.Draw(t, "sid"), turnGen.Draw(t, "turn")
				before := sm.trackerChan(sid)
				_, wasTracked := sm.model.tracked[sid]
				sm.mon.noteTurnEnded(sid, turn)
				sm.model.ended(sid, turn)
				if _, still := sm.model.tracked[sid]; wasTracked && !still && before != nil && !propChanClosed(before) {
					t.Fatalf("turn ended for %s/%q but its turn-ended signal stayed open", sid, turn)
				}
			},
			"hostSetsTimeoutReason": func(t *rapid.T) {
				// Driver host API form: no channel supplied.
				sid, turn := sidGen.Draw(t, "sid"), turnGen.Draw(t, "turn")
				sm.seq++
				reason := fmt.Sprintf("reason-%d", sm.seq)
				ch := sm.mon.setTimeoutReason(sid, turn, agentproto.StallKindSilentOutput, reason, nil)
				sm.model.reasons[sid] = [3]string{turn, agentproto.StallKindSilentOutput, reason}
				if ch == nil {
					t.Fatalf("setTimeoutReason returned no turn-ended signal")
				}
			},
			"monitorTimesOut": func(t *rapid.T) {
				// The monitor's own path: commit a timed-out outcome, then record the reason
				// with the channel that was handed to the timeout action.
				sid := sidGen.Draw(t, "sid")
				cur, ok := sm.model.tracked[sid]
				if !ok {
					t.Skip("session is not tracked")
				}
				snap := sm.lastActivity(sid)
				_, acts, _ := sm.mon.commitOutcomes([]stallEvalOutcome{{
					sessionID: sid, turnID: cur, snapActivity: snap, timedOut: true, timeoutAfter: time.Hour,
				}}, snap.Add(time.Hour))
				if len(acts) != 1 || acts[0].turnID != cur {
					t.Fatalf("timeout actions = %+v, want one for turn %q", acts, cur)
				}
				delete(sm.model.tracked, sid)
				sm.seq++
				reason := fmt.Sprintf("timeout-%d", sm.seq)
				ch := sm.mon.setTimeoutReason(sid, cur, agentproto.StallKindChannelSilent, reason, acts[0].endedCh)
				if ch == nil || (acts[0].endedCh != nil && ch != acts[0].endedCh) {
					t.Fatalf("setTimeoutReason replaced the signal handed to the timeout action")
				}
				sm.model.reasons[sid] = [3]string{cur, agentproto.StallKindChannelSilent, reason}
			},
			"evaluationUntracks": func(t *rapid.T) {
				sid := sidGen.Draw(t, "sid")
				cur, ok := sm.model.tracked[sid]
				if !ok {
					t.Skip("session is not tracked")
				}
				before := sm.trackerChan(sid)
				sm.mon.commitOutcomes([]stallEvalOutcome{{sessionID: sid, turnID: cur, untrack: true}}, time.Now())
				delete(sm.model.tracked, sid)
				if before != nil && !propChanClosed(before) {
					t.Fatalf("untracked %s but its turn-ended signal stayed open", sid)
				}
			},
			"claimTimeoutReason": func(t *rapid.T) {
				sid, turn := sidGen.Draw(t, "sid"), turnGen.Draw(t, "turn")
				kind, reason, ok := sm.mon.consumeTimeoutReason(sid, turn)
				wantKind, wantReason, wantOK := sm.model.claim(sid, turn)
				if ok != wantOK || kind != wantKind || reason != wantReason {
					t.Fatalf("claim(%s,%q) = (%q,%q,%v), model (%q,%q,%v)", sid, turn, kind, reason, ok, wantKind, wantReason, wantOK)
				}
				if ok {
					if _, _, again := sm.mon.consumeTimeoutReason(sid, turn); again {
						t.Fatalf("timeout reason for %s claimed twice", sid)
					}
				}
			},
			"untrack": func(t *rapid.T) {
				sid := sidGen.Draw(t, "sid")
				before := sm.trackerChan(sid)
				sm.mon.untrack(sid)
				delete(sm.model.reasons, sid)
				sm.model.ended(sid, "")
				if before != nil && !propChanClosed(before) {
					t.Fatalf("untrack(%s) left the turn-ended signal open", sid)
				}
			},
			"progressEvent": func(t *rapid.T) {
				sid, turn := sidGen.Draw(t, "sid"), turnGen.Draw(t, "turn")
				sm.mon.noteSessionEvent(agentproto.SessionEvent{Type: "agent_delta", SessionID: sid, TurnID: turn})
				if cur, ok := sm.model.tracked[sid]; ok && cur == "" && turn != "" {
					sm.model.tracked[sid] = turn
				}
			},
			"": sm.check,
		})
		sm.mon.close()
		sm.mon.noteTurnEnded("s1", "")
		sm.mon.noteTurnEnded("s2", "")
	})
}

// TestProp_StallMonitorHostTimeoutReasonThenTurnEnd is the shrunk regression
// for the lifecycle property: a driver records a timeout reason through the
// host API while the turn is still tracked, then the turn ends. Both the
// tracker and the reason held the same signal, and ending the turn closed it
// twice.
func TestProp_StallMonitorHostTimeoutReasonThenTurnEnd(t *testing.T) {
	for _, endTurn := range []string{"t1", ""} {
		mon := newTurnStallMonitor(nil, nil)
		mon.checkInterval = 0
		mon.noteTurnStarted("s1", "t1")
		ch := mon.setTimeoutReason("s1", "t1", agentproto.StallKindSilentOutput, "stalled", nil)
		mon.noteTurnEnded("s1", endTurn)
		if !propChanClosed(ch) {
			t.Fatalf("turn end (%q) did not release the timeout waiter", endTurn)
		}
		if _, reason, ok := mon.consumeTimeoutReason("s1", "t1"); !ok || reason != "stalled" {
			t.Fatalf("timeout reason lost when the turn ended: ok=%v reason=%q", ok, reason)
		}
	}

	// Same sharing, released through the evaluation pass instead of a turn end.
	mon := newTurnStallMonitor(nil, nil)
	mon.checkInterval = 0
	mon.noteTurnStarted("s1", "t1")
	ch := mon.setTimeoutReason("s1", "t1", agentproto.StallKindSilentOutput, "stalled", nil)
	mon.commitOutcomes([]stallEvalOutcome{{sessionID: "s1", turnID: "t1", untrack: true}}, time.Now())
	mon.noteTurnEnded("s1", "t1")
	if !propChanClosed(ch) {
		t.Fatalf("untrack did not release the timeout waiter")
	}
}

// TestProp_StallTimeoutSurvivesInterruptedCompletion covers 36fb8e05. Once a
// stall timeout has been recorded for a turn, the turn must settle as an error
// carrying the auto-stop reason, whatever status the completion reports and
// even if another claimant asks for the reason the instant the turn-ended
// signal fires. The index callback below plays that claimant: it runs
// synchronously inside the completion, right after the signal closes.
func TestProp_StallTimeoutSurvivesInterruptedCompletion(t *testing.T) {
	var (
		svc       *Service
		sessionID string
		turnID    string
		endedCh   chan struct{}
		stolen    string
	)
	svc = newPropService(t, Options{OnIndexChanged: func(agentproto.IndexSnapshot) {
		if svc == nil || endedCh == nil || !propChanClosed(endedCh) {
			return
		}
		if _, reason, ok := svc.stallMonitor.consumeTimeoutReason(sessionID, turnID); ok {
			stolen = reason
		}
	}})
	svc.stallMonitor.mu.Lock()
	svc.stallMonitor.checkInterval = 0
	svc.stallMonitor.mu.Unlock()
	proj, _, err := svc.AddProject("Stall", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	rapid.Check(t, func(t *rapid.T) {
		sess, _, err := svc.CreateSession(proj.ID, "stall", "", "")
		if err != nil {
			t.Fatal(err)
		}
		sessionID = sess.ID
		turnID = "turn-" + rapid.StringMatching(`[a-z0-9]{4}`).Draw(t, "turn")
		evStatus := rapid.SampledFrom([]string{"interrupted", "cancelled", "completed", "failed", ""}).Draw(t, "completionStatus")
		kind := rapid.SampledFrom([]string{
			agentproto.StallKindSilentOutput, agentproto.StallKindSingleCoreSpin,
			agentproto.StallKindIdleProcess, agentproto.StallKindChannelSilent,
		}).Draw(t, "kind")
		reason := "auto-stopped: " + rapid.StringMatching(`[a-z ]{1,20}[a-z]`).Draw(t, "reason")
		stolen = ""

		if _, _, err := svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) { st.Status = "running" }); err != nil {
			t.Fatal(err)
		}
		svc.startOutOfTurnRuntime(sess.ID, turnID)
		// A warned turn: the visible warning makes the monitor publish an index change
		// from inside the turn-ended path.
		svc.stallMonitor.mu.Lock()
		svc.stallMonitor.sessions[sess.ID].stall = &agentproto.SessionStallState{Kind: kind, SinceMs: 1}
		svc.stallMonitor.mu.Unlock()
		endedCh = svc.stallMonitor.setTimeoutReason(sess.ID, turnID, kind, reason, nil)

		svc.finishDriverTurn(sess.ID, agentproto.SessionEvent{
			Type:      "turn_completed",
			SessionID: sess.ID,
			TurnID:    turnID,
			Status:    evStatus,
		})
		endedCh = nil

		if stolen != "" {
			t.Fatalf("the timeout reason was still unclaimed when the turn-ended signal fired (completion status %q)", evStatus)
		}
		got, _, ok := svc.store.FindSessionAny(sess.ID)
		if !ok {
			t.Fatalf("session disappeared")
		}
		if got.Status != "error" || got.LastError != reason {
			t.Fatalf("session settled as status=%q last_error=%q, want error with %q (completion status %q)", got.Status, got.LastError, reason, evStatus)
		}
		if _, _, pending := svc.stallMonitor.consumeTimeoutReason(sess.ID, ""); pending {
			t.Fatalf("timeout reason still pending after the turn settled")
		}
		if svc.hasActiveOrStartingTurn(sess.ID) {
			t.Fatalf("turn still active after completion")
		}
	})
}

// TestProof_ClassifyStallWarnsBeforeItStops enumerates every activity shape the
// classifier distinguishes with the production thresholds.
// Domain: silence in {0, 5m, 10m, 45m, 60m} x open tools {no, yes} x telemetry
// {absent, present} x spin {0, 5m} x idle {0, 5m} x process count {0, 1}
// = 5*2*2*2*2*2 = 160 cases.
func TestProof_ClassifyStallWarnsBeforeItStops(t *testing.T) {
	mon := newTurnStallMonitor(nil, nil)
	cases := 0
	for _, silent := range []time.Duration{0, 5 * time.Minute, 10 * time.Minute, 45 * time.Minute, 60 * time.Minute} {
		for _, openTools := range []bool{false, true} {
			for _, actOK := range []bool{false, true} {
				for _, spin := range []time.Duration{0, stallHighConfWarnAfter} {
					for _, idle := range []time.Duration{0, stallHighConfWarnAfter} {
						for _, procs := range []int{0, 1} {
							cases++
							act := resourcediag.SessionActivity{SingleCoreSpinFor: spin, IdleHungFor: idle, ProcessCount: procs}
							kind, warn, timeout := mon.classifyStall(silent, openTools, act, actOK)
							if warn <= 0 || timeout <= warn {
								t.Fatalf("case %d: kind %q warns after %v and stops after %v; a warning must come first", cases, kind, warn, timeout)
							}
							highConf := kind == agentproto.StallKindSingleCoreSpin || kind == agentproto.StallKindIdleProcess
							if highConf && (!actOK || silent < warn) {
								t.Fatalf("case %d: high-confidence kind %q without telemetry or before its own warning time", cases, kind)
							}
							if kind == agentproto.StallKindChannelSilent && (openTools || (actOK && procs > 0)) {
								t.Fatalf("case %d: channel-silent although a tool or a process is still alive", cases)
							}
							// Telemetry may only ever make the verdict earlier, never later.
							_, baseWarn, baseTimeout := mon.classifyStall(silent, openTools, resourcediag.SessionActivity{ProcessCount: procs}, actOK)
							if warn > baseWarn || timeout > baseTimeout {
								t.Fatalf("case %d: spin/idle telemetry delayed the verdict (%v/%v vs %v/%v)", cases, warn, timeout, baseWarn, baseTimeout)
							}
						}
					}
				}
			}
		}
	}
	if cases != 160 {
		t.Fatalf("enumerated %d cases, want 160", cases)
	}
}

// TestProp_PickEarlierSessionStallIsOrderIndependent: folding stalls in any
// order selects the same (since, step) pair, so the background banner cannot
// flip between steps from one check to the next.
func TestProp_PickEarlierSessionStallIsOrderIndependent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		stallGen := rapid.Custom(func(t *rapid.T) *agentproto.SessionStallState {
			return &agentproto.SessionStallState{
				Kind:    agentproto.StallKindSilentOutput,
				SinceMs: rapid.Int64Range(0, 3).Draw(t, "since"),
				ItemID:  rapid.SampledFrom([]string{"", "a", "b"}).Draw(t, "item"),
			}
		})
		stalls := rapid.SliceOfN(stallGen, 1, 6).Draw(t, "stalls")
		perm := rapid.Permutation(stalls).Draw(t, "perm")
		fold := func(in []*agentproto.SessionStallState) *agentproto.SessionStallState {
			var acc *agentproto.SessionStallState
			for _, st := range in {
				acc = pickEarlierSessionStall(acc, st)
			}
			return acc
		}
		a, b := fold(stalls), fold(perm)
		if a.SinceMs != b.SinceMs || a.ItemID != b.ItemID {
			t.Fatalf("fold order changed the pick: %+v vs %+v", *a, *b)
		}
		for _, st := range stalls {
			if st.SinceMs > 0 && (a.SinceMs == 0 || st.SinceMs < a.SinceMs) {
				t.Fatalf("picked %+v although %+v fell silent earlier", *a, *st)
			}
		}
		if again := pickEarlierSessionStall(a, a); again.SinceMs != a.SinceMs || again.ItemID != a.ItemID {
			t.Fatalf("pick is not idempotent")
		}
	})
}

// propInterruptDriver answers a session interrupt synchronously through a test
// callback, so a test decides what the provider does while the stall timeout waits.
type propInterruptDriver struct {
	name        string
	onInterrupt func(agentproto.Session)
}

func (d *propInterruptDriver) Name() string { return d.name }
func (d *propInterruptDriver) OpenSession(context.Context, ProviderSessionConfig) (ProviderSession, error) {
	return nil, ErrUnsupportedCapability
}
func (d *propInterruptDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *propInterruptDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *propInterruptDriver) Close() error { return nil }
func (d *propInterruptDriver) InterruptSession(_ context.Context, sess agentproto.Session) error {
	if d.onInterrupt != nil {
		d.onInterrupt(sess)
	}
	return nil
}

// TestProp_StallTimeoutNeverSettlesANewerTurn: a stall timeout belongs to one
// turn and settles it exactly once, as an auto-stop error, whether or not the
// provider acknowledges the interrupt. When that turn has already settled and
// the session has moved on to a newer turn by the time the interrupt grace
// period is over, the timeout must leave the newer turn alone: still active,
// still holding its turn slot, the session still running.
func TestProp_StallTimeoutNeverSettlesANewerTurn(t *testing.T) {
	var (
		mu        sync.Mutex
		completed = map[string]int{}
	)
	drv := &propInterruptDriver{name: agentproto.DriverCodex}
	svc := newPropService(t, Options{
		Drivers: map[string]ProviderDriver{agentproto.DriverCodex: drv},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			if ev.Type == "turn_completed" {
				mu.Lock()
				completed[ev.SessionID+"/"+ev.TurnID]++
				mu.Unlock()
			}
		},
	})
	svc.stallMonitor.mu.Lock()
	svc.stallMonitor.checkInterval = 0
	svc.stallMonitor.interruptGrace = time.Nanosecond
	svc.stallMonitor.mu.Unlock()
	proj, _, err := svc.AddProject("StaleStall", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	rapid.Check(t, func(t *rapid.T) {
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineCodex, Title: "stale stall"})
		if err != nil {
			t.Fatal(err)
		}
		sid := sess.ID
		suffix := rapid.StringMatching(`[a-z0-9]{4}`).Draw(t, "turn")
		oldTurn, newTurn := "old-"+suffix, "new-"+suffix
		ackStatus := rapid.SampledFrom([]string{"interrupted", "completed", "failed"}).Draw(t, "interruptAckStatus")
		kind := rapid.SampledFrom([]string{
			agentproto.StallKindSilentOutput, agentproto.StallKindSingleCoreSpin,
			agentproto.StallKindIdleProcess, agentproto.StallKindChannelSilent,
		}).Draw(t, "kind")
		providerAcks := rapid.Bool().Draw(t, "providerAcksInterrupt")
		nextStarts := providerAcks && rapid.Bool().Draw(t, "nextTurnStartsDuringGrace")

		markRunning := func() {
			if _, _, err := svc.store.UpdateSession(sid, func(st *agentproto.Session) { st.Status = "running"; st.LastError = "" }); err != nil {
				t.Fatal(err)
			}
		}
		markRunning()
		svc.markTurnSlotActive(sid)
		svc.startOutOfTurnRuntime(sid, oldTurn)

		// The monitor decides the old turn has stalled.
		svc.stallMonitor.mu.Lock()
		snap := svc.stallMonitor.sessions[sid].lastActivityAt
		svc.stallMonitor.mu.Unlock()
		_, acts, _ := svc.stallMonitor.commitOutcomes([]stallEvalOutcome{{
			sessionID: sid, turnID: oldTurn, snapActivity: snap, timedOut: true, timeoutAfter: time.Hour,
			nextStall: &agentproto.SessionStallState{Kind: kind, SinceMs: 1},
		}}, snap.Add(time.Hour))
		if len(acts) != 1 {
			t.Fatalf("timeout actions = %d, want 1", len(acts))
		}

		var newEpoch uint64
		drv.onInterrupt = func(agentproto.Session) {
			if !providerAcks {
				return // a hung provider: only the fallback can settle the turn
			}
			// The provider acknowledges the interrupt: the old turn settles here.
			svc.finishDriverTurn(sid, agentproto.SessionEvent{Type: "turn_completed", SessionID: sid, TurnID: oldTurn, Status: ackStatus})
			if !nextStarts {
				return
			}
			// A retry or a new user message starts the next turn before the grace period ends.
			newEpoch = svc.markTurnSlotActive(sid)
			markRunning()
			svc.startOutOfTurnRuntime(sid, newTurn)
		}
		svc.executeStalledTurnTimeout(acts[0])
		drv.onInterrupt = nil

		mu.Lock()
		oldCompletions, newCompletions := completed[sid+"/"+oldTurn], completed[sid+"/"+newTurn]
		mu.Unlock()
		if oldCompletions != 1 {
			t.Fatalf("old turn completed %d times, want exactly once", oldCompletions)
		}
		got, _, ok := svc.store.FindSessionAny(sid)
		if !ok {
			t.Fatalf("session disappeared")
		}
		if !nextStarts {
			if got.Status != "error" || !strings.Contains(got.LastError, "auto-stopped") {
				t.Fatalf("stalled turn settled as status=%q last_error=%q, want the auto-stop error", got.Status, got.LastError)
			}
			if svc.hasActiveOrStartingTurn(sid) || svc.isTurnActive(sid) {
				t.Fatalf("stalled turn is still active after its timeout (provider acked: %v)", providerAcks)
			}
			return
		}
		if newCompletions != 0 {
			t.Fatalf("newer turn was completed %d times by the old turn's stall timeout", newCompletions)
		}
		svc.turnRT.runtimeMu.Lock()
		active := svc.turnRT.activeTurnBySession[sid]
		svc.turnRT.runtimeMu.Unlock()
		if active != newTurn {
			t.Fatalf("active turn = %q, want the newer turn %q", active, newTurn)
		}
		if !svc.isTurnActive(sid) || svc.sessionTurnEpoch(sid) != newEpoch {
			t.Fatalf("the old turn's stall timeout released the newer turn's slot (active=%v epoch=%d want %d)", svc.isTurnActive(sid), svc.sessionTurnEpoch(sid), newEpoch)
		}
		if got.Status != "running" {
			t.Fatalf("session status = %q (last_error %q) while the newer turn is still running", got.Status, got.LastError)
		}
		// Settle the newer turn so the session does not outlive the check.
		svc.finishDriverTurn(sid, agentproto.SessionEvent{Type: "turn_completed", SessionID: sid, TurnID: newTurn, Status: "completed"})
	})
}
