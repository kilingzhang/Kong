package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// openPanel opens the side panel of a chat, with nothing in it yet.
func (d *devicePair) openPanel(session string) *workspace.RightPanelPane {
	d.Helper()
	d.a.chatCtrl().SwitchBlockSession(d.blk, session)
	rpID := d.a.wsCtrl().EnsureWorkspaceRightPanelOpen(d.blk.ID)
	d.tt.SetSize(1400, 800)
	d.settle()
	return d.a.wsCtrl().EnsureRightPanelPane(rpID)
}

func (d *devicePair) named(prefix string) bool {
	return slices.ContainsFunc(d.tt.AccessAll(), func(el ui.AccessInfo) bool { return strings.HasPrefix(el.Name, prefix) })
}

// A chat of a project on the laptop whose agent is on build-box names the
// laptop beside what opens there, and lets a terminal or a screen open on
// build-box instead.
func TestPanelLauncherNamesAndPicksTheComputer(t *testing.T) {
	d := newDeviceTrio(t)
	tx, ws := d.a.msg(), d.a.wsCtrl()
	rp := d.openPanel("@" + deviceTestNodeID + "/sess-both")
	d.snapshot("panel-target-launcher")
	terminal := func() *kit.UIBlock {
		t.Helper()
		if len(rp.Surfaces) == 0 {
			t.Fatal("no tab opened")
		}
		return ws.EnsureLayout().Blocks[rp.Surfaces[len(rp.Surfaces)-1].SubBlockID]
	}
	here := tx.RpSurfaceTerminal() + ", laptop"

	// The menu opens without opening the row under it.
	d.press(ui.RolePopUpButton, here)
	if len(rp.Surfaces) != 0 {
		t.Fatal("the name opened the row")
	}
	d.snapshot("panel-target-menu")
	d.press(ui.RoleButton, "build-box, "+tx.ChatWhereAgent())
	blk := terminal()
	if kit.ServerIDForBlock(blk) != deviceTestNodeID || d.a.blockWorkspaceServerID(blk) != deviceTestNodeID || blk.ProjectID != "" {
		t.Fatalf("the terminal is on %q, works on %q in %q", blk.ServerID, d.a.blockWorkspaceServerID(blk), blk.ProjectID)
	}
	if cwd := d.a.terminalBlockCwd(blk); cwd != "" {
		t.Fatalf("it starts in %q, a folder build-box does not have", cwd)
	}
	if blk.AgentSessionID != "@"+deviceTestNodeID+"/sess-both" {
		t.Fatalf("it belongs to %q", blk.AgentSessionID)
	}
	title := tx.RpSurfaceTerminal() + " · build-box"
	if !d.named(title) {
		t.Fatalf("no tab %q, texts=%v", title, d.tt.Texts())
	}
	d.snapshot("panel-target-tab")

	// Closed and reopened, it is on build-box again.
	rpID := ws.RightPanelOwningSubBlock(blk.ID)
	ws.CloseRightPanelSurface(rpID, rp, rp.Surfaces[0].ID)
	if !ws.ReopenLastClosedRightPanelTab(d.blk.ID) {
		t.Fatal("nothing to reopen")
	}
	rp = ws.EnsureRightPanelPane(ws.EnsureWorkspaceRightPanelOpen(d.blk.ID))
	if got := kit.ServerIDForBlock(terminal()); got != deviceTestNodeID {
		t.Fatalf("reopened on %q", got)
	}

	// The + menu has the same names, and the row itself stays with the laptop.
	d.settle()
	d.press(ui.RoleButton, tx.RpAddSurfaceTooltip())
	d.press(ui.RolePopUpButton, here)
	d.snapshot("panel-target-add-menu")
	if !rp.AddMenuOpen {
		t.Fatal("the + menu closed under its own menu")
	}
	d.press(ui.RoleButton, "build-box, "+tx.ChatWhereAgent())
	if len(rp.Surfaces) != 2 || rp.AddMenuOpen || kit.ServerIDForBlock(terminal()) != deviceTestNodeID {
		t.Fatalf("%d tabs, menu open %v, last on %q", len(rp.Surfaces), rp.AddMenuOpen, terminal().ServerID)
	}
	d.press(ui.RoleButton, tx.RpAddSurfaceTooltip())
	d.press(ui.RoleButton, tx.RpSurfaceTerminal())
	if len(rp.Surfaces) != 3 || kit.ServerIDForBlock(terminal()) != devicesLaptopNodeID {
		t.Fatalf("%d tabs, last on %q", len(rp.Surfaces), terminal().ServerID)
	}
	if blk := terminal(); d.a.terminalBlockCwd(blk) != "/Users/someone/Site" {
		t.Fatalf("it starts in %q", d.a.terminalBlockCwd(blk))
	}
}

// Remote Desktop opens the screen of the computer that is picked.
func TestPanelLauncherOpensThePickedScreen(t *testing.T) {
	d := newDeviceTrio(t)
	tx := d.a.msg()
	d.openPanel("@" + deviceTestNodeID + "/sess-both")
	d.press(ui.RolePopUpButton, tx.RpSurfaceRemoteDesktop()+", laptop")
	d.press(ui.RoleButton, "build-box, "+tx.ChatWhereAgent())
	defer d.a.remoteDesktop().CloseAll(false)
	if got := d.a.remoteDesktop().RecordID(); got != deviceTestNodeID && got != deviceTestHostID {
		t.Fatalf("it shows the screen of %q", got)
	}
}

// With one computer there is nothing to tell apart.
func TestPanelLauncherOfOneComputerNamesNone(t *testing.T) {
	d := newDeviceTrio(t)
	tx := d.a.msg()
	for _, session := range []string{"sess-here", "@" + devicesLaptopNodeID + "/sess-laptop"} {
		d.openPanel(session)
		if d.named(tx.RpSurfaceTerminal() + ", ") {
			t.Errorf("%s names a computer", session)
		}
	}
}

// A terminal of an agent on this Mac starts in the home folder here, not in
// that of the project's computer.
func TestPanelTerminalOnThisMac(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	d := newDeviceTrio(t)
	rp := d.openPanel("sess-in")
	d.a.wsCtrl().OpenRightPanelSurface(d.blk.ID, workspace.RPKindTerminal, localServerID)
	blk := d.a.wsCtrl().EnsureLayout().Blocks[rp.Surfaces[0].SubBlockID]
	if kit.ServerIDForBlock(blk) != localServerID || d.a.blockWorkspaceServerID(blk) != localServerID || d.a.terminalBlockCwd(blk) != home {
		t.Fatalf("on %q in %q", d.a.blockWorkspaceServerID(blk), d.a.terminalBlockCwd(blk))
	}
}

// On a phone the names sit in the same rows, and the menu is a sheet.
func TestPanelLauncherNamesTheComputerOnAPhone(t *testing.T) {
	d := newDeviceTrio(t)
	tx, ws := d.a.msg(), d.a.wsCtrl()
	phone := false
	ws.NavB.PlatformDesktopOverride = &phone
	d.a.chatCtrl().SwitchBlockSession(d.blk, "@"+deviceTestNodeID+"/sess-both")
	d.tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true})
	d.tt.SetSize(390, 844)
	d.settle()
	rpID := ws.EnsureWorkspaceRightPanelOpen(d.blk.ID)
	ws.EnsureLayout().ActiveWindow().FocusedBlockID = rpID
	d.settle()
	rp := ws.EnsureRightPanelPane(rpID)
	d.snapshot("panel-target-phone")
	d.press(ui.RolePopUpButton, tx.RpSurfaceTerminal()+", laptop")
	d.snapshot("panel-target-phone-sheet")
	d.press(ui.RoleButton, "build-box, "+tx.ChatWhereAgent())
	if len(rp.Surfaces) != 1 || kit.ServerIDForBlock(ws.EnsureLayout().Blocks[rp.Surfaces[0].SubBlockID]) != deviceTestNodeID {
		t.Fatalf("%d tabs", len(rp.Surfaces))
	}

	// The + sheet has its own sheet of computers over it.
	d.press(ui.RoleButton, tx.RpAddSurfaceTooltip())
	d.press(ui.RolePopUpButton, tx.RpSurfaceTerminal()+", laptop")
	d.snapshot("panel-target-phone-add")
	d.press(ui.RoleButton, "build-box, "+tx.ChatWhereAgent())
	if len(rp.Surfaces) != 2 || rp.AddMenuOpen {
		t.Fatalf("%d tabs, sheet open %v", len(rp.Surfaces), rp.AddMenuOpen)
	}
}
