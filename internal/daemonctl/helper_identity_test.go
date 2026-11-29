//go:build !ios && !android

package daemonctl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeHelperApp(t *testing.T) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Kong Server.app")
	exe := filepath.Join(app, "Contents", "MacOS", "kong")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return app
}

const goodHelperIdentity = `
Executable=/tmp/Kong Server.app/Contents/MacOS/kong
Identifier=app.kong.server
Format=app bundle with Mach-O universal (arm64 x86_64)
CodeDirectory v=20500 size=123 flags=0x10000(runtime) hashes=1+7 location=embedded
Authority=Developer ID Application: Example Developer (SD58V5WA54)
Authority=Developer ID Certification Authority
Authority=Apple Root CA
Timestamp=Nov 19, 2026 at 10:00:00
TeamIdentifier=SD58V5WA54
Runtime Version=13.0.0
designated => identifier "app.kong.server" and anchor apple generic and certificate leaf[subject.OU] = "SD58V5WA54"
`

func withIdentityRunner(t *testing.T, out string, descErr error) {
	t.Helper()
	prev := remoteHostCodesignRunner
	t.Cleanup(func() { remoteHostCodesignRunner = prev })
	remoteHostCodesignRunner = func(args ...string) (string, error) {
		for _, a := range args {
			if a == "--verbose=4" {
				return out, descErr
			}
		}
		return "", nil
	}
}

func TestVerifyRemoteHostHelperIdentity(t *testing.T) {
	reqs := RemoteHostHelperRequirements{BundleID: "app.kong.server", TeamID: "SD58V5WA54", Requirement: "app.kong.server"}
	t.Run("accepts signed developer id helper", func(t *testing.T) {
		withIdentityRunner(t, goodHelperIdentity, nil)
		if err := verifyRemoteHostHelperIdentity(fakeHelperApp(t), reqs); err != nil {
			t.Fatalf("want accept, got %v", err)
		}
	})
	t.Run("rejects wrong team", func(t *testing.T) {
		withIdentityRunner(t, goodHelperIdentity, nil)
		bad := reqs
		bad.TeamID = "OTHERTEAM1"
		if err := verifyRemoteHostHelperIdentity(fakeHelperApp(t), bad); err == nil {
			t.Fatal("want rejection")
		}
	})
	t.Run("rejects missing hardened runtime", func(t *testing.T) {
		withIdentityRunner(t, strings.Replace(goodHelperIdentity, "flags=0x10000(runtime)", "flags=0x0(none)", 1), nil)
		noAuthority := strings.ReplaceAll(goodHelperIdentity, "Authority=Developer ID Application: Example Developer (SD58V5WA54)\n", "")
		withIdentityRunner(t, strings.Replace(noAuthority, "flags=0x10000(runtime)", "flags=0x0(none)", 1), nil)
		if err := verifyRemoteHostHelperIdentity(fakeHelperApp(t), reqs); err == nil {
			t.Fatal("want rejection")
		}
	})
	t.Run("rejects ad-hoc identity", func(t *testing.T) {
		adhoc := strings.ReplaceAll(goodHelperIdentity, "Authority=Developer ID Application: Example Developer (SD58V5WA54)\n", "")
		adhoc = strings.ReplaceAll(adhoc, "Signature=adhoc\n", "")
		adhoc = strings.ReplaceAll(adhoc, "TeamIdentifier=SD58V5WA54", "TeamIdentifier=not set")
		withIdentityRunner(t, adhoc, nil)
		if err := verifyRemoteHostHelperIdentity(fakeHelperApp(t), reqs); err == nil {
			t.Fatal("want rejection")
		}
	})
	t.Run("rejects missing timestamp", func(t *testing.T) {
		noTS := strings.Replace(goodHelperIdentity, "Timestamp=Nov 19, 2026 at 10:00:00", "Timestamp=none", 1)
		withIdentityRunner(t, noTS, nil)
		if err := verifyRemoteHostHelperIdentity(fakeHelperApp(t), reqs); err == nil {
			t.Fatal("want rejection")
		}
	})
	t.Run("rejects missing executable", func(t *testing.T) {
		withIdentityRunner(t, goodHelperIdentity, nil)
		if err := verifyRemoteHostHelperIdentity(filepath.Join(t.TempDir(), "missing.app"), reqs); err == nil {
			t.Fatal("want rejection")
		}
	})
}

func TestRemoteHostHasHardenedRuntimeRequiresFlag(t *testing.T) {
	ident := parseRemoteHostHelperIdentity(strings.Replace(goodHelperIdentity, "flags=0x10000(runtime)", "flags=0x0(none)", 1))
	if len(ident.Authorities) == 0 {
		t.Fatal("fixture lost its Developer ID authority")
	}
	if remoteHostHasHardenedRuntime(ident) {
		t.Fatal("a Developer ID certificate alone must not satisfy hardened runtime")
	}
	ident = parseRemoteHostHelperIdentity(goodHelperIdentity)
	if !remoteHostHasHardenedRuntime(ident) {
		t.Fatal("runtime flag should satisfy hardened runtime")
	}
}

func verifyRemoteHostHelperIdentity(appPath string, reqs RemoteHostHelperRequirements) error {
	appPath = strings.TrimSpace(appPath)
	if appPath == "" {
		return fmt.Errorf("%w: empty helper path", errRemoteHostHelperIdentity)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "MacOS", "kong")); err != nil {
		return fmt.Errorf("%w: helper executable missing: %v", errRemoteHostHelperIdentity, err)
	}
	ident, err := describeRemoteHostHelper(appPath)
	if err != nil {
		return err
	}
	return checkRemoteHostHelperIdentity(ident, reqs)
}
