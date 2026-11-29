package main

import (
	"bytes"
	"image/png"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

// newWideTester gives the preview pane enough width for its folder crumbs.
func newWideTester(t *testing.T, a *app) *testpreview.Tester {
	t.Helper()
	tt := testpreview.NewTester(t, a.view, 1600, 900)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()
	return tt
}

func saveBreadcrumbSnapshot(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFilePreviewCrumbSegments(t *testing.T) {
	project := t.TempDir()
	deep := filepath.Join(project, "docs", "guides", "intro.md")
	labels, dirs := kit.FilePreviewCrumbSegments(deep, project)
	if len(labels) != 2 || labels[0] != "docs" || labels[1] != "guides" {
		t.Fatalf("labels = %v", labels)
	}
	if dirs[0] != filepath.Join(project, "docs") || dirs[1] != filepath.Join(project, "docs", "guides") {
		t.Fatalf("dirs = %v", dirs)
	}

	if labels, _ := kit.FilePreviewCrumbSegments(filepath.Join(project, "README.md"), project); len(labels) != 0 {
		t.Fatalf("root file crumbs = %v", labels)
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no home directory")
	}
	homeFile := filepath.Join(home, ".codex", "skills", "demo", "references", "guide.md")
	labels, dirs = kit.FilePreviewCrumbSegments(homeFile, "")
	if len(labels) != 5 || labels[0] != "~" || labels[4] != "references" {
		t.Fatalf("home labels = %v", labels)
	}
	if dirs[0] != home || dirs[4] != filepath.Join(home, ".codex", "skills", "demo", "references") {
		t.Fatalf("home dirs = %v", dirs)
	}

	labels, dirs = kit.FilePreviewCrumbSegments("/opt/kong/data/file.md", "")
	if len(labels) != 3 || labels[0] != "opt" || dirs[0] != "/opt" || dirs[2] != "/opt/kong/data" {
		t.Fatalf("outside labels=%v dirs=%v", labels, dirs)
	}
}

func TestFilePreviewBreadcrumbOpensFolderInExplorer(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	docsDir := filepath.Join(proj.RootPath, "docs")
	contextTestWrite(t, filepath.Join(docsDir, "guide.md"), "# Guide\n")
	tt := newWideTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: filepath.Join(docsDir, "guide.md")})
	tt.Frame()
	if !tt.HasText("docs") {
		t.Fatalf("breadcrumb segment missing: %v", tt.Texts())
	}
	click(t, tt, "docs")
	tt.Frame()

	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindExplorer)
	if blk == nil {
		t.Fatal("breadcrumb did not open the Explorer")
	}
	if got := a.explorer().ExplorerRoot(blk.ID); got != docsDir {
		t.Fatalf("explorer root = %q, want %q", got, docsDir)
	}
	if !tt.HasText("guide.md") {
		t.Fatalf("explorer does not list the folder: %v", tt.Texts())
	}
}

func TestFilePreviewBreadcrumbExpandsCollapsedPath(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	deepDir := filepath.Join(proj.RootPath, "a", "b", "c", "d")
	contextTestWrite(t, filepath.Join(deepDir, "note.md"), "# Note\n")
	tt := newWideTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: filepath.Join(deepDir, "note.md")})
	tt.Frame()
	if !tt.HasText(a.msg().FilePreviewCrumbExpand()) {
		t.Fatalf("collapsed breadcrumb expand control missing: %v", tt.Texts())
	}
	saveBreadcrumbSnapshot(t, tt, "breadcrumb-collapsed")
	click(t, tt, a.msg().FilePreviewCrumbExpand())
	tt.Frame()
	saveBreadcrumbSnapshot(t, tt, "breadcrumb-expanded")
	for _, seg := range []string{"a", "b", "c", "d"} {
		found := false
		for _, info := range tt.AccessAll() {
			if info.Name == seg {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expanded breadcrumb missing %q: %v", seg, tt.Texts())
		}
	}
}

// headerAccess finds the element with name in the chat pane header, which
// sits above the composer and to the right of the sidebar.
func headerAccess(tt *testpreview.Tester, name string) (ui.AccessInfo, bool) {
	var best ui.AccessInfo
	found := false
	for _, info := range tt.AccessAll() {
		if info.Name != name || info.Bounds.X < 280 {
			continue
		}
		if !found || info.Bounds.Y < best.Bounds.Y {
			best = info
			found = true
		}
	}
	return best, found
}

func TestChatHeaderBreadcrumbsNavigate(t *testing.T) {
	h, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	other, otherSnap, err := h.svc.AddProject("Other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(otherSnap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	sessCrumb, ok := headerAccess(tt, s1.Title)
	if !ok {
		t.Fatalf("session breadcrumb missing: %v", tt.Texts())
	}
	tt.ClickAt(sessCrumb.Bounds.X+sessCrumb.Bounds.W/2, sessCrumb.Bounds.Y+sessCrumb.Bounds.H/2)
	tt.Frame()
	if !a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("session breadcrumb did not open the quick switcher")
	}
	saveBreadcrumbSnapshot(t, tt, "header-session-switcher")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.PaletteNav.PaletteOpen {
		t.Fatal("quick switcher did not close")
	}

	projCrumb, ok := headerAccess(tt, kit.ProjectDisplayName(a.msg(), proj))
	if !ok {
		t.Fatalf("project breadcrumb missing: %v", tt.Texts())
	}
	tt.ClickAt(projCrumb.Bounds.X+projCrumb.Bounds.W/2, projCrumb.Bounds.Y+projCrumb.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(a.msg().AgentAddProject()) {
		t.Fatalf("project switcher did not open: %v", tt.Texts())
	}
	saveBreadcrumbSnapshot(t, tt, "header-project-menu")
	click(t, tt, kit.ProjectDisplayName(a.msg(), other))
	tt.Frame()
	activeWin := a.wsCtrl().EnsureLayout().ActiveWindow()
	chatBlk := a.wsCtrl().EnsureLayout().Blocks[activeWin.FocusedBlockID]
	if chatBlk == nil || chatBlk.Kind != blockKindAgentChat {
		t.Fatalf("focused block = %+v", chatBlk)
	}
	if paneProj, ok := a.chatCtrl().AgentPaneProject(chatBlk); !ok || paneProj.ID != other.ID {
		t.Fatalf("pane project = %+v, want %s", paneProj, other.ID)
	}
}
