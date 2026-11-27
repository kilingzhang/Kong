//go:build !ios && !android

package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestMobileSessionLongPressOpensUnifiedBottomActionSheet(t *testing.T) {
	a, _, proj, sess, _, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.compactNavA.phoneOnSessionList = true
	a.motion = int(motionSnappy)
	tx := a.msg()

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	row, ok := tt.AccessByRole(ui.RoleButton, sess.Title)
	if !ok {
		t.Fatalf("expected session row %q in phone session list", sess.Title)
	}

	// Long-press on the session row opens Kong's unified bottom action sheet
	// (NOT the native system popup menu).
	cx := row.Bounds.X + row.Bounds.W/2
	cy := row.Bounds.Y + row.Bounds.H/2
	tt.FingerDown(cx, cy)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerUp(cx, cy)
	advanceAndFrame(tt, 24*time.Millisecond, 18)

	if len(tt.Menu()) > 0 {
		t.Fatalf("expected phone session long-press to open unified bottom sheet, not native popup menu: %v", tt.Menu())
	}

	sheet, ok := tt.AccessByRole(ui.RoleDialog, sess.Title)
	if !ok {
		t.Fatalf("expected unified bottom action sheet dialog titled %q, texts=%v", sess.Title, tt.Texts())
	}
	if sheet.Bounds.W < 380 {
		t.Fatalf("expected full-width bottom sheet on 393pt phone, got %+v", sheet.Bounds)
	}
	if sheet.Bounds.Y+sheet.Bounds.H < 840 {
		t.Fatalf("expected bottom sheet anchored to screen floor (852pt), got %+v", sheet.Bounds)
	}

	// Verify all expected session actions appear inside the bottom sheet.
	wantLabels := []string{
		tx.AgentPinSession(),
		tx.AgentMarkSessionUnread(),
		tx.AgentSettleSession(),
		tx.SidebarFilterByProject(a.projectDisplayName(tx, proj)),
		tx.AgentCopyPath(),
		tx.AgentRenameSession(),
		tx.AgentRegenerateTitle(),
		tx.AgentTurnForkAction(),
		tx.AgentArchiveSession(),
	}
	for _, lbl := range wantLabels {
		if _, ok := tt.AccessByRole(ui.RoleButton, lbl); !ok {
			t.Fatalf("missing action %q in phone session bottom sheet; texts=%v", lbl, tt.Texts())
		}
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		savePhoneSnapshotPNG(t, dir, "phone-session-action-sheet-dark", tt)
	}

	// Tapping Mark as Unread marks the session unread and dismisses the bottom sheet.
	unreadBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentMarkSessionUnread())
	if !ok {
		t.Fatalf("missing %q button in sheet", tx.AgentMarkSessionUnread())
	}
	tt.ClickAt(unreadBtn.Bounds.X+unreadBtn.Bounds.W/2, unreadBtn.Bounds.Y+unreadBtn.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 24)
	if _, stillOpen := tt.AccessByRole(ui.RoleDialog, sess.Title); stillOpen {
		t.Fatal("expected bottom action sheet to dismiss after choosing Mark as Unread")
	}
	if updated, ok := a.agentFindSession(sess.ID); !ok || !updated.HasUnread || !updated.IsManuallyUnread() {
		t.Fatalf("expected session %q to be manually unread after tapping %q, got %+v", sess.ID, tx.AgentMarkSessionUnread(), updated)
	}

	// Re-open via long-press -> shows Mark as Read -> tap to clear unread.
	row, ok = tt.AccessByRole(ui.RoleButton, sess.Title)
	if !ok {
		t.Fatalf("expected unread session row %q", sess.Title)
	}
	tt.FingerDown(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerUp(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 18)
	readBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentMarkSessionRead())
	if !ok {
		t.Fatalf("missing %q button in reopened sheet; texts=%v", tx.AgentMarkSessionRead(), tt.Texts())
	}
	tt.ClickAt(readBtn.Bounds.X+readBtn.Bounds.W/2, readBtn.Bounds.Y+readBtn.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 24)
	if updated, ok := a.agentFindSession(sess.ID); !ok || updated.HasUnread || updated.IsManuallyUnread() {
		t.Fatalf("expected session %q unread cleared after tapping %q, got %+v", sess.ID, tx.AgentMarkSessionRead(), updated)
	}

	// Re-open via long-press and tap Pin -> toggles pin state and dismisses the bottom sheet.
	row, ok = tt.AccessByRole(ui.RoleButton, sess.Title)
	if !ok {
		t.Fatalf("expected session row %q", sess.Title)
	}
	tt.FingerDown(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerUp(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 18)

	// Tapping Pin toggles pin state and dismisses the bottom sheet.
	pinBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentPinSession())
	if !ok {
		t.Fatalf("missing %q button in sheet", tx.AgentPinSession())
	}
	tt.ClickAt(pinBtn.Bounds.X+pinBtn.Bounds.W/2, pinBtn.Bounds.Y+pinBtn.Bounds.H/2)
	advanceAndFrame(tt, 24*time.Millisecond, 24)

	if _, stillOpen := tt.AccessByRole(ui.RoleDialog, sess.Title); stillOpen {
		t.Fatal("expected bottom action sheet to dismiss after choosing an action")
	}
	updated, ok := a.agentFindSession(sess.ID)
	if !ok || updated.PinnedAt == nil {
		t.Fatalf("expected session %q to be pinned after tapping %q", sess.ID, tx.AgentPinSession())
	}

	// Re-open via long-press and verify tapping backdrop dismisses cleanly.
	row, ok = tt.AccessByRole(ui.RoleButton, sess.Title)
	if !ok {
		t.Fatalf("expected pinned session row %q", sess.Title)
	}
	cx = row.Bounds.X + row.Bounds.W/2
	cy = row.Bounds.Y + row.Bounds.H/2
	tt.FingerDown(cx, cy)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.FingerUp(cx, cy)
	advanceAndFrame(tt, 24*time.Millisecond, 18)

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentUnpinSession()); !ok {
		t.Fatalf("expected %q in reopened bottom sheet", tx.AgentUnpinSession())
	}
	// Tap upper scrim backdrop above the sheet.
	tt.ClickAt(196, 120)
	advanceAndFrame(tt, 24*time.Millisecond, 24)
	if _, stillOpen := tt.AccessByRole(ui.RoleDialog, sess.Title); stillOpen {
		t.Fatal("expected tapping backdrop to dismiss bottom action sheet")
	}

	// Ensure long-press did not accidentally navigate into the thread.
	if !a.compactNavA.phoneOnSessionList {
		t.Fatal("long-press on session row must not open the session thread")
	}
}

func TestMobileUnifiedBottomSheetsAcrossShortcutsAndThreadDialogs(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	tx := a.msg()

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}

	// 1. Shortcuts configuration menu opens as a bottom sheet on phone (never a floating popover menu).
	ttShortcuts := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Padding(16).Children(func() {
			a.shortcutConfigurationMenu(c)
		})
	}, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	ttShortcuts.SetInsets(59, 0, 34, 0)
	ttShortcuts.Frame()
	if err := ttShortcuts.Click(tx.ShortcutsConfigButton()); err != nil {
		t.Fatalf("click shortcuts config button: %v", err)
	}
	ttShortcuts.Frame()
	if len(ttShortcuts.Menu()) > 0 {
		t.Fatalf("shortcuts config on phone must not open native popup menu: %v", ttShortcuts.Menu())
	}
	sheet, ok := ttShortcuts.AccessByRole(ui.RoleDialog, tx.ShortcutsConfigButton())
	if !ok {
		t.Fatalf("expected shortcuts config bottom sheet dialog, texts=%v", ttShortcuts.Texts())
	}
	if sheet.Bounds.W < 380 || sheet.Bounds.Y+sheet.Bounds.H < 840 {
		t.Fatalf("expected full-width bottom-anchored shortcuts sheet, got %+v", sheet.Bounds)
	}
	if _, ok := ttShortcuts.AccessByRole(ui.RoleButton, tx.ShortcutsResetRecorded()); !ok {
		t.Fatalf("missing %q in shortcuts bottom sheet", tx.ShortcutsResetRecorded())
	}

	// 2. Thread Details commit dialog anchors to the bottom as an adaptive sheet on phone.
	wl := a.ensureLayout()
	blk := wl.Blocks[wl.activeWindow().FocusedBlockID]
	pv := a.agent.ensurePaneView(blk.ID)
	pv.tdLayout.tdCommitDialogOpen = true
	a.compactNavA.phoneOnSessionList = false
	ttCommit := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	ttCommit.SetInsets(59, 0, 34, 0)
	ttCommit.Frame()
	ttCommit.Frame()
	commitDlg, ok := ttCommit.AccessByRole(ui.RoleDialog, tx.TdCommitDialogTitle())
	if !ok {
		t.Fatalf("expected thread details commit dialog on phone, texts=%v", ttCommit.Texts())
	}
	if commitDlg.Bounds.W < 380 || commitDlg.Bounds.Y+commitDlg.Bounds.H < 840 {
		t.Fatalf("expected commit dialog anchored to phone bottom floor as sheet, got %+v", commitDlg.Bounds)
	}
}
