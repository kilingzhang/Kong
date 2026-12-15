package kit

import "testing"

// The Bots side has one window of its own. Turning to it and back leaves the
// session windows as they were.
func TestBotsSideKeepsTheSessions(t *testing.T) {
	wl := NewWorkspaceLayout()
	first := wl.ActiveWindow()
	second := wl.AddWindow(BlockKindAgentChat)
	if wl.InBots() || wl.BotChatBlock() != nil || wl.BotsWindow() != nil {
		t.Fatal("a new layout has no Bots side yet")
	}
	blk := wl.ShowBots()
	if blk == nil || blk.Kind != BlockKindAgentChat || !wl.InBots() {
		t.Fatalf("block = %+v, in bots = %v", blk, wl.InBots())
	}
	if got := wl.SessionWindows(); len(got) != 2 || got[0] != first || got[1] != second {
		t.Fatalf("session windows = %v", got)
	}
	if again := wl.ShowBots(); again != blk || len(wl.Windows) != 3 {
		t.Fatalf("the second look made another place, %d windows", len(wl.Windows))
	}
	if win := wl.ShowSessions(); win != second || wl.InBots() {
		t.Fatalf("back in %+v, want the window the user came from", win)
	}

	// Without a session window left, Sessions still has a place to show.
	wl.ShowBots()
	wl.Windows = []*WorkspaceWindow{wl.BotsWindow()}
	if win := wl.ShowSessions(); win == nil || win.IsBots() || wl.InBots() {
		t.Fatalf("window = %+v", win)
	}
}
