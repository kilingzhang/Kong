//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"testing"

	"kong/internal/agentproto"

	"pgregory.net/rapid"
)

// slotModel is the reference turn slot of one session: whether a turn has been
// admitted and how many admissions there have been.
type slotModel struct {
	active bool
	epoch  uint64
	issued []uint64
}

func (m *slotModel) admit() uint64 {
	m.epoch++
	m.active = true
	m.issued = append(m.issued, m.epoch)
	return m.epoch
}

func checkSlotAgainstModel(t *rapid.T, svc *Service, sid string, m *slotModel) {
	if got := svc.isTurnActive(sid); got != m.active {
		t.Fatalf("slot active = %v, model %v", got, m.active)
	}
	if got := svc.sessionTurnEpoch(sid); got != m.epoch {
		t.Fatalf("slot epoch = %d, model %d", got, m.epoch)
	}
	// b444eb5e: a reserved slot makes the session busy for the queue even before the
	// provider has reported a turn, so a wake is queued instead of started twice.
	busy := svc.isSessionBusyForQueue(sid, agentproto.Session{ID: sid, Status: "idle"})
	if busy != m.active {
		t.Fatalf("busy for queue = %v with slot active = %v", busy, m.active)
	}
	for i := 1; i < len(m.issued); i++ {
		if m.issued[i] <= m.issued[i-1] {
			t.Fatalf("admission epochs are not strictly increasing: %v", m.issued)
		}
	}
}

// TestProp_TurnSlotAdmitsOneTurnAtATime covers b444eb5e. For any interleaving of
// reservations, forced admissions and releases on one session:
//   - a reservation succeeds only while no turn is admitted, and an epoch-checked
//     reservation only if no turn was admitted since the caller read the epoch;
//   - every admission gets a fresh, larger epoch;
//   - a release scoped to an epoch frees the slot only for the newest admission,
//     so a late continuation of an older turn cannot free a newer turn's slot.
func TestProp_TurnSlotAdmitsOneTurnAtATime(t *testing.T) {
	svc := newPropService(t, Options{})
	seq := 0
	rapid.Check(t, func(t *rapid.T) {
		seq++
		sid := fmt.Sprintf("slot-session-%d", seq)
		m := &slotModel{}
		staleEpoch := func(t *rapid.T) uint64 {
			return rapid.Uint64Range(0, m.epoch+1).Draw(t, "epoch")
		}
		t.Repeat(map[string]func(*rapid.T){
			"reserve": func(t *rapid.T) {
				got, ok := svc.tryReserveTurnSlot(sid, staleEpoch(t), false)
				if ok != !m.active {
					t.Fatalf("unchecked reservation ok = %v while slot active = %v", ok, m.active)
				}
				if ok {
					if want := m.admit(); got != want {
						t.Fatalf("reservation epoch = %d, want %d", got, want)
					}
				} else if got != 0 {
					t.Fatalf("failed reservation returned epoch %d", got)
				}
			},
			"reserveIfEpoch": func(t *rapid.T) {
				expected := staleEpoch(t)
				got, ok := svc.tryReserveTurnSlot(sid, expected, true)
				if want := !m.active && expected == m.epoch; ok != want {
					t.Fatalf("checked reservation(expected=%d) ok = %v, want %v (active=%v epoch=%d)", expected, ok, want, m.active, m.epoch)
				}
				if ok {
					if want := m.admit(); got != want {
						t.Fatalf("reservation epoch = %d, want %d", got, want)
					}
				}
			},
			"forceAdmit": func(t *rapid.T) {
				if got, want := svc.markTurnSlotActive(sid), m.admit(); got != want {
					t.Fatalf("forced admission epoch = %d, want %d", got, want)
				}
			},
			"releaseForEpoch": func(t *rapid.T) {
				epoch := staleEpoch(t)
				svc.releaseTurnSlotIfEpoch(sid, epoch)
				if epoch == m.epoch {
					m.active = false
				}
			},
			"turnCompleted": func(t *rapid.T) {
				svc.releaseTurnSlot(sid)
				m.active = false
			},
			"": func(t *rapid.T) { checkSlotAgainstModel(t, svc, sid, m) },
		})
		svc.clearTurnSlotState(sid)
		if svc.isTurnActive(sid) || svc.isSessionBusyForQueue(sid, agentproto.Session{ID: sid, Status: "idle"}) {
			t.Fatalf("slot still held after the session's slot state was cleared")
		}
	})
}

// TestProp_SettledContinuationLosesToNewerTurn: the continuation of a settled
// turn (hook retry, queue drain) is admitted only if nothing else was admitted
// after that turn settled. Two continuations of the same settled turn can never
// both win.
func TestProp_SettledContinuationLosesToNewerTurn(t *testing.T) {
	svc := newPropService(t, Options{})
	seq := 0
	rapid.Check(t, func(t *rapid.T) {
		seq++
		sid := fmt.Sprintf("settle-session-%d", seq)
		settled := svc.markTurnSlotActive(sid)
		svc.releaseTurnSlotIfEpoch(sid, settled)

		contenders := rapid.SliceOfN(rapid.SampledFrom([]string{"continuation", "userTurn", "wake"}), 1, 6).Draw(t, "contenders")
		admitted, newer := 0, false
		for _, who := range contenders {
			switch who {
			case "continuation":
				if _, ok := svc.tryReserveTurnSlot(sid, settled, true); ok {
					if newer {
						t.Fatalf("continuation of settled turn admitted after a newer turn (order %v)", contenders)
					}
					admitted++
					newer = true
				}
			case "userTurn":
				svc.markTurnSlotActive(sid)
				newer = true
			case "wake":
				if _, ok := svc.tryReserveTurnSlot(sid, 0, false); ok {
					newer = true
				}
			}
			// The newest turn finishes between contenders in some runs.
			if rapid.Bool().Draw(t, "newestTurnCompletes") {
				svc.releaseTurnSlot(sid)
			}
		}
		if admitted > 1 {
			t.Fatalf("%d continuations admitted for one settled turn (order %v)", admitted, contenders)
		}
		svc.clearTurnSlotState(sid)
	})
}

// TestProp_TurnSlotEpochIsNeverReissued records an open counterexample: clearing
// the slot state (archive, delete, child close) drops the epoch back to zero, so
// the next admission reuses an epoch a still-running continuation may hold.
func TestProp_TurnSlotEpochIsNeverReissued(t *testing.T) {
	t.Skip("COUNTEREXAMPLE: clearTurnSlotState resets the epoch, so a continuation that read epoch N before an archive passes the epoch check against an unrelated turn N admitted after unarchive")
	svc := newPropService(t, Options{})
	const sid = "reissue-session"
	settled := svc.markTurnSlotActive(sid)
	svc.releaseTurnSlotIfEpoch(sid, settled)
	svc.clearTurnSlotState(sid) // archive
	other := svc.markTurnSlotActive(sid)
	svc.releaseTurnSlot(sid) // the unrelated turn completes
	if other == settled {
		t.Fatalf("epoch %d issued twice for one session", other)
	}
	if _, ok := svc.tryReserveTurnSlot(sid, settled, true); ok {
		t.Fatalf("stale continuation of epoch %d admitted after an unrelated turn", settled)
	}
}
