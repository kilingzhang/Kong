//go:build !ios && !android

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/photosave"
	"kong/internal/ui/chat"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
	"kong/internal/ui/workspace"
)

// handedOver is a file that a phone gave to its photo library, its Files app
// or its share sheet.
type handedOver struct {
	to            saveTo
	name, content string
}

// phoneTakesFiles stands in for the phone's part of saving a file.
func phoneTakesFiles(t *testing.T, answer func() (bool, error)) *[]handedOver {
	t.Helper()
	var got []handedOver
	before := handOverSavedFile
	t.Cleanup(func() { handOverSavedFile = before })
	t.Setenv("TMPDIR", t.TempDir())
	handOverSavedFile = func(_ context.Context, to saveTo, path, name string) (bool, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
		}
		got = append(got, handedOver{to, name, string(data)})
		return answer()
	}
	return &got
}

func agreed() (bool, error) { return true, nil }

// saveDownloadsTo puts dir in place of the user's Downloads folder.
func saveDownloadsTo(t *testing.T, dir string) {
	t.Helper()
	before := downloadsDir
	t.Cleanup(func() { downloadsDir = before })
	downloadsDir = func() (string, error) { return dir, nil }
}

func testPicture(t *testing.T, width, height int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// serveFiles has every computer behind gw hold files, by path.
func serveFiles(gw *FakeGateway, files map[string]string) {
	gw.Handle("fs.stat", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSStatInput
		_ = json.Unmarshal(raw, &in)
		text, ok := files[in.Path]
		return kongrpc.FSStatOutput{Exists: ok, Path: in.Path, Size: int64(len(text))}, nil
	})
	gw.Handle("fs.read", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSReadInput
		_ = json.Unmarshal(raw, &in)
		text, ok := files[in.Path]
		if !ok {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "no such file")
		}
		return kongrpc.FSReadOutput{Path: in.Path, Content: base64.StdEncoding.EncodeToString([]byte(text)), Encoding: "base64", Size: int64(len(text)), EOF: true}, nil
	})
}

func newPhoneTester(a *app, width, height float32) *ui.Tester {
	tt := ui.NewTesterWith(a.inWindow(), width, height, ui.TesterOptions{
		Now:         time.Now(),
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: true,
	})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	return tt
}

// holdFinger rests a finger on a point until a long press is recognized.
func holdFinger(tt *ui.Tester, x, y float32) {
	tt.FingerDown(ui.Point{X: x, Y: y})
	tt.Frame()
	tt.Advance(700 * time.Millisecond)
	tt.FingerUp(ui.Point{X: x, Y: y})
	for range 4 {
		tt.Frame()
	}
	tt.Advance(400 * time.Millisecond)
}

func shownNamed(tt *ui.Tester, role ui.AccessRole, name string) (ui.Rect, bool) {
	for range 200 {
		if node, ok := tt.AccessByRole(role, name); ok && node.Bounds.W > 0 {
			return node.Bounds, true
		}
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	return ui.Rect{}, false
}

// phoneViewer is a phone that shows a picture of a chat over the whole screen.
func phoneViewer(t *testing.T, width float32) (*app, *ui.Tester, string, ui.Rect) {
	t.Helper()
	a, svc, proj, _, _, sv := newMobileAdaptiveTestApp(t, false)
	picture := testPicture(t, 300, 200)
	gw := a.setTestAgentService(svc)
	serveFiles(gw, map[string]string{filepath.Join(proj.RootPath, "shots/home.png"): picture, filepath.Join(proj.RootPath, "shots/list.png"): picture})
	sv.Items = []*chat.AgentRenderItem{
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "![Home](shots/home.png)\n\n![List](shots/list.png)"},
	}
	sv.ContentSeq++
	tt := newPhoneTester(a, width, 852)
	at, ok := shownNamed(tt, ui.RoleImage, "Home")
	if !ok {
		at, ok = shownNamed(tt, ui.RoleButton, "Home")
	}
	if !ok {
		t.Fatalf("no picture in the chat: %v", tt.AccessAll())
	}
	fingerTap(tt, at.X+at.W/2, at.Y+at.H/2)
	for range 200 {
		if a.media().ImagePreview.Open && a.media().ImagePreview.Src != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	if !a.media().ImagePreview.Open {
		t.Fatal("a tap on the picture did not open it")
	}
	tt.Advance(time.Second)
	return a, tt, picture, ui.Rect{X: width/2 - 40, Y: 400, W: 80, H: 40}
}

// A long press on a picture offers to save it, and each way gets the file as it
// is on the computer that has it.
func TestPhoneLongPressSavesAPicture(t *testing.T) {
	got := phoneTakesFiles(t, agreed)
	a, tt, picture, at := phoneViewer(t, 393)
	tx := a.tx()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-viewer", tt)
	for _, way := range []struct {
		label, said string
		to          saveTo
	}{
		{tx.SaveFileToPhotos(), tx.SaveFileInPhotos(), saveToPhotos},
		{tx.SaveFileToFiles(), tx.SaveFileInFiles(), saveToFiles},
		{tx.SaveFileShare(), "", saveToShare},
	} {
		*got = nil
		holdFinger(tt, at.X+at.W/2, at.Y+at.H/2)
		if way.to == saveToPhotos {
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-viewer-sheet", tt)
		}
		clickSheetButton(t, tt, way.label)
		tt.Advance(time.Second)
		if want := []handedOver{{way.to, "home.png", picture}}; !slices.Equal(*got, want) {
			t.Fatalf("%s handed over %d files, want home.png once", way.label, len(*got))
		}
		if way.said != "" && !tt.HasText(way.said) {
			t.Errorf("%s: nothing says %q: %v", way.label, way.said, tt.Texts())
		}
		if way.to == saveToPhotos {
			savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-viewer-done", tt)
		}
		if !a.media().ImagePreview.Open {
			t.Fatalf("%s closed the picture", way.label)
		}
	}
	// The button in the bar opens the same choice.
	// What was saved is said clear of the bar, so that it works at once.
	button, ok := tt.AccessByRole(ui.RoleButton, tx.SaveFileDownload())
	if !ok {
		t.Fatalf("no save button in the bar: %v", tt.AccessAll())
	}
	fingerTap(tt, button.Bounds.X+button.Bounds.W/2, button.Bounds.Y+button.Bounds.H/2)
	tt.Advance(time.Second)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.SaveFileToPhotos()); !ok {
		t.Fatalf("the save button opened nothing: %v", tt.Texts())
	}
}

// Everything else a finger does to a picture still works, and the bar's buttons
// all fit on a small phone.
func TestPhoneViewerKeepsItsGestures(t *testing.T) {
	a, tt, _, at := phoneViewer(t, 320)
	tx := a.tx()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-viewer-320", tt)
	for _, label := range []string{tx.SaveFileDownload(), tx.AgentImagePreviewClose(), tx.AgentImagePreviewZoomIn()} {
		node, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || node.Bounds.X < 0 || node.Bounds.X+node.Bounds.W > 320 {
			t.Errorf("%q does not fit: %+v", label, node.Bounds)
		}
	}
	x, y := at.X+at.W/2, at.Y+at.H/2
	tt.FingerDown(ui.Point{X: x + 60, Y: y})
	for i := range 12 {
		tt.FingerMove(ui.Point{X: x + 60 - float32(i)*18, Y: y})
		tt.Advance(16 * time.Millisecond)
	}
	tt.FingerUp(ui.Point{X: x - 140, Y: y})
	tt.Advance(time.Second)
	for range 100 {
		if a.media().ImagePreview.Label == "List" {
			break
		}
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
	if got := a.media().ImagePreview.Label; got != "List" {
		t.Errorf("a swipe shows %q, want the next picture", got)
	}
	doubleTap := func(what string, zoomed bool) {
		t.Helper()
		// A finger of the tester never makes a double tap.
		tt.ClickAt(ui.Point{X: x, Y: y})
		tt.ClickCount(ui.Point{X: x, Y: y}, 2)
		tt.Advance(time.Second)
		if zoom := a.media().ImagePreview.Zoom(); (zoom > 1) != zoomed {
			t.Errorf("%s: a double tap left the zoom at %v", what, zoom)
		}
	}
	doubleTap("one of several", true)
	doubleTap("one of several, zoomed", false)
	a.media().CloseImagePreview()
	tt.Advance(time.Second)
	a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
		Src: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 300, 200))), Label: "Alone", Width: 300, Height: 200,
		File: kit.FileToSave{Name: "alone.png", Read: func() ([]byte, error) { return nil, nil }},
	})
	tt.Frame()
	tt.Frame()
	tt.Advance(time.Second)
	doubleTap("a picture alone", true)
	doubleTap("a picture alone, zoomed", false)
	closing, _ := tt.AccessByRole(ui.RoleButton, tx.AgentImagePreviewClose())
	fingerTap(tt, closing.Bounds.X+closing.Bounds.W/2, closing.Bounds.Y+closing.Bounds.H/2)
	tt.Advance(time.Second)
	if a.media().ImagePreview.Open {
		t.Error("Close left the picture open")
	}
}

// What went wrong is said, and nothing is when the user changed their mind.
func TestSavingAFileSaysHowItWent(t *testing.T) {
	var saved bool
	var failed error
	phoneTakesFiles(t, func() (bool, error) { return saved, failed })
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	tt := newPhoneTester(a, 393, 852)
	tx := a.tx()
	file := kit.FileToSave{Name: "a.png", Read: func() ([]byte, error) { return []byte("picture"), nil }}
	for _, c := range []struct {
		what   string
		to     saveTo
		saved  bool
		failed error
		says   string
	}{
		{"photos off", saveToPhotos, false, photosave.ErrNotAllowed, tx.SaveFilePhotosOff()},
		{"broken", saveToPhotos, false, errors.New("the disk is full"), tx.SaveFileFailed("a.png")},
		{"closed the picker", saveToFiles, false, nil, ""},
	} {
		saved, failed = c.saved, c.failed
		a.saveFile(file, c.to)
		tt.Frame()
		tt.Frame()
		tt.Advance(time.Second)
		if c.says != "" && !tt.HasText(c.says) {
			t.Errorf("%s: want %q, got %v", c.what, c.says, tt.Texts())
		}
		if c.says == "" && (tt.HasText(tx.SaveFileInFiles()) || tt.HasText("a.png")) {
			t.Errorf("%s: says something: %v", c.what, tt.Texts())
		}
		savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-notice-"+strings.ReplaceAll(c.what, " ", "-"), tt)
		a.shell().CloseToastID("save-file-" + strconv.FormatUint(savesBegun.Load(), 10))
		tt.Advance(time.Second)
	}
}

// The files of another computer are saved from the tree, the overview and the
// changes; one of this computer shows in its folder instead.
func TestDesktopDownloadsFilesOfOtherComputers(t *testing.T) {
	downloads := t.TempDir()
	saveDownloadsTo(t, downloads)
	const report = siteRoot + "/report.pdf"
	d := newComputersWithFiles(t, map[string]map[string]string{devicesLaptopNodeID: {report: "the report"}})
	tx := d.a.tx()
	if items := d.a.otherFileSaveItems(localServerID, "/tmp/here.txt"); items != nil {
		t.Fatalf("a file of this computer offers %d ways to save it", len(items))
	}
	for _, want := range []string{"report.pdf", "report 2.pdf"} {
		items := d.a.otherFileSaveItems(devicesLaptopNodeID, report)
		if len(items) != 1 || items[0].Label != tx.SaveFileDownload() {
			t.Fatalf("a computer offers %+v", items)
		}
		items[0].Run()
		d.frames()
		data, err := os.ReadFile(filepath.Join(downloads, want))
		if err != nil || string(data) != "the report" {
			t.Fatalf("%s holds %q, %v; folder has %v", want, data, err, namesIn(t, downloads))
		}
		if !d.tt.HasText(tx.SaveFileInDownloads()) || !d.tt.HasText(want) {
			t.Fatalf("nothing says that %s is saved: %v", want, d.tt.Texts())
		}
	}
	saveSnapshot(t, d.tt, "save-desktop-done")
	d.a.otherFileSaveItems(devicesLaptopNodeID, siteRoot+"/gone.txt")[0].Run()
	d.frames()
	if !d.tt.HasText(tx.SaveFileFailed("gone.txt")) || len(namesIn(t, downloads)) != 2 {
		t.Fatalf("a file that is gone: %v, folder has %v", d.tt.Texts(), namesIn(t, downloads))
	}
}

func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Every list of files in the side panel, and the file it opens, can be saved to
// the phone.
func TestPhoneSavesFromEveryFileList(t *testing.T) {
	got := phoneTakesFiles(t, agreed)
	a, svc, proj, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 2)
	readme, changed := filepath.Join(proj.RootPath, "README.md"), filepath.Join(proj.RootPath, "pkg/filea.go")
	archive := filepath.Join(proj.RootPath, "data.zip")
	files := map[string]string{readme: "# Read me", changed: "package pkg", archive: "PK\x03\x04\x00\x00"}
	serveFiles(gw, files)
	tt := newPhoneTester(a, 393, 852)
	tx := a.tx()
	settle := func() {
		for range 40 {
			tt.Frame()
			time.Sleep(5 * time.Millisecond)
		}
		tt.Advance(500 * time.Millisecond)
	}
	handed := func(what, path string) {
		t.Helper()
		settle()
		want := []handedOver{{saveToFiles, filepath.Base(path), files[path]}}
		if !slices.Equal(*got, want) {
			t.Fatalf("%s handed over %+v, want %+v", what, *got, want)
		}
		*got = nil
	}
	hold := func(what, text string) {
		t.Helper()
		row, ok := tt.Find(text)
		if !ok {
			t.Fatalf("%s: no %q: %v", what, text, tt.Texts())
		}
		holdFinger(tt, row.X+row.W/2, row.Y+row.H/2)
	}

	a.explorer().OpenExplorerInWorkspace(blk.ID, "")
	settle()
	hold("the tree", "README.md")
	if menu := tt.Menu(); !slices.Contains(menu, tx.SaveFileToFiles()) || !slices.Contains(menu, tx.SaveFileShare()) || slices.Contains(menu, tx.SaveFileToPhotos()) {
		t.Fatalf("the tree's menu has %v", menu)
	}
	if err := tt.ChooseMenuItem(tx.SaveFileToFiles()); err != nil {
		t.Fatal(err)
	}
	handed("the tree", readme)

	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: readme})
	settle()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-preview", tt)
	more, ok := tt.AccessByRole(ui.RoleButton, tx.FilePreviewMoreActions())
	if !ok {
		t.Fatalf("no menu in the preview's bar: %v", tt.AccessAll())
	}
	fingerTap(tt, more.Bounds.X+more.Bounds.W/2, more.Bounds.Y+more.Bounds.H/2)
	tt.Advance(time.Second)
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-preview-menu", tt)
	clickSheetButton(t, tt, tx.SaveFileToFiles())
	handed("the preview's menu", readme)

	// A file that the preview cannot show says so, and still saves.
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: archive})
	settle()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-preview-unknown", tt)
	download, ok := tt.AccessByRole(ui.RoleButton, tx.SaveFileDownload())
	if !ok {
		t.Fatalf("a file without a preview does not offer to save it: %v", tt.Texts())
	}
	fingerTap(tt, download.Bounds.X+download.Bounds.W/2, download.Bounds.Y+download.Bounds.H/2)
	tt.Advance(time.Second)
	clickSheetButton(t, tt, tx.SaveFileToFiles())
	handed("a file without a preview", archive)

	a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindDiff, "")
	settle()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-changes", tt)
	hold("the changes", "filea.go")
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-changes-sheet", tt)
	clickSheetButton(t, tt, tx.SaveFileToFiles())
	handed("the changes", changed)
}

// A long press on the picture in the side panel offers to save it, and does not
// open it over the whole screen.
func TestPhoneLongPressSavesThePanelsPicture(t *testing.T) {
	got := phoneTakesFiles(t, agreed)
	a, svc, proj, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	gw := a.setTestAgentService(svc)
	setupWT2GatewayGitAndFS(t, a, gw, proj.RootPath, "main", 0)
	path, picture := filepath.Join(proj.RootPath, "home.png"), testPicture(t, 300, 200)
	serveFiles(gw, map[string]string{path: picture})
	tt := newPhoneTester(a, 393, 852)
	tx := a.tx()
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: path})
	at, ok := shownNamed(tt, ui.RoleButton, "home.png")
	for range 20 {
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	for _, node := range tt.AccessAll() {
		if node.Name == "home.png" && node.Bounds.H > 100 {
			at, ok = node.Bounds, true
		}
	}
	if !ok || at.H <= 100 {
		t.Fatalf("no picture in the panel: %v", tt.AccessAll())
	}
	holdFinger(tt, at.X+at.W/2, at.Y+at.H/2)
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-panel-picture", tt)
	if a.media().ImagePreview.Open {
		t.Error("the long press also opened the picture")
	}
	clickSheetButton(t, tt, tx.SaveFileToPhotos())
	tt.Advance(time.Second)
	if want := []handedOver{{saveToPhotos, "home.png", picture}}; !slices.Equal(*got, want) {
		t.Fatalf("handed over %d files, want home.png once", len(*got))
	}
	fingerTap(tt, at.X+at.W/2, at.Y+at.H/2)
	tt.Advance(time.Second)
	if !a.media().ImagePreview.Open {
		t.Error("a tap no longer opens the picture")
	}
}

// On a computer the tree and the preview's bar download a file of another one.
func TestDesktopDownloadsFromTheSidePanel(t *testing.T) {
	downloads := t.TempDir()
	saveDownloadsTo(t, downloads)
	const main = siteRoot + "/main.go"
	d := newComputersWithFiles(t, map[string]map[string]string{devicesLaptopNodeID: {main: "package site"}})
	d.gw.Handle("fs.list", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in kongrpc.FSListInput
		_ = json.Unmarshal(raw, &in)
		return kongrpc.FSListOutput{Path: in.Path, Entries: []kongrpc.FSEntry{{Name: "main.go", Path: main, Size: 12}}}, nil
	})
	tx := d.a.tx()
	d.open("@" + devicesLaptopNodeID + "/sess-laptop")
	saved := func(what string, count int) {
		t.Helper()
		d.frames()
		if names := namesIn(t, downloads); len(names) != count {
			t.Fatalf("%s: the folder has %v, want %d files", what, names, count)
		}
	}
	d.a.explorer().OpenExplorerInWorkspace(d.blk.ID, "")
	panesSettle(d.tt)
	var row ui.Rect
	for range 100 {
		d.tt.Frame()
		if at, ok := d.tt.Find("main.go"); ok {
			row = at
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if row.W == 0 {
		t.Fatalf("no main.go in the tree: %v", d.tt.Texts())
	}
	d.tt.RightClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	d.frames()
	if err := d.tt.ChooseMenuItem(tx.SaveFileDownload()); err != nil {
		t.Fatalf("the tree's menu: %v %v", err, d.tt.Menu())
	}
	saved("the tree", 1)

	d.a.explorer().OpenFilePreviewFromBlock(d.blk.ID, siteRoot, kit.FilePreviewTarget{Path: main, ServerID: devicesLaptopNodeID})
	d.frames()
	d.tt.Resize(1600, 900)
	d.frames()
	saveSnapshot(t, d.tt, "save-desktop-preview")
	if err := d.tt.Click(tx.SaveFileDownload()); err != nil {
		// A narrow bar keeps it in its menu.
		if err := d.tt.Click(tx.FilePreviewMoreActions()); err != nil {
			t.Fatalf("no way to download in the bar: %v", d.tt.Texts())
		}
		d.frames()
		if err := d.tt.ChooseMenuItem(tx.SaveFileDownload()); err != nil {
			t.Fatalf("the bar's menu: %v %v", err, d.tt.Menu())
		}
	}
	saved("the preview's bar", 2)

	// A file of this computer is there already.
	here := filepath.Join(t.TempDir(), "here.go")
	if err := os.WriteFile(here, []byte("package here"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.open("sess-here")
	d.a.explorer().OpenFilePreviewFromBlock(d.blk.ID, filepath.Dir(here), kit.FilePreviewTarget{Path: here, ServerID: localServerID})
	d.frames()
	if !d.tt.HasText("here.go") {
		t.Fatalf("the file of this computer did not open: %v", d.tt.Texts())
	}
	if _, ok := d.tt.AccessByRole(ui.RoleButton, tx.SaveFileDownload()); ok {
		t.Error("a file of this computer offers to be downloaded")
	}
}

// A copy that takes its time says how far it is until it has come, unless the
// user closed the notice. One that was canceled leaves nothing on screen.
func TestSavingALargeFileSaysHowFarItIs(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	tt := newPhoneTester(a, 393, 852)
	tx := a.tx()
	draw := func() {
		tt.Frame()
		tt.Frame()
		tt.Advance(time.Second)
	}
	canceled := false
	n := &saveNotice{a: a, id: "save-file-large", name: "film.mov", cancel: func() { canceled = true }}
	n.done.Store(5 << 20)
	n.size.Store(80 << 20)
	n.progress()
	draw()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "save-progress", tt)
	if !tt.HasText(tx.SaveFileRunning("film.mov")) || !tt.HasText(tx.SaveFileProgress(kit.FormatByteSize(5<<20), kit.FormatByteSize(80<<20))) {
		t.Fatalf("nothing says how far the copy is: %v", tt.Texts())
	}
	if err := tt.Click(tx.ServerCancel()); err != nil || !canceled {
		t.Fatalf("Cancel: %v, canceled %v", err, canceled)
	}
	n.finish(saveToFiles, "", false, context.Canceled)
	draw()
	n.progress()
	draw()
	if tt.HasText(tx.SaveFileRunning("film.mov")) {
		t.Fatalf("a canceled copy still shows: %v", tt.Texts())
	}
}
