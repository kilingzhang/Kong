package kit

import "testing"

// The Bots and the tasks each have one window of their own. Turning to them and
// back leaves the session windows as they were.
func TestSidesKeepTheSessions(t *testing.T) {
	wl := NewWorkspaceLayout()
	first := wl.ActiveWindow()
	second := wl.AddWindow(BlockKindAgentChat)
	if wl.InBots() || wl.BotChatBlock() != nil || wl.SideWindow(WindowKindBots) != nil || wl.Side() != "" {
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
	tasks := wl.ShowTasks()
	if tasks == nil || tasks.Kind != BlockKindTasks || !wl.InTasks() || wl.InBots() || wl.TasksBlock() != tasks || wl.BotChatBlock() != blk {
		t.Fatalf("block = %+v on the side %q", tasks, wl.Side())
	}
	if !wl.InPage() || wl.PageBlock(wl.ActiveWindow()) != tasks {
		t.Fatal("the tasks are a page")
	}
	wl.ShowSchedules()
	if page := wl.PageBlock(wl.ActiveWindow()); page == nil || page.Kind != BlockKindSchedules || !wl.InSchedules() || !wl.InPage() || wl.InTasks() {
		t.Fatalf("block = %+v on the side %q", page, wl.Side())
	}
	if win := wl.ShowSessions(); win != second || wl.Side() != "" {
		t.Fatalf("back in %+v, want the window the user came from", win)
	}

	// Without a session window left, Sessions still has a place to show.
	wl.ShowBots()
	wl.Windows = []*WorkspaceWindow{wl.SideWindow(WindowKindBots), wl.SideWindow(WindowKindTasks), wl.SideWindow(WindowKindSchedules)}
	if win := wl.ShowSessions(); win == nil || win.IsBots() || wl.InBots() {
		t.Fatalf("window = %+v", win)
	}
}
