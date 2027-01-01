package main

import (
	"kong/internal/ui/workspace"
	"testing"

	"github.com/egoist/mygo/ui"

	browserui "kong/internal/ui/browser"
	"kong/locales"
)

func TestBrowserSplitFindAndAddressShortcuts(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := newTester(t, a)
	tt.Frame()

	chatID := a.layout.ActiveWindow().FocusedBlockID
	surfID := a.wsCtrl().OpenRightPanelSurface(chatID, workspace.RPKindBrowser, "https://example.com/docs")
	if surfID == "" {
		t.Fatal("expected a browser tab to open")
	}
	tt.Frame()
	rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(a.layout.ActiveWindow(), a.layout.Blocks[chatID])
	if rpBlk == nil {
		t.Fatal("expected the Right Panel to open")
	}
	if a.layout.ActiveWindow().FocusedBlockID != rpBlk.ID {
		t.Fatalf("expected the Right Panel focused, got %q", a.layout.ActiveWindow().FocusedBlockID)
	}
	rp := a.wsCtrl().RightPanels[rpBlk.ID]
	page, ok := rp.Surfaces[0].Page.(*browserui.PageSurface)
	if !ok || page == nil {
		t.Fatalf("expected a browser page, got %T", rp.Surfaces[0].Page)
	}

	if !a.executeShortcut("client.find.open") {
		t.Fatal("expected Find in the focused browser tab to report handled")
	}
	if !page.FindOpen || !page.FindPendingFocus {
		t.Fatalf("expected the find bar to open and request focus, open=%v pending=%v", page.FindOpen, page.FindPendingFocus)
	}
	tt.Frame()
	tx := locales.In("en")
	if !tt.Focused(tx.RpBrowserFindPlaceholder()) {
		t.Fatalf("expected the find field focused, texts=%v", tt.Texts())
	}

	if a.executeShortcut("client.find.next") {
		t.Fatal("expected Find Next without a query to report unhandled")
	}
	page.FindQuery = "needle"
	if !a.executeShortcut("client.find.next") {
		t.Fatal("expected Find Next with a query to report handled")
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if page.FindOpen {
		t.Fatal("expected Escape to close the find bar")
	}

	tt.Key(ui.Cmd, ui.KeyL)
	tt.Frame()
	if !tt.Focused(tx.RpBrowserAddressTooltip()) {
		t.Fatalf("expected Cmd+L to focus the address bar, texts=%v", tt.Texts())
	}

	page.BrowserCrashRecoveries = 3
	tt.Key(ui.Cmd, ui.KeyR)
	if page.BrowserCrashRecoveries != 0 {
		t.Fatalf("expected Cmd+R to reload and reset crash recoveries, got %d", page.BrowserCrashRecoveries)
	}
	if !a.navigateFocusedBrowserHistory(-1) {
		t.Fatal("expected the focused browser tab to consume history navigation")
	}
}
