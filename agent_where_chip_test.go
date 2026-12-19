package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	devicesui "kong/internal/ui/devices"
)

// The chip under the message box is the one place a chat says where it
// works (docs/specs/devices.md 3.8). A new chat's chip opens the projects
// and, from them, Run on Another Device; the chip then names the device.
func TestWhereChipMovesANewChatToAnotherDevice(t *testing.T) {
	d := newDevicePair(t)
	tx := d.a.msg()
	d.showsModel("Default Model · High")
	chip, ok := d.tt.AccessByRole(ui.RolePopUpButton, "Kong")
	if !ok {
		t.Fatalf("no chip under the message box, texts=%v", d.tt.Texts())
	}
	d.tt.ClickAt(chip.Bounds.X+chip.Bounds.W/2, chip.Bounds.Y+chip.Bounds.H/2)
	d.tt.Frame()
	if !d.tt.HasText(tx.RunElsewhereMenu()) || !d.tt.HasText(tx.ChatOpenFolder()) {
		t.Fatalf("the picker lacks its two actions, texts=%v", d.tt.Texts())
	}
	d.snapshot("where-chip-01-picker")

	click(t, d.tt, tx.RunElsewhereMenu())
	if !d.tt.HasText(tx.RunElsewhereTitle()) || !d.tt.HasText(tx.RunElsewhereFilesHere()) || !d.tt.HasText("build-box") {
		t.Fatalf("Run on Another Device lacks a device, texts=%v", d.tt.Texts())
	}
	if _, ok := d.tt.AccessByRole(ui.RolePopup, tx.PaletteSectionProjects()); ok {
		t.Fatal("the projects stayed open under Run on Another Device")
	}
	d.snapshot("where-chip-02-run-elsewhere")

	click(t, d.tt, "build-box")
	click(t, d.tt, tx.DevicePlacementDone())
	if _, ok := d.tt.AccessByRole(ui.RolePopUpButton, "Kong · "+tx.ChatChipOn("build-box")); !ok {
		t.Fatalf("the chip does not name the device, texts=%v", d.tt.Texts())
	}
	if d.tt.HasText(tx.DevicePlacementThisDevice()) {
		t.Fatalf("a second place says where the chat works, texts=%v", d.tt.Texts())
	}
	d.snapshot("where-chip-03-on-build-box")
}

// An existing chat's chip picks nothing: resting the pointer on it shows
// both devices, clicking keeps the card open, and Open Device Page goes to
// the project's device.
func TestWhereChipShowsAnExistingChatsDevices(t *testing.T) {
	sess := agentproto.Session{
		ID: "sess-remote", ProjectID: deviceTestProj, Title: "Remote work", Status: "idle", MessageCount: 2,
		UserSelection: agentproto.ExecutionProfile{Driver: agentproto.DriverCodex, ServerID: deviceTestHostID, Model: "gpt-remote", Effort: "low"},
	}
	d := newDevicePair(t, sess)
	tx := d.a.msg()
	d.showsModel("GPT Remote · Low")
	label := "Kong · " + tx.ChatChipOn("build-box")
	chip, ok := d.tt.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("no chip %q, texts=%v", label, d.tt.Texts())
	}
	if _, ok := d.tt.AccessByRole(ui.RolePopUpButton, label); ok {
		t.Fatal("an existing chat's chip must not offer to pick")
	}
	cx, cy := chip.Bounds.X+chip.Bounds.W/2, chip.Bounds.Y+chip.Bounds.H/2
	d.tt.Move(cx, cy)
	d.tt.Frame()
	if d.tt.HasText(tx.ChatWhereAgent()) {
		t.Fatal("the card opened before the pointer rested on the chip")
	}
	d.tt.Advance(400 * time.Millisecond)
	d.tt.Frame()
	for _, want := range []string{tx.ChatWhereFiles(), tx.ChatWhereAgent(), "build-box", tx.ChatOpenDevicePage()} {
		if !d.tt.HasText(want) {
			t.Fatalf("the card lacks %q, texts=%v", want, d.tt.Texts())
		}
	}
	d.snapshot("where-chip-04-hover")
	d.a.prefs.Interface.Language = "zh-Hans"
	d.a.setLanguage("zh-Hans")
	d.tt.SetDark(true)
	d.tt.Move(cx+1, cy)
	d.snapshot("where-chip-05-hover-zh-dark")
	if zh := d.a.msg(); !d.tt.HasText(zh.ChatWhereAgent()) {
		t.Fatalf("the card closed while the pointer stayed, texts=%v", d.tt.Texts())
	}
	d.a.prefs.Interface.Language = "en"
	d.a.setLanguage("en")
	d.tt.SetDark(false)

	d.tt.Move(4, 400)
	d.tt.Advance(300 * time.Millisecond)
	d.tt.Frame()
	if d.tt.HasText(tx.ChatWhereAgent()) {
		t.Fatal("the card stayed after the pointer left")
	}

	d.tt.ClickAt(cx, cy)
	d.tt.Frame()
	d.tt.Move(4, 400)
	d.tt.Advance(300 * time.Millisecond)
	d.tt.Frame()
	if !d.tt.HasText(tx.ChatOpenDevicePage()) {
		t.Fatal("a click must keep the card open")
	}
	d.a.settings.Window.InWindowOpen = true // Settings in this window, not a native one
	click(t, d.tt, tx.ChatOpenDevicePage())
	if d.a.settings.Nav.Subpage != devicesui.DevicePageSubpage(localServerID) {
		t.Fatalf("Open Device Page opened %q", d.a.settings.Nav.Subpage)
	}
}
