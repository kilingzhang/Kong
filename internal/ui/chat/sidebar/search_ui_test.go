package sidebar

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSidebarSearchShowsScopeSemanticAndMatchedTurn(t *testing.T) {
	now := time.Now().UnixMilli()
	host := &testHost{
		motion:                  int(kit.MotionOff),
		projects:                []agentproto.Project{{ID: "proj", Name: "Kong", RootPath: "/tmp/kong"}},
		sessions:                []agentproto.Session{{ID: "sess-1", ProjectID: "proj", Title: "Semantic search result", Status: "idle", UpdatedAt: now}},
		searchSemanticEnabled:   true,
		searchSemanticAvailable: true,
		searchHits: map[string]agentproto.SessionSearchHit{
			"sess-1": {SessionID: "sess-1", Source: "semantic", Score: 0.9, Subtitle: "the turn that matched"},
		},
	}
	searchQuery := "semantic"
	ctrl := New(host, &SearchState{
		ProjectFilterIDs: map[string]bool{},
		MachineFilterIDs: map[string]bool{},
	}, &ShelfState{}, &PaletteState{}, &searchQuery)
	tx := locales.In("zh-Hans")

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 320, 700)
	tt.Frame()

	if !tt.HasText(tx.SidebarSearchScopeActive()) {
		t.Fatalf("expected scope chip, texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.SidebarSearchSemanticTag()) || !tt.HasText("the turn that matched") {
		t.Fatalf("expected semantic marker and matched turn subtitle, texts=%v", tt.Texts())
	}

	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarSearchScopeActive())
	if host.searchScope != agentproto.SessionSearchScopeUnarchived {
		t.Fatalf("expected scope to cycle to unarchived, got %q", host.searchScope)
	}
	if !tt.HasText(tx.SidebarSearchScopeUnarchived()) {
		t.Fatalf("expected unarchived scope label after click, texts=%v", tt.Texts())
	}

	clickRoleAtCenter(t, tt, ui.RoleButton, tx.SidebarSearchSemanticTag())
	if host.searchSemanticEnabled {
		t.Fatal("expected semantic toggle to turn off")
	}
}

func TestSidebarSearchShowsSemanticTagWithoutSubtitle(t *testing.T) {
	now := time.Now().UnixMilli()
	host := &testHost{
		motion:                  int(kit.MotionOff),
		projects:                []agentproto.Project{{ID: "proj", Name: "Kong", RootPath: "/tmp/kong"}},
		sessions:                []agentproto.Session{{ID: "sess-1", ProjectID: "proj", Title: "Semantic result", Status: "idle", UpdatedAt: now}},
		searchSemanticEnabled:   true,
		searchSemanticAvailable: true,
		searchHits: map[string]agentproto.SessionSearchHit{
			"sess-1": {SessionID: "sess-1", Source: "semantic", Score: 0.9},
		},
	}
	searchQuery := "semantic"
	ctrl := New(host, &SearchState{
		ProjectFilterIDs: map[string]bool{},
		MachineFilterIDs: map[string]bool{},
	}, &ShelfState{}, &PaletteState{}, &searchQuery)
	tx := locales.In("zh-Hans")

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Box(c).Fill().Background(p.SurfaceSubtle).Children(func() {
			ctrl.RenderBody(c, tTheme, p, m, 10)
		})
	}, 320, 700)
	tt.Frame()

	count := 0
	for _, text := range tt.Texts() {
		if text == tx.SidebarSearchSemanticTag() {
			count++
		}
	}
	if count < 2 {
		t.Fatalf("expected filter chip and row semantic tag, count=%d texts=%v", count, tt.Texts())
	}
}

func TestQuickPaletteIncludesArchivedSemanticHitInAllScope(t *testing.T) {
	now := time.Now().UnixMilli()
	archived := agentproto.Session{
		ID: "archived", ProjectID: "proj", Title: "Unrelated archive title",
		Status: "idle", ArchivedAt: &now, UpdatedAt: now,
	}
	host := &testHost{
		motion:           int(kit.MotionOff),
		projects:         []agentproto.Project{{ID: "proj", Name: "Kong", RootPath: "/tmp/kong"}},
		archivedSessions: []agentproto.Session{archived},
		searchScope:      agentproto.SessionSearchScopeAll,
		searchHits: map[string]agentproto.SessionSearchHit{
			"archived": {SessionID: "archived", Source: "semantic", Score: 0.9, Subtitle: "archived match"},
		},
		searchSessions: []agentproto.Session{archived},
	}
	searchQuery := ""
	ctrl := New(host, &SearchState{
		ProjectFilterIDs: map[string]bool{},
		MachineFilterIDs: map[string]bool{},
	}, &ShelfState{}, &PaletteState{}, &searchQuery)
	tx := locales.In("zh-Hans")

	var entries []PaletteEntry
	tt := ui.NewTester(func(c *ui.Context) {
		entries = ctrl.QuickPaletteEntries(c, &ui.Theme{Dark: false}, tx, "archived match")
	}, 320, 700)
	tt.Frame()

	var got *PaletteEntry
	for i := range entries {
		if entries[i].Kind == PaletteEntrySession && entries[i].sess != nil && entries[i].sess.ID == "archived" {
			got = &entries[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("expected archived semantic hit in palette, entries=%+v", entries)
	}
	if got.subtitle != "archived match" || got.tag != tx.SidebarSearchSemanticTag() {
		t.Fatalf("unexpected archived palette decoration: %+v", *got)
	}

	host.searchScope = agentproto.SessionSearchScopeActive
	tt.Frame()
	for _, entry := range entries {
		if entry.Kind == PaletteEntrySession && entry.sess != nil && entry.sess.ID == "archived" {
			t.Fatal("active scope must exclude archived palette sessions")
		}
	}
}

func TestPaletteSessionSearchSkipsCommandMode(t *testing.T) {
	if got := paletteSessionSearchQuery("> 设置"); got != "" {
		t.Fatalf("command-only palette query should not search sessions, got %q", got)
	}
	if got := paletteSessionSearchQuery("  部署失败  "); got != "部署失败" {
		t.Fatalf("session query = %q", got)
	}
}
