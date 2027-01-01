package chat

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// eventsHost is a host of a window that may be a phone's, with its keyboard up.
type eventsHost struct {
	*proposalHost
	lang     string
	keyboard bool
}

func (h *eventsHost) Tx() locales.Messages { return locales.In(h.lang) }
func (h *eventsHost) Viewport() kit.ViewportProfile {
	vp := h.proposalHost.Viewport()
	if vp.WindowW < 600 {
		vp.WidthClass, vp.DockedComposer, vp.KeyboardOpen = kit.ViewportWidthCompact, true, h.keyboard
	}
	return vp
}

// eventsHarness draws the notices that wait in a chat.
type eventsHarness struct {
	*ui.Tester
	host    *eventsHost
	ctrl    *Controller
	blk     *kit.UIBlock
	running bool
	asked   chan string
}

func newEventsHarness(t *testing.T, lang string, w, h float32, events ...agentproto.PendingSystemEvent) *eventsHarness {
	t.Helper()
	_, ctrl, blk, asked := proposalCards(t, w, h)
	host := &eventsHost{proposalHost: ctrl.Host.(*proposalHost), lang: lang}
	ctrl.Host = host
	a := &eventsHarness{host: host, ctrl: ctrl, blk: blk, running: true, asked: asked}
	a.sv().Sched.PendingSystemEvents = events
	a.Tester = ui.NewTester(func() {
		waitsOverBox(ctrl, blk, w, func() bool { return a.running }, composer.systemEventsDeck)
	}, w, h)
	t.Cleanup(a.Close)
	a.Frame()
	return a
}

func (a *eventsHarness) sv() *SessionView { return a.ctrl.State.EnsureSessionView("sess-proposal") }

func (a *eventsHarness) frames() { tells(); a.Frame(); a.Frame() }

func TestPendingSystemEventsStrip(t *testing.T) {
	tx := locales.In("zh-Hans")
	events := []agentproto.PendingSystemEvent{
		{
			ID:              "sysev-1",
			CreatedAtMs:     1700000000000,
			Kind:            agentproto.TurnItemSourceSessionWake,
			Status:          agentproto.SubagentStatusCompleted,
			Title:           "Mobile WT2: Thread Nav & Split",
			SourceSessionID: "sess-wt2",
			Detail:          agentproto.SubagentStatusCompleted,
			Body:            "Implemented WT2 cleanly on feat/mobile-wt2 with passing headless checks.",
		},
		{
			ID:          "sysev-2",
			CreatedAtMs: 1700000001000,
			Kind:        agentproto.TurnItemSourceExtensionEvent,
			Status:      agentproto.SubagentStatusCompleted,
			Title:       "Mobile Spec Review",
			Detail:      "review",
			Body:        "choice -> approve layout",
		},
	}

	a := newEventsHarness(t, "zh-Hans", 680, 320, events...)
	tester := a.Tester

	wantHeader := tx.SysNotifPendingDeckTitle(2)
	if !tester.HasText(wantHeader) {
		t.Fatalf("expected strip header %q, got %v", wantHeader, tester.Texts())
	}
	wantWake := tx.SysNotifSessionWakeDoneFmt("Mobile WT2: Thread Nav & Split")
	if !tester.HasText(wantWake) {
		t.Fatalf("expected localized wake title %q, got %v", wantWake, tester.Texts())
	}
	for _, txt := range tester.Texts() {
		if strings.Contains(txt, "<kong_system_event>") || strings.Contains(txt, "kind: session_wake") {
			t.Fatalf("raw system event XML must never render in strip: %q", txt)
		}
	}
	for _, forbidden := range []string{tx.AgentQueueDeckTitle(2), tx.AgentSteerButton(), tx.AgentQueueEditTooltip(), tx.AgentQueueRemoveTooltip()} {
		if tester.HasText(forbidden) {
			t.Fatalf("user queue control %q must not render inside system notification strip", forbidden)
		}
	}

	if err := tester.Click(tx.SysNotifShowDetails()); err != nil {
		t.Fatalf("click Details failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Implemented WT2 cleanly on feat/mobile-wt2 with passing headless checks.") {
		t.Fatalf("expected expanded body after clicking Details, got %v", tester.Texts())
	}
	if !tester.HasText(tx.SysNotifHideDetails()) {
		t.Fatalf("expected %q button after expanding details", tx.SysNotifHideDetails())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			dark bool
		}{
			{"pending_system_events_light.png", false},
			{"pending_system_events_dark.png", true},
		} {
			tester.SetDark(tc.dark)
			tester.Frame()
			f, err := os.Create(filepath.Join(dir, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tester.Image()); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tester.Click(tx.SysNotifOpenSession()); err != nil {
		t.Fatalf("click Open session failed: %v", err)
	}
	if a.blk.SessionID != "sess-wt2" {
		t.Fatalf("the pane shows %q, want the chat the notice is from", a.blk.SessionID)
	}
}

func TestPendingSystemEventsStripRendersMarkdownLabels(t *testing.T) {
	const rawTitle = "**Ship** `v2`"
	events := []agentproto.PendingSystemEvent{{
		ID:     "sysev-md",
		Kind:   agentproto.TurnItemSourceSessionWake,
		Status: agentproto.SubagentStatusCompleted,
		Title:  rawTitle,
		Detail: agentproto.SubagentStatusCompleted,
	}}
	for _, tc := range []struct {
		name     string
		width    float32
		keyboard bool
	}{
		{name: "collapsed mobile bar", width: 390, keyboard: true},
		{name: "pending row", width: 640},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newEventsHarness(t, "en", tc.width, 240, events...)
			a.host.keyboard = tc.keyboard
			a.frames()
			tester := a.Tester

			for _, raw := range []string{rawTitle, "**Ship**", "`v2`"} {
				if tester.HasText(raw) {
					t.Fatalf("raw Markdown %q still shows; texts=%v", raw, tester.Texts())
				}
			}
			for _, rendered := range []string{"Ship", "v2"} {
				if !tester.HasText(rendered) {
					t.Fatalf("rendered Markdown %q is missing; texts=%v", rendered, tester.Texts())
				}
			}
		})
	}
}

// A message from another chat can join the running turn; other notices wait.
func TestPendingSystemEventsStripSteers(t *testing.T) {
	tx := locales.In("zh-Hans")
	events := []agentproto.PendingSystemEvent{
		{ID: "sysev-1", Kind: agentproto.TurnItemSourceSessionMessage, Status: agentproto.SubagentStatusCompleted, Title: "Task coordination for Kong", SourceSessionID: "sess-a", Body: "Use the new API", CanSteer: true, CanRemove: true},
		{ID: "sysev-2", Kind: agentproto.TurnItemSourceSchedulerRelay, Status: agentproto.SubagentStatusCompleted, Title: "Goal", Body: "Go on"},
	}
	for _, tc := range []struct {
		name  string
		width float32
	}{{"wide", 760}, {"phone", 393}} {
		t.Run(tc.name, func(t *testing.T) {
			a := newEventsHarness(t, "zh-Hans", tc.width, 150, events...)
			tester := a.Tester
			count := func(label string) int {
				n := 0
				for _, txt := range tester.Texts() {
					if txt == label {
						n++
					}
				}
				return n
			}
			if n := count(tx.AgentSteerButton()); n != 1 {
				t.Fatalf("%d notices offer to join the turn, want 1: %v", n, tester.Texts())
			}
			if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
				for _, dark := range []bool{false, true} {
					tester.SetDark(dark)
					tester.Frame()
					f, err := os.Create(filepath.Join(dir, "steer_"+tc.name+map[bool]string{false: "_light", true: "_dark"}[dark]+".png"))
					if err != nil {
						t.Fatal(err)
					}
					if err := errors.Join(png.Encode(f, tester.Image()), f.Close()); err != nil {
						t.Fatal(err)
					}
				}
			}
			if n := count(tx.SysNotifDelete()); n != 1 {
				t.Fatalf("%d notices can be deleted, want 1: %v", n, tester.Texts())
			}
			for _, answer := range []struct{ press, method string }{
				{tx.SysNotifDelete(), "agent.turn.queue.remove"},
				{tx.AgentSteerButton(), "agent.turn.queue.steer"},
			} {
				if err := tester.Click(answer.press); err != nil {
					t.Fatal(err)
				}
				if got := <-a.asked; got != answer.method {
					t.Fatalf("%q asked for %q, want %q", answer.press, got, answer.method)
				}
				// It takes no other press until the computer answered.
				a.frames()
				_ = tester.Click(tx.AgentSteerButton())
				_ = tester.Click(tx.SysNotifDelete())
				if len(a.asked) != 0 {
					t.Fatalf("a notice on its way asked for %q", <-a.asked)
				}
				(<-a.host.updates)()
				a.sv().Sched.PendingSystemEvents = events
				a.frames()
			}
			a.running = false
			a.frames()
			if count(tx.AgentQueueSendNowButton()) != 1 || count(tx.AgentSteerButton()) != 0 {
				t.Fatalf("without a running turn it is sent now, got %v", tester.Texts())
			}
		})
	}
}

func TestControllerSystemEventsAndTimelineDeduplication(t *testing.T) {
	host := newFakeChatHost()
	ctrl, _ := newTestChatController(host)
	ctrl.State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{
			ID:        "sess-parent",
			ProjectID: "proj-1",
			Status:    "running",
		}},
	}

	attachRes := agentproto.HydrateResult{
		LastSeq:      1,
		ActiveTurnID: "turn-1",
		Session: agentproto.Session{
			ID:        "sess-parent",
			ProjectID: "proj-1",
			Status:    "running",
		},
		PendingSystemEvents: []agentproto.PendingSystemEvent{{
			ID:              "sysev-wt2",
			Kind:            agentproto.TurnItemSourceSessionWake,
			Status:          agentproto.SubagentStatusCompleted,
			Title:           "Mobile WT2",
			SourceSessionID: "sess-wt2",
			Body:            "Done",
		}},
	}
	if !ctrl.ApplyAgentAttachResult("sess-parent", attachRes) {
		t.Fatal("expected ApplyAgentAttachResult to record pending system events")
	}
	sv := ctrl.State.EnsureSessionView("sess-parent")
	if len(sv.Sched.QueuedTurns) != 0 {
		t.Fatalf("expected user QueuedTurns empty, got %+v", sv.Sched.QueuedTurns)
	}
	if len(sv.Sched.PendingSystemEvents) != 1 || sv.Sched.PendingSystemEvents[0].ID != "sysev-wt2" {
		t.Fatalf("unexpected PendingSystemEvents after attach: %+v", sv.Sched.PendingSystemEvents)
	}

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       2,
		SessionID: "sess-parent",
		Type:      "system_events_updated",
		PendingSystemEvents: []agentproto.PendingSystemEvent{
			attachRes.PendingSystemEvents[0],
			{
				ID:              "sysev-wt3",
				Kind:            agentproto.TurnItemSourceSessionWake,
				Status:          agentproto.SubagentStatusCompleted,
				Title:           "Mobile WT3",
				SourceSessionID: "sess-wt3",
				Body:            "Done 3",
			},
		},
	})
	if len(sv.Sched.PendingSystemEvents) != 2 || len(sv.Sched.QueuedTurns) != 0 {
		t.Fatalf("expected 2 PendingSystemEvents and 0 QueuedTurns, got sys=%+v user=%+v", sv.Sched.PendingSystemEvents, sv.Sched.QueuedTurns)
	}

	// Simulate an older server emitting queued_turn_dispatched with raw XML,
	// or a leftover optimistic steer item before item_started arrives.
	rawWakePrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionWake,
		Status:          agentproto.SubagentStatusCompleted,
		Title:           "Mobile WT2",
		SourceSessionID: "sess-wt2",
		Detail:          agentproto.SubagentStatusCompleted,
		Body:            "Done",
	})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       3,
		SessionID: "sess-parent",
		Type:      "queued_turn_dispatched",
		ItemID:    "queued-sysev-wt2",
		Text:      rawWakePrompt,
		Item: &agentproto.TurnItem{
			ID:   "queued-sysev-wt2",
			Kind: "user",
			Text: rawWakePrompt,
		},
	})
	if len(sv.Items) != 0 {
		t.Fatalf("expected queued_turn_dispatched of system event not to create optimistic user bubble, got %+v", sv.Items)
	}

	// Inject a synthetic optimistic raw user bubble to verify item_started prunes it too.
	opt := &AgentRenderItem{
		ID:         "opt-legacy-steer",
		UIKey:      "opt-legacy-steer",
		Kind:       "user",
		Phase:      "steer",
		Text:       rawWakePrompt,
		Optimistic: true,
	}
	sv.Items = append(sv.Items, opt)
	sv.IndexRenderItem(opt)

	notifItem := agentproto.TurnItem{
		ID:     "u-wt2",
		Kind:   agentproto.TurnItemKindNotification,
		Source: agentproto.TurnItemSourceSessionWake,
		Status: agentproto.SubagentStatusCompleted,
		Text:   "Mobile WT2",
		Query:  "sess-wt2",
		Cwd:    agentproto.SubagentStatusCompleted,
		Output: "Done",
	}
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       4,
		SessionID: "sess-parent",
		TurnID:    "turn-2",
		ItemID:    "u-wt2",
		Type:      "item_started",
		Status:    agentproto.TurnItemKindNotification,
		Text:      "Mobile WT2",
		Item:      &notifItem,
	})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       5,
		SessionID: "sess-parent",
		TurnID:    "turn-2",
		ItemID:    "u-wt2",
		Type:      "item_completed",
		Status:    agentproto.TurnItemKindNotification,
		Text:      "Mobile WT2",
		Item:      &notifItem,
	})
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		Seq:       6,
		SessionID: "sess-parent",
		TurnID:    "turn-2",
		Type:      "turn_completed",
		Status:    "completed",
		TurnItems: []agentproto.TurnItem{notifItem},
	})

	if len(sv.Items) != 1 {
		t.Fatalf("expected exactly 1 timeline item without duplicate user bubble, got %d (%+v)", len(sv.Items), sv.Items)
	}
	if sv.Items[0].Kind != agentproto.TurnItemKindNotification || sv.Items[0].Phase != "" || sv.Items[0].Text != "Mobile WT2" {
		t.Fatalf("unexpected rendered notification item: %+v", sv.Items[0])
	}
}
