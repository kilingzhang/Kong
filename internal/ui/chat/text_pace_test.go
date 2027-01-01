package chat

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/streamreveal"
	"kong/internal/ui/live"
)

// The text of a reply being written builds the window five times a second at
// most, however often it comes: its letters are painted, which costs a small
// part of that. Whatever else happens shows at once.
func TestTextOfAReplyWaitsForItsTurn(t *testing.T) {
	host := &queuedChatHost{fakeChatHost: newFakeChatHost(), posted: make(chan func(), 4)}
	host.runtimeReady = true
	p, rt := prefs.Default(), gateway.NewRuntime()
	ctrl := New(host, gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: fakeGatewayHost{}}), &rt, &p)
	ctrl.sessionOverviewOpen = true // it shows every chat

	text := agentproto.SessionEvent{SessionID: "s", TurnID: "t", ItemID: "i", Type: "agent_delta", Phase: "final_answer", Delta: "more "}
	if !ctrl.SessionEventRedrawsNow(text) {
		t.Error("text waits though nothing paints any")
	}
	// A reply being written is on screen, and was built just now.
	tt := ui.NewTester(func() {
		streamreveal.RenderWith(live.Just("The profile shows that the sidebar measures each row twice, once for its height."), live.Just(true),
			streamreveal.Options{Config: func() streamreveal.Config { return streamreveal.Config{Effect: streamreveal.EffectSoftEdge} }})
	}, 400, 200)
	t.Cleanup(tt.Close)
	for range 20 {
		tt.Frame()
	}
	if time.Since(streamreveal.LastBuilt()) > textBuildEvery {
		t.Fatal("the reply does not paint its letters")
	}
	for range 3 {
		if ctrl.SessionEventRedrawsNow(text) {
			t.Fatal("text right after a build builds the window again")
		}
	}
	if !ctrl.SessionEventRedrawsNow(agentproto.SessionEvent{SessionID: "s", TurnID: "t", ItemID: "j", Type: "item_started"}) {
		t.Error("something other than text waits")
	}
	// Its turn comes by itself, once for all of it.
	select {
	case fn := <-host.posted:
		fn()
	case <-time.After(5 * time.Second):
		t.Fatal("the text that waited never builds the window")
	}
	if host.invalidated != 1 {
		t.Errorf("the text that waited built the window %d times, want once", host.invalidated)
	}
	if !ctrl.text.arrived.IsZero() || len(host.posted) != 0 {
		t.Error("the window is to be built again for the same text")
	}
}
