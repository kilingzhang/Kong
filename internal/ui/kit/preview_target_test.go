package kit

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/locales"
)

func TestEncodeAndParseWindowsRemotePreviewURLRoundTrip(t *testing.T) {
	projectRoot := `F:\Game\g0`
	code := "docs/04-production/assets/xuanyuan-masterplan-8tiles/process_banana_textures.py:1"

	target, ok := ResolveInlineCodeFileTarget(code, projectRoot, nil)
	if !ok {
		t.Fatalf("ResolveInlineCodeFileTarget(%q, %q) failed", code, projectRoot)
	}
	wantPath := `F:\Game\g0\docs\04-production\assets\xuanyuan-masterplan-8tiles\process_banana_textures.py`
	if target.Path != wantPath || target.Line != 1 {
		t.Fatalf("resolved target = %+v, want path=%q line=1", target, wantPath)
	}

	encoded := EncodeFilePreviewURL(target)
	wantURL := "file:///F:/Game/g0/docs/04-production/assets/xuanyuan-masterplan-8tiles/process_banana_textures.py#L1"
	if encoded != wantURL {
		t.Fatalf("EncodeFilePreviewURL = %q, want %q", encoded, wantURL)
	}

	reparsed, ok := ParseFilePreviewTarget(encoded, projectRoot)
	if !ok {
		t.Fatalf("ParseFilePreviewTarget(%q, %q) failed", encoded, projectRoot)
	}
	if reparsed.Path != wantPath || reparsed.Line != 1 {
		t.Fatalf("reparsed = %+v, want path=%q line=1", reparsed, wantPath)
	}

	// Empty projectRoot still accepts encoded Windows file URLs cleanly.
	if bare, ok := ParseFilePreviewTarget(encoded, ""); !ok || bare.Path != wantPath || bare.Line != 1 {
		t.Fatalf("ParseFilePreviewTarget(%q, empty) = (%+v, %v)", encoded, bare, ok)
	}

	pal := Colors(true)
	col, colOK := MarkdownFileLinkColor(encoded, projectRoot, true, pal)
	if !colOK || col == (ui.Color{}) {
		t.Fatalf("MarkdownFileLinkColor(%q) = (%+v, %v), want calm ink color", encoded, col, colOK)
	}
	if _, iconOK := MarkdownFileLinkIcon(encoded, projectRoot, 14, true, pal); !iconOK {
		t.Fatalf("MarkdownFileLinkIcon(%q) = false, want true", encoded)
	}
}

func TestParseFilePreviewTargetHandlesLegacyAndMalformedWindowsURLs(t *testing.T) {
	projectRoot := `F:\Game\g0`
	want := `F:\Game\g0\docs\04-production\assets\xuanyuan-masterplan-8tiles\renders\xuanyuan_cinematic_compare_canal_market.jpg`
	cases := []struct {
		name     string
		raw      string
		wantPath string
		wantLine int
		wantCol  int
	}{
		{
			name:     "legacy encoded backslash authority",
			raw:      "file://F:%5CGame%5Cg0/docs/04-production/assets/xuanyuan-masterplan-8tiles/renders/xuanyuan_cinematic_compare_canal_market.jpg#L12",
			wantPath: want,
			wantLine: 12,
		},
		{
			name:     "drive in url host with slash",
			raw:      "file://F:/Game/g0/docs/04-production/assets/xuanyuan-masterplan-8tiles/renders/xuanyuan_cinematic_compare_canal_market.jpg",
			wantPath: want,
		},
		{
			name:     "raw backslashes and spaces",
			raw:      `file://F:\Game\g0\docs\my file.py#L7C3`,
			wantPath: `F:\Game\g0\docs\my file.py`,
			wantLine: 7,
			wantCol:  3,
		},
		{
			name:     "opaque file url",
			raw:      "file:F:%5CGame%5Cg0/docs/a.py?line=9",
			wantPath: `F:\Game\g0\docs\a.py`,
			wantLine: 9,
		},
		{
			name:     "unc path round trip",
			raw:      EncodeFilePreviewURL(FilePreviewTarget{Path: `\\fileserver\share\docs\a.py`, Line: 4}),
			wantPath: `\\fileserver\share\docs\a.py`,
			wantLine: 4,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseFilePreviewTarget(tc.raw, projectRoot)
			if !ok {
				t.Fatalf("ParseFilePreviewTarget(%q) = false", tc.raw)
			}
			if got.Path != tc.wantPath || got.Line != tc.wantLine || got.Col != tc.wantCol {
				t.Fatalf("got = %+v, want path=%q line=%d col=%d", got, tc.wantPath, tc.wantLine, tc.wantCol)
			}
		})
	}
}

func TestParseFilePreviewTargetRejectsUnsafeAndNonFileInputs(t *testing.T) {
	projectRoot := `F:\Game\g0`
	bad := []string{
		"",
		"#section",
		"//cdn.example.com/app.js",
		"https://example.com/a.py",
		"mailto:dev@example.com",
		"file://example.com/etc/passwd",
		"../secret.txt",
		"docs/../../../secret.txt",
	}
	for _, raw := range bad {
		if got, ok := ParseFilePreviewTarget(raw, projectRoot); ok {
			t.Fatalf("ParseFilePreviewTarget(%q) unexpectedly succeeded: %+v", raw, got)
		}
	}
	if _, ok := resolvePreviewFSPath("outside.txt", `F:\Game\g0`); !ok {
		t.Fatal("relative inside project root should resolve")
	}
	if rel, ok := windowsRelIfInside(`F:\Game\g0`, `F:\Game\g02\file.py`); ok || rel != "" {
		t.Fatalf("sibling prefix should not match project root: rel=%q ok=%v", rel, ok)
	}
}

func TestCrossOSRemotePathDisplayHelpers(t *testing.T) {
	projectRoot := `F:\Game\g0`
	winFile := `F:\Game\g0\docs\04-production\assets\xuanyuan-masterplan-8tiles\process_banana_textures.py`

	if got := RemotePathBase(winFile); got != "process_banana_textures.py" {
		t.Fatalf("RemotePathBase = %q", got)
	}
	if got := RemotePathDir(winFile); got != `F:\Game\g0\docs\04-production\assets\xuanyuan-masterplan-8tiles` {
		t.Fatalf("RemotePathDir = %q", got)
	}
	if got := RelPath(projectRoot, winFile); got != "docs/04-production/assets/xuanyuan-masterplan-8tiles/process_banana_textures.py" {
		t.Fatalf("RelPath = %q", got)
	}
	dirPart, basePart := SplitDisplayPath(winFile, projectRoot)
	if dirPart != "docs/04-production/assets/xuanyuan-masterplan-8tiles" || basePart != "process_banana_textures.py" {
		t.Fatalf("SplitDisplayPath = (%q, %q)", dirPart, basePart)
	}
	labels, dirs := FilePreviewCrumbSegments(winFile, projectRoot)
	wantLabels := []string{"docs", "04-production", "assets", "xuanyuan-masterplan-8tiles"}
	wantDirs := []string{
		`F:\Game\g0\docs`,
		`F:\Game\g0\docs\04-production`,
		`F:\Game\g0\docs\04-production\assets`,
		`F:\Game\g0\docs\04-production\assets\xuanyuan-masterplan-8tiles`,
	}
	if len(labels) != len(wantLabels) || len(dirs) != len(wantDirs) {
		t.Fatalf("crumbs = (%v, %v), want (%v, %v)", labels, dirs, wantLabels, wantDirs)
	}
	for i := range wantLabels {
		if labels[i] != wantLabels[i] || dirs[i] != wantDirs[i] {
			t.Fatalf("crumb[%d] = (%q, %q), want (%q, %q)", i, labels[i], dirs[i], wantLabels[i], wantDirs[i])
		}
	}

	if got := RemotePathExt(`F:\dir.v1\Makefile`); got != "" {
		t.Fatalf("RemotePathExt on dot-dir Makefile = %q, want empty", got)
	}
	if icon := FilePreviewIconForPath(`F:\dir.v1\SKILL.md`); icon != SkillIcon {
		t.Fatalf("FilePreviewIconForPath(SKILL.md) = %v, want SkillIcon", icon)
	}
	if tgt, ok := ResolveInlineCodeFileTarget(`F:\dir.v1\Makefile`, projectRoot, nil); !ok || tgt.Path != `F:\dir.v1\Makefile` {
		t.Fatalf("ResolveInlineCodeFileTarget(Makefile) = (%+v, %v)", tgt, ok)
	}
	if !IsAnyOSAbsPath(winFile) || !IsAnyOSAbsPath(`\\fileserver\share\a.go`) || IsAnyOSAbsPath(`docs\a.py`) {
		t.Fatal("IsAnyOSAbsPath mismatch on Windows/relative paths")
	}
	if !PathWithinBase(projectRoot, winFile) || PathWithinBase(projectRoot, `F:\Game\g02\a.py`) {
		t.Fatal("PathWithinBase mismatch on Windows paths")
	}
	if got := CleanWorkbenchRoot("win-magic", `F:/Game/g0/`); got != projectRoot {
		t.Fatalf("CleanWorkbenchRoot = %q, want %q", got, projectRoot)
	}
	if name := ProjectDisplayName(locales.In("en"), agentproto.Project{RootPath: projectRoot}); name != "g0" {
		t.Fatalf("ProjectDisplayName = %q, want g0", name)
	}
	pal := Colors(true)
	if ic, _ := FileTreeIconSpec(`F:\dir.v1\SKILL.md`, false, false, true, pal); ic != SkillIcon {
		t.Fatalf("FileTreeIconSpec(SKILL.md) icon = %v, want SkillIcon", ic)
	}
	if ic, _ := FileTreeIconSpec(`F:\dir.v1\Dockerfile`, false, false, true, pal); ic != FileCodeIcon {
		t.Fatalf("FileTreeIconSpec(Dockerfile) icon = %v, want FileCodeIcon", ic)
	}
}
