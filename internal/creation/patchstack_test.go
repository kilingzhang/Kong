package creation

import (
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestRepoTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIsForbiddenRepoPathAndServerDomain(t *testing.T) {
	forbidden := []string{
		"cmd/kong-host/src/main.m",
		"cmd/kong-host/entitlements.plist",
		"internal/creation/gates.go",
		"internal/creation/promote.go",
		"internal/notices/notices.go",
		"internal/applecloud/applecloud.go",
		"internal/windowchrome/chrome.go",
		"internal/remotehost/remotehost.go",
		"internal/remotehost/swift/Sources/Remotehost/Remotehost.swift",
		"internal/remoteview/remoteview.go",
		"internal/irohp2p/irohp2p.go",
		"internal/irohp2p/rust/src/lib.rs",
		"internal/speech/speech.go",
		"internal/liveactivity/liveactivity.go",
		"internal/mobilekeepalive/mobilekeepalive.go",
		"internal/mobilevoice/mobilevoice.go",
		"pkg/swift/Helper.swift",
		"pkg/rust/src/lib.rs",
		"pkg/zig/main.zig",
		"custom_native.go",
		"go.mod",
		"go.sum",
		".git/HEAD",
		"vendor/pkg/foo.go",
		"build/Kong.app",
		"../../etc/passwd",
		"/etc/passwd",
	}
	for _, p := range forbidden {
		if !IsForbiddenRepoPath(p) {
			t.Fatalf("expected forbidden path %q", p)
		}
	}
	allowed := []string{
		"agent_ui.go",
		"locales/en.json",
		"internal/kongd/agent_methods.go",
		"internal/agentsvc/service.go",
		"internal/servercli/cli.go",
		".agents/skills/kong-playbooks/SKILL.md",
	}
	for _, p := range allowed {
		if IsForbiddenRepoPath(p) {
			t.Fatalf("expected allowed path %q", p)
		}
	}

	if !MatchesServerDomain("internal/kongd/server.go") ||
		!MatchesServerDomain("cmd/kong/main.go") ||
		!MatchesServerDomain("internal/agentsvc/service.go") ||
		!MatchesServerDomain("internal/applecloud/swift/Sources/Applecloud/Applecloud.swift") ||
		!MatchesServerDomain("internal/irohp2p/rust/src/lib.rs") {
		t.Fatal("expected server domain match")
	}
	if MatchesServerDomain("agent_ui.go") || MatchesServerDomain("locales/zh-Hans.json") {
		t.Fatal("expected UI-only paths not to match server domain")
	}
}

func TestShouldSkipSourcePathAllowsProjectAgents(t *testing.T) {
	cases := []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{".agents", true, false},
		{".agents/skills/kong-playbooks/SKILL.md", false, false},
		{".agents/skills/kong-playbooks/references/i18n.md", false, false},
		{".agents/.DS_Store", false, true},
		{".git/HEAD", false, true},
		{"docs/notes.md", false, true},
		{"AGENTS.md", false, false},
	}
	for _, tc := range cases {
		if got := shouldSkipSourcePath(tc.rel, tc.isDir); got != tc.want {
			t.Fatalf("shouldSkipSourcePath(%q, %v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
		}
	}
}

func TestPackBootstrapFeatureStackToggleAndExport(t *testing.T) {
	tmp := t.TempDir()
	srcV1 := filepath.Join(tmp, "src-v1")
	archiveV1 := filepath.Join(tmp, "v1.tar.zst")
	stateDir := filepath.Join(tmp, "state")

	writeTestRepoTree(t, srcV1, map[string]string{
		"go.mod":     "module example.com/kongtest\n\ngo 1.24\n",
		"ui.go":      "package main\n\nconst title = \"Kong\"\nconst badge = \"\"\n",
		"feature.go": "package main\n\nfunc featureA() string { return \"off\" }\n",
		".git/HEAD":  "ref: refs/heads/main\n",
	})

	shaV1, err := PackSourceTarZst(srcV1, archiveV1)
	if err != nil {
		t.Fatalf("PackSourceTarZst v1: %v", err)
	}
	if len(shaV1) != 64 {
		t.Fatalf("unexpected sha %q", shaV1)
	}

	baseV1, mig, err := BootstrapBaselineFromArchive(stateDir, "1.0.0", shaV1, archiveV1)
	if err != nil {
		t.Fatalf("BootstrapBaselineFromArchive v1: %v", err)
	}
	if mig != nil || baseV1.Version != "1.0.0" {
		t.Fatalf("unexpected initial baseline result: base=%+v mig=%+v", baseV1, mig)
	}
	if _, err := os.Stat(filepath.Join(workshopslot.RepoDir(stateDir), ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git should have been excluded from archive/repo")
	}

	// Feature A edits ui.go.
	uiPath := filepath.Join(workshopslot.RepoDir(stateDir), "ui.go")
	if err := os.WriteFile(uiPath, []byte("package main\n\nconst title = \"Kong\"\nconst badge = \"Pro\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	featA, err := RecordFeatureFromWorktree(stateDir, RecordFeatureRequest{
		Title:         "Add Pro badge",
		PromptSummary: "Show Pro badge inside " + stateDir + " header",
		Receipt:       &kongproto.GateReceipt{V: 1, BuildID: "b1", BaseVersion: "1.0.0"},
	})
	if err != nil || featA == nil {
		t.Fatalf("RecordFeatureFromWorktree A: %v, %+v", err, featA)
	}

	// Feature B edits feature.go.
	featFilePath := filepath.Join(workshopslot.RepoDir(stateDir), "feature.go")
	if err := os.WriteFile(featFilePath, []byte("package main\n\nfunc featureA() string { return \"on\" }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	featB, err := RecordFeatureFromWorktree(stateDir, RecordFeatureRequest{
		Title:         "Enable Feature A",
		PromptSummary: "Turn featureA on",
		Receipt:       &kongproto.GateReceipt{V: 1, BuildID: "b2", BaseVersion: "1.0.0"},
	})
	if err != nil || featB == nil {
		t.Fatalf("RecordFeatureFromWorktree B: %v, %+v", err, featB)
	}

	// Toggle Feature A off: ui.go reverts to v1 while feature.go keeps Feature B.
	if _, err := ToggleFeature(stateDir, featA.ID, false); err != nil {
		t.Fatalf("ToggleFeature off: %v", err)
	}
	gotUI, _ := os.ReadFile(uiPath)
	gotFeat, _ := os.ReadFile(featFilePath)
	if strings.Contains(string(gotUI), "Pro") {
		t.Fatalf("expected Feature A reverted in ui.go, got:\n%s", gotUI)
	}
	if !strings.Contains(string(gotFeat), `"on"`) {
		t.Fatalf("expected Feature B preserved in feature.go, got:\n%s", gotFeat)
	}

	// Toggle Feature A back on.
	if _, err := ToggleFeature(stateDir, featA.ID, true); err != nil {
		t.Fatalf("ToggleFeature on: %v", err)
	}
	gotUI, _ = os.ReadFile(uiPath)
	if !strings.Contains(string(gotUI), `"Pro"`) {
		t.Fatalf("expected Feature A restored in ui.go, got:\n%s", gotUI)
	}

	// Export contribution patch & verify stateDir sanitization.
	exp, err := ExportContributionBundle(stateDir, featA.ID, "")
	if err != nil {
		t.Fatalf("ExportContributionBundle: %v", err)
	}
	patchBytes, err := os.ReadFile(exp.PatchPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(patchBytes), stateDir) {
		t.Fatalf("exported patch leaked host stateDir %q:\n%s", stateDir, patchBytes)
	}
	if !strings.Contains(string(patchBytes), "<KONG_STATE_DIR>") || !strings.Contains(string(patchBytes), "Subject: [PATCH] Add Pro badge") {
		t.Fatalf("unexpected patch contents:\n%s", patchBytes)
	}
	if _, err := os.Stat(exp.ReceiptPath); err != nil {
		t.Fatalf("expected receipt.json at %q: %v", exp.ReceiptPath, err)
	}
}

func TestUpgradeMigrationCleanUpstreamedAndConflict(t *testing.T) {
	tmp := t.TempDir()
	srcV1 := filepath.Join(tmp, "src-v1")
	srcV2 := filepath.Join(tmp, "src-v2")
	archiveV1 := filepath.Join(tmp, "v1.tar.zst")
	archiveV2 := filepath.Join(tmp, "v2.tar.zst")
	stateDir := filepath.Join(tmp, "state")

	writeTestRepoTree(t, srcV1, map[string]string{
		"go.mod":      "module example.com/kongtest\n\ngo 1.24\n",
		"clean.go":    "package main\n\nconst a = 1\nconst b = 2\nconst c = 3\nconst d = 4\nconst e = 5\n",
		"upstream.go": "package main\n\nconst fast = false\n",
		"conflict.go": "package main\n\nfunc color() string {\n\treturn \"gray\"\n}\n",
	})
	sha1, err := PackSourceTarZst(srcV1, archiveV1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := BootstrapBaselineFromArchive(stateDir, "1.0.0", sha1, archiveV1); err != nil {
		t.Fatal(err)
	}

	// Feature 1: edits bottom of clean.go (will cleanly merge when upstream edits top).
	_ = os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "clean.go"),
		[]byte("package main\n\nconst a = 1\nconst b = 2\nconst c = 3\nconst d = 4\nconst e = 99\n"), 0644)
	fClean, err := RecordFeatureFromWorktree(stateDir, RecordFeatureRequest{Title: "Bump e"})
	if err != nil {
		t.Fatal(err)
	}

	// Feature 2: flips fast = true in upstream.go (v2 will adopt exact same change -> upstreamed).
	_ = os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "upstream.go"),
		[]byte("package main\n\nconst fast = true\n"), 0644)
	fUpstream, err := RecordFeatureFromWorktree(stateDir, RecordFeatureRequest{Title: "Enable fast path"})
	if err != nil {
		t.Fatal(err)
	}

	// Feature 3: changes conflict.go return to "blue" (v2 changes same line to "emerald" -> conflict).
	_ = os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "conflict.go"),
		[]byte("package main\n\nfunc color() string {\n\treturn \"blue\"\n}\n"), 0644)
	fConflict, err := RecordFeatureFromWorktree(stateDir, RecordFeatureRequest{Title: "Blue accent"})
	if err != nil {
		t.Fatal(err)
	}

	// Build v2 official archive.
	writeTestRepoTree(t, srcV2, map[string]string{
		"go.mod":      "module example.com/kongtest\n\ngo 1.24\n",
		"clean.go":    "package main\n\nconst a = 100\nconst b = 2\nconst c = 3\nconst d = 4\nconst e = 5\n",
		"upstream.go": "package main\n\nconst fast = true\n",
		"conflict.go": "package main\n\nfunc color() string {\n\treturn \"emerald\"\n}\n",
	})
	sha2, err := PackSourceTarZst(srcV2, archiveV2)
	if err != nil {
		t.Fatal(err)
	}
	baseV2, report, err := BootstrapBaselineFromArchive(stateDir, "2.0.0", sha2, archiveV2)
	if err != nil {
		t.Fatalf("BootstrapBaselineFromArchive v2: %v", err)
	}
	if baseV2.Version != "2.0.0" || report == nil {
		t.Fatalf("expected migration report on v1->v2 upgrade, got base=%+v report=%+v", baseV2, report)
	}
	if len(report.CleanIDs) != 1 || report.CleanIDs[0] != fClean.ID {
		t.Fatalf("expected CleanIDs=[%s], got %+v", fClean.ID, report.CleanIDs)
	}
	if len(report.UpstreamIDs) != 1 || report.UpstreamIDs[0] != fUpstream.ID {
		t.Fatalf("expected UpstreamIDs=[%s], got %+v", fUpstream.ID, report.UpstreamIDs)
	}
	if len(report.ConflictIDs) != 1 || report.ConflictIDs[0] != fConflict.ID {
		t.Fatalf("expected ConflictIDs=[%s], got %+v", fConflict.ID, report.ConflictIDs)
	}

	// Materialized repo/ must have clean merge in clean.go, v2 content in upstream.go & conflict.go,
	// and zero conflict markers anywhere on disk.
	cleanBytes, _ := os.ReadFile(filepath.Join(workshopslot.RepoDir(stateDir), "clean.go"))
	if !strings.Contains(string(cleanBytes), "const a = 100") || !strings.Contains(string(cleanBytes), "const e = 99") {
		t.Fatalf("expected 3-way merged clean.go, got:\n%s", cleanBytes)
	}
	conflictBytes, _ := os.ReadFile(filepath.Join(workshopslot.RepoDir(stateDir), "conflict.go"))
	if strings.Contains(string(conflictBytes), "<<<<<<<") || !strings.Contains(string(conflictBytes), "emerald") {
		t.Fatalf("expected clean official v2 in conflict.go with zero conflict markers, got:\n%s", conflictBytes)
	}

	feats, err := workshopslot.ListFeatures(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	statusByID := map[string]kongproto.FeaturePatch{}
	for _, f := range feats {
		statusByID[f.ID] = f
	}
	if statusByID[fUpstream.ID].Status != kongproto.FeatureStatusUpstreamed || statusByID[fUpstream.ID].UpstreamedInVersion != "2.0.0" {
		t.Fatalf("expected upstreamed feature retirement, got %+v", statusByID[fUpstream.ID])
	}
	if statusByID[fConflict.ID].Status != kongproto.FeatureStatusNeedsAdaptation {
		t.Fatalf("expected conflict feature isolated as needs_adaptation, got %+v", statusByID[fConflict.ID])
	}
	prompt := BuildAdaptationPrompt(stateDir, statusByID[fConflict.ID])
	if !strings.Contains(prompt, "Blue accent") || !strings.Contains(prompt, "conflict.go") {
		t.Fatalf("unexpected adaptation prompt:\n%s", prompt)
	}
}

func TestPackSourceStrictAllowlistAndSizeCap(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	archive := filepath.Join(tmp, "out.tar.zst")
	stateDir := filepath.Join(tmp, "state")

	writeTestRepoTree(t, src, map[string]string{
		"go.mod":          "module example.com/kongtest\n\ngo 1.24\n",
		"ui.go":           "package main\n",
		"AGENTS.md":       "# Kong\n",
		"locales/en.json": "{}\n",
		"vendor/tailscale.com/util/eventbus/assets/test.min.js.gz": "gzip-embed",
		"resources/ignore.gz":                              "non-vendor-gz",
		"app-study/demo.mov":                               "fake-video",
		"design/reference/evidence/big.png":                      "fake-png",
		".impeccable/qa/Test.app/Info.plist":               "<plist/>",
		"docs/notes.md":                                    "# notes\n",
		".agents/skills/kong-playbooks/SKILL.md":           "---\nname: kong-playbooks\n---\n",
		".agents/skills/kong-playbooks/references/i18n.md": "# i18n\n",
		".agents/.DS_Store":                                "junk",
	})

	sha, err := PackSourceTarZst(src, archive)
	if err != nil {
		t.Fatalf("PackSourceTarZst allowlist: %v", err)
	}
	if _, _, err := BootstrapBaselineFromArchive(stateDir, "1.0.0", sha, archive); err != nil {
		t.Fatalf("BootstrapBaselineFromArchive: %v", err)
	}

	repo := workshopslot.RepoDir(stateDir)
	for _, want := range []string{
		"go.mod",
		"ui.go",
		"AGENTS.md",
		"locales/en.json",
		"vendor/tailscale.com/util/eventbus/assets/test.min.js.gz",
		".agents/skills/kong-playbooks/SKILL.md",
		".agents/skills/kong-playbooks/references/i18n.md",
	} {
		if _, err := os.Stat(filepath.Join(repo, want)); err != nil {
			t.Fatalf("expected allowlisted file %s: %v", want, err)
		}
	}
	for _, unwant := range []string{
		"resources/ignore.gz",
		"app-study",
		"app-study/demo.mov",
		"design",
		"design/reference/evidence/big.png",
		".impeccable",
		".impeccable/qa/Test.app/Info.plist",
		"docs",
		"docs/notes.md",
		".agents/.DS_Store",
	} {
		if _, err := os.Stat(filepath.Join(repo, unwant)); !os.IsNotExist(err) {
			t.Fatalf("expected non-allowlisted path %s to be excluded", unwant)
		}
	}

	// Single file exceeding 16 MiB must fail cleanly.
	hugePath := filepath.Join(src, "resources", "huge.bin")
	if err := os.MkdirAll(filepath.Dir(hugePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hugePath, make([]byte, MaxSingleSourceFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PackSourceTarZst(src, archive); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected single-file size limit error, got %v", err)
	}
}

func TestIsWorktreeDirtyMatchesWorktreeDiffSemantics(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	archive := filepath.Join(tmp, "v1.tar.zst")
	stateDir := filepath.Join(tmp, "state")

	writeTestRepoTree(t, src, map[string]string{
		"go.mod": "module example.com/kongtest\n\ngo 1.24\n",
		"ui.go":  "package main\n\nconst title = \"Kong\"\n",
	})
	sha, err := PackSourceTarZst(src, archive)
	if err != nil {
		t.Fatalf("PackSourceTarZst: %v", err)
	}
	if _, _, err := BootstrapBaselineFromArchive(stateDir, "1.0.0", sha, archive); err != nil {
		t.Fatalf("BootstrapBaselineFromArchive: %v", err)
	}

	dirty, err := IsWorktreeDirty(stateDir)
	if err != nil || dirty {
		t.Fatalf("expected clean repo, got dirty=%v err=%v", dirty, err)
	}

	// Ignored paths do not dirty the worktree.
	repo := workshopslot.RepoDir(stateDir)
	writeTestRepoTree(t, repo, map[string]string{
		".DS_Store":     "junk",
		"docs/notes.md": "ignored",
	})
	dirty, err = IsWorktreeDirty(stateDir)
	if err != nil || dirty {
		t.Fatalf("expected ignored files not to dirty repo, got dirty=%v err=%v", dirty, err)
	}

	// Modifying a tracked file makes it dirty.
	uiPath := filepath.Join(repo, "ui.go")
	origUI, err := os.ReadFile(uiPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(uiPath, []byte("package main\n\nconst title = \"Custom\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, err = IsWorktreeDirty(stateDir)
	if err != nil || !dirty {
		t.Fatalf("expected modified file to mark dirty, got dirty=%v err=%v", dirty, err)
	}
	if err := os.WriteFile(uiPath, origUI, 0o644); err != nil {
		t.Fatal(err)
	}

	// Adding an untracked file makes it dirty.
	extraPath := filepath.Join(repo, "extra.go")
	if err := os.WriteFile(extraPath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirty, err = IsWorktreeDirty(stateDir)
	if err != nil || !dirty {
		t.Fatalf("expected untracked file to mark dirty, got dirty=%v err=%v", dirty, err)
	}
	_ = os.Remove(extraPath)

	// Deleting a tracked file makes it dirty.
	if err := os.Remove(uiPath); err != nil {
		t.Fatal(err)
	}
	dirty, err = IsWorktreeDirty(stateDir)
	if err != nil || !dirty {
		t.Fatalf("expected deleted file to mark dirty, got dirty=%v err=%v", dirty, err)
	}
	if err := os.WriteFile(uiPath, origUI, 0o644); err != nil {
		t.Fatal(err)
	}

	// Modifying a forbidden file returns an error just like WorktreeDiff.
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module hacked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, err := IsWorktreeDirty(stateDir); err == nil || dirty {
		t.Fatalf("expected forbidden file error, got dirty=%v err=%v", dirty, err)
	}
}
