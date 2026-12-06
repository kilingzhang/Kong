//go:build !ios && !android

package agentsvc

import (
	"testing"

	"kong/internal/agentproto"
)

type revealProviderSession struct {
	*crossEngineSteerMockSession
	count int
	stall *agentproto.SessionStallState
	item  string
}

func (p *revealProviderSession) RunningBackgroundTaskCount() int { return p.count }

func (p *revealProviderSession) BackgroundTaskStallState() (int64, *agentproto.SessionStallState) {
	if p.stall == nil {
		return 0, nil
	}
	return p.stall.SinceMs, p.stall
}

func (p *revealProviderSession) BackgroundTaskItemID() string { return p.item }

func TestProviderSessionBackgroundStateCarriesRevealItem(t *testing.T) {
	if st := providerSessionBackgroundState(nil); st.ItemID != "" {
		t.Fatalf("nil session ItemID = %q, want empty", st.ItemID)
	}
	guardOnly := &crossEngineSteerMockSession{drv: &crossEngineSteerMockDriver{name: agentproto.DriverCodex}}
	if st := providerSessionBackgroundState(guardOnly); st.Count != 0 || st.ItemID != "" {
		t.Fatalf("a session without background work should carry no reveal step, got %+v", st)
	}
	idle := &revealProviderSession{count: 0, item: "toolu_idle"}
	if st := providerSessionBackgroundState(idle); st.ItemID != "" {
		t.Fatalf("a session without tasks must not name a reveal step, got %q", st.ItemID)
	}
	stalled := &agentproto.SessionStallState{SinceMs: 500, ItemID: "toolu_stalled"}
	active := &revealProviderSession{
		count: 2, item: "toolu_first", stall: stalled,
	}
	st := providerSessionBackgroundState(active)
	if st.Count != 2 || st.ItemID != "toolu_first" || st.StalledSinceMs != 500 || st.Stall.ItemID != "toolu_stalled" {
		t.Fatalf("unexpected provider background state: %+v stall=%+v", st, st.Stall)
	}
}

func TestBackgroundTaskStateForSessionRevealsStalledStep(t *testing.T) {
	const sessionID = "sess-reveal"
	svc, driver, _ := newLifecycleService(t)
	driver.setBackground(sessionID, SessionBackgroundSnapshot{
		Count: 2, ItemID: "toolu_first",
		StalledSinceMs: 500, Stall: &agentproto.SessionStallState{SinceMs: 500, ItemID: "toolu_stalled"},
	})
	if st := svc.BackgroundTaskStateForSession(sessionID); st.ItemID != "toolu_stalled" {
		t.Fatalf("stalled reveal ItemID = %q, want toolu_stalled", st.ItemID)
	}
	if st := svc.backgroundTaskStatesBySession()[sessionID]; st.ItemID != "toolu_stalled" {
		t.Fatalf("batch stalled reveal ItemID = %q, want toolu_stalled", st.ItemID)
	}
	driver.setBackground(sessionID, SessionBackgroundSnapshot{Count: 1, ItemID: "toolu_first"})
	if st := svc.BackgroundTaskStateForSession(sessionID); st.ItemID != "toolu_first" {
		t.Fatalf("running reveal ItemID = %q, want toolu_first", st.ItemID)
	}
	if st := svc.backgroundTaskStatesBySession()[sessionID]; st.ItemID != "toolu_first" {
		t.Fatalf("batch running reveal ItemID = %q, want toolu_first", st.ItemID)
	}

	sess := &agentproto.Session{ID: sessionID, Status: "idle"}
	svc.applySessionBackgroundState(sess, svc.BackgroundTaskStateForSession(sessionID))
	if sess.BackgroundTaskItemID != "toolu_first" || sess.BackgroundTaskCount != 1 {
		t.Fatalf("session background state not applied: %+v", sess.SessionBackgroundState)
	}
	svc.applySessionBackgroundState(sess, SessionBackgroundSnapshot{})
	if sess.BackgroundTaskItemID != "" || sess.BackgroundTaskCount != 0 || sess.TurnStall != nil {
		t.Fatalf("settled session kept a reveal target: %+v stall=%+v", sess.SessionBackgroundState, sess.TurnStall)
	}
}

func TestPickEarlierSessionStallKeepsStableRevealStep(t *testing.T) {
	namedB := &agentproto.SessionStallState{SinceMs: 100, ItemID: "toolu_b"}
	namedA := &agentproto.SessionStallState{SinceMs: 100, ItemID: "toolu_a"}
	unnamed := &agentproto.SessionStallState{SinceMs: 100}
	if got := pickEarlierSessionStall(namedB, namedA); got.ItemID != "toolu_a" {
		t.Fatalf("tied stalls resolved to %q, want the lower ID toolu_a", got.ItemID)
	}
	if got := pickEarlierSessionStall(unnamed, namedB); got.ItemID != "toolu_b" {
		t.Fatalf("tied stalls resolved to %q, want the named step toolu_b", got.ItemID)
	}
	if got := pickEarlierSessionStall(namedB, unnamed); got.ItemID != "toolu_b" {
		t.Fatalf("tied stalls resolved to %q, want to keep the named step toolu_b", got.ItemID)
	}
	if got := pickEarlierSessionStall(unnamed, &agentproto.SessionStallState{SinceMs: 100}); got.SinceMs != 100 || got.ItemID != "" {
		t.Fatalf("unnamed tie changed the stall: %+v", got)
	}
	if got := pickEarlierSessionStall(namedB, &agentproto.SessionStallState{SinceMs: 50, ItemID: "toolu_late"}); got.SinceMs != 50 {
		t.Fatalf("earlier stall lost the tie-break: %+v", got)
	}
	if got := pickEarlierSessionStall(nil, namedA); got == nil || got.ItemID != "toolu_a" {
		t.Fatalf("nil incumbent should take the candidate, got %+v", got)
	}
	if got := pickEarlierSessionStall(namedB, nil); got != namedB {
		t.Fatalf("nil candidate should keep the incumbent, got %+v", got)
	}
}
