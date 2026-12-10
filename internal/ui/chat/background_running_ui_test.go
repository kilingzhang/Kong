package chat

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
)

type backgroundRunningTestHost struct {
	*fakeChatHost
}

func (h *backgroundRunningTestHost) ScaledDocFont(base float32) float32 { return base }

func (h *backgroundRunningTestHost) AgentProgress(
	_ ui.Element, _ string, open bool, _ *ui.Context,
) float32 {
	if open {
		return 1
	}
	return 0
}

func (h *backgroundRunningTestHost) UseTouchUI(*ui.Context) bool { return false }

func (h *backgroundRunningTestHost) AgentCardColors(
	*ui.Theme, kit.Palette, kit.AgentTones,
) kit.CardPalette {
	return kit.CardPalette{}
}

func (h *backgroundRunningTestHost) ToolCards() *toolcards.Controller { return nil }

func (h *backgroundRunningTestHost) TouchHapticSelection(*ui.Context) {}

func (h *backgroundRunningTestHost) BlockWorkspaceServerID(*kit.UIBlock) string {
	return gateway.LocalServerID
}

func (h *backgroundRunningTestHost) ProviderCapabilitiesForServer(
	string, string,
) agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{SupportsStopTask: true}
}

func countBackgroundTestText(tt *ui.Tester, want string) int {
	n := 0
	for _, text := range tt.Texts() {
		if text == want {
			n++
		}
	}
	return n
}

func saveBackgroundRunningSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentBackgroundRunningSummaryCollapsesAndExpands(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := &backgroundRunningTestHost{fakeChatHost: fake}
	ctrl.Host = host
	ctrl.State.Index = agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{{ID: "sess-bg", Status: "running"}},
	}
	fake.layout.Blocks["block-bg"] = &kit.UIBlock{ID: "block-bg", SessionID: "sess-bg"}
	sv := ctrl.State.EnsureSessionView("sess-bg")

	items := make([]*AgentRenderItem, 5)
	for i := range items {
		items[i] = &AgentRenderItem{
			ID:         fmt.Sprintf("bg-%d", i+1),
			TurnID:     "turn-bg",
			Kind:       "command",
			Status:     "running",
			Background: true,
		}
	}

	tx := locales.In("en")
	tt := ui.NewTesterWith(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Padding(16).Children(func() {
			ctrl.renderAgentBackgroundRunningSection(c, AgentTimelineTraceCtx{
				T: c.Theme(), P: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
				BlockID: "block-bg", Sv: sv, TraceKey: "turn-bg",
			}, nil, items, "turn-bg:bg", false)
		})
	}, 390, 420, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true, Pointer: ui.PointerCoarse}})
	tt.UsePointer(ui.PointerTouch, 0)
	tt.Frame()

	summary := tx.AgentBackgroundTasksRunning(len(items))
	stepLabel := tx.AgentToolBackgroundCommandDefault()
	stopLabel := tx.AgentStopTaskAction()
	if !tt.HasText(summary) {
		t.Fatalf("missing background summary row: %v", tt.Texts())
	}
	if got := countBackgroundTestText(tt, stepLabel); got != 0 {
		t.Fatalf("collapsed summary rendered %d individual background rows", got)
	}
	if got := countBackgroundTestText(tt, stopLabel); got != 0 {
		t.Fatalf("collapsed summary rendered %d stop controls", got)
	}
	saveBackgroundRunningSnapshot(t, tt, "agent-bg-running-collapsed.png")

	if err := tt.Click(summary); err != nil {
		t.Fatalf("click background summary: %v", err)
	}
	tt.Frame()
	saveBackgroundRunningSnapshot(t, tt, "agent-bg-running-expanded.png")

	// Each row contributes an accessible button label and its visible text.
	wantControls := len(items) * 2
	if got := countBackgroundTestText(tt, stepLabel); got != wantControls {
		t.Fatalf("expanded summary rendered %d individual background labels, want %d: %v", got, wantControls, tt.Texts())
	}
	if got := countBackgroundTestText(tt, stopLabel); got != wantControls {
		t.Fatalf("expanded summary rendered %d stop labels, want %d: %v", got, wantControls, tt.Texts())
	}
}
