package main

import (
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/chat/gitpanel"
	"kong/internal/ui/kit"
)

const (
	gitChangesDefaultFileListH float32 = 200
	gitChangesMinFileListH     float32 = 40
	gitChangesMinDiffPaneH     float32 = 120
)

func gitChangesFileListNaturalH(count int, touchUI bool) float32 {
	if count <= 0 {
		return 0
	}
	rowH := float32(28)
	if touchUI {
		rowH = 44
	}
	return 12 + float32(count)*rowH + float32(count-1)*2
}

func setupGitChangesTestApp(t *testing.T, fileCount int) (*app, *UIBlock, *gitpanel.Pane) {
	t.Helper()
	a := newApp()
	a.material = 1
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 1

	root := "/tmp/kong-git-changes-test-repo"
	proj := agentproto.Project{
		ID:       "proj-diff-resize",
		Name:     "Kong",
		RootPath: root,
	}
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{proj},
	})
	a.chatCtrl().State.SidebarSearch.SelectedProjectID = proj.ID

	wl := a.wsCtrl().EnsureLayout()
	blk := &UIBlock{
		ID:                "blk-git-changes-test",
		Kind:              blockKindGitChanges,
		ServerID:          localServerID,
		ProjectID:         proj.ID,
		GitChangesBaseRef: "HEAD",
	}
	wl.Blocks[blk.ID] = blk

	files := make([]kongrpc.FSGitFileChange, 0, fileCount)
	for i := 0; i < fileCount; i++ {
		name := fmt.Sprintf("pkg/file_%02d.go", i)
		status := "M"
		if i == 0 {
			name = ".cua-xcode-cloud/after-permissions.jpg"
			status = "U"
		}
		files = append(files, kongrpc.FSGitFileChange{
			Path:      name,
			Status:    status,
			Additions: (i + 1) * 5,
			Deletions: i * 2,
			Binary:    i == 0,
		})
	}

	gp := a.gitPanel().EnsurePane(blk.ID)
	gp.ServerID = localServerID
	gp.RootPath = root
	gp.BaseRef = "HEAD"
	gp.HasLoaded = true
	gp.Summary = kongrpc.FSGitSummaryOutput{
		IsRepo:         true,
		Root:           root,
		EffectiveBase:  "HEAD",
		ChangedFiles:   len(files),
		TotalAdditions: 120,
		TotalDeletions: 45,
		Files:          files,
	}
	gp.SelectedPath = files[0].Path
	gp.FileDiffs[files[0].Path] = &gitpanel.FileDiffCache{
		Binary: true,
	}
	if len(files) > 1 {
		gp.FileDiffs[files[1].Path] = &gitpanel.FileDiffCache{
			Data: kit.ParsePatchPreview("diff --git a/pkg/file_01.go b/pkg/file_01.go\n--- a/pkg/file_01.go\n+++ b/pkg/file_01.go\n@@ -1,2 +1,3 @@\n package pkg\n-func old() {}\n+func updated() {}\n+func extra() {}\n"),
		}
	}
	return a, blk, gp
}

func saveTesterPNG(t *testing.T, tt *ui.Tester, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir render dir: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create png: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode png: %v", err)
	}
}

func dragVertical(tt *ui.Tester, x, y0, y1 float32) {
	tt.Press(x, y0)
	tt.Move(x, y1)
	tt.Release(x, y1)
	tt.Frame()
}

func TestGitChangesFileListDragResize(t *testing.T) {
	a, blk, gp := setupGitChangesTestApp(t, 20)

	const paneW = 420
	const paneH = 760
	var fileH, stackH, stackY float32
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			a.gitPanel().RenderBlock(c, c.Theme(), p, kit.Metrics(false), blk.ID, false, float32(paneW))
		})
		fileH = gp.SplitDrag.FilePaneHandle.Bounds(c).H
		sb := gp.SplitDrag.StackHandle.Bounds(c)
		stackH = sb.H
		stackY = sb.Y
	}, paneW, paneH)
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()

	resizer, ok := tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	if !ok {
		t.Fatalf("expected splitter accessibility node %q; texts=%v", a.msg().GitChangesResizeFileList(), tt.Texts())
	}
	if math.Abs(float64(fileH-gitChangesDefaultFileListH)) > 1 {
		t.Fatalf("initial file list height = %.1f, want %.1f", fileH, gitChangesDefaultFileListH)
	}

	// Verify diff header & binary empty state sit directly below the file list.
	diffBefore, ok := tt.Find(a.msg().GitChangesBinaryFile())
	if !ok {
		t.Fatalf("expected binary diff placeholder %q to be visible; texts=%v", a.msg().GitChangesBinaryFile(), tt.Texts())
	}
	if diffBefore.Y <= resizer.Bounds.Y {
		t.Fatalf("expected diff body (Y=%.1f) below resizer (Y=%.1f)", diffBefore.Y, resizer.Bounds.Y)
	}

	// Hover shows vertical resize cursor.
	cx := resizer.Bounds.X + resizer.Bounds.W/2
	cy := resizer.Bounds.Y + resizer.Bounds.H/2
	tt.Move(cx, cy)
	tt.Frame()
	if got := tt.Cursor(); got != ui.CursorResizeNS {
		t.Fatalf("hover cursor = %v, want ui.CursorResizeNS", got)
	}
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		saveTesterPNG(t, tt, renderDir, "01-default-hover.png")
	}

	// 1. Drag downward by +150pt to expand the file list.
	dragVertical(tt, cx, cy, cy+150)
	tt.Frame()

	if math.Abs(float64(fileH-(gitChangesDefaultFileListH+150))) > 2 {
		t.Fatalf("after +150 drag: file list height = %.1f, want ~%.1f (gp=%.1f blk=%.1f)",
			fileH, gitChangesDefaultFileListH+150, gp.SplitDrag.FileListHeight, blk.GitChangesFileListHeight)
	}
	if blk.GitChangesFileListHeight != gp.SplitDrag.FileListHeight {
		t.Fatalf("persisted heights out of sync: gp=%.1f blk=%.1f",
			gp.SplitDrag.FileListHeight, blk.GitChangesFileListHeight)
	}
	diffAfter, ok := tt.Find(a.msg().GitChangesBinaryFile())
	if !ok || diffAfter.Y <= diffBefore.Y+50 {
		t.Fatalf("expected diff body to shift down after expanding file list: before=%.1f after=%.1f ok=%v", diffBefore.Y, diffAfter.Y, ok)
	}
	if renderDir := os.Getenv("KONG_RENDER_DIR"); renderDir != "" {
		resizerNow, _ := tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
		tt.Move(resizerNow.Bounds.X+resizerNow.Bounds.W/2, resizerNow.Bounds.Y+resizerNow.Bounds.H/2)
		tt.Frame()
		saveTesterPNG(t, tt, renderDir, "02-expanded-hover.png")
	}

	// 2. Drag upward past minimum clamp -> clamps cleanly to gitChangesMinFileListH.
	resizer, ok = tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	if !ok {
		t.Fatal("splitter disappeared after expanding")
	}
	cy = resizer.Bounds.Y + resizer.Bounds.H/2
	dragVertical(tt, cx, cy, cy-420)
	tt.Frame()

	if math.Abs(float64(fileH-gitChangesMinFileListH)) > 1 {
		t.Fatalf("after upward clamp drag: file list height = %.1f, want %.1f", fileH, gitChangesMinFileListH)
	}

	// 3. Drag downward past maximum clamp -> preserves at least gitChangesMinDiffPaneH.
	resizer, ok = tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	if !ok {
		t.Fatal("splitter disappeared at minimum height")
	}
	cy = resizer.Bounds.Y + resizer.Bounds.H/2
	dragVertical(tt, cx, cy, cy+900)
	tt.Frame()

	wantMax := stackH - gitChangesMinDiffPaneH
	if math.Abs(float64(fileH-wantMax)) > 2 {
		t.Fatalf("after downward clamp drag: file list height = %.1f, want ~%.1f (stackH=%.1f)", fileH, wantMax, stackH)
	}

	// 4. Double-click resets back to gitChangesDefaultFileListH.
	resizer, ok = tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	if !ok {
		t.Fatal("splitter disappeared at maximum height")
	}
	cy = resizer.Bounds.Y + resizer.Bounds.H/2
	tt.ClickAt(cx, cy)
	tt.ClickAt(cx, cy)
	tt.Frame()

	if math.Abs(float64(fileH-gitChangesDefaultFileListH)) > 1 {
		t.Fatalf("after double click reset: file list height = %.1f, want %.1f", fileH, gitChangesDefaultFileListH)
	}

	// 5. Keyboard nudge adjusts height by +-20pt when focused.
	resizer, _ = tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	cy = resizer.Bounds.Y + resizer.Bounds.H/2
	tt.ClickAt(cx, cy)
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if math.Abs(float64(fileH-(gitChangesDefaultFileListH+20))) > 1 {
		t.Fatalf("after KeyDown: file list height = %.1f, want %.1f", fileH, gitChangesDefaultFileListH+20)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if math.Abs(float64(fileH-gitChangesDefaultFileListH)) > 1 {
		t.Fatalf("after KeyUp: file list height = %.1f, want %.1f", fileH, gitChangesDefaultFileListH)
	}

	// 6. Collapse hides resizer and preserves resized height when expanded again.
	resizer, _ = tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	cy = resizer.Bounds.Y + resizer.Bounds.H/2
	dragVertical(tt, cx, cy, cy+110)
	tt.Frame()
	wantPreserved := fileH

	// Click the diff header toggle directly below the divider seam to collapse.
	resizer, _ = tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	diffHdrClickY := resizer.Bounds.Y + resizer.Bounds.H/2 + 16
	tt.ClickAt(cx, diffHdrClickY)
	tt.Frame()
	if !gp.SplitDrag.FilesCollapsed {
		t.Fatal("clicking diff header toggle did not collapse file list")
	}
	if _, stillShown := tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList()); stillShown {
		t.Fatal("expected splitter to be hidden while file list is collapsed")
	}

	// Click the diff header toggle (now at the top of the stack) to expand again.
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	tt.ClickAt(cx, stackY+16)
	tt.Frame()
	if gp.SplitDrag.FilesCollapsed {
		t.Fatal("clicking diff header toggle did not expand file list")
	}
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(fileH-wantPreserved)) > 1 {
		t.Fatalf("re-expanded file list height = %.1f, want preserved %.1f", fileH, wantPreserved)
	}
}

func TestGitChangesSideBySideLayoutIntact(t *testing.T) {
	a, blk, gp := setupGitChangesTestApp(t, 10)
	var fileRect ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			a.gitPanel().RenderBlock(c, c.Theme(), p, kit.Metrics(false), blk.ID, false, 840)
		})
		fileRect = gp.SplitDrag.FilePaneHandle.Bounds(c)
	}, 840, 640)
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()

	// Side-by-side mode uses 250pt left file list and does not show the stacked vertical resizer.
	if _, hasVerticalSplitter := tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList()); hasVerticalSplitter {
		t.Fatal("did not expect vertical splitter in side-by-side mode")
	}
	diffRect, ok := tt.Find(a.msg().GitChangesBinaryFile())
	if !ok {
		t.Fatal("expected binary diff placeholder in side-by-side mode")
	}
	if diffRect.X <= 250 {
		t.Fatalf("expected diff body to render to the right of 250pt file list, got X=%.1f (fileRect=%+v)", diffRect.X, fileRect)
	}
}

func TestGitChangesFileListCompactAndSingleFileResizeBounds(t *testing.T) {
	// 2 files: natural height is 70pt (12 + 28*2 + 2). Dragging up shrinks from 70pt immediately.
	a, blk, gp := setupGitChangesTestApp(t, 2)
	var fileH float32
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			a.gitPanel().RenderBlock(c, c.Theme(), p, kit.Metrics(false), blk.ID, false, 420)
		})
		fileH = gp.SplitDrag.FilePaneHandle.Bounds(c).H
	}, 420, 640)
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()

	nat2 := gitChangesFileListNaturalH(2, false)
	if math.Abs(float64(fileH-nat2)) > 1 {
		t.Fatalf("2-file natural height = %.1f, want %.1f", fileH, nat2)
	}
	resizer, ok := tt.AccessByRole(ui.RoleSplitter, a.msg().GitChangesResizeFileList())
	if !ok {
		t.Fatal("expected splitter for 2-file list")
	}
	cx := resizer.Bounds.X + resizer.Bounds.W/2
	cy := resizer.Bounds.Y + resizer.Bounds.H/2
	dragVertical(tt, cx, cy, cy-20)
	tt.Frame()
	if math.Abs(float64(fileH-(nat2-20))) > 2 {
		t.Fatalf("after -20pt drag on 2-file list: height = %.1f, want ~%.1f", fileH, nat2-20)
	}

	// 1 file: natural height equals minH (40pt), so no inert splitter is shown.
	a1, blk1, gp1 := setupGitChangesTestApp(t, 1)
	var fileH1 float32
	tt1 := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			a1.gitPanel().RenderBlock(c, c.Theme(), p, kit.Metrics(false), blk1.ID, false, 420)
		})
		fileH1 = gp1.SplitDrag.FilePaneHandle.Bounds(c).H
	}, 420, 640)
	tt1.SetDark(true)
	tt1.Frame()
	tt1.Frame()
	if math.Abs(float64(fileH1-gitChangesMinFileListH)) > 1 {
		t.Fatalf("1-file height = %.1f, want %.1f", fileH1, gitChangesMinFileListH)
	}
	if _, ok := tt1.AccessByRole(ui.RoleSplitter, a1.msg().GitChangesResizeFileList()); ok {
		t.Fatal("expected no splitter when only 1 file is shown")
	}
}

func TestGitChangesBaseBranchSelectPopupScrolls(t *testing.T) {
	a, blk, gp := setupGitChangesTestApp(t, 2)
	gp.Branches = make([]kongrpc.FSGitBranchItem, 0, 24)
	for i := 0; i < 24; i++ {
		gp.Branches = append(gp.Branches, kongrpc.FSGitBranchItem{Name: fmt.Sprintf("feature/branch-%02d", i)})
	}

	const winW, paneW, paneH = 900, 420, 640
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		ui.Box(c).Fill().Background(p.Canvas).Children(func() {
			ui.Box(c).Width(paneW).FillHeight().Children(func() {
				a.gitPanel().RenderBlock(c, c.Theme(), p, kit.Metrics(false), blk.ID, false, paneW)
			})
		})
	}, winW, paneH)
	tt.SetDark(true)
	tt.Frame()

	btn, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().GitChangesBasePrefix("HEAD"))
	if !ok {
		t.Fatal("expected base branch select trigger")
	}
	tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
	tt.Frame()

	var listBox ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleListBox {
			listBox = info.Bounds
			break
		}
	}
	if listBox.H <= 0 || listBox.H > 260.5 {
		t.Fatalf("base branch RoleListBox bounds = %+v, want 0 < H <= 260", listBox)
	}
	tt.Key(0, ui.KeyEnd)
	tt.Frame()
	lastRect, ok := tt.Find("feature/branch-23")
	if !ok || lastRect.Y < listBox.Y-0.5 || lastRect.Y+lastRect.H > listBox.Y+listBox.H+0.5 {
		t.Fatalf("after KeyEnd, feature/branch-23 at %+v (found=%v), outside RoleListBox %+v", lastRect, ok, listBox)
	}
}
