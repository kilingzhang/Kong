package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"kong/internal/testpreview"
)

func TestFilePreviewAdaptiveTypeDetection(t *testing.T) {
	cases := []struct {
		path string
		kind fileContentKind
	}{
		{path: "movie.mp4", kind: fileKindVideo},
		{path: "clip.mov", kind: fileKindVideo},
		{path: "voice.webm", kind: fileKindVideo},
		{path: "track.mp3", kind: fileKindAudio},
		{path: "voice.flac", kind: fileKindAudio},
		{path: "data.csv", kind: fileKindCSV},
		{path: "data.tsv", kind: fileKindCSV},
		{path: "index.html", kind: fileKindHTML},
		{path: "index.htm", kind: fileKindHTML},
		{path: "paper.pdf", kind: fileKindPDF},
		{path: "component.ts", kind: fileKindCode},
		{path: "service.go", kind: fileKindCode},
	}
	for _, tc := range cases {
		if got := previewKindForPathForTest(tc.path); got != tc.kind {
			t.Fatalf("%s resolved to %d, want %d", tc.path, got, tc.kind)
		}
	}
}

// previewKindForPathForTest mirrors the loader's extension routing without
// touching the filesystem.
func previewKindForPathForTest(path string) fileContentKind {
	switch {
	case isVideoPreviewExt(path):
		return fileKindVideo
	case isAudioPreviewExt(path):
		return fileKindAudio
	case isPDFPreviewExt(path):
		return fileKindPDF
	case isHTMLPreviewExt(path):
		return fileKindHTML
	case isCSVPreviewExt(path):
		return fileKindCSV
	default:
		return fileKindCode
	}
}

func TestCSVPreviewParsingDelimitersHeadersAndLimits(t *testing.T) {
	data := parseCSVPreview("name,age,score\nAda,36,92\nCara,41,98\n", "table.csv")
	if data == nil {
		t.Fatal("expected CSV data")
	}
	if data.Delimiter != ',' || !data.HasHeader {
		t.Fatalf("delimiter=%q hasHeader=%v, want comma with header", data.Delimiter, data.HasHeader)
	}
	if got := data.dataRowCount(); got != 2 {
		t.Fatalf("data rows = %d, want 2", got)
	}
	if len(data.Columns) != 3 || data.Columns[0].Title != "name" {
		t.Fatalf("columns = %+v", data.Columns)
	}
	if data.Columns[0].Numeric || !data.Columns[1].Numeric || !data.Columns[2].Numeric {
		t.Fatalf("numeric detection = %+v", data.Columns)
	}

	semi := parseCSVPreview("name;price\nKong;12,50\n", "prices.csv")
	if semi == nil || semi.Delimiter != ';' {
		t.Fatalf("semicolon sniffing failed: %+v", semi)
	}
	if len(semi.Rows) != 2 || semi.Rows[1][1] != "12,50" {
		t.Fatalf("semicolon rows = %+v", semi.Rows)
	}

	tsv := parseCSVPreview("a\tb\tc\n1\t2\t3\n", "table.tsv")
	if tsv == nil || tsv.Delimiter != '\t' || len(tsv.Columns) != 3 {
		t.Fatalf("TSV parsing failed: %+v", tsv)
	}

	quoted := parseCSVPreview("name,note\nAda,\"likes, commas\"\n", "notes.csv")
	if quoted == nil || len(quoted.Rows) != 2 || quoted.Rows[1][1] != "likes, commas" {
		t.Fatalf("quoted fields = %+v", quoted)
	}

	noHeader := parseCSVPreview("1,2,3\n4,5,6\n", "numbers.csv")
	if noHeader == nil || noHeader.HasHeader {
		t.Fatalf("numeric first row should not be a header: %+v", noHeader)
	}
	if got := noHeader.dataRowCount(); got != 2 {
		t.Fatalf("numeric data rows = %d, want 2", got)
	}

	if got := parseCSVPreview("\uFEFFa,b\n1,2\n", "bom.csv"); got == nil || got.Rows[0][0] != "a" {
		t.Fatalf("BOM was not stripped: %+v", got)
	}

	var many strings.Builder
	for i := 0; i < filePreviewCSVMaxRows+5; i++ {
		many.WriteString("row")
		many.WriteString("\n")
	}
	capped := parseCSVPreview(many.String(), "many.csv")
	if capped == nil || !capped.TruncatedRows {
		t.Fatalf("expected row cap notice, got %+v", capped)
	}
	if got := capped.dataRowCount(); got != filePreviewCSVMaxRows {
		t.Fatalf("kept %d data rows, want %d", got, filePreviewCSVMaxRows)
	}

	var wide strings.Builder
	for i := 0; i < filePreviewCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		wide.WriteString("x")
	}
	wide.WriteByte('\n')
	wide.WriteString(strings.Repeat("v,", filePreviewCSVMaxCols) + "v\n")
	wideData := parseCSVPreview(wide.String(), "wide.csv")
	if wideData == nil || !wideData.TruncatedColumns || wideData.TruncatedRows || len(wideData.Columns) > filePreviewCSVMaxCols {
		t.Fatalf("column cap failed: cols=%d rows=%v colsTrunc=%v", len(wideData.Columns), wideData.TruncatedRows, wideData.TruncatedColumns)
	}
}

func TestCSVPreviewTextDecoding(t *testing.T) {
	original := "名称,数量\n苹果,3\n"
	gbk, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(original))
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeCSVText(gbk); got != original {
		t.Fatalf("GB18030 decode = %q, want %q", got, original)
	}

	utf16le, _, err := transform.Bytes(unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.UseBOM).NewEncoder(), []byte(original))
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeCSVText(utf16le); got != original {
		t.Fatalf("UTF-16 decode = %q, want %q", got, original)
	}

	if got := decodeCSVText([]byte("\uFEFFa,b\n")); !strings.HasPrefix(got, "a,b") {
		t.Fatalf("UTF-8 BOM decode = %q", got)
	}
}

func TestFilePreviewAdaptiveRichKindsHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, imgPath, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "scores.csv")
	csvText := "name,age,score\nAda,36,92\nCara,41,98\n"
	if err := os.WriteFile(csvPath, []byte(csvText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: csvPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil {
		t.Fatal("missing preview state")
	}
	if fp.kind != fileKindCSV || !fp.richView.csvPreviewMode || fp.richView.csvData == nil {
		t.Fatalf("CSV preview state = kind %d, preview %v, data %+v", fp.kind, fp.richView.csvPreviewMode, fp.richView.csvData)
	}
	if got := fp.richView.csvData.dataRowCount(); got != 2 {
		t.Fatalf("CSV rows = %d, want 2", got)
	}
	if !tt.HasText("name") || !tt.HasText("score") || !tt.HasText("Ada") {
		t.Fatalf("CSV table content missing: %v", tt.Texts())
	}
	if !tt.HasText(a.msg().FilePreviewStatusRows(2)) || !tt.HasText(a.msg().FilePreviewStatusColumns(3)) {
		t.Fatalf("CSV footer counts missing: %v", tt.Texts())
	}

	fp.richView.csvSort = ui.SortOrder{Column: "c2", Descending: true}
	tt.Frame()
	if got := fp.csvCell(0, 2); got != "98" {
		t.Fatalf("descending sort first score = %q, want 98", got)
	}
	fp.richView.csvSort = ui.SortOrder{Column: "c2"}
	tt.Frame()
	if got := fp.csvCell(0, 2); got != "92" {
		t.Fatalf("ascending sort first score = %q, want 92", got)
	}

	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	if fp.richView.csvPreviewMode {
		t.Fatal("CSV source mode did not activate")
	}
	if fp.edState.Buffer == nil || !strings.HasPrefix(fp.edState.Buffer.Line(0), "name,age,score") {
		t.Fatal("CSV source buffer missing")
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	if !fp.richView.csvPreviewMode {
		t.Fatal("CSV preview mode did not restore")
	}

	htmlPath := filepath.Join(proj.RootPath, "index.html")
	htmlText := "<!doctype html>\n<html><body><h1>Kong</h1></body></html>\n"
	if err := os.WriteFile(htmlPath, []byte(htmlText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: htmlPath})
	tt.Frame()
	if fp.kind != fileKindHTML || !fp.richView.htmlPreviewMode {
		t.Fatalf("HTML preview state = kind %d, preview %v", fp.kind, fp.richView.htmlPreviewMode)
	}
	// Headless runs have no native window web view, so the source remains
	// readable and renders through the code view.
	if fp.edState.Buffer == nil || !strings.HasPrefix(fp.edState.Buffer.Line(0), "<!doctype html>") {
		t.Fatal("HTML source buffer missing")
	}
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	if fp.richView.htmlPreviewMode {
		t.Fatal("HTML source mode did not activate")
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	if !fp.richView.htmlPreviewMode {
		t.Fatal("HTML preview mode did not restore")
	}

	videoPath := filepath.Join(proj.RootPath, "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: videoPath})
	tt.Frame()
	if fp.kind != fileKindVideo {
		t.Fatalf("video kind = %d, want video", fp.kind)
	}
	if fp.mediaView.videoPlayer != nil {
		t.Fatal("headless previews must not open a native video player")
	}
	if !tt.HasText(a.msg().FilePreviewVideoTitle()) || !tt.HasText("MP4") {
		t.Fatalf("video placeholder/footer missing: %v", tt.Texts())
	}

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: imgPath})
	tt.Frame()
	if fp.kind != fileKindImage {
		t.Fatalf("image kind = %d, want image", fp.kind)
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
	for i := 0; i < filePreviewCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "column-%d", i+1)
	}
	wide.WriteByte('\n')
	for i := 0; i < filePreviewCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "%d", i+1)
	}
	wide.WriteByte('\n')
	if err := os.WriteFile(widePath, []byte(wide.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: widePath})
	tt.Frame()
	if !tt.HasText(a.msg().FilePreviewCSVColumnsLimit(filePreviewCSVMaxCols)) {
		t.Fatalf("wide CSV column limit notice missing: %v", tt.Texts())
	}

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: pdfPath})
	tt.Frame()
	if fp.kind != fileKindPDF {
		t.Fatalf("PDF kind = %d, want PDF", fp.kind)
	}
	if !tt.HasText(a.msg().FilePreviewRenderUnavailable()) || !tt.HasText("PDF") {
		t.Fatalf("PDF fallback/footer missing: %v", tt.Texts())
	}
	if fp.mediaView.videoPlayer != nil || fp.richView.docView != nil {
		t.Fatal("switching away from media must release native views")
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
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "release-plan.csv")
	csvText := "Feature,Owner,Status,Progress\nAdaptive preview,Avery,In progress,0.65\nData table,Jordan,Done,1\nNative video,Avery,Ready for review,0.9\nRemote sync,Weekend,Paused,0.3\n"
	if err := os.WriteFile(csvPath, []byte(csvText), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: csvPath})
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
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: htmlPath})
	tt.Frame()
	saveSnapshot("rich-html-source-dark", tt)

	videoPath := filepath.Join(proj.RootPath, "demo.mp4")
	if err := os.WriteFile(videoPath, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: videoPath})
	tt.Frame()
	saveSnapshot("rich-video-dark", tt)

	player, err := ui.NewVideoPlayer(&richTestVideoDecoder{})
	if err != nil {
		t.Fatal(err)
	}
	player.Pause()
	fp := a.paneMaps.filePreviews[findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview).ID]
	fp.mediaView.videoPlayer = player
	tt.Frame()
	saveSnapshot("rich-video-player-dark", tt)
	player.Close()
	fp.mediaView.videoPlayer = nil

	pdfPath := filepath.Join(proj.RootPath, "指南.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: pdfPath})
	tt.Frame()
	saveSnapshot("rich-pdf-dark", tt)

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	bigPath := filepath.Join(proj.RootPath, "big.csv")
	var big strings.Builder
	big.WriteString("id,name,status,value\n")
	for i := 0; i < filePreviewCSVMaxRows+5; i++ {
		status := "paused"
		if i%2 == 0 {
			status = "active"
		}
		fmt.Fprintf(&big, "%d,item-%d,%s,%.1f\n", i+1, i+1, status, float64(i)*1.5)
	}
	if err := os.WriteFile(bigPath, []byte(big.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: bigPath})
	tt.Frame()
	saveSnapshot("rich-csv-large-light", tt)

	widePath := filepath.Join(proj.RootPath, "wide.csv")
	var wide strings.Builder
	for i := 0; i < filePreviewCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "column-%d", i+1)
	}
	wide.WriteByte('\n')
	for i := 0; i < filePreviewCSVMaxCols+3; i++ {
		if i > 0 {
			wide.WriteByte(',')
		}
		fmt.Fprintf(&wide, "%d", i+1)
	}
	wide.WriteByte('\n')
	if err := os.WriteFile(widePath, []byte(wide.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: widePath})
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

func TestFilePreviewVideoControlsHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	videoPath := filepath.Join(proj.RootPath, "controls.mp4")
	if err := os.WriteFile(videoPath, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: videoPath})
	tt.Frame()

	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	player, err := ui.NewVideoPlayer(&richTestVideoDecoder{})
	if err != nil {
		t.Fatal(err)
	}
	player.Pause()
	defer player.Close()
	fp.mediaView.videoPlayer = player
	tt.Frame()
	if player.Playing() {
		t.Fatal("video must open paused")
	}

	click(t, tt, a.msg().FilePreviewVideoPlay())
	tt.Frame()
	if !player.Playing() {
		t.Fatal("play control did not start playback")
	}
	click(t, tt, a.msg().FilePreviewVideoPause())
	tt.Frame()
	if player.Playing() {
		t.Fatal("pause control did not pause playback")
	}

	click(t, tt, a.msg().FilePreviewVideoMute())
	tt.Frame()
	if !player.Muted() {
		t.Fatal("mute control did not mute")
	}
	click(t, tt, a.msg().FilePreviewVideoUnmute())
	tt.Frame()
	if player.Muted() {
		t.Fatal("unmute control did not restore sound")
	}

	click(t, tt, a.msg().FilePreviewVideoLoop())
	tt.Frame()
	if !player.Loop() {
		t.Fatal("loop control did not enable looping")
	}
	if !tt.HasText("480 × 270 px") || !tt.HasText("00:12") {
		t.Fatalf("video metadata missing from footer: %v", tt.Texts())
	}
}

func TestLoadFilePreviewDataAdaptiveKinds(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"clip.mp4":    "placeholder",
		"tone.mp3":    "placeholder",
		"table.csv":   "name,score\nAda,92\n",
		"page.html":   "<h1>Kong</h1>\n",
		"guide.pdf":   "%PDF-1.4\n",
		"module.ts":   "export const kong = 1;\n",
		"readme.md":   "# Kong\n",
		"picture.png": "placeholder",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]fileContentKind{
		"clip.mp4":  fileKindVideo,
		"tone.mp3":  fileKindAudio,
		"table.csv": fileKindCSV,
		"page.html": fileKindHTML,
		"guide.pdf": fileKindPDF,
		"module.ts": fileKindCode,
		"readme.md": fileKindMarkdown,
	}
	for name, want := range cases {
		res := loadFilePreviewData(filepath.Join(dir, name), 0)
		if res.kind != want {
			t.Fatalf("%s loaded as kind %d, want %d (err=%q)", name, res.kind, want, res.errText)
		}
	}
	if res := loadFilePreviewData(filepath.Join(dir, "table.csv"), 0); res.csv == nil || res.csv.dataRowCount() != 1 {
		t.Fatalf("CSV load data = %+v", res.csv)
	}
	if res := loadFilePreviewData(filepath.Join(dir, "picture.png"), 0); res.kind != fileKindBinary {
		t.Fatalf("invalid PNG = kind %d, want binary", res.kind)
	}
}

func TestFilePreviewCSVDiffModesHeadless(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "diff.csv")
	if err := os.WriteFile(csvPath, []byte("name,age\nAda,37\nCara,41\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{
		Path:       csvPath,
		Diff:       "@@ -1,3 +1,3 @@\n name,age\n-Ada,36\n+Ada,37\n Cara,41\n",
		DiffKind:   "update",
		PreferDiff: true,
	})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	if !fp.isShowingDiff() {
		t.Fatal("CSV with a diff should open the diff view")
	}
	click(t, tt, a.msg().FilePreviewModeRendered())
	tt.Frame()
	if !fp.richView.csvPreviewMode || fp.isShowingDiff() {
		t.Fatalf("Preview should show the CSV table: csv=%v diff=%v", fp.richView.csvPreviewMode, fp.isShowingDiff())
	}
	if !tt.HasText("Ada") || !tt.HasText("Cara") {
		t.Fatalf("CSV table missing after diff toggle: %v", tt.Texts())
	}
	click(t, tt, a.msg().FilePreviewModeSource())
	tt.Frame()
	if fp.richView.csvPreviewMode || fp.edState.Buffer == nil {
		t.Fatal("Code should show the CSV source buffer")
	}
	click(t, tt, a.msg().FilePreviewModeDiff())
	tt.Frame()
	if !fp.isShowingDiff() {
		t.Fatal("Diff should return to the diff view")
	}
}

func TestFilePreviewCSVReloadsOnFileChange(t *testing.T) {
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	csvPath := filepath.Join(proj.RootPath, "live.csv")
	if err := os.WriteFile(csvPath, []byte("name,score\nAda,36\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: csvPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	fp := a.paneMaps.filePreviews[blk.ID]
	if got := fp.csvCell(0, 1); got != "36" {
		t.Fatalf("initial CSV score = %q", got)
	}

	if err := os.WriteFile(csvPath, []byte("name,score\nAda,37\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.syncFilePreviewAfterFileChange(s1.ID, []agentproto.FileChangeMeta{{Path: csvPath, Kind: "update"}}, true)
	tt.Frame()
	if got := fp.csvCell(0, 1); got != "37" {
		t.Fatalf("reloaded CSV score = %q, want 37", got)
	}
	if !fp.richView.csvPreviewMode {
		t.Fatal("CSV reload should keep the table preview active")
	}
}
