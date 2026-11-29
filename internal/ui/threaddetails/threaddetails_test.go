package threaddetails

import (
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"testing"
)

func TestResolveCardLayoutMatchesT3Code(t *testing.T) {
	for _, w := range []float32{0, 420, 760, 800, 900, 979} {
		if _, ok := ResolveCardLayout(w, 800, ChatLanePadding, MinChatWidth, 0); ok {
			t.Fatalf("paneW=%.0f should fall back to popover mode", w)
		}
	}
	for _, w := range []float32{980, 1072, 1152, 1440, 1800} {
		pl, ok := ResolveCardLayout(w, 800, ChatLanePadding, MinChatWidth, 0)
		if !ok {
			t.Fatalf("paneW=%.0f should allow inline mode", w)
		}
		if pl.Width != CardWidth || pl.Right != CardGap || pl.X != w-CardWidth-CardGap {
			t.Fatalf("paneW=%.0f unexpected placement: %+v", w, pl)
		}
	}
	if _, ok := ResolveCardLayout(1200, 180, ChatLanePadding, MinChatWidth, 0); ok {
		t.Fatal("expected short pane to fall back to popover")
	}
}

func TestResolveChatCanvasLayoutClearsCard(t *testing.T) {
	const maxChatW = float32(840)
	wideCard, ok := ResolveCardLayout(2000, 900, ChatLanePadding, MinChatWidth, 0)
	if !ok {
		t.Fatal("expected inline card at 2000px")
	}
	wideLane := ResolveChatCanvasLayout(2000, ChatLanePadding, maxChatW, &wideCard)
	if wideLane.InsetEnd != 0 || math.Abs(float64(wideLane.Left-(2000-maxChatW)/2)) > 0.01 {
		t.Fatalf("expected centered chat on ultra-wide canvas, got %+v", wideLane)
	}
}

func TestResolveCardDensityAndLineageWindow(t *testing.T) {
	if got := ResolveCardDensity(400, 320, 180); got != DensityFull {
		t.Fatalf("got %q, want full", got)
	}
	if got := ResolveCardDensity(260, 320, 180); got != DensityCompact {
		t.Fatalf("got %q, want compact", got)
	}
	if got := ResolveCardDensity(160, 320, 180); got != DensityEssential {
		t.Fatalf("got %q, want essential", got)
	}
	shown, hidden := ResolveLineageWindow(18, 0)
	if shown != LineageInitialCount || hidden != 12 {
		t.Fatalf("got (%d, %d), want (%d, 12)", shown, hidden, LineageInitialCount)
	}
}

func TestIsFinishedSubagentStatus(t *testing.T) {
	if !IsFinishedSubagentStatus(agentproto.SubagentStatusCompleted) || !IsFinishedSubagentStatus("error") {
		t.Fatal("expected settled statuses to return true")
	}
	if IsFinishedSubagentStatus(agentproto.SubagentStatusRunning) {
		t.Fatal("expected running status to return false")
	}
}

func TestCollectBranchListsAndPaneMenus(t *testing.T) {
	branches := []kongrpc.FSGitBranchItem{
		{Name: "main", Current: true},
		{Name: "feat/one"},
		{Name: "origin/feat/one", Remote: true},
	}
	res := collectBranchLists(branches, "feat")
	if !res.hasAnyRemote || res.exactLocal || len(res.localList) != 1 || len(res.remoteList) != 1 {
		t.Fatalf("unexpected branch filter result: %+v", res)
	}

	st := PaneState{
		Branch: &BranchState{WorkspacePopoverOpen: true},
		Commit: &CommitState{},
		MenusA: &MenusAState{BranchMenuOpen: true},
		MenusB: &MenusBState{},
		Layout: &LayoutState{},
	}
	if !st.AnyMenuOpen() {
		t.Fatal("expected AnyMenuOpen=true")
	}
	st.DismissTransient()
	if st.AnyMenuOpen() || st.Branch.WorkspacePopoverOpen {
		t.Fatal("expected DismissTransient to clear menus and popover")
	}

	tx := locales.In("en")
	if GitActionLabel(tx, "commit") == "" || ProjectScriptIconRef("test") != kit.ScriptTestIcon {
		t.Fatal("unexpected helper outputs")
	}
}
