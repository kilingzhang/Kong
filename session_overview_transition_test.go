package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestSessionOverviewTransitionKeepsLiveThoughtScrollHandlesSeparate(t *testing.T) {
	a, runningID, _ := overviewTestApp(t)
	a.motion = int(kit.MotionSnappy)

	tt := testpreview.NewTester(t, a.inWindow(), 1440, 900)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	a.chatCtrl().BindActivePaneToSession(runningID)
	tt.Frame()
	liveThought := "Checking the live subscription path"
	if _, ok := tt.Find(liveThought); !ok {
		t.Fatalf("workspace chat pane did not render the live thought: %v", tt.Texts())
	}
	if !tt.HasText("Running go test ./internal/ui/overview") {
		t.Fatalf("workspace chat pane did not render the live command: %v", tt.Texts())
	}

	a.ToggleSessionOverview()
	// Mid transition both the workspace chat pane and the overview cards are
	// rendered in the same frame for the same session.
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleRegion, a.tx().OverviewTitle()); !ok {
		t.Fatalf("overview did not stay visible after the transition: %v", tt.Texts())
	}
	if !tt.HasText("Running go test ./internal/ui/overview") {
		t.Fatalf("overview card stopped rendering the live transcript: %v", tt.Texts())
	}

	a.ToggleSessionOverview()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if a.sessionOverviewOpen() {
		t.Fatal("overview did not close")
	}
	if !tt.HasText("Running go test ./internal/ui/overview") {
		t.Fatalf("workspace chat pane lost the live transcript after closing the overview: %v", tt.Texts())
	}
}
