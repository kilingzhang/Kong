//go:build windows && (amd64 || arm64)

package wsfsmount

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestBundledWinFspMSIPathUsesLauncherEnv(t *testing.T) {
	msi := filepath.Join(t.TempDir(), "drivers", "winfsp", winfspMSIName)
	if err := os.MkdirAll(filepath.Dir(msi), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(msi, []byte("msi"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(kongproto.EnvWinFspMSIPath, msi)
	got, ok := bundledWinFspMSIPath()
	if !ok || got != msi {
		t.Fatalf("bundledWinFspMSIPath() = (%q, %v), want (%q, true)", got, ok, msi)
	}
}

func TestBundledWinFspMSIPathRejectsOtherFiles(t *testing.T) {
	other := filepath.Join(t.TempDir(), "other.msi")
	if err := os.WriteFile(other, []byte("msi"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(kongproto.EnvWinFspMSIPath, other)
	if got, ok := bundledWinFspMSIPath(); ok && got == other {
		t.Fatalf("env path with another file name must not be accepted: %q", got)
	}
}

func TestWinFspDLLCandidatesAreAbsoluteInstalledCopies(t *testing.T) {
	t.Setenv("ProgramFiles(x86)", `C:\Program Files (x86)`)
	t.Setenv("ProgramFiles", `C:\Program Files`)
	cands := winfspDLLCandidates()
	if len(cands) == 0 {
		t.Fatal("expected at least the Program Files candidates")
	}
	for _, cand := range cands {
		if !filepath.IsAbs(cand) {
			t.Fatalf("candidate %q must be absolute so a stray DLL on PATH is never loaded", cand)
		}
		if !strings.EqualFold(filepath.Base(cand), winfspDLLName()) {
			t.Fatalf("candidate %q is not %s", cand, winfspDLLName())
		}
	}
}

// A start that fails must come back as an error even when the last error
// says nothing: a setup taken for started would leave its button waiting.
func TestShellOpenReportsAStartThatFailed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.msi")
	err := shellOpen("open", missing, "")
	if err == nil {
		t.Fatalf("starting %q was taken for started", missing)
	}
	if errors.Is(err, ErrMountSetupCanceled) {
		t.Fatalf("a missing file is not a prompt the user turned down: %v", err)
	}
	t.Logf("a start that failed is reported as: %v", err)
}
