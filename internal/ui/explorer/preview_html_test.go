package explorer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// docProbeHost notes what a pane holds when it goes to load its web view:
// RuntimeReady is the first thing ensureDocView asks for.
type docProbeHost struct {
	*fakeHost
	onDocLoad func()
}

func (h docProbeHost) RuntimeReady() bool {
	h.onDocLoad()
	return false
}

func TestHTMLPreviewLoadsWebViewWithTheTextJustRead(t *testing.T) {
	fp := newFilePreviewPane()
	var seen []string
	ex := New(docProbeHost{fakeHost: newFakeHost(), onDocLoad: func() { seen = append(seen, fp.textContent) }})

	fp.path = "/remote/one.html"
	fp.applyLoadResult(ex, classifyLoadedTextBytes(fp.path, 10, fp.modTime, []byte("<p>one</p>"), false))
	fp.path = "/remote/two.html"
	fp.applyLoadResult(ex, classifyLoadedTextBytes(fp.path, 10, fp.modTime, []byte("<p>two</p>"), false))

	if want := []string{"<p>one</p>", "<p>two</p>"}; !slices.Equal(seen, want) {
		t.Fatalf("web view loaded with %q, want %q", seen, want)
	}
}

func TestHTMLPreviewOpensAFileOnlyFromThisMachine(t *testing.T) {
	page := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(page, []byte("<p>local</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp := newFilePreviewPane()
	fp.path = page

	local := newFakeHost()
	if !New(local).htmlLoadsFromDisk(fp) {
		t.Error("a page on this machine should load from its file")
	}
	// A phone, or a window on another host, may hold the same path.
	remote := newFakeHost()
	remote.usesGateway = true
	if New(remote).htmlLoadsFromDisk(fp) {
		t.Error("another host's page should load from the text read from it")
	}
}
