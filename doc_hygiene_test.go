package main

import (
	"fmt"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const maxAgentsMapLines = 60

var (
	docMarkdownLinkRe = regexp.MustCompile(`\[[^\]]+\]\(([^)#\s]+)(?:#[^)]*)?\)`)
	activeSpecComment = regexp.MustCompile(`(?m)^//\s*Active (?:spec|design doc):\s*(\S+)\s*$`)
	patchFileNameRe   = regexp.MustCompile(`(?i)(batch\d+|(?:^|_)m[1-9](?:_|\.go$)|phase\d+|^group\d+_|_fix(es)?_test\.go$|_v[2-9](?:_test)?\.go$|workaround)`)
)

func checkMarkdownRelativeLinks(t *testing.T, docRelPath, content string) {
	t.Helper()
	baseDir := filepath.Dir(docRelPath)
	for _, m := range docMarkdownLinkRe.FindAllStringSubmatch(content, -1) {
		target := strings.TrimSpace(m[1])
		if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
			continue
		}
		resolved := filepath.Clean(filepath.Join(baseDir, target))
		if _, err := os.Stat(resolved); err != nil {
			t.Errorf("%s contains broken relative link %q (resolved: %s)", docRelPath, target, resolved)
		}
	}
}

func TestDocHygieneLivingDocsLinksAndSpecIndex(t *testing.T) {
	for _, doc := range []string{"README.md", "PRODUCT.md", "CONTRIBUTING.md", "AGENTS.md", "docs/specs/README.md"} {
		raw, err := os.ReadFile(doc)
		if err != nil {
			t.Fatalf("read living doc %s: %v", doc, err)
		}
		txt := string(raw)
		if doc == "AGENTS.md" {
			lineCount := len(strings.Split(strings.TrimRight(txt, "\n"), "\n"))
			if lineCount > maxAgentsMapLines {
				t.Errorf("AGENTS.md has %d lines (max %d): keep root instructions minimal and convert enforceable rules into archlint or tests", lineCount, maxAgentsMapLines)
			}
		}
		checkMarkdownRelativeLinks(t, doc, txt)
	}

	index, err := os.ReadFile("docs/specs/README.md")
	if err != nil {
		t.Fatal(err)
	}
	specs, err := filepath.Glob("docs/specs/*.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		name := filepath.Base(spec)
		if name != "README.md" && !strings.Contains(string(index), "("+name+")") {
			t.Errorf("docs/specs/README.md does not list %s", name)
		}
	}
}

func TestDocHygieneActiveSpecCommentsExist(t *testing.T) {
	skipDirs := map[string]bool{
		".git": true, "build": true, ".build": true, "third_party": true,
		"node_modules": true, ".mygo": true, "DerivedData": true,
	}
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		data, rErr := os.ReadFile(path)
		if rErr != nil {
			return nil
		}
		for _, m := range activeSpecComment.FindAllStringSubmatch(string(data), -1) {
			target := filepath.Clean(m[1])
			if _, sErr := os.Stat(target); sErr != nil {
				t.Errorf("%s: Active spec/design doc %q does not exist", path, target)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDocHygieneDesignTokensMatchDesignDoc(t *testing.T) {
	raw, err := os.ReadFile("DESIGN.md")
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("DESIGN.md absent")
		}
		t.Fatal(err)
	}
	doc := string(raw)

	compact := kit.Metrics(false)
	comfortable := kit.Metrics(true)

	checks := []struct {
		label string
		token string
	}{
		{"goldenPhi", fmt.Sprintf("goldenPhi = %.6f", kit.GoldenPhi)},
		{"goldenInv", fmt.Sprintf("goldenInv = %.6f", kit.GoldenInv)},
		{"goldenMinor", fmt.Sprintf("goldenMinor = %.6f", kit.GoldenMinor)},
		{"goldenThird", fmt.Sprintf("goldenThird = %.6f", kit.GoldenThird)},
		{"goldenFourth", fmt.Sprintf("goldenFourth = %.6f", kit.GoldenFourth)},
		{"goldenSplitPct", fmt.Sprintf("goldenSplitPct = %.4f", kit.GoldenSplitPct)},
		{"SidebarWidth", fmt.Sprintf("The main sidebar defaults to `%.0fpt` wide", compact.SidebarWidth)},
		{"WindowRadius", fmt.Sprintf("with `%.0fpt` window corners", compact.WindowRadius)},
		{"PaneHeaderHeight", fmt.Sprintf("Panel headers are `%.0fpt` tall", compact.PaneHeaderHeight)},
		{"CompactContentInset", fmt.Sprintf("compact `%.0fpt` inset", compact.ContentInset)},
		{"ComfortableContentInset", fmt.Sprintf("comfortable `%.0fpt` inset", comfortable.ContentInset)},
		{"RowRadiusAndHeight", fmt.Sprintf("selection capsule uses `%.0fpt` (row height `%.0fpt`)", compact.RowRadius, compact.RowHeight)},
		{"ControlHeight", fmt.Sprintf("Standard buttons are `%.0fpt` tall", compact.ControlHeight)},
		{"SegmentedHeight", fmt.Sprintf("Segmented controls are `%.0fpt` outside and `%.0fpt` inside", compact.SegmentedHeight, compact.SegmentedInner)},
		{"FontMicro", fmt.Sprintf("| `FontMicro` | %.0f |", kit.FontMicro)},
		{"FontCaption", fmt.Sprintf("| `FontCaption` | %.0f |", kit.FontCaption)},
		{"FontLabel", fmt.Sprintf("| `FontLabel` | %.0f |", kit.FontLabel)},
		{"FontBody", fmt.Sprintf("| `FontBody` | %.0f |", kit.FontBody)},
		{"FontReading", fmt.Sprintf("| `FontReading` | %.0f |", kit.FontReading)},
		{"FontHeading", fmt.Sprintf("| `FontHeading` | %.0f |", kit.FontHeading)},
		{"FontTitle", fmt.Sprintf("| `FontTitle` | %.0f |", kit.FontTitle)},
		{"FontDisplay", fmt.Sprintf("| `FontDisplay` | %.0f |", kit.FontDisplay)},
		{"FontFigure", fmt.Sprintf("| `FontFigure` | %.0f |", kit.FontFigure)},
		{"SettingsCategoryRow", fmt.Sprintf("category rows are `%.0fpt` tall", compact.SettingsCategoryRow)},
		{"SettingsSearchHeight", fmt.Sprintf("search field is `%.0fpt` tall", compact.SettingsSearchHeight)},
		{"SettingsCardPadding", fmt.Sprintf("cards use `%.0fpt` horizontal insets", compact.SettingsCardPadding)},
		{"SettingsRowHeight", fmt.Sprintf("standard settings rows are `%.0fpt` tall", compact.SettingsRowHeight)},
	}
	for _, chk := range checks {
		if !strings.Contains(doc, chk.token) {
			t.Errorf("DESIGN.md drifted from design_tokens.go [%s]: expected substring %q in DESIGN.md", chk.label, chk.token)
		}
	}
}

func TestDocHygieneNoNewMilestoneOrPatchFilenames(t *testing.T) {
	skipDirs := map[string]bool{
		".git": true, "build": true, ".build": true, "third_party": true,
		"node_modules": true, ".mygo": true, "DerivedData": true,
	}
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		rel := filepath.ToSlash(filepath.Clean(path))
		if patchFileNameRe.MatchString(filepath.Base(rel)) {
			t.Errorf("forbidden milestone/batch/group/patch Go filename %q: place code in domain-named files instead", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
