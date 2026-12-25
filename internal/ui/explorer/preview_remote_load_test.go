package explorer

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/client/previewfs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

// remoteLoadHost serves files from memory as a remote Kong Server would.
type remoteLoadHost struct {
	*fakeHost
	mu        sync.Mutex
	files     map[string]string
	small     map[string]string // the smaller version of a picture
	gitStatus map[string]string // repo-relative path → porcelain status
	away      map[string]bool   // computers that cannot be reached
	older     bool              // a Kong that knows neither versions nor parts
	asked     []string          // "fs.stat /repo/a.go", "read /repo/a.go", "rest /repo/a.go"
	sent      int               // bytes of files
	onStat    func(path string)
	onRead    func(path string)
	onRest    func(path string) // before the part of a file behind its beginning
	onGitInfo func(path string)
	onWrite   func(path string)
	onShow    func()
	pfs       previewfs.FS // overrides the in-memory files for detail scans
	dir       string       // where copies on this device's disk go
	fsCalls   atomic.Int32
}

func newRemoteLoadHost() *remoteLoadHost {
	return &remoteLoadHost{
		fakeHost: newFakeHost(), files: map[string]string{}, small: map[string]string{},
		gitStatus: map[string]string{}, away: map[string]bool{},
	}
}

func (h *remoteLoadHost) UsesGatewayFS(string) bool           { return true }
func (h *remoteLoadHost) HasControlBackendFor(string) bool    { return true }
func (h *remoteLoadHost) CanOpenInLocalHostShell(string) bool { return false }

func (h *remoteLoadHost) InvalidateAllWindows() {
	h.fakeHost.InvalidateAllWindows()
	if h.onShow != nil {
		h.onShow()
	}
}

// ask notes a question, and answers it for a computer that cannot be reached.
func (h *remoteLoadHost) ask(server, what, path string, hook func(string)) (text string, ok bool, err error) {
	h.mu.Lock()
	h.asked = append(h.asked, what+" "+path)
	h.mu.Unlock()
	if hook != nil {
		hook(path)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.away[server] {
		return "", false, kongproto.NewAPIError(kongproto.ErrCodeLinkLost, 502, "no road to "+server)
	}
	text, ok = h.files[path]
	return text, ok, nil
}

// leave has host-a go away, or come back.
func (h *remoteLoadHost) leave(gone bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.away["host-a"] = gone
}

// bytesSent returns how much of files was sent since the last call.
func (h *remoteLoadHost) bytesSent() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	sent := h.sent
	h.sent = 0
	return sent
}

func (h *remoteLoadHost) file(path string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.files[path]
}

func (h *remoteLoadHost) remove(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.files, path)
}

// put changes a file.
func (h *remoteLoadHost) put(path, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[path] = text
}

// questions returns what was asked since the last call, in the order of the
// alphabet: a pane asks for several things at once.
func (h *remoteLoadHost) questions() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	asked := h.asked
	h.asked = nil
	slices.Sort(asked)
	return strings.Join(asked, ", ")
}

func fakeTag(text string) string {
	sum := fnv.New32a()
	_, _ = io.WriteString(sum, text)
	return fmt.Sprintf(`"%x-%x"`, len(text), sum.Sum32())
}

// fakeModTime is another one for each text.
func fakeModTime(text string) string {
	sum := fnv.New32a()
	_, _ = io.WriteString(sum, text)
	return time.Unix(1_800_000_000+int64(sum.Sum32()%1_000_000), 0).UTC().Format(time.RFC3339)
}

func (h *remoteLoadHost) CallServerNode(_ context.Context, server string, method string, in, out any) error {
	switch method {
	case "fs.stat":
		p := in.(kongrpc.FSStatInput).Path
		text, ok, err := h.ask(server, method, p, h.onStat)
		if err != nil {
			return err
		}
		st := out.(*kongrpc.FSStatOutput)
		*st = kongrpc.FSStatOutput{Path: p, Exists: ok}
		if ok {
			st.Size, st.Kind, st.ModTime = int64(len(text)), "text", fakeModTime(text)
		}
	case "fs.git_info":
		_, _, err := h.ask(server, method, in.(kongrpc.FSGitInfoInput).Path, h.onGitInfo)
		if err != nil {
			return err
		}
		*out.(*kongrpc.FSGitInfoOutput) = kongrpc.FSGitInfoOutput{IsRepo: true, Root: "/repo", Files: h.gitStatus}
	case "fs.write":
		req := in.(kongrpc.FSWriteInput)
		if _, _, err := h.ask(server, method, req.Path, h.onWrite); err != nil {
			return err
		}
		h.put(req.Path, req.Content)
		*out.(*kongrpc.FSWriteOutput) = kongrpc.FSWriteOutput{
			Path: req.Path, Size: int64(len(req.Content)), ModTime: fakeModTime(req.Content), Tag: fakeTag(req.Content),
		}
	case "fs.list":
		dir := in.(kongrpc.FSListInput).Path
		if _, _, err := h.ask(server, method, dir, nil); err != nil {
			return err
		}
		list := out.(*kongrpc.FSListOutput)
		list.Path = dir
		for p := range h.files {
			if name, ok := strings.CutPrefix(p, dir+"/"); ok && !strings.Contains(name, "/") {
				list.Entries = append(list.Entries, kongrpc.FSEntry{Name: name, Path: p})
			}
		}
	default:
		h.fsCalls.Add(1)
	}
	return nil
}

func (h *remoteLoadHost) PreviewNodeCaller(sid string) previewfs.CallFunc {
	return func(ctx context.Context, method string, in, out any) error {
		return h.CallServerNode(ctx, sid, method, in, out)
	}
}

func (h *remoteLoadHost) PreviewNodeFS(context.Context, string) previewfs.FS {
	if h.pfs != nil {
		return h.pfs
	}
	return countingPreviewFS{h}
}

func (h *remoteLoadHost) ReadNodeFile(_ context.Context, server string, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	what, hook := "read", h.onRead
	if ask.From > 0 {
		what, hook = "rest", h.onRest
	}
	text, ok, err := h.ask(server, what, ask.Path, hook)
	switch {
	case err != nil:
		return kongrpc.FileSent{}, err
	case !ok:
		return kongrpc.FileSent{}, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "file does not exist")
	case h.older && ask.From > 0:
		return kongrpc.FileSent{Size: -1}, errors.New("an older Kong sends no parts")
	}
	sent := kongrpc.FileSent{Tag: fakeTag(text), Size: int64(len(text))}
	if h.older {
		sent = kongrpc.FileSent{Size: -1}
	} else {
		if ask.Known == sent.Tag {
			sent.Unchanged = true
			return sent, nil
		}
		text = text[min(int(ask.From), len(text)):]
		if ask.First > 0 {
			text = text[:min(int(ask.First), len(text))]
		}
	}
	n, err := io.WriteString(dst, text)
	sent.Written = int64(n)
	h.mu.Lock()
	h.sent += n
	h.mu.Unlock()
	return sent, err
}

func (h *remoteLoadHost) ReadNodeImage(_ context.Context, server string, ask kongrpc.ImageAsk, dst io.Writer) (meta kongrpc.ImagePreviewMeta, unsupported bool, err error) {
	text, ok, err := h.ask(server, "picture", ask.Path, nil)
	switch {
	case err != nil:
		return meta, false, err
	case !ok:
		return meta, false, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "file does not exist")
	case h.older:
		return meta, true, nil
	}
	meta.Tag = "W/" + fakeTag(text)
	if ask.Known == meta.Tag {
		meta.Unchanged = true
		return meta, false, nil
	}
	h.mu.Lock()
	small := h.small[ask.Path]
	h.mu.Unlock()
	if small == "too large" {
		return meta, false, kongproto.NewAPIError(kongproto.ErrCodeTooLarge, 413, "image cannot be made smaller")
	} else if small != "" {
		whole, _, err := image.DecodeConfig(strings.NewReader(text))
		if err != nil {
			return meta, false, err
		}
		meta.IsPreview, meta.OrigWidth, meta.OrigHeight = true, whole.Width, whole.Height
		text = small
	}
	_, err = io.WriteString(dst, text)
	return meta, false, err
}

func (h *remoteLoadHost) FetchNodeMediaToCache(_ context.Context, file pathfmt.MediaFile) (string, error) {
	text, ok, err := h.ask(file.ServerID, "copy", file.Path, nil)
	if err != nil || !ok {
		return "", errors.Join(err, errors.New("not copied"))
	}
	local := filepath.Join(h.dir, filepath.Base(file.Path))
	return local, os.WriteFile(local, []byte(text), 0o600)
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

// showResult shows a file as if a computer had just answered with it.
func (fp *filePreviewPane) showResult(ex *Controller, res fileLoadResult) {
	fp.show(ex, &fileCopy{fileLoadResult: res})
}

// readRemote reads a file of host-a for a pane that shows nothing yet.
func readRemote(ex *Controller, path string) fileLoadResult {
	read := &fileRead{ex: ex, path: path, progress: &fileProgress{}}
	return read.load(context.Background(), "host-a", filePreviewElsewhere{})
}

func TestRemotePreviewAsksForStatAndTextAtOnce(t *testing.T) {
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
	res := readRemote(New(h), "/repo/main.go")
	if res.kind != fileKindCode || res.text != "package main\n" || res.serverID != "host-a" {
		t.Fatalf("kind=%v text=%q of %q", res.kind, res.text, res.serverID)
	}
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

	// Another version of the same file keeps its Git badge until fresh details
	// land.
	h.put("/repo/a.go", "package aa\n")
	h.onGitInfo = func(string) {
		if fp.textContent != "package aa\n" || fp.git.Status != "M" {
			t.Errorf("before the details arrived: text=%q git=%+v", fp.textContent, fp.git)
		}
	}
	fp.refresh(ex)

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
	res := readRemote(ex, "/repo/AGENTS.md")
	if !res.detailsPending {
		t.Fatal("reading the content should leave the instruction stack for later")
	}
	h.fsCalls.Store(0)
	d := ex.loadFilePreviewDetails(context.Background(), "/repo/AGENTS.md", res)
	if d.agentContext == nil || len(d.agentContext.Files) != 2 {
		t.Fatalf("agent context = %+v", d.agentContext)
	}
	// One stat to resolve @docs/style.md and one read of it; the root is not fetched again.
	if got := h.fsCalls.Load(); got != 2 {
		t.Fatalf("details sent %d file requests, want 2", got)
	}
}
