package main

import (
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// paletteSelected returns the entry the palette's highlight is on.
func paletteSelected(t *testing.T, tt *testpreview.Tester) ui.AccessInfo {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleOption && info.Selected {
			return info
		}
	}
	t.Fatal("no palette entry is selected")
	return ui.AccessInfo{}
}

// TestQuickPaletteKeyboardScrollsIntoView checks that the arrows keep the
// highlighted entry in view: the content scrolls as little as shows it, and
// the scrollbar follows.
func TestQuickPaletteKeyboardScrollsIntoView(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	proj := agentproto.Project{
		ID:       "proj-1",
		Name:     "Kong",
		RootPath: t.TempDir(),
	}
	sessions := make([]agentproto.Session, 18)
	for i := range sessions {
		ts := int64(1700000000 + i)
		sessions[i] = agentproto.Session{
			ID:        fmt.Sprintf("sess-%02d", i+1),
			ProjectID: proj.ID,
			Title:     fmt.Sprintf("Session %02d", i+1),
			Status:    "idle",
			CreatedAt: ts,
			UpdatedAt: ts,
		}
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{proj},
		Sessions: sessions,
	})

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sessions[0].ID)
	tt.Frame()

	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	panel, ok := tt.Find(a.msg().PaletteTitle())
	if !ok {
		t.Fatal("missing palette panel")
	}
	inPanel := func(info ui.AccessInfo) bool {
		b := info.Bounds
		return b.H > 0 && b.Y >= panel.Y-0.5 && b.Y+b.H <= panel.Y+panel.H+0.5
	}
	if sel := paletteSelected(t, tt); !inPanel(sel) {
		t.Fatalf("first entry shows outside the panel: %+v in %+v", sel.Bounds, panel)
	}

	// Walking down past what the panel shows scrolls the entry into view.
	for i := 0; i < 15; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if sel := paletteSelected(t, tt); !inPanel(sel) {
			t.Fatalf("down %d: %q shows outside the panel: %+v in %+v", i+1, sel.Name, sel.Bounds, panel)
		}
	}

	// Walking back up the same way brings it back, and top shows again.
	for i := 0; i < 15; i++ {
		tt.Key(0, ui.KeyUp)
		tt.Frame()
		if sel := paletteSelected(t, tt); !inPanel(sel) {
			t.Fatalf("up %d: %q shows outside the panel: %+v in %+v", i+1, sel.Name, sel.Bounds, panel)
		}
	}
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
}

// accessNamed returns what assistive technology reads of the first element
// with role r and the accessible name name.
func accessNamed(tt *testpreview.Tester, r ui.Role, name string) (ui.AccessInfo, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == r && info.Name == name {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

// TestSidebarSearchKeyboardScrollsIntoView checks that the arrows in the
// sidebar's search keep the highlighted match in view the same way.
func TestSidebarSearchKeyboardScrollsIntoView(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	proj := agentproto.Project{
		ID:       "proj-1",
		Name:     "Kong",
		RootPath: t.TempDir(),
	}
	sessions := make([]agentproto.Session, 24)
	for i := range sessions {
		ts := int64(1700000000 + i)
		sessions[i] = agentproto.Session{
			ID:        fmt.Sprintf("match-sess-%02d", i+1),
			ProjectID: proj.ID,
			Title:     fmt.Sprintf("Match Session %02d", i+1),
			Status:    "idle",
			CreatedAt: ts,
			UpdatedAt: ts,
		}
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{proj},
		Sessions: sessions,
	})

	tt := newTester(t, a)
	tt.Frame()

	a.prefs.Shortcuts.Set("client.sidebar.filter.focus", "cmd+shift+f")
	tt.Key(ui.Super|ui.Shift, ui.KeyF)
	tt.Frame()
	tt.Type("Match Session")
	tt.Frame()

	const windowH = 760
	for i := 0; i < 20; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		matches := a.chatCtrl().AgentMatchingSessions(a.chatCtrl().State.SearchQuery)
		idx := a.chatCtrl().State.SidebarSearch.SearchHighlightIdx
		if idx < 0 || idx >= len(matches) {
			t.Fatalf("down %d: highlight %d of %d matches", i+1, idx, len(matches))
		}
		title := matches[idx].Title
		info, ok := accessNamed(tt, ui.RoleButton, title)
		if !ok {
			t.Fatalf("down %d: missing match row %q", i+1, title)
		}
		if info.Bounds.Y < 0 || info.Bounds.Y+info.Bounds.H > windowH {
			t.Fatalf("down %d: %q shows outside the sidebar: %+v", i+1, title, info.Bounds)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
}

// TestProjectFilterKeyboardScrollsIntoView checks that the arrows in the
// sidebar's project filter keep the highlighted row inside the popup.
func TestProjectFilterKeyboardScrollsIntoView(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	baseDir := t.TempDir()
	projects := make([]agentproto.Project, 16)
	for i := range projects {
		ts := int64(1700000000 + i)
		projects[i] = agentproto.Project{
			ID:        fmt.Sprintf("proj-%02d", i+1),
			Name:      fmt.Sprintf("Project %02d", i+1),
			RootPath:  filepath.Join(baseDir, fmt.Sprintf("proj-%02d", i+1)),
			CreatedAt: ts,
			UpdatedAt: ts,
		}
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: projects})

	tt := newTester(t, a)
	tt.Frame()
	click(t, tt, a.msg().SidebarProjectFilter())
	tt.Frame()
	if !a.chatCtrl().State.SidebarSearch.ProjectFilterOpen {
		t.Fatal("expected the project filter popup to open")
	}
	for i := 0; i < 14; i++ {
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		idx := a.chatCtrl().State.SidebarSearch.ProjectFilterHighlight
		filtered := a.chatCtrl().AgentFilteredProjects(a.chatCtrl().State.SidebarSearch.ProjectFilterQuery)
		name := ""
		switch {
		case idx == 0:
			name = a.msg().SidebarAllProjects()
		case idx > 0 && idx <= len(filtered):
			name = filtered[idx-1].Name
		default:
			name = a.msg().AgentAddProject()
		}
		if _, ok := findInPopup(tt, ui.RoleButton, name); !ok {
			t.Fatalf("down %d: %q shows outside the popup", i+1, name)
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
}
