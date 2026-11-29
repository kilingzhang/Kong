package main

import (
	"bytes"
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/client/previewfs"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func contextTestWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

type previewTestHost struct {
	client *kongrpc.Client
	status kongproto.ServerStatus
	socket string
}

func startPreviewTestHost(t *testing.T) previewTestHost {
	t.Helper()
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := daemonctl.ProbeStatus(ctx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	client, boot, err := kongrpc.Connect(context.Background(), kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "test-preview-host",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect host: %v", err)
	}
	t.Cleanup(func() { client.Close(context.Background()) })
	return previewTestHost{client: client, status: boot.ServerStatus, socket: cfg.SocketPath}
}

func TestSkillPreviewRemoteNodeFSRoundTrip(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	host := startPreviewTestHost(t)
	ctx := context.Background()

	skill := filepath.Join(t.TempDir(), "denotes-design-judgment")
	contextTestWrite(t, filepath.Join(skill, "SKILL.md"),
		"---\nname: denotes\ndescription: Design judgement\n---\n\nRead references/criteria-and-examples.md.\n")
	contextTestWrite(t, filepath.Join(skill, "references", "criteria-and-examples.md"), "# Criteria and examples\n")

	pfs := previewfs.NodeFS{Ctx: ctx, Client: host.client}
	entries, err := pfs.ReadDir(skill)
	if err != nil {
		t.Fatalf("remote read dir: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("remote entries = %+v", entries)
	}
	info, err := pfs.Stat(filepath.Join(skill, "references", "criteria-and-examples.md"))
	if err != nil || !info.Exists || info.IsDir {
		t.Fatalf("remote stat = %+v err=%v", info, err)
	}
}

func TestFilePreviewRemoteSkillCardHeadless(t *testing.T) {
	host := startPreviewTestHost(t)
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newWideTester(t, a)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{Running: true, HostID: "local-preview-host"}
	rec := kongproto.HostRecord{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-preview-host"
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{rec}
	a.gw.Nodes["gpu-box"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        rec,
		Client:        host.client,
		Connected:     true,
		TransportKind: "ssh",
		Status:        remoteStatus,
	}}
	a.gw.Mu.Unlock()
	if !a.gwMgr().UsesGatewayFS("gpu-box") || a.gwMgr().CanOpenInLocalHostShell("gpu-box") {
		t.Fatal("gpu-box should route through the gateway filesystem")
	}

	skillDir := filepath.Join(proj.RootPath, "remote-skills", "denotes-design-judgment")
	contextTestWrite(t, filepath.Join(skillDir, "SKILL.md"),
		"---\nname: denotes-design-judgment\n"+
			"description: Turn a page's goal into concrete UI decisions.\n---\n\n"+
			"# Denotes\n\nRead references/criteria-and-examples.md before judging.\n")
	contextTestWrite(t, filepath.Join(skillDir, "references", "criteria-and-examples.md"),
		"# Criteria and examples\n\n- Compare the entry motion.\n")
	skillPath := filepath.Join(skillDir, "SKILL.md")

	a.explorer().OpenFilePreviewFromBlock(chatID, proj.RootPath, kit.FilePreviewTarget{Path: skillPath, ServerID: "gpu-box"})
	tt.Frame()
	blk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.KindName != "markdown" {
		t.Fatalf("remote skill preview = ok=%v snap=%+v", ok, snap)
	}
	if !tt.HasText("references/criteria-and-examples.md") {
		t.Fatalf("remote skill resource row missing: %v", tt.Texts())
	}
	if tt.HasText(a.msg().FilePreviewSkillMissingRefs(1)) {
		t.Fatalf("false missing-ref warning rendered: %v", tt.Texts())
	}

	if err := tt.Click("denotes-design-judgment"); err != nil {
		t.Fatalf("breadcrumb click: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	explorerBlk := findTiledBlockByKind(a.wsCtrl().EnsureLayout(), a.wsCtrl().EnsureLayout().ActiveWindow(), blockKindExplorer)
	if explorerBlk == nil {
		t.Fatal("remote breadcrumb did not open the Explorer")
	}
	if got := a.explorer().ExplorerRoot(explorerBlk.ID); got != skillDir {
		t.Fatalf("explorer root = %q, want %q", got, skillDir)
	}
	if got := a.explorer().ExplorerServerID(explorerBlk.ID); got != "gpu-box" {
		t.Fatalf("explorer server = %q, want gpu-box", got)
	}
	if !tt.HasText("references") || !tt.HasText("SKILL.md") {
		t.Fatalf("remote explorer entries missing from rendered UI: %v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "skill-card-remote-host.png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
