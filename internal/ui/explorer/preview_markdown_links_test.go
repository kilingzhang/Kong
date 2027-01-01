package explorer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

type remoteCodeLinkHost struct {
	*fakeHost
	existsFn     func(serverID, path string) (exists, pending bool)
	shownTargets []kit.FilePreviewTarget
}

func (h *remoteCodeLinkHost) CachedPathForServer(serverID, path string) (pathfmt.PathStat, bool) {
	if h.existsFn == nil {
		return pathfmt.PathStat{}, false
	}
	exists, pending := h.existsFn(serverID, path)
	if exists {
		return pathfmt.PathStat{Kind: pathfmt.PathFile}, pending
	}
	return pathfmt.PathStat{}, pending
}

func (h *remoteCodeLinkHost) ShowOpenFileTab(_ string, _ string, target kit.FilePreviewTarget) bool {
	h.shownTargets = append(h.shownTargets, target)
	return true
}

func TestConfigureMarkdownPreviewLinksRemotePendingAndProjectRootFallback(t *testing.T) {
	baseHost := newFakeHost()
	h := &remoteCodeLinkHost{fakeHost: baseHost}
	ex := New(h)
	baseHost.ex = ex

	pendingPaths := map[string]bool{
		`F:\Game\g0\docs\a.py`: true,
	}
	existingPaths := map[string]bool{
		`F:\Game\g0\src\util.py`: true,
	}
	h.existsFn = func(serverID, path string) (bool, bool) {
		if serverID != "win-magic" {
			t.Fatalf("CachedPathForServer serverID = %q, want win-magic", serverID)
		}
		if pendingPaths[path] {
			return false, true
		}
		return existingPaths[path], false
	}

	fp := newFilePreviewPane()
	fp.serverID, fp.projectRoot, fp.path = "win-magic", `F:\Game\g0`, `F:\Game\g0\docs\guide.md`
	opts := &markdown.Options{}
	(&preview{pen: pen{ex: ex}, fp: fp, id: "prev-1", host: "prev-1"}).
		markdownLinks(opts, mdSetting{root: fp.projectRoot, remote: true}, `F:\Game\g0\docs`)

	if u, ok := opts.CodeLink("a.py"); ok || u != "" {
		t.Fatalf("pending CodeLink(a.py) = (%q, %v), want (\"\", false)", u, ok)
	}
	if _, cached := fp.mdView.codeLinks["a.py"]; cached {
		t.Fatalf("expected pending stat result not to be cached in codeLinks")
	}

	delete(pendingPaths, `F:\Game\g0\docs\a.py`)
	existingPaths[`F:\Game\g0\docs\a.py`] = true
	if u, ok := opts.CodeLink("a.py"); !ok || u != "file:///F:/Game/g0/docs/a.py" {
		t.Fatalf("resolved CodeLink(a.py) = (%q, %v), want (file:///F:/Game/g0/docs/a.py, true)", u, ok)
	}
	if entry, cached := fp.mdView.codeLinks["a.py"]; !cached || !entry.ok {
		t.Fatalf("expected resolved CodeLink(a.py) cached, got %+v (cached=%v)", entry, cached)
	}

	if u, ok := opts.CodeLink(`src\util.py`); !ok || u != "file:///F:/Game/g0/src/util.py" {
		t.Fatalf("fallback CodeLink(src\\util.py) = (%q, %v), want (file:///F:/Game/g0/src/util.py, true)", u, ok)
	}

	// A link opens by a press in a window.
	ui.NewTester(func() { ui.Current().Do(func() { opts.OnLink(`src\util.py#L12`) }) }, 10, 10).Close()
	if len(h.shownTargets) != 1 {
		t.Fatalf("shownTargets len = %d, want 1", len(h.shownTargets))
	}
	got := h.shownTargets[0]
	if got.Path != `F:\Game\g0\src\util.py` || got.Line != 12 || got.ServerID != "win-magic" {
		t.Fatalf("shown target = %+v", got)
	}
}
