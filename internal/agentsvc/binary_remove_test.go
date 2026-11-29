//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeRemovalTestExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
}

func TestRemovalPlanForExternalCLIPackageManagers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	brewBin := filepath.Join(home, "homebrew", "bin", "brew")
	npmBin := filepath.Join(home, "npm-global", "bin", "npm")
	writeRemovalTestExecutable(t, brewBin, "#!/bin/sh\nexit 0\n")
	writeRemovalTestExecutable(t, npmBin, "#!/bin/sh\nexit 0\n")

	brewCand := extResolvedCandidate{
		Valid:    true,
		Source:   agentproto.BinarySourceHomebrew,
		RealPath: filepath.Join(home, "homebrew", "Caskroom", "codex", "0.170.0", "bin", "codex"),
	}
	brewPlan := removalPlanForExternalCLI(agentproto.EngineCodex, brewCand, nil, brewBin)
	if brewPlan.Bin != brewBin {
		t.Fatalf("homebrew removal bin = %q, want %q", brewPlan.Bin, brewBin)
	}
	if want := []string{"uninstall", "--cask", "codex"}; !slices.Equal(brewPlan.Args, want) {
		t.Fatalf("homebrew removal args = %v, want %v", brewPlan.Args, want)
	}
	if brewPlan.Command != "brew uninstall --cask codex" {
		t.Fatalf("homebrew removal command = %q", brewPlan.Command)
	}

	npmPrefix := filepath.Join(home, "npm-global")
	npmCand := extResolvedCandidate{
		Valid:      true,
		Source:     agentproto.BinarySourceNpm,
		RealPath:   filepath.Join(npmPrefix, "lib", "node_modules", "@openai", "codex", "bin", "codex.js"),
		NPMPackage: "@openai/codex",
		UpdateBin:  npmBin,
	}
	npmPlan := removalPlanForExternalCLI(agentproto.EngineCodex, npmCand, nil, "")
	if npmPlan.Bin != npmBin {
		t.Fatalf("npm removal bin = %q, want %q", npmPlan.Bin, npmBin)
	}
	if want := []string{"uninstall", "-g", "--prefix", npmPrefix, "@openai/codex"}; !slices.Equal(npmPlan.Args, want) {
		t.Fatalf("npm removal args = %v, want %v", npmPlan.Args, want)
	}
}

func TestRemovalPlanForNativeClaudeKeepsConfiguration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	executable := filepath.Join(home, ".local", "bin", "claude")
	realExecutable := filepath.Join(home, ".local", "share", "claude", "versions", "2.1.328", "claude")
	plan := removalPlanForExternalCLI(agentproto.EngineClaude, extResolvedCandidate{
		Valid:          true,
		Source:         agentproto.BinarySourceNative,
		ExecutablePath: executable,
		RealPath:       realExecutable,
	}, nil, "")

	if !plan.valid() {
		t.Fatal("expected native Claude removal plan")
	}
	want := []string{executable, filepath.Dir(realExecutable)}
	if !slices.Equal(plan.Paths, want) {
		t.Fatalf("native Claude removal paths = %v, want %v", plan.Paths, want)
	}
	configDir := filepath.Join(home, ".claude")
	for _, path := range plan.Paths {
		if isPathInsideDir(path, configDir) {
			t.Fatalf("removal plan touches configuration path %s", path)
		}
	}
}

func TestExternalCLIRemovalRefusesPathsOutsideHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	plan := removalPlanForExternalCLI(agentproto.EngineGrok, extResolvedCandidate{
		Valid:          true,
		Source:         agentproto.BinarySourceSystem,
		ExecutablePath: "/usr/local/bin/grok",
		RealPath:       "/usr/local/lib/grok",
	}, nil, "")
	if plan.valid() {
		t.Fatalf("expected outside-home removal plan to be rejected, got %+v", plan)
	}

	inside := filepath.Join(home, ".local", "bin", "agy")
	writeRemovalTestExecutable(t, inside, "#!/bin/sh\nexit 0\n")
	plan = removalPlanForExternalCLI(agentproto.EngineAntigravity, extResolvedCandidate{
		Valid:          true,
		Source:         agentproto.BinarySourceSystem,
		ExecutablePath: inside,
		RealPath:       inside,
	}, nil, "")
	if !plan.valid() || len(plan.Paths) != 1 || plan.Paths[0] != inside {
		t.Fatalf("expected user-local system CLI removal plan, got %+v", plan)
	}

	outside := t.TempDir()
	link := filepath.Join(home, "outside-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	plan = pathsRemovalPlan([]string{filepath.Join(link, "bin")})
	if plan.valid() {
		t.Fatalf("expected symlink escape removal plan to be rejected, got %+v", plan)
	}
}

func TestPathsRemovalPlanDeduplicatesResolvedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	subdir := filepath.Join(home, "actual")
	if err := os.MkdirAll(subdir, 0755); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(subdir, "pi")
	writeRemovalTestExecutable(t, executable, "#!/bin/sh\nexit 0\n")
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(subdir, alias); err != nil {
		t.Fatal(err)
	}
	plan := pathsRemovalPlan([]string{executable, filepath.Join(alias, "pi")})
	if len(plan.Paths) != 1 || plan.Paths[0] != executable {
		t.Fatalf("resolved duplicate paths were not deduplicated: %+v", plan)
	}
}

func TestUninstallNativeClaudeAndReloadStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable and symlink test")
	}
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	versionsDir := filepath.Join(home, ".local", "share", "claude", "versions")
	activeVersion := filepath.Join(versionsDir, "2.1.328")
	otherVersion := filepath.Join(versionsDir, "2.1.325")
	executable := filepath.Join(binDir, "claude")
	configFile := filepath.Join(home, ".claude", "settings.json")
	writeRemovalTestExecutable(t, activeVersion, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"2.1.328 (Claude Code)\"; fi\n")
	writeRemovalTestExecutable(t, otherVersion, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"2.1.325 (Claude Code)\"; fi\n")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(activeVersion, executable); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(configFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configFile, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", binDir+":/usr/bin:/bin")

	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	st, err := svc.ExternalCLIBinaryStatus(context.Background(), agentproto.EngineClaude)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || st.Source != agentproto.BinarySourceNative || !st.CanRemove {
		t.Fatalf("unexpected Claude state before removal: %+v", st)
	}
	if !strings.Contains(st.RemoveCommand, ".local/share/claude/versions/2.1.328") {
		t.Fatalf("removal command does not show native version path: %q (real=%q paths=%v)", st.RemoveCommand, st.RealExecutablePath, st.RemovePaths)
	}
	for _, path := range st.RemovePaths {
		if filepath.Clean(path) == filepath.Clean(versionsDir) {
			t.Fatalf("removal paths must not include the whole versions directory: %v", st.RemovePaths)
		}
	}

	final, err := svc.UninstallCLIRuntime(context.Background(), agentproto.EngineClaude)
	if err != nil {
		t.Fatalf("UninstallCLIRuntime: %v", err)
	}
	if final.Installed || final.CanRemove || final.Phase != agentproto.BinaryPhaseIdle {
		t.Fatalf("unexpected Claude state after removal: %+v", final)
	}
	if _, err := os.Stat(activeVersion); !os.IsNotExist(err) {
		t.Fatalf("active version still exists, err=%v", err)
	}
	if _, err := os.Stat(otherVersion); err != nil {
		t.Fatalf("older version should be preserved: %v", err)
	}
	if _, err := os.Stat(executable); !os.IsNotExist(err) {
		t.Fatalf("launcher symlink still exists, err=%v", err)
	}
	if _, err := os.Stat(configFile); err != nil {
		t.Fatalf("configuration file should be preserved: %v", err)
	}
}

func TestUninstallCodexHomebrewUsesDetectedPackageManager(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell package-manager test")
	}
	home := t.TempDir()
	prefix := filepath.Join(home, "homebrew")
	realExecutable := filepath.Join(prefix, "Caskroom", "codex", "0.170.0", "bin", "codex")
	executable := filepath.Join(prefix, "bin", "codex")
	brewBin := filepath.Join(prefix, "bin", "brew")
	writeRemovalTestExecutable(t, realExecutable, makeMockCodexScript("0.170.0", ""))
	if err := os.MkdirAll(filepath.Dir(executable), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realExecutable, executable); err != nil {
		t.Fatal(err)
	}
	writeRemovalTestExecutable(t, brewBin, `#!/bin/sh
prefix="$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)"
rm -f "$(dirname "$0")/codex"
rm -rf "$prefix/Caskroom/codex"
exit 0
`)
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Dir(executable)+":/usr/bin:/bin")

	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	st := svc.ManagedProviderBinaryStatus(context.Background())
	if !st.Installed || st.Source != agentproto.BinarySourceHomebrew || !st.CanRemove {
		t.Fatalf("unexpected Codex Homebrew state: %+v", st)
	}
	if st.RemoveCommand != "brew uninstall --cask codex" {
		t.Fatalf("unexpected Codex removal command: %q", st.RemoveCommand)
	}

	final, err := svc.UninstallCLIRuntime(context.Background(), agentproto.EngineCodex)
	if err != nil {
		t.Fatalf("UninstallCLIRuntime: %v", err)
	}
	if final.Installed || final.CanRemove || final.Phase != agentproto.BinaryPhaseIdle {
		t.Fatalf("unexpected Codex state after removal: %+v", final)
	}
}

func TestExternalCLIUninstallIgnoresOtherEngineActiveTurns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable and symlink test")
	}
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	grokHome := filepath.Join(home, ".grok")
	downloadPath := filepath.Join(grokHome, "downloads", "grok-1.0.88-macos-aarch64")
	grokHomeBin := filepath.Join(grokHome, "bin", "grok")
	executable := filepath.Join(binDir, "grok")
	writeRemovalTestExecutable(t, downloadPath, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"grok 1.0.88\"; fi\nexit 0\n")
	if err := os.MkdirAll(filepath.Dir(grokHomeBin), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(downloadPath, grokHomeBin); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(grokHomeBin, executable); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Dir(grokHomeBin)+":"+binDir+":/usr/bin:/bin")

	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	project, _, err := svc.AddProject("removal-test", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := svc.CreateSession(project.ID, "active codex turn", "", "")
	if err != nil {
		t.Fatal(err)
	}
	svc.turnRT.runtimeMu.Lock()
	svc.turnRT.activeTurnBySession[session.ID] = "turn-active"
	svc.turnRT.runtimeMu.Unlock()
	defer func() {
		svc.turnRT.runtimeMu.Lock()
		delete(svc.turnRT.activeTurnBySession, session.ID)
		svc.turnRT.runtimeMu.Unlock()
	}()

	if got := svc.activeTurnCountForEngine(agentproto.EngineCodex); got != 1 {
		t.Fatalf("Codex active turn count = %d, want 1", got)
	}
	if got := svc.activeTurnCountForEngine(agentproto.EngineGrok); got != 0 {
		t.Fatalf("Grok active turn count = %d, want 0", got)
	}

	st, err := svc.ExternalCLIBinaryStatus(context.Background(), agentproto.EngineGrok)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.CanRemove || st.ActiveSessionCount != 0 {
		t.Fatalf("unexpected Grok state with an active Codex turn: %+v", st)
	}

	final, err := svc.UninstallCLIRuntime(context.Background(), agentproto.EngineGrok)
	if err != nil {
		t.Fatalf("UninstallCLIRuntime: %v", err)
	}
	if final.Installed || final.CanRemove || final.Phase != agentproto.BinaryPhaseIdle {
		t.Fatalf("unexpected Grok state after removal: %+v", final)
	}
	for _, path := range []string{executable, grokHomeBin, downloadPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, err=%v", path, err)
		}
	}
}
