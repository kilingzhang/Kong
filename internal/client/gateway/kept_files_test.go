package gateway

import (
	"io"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
)

type keptHost struct {
	fileHost
	drawn atomic.Int32
}

func (h *keptHost) PostHubUIUpdate(fn func()) { fn() }
func (h *keptHost) InvalidateSettingsViews()  { h.drawn.Add(1) }

// The settings show what is kept, and a smaller choice deletes at once.
func TestKeptFilesFollowTheSettings(t *testing.T) {
	const size = 9_000
	rt := NewRuntime()
	rt.Client = &fileServer{content: numbers(size), tag: "v1"}
	host := &keptHost{fileHost: fileHost{dir: t.TempDir()}}
	chosen := prefs.Default()
	mgr := NewManager(ManagerConfig{RT: &rt, Host: host, Prefs: &chosen})
	if mgr.kept.keep != keptLimits(prefs.DefaultKeepGB) {
		t.Fatalf("a new device keeps %+v", mgr.kept.keep)
	}
	for _, path := range []string{"/a.mp4", "/b.mp4"} {
		if _, err := mgr.ReadNodeFile(t.Context(), "far", kongrpc.FileAsk{Path: path}, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	mgr.keptFiles().Flush()

	inUse := func(want int64) {
		t.Helper()
		var got int64
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			var known bool
			if got, known = mgr.KeptFilesUse(); known && got == want {
				return
			}
		}
		t.Fatalf("the settings say %d bytes, want %d", got, want)
	}
	inUse(2 * size)
	if host.drawn.Load() == 0 {
		t.Fatal("the settings were not drawn again")
	}
	mgr.LimitKeptFiles(0) // no room at all
	inUse(0)
	mgr.LimitKeptFiles(10)
	if _, err := mgr.ReadNodeFile(t.Context(), "far", kongrpc.FileAsk{Path: "/a.mp4"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	mgr.keptFiles().Flush()
	here := func() bool { return len(mgr.keptFiles().Held(mgr.fileKey("far", "/a.mp4"))) > 0 }
	if !here() {
		t.Fatal("nothing is kept after there is room again")
	}
	mgr.ClearKeptFiles()
	for end := time.Now().Add(5 * time.Second); here(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the file is still here")
		}
	}
	inUse(0)
}
