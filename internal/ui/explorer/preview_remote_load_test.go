package explorer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// remoteLoadHost serves files from memory as a remote Kong Server would.
type remoteLoadHost struct {
	*fakeHost
	files     map[string]string
	gitStatus map[string]string // repo-relative path → porcelain status
	onStat    func(path string)
	onRead    func(path string)
	onGitInfo func(path string)
	pfs       previewfs.FS // overrides the in-memory files for detail scans
	fsCalls   atomic.Int32
}

func newRemoteLoadHost() *remoteLoadHost {
	return &remoteLoadHost{fakeHost: newFakeHost(), files: map[string]string{}, gitStatus: map[string]string{}}
}

func (h *remoteLoadHost) UsesGatewayFS(string) bool           { return true }
func (h *remoteLoadHost) HasControlBackendFor(string) bool    { return true }
func (h *remoteLoadHost) CanOpenInLocalHostShell(string) bool { return false }

func (h *remoteLoadHost) CallServerNode(_ context.Context, _ string, method string, in, out any) (uint64, error) {
	switch method {
	case "fs.stat":
		p := in.(kongrpc.FSStatInput).Path
		if h.onStat != nil {
			h.onStat(p)
		}
		text, ok := h.files[p]
		st := out.(*kongrpc.FSStatOutput)
		*st = kongrpc.FSStatOutput{Path: p, Exists: ok, Size: int64(len(text)), Kind: "text", ModTime: "2026-12-07T10:00:00Z"}
	case "fs.git_info":
		p := in.(kongrpc.FSGitInfoInput).Path
		if h.onGitInfo != nil {
			h.onGitInfo(p)
		}
		*out.(*kongrpc.FSGitInfoOutput) = kongrpc.FSGitInfoOutput{IsRepo: true, Root: "/repo", Files: h.gitStatus}
	default:
		h.fsCalls.Add(1)
	}
	return 1, nil
}

func (h *remoteLoadHost) PreviewNodeCaller(sid string) previewfs.CallFunc {
	return func(ctx context.Context, method string, in, out any) error {
		_, err := h.CallServerNode(ctx, sid, method, in, out)
		return err
	}
}

func (h *remoteLoadHost) PreviewNodeFS(context.Context, string) previewfs.FS {
	if h.pfs != nil {
		return h.pfs
	}
	return countingPreviewFS{h}
}

func (h *remoteLoadHost) ReadNodeFileBytes(_ context.Context, _ string, p string, maxBytes int64) ([]byte, int64, bool, error) {
	if h.onRead != nil {
		h.onRead(p)
	}
	text, ok := h.files[p]
	if !ok {
		return nil, 0, false, errors.New("file does not exist")
	}
	raw := []byte(text)
	truncated := int64(len(raw)) > maxBytes
	if truncated {
		raw = raw[:maxBytes]
	}
	return raw, int64(len(text)), truncated, nil
}

// countingPreviewFS counts every request a details scan sends to the host.
type countingPreviewFS struct{ h *remoteLoadHost }

func (f countingPreviewFS) Stat(p string) (previewfs.Info, error) {
	f.h.fsCalls.Add(1)
	text, ok := f.h.files[p]
	return previewfs.Info{Exists: ok, Size: int64(len(text))}, nil
}
func (f countingPreviewFS) ReadDir(string) ([]previewfs.Entry, error) {
	f.h.fsCalls.Add(1)
	return nil, nil
}
func (f countingPreviewFS) ReadFile(p string, _ int64) ([]byte, error) {
	f.h.fsCalls.Add(1)
	text, ok := f.h.files[p]
	if !ok {
		return nil, errors.New("file does not exist")
	}
	return []byte(text), nil
}

func TestRemotePreviewReadsTextWhileStatIsInFlight(t *testing.T) {
	h := newRemoteLoadHost()
	h.files["/repo/main.go"] = "package main\n"
	readStarted := make(chan struct{}, 1)
	h.onRead = func(string) { readStarted <- struct{}{} }
	h.onStat = func(string) {
		select {
		case <-readStarted:
		case <-time.After(2 * time.Second):
			t.Error("fs.stat finished before the text read started; they should overlap")
		}
	}
	ex := New(h)
	res := ex.loadFilePreviewContentRemote(context.Background(), "host-a", "/repo/main.go", 0)
	if res.kind != fileKindCode || res.text != "package main\n" {
		t.Fatalf("kind=%v text=%q", res.kind, res.text)
	}
}

func TestRemotePreviewDoesNotReadMediaBeforeStat(t *testing.T) {
	h := newRemoteLoadHost()
	h.files["/repo/logo.png"] = "not really a png"
	statDone := false
	h.onStat = func(string) { statDone = true }
	h.onRead = func(p string) {
		if !statDone {
			t.Errorf("read %s before fs.stat answered", p)
		}
	}
	New(h).loadFilePreviewContentRemote(context.Background(), "host-a", "/repo/logo.png", 0)
}

func TestRemotePreviewShowsContentBeforeGitStatus(t *testing.T) {
	h := newRemoteLoadHost()
	h.files["/repo/a.go"] = "package a\n"
	h.files["/repo/b.go"] = "package b\n"
	h.gitStatus["a.go"] = "M"
	ex := New(h)
	filePreviewGitCache = previewfs.NewGitCache()
	fp := ex.ensureFilePreviewPane("fp-1")

	fp.openTarget(ex, kit.FilePreviewTarget{Path: "/repo/a.go", ServerID: "host-a"}, "/repo")
	if fp.textContent != "package a\n" || fp.git.Status != "M" {
		t.Fatalf("after first open: text=%q git=%+v", fp.textContent, fp.git)
	}

	// A reload of the same file keeps its Git badge until fresh details land.
	fp.applyLoadResult(ex, ex.loadFilePreviewContentRemote(context.Background(), "host-a", "/repo/a.go", 0))
	if fp.git.Status != "M" {
		t.Fatalf("same-file reload dropped Git status before details arrived: %+v", fp.git)
	}

	// Opening another file shows its text first and never shows a.go's badge.
	var gitAsked bool
	h.onGitInfo = func(p string) {
		if p != "/repo/b.go" {
			return
		}
		gitAsked = true
		if fp.textContent != "package b\n" {
			t.Errorf("Git status requested before b.go's text was on screen (text=%q)", fp.textContent)
		}
		if fp.git.Status != "" {
			t.Errorf("b.go showed a.go's Git status %q while loading", fp.git.Status)
		}
	}
	fp.openTarget(ex, kit.FilePreviewTarget{Path: "/repo/b.go", ServerID: "host-a"}, "/repo")
	if !gitAsked {
		t.Fatal("Git status for b.go was never requested")
	}
	if fp.git.RelPath != "b.go" || fp.git.Status != "" || !fp.git.Tracked {
		t.Fatalf("b.go git = %+v", fp.git)
	}
}

func TestRemoteAgentContextReusesLoadedRootText(t *testing.T) {
	h := newRemoteLoadHost()
	h.files["/repo/AGENTS.md"] = "# Rules\n\nSee @docs/style.md\n"
	h.files["/repo/docs/style.md"] = "## Style\n\nShort lines.\n"
	ex := New(h)
	res := ex.loadFilePreviewContentRemote(context.Background(), "host-a", "/repo/AGENTS.md", 0)
	if !res.detailsPending || res.agentContext != nil {
		t.Fatalf("content pass should leave the instruction stack for later: pending=%v ctx=%v", res.detailsPending, res.agentContext)
	}
	h.fsCalls.Store(0)
	d := ex.loadFilePreviewDetailsRemote(context.Background(), "host-a", "/repo/AGENTS.md", res)
	if d.agentContext == nil || len(d.agentContext.Files) != 2 {
		t.Fatalf("agent context = %+v", d.agentContext)
	}
	// One stat to resolve @docs/style.md and one read of it; the root is not fetched again.
	if got := h.fsCalls.Load(); got != 2 {
		t.Fatalf("details sent %d file requests, want 2", got)
	}
}
