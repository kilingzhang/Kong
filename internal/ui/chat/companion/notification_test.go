package companion

import (
	"image/png"
	"kong/internal/ui/live"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSystemEventNotificationRowsRenderAndInteract(t *testing.T) {
	tx := locales.In("zh-Hans")
	ctrl := NewController(notesHost{})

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
			Text:    "Review the parser change",
			Cwd:     "goal",
			Output:  "All parser unit tests pass.",
		},
	}

	tester := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column().Key("notif-harness").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(p.Canvas)).Children(func() {
			for _, it := range items {
				ctrl.RenderNotificationRow(NotificationRowArgs{
					Theme:   c.Theme(),
					Palette: p,
					Tones:   tones,
					Tx:      tx,
					BlockID: "blk-1",
					Item:    live.Just(it),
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
	ctrl := NewController(notesHost{})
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

	tester := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column().Key("notif-harness").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(p.Canvas)).Children(func() {
			for _, it := range items {
				ctrl.RenderNotificationRow(NotificationRowArgs{
					Theme:   c.Theme(),
					Palette: p,
					Tones:   tones,
					Tx:      tx,
					BlockID: "blk-1",
					Item:    live.Just(it),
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
	ctrl := NewController(notesHost{})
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
			tester := ui.NewTester(func() {
				c := ui.Current()
				p := kit.Colors(c.Theme().Dark)
				tones := kit.AgentChatTones(0, c.Theme(), p)
				ui.Column().Key("notif-harness").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(p.Canvas)).Children(func() {
					ctrl.RenderNotificationRow(NotificationRowArgs{
						Theme:   c.Theme(),
						Palette: p,
						Tones:   tones,
						Tx:      tx,
						BlockID: "blk-1",
						Item: live.Just(&RenderItem{
							ItemKey:       "wellbeing-1",
							Source:        agentproto.TurnItemSourceAnswerWellbeing,
							Status:        agentproto.SubagentStatusCompleted,
							StartedAtMs:   1000,
							CompletedAtMs: 1500,
						}),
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
	ctrl := NewController(notesHost{})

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

	tester := ui.NewTester(func() {
		kit.InLook(nil, func() {
			c := ui.Current()
			p := kit.Colors(c.Theme().Dark)
			tones := kit.AgentChatTones(0, c.Theme(), p)
			ui.Column().Key("batched-notif-harness").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(p.Canvas)).Children(func() {
				ctrl.RenderNotificationRow(NotificationRowArgs{
					Theme:   c.Theme(),
					Palette: p,
					Tones:   tones,
					Tx:      tx,
					BlockID: "blk-batch",
					Item:    live.Just(batched),
					OnOpenSession: func(sid string) {
						openedID = sid
					},
				})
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

func TestSystemEventNotificationLabelShowsDisplayText(t *testing.T) {
	tx := locales.In("zh-Hans")
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	label, _, tooltip := SystemEventNotificationLabel(tx, &RenderItem{
		Source: agentproto.TurnItemSourceSessionWake,
		Status: agentproto.SubagentStatusCompleted,
		Text:   wire,
		Query:  "s-0",
		Cwd:    "Goal (active): " + wire,
	})
	if strings.Contains(label+tooltip, "<session_reference>") || !strings.Contains(label, "排查设备卡死") {
		t.Fatalf("expected the referenced session title, got label=%q tooltip=%q", label, tooltip)
	}
	handoffLabel, _, _ := SystemEventNotificationLabel(tx, &RenderItem{
		Source: agentproto.TurnItemSourceSessionHandoff,
		Status: agentproto.SubagentStatusCompleted,
		Text:   "Handoff done",
		Cwd:    wire,
	})
	if strings.Contains(handoffLabel, "<session_reference>") || !strings.Contains(handoffLabel, "排查设备卡死") {
		t.Fatalf("expected the handoff subject as display text, got label=%q", handoffLabel)
	}
}

func TestSystemEventNotificationRowsShowReferencedTitle(t *testing.T) {
	tx := locales.In("zh-Hans")
	ctrl := NewController(notesHost{})
	wire := `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	rows := []*RenderItem{
		{
			ItemKey: "wake-ref",
			Source:  agentproto.TurnItemSourceSessionWake,
			Status:  agentproto.SubagentStatusCompleted,
			Text:    wire,
			Query:   "s-0",
			Output:  "Eval finished for " + wire + ".",
		},
		{
			ItemKey: "sched-ref",
			Source:  agentproto.TurnItemSourceSchedulerRelay,
			Status:  agentproto.SubagentStatusCompleted,
			Text:    "Goal activated",
			Cwd:     "goal",
			Output:  "Goal (active): " + wire,
		},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		tones := kit.AgentChatTones(0, c.Theme(), p)
		ui.Column().Key("notif-ref-harness").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(p.Canvas)).Children(func() {
			for _, it := range rows {
				ctrl.RenderNotificationRow(NotificationRowArgs{
					Theme: c.Theme(), Palette: p, Tones: tones, Tx: tx, BlockID: "blk-1", Item: live.Just(it),
				})
			}
		})
	}, 680, 220)
	tester.Frame()
	if !tester.HasText("排查设备卡死") {
		t.Fatalf("missing referenced session title, got %v", tester.Texts())
	}
	if tester.HasText("<session_reference>") || tester.HasText("session_id") {
		t.Fatalf("wire payload leaked into notification rows, got %v", tester.Texts())
	}
	if err := tester.Click(tx.SysNotifShowDetails()); err != nil {
		t.Fatalf("click Details failed: %v", err)
	}
	if err := tester.Click(tx.SysNotifShowDetails()); err != nil {
		t.Fatalf("click Details on the goal row failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("<session_reference>") || tester.HasText("session_id") || !tester.HasText("Goal (active): 排查设备卡死") {
		t.Fatalf("wire payload leaked into an expanded notification body, got %v", tester.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "system-notifications-session-reference.png"))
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

func TestRoomWakeReadsAsWhoWokeTheMember(t *testing.T) {
	tx := locales.In("en")
	for _, tc := range []struct{ detail, want string }{
		{agentproto.RoomWakeNote{From: "Jade", Text: "the parser is in, sums are yours"}.Detail(), "Jade: the parser is in, sums are yours"},
		{agentproto.RoomWakeNote{From: agentproto.RoomAuthorPerson, Text: "use the CSV module"}.Detail(), "You: use the CSV module"},
		{agentproto.KongWake(agentproto.RoomWakeTaskGiven, "Parse the CSV").Detail(), "Kong: " + tx.RoomWakeTaskGivenFmt("Parse the CSV")},
		{"", "Kong: " + tx.RoomWakeOther()},
		{"The person asked you something: read the room", "Kong: " + tx.RoomWakeOther()},
	} {
		it := &RenderItem{Source: agentproto.TurnItemSourceRoomWake, Text: "Ledger CLI", Cwd: tc.detail}
		label, badge, _ := SystemEventNotificationLabel(tx, it)
		if label != tc.want || badge != "" {
			t.Errorf("detail %q reads %q, badge %q; want %q", tc.detail, label, badge, tc.want)
		}
	}
}

// A turn a Workflow woke names the Workflow and where the run stands. Names
// that come with Kong show in the app's language; the user's own stay.
func TestSystemEventNotificationLabelNamesTheWorkflow(t *testing.T) {
	tx := locales.In("zh-Hans")
	label, badge, tooltip := SystemEventNotificationLabel(tx, &RenderItem{
		Source: agentproto.TurnItemSourceFlowWake, Status: "waiting", Text: "Development", Cwd: "You agree, You accept",
	})
	if label != "Workflow「开发」" || badge != "你同意, 你验收" || tooltip != "" {
		t.Fatalf("label=%q badge=%q tooltip=%q", label, badge, tooltip)
	}
	label, badge, _ = SystemEventNotificationLabel(tx, &RenderItem{
		Source: agentproto.TurnItemSourceFlowWake, Status: agentproto.SubagentStatusCompleted, Text: "Ship the site", Cwd: "Done",
	})
	if label != "Workflow「Ship the site」" || badge != "完成" {
		t.Fatalf("label=%q badge=%q", label, badge)
	}
}

// A sub-session that stopped for an approval has not ended, and the row says so.
func TestNotificationRowSaysASessionWaits(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		tx := locales.In(lang)
		ctrl := NewController(notesHost{})
		tester := ui.NewTester(func() {
			c := ui.Current()
			p := kit.Colors(c.Theme().Dark)
			ui.Column().Key("waits").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(p.Canvas)).Children(func() {
				ctrl.RenderNotificationRow(NotificationRowArgs{
					Theme: c.Theme(), Palette: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx, BlockID: "blk-waits",
					Item: live.Just(&RenderItem{ItemKey: "waits-1", Source: agentproto.TurnItemSourceSessionWake, Status: agentproto.SubagentStatusWaiting,
						Text: "Review 1 of 5: parser", Cwd: "It wants to run a command.", Query: "sess-1", Output: "Command: git status"}),
					OnOpenSession: func(string) {},
				})
			})
		}, 680, 90)
		tester.Frame()
		if want := tx.SysNotifSessionWaitsFmt("Review 1 of 5: parser"); !tester.HasText(want) {
			t.Errorf("the row lacks %q: %v", want, tester.Texts())
		}
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "waits-"+lang+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tester.Image()); err != nil {
				t.Error(err)
			}
			_ = f.Close()
		}
	}
}

// notesHost draws the notes' Markdown as plain text.
type notesHost struct{ Host }

func (notesHost) ScaledDocFont(size float32) float32     { return size }
func (notesHost) FormatSentTime(int64, time.Time) string { return "" }

func (notesHost) RenderAgentMarkdown(o AgentMarkdownOpts) ui.Element {
	text := ui.Text(live.Of(func() string { return cleanAgentLabel(o.Source()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(o.Tone), s.LineHeight(1.45))
	return text.Style(live.Style(func() s.Attr {
		switch n := o.MaxLines(); n {
		case 0:
			return s.Of()
		case 1:
			return s.Of(s.SingleLine(true), s.Ellipsis("…"))
		default:
			return s.Of(s.MaxLines(n), s.Ellipsis("…"))
		}
	}))
}
