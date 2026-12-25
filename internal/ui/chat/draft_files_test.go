package chat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// draftFilesGateway notes the files that travel ahead, by computer.
type draftFilesGateway struct {
	gateway.Client
	sent chan string
}

func (*draftFilesGateway) Connected() bool { return true }
func (*draftFilesGateway) HostID() string  { return "entry" }
func (*draftFilesGateway) CallNode(context.Context, string, string, any, any) error {
	return errors.New("not in this test")
}
func (g *draftFilesGateway) SendUpload(_ context.Context, up *kongrpc.FileUpload, finish bool) (string, error) {
	if finish {
		return "", errors.New("no message was sent")
	}
	g.sent <- up.Node + ": " + up.Name
	return "", nil
}
func (*draftFilesGateway) DropUpload(context.Context, *kongrpc.FileUpload) error { return nil }

func TestDraftFilesTravelToTheComputerOfTheChat(t *testing.T) {
	photo := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(photo, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	newPane := func(t *testing.T) (*Controller, *draftFilesGateway, *kit.UIBlock, *PaneView) {
		p, rt, backend := prefs.Default(), gateway.NewRuntime(), &draftFilesGateway{sent: make(chan string, 8)}
		rt.Client = backend
		mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: fakeGatewayHost{}})
		host := newFakeChatHost()
		host.runtimeReady = true
		a := New(host, mgr, &rt, &p)
		a.State.StateDir = t.TempDir()
		blk := &kit.UIBlock{ID: "block", Kind: kit.BlockKindAgentChat}
		host.layout.Blocks[blk.ID] = blk
		t.Cleanup(func() {
			if timer := a.State.ComposerDrafts.Timer; timer != nil {
				timer.Stop()
			}
		})
		return a, backend, blk, a.State.EnsurePaneView(blk.ID)
	}
	expect := func(t *testing.T, backend *draftFilesGateway, want string) {
		t.Helper()
		select {
		case got := <-backend.sent:
			if got != want {
				t.Fatalf("%q travels, want %q", got, want)
			}
		case <-time.After(time.Second):
			if want != "" {
				t.Fatalf("nothing travels, want %q", want)
			}
		}
	}
	for name, c := range map[string]struct {
		pane func(*kit.UIBlock, *PaneView)
		want string
	}{
		"chat on another computer":    {func(blk *kit.UIBlock, _ *PaneView) { blk.SessionID = "@box/s1" }, "box: photo.png"},
		"chat on this computer":       {func(blk *kit.UIBlock, _ *PaneView) { blk.SessionID = "s1" }, ""},
		"new chat of a project there": {func(_ *kit.UIBlock, pv *PaneView) { pv.TargetProjectID = "@box/p1" }, "box: photo.png"},
		"new chat with an agent elsewhere": {func(_ *kit.UIBlock, pv *PaneView) {
			pv.TargetProjectID, pv.DevicePlacement.TargetServerID = "p1", "other"
		}, "other: photo.png"},
		"new chat left to Kong": {func(_ *kit.UIBlock, pv *PaneView) {
			pv.TargetProjectID, pv.DevicePlacement.Requirements = "@box/p1", &kongproto.DeviceRequirements{}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, backend, blk, pv := newPane(t)
			c.pane(blk, pv)
			a.AgentAttachFiles(blk.ID, photo)
			for range 3 { // drawings of the message box
				a.SyncComposerDraftForPane(blk, pv)
			}
			expect(t, backend, c.want)
			if len(backend.sent) > 0 {
				t.Fatal("the file travels more than once")
			}
		})
	}
	t.Run("another computer is picked", func(t *testing.T) {
		t.Parallel()
		a, backend, blk, pv := newPane(t)
		pv.TargetProjectID = "@box/p1"
		a.AgentAttachFiles(blk.ID, photo)
		a.SyncComposerDraftForPane(blk, pv)
		expect(t, backend, "box: photo.png")
		pv.DevicePlacement.TargetServerID = "other"
		a.SyncComposerDraftForPane(blk, pv)
		expect(t, backend, "other: photo.png")
	})
}
