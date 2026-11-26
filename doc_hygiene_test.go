package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const maxLivingDomainSpecLines = 160

var (
	docMarkdownLinkRe  = regexp.MustCompile(`\[[^\]]+\]\(([^)#\s]+)(?:#[^)]*)?\)`)
	docBacktickAgentRe = regexp.MustCompile("`(\\.agents/[^`\\s*]+)`")
	specStatusLineRe   = regexp.MustCompile(`(?im)^(?:- \*\*Status\*\*|Status|- \*\*状态\*\*|状态)\s*[:：]\s*(.+)$`)
	specSupersededRe   = regexp.MustCompile(`(?i)^\s*(?:Superseded|已废弃|已部分替代)`)
	specInFlightRe     = regexp.MustCompile(`(?i)^\s*(?:Draft|In Progress|草稿|进行中)`)
	datedSpecNameRe    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-`)
	supersededRowColRe = regexp.MustCompile(`(?m)^\|\s*\[[^\]]+\]\(([^)#\s]+)\)\s*\|`)
	activeSpecComment  = regexp.MustCompile(`(?m)^//\s*Active (?:spec|design doc):\s*(\S+)\s*$`)
	patchFileNameRe    = regexp.MustCompile(`(?i)(batch\d+|(?:^|_)m[1-9](?:_|\.go$)|phase\d+|^group\d+_|_fix(es)?_test\.go$|_v[2-9](?:_test)?\.go$|workaround)`)
)

// legacyPatchNamedFiles lists pre-existing milestone/batch/patch-named Go files
// scheduled for domain decomposition. Removing entries as files are split is
// encouraged; adding new entries is forbidden (place code in domain-named files).
var legacyPatchNamedFiles = map[string]bool{
	"agent_batch1_test.go":                     true,
	"agent_batch1_ui.go":                       true,
	"agent_client_m2.go":                       true,
	"agent_m2_test.go":                         true,
	"agent_turn_ui_fixes_test.go":              true,
	"agent_worktree_m3_ui_test.go":             true,
	"agent_worktree_m4_ui_test.go":             true,
	"group6_settings_ui_test.go":               true,
	"internal/agentsvc/batch1_runtime.go":      true,
	"internal/agentsvc/batch1_test.go":         true,
	"internal/agentsvc/m2_test.go":             true,
	"internal/kongd/batch1_test.go":            true,
	"internal/kongd/config_v2_test.go":         true,
	"internal/kongd/multihost_phase1_test.go":  true,
	"internal/kongd/multihost_phase2_test.go":  true,
	"internal/kongd/multihost_phase3_test.go":  true,
}

func checkMarkdownRelativeLinks(t *testing.T, docRelPath, content string) {
	t.Helper()
	baseDir := filepath.Dir(docRelPath)
	for _, m := range docMarkdownLinkRe.FindAllStringSubmatch(content, -1) {
		target := strings.TrimSpace(m[1])
		if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
			continue
		}
		resolved := filepath.Clean(filepath.Join(baseDir, target))
		if strings.HasPrefix(resolved, ".agents"+string(filepath.Separator)) {
			if _, err := os.Stat(".agents"); os.IsNotExist(err) {
				continue // .agents is gitignored on fresh CI checkouts
			}
		}
		if _, err := os.Stat(resolved); err != nil {
			t.Errorf("%s contains broken relative link %q (resolved: %s)", docRelPath, target, resolved)
		}
	}
}

func specHeaderInfo(t *testing.T, relPath, content string) (hasStatus bool, superseded bool, inFlight bool) {
	t.Helper()
	sc := bufio.NewScanner(strings.NewReader(content))
	var lines []string
	for i := 0; i < 20 && sc.Scan(); i++ {
		lines = append(lines, sc.Text())
	}
	head := strings.Join(lines, "\n")
	m := specStatusLineRe.FindStringSubmatch(head)
	if m == nil {
		return false, false, false
	}
	return true, specSupersededRe.MatchString(m[1]), specInFlightRe.MatchString(m[1])
}

func TestDocHygieneLivingDocsLinksAndSpecIndex(t *testing.T) {
	livingDocs := []string{
		"README.md",
		"PRODUCT.md",
		"DESIGN.md",
		"CONTRIBUTING.md",
		"AGENTS.md",
		"docs/specs/README.md",
	}
	for _, doc := range livingDocs {
		raw, err := os.ReadFile(doc)
		if err != nil {
			t.Fatalf("read living doc %s: %v", doc, err)
		}
		checkMarkdownRelativeLinks(t, doc, string(raw))
	}

	// When local .agents tooling is present, ensure AGENTS.md playbook paths stay valid.
	if _, err := os.Stat(".agents"); err == nil {
		agentsRaw, err := os.ReadFile("AGENTS.md")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range docBacktickAgentRe.FindAllStringSubmatch(string(agentsRaw), -1) {
			p := filepath.Clean(m[1])
			if _, sErr := os.Stat(p); sErr != nil {
				t.Errorf("AGENTS.md references missing local playbook/skill path %q", p)
			}
		}
	}

	indexRaw, err := os.ReadFile("docs/specs/README.md")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(indexRaw), "## Superseded / Historical Specifications", 2)
	if len(parts) != 2 {
		t.Fatal("docs/specs/README.md must keep '## Superseded / Historical Specifications' section")
	}
	activeSection, supersededSection := parts[0], parts[1]
	supersededFirstCol := make(map[string]bool)
	for _, m := range supersededRowColRe.FindAllStringSubmatch(supersededSection, -1) {
		supersededFirstCol[strings.TrimSpace(m[1])] = true
	}

	entries, err := os.ReadDir("docs/specs")
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".md") || name == "README.md" {
			continue
		}
		rel := filepath.Join("docs/specs", name)
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		txt := string(raw)
		hasStatus, isSuperseded, isInFlight := specHeaderInfo(t, rel, txt)
		if !hasStatus {
			t.Errorf("%s is missing a 'Status:' / '状态：' header in its top 20 lines", rel)
			continue
		}
		inActive := strings.Contains(activeSection, "("+name+")")
		inSuperseded := supersededFirstCol[name]
		switch {
		case isSuperseded:
			if !inSuperseded {
				t.Errorf("superseded spec %s must be listed under Superseded in docs/specs/README.md", rel)
			}
			if inActive {
				t.Errorf("superseded spec %s is still listed as Active in docs/specs/README.md", rel)
			}
		case isInFlight:
			if !datedSpecNameRe.MatchString(name) {
				t.Errorf("in-flight Draft/In Progress proposal %s must use a dated filename (YYYY-MM-DD-<slug>.md)", rel)
			}
			if inSuperseded {
				t.Errorf("in-flight proposal %s is listed under Superseded in docs/specs/README.md", rel)
			}
			checkMarkdownRelativeLinks(t, rel, txt)
		default:
			if datedSpecNameRe.MatchString(name) {
				t.Errorf("dated spec %s cannot remain Active/Implemented: merge enduring boundaries into an undated docs/specs/<domain>.md spec and mark %s 'Status: Superseded by <domain>.md'", rel, rel)
			}
			lineCount := len(strings.Split(strings.TrimRight(txt, "\n"), "\n"))
			if lineCount > maxLivingDomainSpecLines {
				t.Errorf("living domain spec %s has %d lines (max %d): keep only code ownership, state boundaries, and hard invariants", rel, lineCount, maxLivingDomainSpecLines)
			}
			if !inActive {
				t.Errorf("active domain spec %s must be registered in Active Baseline Specifications of docs/specs/README.md", rel)
			}
			if inSuperseded {
				t.Errorf("active domain spec %s is listed under Superseded in docs/specs/README.md", rel)
			}
			checkMarkdownRelativeLinks(t, rel, txt)
		}
	}
}

func TestDocHygieneCodeSpecBackPointers(t *testing.T) {
	skipDirs := map[string]bool{
		".git": true, "build": true, ".build": true, "third_party": true,
		"node_modules": true, ".mygo": true, "DerivedData": true, ".agents": true,
	}
	count := 0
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
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, oErr := os.Open(path)
		if oErr != nil {
			return nil
		}
		buf := make([]byte, 1024)
		n, _ := f.Read(buf)
		_ = f.Close()
		head := string(buf[:n])
		for _, m := range activeSpecComment.FindAllStringSubmatch(head, -1) {
			target := filepath.Clean(m[1])
			count++
			raw, rErr := os.ReadFile(target)
			if rErr != nil {
				t.Errorf("%s: Active spec/design doc %q does not exist", path, target)
				continue
			}
			if strings.HasPrefix(target, "docs/specs/") {
				if datedSpecNameRe.MatchString(filepath.Base(target)) {
					t.Errorf("%s: Active spec comment must point to an undated domain spec (docs/specs/<domain>.md), not dated proposal %q", path, target)
				}
				hasStatus, isSuperseded, isInFlight := specHeaderInfo(t, target, string(raw))
				if !hasStatus || isSuperseded || isInFlight {
					t.Errorf("%s: Active spec comment points to superseded, in-flight, or headerless spec %q", path, target)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count < 8 {
		t.Errorf("expected at least 8 core '// Active spec:' / '// Active design doc:' back-pointers across Go packages, found %d", count)
	}
}

func TestDocHygieneDesignTokensMatchDesignDoc(t *testing.T) {
	raw, err := os.ReadFile("DESIGN.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)

	compact := uiMetrics(false)
	comfortable := uiMetrics(true)

	checks := []struct {
		label string
		token string
	}{
		{"goldenPhi", fmt.Sprintf("goldenPhi = %.6f", goldenPhi)},
		{"goldenInv", fmt.Sprintf("goldenInv = %.6f", goldenInv)},
		{"goldenMinor", fmt.Sprintf("goldenMinor = %.6f", goldenMinor)},
		{"goldenThird", fmt.Sprintf("goldenThird = %.6f", goldenThird)},
		{"goldenFourth", fmt.Sprintf("goldenFourth = %.6f", goldenFourth)},
		{"goldenSplitPct", fmt.Sprintf("goldenSplitPct = %.4f", goldenSplitPct)},
		{"SidebarWidth", fmt.Sprintf("The main sidebar defaults to `%.0fpt` wide", compact.SidebarWidth)},
		{"WindowRadius", fmt.Sprintf("with `%.0fpt` window corners", compact.WindowRadius)},
		{"PaneHeaderHeight", fmt.Sprintf("Panel headers are `%.0fpt` tall", compact.PaneHeaderHeight)},
		{"CompactContentInset", fmt.Sprintf("compact `%.0fpt` inset", compact.ContentInset)},
		{"ComfortableContentInset", fmt.Sprintf("comfortable `%.0fpt` inset", comfortable.ContentInset)},
		{"RowRadiusAndHeight", fmt.Sprintf("selection capsule uses `%.0fpt` (row height `%.0fpt`)", compact.RowRadius, compact.RowHeight)},
		{"ControlHeight", fmt.Sprintf("Standard buttons are `%.0fpt` tall", compact.ControlHeight)},
		{"SegmentedHeight", fmt.Sprintf("Segmented controls are `%.0fpt` outside and `%.0fpt` inside", compact.SegmentedHeight, compact.SegmentedInner)},
		{"PageTitleFont", fmt.Sprintf("page titles `%.0fpt`", compact.PageTitleFont)},
		{"BodyFontSize", fmt.Sprintf("body `%.0fpt`", compact.FontSize)},
		{"SmallFont", fmt.Sprintf("supporting labels `%.0fpt`", compact.SmallFont)},
		{"CaptionFont", fmt.Sprintf("captions, and footnotes `%.0fpt`", compact.CaptionFont)},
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
		"node_modules": true, ".mygo": true, "DerivedData": true, ".agents": true,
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
		if patchFileNameRe.MatchString(filepath.Base(rel)) && !legacyPatchNamedFiles[rel] {
			t.Errorf("forbidden milestone/batch/group/patch Go filename %q: place code in domain-named files instead (see AGENTS.md)", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
