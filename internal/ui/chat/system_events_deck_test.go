package chat

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestPendingSystemEventsStrip(t *testing.T) {
	tx := locales.In("zh-Hans")
	var openedID string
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

	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(1, c.Theme(), p)
		surf := kit.AgentSurfaces(1, c.Theme(), p)
		ui.Column(c.Key("pending-sys-strip-harness")).Fill().Padding(16).Gap(0).Background(p.Canvas).Children(func() {
			ui.Column(c.Key("mock-composer-card")).FillWidth().MinWidth(0).Radius(14).
				Background(p.SurfaceRaised).Border(1, tones.CardBorder).Children(func() {
				RenderPendingSystemEventsStrip(c, PendingSystemEventsStripOpts{
					Theme:         c.Theme(),
					Palette:       p,
					Tones:         tones,
					Surf:          surf,
					Tx:            tx,
					KeyBase:       "blk-test",
					Events:        events,
					Running:       true,
					DisableMotion: true,
					OnOpenSession: func(sid string) {
						openedID = sid
					},
				})
				ui.Box(c).FillWidth().Padding(12, 14).Children(func() {
					ui.Text(c, tx.AgentComposerPlaceholder()).FontSize(13).TextColor(tones.Tertiary)
				})
			})
		})
	}, 680, 320)
	tester.Frame()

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

	if err := tester.Click(tx.SysNotifOpenSession()); err != nil {
		t.Fatalf("click Open session failed: %v", err)
	}
	if openedID != "sess-wt2" {
		t.Fatalf("expected openedID=sess-wt2, got %q", openedID)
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
}

func TestPendingSystemEventsStripRendersMarkdownLabels(t *testing.T) {
	const rawTitle = "**Ship** `v2`"
	tx := locales.In("en")
	events := []agentproto.PendingSystemEvent{{
		ID:     "sysev-md",
		Kind:   agentproto.TurnItemSourceSessionWake,
		Status: agentproto.SubagentStatusCompleted,
		Title:  rawTitle,
		Detail: agentproto.SubagentStatusCompleted,
	}}
	renderLabel := func(c *ui.Context, src string, tone ui.Color) ui.Element {
		return toolcards.RenderAgentMarkdownElement(c, toolcards.AgentMarkdownElementOpts{
			Source:       src,
			Opts:         &markdown.Options{Theme: markdown.DefaultTheme(c.Theme())},
			Tone:         tone,
			ToneOverride: true,
			MaxLines:     1,
		})
	}

	for _, tc := range []struct {
		name          string
		compactMobile bool
		collapse      bool
	}{
		{name: "collapsed mobile bar", compactMobile: true, collapse: true},
		{name: "pending row", compactMobile: false, collapse: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				tones := kit.AgentChatTones(1, c.Theme(), p)
				RenderPendingSystemEventsStrip(c, PendingSystemEventsStripOpts{
					Theme:               c.Theme(),
					Palette:             p,
					Tones:               tones,
					Surf:                kit.AgentSurfaces(1, c.Theme(), p),
					Tx:                  tx,
					KeyBase:             "markdown-labels",
					Events:              events,
					DisableMotion:       true,
					CompactMobile:       tc.compactMobile,
					CanCollapseMobile:   tc.collapse,
					KeyboardOpen:        tc.collapse,
					RenderLabelMarkdown: renderLabel,
				})
			}, 640, 240)
			tester.Frame()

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
			var steered, removed []string
			busy, running := map[string]bool{}, true
			tester := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				tones := kit.AgentChatTones(1, c.Theme(), p)
				ui.Column(c).Fill().Padding(12).Background(p.Canvas).Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Radius(14).Background(p.SurfaceRaised).Border(1, tones.CardBorder).Children(func() {
						RenderPendingSystemEventsStrip(c, PendingSystemEventsStripOpts{
							Theme: c.Theme(), Palette: p, Tones: tones, Surf: kit.AgentSurfaces(1, c.Theme(), p), Tx: tx,
							KeyBase: "steer", Events: events, Running: running, DisableMotion: true, CompactMobile: tc.width < 500,
							OnOpenSession: func(string) {}, OnSteer: func(id string) { steered = append(steered, id) },
							OnRemove: func(id string) { removed = append(removed, id) }, Busy: busy,
						})
					})
				})
			}, int(tc.width), 150)
			tester.Frame()
			count := func(label string) int { // a button lists its label and its text
				n := 0
				for _, txt := range tester.Texts() {
					if txt == label {
						n++
					}
				}
				return n / 2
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
			if err := tester.Click(tx.SysNotifDelete()); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click(tx.AgentSteerButton()); err != nil {
				t.Fatal(err)
			}
			busy["sysev-1"] = true
			tester.Frame()
			_ = tester.Click(tx.AgentSteerButton())
			_ = tester.Click(tx.SysNotifDelete())
			if len(removed) != 1 || removed[0] != "sysev-1" {
				t.Fatalf("deleted %v, want sysev-1 once", removed)
			}
			if len(steered) != 1 || steered[0] != "sysev-1" {
				t.Fatalf("steered %v, want sysev-1 once", steered)
			}
			running = false
			tester.Frame()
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
