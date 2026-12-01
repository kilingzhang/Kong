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
