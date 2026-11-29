package creation

import (
	"context"
	"crypto/sha256"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testHostKey() []byte {
	sum := sha256.Sum256([]byte("kong-creation-unit-test-host-key"))
	return sum[:]
}

func TestExtractMachOCDHashMatchesCodesign(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("Mach-O CDHash extraction is darwin-only")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gotCDHash, err := workshopslot.ExtractMachOCDHash(exe)
	if err != nil {
		t.Fatalf("ExtractMachOCDHash(%s): %v", exe, err)
	}
	if len(gotCDHash) != 40 {
		t.Fatalf("expected 40-char CDHash, got %q", gotCDHash)
	}

	if cs, err := exec.LookPath("codesign"); err == nil {
		out, err := exec.Command(cs, "-dvv", exe).CombinedOutput()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if strings.HasPrefix(line, "CDHash=") {
					want := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "CDHash=")))
					if gotCDHash != want {
						t.Fatalf("CDHash mismatch: ExtractMachOCDHash=%s codesign=%s", gotCDHash, want)
					}
					return
				}
			}
		}
	}
}

func TestWriteSysrootAndCCWrap(t *testing.T) {
	tmp := t.TempDir()
	tcDir := filepath.Join(tmp, "toolchain")
	wrapPath, err := WriteSysrootAndCCWrap(tcDir)
	if err != nil {
		t.Fatalf("WriteSysrootAndCCWrap: %v", err)
	}
	info, err := os.Stat(wrapPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0111 == 0 {
		t.Fatalf("expected executable cc-wrap, mode=%v", info.Mode())
	}
	wrapBytes, _ := os.ReadFile(wrapPath)
	if strings.Contains(string(wrapBytes), "/Applications/Xcode.app") {
		t.Fatalf("cc-wrap must not depend on Xcode.app:\n%s", wrapBytes)
	}

	requiredTBDs := []string{
		"usr/lib/libresolv.tbd",
		"System/Library/Frameworks/CoreFoundation.framework/CoreFoundation.tbd",
		"System/Library/Frameworks/Security.framework/Security.tbd",
	}
	for _, rel := range requiredTBDs {
		p := filepath.Join(tcDir, "sysroot", filepath.FromSlash(rel))
		data, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(data), "--- !tapi-tbd") {
			t.Fatalf("missing or invalid .tbd %s: err=%v", p, err)
		}
	}
}

func TestPromotePendingWithCanaryAndRollback(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Mach-O pending verification requires darwin executable fixture")
	}
	stateDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cdhash, err := workshopslot.ExtractMachOCDHash(exe)
	if err != nil {
		t.Fatal(err)
	}

	stagePending := func(buildID string, serverChanged bool) *kongproto.GateReceipt {
		pendingDir := workshopslot.SlotDir(stateDir, kongproto.SlotPending)
		if err := workshopslot.EnsurePrivateDir(pendingDir); err != nil {
			t.Fatal(err)
		}
		dylibPath := filepath.Join(pendingDir, "libKongCore.dylib")
		if data, rErr := os.ReadFile(exe); rErr != nil {
			t.Fatal(rErr)
		} else if err := os.WriteFile(dylibPath, data, 0700); err != nil {
			t.Fatal(err)
		}
		dylibSHA, err := workshopslot.FileSHA256(dylibPath)
		if err != nil {
			t.Fatal(err)
		}
		var serverSHA string
		if serverChanged {
			srvPath := filepath.Join(pendingDir, "kong")
			if err := os.WriteFile(srvPath, []byte("#!/bin/sh\necho ok\n"), 0700); err != nil {
				t.Fatal(err)
			}
			serverSHA, err = workshopslot.FileSHA256(srvPath)
			if err != nil {
				t.Fatal(err)
			}
		}
		rec := &kongproto.GateReceipt{
			V:             1,
			BuildID:       buildID,
			BaseVersion:   "1.2.3",
			SrcSHA256:     strings.Repeat("a", 64),
			DylibSHA256:   dylibSHA,
			DylibCDHash:   cdhash,
			ServerSHA:     serverSHA,
			ServerChanged: serverChanged,
			BundleID:      "app.kong",
			TeamID:        "TESTTEAM01",
			BuiltAt:       "2026-11-15T12:00:00Z",
		}
		if err := workshopslot.WriteJSONAtomic(filepath.Join(pendingDir, "receipt.json"), rec); err != nil {
			t.Fatal(err)
		}
		return rec
	}

	key := testHostKey()

	// Failed canary must abort promotion and leave slot-a absent and active.json untouched.
	stagePending("sd-fail", false)
	_, _, err = workshopslot.PromotePendingWithCanary(context.Background(), workshopslot.PromoteOptions{
		StateDir:   stateDir,
		HostKey:    key,
		ActiveSlot: kongproto.SlotFactory,
		CanaryRunner: func(context.Context, workshopslot.PromoteOptions, *kongproto.GateReceipt) (*workshopslot.CanaryReport, error) {
			return nil, errors.New("canary window crashed")
		},
	})
	if err == nil {
		t.Fatal("expected promotion to fail when canary fails")
	}
	if _, statErr := os.Stat(workshopslot.SlotDir(stateDir, kongproto.SlotA)); !os.IsNotExist(statErr) {
		t.Fatalf("slot-a must not exist after failed canary, statErr=%v", statErr)
	}

	// Passing canary promotes pending/ into inactive slot-a and signs manifest.json.
	stagePending("sd-pass-1", true)
	targetSlot, rec, err := workshopslot.PromotePendingWithCanary(context.Background(), workshopslot.PromoteOptions{
		StateDir:   stateDir,
		HostKey:    key,
		ActiveSlot: kongproto.SlotFactory,
		CanaryRunner: func(_ context.Context, opts workshopslot.PromoteOptions, r *kongproto.GateReceipt) (*workshopslot.CanaryReport, error) {
			// Verify pending manifest was already HMAC-signed before canary launch.
			var pm kongproto.Manifest
			if err := workshopslot.ReadJSONFile(filepath.Join(workshopslot.SlotDir(opts.StateDir, kongproto.SlotPending), "manifest.json"), &pm); err != nil {
				return nil, err
			}
			if !workshopslot.VerifyManifest(key, pm) || pm.Slot != kongproto.SlotPending {
				return nil, errors.New("pending manifest invalid before canary")
			}
			return &workshopslot.CanaryReport{OK: true, Slot: kongproto.SlotPending, CoreBuildID: r.BuildID, Windows: 1}, nil
		},
	})
	if err != nil {
		t.Fatalf("PromotePendingWithCanary failed: %v", err)
	}
	if targetSlot != kongproto.SlotA || rec.BuildID != "sd-pass-1" {
		t.Fatalf("unexpected promote result: slot=%q rec=%+v", targetSlot, rec)
	}
	if _, err := os.Stat(workshopslot.SlotDir(stateDir, kongproto.SlotPending)); !os.IsNotExist(err) {
		t.Fatalf("expected pending/ cleared after promotion")
	}

	var slotManifest kongproto.Manifest
	if err := workshopslot.ReadJSONFile(filepath.Join(workshopslot.SlotDir(stateDir, kongproto.SlotA), "manifest.json"), &slotManifest); err != nil {
		t.Fatal(err)
	}
	if !workshopslot.VerifyManifest(key, slotManifest) || slotManifest.Slot != kongproto.SlotA || slotManifest.BuildID != "sd-pass-1" || slotManifest.ServerSHA == "" {
		t.Fatalf("invalid promoted slot manifest: %+v", slotManifest)
	}

	if err := workshopslot.SetActiveSlot(stateDir, kongproto.SlotA, "creation_apply", "sd-pass-1"); err != nil {
		t.Fatalf("SetActiveSlot: %v", err)
	}
	active, err := workshopslot.ReadActiveSlotState(stateDir)
	if err != nil || active.ActiveSlot != kongproto.SlotA {
		t.Fatalf("unexpected active state: %+v err=%v", active, err)
	}

	// Next promotion while running slot-a must target slot-b cleanly.
	stagePending("sd-pass-2", false)
	nextSlot, _, err := workshopslot.PromotePendingWithCanary(context.Background(), workshopslot.PromoteOptions{
		StateDir:   stateDir,
		HostKey:    key,
		ActiveSlot: kongproto.SlotA,
		SkipCanary: true,
	})
	if err != nil {
		t.Fatalf("second promote failed: %v", err)
	}
	if nextSlot != kongproto.SlotB {
		t.Fatalf("expected inactive slot-b while active=slot-a, got %q", nextSlot)
	}
	if _, err := os.Stat(filepath.Join(workshopslot.SlotDir(stateDir, kongproto.SlotB), "kong")); !os.IsNotExist(err) {
		t.Fatalf("expected no kong in slot-b when ServerChanged=false")
	}
}

func TestZeroCLTI18nGenerateWithoutSwift(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping external toolchain compile in -short mode")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not found")
	}
	tmp := t.TempDir()
	mygoBin := filepath.Join(tmp, "mygo")
	buildCmd := exec.Command(goBin, "build", "-o", mygoBin, "github.com/egoist/mygo/cmd/mygo")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build mygo CLI: %v\n%s", err, out)
	}

	stateDir := filepath.Join(tmp, "state")
	repo := filepath.Join(tmp, "repo")
	writeTestRepoTree(t, repo, map[string]string{
		"go.mod": "module kong\n\ngo 1.24\n",
		"mygo.json": `{
  "name": "Kong",
  "identifier": "app.kong",
  "i18n": {"dir": "locales", "source": "en"}
}`,
		"internal/notices/swift/Package.swift": `// swift-tools-version: 6.0
import PackageDescription
let package = Package(name: "Notices")
`,
		"internal/notices/notices.go": "package notices\n",
		"locales/en.json": `{
  "appTitle": "Kong",
  "zeroCltCustomLabel": "Zero CLT Ready"
}`,
		"locales/zh-Hans.json": `{
  "appTitle": "Kong",
  "zeroCltCustomLabel": "无 CLT 就绪"
}`,
		"locales/catalog_gen.go": "package locales\n",
	})

	t.Setenv("DEVELOPER_DIR", "/nonexistent")
	tc := ResolvedToolchain{GoBin: goBin}
	out, err := syncLocalesCatalogGen(context.Background(), stateDir, repo, mygoBin, tc)
	if err != nil {
		t.Fatalf("syncLocalesCatalogGen failed under DEVELOPER_DIR=/nonexistent: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(repo, "locales", "catalog_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "ZeroCltCustomLabel") && !strings.Contains(string(got), "ZeroCLTCustomLabel") {
		t.Fatalf("expected generated accessor for zeroCltCustomLabel in catalog_gen.go:\n%s", got)
	}
}

func TestEnsureMygoBinPrefersToolchainCacheWhenVersionMatches(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module kong\n\ngo 1.27.3\n\nrequire github.com/egoist/mygo v0.9.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readRepoMygoVersion(repo); got != "v0.9.0" {
		t.Fatalf("readRepoMygoVersion = %q, want v0.9.0", got)
	}

	tcDir := filepath.Join(tmp, "toolchain")
	cachedBin := filepath.Join(tcDir, "bin", "mygo")
	if err := os.MkdirAll(filepath.Dir(cachedBin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachedBin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cachedBin+".version", []byte("v0.9.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tc := ResolvedToolchain{Dir: tcDir}
	if got := ensureMygoBin(context.Background(), stateDir, repo, filepath.Join(tmp, "empty-helpers"), tc, nil); got != cachedBin {
		t.Fatalf("ensureMygoBin = %q, want cached %q", got, cachedBin)
	}

	// HelpersDir/mygo takes precedence when explicitly present.
	helpersDir := filepath.Join(tmp, "helpers")
	if err := os.MkdirAll(helpersDir, 0o755); err != nil {
		t.Fatal(err)
	}
	helperBin := filepath.Join(helpersDir, "mygo")
	if err := os.WriteFile(helperBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ensureMygoBin(context.Background(), stateDir, repo, helpersDir, tc, nil); got != helperBin {
		t.Fatalf("ensureMygoBin = %q, want helper %q", got, helperBin)
	}
}

func TestQuoteGoEnvPathAndCoreLDFlags(t *testing.T) {
	t.Parallel()
	spaced := "/Users/example/Library/Application Support/Kong/creation/toolchain/cc-wrap"
	if got, want := quoteGoEnvPath(spaced), "'"+spaced+"'"; got != want {
		t.Fatalf("quoteGoEnvPath(%q) = %q, want %q", spaced, got, want)
	}
	plain := "/tmp/kong-creation/toolchain/cc-wrap"
	if got := quoteGoEnvPath(plain); got != plain {
		t.Fatalf("quoteGoEnvPath(%q) = %q, want unchanged", plain, got)
	}

	repo := t.TempDir()
	writeTestRepoTree(t, repo, map[string]string{
		"go.mod": "module kong\n\ngo 1.24\n\nrequire github.com/egoist/mygo v0.9.0\n",
		"mygo.json": `{
  "name": "Kong App",
  "identifier": "app.kong",
  "version": "0.2.2",
  "updates": {
    "publicKey": "pubKey123",
    "github": "example/kong-releases"
  }
}`,
	})

	got := buildCoreLDFlags(repo, "sd-test-1", "app.kong.custom", "0.2.3")
	for _, want := range []string{
		"-X main.CoreBuildID=sd-test-1",
		"-X github.com/egoist/mygo.production=1",
		"-X 'github.com/egoist/mygo.packageName=Kong App'",
		"-X github.com/egoist/mygo.packageVersion=0.2.3",
		"-X github.com/egoist/mygo.packageIdentifier=app.kong.custom",
		"-X github.com/egoist/mygo.packageUpdateFeed=https://github.com/example/kong-releases/releases/latest/download/update-darwin-arm64.json",
		"-X github.com/egoist/mygo.packageUpdateKey=pubKey123",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("buildCoreLDFlags missing %q in %q", want, got)
		}
	}
}

func TestRunVerifyAndBuildWithSpacedStateDir(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping external toolchain compile in -short mode")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("darwin c-shared Gate 2 test requires macOS")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go binary not found")
	}
	if _, err := os.Stat("/usr/bin/clang"); err != nil {
		t.Skip("/usr/bin/clang not found")
	}

	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "Library", "Application Support", "Kong Creation Test")
	srcStage := filepath.Join(tmp, "src-stage")
	writeTestRepoTree(t, srcStage, map[string]string{
		"go.mod":    "module kong\n\ngo 1.24\n",
		"mygo.json": `{"name":"Kong","identifier":"app.kong","version":"0.2.2"}`,
		"main.go": `package main

var CoreBuildID string

func main() {}
`,
		"cgo_export.go": `//go:build cgo

package main

import "C"

//export KongMain
func KongMain() int { return 0 }
`,
	})
	arcPath := filepath.Join(tmp, "src.tar.zst")
	if _, err := PackSourceTarZst(srcStage, arcPath); err != nil {
		t.Fatalf("PackSourceTarZst: %v", err)
	}
	if _, _, err := BootstrapBaselineFromArchive(stateDir, "0.2.2", "", arcPath); err != nil {
		t.Fatalf("BootstrapBaselineFromArchive: %v", err)
	}

	tcDir := workshopslot.ToolchainDir(stateDir)
	if err := workshopslot.EnsurePrivateDir(tcDir); err != nil {
		t.Fatal(err)
	}
	wrapPath := filepath.Join(tcDir, "cc-wrap")
	if err := workshopslot.WriteBytesAtomic(wrapPath, []byte("#!/bin/sh\nunset DEVELOPER_DIR\nexec /usr/bin/clang \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("KONG_CREATION_ALLOW_HOST_GO", "1")
	t.Setenv("PATH", filepath.Dir(goBin)+":/usr/bin:/bin")
	var progressPts []float64
	receipt, buildLog, err := RunVerifyAndBuild(context.Background(), VerifyBuildConfig{
		StateDir:      stateDir,
		BundleVersion: "0.2.2",
		BundleID:      "app.kong",
		TeamID:        "TESTTEAM01",
		BuildID:       "sd-space-test",
		SkipGate1Test: true,
		OnProgress: func(_ string, progress float64, _ string, _ string) {
			progressPts = append(progressPts, progress)
		},
	})
	if err != nil {
		t.Fatalf("RunVerifyAndBuild failed under spaced StateDir: %v\n%s", err, buildLog)
	}
	if receipt == nil || receipt.BuildID != "sd-space-test" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	if len(receipt.DylibCDHash) != 40 {
		t.Fatalf("expected 40-char DylibCDHash, got %q", receipt.DylibCDHash)
	}
	if len(progressPts) < 4 {
		t.Fatalf("expected streamed OnProgress milestones, got %v", progressPts)
	}
	for i := 1; i < len(progressPts); i++ {
		if progressPts[i] < progressPts[i-1] {
			t.Fatalf("OnProgress regressed at index %d: %v", i, progressPts)
		}
	}
	if last := progressPts[len(progressPts)-1]; last < 0.999 {
		t.Fatalf("expected final build progress == 1.0, got %.3f (%v)", last, progressPts)
	}
	dylibPath := filepath.Join(workshopslot.SlotDir(stateDir, kongproto.SlotPending), "libKongCore.dylib")
	if info, statErr := os.Stat(dylibPath); statErr != nil || info.IsDir() {
		t.Fatalf("expected pending dylib at %s, statErr=%v", dylibPath, statErr)
	}
}

func TestPlanGate1TestsIncrementalSelection(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	writeTestRepoTree(t, repo, map[string]string{
		"go.mod":                          "module kong\n\ngo 1.24\n",
		"creation_ui.go":                  "package main\n",
		"creation_test.go":                "package main\nimport \"testing\"\nfunc TestCreationAlpha(t *testing.T) {}\nfunc TestCreationBeta(t *testing.T) {}\n",
		"other_test.go":                   "package main\nimport \"testing\"\nfunc TestOtherSlow(t *testing.T) {}\n",
		"internal/creation/gates.go":      "package creation\n",
		"internal/creation/gates_test.go": "package creation\nimport \"testing\"\nfunc TestGateUnit(t *testing.T) {}\n",
		"internal/termsvc/service.go":     "package termsvc\n",
	})

	// 0 modified files -> skip full-repo test suite (static vet/i18n already covered).
	pEmpty := planGate1Tests(repo, nil, "")
	if !pEmpty.skip {
		t.Fatalf("expected empty changedFiles to skip tests, got %+v", pEmpty)
	}

	// Only internal/creation modified -> run ./internal/creation only.
	pInternal := planGate1Tests(repo, []string{"internal/creation/gates.go"}, "")
	if pInternal.skip || len(pInternal.packages) != 1 || pInternal.packages[0] != "./internal/creation" || pInternal.rootRegex != "" {
		t.Fatalf("unexpected plan for internal/creation change: %+v", pInternal)
	}

	// Root UI file modified -> targeted root test regex including matching creation_test.go + i18n smoke, excluding unrelated slow root tests.
	pRoot := planGate1Tests(repo, []string{"creation_ui.go"}, "")
	if pRoot.skip || len(pRoot.packages) != 0 {
		t.Fatalf("unexpected subpackages for root UI edit: %+v", pRoot)
	}
	if !strings.Contains(pRoot.rootRegex, "TestCreationAlpha") || !strings.Contains(pRoot.rootRegex, "TestCreationBeta") || strings.Contains(pRoot.rootRegex, "TestOtherSlow") {
		t.Fatalf("unexpected targeted root regex: %q", pRoot.rootRegex)
	}

	// Locales modified -> run root i18n/locale/catalog/shortcut regex.
	pLoc := planGate1Tests(repo, []string{"locales/zh-Hans.json"}, "")
	if pLoc.skip || !strings.Contains(pLoc.rootRegex, "TestI18n.*") || !strings.Contains(pLoc.rootRegex, "TestShortcut.*") {
		t.Fatalf("unexpected locale test plan: %+v", pLoc)
	}

	// Explicit TestPkgSpec overrides automatic selection.
	pExplicit := planGate1Tests(repo, nil, "./...")
	if pExplicit.skip || !pExplicit.explicit || len(pExplicit.packages) != 1 || pExplicit.packages[0] != "./..." {
		t.Fatalf("unexpected explicit test plan: %+v", pExplicit)
	}
}
