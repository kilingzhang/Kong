package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/client/previewfs"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// mappedPreviewFS stands in for a remote host's filesystem by serving a real
// tree under a path prefix that does not exist on this Mac, the way a remote
// session's paths do not exist in the local preview process.
type mappedPreviewFS struct {
	virtualRoot string
	realRoot    string
}

func (m mappedPreviewFS) translate(path string) (string, bool) {
	if path == m.virtualRoot {
		return m.realRoot, true
	}
	if strings.HasPrefix(path, m.virtualRoot+"/") {
		return filepath.Join(m.realRoot, filepath.FromSlash(strings.TrimPrefix(path, m.virtualRoot+"/"))), true
	}
	return "", false
}

func (m mappedPreviewFS) Stat(path string) (previewfs.Info, error) {
	p, ok := m.translate(path)
	if !ok {
		return previewfs.Info{}, nil
	}
	info, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return previewfs.Info{}, nil
		}
		return previewfs.Info{}, err
	}
	return previewfs.Info{Exists: true, IsDir: info.IsDir(), Size: info.Size()}, nil
}

func (m mappedPreviewFS) ReadDir(dir string) ([]previewfs.Entry, error) {
	p, ok := m.translate(dir)
	if !ok {
		return nil, os.ErrNotExist
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	out := make([]previewfs.Entry, 0, len(entries))
	for _, entry := range entries {
		info, iErr := entry.Info()
		if iErr != nil {
			continue
		}
		out = append(out, previewfs.Entry{
			Name:      entry.Name(),
			IsDir:     entry.IsDir(),
			IsSymlink: entry.Type()&os.ModeSymlink != 0,
			Size:      info.Size(),
		})
	}
	return out, nil
}

func (m mappedPreviewFS) ReadFile(path string, maxBytes int64) ([]byte, error) {
	p, ok := m.translate(path)
	if !ok {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// TestSkillPreviewScansThePreviewFileSystem guards the regression where a
// SKILL.md opened from a remote session was parsed against this Mac's disk,
// so every referenced file was reported missing even though the host had it.
func TestSkillPreviewScansThePreviewFileSystem(t *testing.T) {
	root := t.TempDir()
	skill := filepath.Join(root, "demo")
	contextTestWrite(t, filepath.Join(skill, "SKILL.md"),
		"---\nname: demo\ndescription: Demo skill\n---\n\n"+
			"Read references/criteria-and-examples.md, references/linked.md and references/nope.md.\n")
	contextTestWrite(t, filepath.Join(skill, "references", "criteria-and-examples.md"), "# Criteria\n\n- Compare motion.\n")
	contextTestWrite(t, filepath.Join(skill, "agents", "notes.md"), "# Notes\n")
	if err := os.Symlink(filepath.Join(skill, "agents", "notes.md"), filepath.Join(skill, "references", "linked.md")); err != nil {
		t.Fatal(err)
	}

	const virtualRoot = "/kong-virtual-remote/skills"
	skillPath := virtualRoot + "/demo/SKILL.md"
	text := mustRead(t, filepath.Join(skill, "SKILL.md"))
	if _, err := os.Stat(skillPath); err == nil {
		t.Fatalf("virtual path unexpectedly exists locally: %s", skillPath)
	}

	res := classifyLoadedTextBytesFS(
		mappedPreviewFS{virtualRoot: virtualRoot, realRoot: root},
		skillPath, int64(len(text)), time.Now(), []byte(text), false,
	)
	if res.kind != fileKindMarkdown {
		t.Fatalf("kind = %v, want markdown", res.kind)
	}
	fm := res.frontMatter
	if fm == nil || !fm.IsSkill {
		t.Fatalf("front matter = %+v", fm)
	}
	if len(fm.MissingRefs) != 1 || fm.MissingRefs[0] != "references/nope.md" {
		t.Fatalf("missing refs = %v, want only references/nope.md", fm.MissingRefs)
	}
	if len(fm.Resources) != 2 {
		t.Fatalf("resources = %+v, want the guide and the agents note", fm.Resources)
	}
	referenced := map[string]bool{}
	for _, res := range fm.Resources {
		referenced[res.RelPath] = res.Referenced
	}
	if !referenced["references/criteria-and-examples.md"] {
		t.Fatalf("referenced guide not marked: %+v", fm.Resources)
	}
	if fm.FolderTokens == 0 {
		t.Fatal("folder tokens not estimated")
	}
}

// previewTestHost is a kongd server with its own state directory, so its
// random host identity differs from the app's local one and previews route
// through it the way a remote host is served.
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

// TestSkillPreviewRemoteHostScanRoundTrip runs the preview scan against a
// real kongd connection, so the remote filesystem adapter is covered end to
// end instead of only through the in-memory mapping above.
func TestSkillPreviewRemoteHostScanRoundTrip(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	host := startPreviewTestHost(t)
	ctx := context.Background()
	client := host.client

	skill := filepath.Join(t.TempDir(), "denotes-design-judgment")
	contextTestWrite(t, filepath.Join(skill, "SKILL.md"),
		"---\nname: denotes\ndescription: Design judgement\n---\n\nRead references/criteria-and-examples.md.\n")
	contextTestWrite(t, filepath.Join(skill, "references", "criteria-and-examples.md"), "# Criteria and examples\n")
	skillPath := filepath.Join(skill, "SKILL.md")
	text := mustRead(t, skillPath)

	pfs := previewfs.NodeFS{Ctx: ctx, Client: client}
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

	res := classifyLoadedTextBytesFS(pfs, skillPath, int64(len(text)), time.Now(), []byte(text), false)
	fm := res.frontMatter
	if fm == nil || !fm.IsSkill {
		t.Fatalf("front matter = %+v", fm)
	}
	if len(fm.MissingRefs) != 0 {
		t.Fatalf("remote missing refs = %v, want none", fm.MissingRefs)
	}
	if len(fm.Resources) != 1 || fm.Resources[0].RelPath != "references/criteria-and-examples.md" {
		t.Fatalf("remote resources = %+v", fm.Resources)
	}
	if !fm.Resources[0].Referenced || fm.Resources[0].Tokens == 0 {
		t.Fatalf("remote resource not read: %+v", fm.Resources[0])
	}
}
