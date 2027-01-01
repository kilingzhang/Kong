package sidebar

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestSidebarMovedBotWorkShowsBadgeAndMoveBackMenu(t *testing.T) {
	now := time.Now().UnixMilli()
	h := &testHost{
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong", RootPath: "/Users/dev/Kong"}},
		sessions: []agentproto.Session{
			{ID: "sess-normal", ProjectID: "proj-1", Title: "Regular task", Status: "idle", CreatedAt: now - 5000, UpdatedAt: now - 5000},
			{ID: "sess-bot-work", ProjectID: "proj-1", Title: "Health data sync", BotID: "b1", ShowInSessions: true, Status: "running", CreatedAt: now - 2000, UpdatedAt: now - 1000},
		},
		botSources: map[string]BotSourceInfo{
			"b1": {
				Name: "Assistant",
				Face: kit.BotFace{BotAvatar: agentproto.BotAvatar{Shape: "cat", Color: "violet"}, ID: "b1", Still: true},
			},
		},
		menuBuilders: map[string]func() []kit.ActionSheetItem{},
	}
	var q string
	search := SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}
	shelves := ShelfState{WorkingExpanded: true}
	palette := PaletteState{}
	ctrl := New(h, &search, &shelves, &palette, &q)
	tx := h.Tx(nil)

	tt := ui.NewTesterWith(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 300, 520, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	tt.Frame()

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "sidebar-moved-bot-work.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	if !tt.HasText("Health data sync") || !tt.HasText("Regular task") {
		t.Fatalf("expected both normal and moved bot session in sidebar, texts=%v", tt.Texts())
	}
	if !tt.HasText("Assistant") {
		t.Fatalf("expected Bot source badge text in sidebar row, texts=%v", tt.Texts())
	}

	// The menu of moved work of a Bot offers to take it out of the list; that of a normal session does not.
	var botMenu, normalMenu func() []kit.ActionSheetItem
	for k, fn := range h.menuBuilders {
		switch {
		case strings.HasSuffix(k, "sess-bot-work"):
			botMenu = fn
		case strings.HasSuffix(k, "sess-normal"):
			normalMenu = fn
		}
	}
	if botMenu == nil || normalMenu == nil {
		t.Fatalf("missing session context menus, keys=%d", len(h.menuBuilders))
	}
	for _, it := range normalMenu() {
		if it.Label == tx.HelperTakeOutOfList() {
			t.Fatal("a session of the user cannot leave the list")
		}
	}
	foundBack := false
	for _, it := range botMenu() {
		if it.Label == tx.HelperTakeOutOfList() {
			it.Run()
			foundBack = true
		}
	}
	if !foundBack {
		t.Fatal("the menu of moved Bot work cannot take it out of the list")
	}
	if len(h.showInSess) != 1 || h.showInSess[0].id != "sess-bot-work" || h.showInSess[0].show {
		t.Fatalf("showInSess = %+v, want [{sess-bot-work false}]", h.showInSess)
	}
}
