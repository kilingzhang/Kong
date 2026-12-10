package companion

import (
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
			Text:    "Review: document/unified-mcp",
			Cwd:     "review · answers",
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

// A restricted answer renders as a moderation notice: no body, no session link, no raw text.
func TestRestrictedAnswerNotificationRowsRenderModerationNotice(t *testing.T) {
	tx := locales.In("en")
	ctrl := NewController(nil)
	items := []*RenderItem{
		{
			ItemKey:       "hidden-1",
			Source:        agentproto.TurnItemSourceAnswerHidden,
			Status:        agentproto.SubagentStatusCompleted,
			StartedAtMs:   1000,
			CompletedAtMs: 1500,
		},
		{
			ItemKey: "blocked-1",
			Source:  agentproto.TurnItemSourceAnswerBlocked,
			Status:  agentproto.SubagentStatusCompleted,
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
				})
			}
		})
	}, 680, 160)
	tester.Frame()

	for _, want := range []string{tx.SysNotifAnswerHidden(), tx.SysNotifAnswerBlocked()} {
		if !tester.HasText(want) {
			t.Fatalf("missing moderation notice %q; texts=%v", want, tester.Texts())
		}
	}
	if tester.HasText(tx.SysNotifShowDetails()) || tester.HasText(tx.SysNotifOpenSession()) {
		t.Fatalf("a moderation notice must not offer details or a session link; texts=%v", tester.Texts())
	}
}

// A wellbeing helpline note replaces a hidden answer and must read in full: it wraps
// instead of truncating, in every language.
func TestWellbeingNoticeRowReadsInFull(t *testing.T) {
	ctrl := NewController(nil)
	for _, tc := range []struct {
		name  string
		lang  string
		start string
		end   string
	}{
		{name: "english", lang: "en", start: "This reply was withheld.", end: "contact local emergency services."},
		{name: "simplified chinese", lang: "zh-Hans", start: "这条回复已隐藏。", end: "请立即联系当地急救服务。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := locales.In(tc.lang)
			tester := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				tones := kit.AgentChatTones(0, c.Theme(), p)
				ui.Column(c.Key("notif-harness")).Fill().Padding(16).Background(p.Canvas).Children(func() {
					ctrl.RenderNotificationRow(c, NotificationRowArgs{
						Theme:   c.Theme(),
						Palette: p,
						Tones:   tones,
						Tx:      tx,
						BlockID: "blk-1",
						Item: &RenderItem{
							ItemKey:       "wellbeing-1",
							Source:        agentproto.TurnItemSourceAnswerWellbeing,
							Status:        agentproto.SubagentStatusCompleted,
							StartedAtMs:   1000,
							CompletedAtMs: 1500,
						},
					})
				})
			}, 420, 220)
			tester.Frame()

			for _, want := range []string{tc.start, tc.end} {
				if !tester.HasText(want) {
					t.Fatalf("the wellbeing note must show %q in full; texts=%v", want, tester.Texts())
				}
			}
			if tester.HasText("…") {
				t.Fatalf("the wellbeing note must not truncate; texts=%v", tester.Texts())
			}
			if tester.HasText(tx.SysNotifAnswerHidden()) {
				t.Fatalf("a wellbeing note must not fall back to the generic hidden notice; texts=%v", tester.Texts())
			}
			var noteHeight float32
			for _, info := range tester.AccessAll() {
				if strings.Contains(info.Name, tc.start) {
					noteHeight = info.Bounds.H
				}
			}
			if noteHeight < 40 {
				t.Fatalf("the wellbeing note must wrap over several lines, got height %.1f; access=%v", noteHeight, tester.AccessAll())
			}
		})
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
				Detail: "review",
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
		tx.SysNotifExtensionEventFmt("review") + " · Spec Review",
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
