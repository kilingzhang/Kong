package explorer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/client/previewfs"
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

type testOSPreviewFS struct{}

func (testOSPreviewFS) Stat(path string) (previewfs.Info, error) {
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return previewfs.Info{}, nil
		}
		return previewfs.Info{}, err
	}
	return previewfs.Info{Exists: true, IsDir: st.IsDir(), Size: st.Size()}, nil
}

func (testOSPreviewFS) ReadDir(dir string) ([]previewfs.Entry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]previewfs.Entry, 0, len(entries))
	for _, e := range entries {
		var sz int64
		if info, err := e.Info(); err == nil {
			sz = info.Size()
		}
		out = append(out, previewfs.Entry{
			Name:      e.Name(),
			IsDir:     e.IsDir(),
			IsSymlink: e.Type()&os.ModeSymlink != 0,
			Size:      sz,
		})
	}
	return out, nil
}

func (testOSPreviewFS) ReadFile(path string, maxBytes int64) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return data[:maxBytes], nil
	}
	return data, nil
}

func TestParseAgentContextPreview(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "AGENTS.md")
	contextTestWrite(t, root, "# Root\n\nRead @docs/RULES.md and @../outside.md.\n\n## Rules\n\nRoot rules.\n")
	contextTestWrite(t, filepath.Join(dir, "docs", "RULES.md"), "# Rules\n\nUse tabs.\n\n## Rules\n\nNested duplicate.\n")
	contextTestWrite(t, filepath.Join(dir, "..", "outside.md"), "# Outside\n\n## Rules\n\nOutside rules.\n")

	pfs := testOSPreviewFS{}
	ctx := parseAgentContextPreviewFS(pfs, root, mustRead(t, root))
	if ctx == nil || len(ctx.Files) < 3 {
		t.Fatalf("context files = %+v", ctx)
	}
	if len(ctx.Missing) != 0 {
		t.Fatalf("unexpected missing refs: %v", ctx.Missing)
	}
	found := false
	for _, f := range ctx.Files {
		if strings.HasSuffix(filepath.ToSlash(f.Path), "docs/RULES.md") {
			found = true
		}
	}
	if !found {
		t.Fatalf("nested reference missing: %+v", ctx.Files)
	}
	if len(ctx.DuplicateSections) == 0 {
		t.Fatalf("duplicate sections not detected: %+v", ctx.Files)
	}
	if ctx.TotalTokens == 0 {
		t.Fatal("context tokens not estimated")
	}

	missingRoot := filepath.Join(dir, "CLAUDE.md")
	contextTestWrite(t, missingRoot, "See @docs/NOPE.md and @docs/RULES.md.\n")
	mctx := parseAgentContextPreviewFS(pfs, missingRoot, mustRead(t, missingRoot))
	if mctx == nil || len(mctx.Missing) != 1 || mctx.Missing[0] != "docs/NOPE.md" {
		t.Fatalf("missing refs = %+v", mctx)
	}
	if got := parseAgentContextPreviewFS(pfs, filepath.Join(dir, "README.md"), "no refs"); got != nil {
		t.Fatal("README.md must not get an agent context card")
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestScanSkillPackage(t *testing.T) {
	dir := t.TempDir()
	skill := filepath.Join(dir, "skills", "demo")
	contextTestWrite(t, filepath.Join(skill, "SKILL.md"), "---\nname: demo\ndescription: Demo skill\n---\n\nRead references/guide.md and scripts/run.sh. Missing: references/nope.md.\n")
	contextTestWrite(t, filepath.Join(skill, "references", "guide.md"), "# Guide\n\nUse the demo.\n")
	contextTestWrite(t, filepath.Join(skill, "scripts", "run.sh"), "echo demo\n")

	skillPath := filepath.Join(skill, "SKILL.md")
	fm := parseMarkdownFrontMatter(skillPath, mustRead(t, skillPath))
	if fm == nil || !fm.IsSkill {
		t.Fatalf("front matter = %+v", fm)
	}
	fm.Resources, fm.MissingRefs, fm.FolderTokens = scanSkillPackage(testOSPreviewFS{}, skillPath, fm.Body)
	if fm == nil || !fm.IsSkill {
		t.Fatalf("front matter = %+v", fm)
	}
	if len(fm.Resources) != 2 || fm.FolderTokens == 0 {
		t.Fatalf("resources = %+v tokens=%d", fm.Resources, fm.FolderTokens)
	}
	if len(fm.MissingRefs) != 1 || fm.MissingRefs[0] != "references/nope.md" {
		t.Fatalf("missing refs = %v", fm.MissingRefs)
	}
	referenced := 0
	for _, res := range fm.Resources {
		if res.Referenced {
			referenced++
		}
	}
	if referenced != 2 {
		t.Fatalf("referenced resources = %d (%+v)", referenced, fm.Resources)
	}
}
