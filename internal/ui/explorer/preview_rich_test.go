package explorer

import (
	"image"
	"image/color"
	"io"
	"kong/internal/assetviewer"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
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

func previewKindForPathForTest(path string) fileContentKind {
	switch {
	case kit.IsVideoPreviewExt(path):
		return fileKindVideo
	case kit.IsAudioPreviewExt(path):
		return fileKindAudio
	case kit.IsPDFPreviewExt(path):
		return fileKindPDF
	case kit.IsHTMLPreviewExt(path):
		return fileKindHTML
	case kit.IsCSVPreviewExt(path):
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
	if res := loadFilePreviewData(filepath.Join(dir, "picture.png"), 0); res.assetKind != assetviewer.Hex {
		t.Fatalf("invalid PNG = kind %d, want its bytes", res.kind)
	}
}

func TestRemoteFilePreviewFallsBackToLocalUnsentAttachment(t *testing.T) {
	ex, h := newTestController()
	h.usesGateway = true
	dir := t.TempDir()
	localVideo := filepath.Join(dir, "0-clip.mp4")
	if err := os.WriteFile(localVideo, []byte("fake-mp4-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	fp := newFilePreviewPane()
	fp.serverID = "remote-mac"
	fp.path = localVideo
	fp.reloadDiskData(ex)

	if fp.kind != fileKindVideo {
		t.Fatalf("expected local unsent video fallback to fileKindVideo when remote host unavailable, got kind=%v err=%q", fp.kind, fp.errText)
	}
	if fp.fileSize != int64(len("fake-mp4-payload")) {
		t.Fatalf("fileSize = %d, want %d", fp.fileSize, len("fake-mp4-payload"))
	}
}

type explorerRichTestVideoDecoder struct {
	frame int
}

func (d *explorerRichTestVideoDecoder) frames() []image.Image {
	mk := func(r, g, b uint8) image.Image {
		img := image.NewRGBA(image.Rect(0, 0, 480, 270))
		for y := 0; y < 270; y++ {
			for x := 0; x < 480; x++ {
				img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
			}
		}
		return img
	}
	return []image.Image{mk(28, 30, 40), mk(52, 40, 48), mk(28, 46, 54)}
}

func (d *explorerRichTestVideoDecoder) Next() (ui.VideoFrame, error) {
	frames := d.frames()
	if d.frame >= len(frames) {
		return ui.VideoFrame{}, io.EOF
	}
	f := ui.VideoFrame{Image: frames[d.frame], Duration: 4 * time.Second}
	d.frame++
	return f, nil
}

func (d *explorerRichTestVideoDecoder) Rewind() error           { d.frame = 0; return nil }
func (d *explorerRichTestVideoDecoder) Duration() time.Duration { return 12 * time.Second }

func TestFilePreviewCSVSortAndVideoControlsHeadless(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "scores.csv")
	if err := os.WriteFile(csvPath, []byte("name,age,score\nAda,36,92\nCara,41,98\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.RenderFilePreviewBlock(c, RenderPreviewOpts{
			Theme:   c.Theme(),
			Palette: kit.Colors(c.Theme().Dark),
			Metrics: kit.Metrics(false),
			BlockID: "fp-1",
			PaneW:   900,
		})
	}, 900, 600)
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: csvPath})
	tt.Frame()
	fp := ex.previews["fp-1"]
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

	videoPath := filepath.Join(dir, "controls.mp4")
	if err := os.WriteFile(videoPath, []byte("placeholder"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.OpenFilePreviewFromBlock("chat-1", dir, kit.FilePreviewTarget{Path: videoPath})
	tt.Frame()
	player, err := ui.NewVideoPlayer(&explorerRichTestVideoDecoder{})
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

	tx := h.Msg()
	testClick(t, tt, tx.FilePreviewVideoPlay())
	tt.Frame()
	if !player.Playing() {
		t.Fatal("play control did not start playback")
	}
	testClick(t, tt, tx.FilePreviewVideoPause())
	tt.Frame()
	if player.Playing() {
		t.Fatal("pause control did not pause playback")
	}
	testClick(t, tt, tx.FilePreviewVideoMute())
	tt.Frame()
	if !player.Muted() {
		t.Fatal("mute control did not mute")
	}
	testClick(t, tt, tx.FilePreviewVideoUnmute())
	tt.Frame()
	if player.Muted() {
		t.Fatal("unmute control did not restore sound")
	}
	testClick(t, tt, tx.FilePreviewVideoLoop())
	tt.Frame()
	if !player.Loop() {
		t.Fatal("loop control did not enable looping")
	}
	if !tt.HasText("480 × 270 px") || !tt.HasText("00:12") {
		t.Fatalf("video metadata missing from footer: %v", tt.Texts())
	}
}
