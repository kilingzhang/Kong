package workspace

import (
	"testing"

	"github.com/egoist/mygo"
	"kong/internal/ui/kit"
)

type splitWidthTestHost struct {
	*fakeWorkspaceHost
	collapsed    bool
	sidebarWidth float32
}

func (h *splitWidthTestHost) Window() *mygo.Window  { return nil }
func (h *splitWidthTestHost) Collapsed() bool       { return h.collapsed }
func (h *splitWidthTestHost) SetCollapsed(b bool)   { h.collapsed = b }
func (h *splitWidthTestHost) SidebarWidth() float32 { return h.sidebarWidth }

func TestEnsureRightPanelSplitViewerWidth(t *testing.T) {
	h := &splitWidthTestHost{
		fakeWorkspaceHost: newFakeWorkspaceHost(),
		sidebarWidth:      240,
	}
	w := New(h)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		t.Fatal("expected active window")
	}
	chatID := win.FocusedBlockID
	rpID := w.EnsureWorkspaceRightPanelOpen(chatID)
	if rpID == "" {
		t.Fatal("expected right panel opened")
	}
	win.ZoomedBlockID = chatID

	parent := kit.FindSplitParent(win.Layers[0].Layout, rpID)
	if parent == nil {
		t.Fatal("expected horizontal split parent")
	}
	if parent.Percent <= 50 {
		t.Fatalf("expected initial golden split giving primary > 50%%, got %.2f", parent.Percent)
	}

	w.EnsureRightPanelSplitViewerWidth(rpID)
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected other zoomed block cleared, got %q", win.ZoomedBlockID)
	}
	if parent.Percent > 38 {
		t.Fatalf("expected right panel split widened (>= 62%% -> parent.Percent <= 38), got %.2f", parent.Percent)
	}

	// Verify 1024pt screen collapses sidebar if needed so right panel >= 600pt.
	h.viewport.WindowW = 1024
	w.EnsureRightPanelSplitViewerWidth(rpID)
	avail := float32(1024)
	if !h.collapsed {
		avail -= w.EffectiveSidebarWidth(1024)
	}
	rpWidth := avail * (100 - parent.Percent) / 100
	if rpWidth < 600 {
		t.Fatalf("expected right panel width >= 600pt on 1024pt window, got %.1fpt (parent.Percent=%.2f, collapsed=%v)", rpWidth, parent.Percent, h.collapsed)
	}
}
