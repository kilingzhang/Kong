package main

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

func TestMainWindowRendersP2PDiagnosticsDialog(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.subsystems.devices.P2PDiag.P2PDiagOpen = true
	tx := a.msg()

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill()
		a.renderGlobalRemoteModals(c, kit.Colors(false), false)
	}, 1000, 760)
	if !tt.HasText(tx.ServerP2PDiagTitle()) {
		t.Fatalf("expected the P2P diagnostics dialog in the main window, got texts %v", tt.Texts())
	}
}
