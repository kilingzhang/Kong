package companion

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSystemEventNotificationRowsRenderAndInteract(t *testing.T) {
	tx := locales.In("zh-Hans")
	ctrl := NewController(nil)

	var openedSession string
	items := []*RenderItem{
		{
			ItemKey: "wake-1",
			Source:  agentproto.TurnItemSourceSessionWake,
			Status:  agentproto.SubagentStatusCompleted,
			Text:    "GPU Eval",
			Query:   "sess-gpu-42",
			Output:  "Eval finished with 99.2% accuracy across 400 samples.",
		},
		{
			ItemKey: "handoff-1",
			Source:  agentproto.TurnItemSourceSessionHandoff,
			Status:  agentproto.SubagentStatusCompleted,
			Text:    "Refactor Capability Registry",
			Cwd:     "Kong Session Tools",
			Query:   "sess-parent-1",
			Output:  "Remaining plan: finish CLI tests and update living specs.",
		},
		{
			ItemKey: "ext-1",
			Source:  agentproto.TurnItemSourceExtensionEvent,
			Status:  agentproto.SubagentStatusCompleted,
			Text:    "Artideck: document/unified-mcp",
			Cwd:     "artideck · ryugi-answers",
			Output:  "default-session-exposure -> yes\nproposal-card-scope -> include-now",
		},
		{
			ItemKey: "sched-1",
			Source:  agentproto.TurnItemSourceSchedulerRelay,
			Status:  agentproto.SubagentStatusCompleted,
			Text:    "swarm #12 from @worker-1",
			Cwd:     "swarm",
			Output:  "All parser unit tests pass.",
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("notif-harness")).Fill().Padding(16).Gap(10).Background(p.Canvas).Children(func() {
			for _, it := range items {
				ctrl.RenderNotificationRow(c, NotificationRowArgs{
					Theme:   c.Theme(),
					Palette: p,
					Tones:   tones,
					Tx:      tx,
					BlockID: "blk-1",
					Item:    it,
					OnOpenSession: func(sid string) {
						openedSession = sid
					},
				})
			}
		})
	}, 680, 360)
	tester.Frame()

	if err := tester.Click(tx.SysNotifOpenSession()); err != nil {
		t.Fatalf("click Open session failed: %v", err)
	}
	if openedSession != "sess-gpu-42" {
		t.Fatalf("expected openedSession=sess-gpu-42, got %q", openedSession)
	}

	if err := tester.Click(tx.SysNotifShowDetails()); err != nil {
		t.Fatalf("click Details failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Eval finished with 99.2% accuracy across 400 samples.") {
		t.Fatalf("expected expanded notification body to appear, got texts: %v", tester.Texts())
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "system_notifications.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tester.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
	}
}

func TestBatchedSystemEventNotificationRowRenderAndInteract(t *testing.T) {
	tx := locales.In("zh-Hans")
	ctrl := NewController(nil)

	var openedID string
	batched := &RenderItem{
		ItemKey: "batch-wake-1",
		Source:  agentproto.TurnItemSourceSessionWake,
		Status:  agentproto.SubagentStatusCompleted,
		Text:    "Callback Wake Test 1",
		Query:   "sess-wake-1",
		SystemEvents: []agentproto.PendingSystemEvent{
			{
				ID:              "ev-0",
				Kind:            agentproto.TurnItemSourceSessionWake,
				Status:          agentproto.SubagentStatusCompleted,
				Title:           "Callback Wake Test 1",
				SourceSessionID: "sess-wake-1",
				Detail:          "completed",
				Body:            "Callback test #1 OK.",
			},
			{
				ID:              "ev-1",
				Kind:            agentproto.TurnItemSourceSessionWake,
				Status:          agentproto.SubagentStatusCompleted,
				Title:           "Callback Wake Test 2",
				SourceSessionID: "sess-wake-2",
				Detail:          "completed",
				Body:            "Callback test #2 OK.",
			},
			{
				ID:     "ev-2",
				Kind:   agentproto.TurnItemSourceExtensionEvent,
				Status: agentproto.SubagentStatusFailed,
				Title:  "Spec Review",
				Detail: "artideck",
				Body:   "Layout adjustments required.",
			},
		},
	}

	tester := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column(c.Key("batched-notif-harness")).Fill().Padding(16).Gap(10).Background(p.Canvas).Children(func() {
			ctrl.RenderNotificationRow(c, NotificationRowArgs{
				Theme:   c.Theme(),
				Palette: p,
				Tones:   tones,
				Tx:      tx,
				BlockID: "blk-batch",
				Item:    batched,
				OnOpenSession: func(sid string) {
					openedID = sid
				},
			})
		})
	}, 680, 240)
	tester.Frame()

	for _, want := range []string{
		tx.SysNotifSessionWakeDoneFmt("Callback Wake Test 1"),
		tx.SysNotifSessionWakeDoneFmt("Callback Wake Test 2"),
		tx.SysNotifExtensionEventFmt("artideck") + " · Spec Review",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected batched notification headline %q, got %v", want, tester.Texts())
		}
	}

	if err := tester.Click(tx.SysNotifOpenSession()); err != nil {
		t.Fatalf("click Open session failed: %v", err)
	}
	if openedID != "sess-wake-1" {
		t.Fatalf("expected openedID=sess-wake-1, got %q", openedID)
	}

	if err := tester.Click(tx.SysNotifShowDetails()); err != nil {
		t.Fatalf("click Details failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Callback test #1 OK.") {
		t.Fatalf("expected first batched notification body expanded, got %v", tester.Texts())
	}
	if tester.HasText("Callback test #2 OK.") {
		t.Fatalf("expected second batched notification body to stay collapsed until toggled")
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			dark bool
		}{
			{"batched_system_notifications_light.png", false},
			{"batched_system_notifications_dark.png", true},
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
			_ = f.Close()
		}
	}
}
