package explorer

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

// previewTest opens files of host-a in one pane.
type previewTest struct {
	t  *testing.T
	h  *remoteLoadHost
	ex *Controller
	fp *filePreviewPane
}

func newPreviewTest(t *testing.T) *previewTest {
	h := newRemoteLoadHost()
	h.dir = t.TempDir()
	h.blocks["fp-1"] = BlockRef{ID: "fp-1", Kind: kit.BlockKindFilePreview, ServerID: "host-a"}
	ex := New(h)
	h.ex = ex
	return &previewTest{t: t, h: h, ex: ex, fp: ex.ensureFilePreviewPane("fp-1")}
}

func (p *previewTest) open(path string) { p.openAt(path, 0) }

func (p *previewTest) openAt(path string, line int) {
	p.ex.OpenPreviewTarget("fp-1", kit.FilePreviewTarget{Path: path, ServerID: "host-a", Line: line}, "/repo")
}

func (p *previewTest) shows(want string) {
	p.t.Helper()
	if got := p.fp.textContent; got != want {
		p.t.Fatalf("shows %.60q, want %.60q", got, want)
	}
	if buf := p.fp.edState.Buffer; buf == nil || buf.String() != want {
		p.t.Fatal("the editor holds something else than what shows")
	}
}

func (p *previewTest) window(width, height int) *testpreview.Tester {
	p.t.Setenv("CI", "true")
	return testpreview.NewTester(p.t, func(c *ui.Context) {
		p.ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme: c.Theme(), Palette: kit.Colors(c.Theme().Dark), BlockID: "fp-1", PaneW: float32(width),
		})
	}, width, height)
}

func testPicture(t *testing.T, w, h int, c color.Color) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		img.Set(i%w, i/w, c)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestPreviewShowsAKnownFileAtOnce(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "package a\n")
	p.h.put("/repo/b.go", "package b\n")
	p.open("/repo/a.go")
	p.open("/repo/b.go")
	p.shows("package b\n")

	p.h.bytesSent()
	p.h.questions()
	var shown []string
	p.h.onGitInfo = func(string) { shown = append(shown, p.fp.textContent) }
	p.h.onStat = func(string) {
		// Before the first answer is there.
		if p.fp.load.waiting || p.fp.textContent != "package a\n" || p.fp.git.RelPath != "a.go" {
			t.Errorf("while it is asked for, shows %q of %q, waiting %v", p.fp.textContent, p.fp.git.RelPath, p.fp.load.waiting)
		}
	}
	p.open("/repo/a.go")
	p.shows("package a\n")
	if sent := p.h.bytesSent(); sent != 0 {
		t.Errorf("%d bytes of an unchanged file were sent again", sent)
	}
	if got := p.h.questions(); !strings.Contains(got, "fs.stat /repo/a.go") || !strings.Contains(got, "read /repo/a.go") {
		t.Errorf("asked %s, though the file may have changed", got)
	}

	// A new version replaces the known one.
	p.h.onStat = nil
	p.open("/repo/b.go")
	p.h.put("/repo/a.go", "package a2\n")
	p.open("/repo/a.go")
	p.shows("package a2\n")

	// A file that is gone does not show from memory.
	p.open("/repo/b.go")
	p.h.remove("/repo/a.go")
	p.open("/repo/a.go")
	if p.fp.kind != fileKindNotFound || p.ex.knownFile("host-a", "/repo/a.go", 0) != nil {
		t.Errorf("shows %s of a deleted file", fileKindSnapshotName(p.fp.kind))
	}
}

// longText has more than one request brings of a file.
func longText(lines int) string {
	var b strings.Builder
	for i := range lines {
		fmt.Fprintf(&b, "line %06d of a long text file\n", i+1)
	}
	return b.String()
}

func TestPreviewShowsTheBeginningOfALongFileFirst(t *testing.T) {
	p := newPreviewTest(t)
	text := longText(9000)
	p.h.put("/repo/long.txt", text)
	shown := make(chan struct{})
	p.h.onRest = func(string) { <-shown }
	var beginning string
	p.h.onShow = func() {
		if p.fp.partly() && beginning == "" {
			beginning = p.fp.textContent
			if p.fp.canEdit() || filePreviewCanCopyContext(p.fp) || p.fp.truncated {
				t.Error("a file that is there in part counts as whole")
			}
			if snap, _ := p.ex.PreviewSnapshot("fp-1"); !snap.Loading {
				t.Error("a file that is there in part is no longer loading")
			}
			p.fp.edState.SetScrollY(1200)
			close(shown)
		}
	}
	p.open("/repo/long.txt")
	if n := len(beginning); n < 60<<10 || n > kongproto.FileBeginning || !strings.HasPrefix(text, beginning) || !strings.HasSuffix(beginning, "\n") {
		t.Fatalf("the beginning has %d bytes", n)
	}
	p.shows(text)
	if p.fp.partly() || !p.fp.canEdit() || p.fp.lineCount != 9001 {
		t.Errorf("after all came: partly %v, %d lines", p.fp.partly(), p.fp.lineCount)
	}
	if y := p.fp.edState.ScrollY(); y != 1200 {
		t.Errorf("the rest moved the reader from 1200 to %.0f", y)
	}

	// A file that goes to a line, or that is read as a whole, waits for all.
	for name, open := range map[string]func(){
		"at a line": func() { p.openAt("/repo/line.txt", 8000) },
		"a table":   func() { p.open("/repo/table.csv") },
	} {
		p.h.put("/repo/line.txt", text+"end\n")
		p.h.put("/repo/table.csv", strings.ReplaceAll(text, " ", ","))
		p.h.onRest, p.h.onShow = nil, func() {
			if p.fp.partly() {
				t.Errorf("%s: shows in part", name)
			}
		}
		p.h.questions()
		open()
		if got := p.h.questions(); strings.Contains(got, "rest") {
			t.Errorf("%s: asked %s", name, got)
		}
	}
}

func TestPreviewOfAFileThatChangesWhileItComes(t *testing.T) {
	p := newPreviewTest(t)
	first, second := longText(5000), "changed\n"+longText(6000)
	p.h.put("/repo/log.txt", first)
	begun := make(chan struct{})
	p.h.onRead = func(string) { close(begun); p.h.onRead = nil }
	p.h.onRest = func(string) {
		<-begun
		time.Sleep(20 * time.Millisecond)
		p.h.put("/repo/log.txt", second)
	}
	p.open("/repo/log.txt")
	p.shows(second)
}

func TestPreviewOfAnOlderKong(t *testing.T) {
	p := newPreviewTest(t)
	p.h.older = true
	text := longText(9000)
	p.h.put("/repo/long.txt", text)
	p.h.put("/repo/a.go", "package a\n")
	p.open("/repo/long.txt")
	p.shows(text)
	if p.fp.partly() || p.fp.truncated || p.fp.fileSize != int64(len(text)) {
		t.Errorf("partly %v, truncated %v, %d bytes", p.fp.partly(), p.fp.truncated, p.fp.fileSize)
	}
	p.open("/repo/a.go")
	p.h.put("/repo/a.go", "package b\n")
	p.fp.refresh(p.ex)
	p.shows("package b\n")
	big := longText(100_000)
	p.h.put("/repo/big.txt", big)
	p.open("/repo/big.txt")
	if !p.fp.truncated || len(p.fp.textContent) > kit.FilePreviewMaxBytes || !strings.HasPrefix(big, p.fp.textContent) {
		t.Errorf("of a file larger than a preview: truncated %v, %d bytes", p.fp.truncated, len(p.fp.textContent))
	}
}

func TestPreviewKeepsAFileWhoseComputerIsAway(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "package a\n")
	p.open("/repo/a.go")
	tt := p.window(700, 500)
	tx := p.h.Msg()

	p.h.leave(true)
	p.fp.refresh(p.ex)
	p.shows("package a\n")
	tt.Frame()
	if !tt.HasText(tx.AgentSessionRefreshFailed()) {
		t.Fatalf("does not say that the file may be out of date: %v", tt.Texts())
	}
	saveUpgradeSnapshot(t, "preview-away", tt)
	testClick(t, tt, tx.AgentDismissNotice())
	p.fp.refresh(p.ex)
	tt.Frame()
	if tt.HasText(tx.AgentSessionRefreshFailed()) {
		t.Fatal("the notice came back after the reader took it away")
	}

	p.h.put("/repo/a.go", "package a2\n")
	p.h.leave(false)
	p.ex.RetryDisconnectedExplorers("host-a")
	p.shows("package a2\n")
	if p.fp.load.missed != "" || p.fp.load.hushed {
		t.Fatal("still counts as out of date")
	}
	p.h.questions()
	p.ex.RetryAllDisconnectedExplorers()
	if got := p.h.questions(); got != "" {
		t.Errorf("asked %s again, though nothing was missed", got)
	}

	// Without anything to show, the pane says why, and loads once it can.
	p.h.leave(true)
	p.h.put("/repo/b.go", "package b\n")
	p.open("/repo/b.go")
	if p.fp.kind != fileKindError || p.fp.errText == "" {
		t.Fatalf("shows %s", fileKindSnapshotName(p.fp.kind))
	}
	p.h.leave(false)
	p.ex.RetryAllDisconnectedExplorers()
	p.shows("package b\n")
}

func TestPreviewKeepsUpWithRapidChanges(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "v0\n")
	p.open("/repo/a.go")
	p.h.questions()
	stats := 0
	p.h.onStat = func(string) {
		if stats++; stats < 3 {
			// More changes while the last one is on its way.
			for i := range 5 {
				p.h.put("/repo/a.go", fmt.Sprintf("v%d.%d\n", stats, i))
				p.h.onShow = nil
			}
		}
	}
	change := func() {
		p.ex.SyncFilePreviewAfterFileChange("", []agentproto.FileChangeMeta{{Path: "/repo/a.go", Kind: "update"}}, false)
	}
	p.fp.projectRoot = "/repo"
	p.h.sessions[""] = agentproto.Session{}
	p.fp.changed(p.ex)
	change()
	last := p.h.file("/repo/a.go")
	p.fp.changed(p.ex)
	p.shows(last)

	// A change while a request is on its way is asked for after it, once.
	p.h.questions()
	stats = 0
	p.h.onStat = func(string) {
		if stats++; stats == 1 {
			p.h.put("/repo/a.go", "newest\n")
			for range 4 {
				p.fp.changed(p.ex)
			}
		}
	}
	p.fp.changed(p.ex)
	p.shows("newest\n")
	if stats != 2 {
		t.Errorf("asked %d times for four changes, want 2", stats)
	}
}

func TestPreviewWaitsWithWhatTheNameTells(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "package a\n")
	p.h.put("/repo/notes.md", "# Notes\n")
	p.h.put("/repo/data.bin", "\x00\x01\x02")
	p.open("/repo/a.go")
	tt := p.window(700, 500)
	tx := p.h.Msg()
	tt.Frame()
	if !tt.HasText(tx.FilePreviewStatusLines("2")) {
		t.Fatalf("no line count: %v", tt.Texts())
	}
	looked := false
	p.h.onGitInfo = nil
	p.h.onStat = func(path string) {
		looked = true
		if path == "/repo/notes.md" && (p.fp.kind != fileKindMarkdown || !p.fp.mdView.mdPreviewMode) {
			t.Error("a Markdown file on its way does not count as one")
		}
		if p.fp.fileSize != 0 || p.fp.lineCount != 0 || p.fp.textContent != "" {
			t.Errorf("shows %d bytes, %d lines of the file before", p.fp.fileSize, p.fp.lineCount)
		}
	}
	p.open("/repo/notes.md")
	p.open("/repo/data.bin")
	if !looked || p.fp.kind != fileKindAsset {
		t.Fatalf("shows %s", fileKindSnapshotName(p.fp.kind))
	}
	// The bytes of a file have no source view, whatever the last file showed.
	p.h.onStat = nil
	p.h.put("/repo/cube.obj", "v 0 0 0\n")
	p.open("/repo/cube.obj")
	p.fp.setPreviewMode(false)
	p.open("/repo/data.bin")
	if !p.fp.richView.asset.previewMode {
		t.Error("a file without source shows nothing")
	}
}

func TestPreviewTellsHowMuchOfALargeFileHasCome(t *testing.T) {
	p := newPreviewTest(t)
	p.fp.path, p.fp.serverID = "/repo/film.mp4", "host-a"
	p.fp.load.waiting, p.fp.load.arrived = true, &fileProgress{}
	tt := p.window(700, 500)
	tx := p.h.Msg()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(tx.FilePreviewLoading()) {
		t.Fatalf("does not say that it loads: %v", tt.Texts())
	}
	p.fp.load.arrived.size.Store(12 << 20)
	p.fp.load.arrived.arrived.Store(3 << 20)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if want := tx.FilePreviewLoadingProgress(kit.FormatByteSize(3<<20), kit.FormatByteSize(12<<20)); !tt.HasText(want) {
		t.Fatalf("does not say %q: %v", want, tt.Texts())
	}
	saveUpgradeSnapshot(t, "preview-coming", tt)
}

func TestPreviewKeepsItsPlaceWhenTheFileChanges(t *testing.T) {
	p := newPreviewTest(t)
	text := longText(1200)
	p.h.put("/repo/a.go", text)
	p.open("/repo/a.go")
	tt := p.window(700, 500)
	tt.Frame()
	p.fp.edState.SetScrollY(5000)
	tt.Frame()
	buffer := p.fp.edState.Buffer
	p.h.put("/repo/a.go", text+"more\n")
	p.fp.changed(p.ex)
	tt.Frame()
	p.shows(text + "more\n")
	if y := p.fp.edState.ScrollY(); y != 5000 || p.fp.edState.Buffer != buffer {
		t.Errorf("an agent's change moved the reader from 5000 to %.0f", y)
	}

	// What was unfolded or uncovered in one file is not in the next.
	p.h.put("/repo/one.env", "KEY=one\n")
	p.h.put("/repo/two.env", "KEY=two\n")
	p.open("/repo/one.env")
	p.fp.richView.envUI.Reveal[0] = true
	p.h.put("/repo/one.env", "KEY=uno\n")
	p.fp.changed(p.ex)
	if !p.fp.richView.envUI.Reveal[0] {
		t.Error("a change of the file covered a value again")
	}
	p.open("/repo/two.env")
	if p.fp.richView.envUI.Reveal[0] {
		t.Error("a value of the next file shows uncovered")
	}
}

func TestPreviewEditAndSave(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "package a\n")
	p.h.put("/repo/b.go", "package b\n")
	p.open("/repo/a.go")
	buf := p.fp.edState.Buffer
	p.fp.enterEditMode(p.ex)
	buf.Set("package edited\n")

	// What is typed while the save is on its way is still to be saved.
	p.h.onWrite = func(string) { buf.Set("package edited more\n") }
	p.h.questions()
	p.fp.saveEdit(p.ex)
	if p.h.file("/repo/a.go") != "package edited\n" {
		t.Fatalf("saved %q", p.h.file("/repo/a.go"))
	}
	if !p.fp.isDirty() || buf.String() != "package edited more\n" || p.fp.edit.externalModified || p.fp.edit.saving {
		t.Fatalf("after the save: dirty %v, %q, changed elsewhere %v", p.fp.isDirty(), buf.String(), p.fp.edit.externalModified)
	}
	p.h.onWrite = nil
	p.fp.saveEdit(p.ex)
	if p.fp.isDirty() || p.h.file("/repo/a.go") != "package edited more\n" || !p.fp.edit.editing {
		t.Fatal("the second save did not save the rest")
	}
	p.shows("package edited more\n")

	// The own save is no change by someone else, and is not sent back.
	p.h.bytesSent()
	p.fp.changed(p.ex)
	if sent := p.h.bytesSent(); p.fp.edit.externalModified || sent != 0 {
		t.Errorf("own save: changed elsewhere %v, %d bytes sent", p.fp.edit.externalModified, sent)
	}

	// Discarding goes back to the file as someone else changed it.
	buf.Set("package mine\n")
	p.h.put("/repo/a.go", "package theirs\n")
	p.fp.changed(p.ex)
	if !p.fp.edit.externalModified || buf.String() != "package mine\n" {
		t.Fatalf("changed elsewhere %v, %q", p.fp.edit.externalModified, buf.String())
	}
	p.fp.discardEdit(p.ex)
	p.shows("package theirs\n")
	if p.fp.edit.editing || !p.fp.edState.ReadOnly {
		t.Error("still in edit")
	}

	// A save goes on when the reader leaves for another file.
	p.fp.enterEditMode(p.ex)
	buf.Set("package last\n")
	p.h.onWrite = func(string) { p.open("/repo/b.go") }
	p.fp.saveEdit(p.ex)
	p.shows("package b\n")
	if f := p.ex.knownFile("host-a", "/repo/a.go", 0); f == nil || f.text != "package last\n" {
		t.Error("the known copy is not what was saved")
	}
	p.h.leave(false)
	p.h.onWrite = func(string) { p.h.leave(true); p.fp.path = "/repo/elsewhere" }
	p.fp.enterEditMode(p.ex)
	p.fp.edState.Buffer.Set("package lost\n")
	p.fp.saveEdit(p.ex)
	if len(p.h.toasts) != 1 || !strings.Contains(p.h.toasts[0], "b.go") {
		t.Errorf("a save that failed after the reader left says %q", p.h.toasts)
	}
}

func TestPreviewRendersAnUnsavedEdit(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.md", "# One\n")
	p.open("/repo/a.md")
	p.fp.enterEditMode(p.ex)
	p.fp.edState.Buffer.Set("# Two\n")
	p.fp.showRendered()
	if got := p.fp.markdownPreviewText(); got != "# Two\n" || !p.fp.edit.editing {
		t.Fatalf("renders %q", got)
	}
	p.fp.discardEdit(p.ex)
	if got := p.fp.markdownPreviewText(); got != "# One\n" {
		t.Fatalf("after discarding renders %q", got)
	}
}

func TestSavingShowsInTheFolder(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "package a\n")
	p.h.blocks["exp-1"] = BlockRef{ID: "exp-1", Kind: "explorer", ServerID: "host-a", ExplorerRoot: "/repo"}
	ep := p.ex.ensureExplorerPane("exp-1")
	ep.serverID, ep.root = "host-a", "/repo"
	ep.folders = map[string]*shownFolder{"/repo": {data: &explorerDirData{Entries: []explorerEntry{{Name: "a.go", Path: "/repo/a.go"}}}}}
	p.open("/repo/a.go")
	p.fp.enterEditMode(p.ex)
	p.fp.edState.Buffer.Set("package edited\n")
	p.fp.saveEdit(p.ex)
	if !ep.folders["/repo"].outdated {
		t.Error("the folder still shows the file as before the save")
	}
}

func TestPreviewShowsASmallPictureFirst(t *testing.T) {
	p := newPreviewTest(t)
	whole, small := testPicture(t, 2400, 1600, color.NRGBA{R: 200, A: 255}), testPicture(t, 600, 400, color.NRGBA{R: 200, A: 255})
	p.h.put("/repo/photo.png", whole)
	p.h.small["/repo/photo.png"] = small
	p.open("/repo/photo.png")
	m := &p.fp.mediaView
	if p.fp.kind != fileKindImage || !m.imgSmall || m.imgW != 2400 || m.imgH != 1600 || p.fp.fileSize != int64(len(whole)) {
		t.Fatalf("shows %s, %d x %d, small %v", fileKindSnapshotName(p.fp.kind), m.imgW, m.imgH, m.imgSmall)
	}
	if got := p.h.questions(); strings.Contains(got, "read") || strings.Contains(got, "copy") {
		t.Errorf("asked %s", got)
	}
	tt := p.window(700, 500)
	tt.Frame()
	if !m.imgSmall {
		t.Fatal("loaded the picture itself for a small view")
	}
	testClick(t, tt, p.h.Msg().FilePreviewPaneTitle())
	if v := p.h.viewer; !v.Small || v.ServerID != "host-a" || v.Path != "/repo/photo.png" || v.Width != 2400 {
		t.Errorf("the viewer gets %+v", v)
	}

	// Looking closer brings the picture itself, in the same place.
	m.imgZoom = 1
	tt.Frame()
	tt.Frame()
	if w, _ := ui.ImageSize(m.imgSrc); m.imgSmall || w != 2400 || m.imgZoom != 1 {
		t.Fatalf("still shows %.0f pixels", w)
	}
	if got := p.h.questions(); got != "copy /repo/photo.png" {
		t.Errorf("asked %s", got)
	}
	// It is known from then on, and an unchanged one is not sent again.
	p.h.put("/repo/a.go", "package a\n")
	p.open("/repo/a.go")
	p.open("/repo/photo.png")
	if m.imgSmall || strings.Contains(p.h.questions(), "copy") {
		t.Error("the picture itself was forgotten")
	}

	// A computer that cannot make it smaller sends nothing in vain.
	p.h.put("/repo/huge.png", whole)
	p.h.small["/repo/huge.png"] = "too large"
	p.open("/repo/huge.png")
	if p.fp.kind != fileKindAsset {
		t.Errorf("shows %s", fileKindSnapshotName(p.fp.kind))
	}

	// An older Kong sends the picture itself.
	p.h.older = true
	p.h.put("/repo/old.png", small)
	p.open("/repo/old.png")
	if p.fp.kind != fileKindImage || m.imgSmall || m.imgW != 600 {
		t.Errorf("of an older Kong shows %s, %d wide", fileKindSnapshotName(p.fp.kind), m.imgW)
	}
}

func TestPictureThatCannotComeCloserKeepsTheSmallOne(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/photo.png", testPicture(t, 2400, 1600, color.White))
	p.h.small["/repo/photo.png"] = testPicture(t, 600, 400, color.White)
	p.open("/repo/photo.png")
	tt := p.window(700, 500)
	p.fp.mediaView.imgZoom = 1
	p.h.leave(true)
	for range 3 {
		tt.Frame()
	}
	if got := strings.Count(p.h.questions(), "copy"); got != 1 || !p.fp.mediaView.imgSmall {
		t.Fatalf("asked %d times, small %v", got, p.fp.mediaView.imgSmall)
	}
	p.h.leave(false)
	p.fp.refresh(p.ex)
	tt.Frame()
	if p.fp.mediaView.imgSmall {
		t.Error("not asked again once the computer answers")
	}
}

func TestSortingATableLeavesTheFileAsItIs(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/t.csv", "name,score\nAda,92\nBob,98\nCara,41\n")
	p.open("/repo/t.csv")
	scores := func() string {
		p.fp.applyCSVSort()
		var got []string
		for row := range p.fp.richView.csvData.dataRowCount() {
			got = append(got, p.fp.csvCell(row, 1))
		}
		return strings.Join(got, " ")
	}
	p.fp.richView.csvSort = ui.SortOrder{Column: "c1"}
	if got := scores(); got != "41 92 98" {
		t.Fatalf("sorted: %s", got)
	}
	if got := p.fp.load.shown.csv.Rows[1][1]; got != "92" {
		t.Errorf("sorting changed the copy other panes show: %s", got)
	}
	p.h.put("/repo/t.csv", "name,score\nAda,92\nBob,98\nCara,41\nDan,7\n")
	p.fp.changed(p.ex)
	if got := scores(); got != "7 41 92 98" {
		t.Errorf("a change of the file lost the order: %s", got)
	}
	p.fp.richView.csvSort = ui.SortOrder{}
	if got := scores(); got != "92 98 41 7" {
		t.Errorf("without an order: %s", got)
	}
}

func TestSiblingsShowWhatIsKnownOfTheFolder(t *testing.T) {
	p := newPreviewTest(t)
	p.h.put("/repo/a.go", "package a\n")
	p.h.put("/repo/.env", "A=1\n")
	p.open("/repo/a.go")
	p.ex.keepFolder(pathAt{"host-a", "/repo"}, &explorerDirData{Entries: []explorerEntry{{Name: "old.go", Path: "/repo/old.go"}}}, time.Now())
	names := func() string {
		var got []string
		for _, f := range p.fp.siblingFiles() {
			got = append(got, f.Name)
		}
		return strings.Join(got, " ")
	}
	p.h.leave(true)
	p.fp.siblings = fpSiblingState{open: true}
	p.fp.ensureSiblings(p.ex)
	if got := names(); got != "old.go" {
		t.Fatalf("while its computer is away: %q", got)
	}
	p.h.leave(false)
	p.h.questions()
	p.fp.siblings = fpSiblingState{open: true}
	p.fp.ensureSiblings(p.ex)
	p.fp.ensureSiblings(p.ex)
	if got := names(); got != "a.go" {
		t.Errorf("lists %q", got)
	}
	if got := p.h.questions(); got != "fs.list /repo" {
		t.Errorf("asked %q", got)
	}
}

func TestMarkdownKeepsTheHeightsOfWhatStays(t *testing.T) {
	section := func(i int) string {
		return fmt.Sprintf("## Section %d\n\n%s\n\n", i, strings.Repeat("Words of it. ", 60))
	}
	var doc []string
	for i := range 80 {
		doc = append(doc, section(i))
	}
	v := &mdVirtualDoc{}
	v.ensure(strings.Join(doc, ""))
	if !v.virtualize {
		t.Fatal("the document is too short for this test")
	}
	v.syncLayoutKey(700, 14, 1.6, false)
	for i := range v.heights {
		v.heights[i], v.measured[i] = float32(1000+i), true
	}
	before := len(v.chunks)
	doc = slices.Insert(doc, 40, "A new paragraph.\n\n")
	v.ensure(strings.Join(doc, ""))
	v.syncLayoutKey(700, 14, 1.6, false)
	added := len(v.chunks) - before
	if added < 1 || v.heights[0] != 1000 || !v.measured[10] || v.heights[10] != 1010 {
		t.Fatalf("%d chunks more, the first ones are %v tall", added, v.heights[:11])
	}
	if last := len(v.chunks) - 1; v.heights[last] != float32(1000+before-1) || !v.measured[last] {
		t.Errorf("the last chunk is %.0f tall", v.heights[last])
	}
	if n := slices.Index(v.measured, false); n < 0 || v.heights[n] <= 0 || v.heights[n] >= 1000 {
		t.Errorf("the new paragraph has no estimate: %v", v.heights)
	}
}

func TestPassingSelection(t *testing.T) {
	var s passingSelection
	now := time.Unix(1_800_000_000, 0)
	at := func(ms int) time.Time { return now.Add(time.Duration(ms) * time.Millisecond) }
	for _, step := range []struct {
		ms   int
		path string
		left time.Duration
	}{
		{0, "a", 0},                          // the first one opens at once
		{400, "b", 0},                        // so does each after a rest
		{430, "c", 100 * time.Millisecond},   // one of many waits
		{460, "d", 100 * time.Millisecond},   //
		{510, "d", 50 * time.Millisecond},    // until it stayed for a while
		{560, "d", 0},                        //
		{1000, "e", 0},                       //
		{1100, "f", 100 * time.Millisecond},  //
		{1300, "f", -100 * time.Millisecond}, //
	} {
		if got := s.left(at(step.ms), step.path); got != step.left {
			t.Errorf("at %d ms, %s: %v left, want %v", step.ms, step.path, got, step.left)
		}
	}
}
