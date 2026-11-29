package main

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/kongproto"
)

// TestFilePreviewRemoteSkillCardHeadless guards the visible symptom: a
// SKILL.md opened from a host other than this Mac used to keep the remote
// body but validate its references against the local disk, so the card
// warned about a file the host clearly had.
func TestFilePreviewRemoteSkillCardHeadless(t *testing.T) {
	host := startPreviewTestHost(t)
	_, a, proj, s1, _, _, _, _, _ := setupFilePreviewAgentApp(t, "en")
	tt := newWideTester(t, a)
	a.bindActivePaneToSession(s1.ID)
	tt.Frame()
	chatID := a.ensureLayout().activeWindow().FocusedBlockID

	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, HostID: "local-preview-host"}
	rec := kongproto.HostRecord{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"unix://" + host.socket}}
	remoteStatus := host.status
	remoteStatus.HostID = "remote-preview-host"
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes["gpu-box"] = &meshNodeState{serverConnState: serverConnState{
		record:        rec,
		client:        host.client,
		connected:     true,
		transportKind: "ssh",
		status:        remoteStatus,
	}}
	a.gw.mu.Unlock()
	if !a.usesGatewayFS("gpu-box") || a.canOpenInLocalHostShell("gpu-box") {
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

	a.openFilePreviewFromBlock(chatID, proj.RootPath, filePreviewTarget{Path: skillPath})
	tt.Frame()
	blk := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindFilePreview)
	if blk == nil {
		t.Fatal("missing preview block")
	}
	fp := a.paneMaps.filePreviews[blk.ID]
	if fp == nil {
		t.Fatal("missing preview state")
	}
	blk.ServerID = "gpu-box"
	fp.serverID = "gpu-box"
	fp.reloadDiskData(a)
	tt.Frame()

	if fp.kind != fileKindMarkdown || fp.frontMatter == nil || !fp.frontMatter.IsSkill {
		t.Fatalf("remote skill preview = kind %d, front matter %+v", fp.kind, fp.frontMatter)
	}
	if len(fp.frontMatter.MissingRefs) != 0 {
		t.Fatalf("remote skill missing refs = %v, want none", fp.frontMatter.MissingRefs)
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
	explorer := findTiledBlockByKind(a.ensureLayout(), a.ensureLayout().activeWindow(), blockKindExplorer)
	if explorer == nil {
		t.Fatal("remote breadcrumb did not open the Explorer")
	}
	if got := a.explorerRoot(explorer); got != skillDir {
		t.Fatalf("explorer root = %q, want %q", got, skillDir)
	}
	if got := a.explorerServerID(explorer); got != "gpu-box" {
		t.Fatalf("explorer server = %q, want gpu-box", got)
	}
	ep := a.ensureExplorerPane(explorer.ID)
	data := ep.dirs[skillDir]
	if data == nil || data.Err != "" {
		t.Fatalf("remote explorer dir data = %+v", data)
	}
	names := map[string]bool{}
	for _, entry := range data.Entries {
		names[entry.Name] = true
	}
	if !names["references"] || !names["SKILL.md"] {
		t.Fatalf("remote explorer entries = %+v", data.Entries)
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
