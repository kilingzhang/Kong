package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

const (
	testCSVMaxRows = 5000
	testCSVMaxCols = 128
)

func TestFilePreviewAdaptiveRichKindsHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, imgPath, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "scores.csv")
	csvText := "name,age,score\nAda,36,92\nCara,41,98\n"
	if err := os.WriteFile(csvPath, []byte(csvText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: csvPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.KindName != "csv" {
		t.Fatalf("CSV preview state = %+v ok=%v", snap, ok)
	}
	if !tt.HasText("name") || !tt.HasText("score") || !tt.HasText("Ada") {
		t.Fatalf("CSV table content missing: %v", tt.Texts())
	}
	if !tt.HasText(a.msg().FilePreviewStatusRows(2)) || !tt.HasText(a.msg().FilePreviewStatusColumns(3)) {
		t.Fatalf("CSV footer counts missing: %v", tt.Texts())
	}

	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	if tt.HasText("Ada") || !tt.HasText("Ln 1, Col 1") {
		t.Fatalf("CSV source editor mode did not activate: %v", tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	if !tt.HasText(a.msg().FilePreviewStatusRows(2)) {
		t.Fatal("CSV preview mode did not restore")
	}

	htmlPath := filepath.Join(proj.RootPath, "index.html")
	htmlText := "<!doctype html>\n<html><body><h1>Kong</h1></body></html>\n"
	if err := os.WriteFile(htmlPath, []byte(htmlText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: htmlPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "html" {
		t.Fatalf("HTML preview state = %+v", snap)
	}
	if !tt.HasText("<!doctype html>") && !tt.HasText("HTML") {
		t.Fatalf("HTML preview content missing: %v", tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()

	videoPath := filepath.Join(proj.RootPath, "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: videoPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "video" {
		t.Fatalf("video kind = %q, want video", snap.KindName)
	}
	if !tt.HasText(a.msg().FilePreviewVideoTitle()) || !tt.HasText("MP4") {
		t.Fatalf("video placeholder/footer missing: %v", tt.Texts())
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: imgPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "image" {
		t.Fatalf("image kind = %q, want image", snap.KindName)
	}
	if !tt.HasText("PNG") || !tt.HasText("64 × 48 px") {
		t.Fatalf("image footer format missing: %v", tt.Texts())
	}

	pdfPath := filepath.Join(proj.RootPath, "paper.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	widePath := filepath.Join(proj.RootPath, "wide.csv")
	var wide strings.Builder
	for i := 0; i < testCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "column-%d", i+1)
	}
	wide.WriteByte('\n')
	for i := 0; i < testCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "%d", i+1)
	}
	wide.WriteByte('\n')
	if err := os.WriteFile(widePath, []byte(wide.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: widePath})
	tt.Frame()
	if !tt.HasText(a.msg().FilePreviewCSVColumnsLimit(testCSVMaxCols)) {
		t.Fatalf("wide CSV column limit notice missing: %v", tt.Texts())
	}

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: pdfPath})
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.KindName != "pdf" {
		t.Fatalf("PDF kind = %q, want pdf", snap.KindName)
	}
	if !tt.HasText(a.msg().FilePreviewRenderUnavailable()) || !tt.HasText("PDF") {
		t.Fatalf("PDF fallback/footer missing: %v", tt.Texts())
	}
}

func TestFilePreviewRichHeadlessSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveSnapshot := func(name string, tt *testpreview.Tester) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "zh-Hans")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "release-plan.csv")
	csvText := "Feature,Owner,Status,Progress\nAdaptive preview,Avery,In progress,0.65\nData table,Jordan,Done,1\nNative video,Avery,Ready for review,0.9\nRemote sync,Weekend,Paused,0.3\n"
	if err := os.WriteFile(csvPath, []byte(csvText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: csvPath})
	tt.Frame()
	saveSnapshot("rich-csv-light", tt)

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSnapshot("rich-csv-dark", tt)

	htmlPath := filepath.Join(proj.RootPath, "release.html")
	if err := os.WriteFile(htmlPath, []byte("<!doctype html>\n<h1>发布说明</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: htmlPath})
	tt.Frame()
	saveSnapshot("rich-html-source-dark", tt)

	videoPath := filepath.Join(proj.RootPath, "demo.mp4")
	if err := os.WriteFile(videoPath, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: videoPath})
	tt.Frame()
	saveSnapshot("rich-video-dark", tt)

	pdfPath := filepath.Join(proj.RootPath, "指南.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: pdfPath})
	tt.Frame()
	saveSnapshot("rich-pdf-dark", tt)

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	bigPath := filepath.Join(proj.RootPath, "big.csv")
	var big strings.Builder
	big.WriteString("id,name,status,value\n")
	for i := 0; i < testCSVMaxRows+5; i++ {
		status := "paused"
		if i%2 == 0 {
			status = "active"
		}
		fmt.Fprintf(&big, "%d,item-%d,%s,%.1f\n", i+1, i+1, status, float64(i)*1.5)
	}
	if err := os.WriteFile(bigPath, []byte(big.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: bigPath})
	tt.Frame()
	saveSnapshot("rich-csv-large-light", tt)

	widePath := filepath.Join(proj.RootPath, "wide.csv")
	var wide strings.Builder
	for i := 0; i < testCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "column-%d", i+1)
	}
	wide.WriteByte('\n')
	for i := 0; i < testCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "%d", i+1)
	}
	wide.WriteByte('\n')
	if err := os.WriteFile(widePath, []byte(wide.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: widePath})
	tt.Frame()
	saveSnapshot("rich-csv-wide-light", tt)
}

type richTestVideoDecoder struct {
	frame int
}

func (d *richTestVideoDecoder) frames() []image.Image {
	mk := func(r, g, b uint8) image.Image {
		img := image.NewRGBA(image.Rect(0, 0, 480, 270))
		for y := 0; y < 270; y++ {
			for x := 0; x < 480; x++ {
				shade := uint8(30 + (x*90)/480)
				img.SetRGBA(x, y, color.RGBA{R: r + shade/3, G: g + shade/3, B: b + shade/2, A: 255})
			}
		}
		return img
	}
	return []image.Image{mk(28, 30, 40), mk(52, 40, 48), mk(28, 46, 54)}
}

func (d *richTestVideoDecoder) Next() (ui.VideoFrame, error) {
	frames := d.frames()
	if d.frame >= len(frames) {
		return ui.VideoFrame{}, io.EOF
	}
	f := ui.VideoFrame{Image: frames[d.frame], Duration: 4 * time.Second}
	d.frame++
	return f, nil
}

func (d *richTestVideoDecoder) Rewind() error {
	d.frame = 0
	return nil
}

func (d *richTestVideoDecoder) Duration() time.Duration { return 12 * time.Second }

func TestFilePreviewCSVDiffModesHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "diff.csv")
	if err := os.WriteFile(csvPath, []byte("name,age\nAda,37\nCara,41\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{
		Path:       csvPath,
		Diff:       "@@ -1,3 +1,3 @@\n name,age\n-Ada,36\n+Ada,37\n Cara,41\n",
		DiffKind:   "update",
		PreferDiff: true,
	})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	snap, _ := a.explorer().PreviewSnapshot(blk.ID)
	if !snap.ShowingDiff {
		t.Fatal("CSV with a diff should open the diff view")
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if snap.ShowingDiff {
		t.Fatal("Preview should switch out of diff view to the CSV table")
	}
	if !tt.HasText("Ada") || !tt.HasText("Cara") {
		t.Fatalf("CSV table missing after diff toggle: %v", tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	click(t, tt, a.msg().FilePreviewModeDiff())
	tt.Frame()
	snap, _ = a.explorer().PreviewSnapshot(blk.ID)
	if !snap.ShowingDiff {
		t.Fatal("Diff should return to the diff view")
	}
}

func TestFilePreviewCSVReloadsOnFileChange(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "live.csv")
	if err := os.WriteFile(csvPath, []byte("name,score\nAda,36\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: csvPath})
	tt.Frame()
	if !tt.HasText("Ada") || !tt.HasText("36") {
		t.Fatalf("initial CSV table missing: %v", tt.Texts())
	}

	if err := os.WriteFile(csvPath, []byte("name,score\nAda,37\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().SyncFilePreviewAfterFileChange(s1.ID, []agentproto.FileChangeMeta{{Path: csvPath, Kind: "update"}}, true)
	tt.Frame()
	if !tt.HasText("37") {
		t.Fatalf("reloaded CSV score missing: %v", tt.Texts())
	}
	if !tt.HasText(a.msg().FilePreviewStatusRows(1)) {
		t.Fatalf("CSV reload should keep the table preview footer active: %v", tt.Texts())
	}
}
