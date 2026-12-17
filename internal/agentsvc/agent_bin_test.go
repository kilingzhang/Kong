//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestVerifyUnpackedPackageSlowColdStartAndFailureDetail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	target := agentHostTarget()
	if target == "" {
		t.Skip("unsupported test platform")
	}

	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir, PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	writePackage := func(pkgDir, script string) {
		t.Helper()
		for _, sub := range []string{"bin", "codex-path"} {
			if err := os.MkdirAll(filepath.Join(pkgDir, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		manifest, _ := json.Marshal(codexPackageManifest{
			LayoutVersion: 1,
			Version:       "0.178.0",
			Target:        target,
			Entrypoint:    "bin/codex",
		})
		if err := os.WriteFile(filepath.Join(pkgDir, codexPackageManifestFile), manifest, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "bin", "codex"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "bin", "codex-code-mode-host"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pkgDir, "codex-path", "rg"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Cold-start > 2s (simulating macOS Gatekeeper / XProtect scan of 294MB binary) must pass.
	slowDir := filepath.Join(t.TempDir(), "slow")
	slowMarker := filepath.Join(slowDir, ".warmed")
	writePackage(slowDir, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  if [ ! -f \""+slowMarker+"\" ]; then touch \""+slowMarker+"\"; sleep 2.2; fi\n  echo \"codex-cli 0.178.0\"\n  exit 0\nfi\nexit 0\n")

	cand, err := svc.verifyUnpackedPackage(context.Background(), slowDir, "0.178.0", target, os.Environ())
	if err != nil || !cand.Valid || cand.VersionRaw != "0.178.0" {
		t.Fatalf("expected slow cold-start package to verify cleanly, got cand=%+v err=%v", cand, err)
	}

	// 2. Real verification failures must surface detailed error context instead of hiding it.
	failDir := filepath.Join(t.TempDir(), "fail")
	writePackage(failDir, "#!/bin/sh\necho \"Missing optional dependency @openai/codex-darwin-arm64\" >&2\nexit 1\n")

	_, failErr := svc.verifyUnpackedPackage(context.Background(), failDir, "0.178.0", target, os.Environ())
	if failErr == nil || !strings.Contains(failErr.Error(), "Missing optional dependency @openai/codex-darwin-arm64") {
		t.Fatalf("expected detailed stderr in verify_failed error, got %v", failErr)
	}
}

func TestProbeBinaryCachedDoesNotCacheFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	stateDir := t.TempDir()
	svc, err := New(Options{StateDir: stateDir, PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	bin := filepath.Join(dir, "codex")
	script := "#!/bin/sh\nif [ ! -f \"" + gate + "\" ]; then echo \"broken\" >&2; exit 1; fi\necho \"codex-cli 0.178.0\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, ok := svc.probeBinaryCached(context.Background(), bin, os.Environ(), false); ok {
		t.Fatal("expected initial probe to fail before gate file exists")
	}
	if err := os.WriteFile(gate, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Do not touch `bin` mtime/size: probe must re-run because failures are never cached.
	probe, ok := svc.probeBinaryCached(context.Background(), bin, os.Environ(), false)
	if !ok || !probe.Version.Known || probe.Version.Raw != "0.178.0" {
		t.Fatalf("expected probe retry to succeed without cache poisoning, got probe=%+v ok=%v", probe, ok)
	}
}

func TestCodexPackageUpdateWorkerVerifiesBrokenCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", binDir+":/usr/bin:/bin")

	codexBin := filepath.Join(binDir, "codex")
	if err := os.WriteFile(codexBin, []byte("#!/bin/sh\necho \"Missing optional dependency @openai/codex-darwin-arm64\" >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	npmBin := filepath.Join(binDir, "npm")
	if err := os.WriteFile(npmBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: filepath.Join(home, "state"), PurePATHOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	opID := svc.codex.bin.op.Begin("updating", "0.178.0", "npm install -g @openai/codex@latest", 0, nil)
	svc.runPackageUpdateWorker(ctx, opID, npmBin, []string{"install", "-g", "@openai/codex@latest"}, "npm install -g @openai/codex@latest", os.Environ(), codexBin)

	st := svc.ManagedProviderBinaryStatus(ctx)
	if st.ErrorKind != "verify_failed" || !strings.Contains(st.ErrorDetail, "Missing optional dependency @openai/codex-darwin-arm64") {
		t.Fatalf("expected verify_failed when npm exited 0 with broken codex, got kind=%q detail=%q", st.ErrorKind, st.ErrorDetail)
	}
}
