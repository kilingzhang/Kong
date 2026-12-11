package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

type browserShortcutHost struct {
	*fakeWorkspaceHost
	composerFocused bool
	overlayBlocked  bool
	findOpen        bool
	focused         int
	reloaded        int
	closed          int
}

func (h *browserShortcutHost) BrowserFocusAddress(any)  { h.focused++ }
func (h *browserShortcutHost) BrowserReloadPage(any)    { h.reloaded++ }
func (h *browserShortcutHost) BrowserFindOpen(any) bool { return h.findOpen }
func (h *browserShortcutHost) BrowserHandleFindShortcut(any, string) bool {
	h.closed++
	return h.findOpen
}
func (h *browserShortcutHost) OverlaysBlockingShortcuts() (paletteOpen, anyBlocking bool) {
	return false, h.overlayBlocked
}
func (h *browserShortcutHost) ChatPaneUIState(string) (composerFocused, wsPopoverOpen, tdBlocking, rpOverlayBlocking bool, creationPopoverOpen *bool) {
	return h.composerFocused, false, false, false, nil
}

func newBrowserShortcutTester(t *testing.T, host *browserShortcutHost) *ui.Tester {
	t.Helper()
	ctrl := New(host)
	layout := kit.NewWorkspaceLayout()
	win := layout.ActiveWindow()
	chat := &kit.UIBlock{ID: "chat-1", Kind: kit.BlockKindAgentChat}
	rpBlk := &kit.UIBlock{ID: "rp-1", Kind: kit.BlockKindRightPanel}
	layout.Blocks[chat.ID] = chat
	layout.Blocks[rpBlk.ID] = rpBlk
	win.FocusedBlockID = rpBlk.ID
	rp := &RightPanelPane{
		ActiveSurfaceID: "surf-1",
		Surfaces:        []*RightPanelSurface{{ID: "surf-1", Kind: RPKindBrowser, Page: "browser-page"}},
	}
	ctrl.RightPanels[rpBlk.ID] = rp
	return ui.NewTester(func(c *ui.Context) {
		ctrl.bindRightPanelWindowShortcuts(c, &rightPanelRenderCtx{
			win: win, blk: rpBlk, ownerChat: chat, rp: rp,
		})
	}, 400, 300)
}

func TestBrowserShortcutsIgnoreComposerFocusButHonorOverlays(t *testing.T) {
	for _, tc := range []struct {
		name            string
		composerFocused bool
		overlayBlocked  bool
		wantCalls       int
	}{
		{name: "composer focused", composerFocused: true, wantCalls: 1},
		{name: "overlay blocked", composerFocused: false, overlayBlocked: true, wantCalls: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &browserShortcutHost{
				fakeWorkspaceHost: newFakeWorkspaceHost(),
				composerFocused:   tc.composerFocused,
				overlayBlocked:    tc.overlayBlocked,
			}
			tt := newBrowserShortcutTester(t, host)
			tt.Frame()
			tt.Key(ui.Cmd, ui.KeyL)
			tt.Key(ui.Cmd, ui.KeyR)
			if host.focused != tc.wantCalls || host.reloaded != tc.wantCalls {
				t.Fatalf("Cmd+L/Cmd+R calls = %d/%d, want %d/%d", host.focused, host.reloaded, tc.wantCalls, tc.wantCalls)
			}
		})
	}
}

func TestBrowserEscapeClosesOnlyAnOpenFindBar(t *testing.T) {
	for _, tc := range []struct {
		name      string
		findOpen  bool
		wantClose int
	}{
		{name: "open", findOpen: true, wantClose: 1},
		{name: "closed", findOpen: false, wantClose: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &browserShortcutHost{
				fakeWorkspaceHost: newFakeWorkspaceHost(),
				findOpen:          tc.findOpen,
			}
			tt := newBrowserShortcutTester(t, host)
			tt.Frame()
			tt.Key(0, ui.KeyEscape)
			if host.closed != tc.wantClose {
				t.Fatalf("Escape closed the find bar %d times, want %d", host.closed, tc.wantClose)
			}
		})
	}
}
