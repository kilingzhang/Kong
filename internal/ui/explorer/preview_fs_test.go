package explorer

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/client/previewfs"
)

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

	h := newRemoteLoadHost()
	h.pfs = mappedPreviewFS{virtualRoot: virtualRoot, realRoot: root}
	ex := New(h)
	res := classifyLoadedTextBytes(skillPath, int64(len(text)), time.Now(), []byte(text), false)
	if res.kind != fileKindMarkdown {
		t.Fatalf("kind = %v, want markdown", res.kind)
	}
	if res.frontMatter == nil || !res.frontMatter.IsSkill || res.frontMatter.Resources != nil {
		t.Fatalf("content pass should parse the header and leave the folder scan for later: %+v", res.frontMatter)
	}
	fp := newFilePreviewPane()
	fp.path = skillPath
	fp.applyLoadResult(ex, remoteDetailsPending(res))
	fp.applyLoadDetails(ex.loadFilePreviewDetailsRemote(context.Background(), "host-a", skillPath, res))
	fm := fp.frontMatter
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
