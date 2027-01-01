package threaddetails

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// headerTestHost stands in for the app around the header of one chat.
type headerTestHost struct {
	Host
	branch            BranchState
	commit            CommitState
	menusA            MenusAState
	menusB            MenusBState
	layout            LayoutState
	open, refreshing  bool
	refreshed         string
	terminal, changes int
}

func (h *headerTestHost) PaneState(string, bool) PaneState {
	return PaneState{Branch: &h.branch, Commit: &h.commit, MenusA: &h.menusA, MenusB: &h.menusB, Layout: &h.layout}
}
func (h *headerTestHost) CanShowThreadDetails(string) bool { return true }
func (h *headerTestHost) IsCompactOrPhoneWorkspace() bool  { return false }
func (h *headerTestHost) IsDesktopPlatform() bool          { return true }
func (h *headerTestHost) EstimatedCanvasWidth() float32    { return 1200 }
func (h *headerTestHost) ViewportKeyboardState() (bool, float32, float32, float32) {
	return false, 0, 0, 0
}
func (h *headerTestHost) ThreadDetailsOpen() bool        { return h.open }
func (h *headerTestHost) SetThreadDetailsOpen(open bool) { h.open = open }
func (h *headerTestHost) SessionViewInfo(string) SessionViewInfo {
	return SessionViewInfo{ForceRefreshing: h.refreshing}
}
func (h *headerTestHost) ForceRefreshSession(id string) { h.refreshed = id }
func (h *headerTestHost) ToggleTerminalSplit(string)    { h.terminal++ }
func (h *headerTestHost) ToggleRightPanel(string)       { h.changes++ }
func (h *headerTestHost) BlockEffectiveServerAndRoot(string) (string, string, agentproto.Project, bool) {
	return "", "", agentproto.Project{}, false
}
func (h *headerTestHost) GitSummaryForServer(string, string, string, bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return kongrpc.FSGitSummaryOutput{}, false, ""
}

func TestHeaderButtonsFollowTheirPane(t *testing.T) {
	h := &headerTestHost{}
	ctrl := NewController(h)
	pane := HeaderPane{CanClose: true}
	closed, zoomed := 0, 0
	var c *ui.Context
	tt := ui.NewTesterWith(func() {
		c = ui.Current()
		kit.InLook(func() { kit.SetWorkspacePresentation(false, true, false) }, func() {
			ctrl.RenderHeaderActions(HeaderActionsArgs{
				Theme: kit.Theme(), Palette: kit.Colors(true), Tx: locales.In("en"),
				Block:            live.Just(BlockRef{ID: "b", SessionID: "chat"}),
				Pane:             live.Of(func() HeaderPane { return pane }),
				HeaderActionTone: style.RGB(200, 200, 200),
				ActionGap:        live.Just(float32(4)),
				LeafW:            live.Just(float32(1200)),
				OnClosePane:      func() { closed++ },
				OnToggleZoom:     func() { zoomed++ },
			})
		})
	}, 1300, 700, ui.TesterOptions{Dark: true, Now: time.Now()})
	t.Cleanup(tt.Close)
	tx := locales.In("en")
	press := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	there := func(label string) bool {
		_, ok := tt.AccessNamed(label)
		return ok
	}
	change := func(f func()) {
		c.Do(func() { f(); live.Changed() })
		tt.Frame()
	}

	press(tx.WorkspaceForceRefreshTooltip())
	press(tx.WorkspaceToggleTerminalTooltip())
	press(tx.WorkspaceToggleChangesTooltip())
	press(tx.LayoutClosePane())
	if h.refreshed != "chat" || h.terminal != 1 || h.changes != 1 || closed != 1 {
		t.Fatalf("the buttons did %q, %d, %d, %d", h.refreshed, h.terminal, h.changes, closed)
	}

	// There is room for the card, so the menu opens that.
	press(tx.WorkspaceMenuTooltip())
	if !h.open || h.branch.WorkspacePopoverOpen {
		t.Fatalf("card %v, popover %v", h.open, h.branch.WorkspacePopoverOpen)
	}
	if on, ok := tt.AccessNamed(tx.WorkspaceMenuTooltip()); !ok || !on.Selected {
		t.Fatalf("the menu does not show that the card is open: %+v", on)
	}
	press(tx.WorkspaceMenuTooltip())
	if h.open {
		t.Fatal("a second press left the card open")
	}

	if there(tx.LayoutUnzoom()) {
		t.Fatal("a pane at its own size offers to end the zoom")
	}
	change(func() { pane.Zoomed = true })
	press(tx.LayoutUnzoom())
	if zoomed != 1 {
		t.Fatal("the zoom did not end")
	}

	// The open panel has these buttons itself.
	change(func() { pane.RightPanelOpen = true })
	for _, label := range []string{tx.WorkspaceToggleTerminalTooltip(), tx.WorkspaceToggleChangesTooltip(), tx.LayoutClosePane()} {
		if there(label) {
			t.Fatalf("%q still shows beside the open panel", label)
		}
	}
	change(func() { pane.RightPanelOpen, pane.CanClose, pane.TermOpen = false, false, true })
	if there(tx.LayoutClosePane()) {
		t.Fatal("the last pane can be closed")
	}
	if term, ok := tt.AccessNamed(tx.WorkspaceToggleTerminalTooltip()); !ok || !term.Selected {
		t.Fatalf("the open terminal does not show on its button: %+v", term)
	}
}
