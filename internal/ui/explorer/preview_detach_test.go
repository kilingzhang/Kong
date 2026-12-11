package explorer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"kong/internal/agentproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/locales"
)

type previewRuntimeHost struct {
	*fakeHost
	runtimeReady    bool
	mainWindowCalls int
}

func newPreviewRuntimeHost(ready bool) (*Controller, *previewRuntimeHost) {
	fake := newFakeHost()
	h := &previewRuntimeHost{fakeHost: fake, runtimeReady: ready}
	ex := New(h)
	fake.ex = ex
	return ex, h
}

func (h *previewRuntimeHost) RuntimeReady() bool { return h.runtimeReady }

func (h *previewRuntimeHost) MainWindow() *mygo.Window {
	h.mainWindowCalls++
	return nil
}

func TestHTMLPreviewKeepsRenderedModeWhenTheSameFileChanges(t *testing.T) {
	fp := newFilePreviewPane()
	ex := New(docProbeHost{fakeHost: newFakeHost(), onDocLoad: func() {}})

	fp.path = "/remote/page.html"
	fp.applyLoadResult(ex, classifyLoadedTextBytes(fp.path, 10, fp.modTime, []byte("<p>one</p>"), false))
	fp.applyLoadResult(ex, classifyLoadedTextBytes(fp.path, 10, fp.modTime, []byte("<p>two</p>"), false))

	if !fp.richView.htmlPreviewMode {
		t.Fatal("same-path reload left the rendered HTML mode")
	}
	if fp.textContent != "<p>two</p>" {
		t.Fatalf("textContent = %q, want the new HTML", fp.textContent)
	}
}

func TestHTMLPreviewRecreatesADetachedDocumentView(t *testing.T) {
	t.Setenv("CI", "true")
	ex, h := newPreviewRuntimeHost(true)
	fp := newFilePreviewPane()
	fp.kind = fileKindHTML
	fp.path = "/tmp/detached.html"
	fp.fileSize = 24
	fp.richView.htmlPreviewMode = true
	fp.textContent = "<h1>detached</h1>"
	fp.edState.Buffer = editor.NewBuffer(fp.textContent)

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderFilePreviewDocView(c, c.Theme(), kit.Colors(c.Theme().Dark), locales.In("en"), "fp-1", fp)
	}, 800, 600)
	tt.Frame()

	if h.mainWindowCalls == 0 {
		t.Fatal("rendering did not try to recreate the HTML web view")
	}
	if tt.HasText("detached") {
		t.Fatalf("detached HTML fell back to source: %v", tt.Texts())
	}
}

func TestHTMLPreviewFallsBackToSourceWithoutARuntime(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newPreviewRuntimeHost(false)
	fp := newFilePreviewPane()
	fp.kind = fileKindHTML
	fp.path = "/tmp/headless.html"
	fp.fileSize = 24
	fp.richView.htmlPreviewMode = true
	fp.textContent = "<h1>headless</h1>"
	fp.edState.Buffer = editor.NewBuffer(fp.textContent)

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderFilePreviewDocView(c, c.Theme(), kit.Colors(c.Theme().Dark), locales.In("en"), "fp-1", fp)
	}, 800, 600)
	tt.Frame()

	if !tt.HasText("Code editor") {
		t.Fatalf("headless HTML source fallback missing: %v", tt.Texts())
	}
}

func TestPDFPreviewRecreatesADetachedDocumentView(t *testing.T) {
	t.Setenv("CI", "true")
	ex, h := newPreviewRuntimeHost(true)
	fp := newFilePreviewPane()
	fp.kind = fileKindPDF
	fp.path = "/tmp/detached.pdf"
	fp.fileSize = 1024

	tx := locales.In("en")
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderFilePreviewDocView(c, c.Theme(), kit.Colors(c.Theme().Dark), tx, "fp-1", fp)
	}, 800, 600)
	tt.Frame()

	if h.mainWindowCalls == 0 {
		t.Fatal("rendering did not try to recreate the PDF web view")
	}
	if tt.HasText(tx.FilePreviewRenderUnavailable()) {
		t.Fatalf("detached PDF showed the unavailable card while its view was pending: %v", tt.Texts())
	}
}

func TestVideoPreviewRecreatesADetachedPlayer(t *testing.T) {
	t.Setenv("CI", "true")
	ex, _ := newPreviewRuntimeHost(true)
	fp := newFilePreviewPane()
	fp.kind = fileKindVideo
	fp.path = filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(fp.path, []byte("not a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp.fileSize = 11

	tx := locales.In("en")
	testpreview.NewTester(t, func(c *ui.Context) {
		ex.renderFilePreviewVideoView(c, filePreviewViewArgs{
			t: c.Theme(), p: kit.Colors(c.Theme().Dark), tx: tx, blockID: "fp-1", fp: fp,
		})
	}, 800, 600).Frame()

	if fp.mediaView.videoPlayer == nil && fp.mediaView.videoErr == "" {
		t.Fatal("rendering did not try to recreate the detached video player")
	}
	fp.closeVideoPlayer(ex)
}

func TestFileChangeKeepsRenderedPreviewModes(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		initial string
		updated string
	}{
		{"html", "page.html", "<html><body>one</body></html>", "<html><body>two</body></html>"},
		{"markdown", "page.md", "# one\n", "# two\n"},
		{"csv", "page.csv", "name\none\n", "name\ntwo\n"},
		{"jsonl", "page.jsonl", `{"name":"one"}` + "\n", `{"name":"two"}` + "\n"},
		{"notebook", "page.ipynb",
			`{"cells":[{"cell_type":"markdown","metadata":{},"source":["one"]}],"metadata":{},"nbformat":4,"nbformat_minor":5}`,
			`{"cells":[{"cell_type":"markdown","metadata":{},"source":["two"]}],"metadata":{},"nbformat":4,"nbformat_minor":5}`},
		{"patch", "change.patch", "@@ -1 +1 @@\n-one\n+one\n", "@@ -1 +1 @@\n-one\n+two\n"},
		{"config", "settings.toml", `name = "one"` + "\n", `name = "two"` + "\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ex, _ := newTestController()
			dir := t.TempDir()
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, []byte(tc.initial), 0o644); err != nil {
				t.Fatal(err)
			}

			fp := newFilePreviewPane()
			fp.blockID = "fp-1"
			fp.path = path
			fp.projectRoot = dir
			ex.previews[fp.blockID] = fp
			fp.openTarget(ex, kit.FilePreviewTarget{Path: path}, dir)
			if !fp.supportsPreviewMode() || !fp.previewModeActive() {
				t.Fatalf("initial preview = kind %v active=%v", fp.kind, fp.previewModeActive())
			}

			fp.applyTargetDiff(kit.FilePreviewTarget{
				Path: path, Diff: "@@ -1 +1 @@\n-old\n+one", DiffKind: "edit",
			}, true)
			fp.diffView.diffViewMode = false

			if err := os.WriteFile(path, []byte(tc.updated), 0o644); err != nil {
				t.Fatal(err)
			}
			ex.SyncFilePreviewAfterFileChange("s1", []agentproto.FileChangeMeta{{
				Path: path, Kind: "edit", Diff: "@@ -1 +1 @@\n-one\n+two",
			}}, true)

			if fp.diffView.diffViewMode || fp.isShowingDiff() {
				t.Fatal("a file change switched a rendered preview back to the diff")
			}
			if !fp.previewModeActive() {
				t.Fatal("a file change left the rendered preview mode")
			}
			if !strings.Contains(fp.textContent, "two") {
				t.Fatalf("textContent = %q, want the changed content", fp.textContent)
			}
		})
	}
}

func TestFileChangeKeepsHTMLSourceModeChosenByUser(t *testing.T) {
	ex, _ := newTestController()
	dir := t.TempDir()
	page := filepath.Join(dir, "page.html")
	if err := os.WriteFile(page, []byte("<html><body>one</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	fp := newFilePreviewPane()
	fp.blockID = "fp-1"
	fp.path = page
	fp.projectRoot = dir
	ex.previews[fp.blockID] = fp
	fp.openTarget(ex, kit.FilePreviewTarget{Path: page}, dir)
	fp.richView.htmlPreviewMode = false

	if err := os.WriteFile(page, []byte("<html><body>two</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.SyncFilePreviewAfterFileChange("s1", []agentproto.FileChangeMeta{{
		Path: page, Kind: "edit", Diff: "@@ -1 +1 @@\n-one\n+two",
	}}, true)

	if fp.richView.htmlPreviewMode {
		t.Fatal("a file change switched an HTML source view back to the rendered view")
	}
	if !strings.Contains(fp.textContent, "two") {
		t.Fatalf("textContent = %q, want the changed HTML", fp.textContent)
	}
}

func TestFileChangeStopsPlayingAudioPreview(t *testing.T) {
	ex, h := newTestController()
	dir := t.TempDir()
	path := filepath.Join(dir, "clip.mp3")
	if err := os.WriteFile(path, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}

	fp := newFilePreviewPane()
	fp.blockID = "fp-1"
	fp.path = path
	fp.projectRoot = dir
	ex.previews[fp.blockID] = fp
	fp.openTarget(ex, kit.FilePreviewTarget{Path: path}, dir)
	if fp.kind != fileKindAudio {
		t.Fatalf("kind = %v, want audio", fp.kind)
	}
	h.audioSource = fp.mediaSourcePath()
	h.audioActive = true

	if err := os.WriteFile(path, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.SyncFilePreviewAfterFileChange("s1", []agentproto.FileChangeMeta{{
		Path: path, Kind: "edit",
	}}, true)

	if h.audioStops != 1 {
		t.Fatalf("audio stop calls = %d, want 1", h.audioStops)
	}
}
