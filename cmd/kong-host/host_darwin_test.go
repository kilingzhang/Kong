//go:build darwin && !ios

package konghost_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testManifest struct {
	V           int    `json:"v"`
	Slot        string `json:"slot"`
	BuildID     string `json:"build_id"`
	BaseVersion string `json:"base_version"`
	SrcSHA256   string `json:"src_sha256"`
	DylibSHA256 string `json:"dylib_sha256"`
	DylibCDHash string `json:"dylib_cdhash"`
	ServerSHA   string `json:"server_sha256"`
	BundleID    string `json:"bundle_id"`
	TeamID      string `json:"team_id"`
	HMACSHA256  string `json:"hmac_sha256"`
}

func sha256FileHex(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func signTestManifest(key []byte, m *testManifest) {
	canonical := fmt.Sprintf("%d\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%s",
		m.V, m.Slot, m.BuildID, m.BaseVersion, m.SrcSHA256, m.DylibSHA256, m.DylibCDHash, m.ServerSHA, m.BundleID, m.TeamID)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonical))
	m.HMACSHA256 = hex.EncodeToString(mac.Sum(nil))
}

func compileTestDylib(t *testing.T, outPath, tag string) {
	t.Helper()
	src := fmt.Sprintf(`#include <stdio.h>
#include <stdlib.h>
#include <pthread.h>
int KongMain(int argc, char *argv[]) {
	printf("LOADED=%s SLOT=%%s REASON=%%s UPGRADED=%%s SERVER=%%s MAIN_THREAD=%%d ARGC=%%d\n",
		getenv("KONG_ACTIVE_SLOT") ?: "",
		getenv("KONG_BOOT_FALLBACK_REASON") ?: "",
		getenv("KONG_UPGRADED_FROM_SLOT") ?: "",
		getenv("KONG_SERVER_BIN") ?: "",
		pthread_main_np(),
		argc);
	return 0;
}
`, tag)
	cmd := exec.Command("/usr/bin/clang", "-dynamiclib", "-x", "c", "-o", outPath, "-")
	cmd.Stdin = strings.NewReader(src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clang mock dylib failed: %v: %s", err, out)
	}
}

type hostFixture struct {
	bundleApp  string
	hostExe    string
	stateDir   string
	key        []byte
	keyHex     string
	dylibCache map[string][]byte
}

func (f hostFixture) rootDir() string {
	return filepath.Join(f.stateDir, "creation")
}

func buildHostFixture(t *testing.T, srcSHA string) hostFixture {
	t.Helper()
	if err := exec.Command("/usr/bin/clang", "--version").Run(); err != nil {
		t.Skipf("skipping Objective-C host compile test without Apple CLT clang: %v", err)
	}
	root := t.TempDir()
	appDir := filepath.Join(root, "MockKong.app")
	contents := filepath.Join(appDir, "Contents")
	for _, d := range []string{"MacOS", "Frameworks", "Helpers"} {
		if err := os.MkdirAll(filepath.Join(contents, d), 0755); err != nil {
			t.Fatal(err)
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>app.kong.test</string>
<key>CFBundleShortVersionString</key><string>0.2.0</string>
<key>KongSourceSHA256</key><string>%s</string>
</dict></plist>
`, srcSHA)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	compileTestDylib(t, filepath.Join(contents, "Frameworks", "libKongCore.dylib"), "FACTORY")

	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := os.WriteFile(serverBin, []byte("#!/bin/sh\necho \"CLI_SERVER ARG1=$1 ENV_SERVER=$KONG_SERVER_BIN NOFILE=$(ulimit -Sn)/$(ulimit -Hn)\"\n"), 0755); err != nil {
		t.Fatal(err)
	}

	hostExe := filepath.Join(contents, "MacOS", "Kong")
	mainM := filepath.Join("src", "main.m")
	cmd := exec.Command("/usr/bin/clang", "-fobjc-arc", "-O2", "-DKONG_HOST_TEST_KEY_ENV=1",
		"-framework", "Foundation", "-framework", "Security", "-framework", "CoreGraphics",
		"-o", hostExe, mainM)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clang kong-host failed: %v: %s", err, out)
	}

	key := bytes.Repeat([]byte{0x42}, 32)
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(filepath.Join(stateDir, "creation", "builds"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(stateDir, "creation"), 0700)
	_ = os.Chmod(filepath.Join(stateDir, "creation", "builds"), 0700)
	return hostFixture{
		bundleApp:  appDir,
		hostExe:    hostExe,
		stateDir:   stateDir,
		key:        key,
		keyHex:     hex.EncodeToString(key),
		dylibCache: make(map[string][]byte),
	}
}

func (f hostFixture) writeSlot(t *testing.T, slot, tag, baseVer, srcSHA string, withServer bool) string {
	t.Helper()
	slotDir := filepath.Join(f.rootDir(), "builds", slot)
	if err := os.MkdirAll(slotDir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(slotDir, 0700)
	dylibPath := filepath.Join(slotDir, "libKongCore.dylib")
	// Remove any existing symlink or xattr-tagged file so os.WriteFile never writes through a symlink (Case 6 -> 7).
	_ = os.Remove(dylibPath)
	if cached, ok := f.dylibCache[tag]; ok {
		if err := os.WriteFile(dylibPath, cached, 0755); err != nil {
			t.Fatal(err)
		}
	} else {
		compileTestDylib(t, dylibPath, tag)
		data, err := os.ReadFile(dylibPath)
		if err != nil {
			t.Fatal(err)
		}
		f.dylibCache[tag] = data
	}
	var serverSHA string
	if withServer {
		srvPath := filepath.Join(slotDir, "kong")
		if err := os.WriteFile(srvPath, []byte("#!/bin/sh\necho \"SLOT_SERVER="+tag+" ARG1=$1\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		serverSHA = sha256FileHex(t, srvPath)
	}
	m := testManifest{
		V:           1,
		Slot:        slot,
		BuildID:     "build-" + tag,
		BaseVersion: baseVer,
		SrcSHA256:   srcSHA,
		DylibSHA256: sha256FileHex(t, dylibPath),
		ServerSHA:   serverSHA,
		BundleID:    "app.kong.test",
	}
	signTestManifest(f.key, &m)
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(slotDir, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return slotDir
}

func (f hostFixture) run(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(f.hostExe, args...)
	cmd.Env = append(os.Environ(),
		"KONG_STATE_DIR="+f.stateDir,
		"KONG_CREATION_TEST_HOST_KEY_HEX="+f.keyHex,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("host run %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestKongHostSlotVerificationAndFallbacks(t *testing.T) {
	const srcSHA = "deadbeefcafebabe000000000000000000000000000000000000000000000001"
	f := buildHostFixture(t, srcSHA)

	// 1. CLI fast path to factory helper kong (server, creation, inspect).
	if out := f.run(t, "server", "status"); !strings.Contains(out, "CLI_SERVER ARG1=server") {
		t.Fatalf("CLI fast path failed: %q", out)
	}
	if out := f.run(t, "creation", "status"); !strings.Contains(out, "CLI_SERVER ARG1=creation") {
		t.Fatalf("CLI creation fast path failed: %q", out)
	}
	if out := f.run(t, "inspect", "status"); !strings.Contains(out, "CLI_SERVER ARG1=inspect") {
		t.Fatalf("CLI inspect fast path failed: %q", out)
	}

	// 2. Valid slot-a with paired kong loads on main thread.
	slotADir := f.writeSlot(t, "slot-a", "SLOTA", "0.2.0", srcSHA, true)
	activePath := filepath.Join(f.rootDir(), "active.json")
	if err := os.WriteFile(activePath, []byte(`{"active_slot":"slot-a"}`), 0600); err != nil {
		t.Fatal(err)
	}
	out := f.run(t)
	if !strings.Contains(out, "LOADED=SLOTA SLOT=slot-a REASON= UPGRADED= ") || !strings.Contains(out, "MAIN_THREAD=1") {
		t.Fatalf("valid slot-a failed: %q", out)
	}
	// Clean sentinel between normal tests.
	sentinelPath := filepath.Join(f.rootDir(), "boot_sentinel.json")
	_ = os.Remove(sentinelPath)

	// 3. CLI fast path with verified slot-a dispatches to slot-a/kong.
	if cliOut := f.run(t, "server", "status"); !strings.Contains(cliOut, "SLOT_SERVER=SLOTA ARG1=server") {
		t.Fatalf("slot CLI dispatch failed: %q", cliOut)
	}

	// 4. --slot=pending rejected without --canary, accepted with --canary.
	_ = f.writeSlot(t, "pending", "PENDING", "0.2.0", srcSHA, false)
	if out := f.run(t, "--slot=pending"); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=pending_requires_canary") {
		t.Fatalf("--slot=pending without --canary was not blocked: %q", out)
	}
	if out := f.run(t, "--slot=pending", "--canary"); !strings.Contains(out, "LOADED=PENDING SLOT=pending REASON=") {
		t.Fatalf("--slot=pending --canary failed: %q", out)
	}

	// 5. Tampered dylib falls back to factory.
	if err := os.WriteFile(filepath.Join(slotADir, "libKongCore.dylib"), []byte("tampered"), 0700); err != nil {
		t.Fatal(err)
	}
	if out := f.run(t, "--slot=slot-a"); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=verify_failed_dylib") {
		t.Fatalf("tampered dylib did not fall back: %q", out)
	}
	_ = os.Remove(sentinelPath)

	// 6. Symlink dylib rejected by O_NOFOLLOW/lstat.
	slotBDir := f.writeSlot(t, "slot-b", "SLOTB", "0.2.0", srcSHA, false)
	dylibB := filepath.Join(slotBDir, "libKongCore.dylib")
	_ = os.Remove(dylibB)
	if err := os.Symlink(filepath.Join(f.bundleApp, "Contents", "Frameworks", "libKongCore.dylib"), dylibB); err != nil {
		t.Fatal(err)
	}
	if out := f.run(t, "--slot=slot-b"); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=verify_failed_") {
		t.Fatalf("symlink dylib was accepted: %q", out)
	}
	_ = os.Remove(sentinelPath)

	// 7. Quarantine xattr rejected.
	slotBDir = f.writeSlot(t, "slot-b", "SLOTB", "0.2.0", srcSHA, false)
	if err := exec.Command("/usr/bin/xattr", "-w", "com.apple.quarantine", "0081;00000000;Safari;", filepath.Join(slotBDir, "libKongCore.dylib")).Run(); err != nil {
		t.Fatal(err)
	}
	if out := f.run(t, "--slot=slot-b"); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=verify_failed_dylib") {
		t.Fatalf("quarantined dylib was accepted: %q", out)
	}
	_ = os.Remove(sentinelPath)

	// 8. Permissive 0755 dir rejected.
	slotBDir = f.writeSlot(t, "slot-b", "SLOTB", "0.2.0", srcSHA, false)
	_ = os.Chmod(slotBDir, 0755)
	if out := f.run(t, "--slot=slot-b"); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=verify_failed_dir_perms") {
		t.Fatalf("world/group-readable 0755 slot dir was accepted: %q", out)
	}
	_ = os.Chmod(slotBDir, 0700)
	_ = os.Remove(sentinelPath)

	// 9. Boot Sentinel attempts >= 2 triggers crash-loop fallback to factory.
	if err := os.WriteFile(sentinelPath, []byte(`{"slot":"slot-b","attempts":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	if out := f.run(t, "--slot=slot-b"); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=boot_crash_loop") {
		t.Fatalf("boot sentinel did not trigger factory fallback: %q", out)
	}
	_ = os.Remove(sentinelPath)

	// 10. Official upgrade mismatch (base_version/src_sha256) triggers 0.1s factory fallback + upgrade metadata.
	_ = f.writeSlot(t, "slot-a", "SLOTB", "0.1.0", "oldhash", false)
	if err := os.WriteFile(activePath, []byte(`{"active_slot":"slot-a"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if out := f.run(t); !strings.Contains(out, "LOADED=FACTORY SLOT=factory REASON=official_upgrade:0.1.0->0.2.0 UPGRADED=slot-a") {
		t.Fatalf("official upgrade did not fall back with metadata: %q", out)
	}
}

func compileKeychainFactoryDylib(t *testing.T, outPath string) {
	t.Helper()
	src := `#import <Foundation/Foundation.h>
#import <Security/Security.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static NSData *decodeHexBytes(NSString *hex) {
	if (hex.length != 64) { return nil; }
	NSMutableData *out = [NSMutableData dataWithLength:32];
	uint8_t *dst = (uint8_t *)out.mutableBytes;
	const char *s = hex.UTF8String;
	for (size_t i = 0; i < 32; i++) {
		unsigned int v = 0;
		if (sscanf(s + i * 2, "%02x", &v) != 1) { return nil; }
		dst[i] = (uint8_t)v;
	}
	return out;
}

int KongMain(int argc, char *argv[]) {
	@autoreleasepool {
		NSString *acct = nil;
		NSString *seedHex = nil;
		BOOL delKey = NO;
		for (int i = 1; i < argc; i++) {
			NSString *a = [NSString stringWithUTF8String:argv[i]];
			if ([a hasPrefix:@"--seed-account="]) {
				acct = [a substringFromIndex:15];
			} else if ([a hasPrefix:@"--seed-key="]) {
				seedHex = [a substringFromIndex:11];
			} else if ([a isEqualToString:@"--delete-key"]) {
				delKey = YES;
			}
		}
		if ((seedHex != nil || delKey) && acct.length > 0) {
			NSDictionary *base = @{
				(__bridge id)kSecClass: (__bridge id)kSecClassGenericPassword,
				(__bridge id)kSecAttrService: @"com.kong.creation.hostkey",
				(__bridge id)kSecAttrAccount: acct,
			};
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
			SecKeychainSetUserInteractionAllowed(FALSE);
#pragma clang diagnostic pop
			SecItemDelete((__bridge CFDictionaryRef)base);
			if (delKey && seedHex == nil) {
				printf("DELETE_STATUS=0\n");
				return 0;
			}
			NSData *val = decodeHexBytes(seedHex);
			if (val == nil) { return 2; }
			NSMutableDictionary *add = [base mutableCopy];
			add[(__bridge id)kSecValueData] = val;
			OSStatus st = SecItemAdd((__bridge CFDictionaryRef)add, NULL);
			printf("SEED_STATUS=%d\n", (int)st);
			return st == errSecSuccess ? 0 : 1;
		}
		printf("LOADED=FACTORY SLOT=%s REASON=%s\n",
			getenv("KONG_ACTIVE_SLOT") ?: "",
			getenv("KONG_BOOT_FALLBACK_REASON") ?: "");
		return 0;
	}
}
`
	cmd := exec.Command("/usr/bin/clang", "-dynamiclib", "-fobjc-arc", "-framework", "Foundation", "-framework", "Security", "-x", "objective-c", "-o", outPath, "-")
	cmd.Stdin = strings.NewReader(src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clang objc factory dylib failed: %v: %s", err, out)
	}
}

func TestKongHostSignedDeveloperIDReadsLoginKeychain(t *testing.T) {
	signingIdentity := os.Getenv("KONG_SIGN_IDENTITY")
	teamID := os.Getenv("KONG_TEAM_ID")
	if signingIdentity == "" || teamID == "" {
		t.Skip("KONG_SIGN_IDENTITY and KONG_TEAM_ID are required for the Developer ID host keychain test")
	}
	const srcSHA = "deadbeefcafebabe000000000000000000000000000000000000000000000002"

	idOut, err := exec.Command("/usr/bin/security", "find-identity", "-v", "-p", "codesigning").CombinedOutput()
	if err != nil || !strings.Contains(string(idOut), signingIdentity) {
		t.Skipf("Developer ID signing identity not available: %v", err)
	}
	if err := exec.Command("/usr/bin/clang", "--version").Run(); err != nil {
		t.Skipf("Apple clang not available: %v", err)
	}

	root := t.TempDir()
	appDir := filepath.Join(root, "SignedKongHost.app")
	contents := filepath.Join(appDir, "Contents")
	for _, d := range []string{"MacOS", "Frameworks", "Helpers"} {
		if err := os.MkdirAll(filepath.Join(contents, d), 0755); err != nil {
			t.Fatal(err)
		}
	}

	sum := sha256.Sum256([]byte(t.TempDir()))
	bundleID := "app.kong.hostkeytest." + hex.EncodeToString(sum[:6])
	key := sha256.Sum256([]byte("hmac-key-" + bundleID))
	keyHex := hex.EncodeToString(key[:])

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Kong</string>
<key>CFBundleIdentifier</key><string>%s</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>0.2.2</string>
<key>KongSourceSHA256</key><string>%s</string>
<key>KongTeamID</key><string>%s</string>
</dict></plist>
`, bundleID, srcSHA, teamID)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0644); err != nil {
		t.Fatal(err)
	}
	factoryDylib := filepath.Join(contents, "Frameworks", "libKongCore.dylib")
	compileKeychainFactoryDylib(t, factoryDylib)
	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := os.WriteFile(serverBin, []byte("#!/bin/sh\necho ok\n"), 0755); err != nil {
		t.Fatal(err)
	}

	// Compile production kong-host (NO -DKONG_HOST_TEST_KEY_ENV=1) and sign with Developer ID + entitlements.
	hostExe := filepath.Join(contents, "MacOS", "Kong")
	compileCmd := exec.Command("/usr/bin/clang", "-arch", "arm64", "-fobjc-arc", "-O2",
		"-framework", "Foundation", "-framework", "Security", "-framework", "CoreGraphics",
		"-o", hostExe, filepath.Join("src", "main.m"))
	if out, err := compileCmd.CombinedOutput(); err != nil {
		t.Fatalf("clang production kong-host failed: %v: %s", err, out)
	}
	for _, target := range []string{factoryDylib, serverBin} {
		if out, err := exec.Command("/usr/bin/codesign", "--force", "--options", "runtime", "--sign", signingIdentity, target).CombinedOutput(); err != nil {
			t.Fatalf("codesign %s: %v: %s", target, err, out)
		}
	}
	for _, target := range []string{hostExe, appDir} {
		if out, err := exec.Command("/usr/bin/codesign", "--force", "--options", "runtime", "--entitlements", "entitlements.plist", "--sign", signingIdentity, target).CombinedOutput(); err != nil {
			t.Fatalf("codesign %s: %v: %s", target, err, out)
		}
	}

	stateDir := filepath.Join(root, "state")
	pendingDir := filepath.Join(stateDir, "creation", "builds", "pending")
	if err := os.MkdirAll(pendingDir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(stateDir, "creation"), 0700)
	_ = os.Chmod(filepath.Join(stateDir, "creation", "builds"), 0700)

	pendingDylib := filepath.Join(pendingDir, "libKongCore.dylib")
	compileTestDylib(t, pendingDylib, "PENDING_SIGNED")
	cdOut, cdErr := exec.Command("/usr/bin/codesign", "-dvvv", pendingDylib).CombinedOutput()
	if cdErr != nil {
		t.Fatalf("codesign -dvvv %s: %v: %s", pendingDylib, cdErr, cdOut)
	}
	cdhash := ""
	for _, line := range strings.Split(string(cdOut), "\n") {
		if strings.HasPrefix(line, "CDHash=") {
			cdhash = strings.TrimSpace(strings.TrimPrefix(line, "CDHash="))
			break
		}
	}
	if len(cdhash) != 40 {
		t.Fatalf("missing pending CDHash in codesign output:\n%s", cdOut)
	}

	m := testManifest{
		V:           1,
		Slot:        "pending",
		BuildID:     "sd-20261116-061415-deadbeef",
		BaseVersion: "0.2.2",
		SrcSHA256:   srcSHA,
		DylibSHA256: sha256FileHex(t, pendingDylib),
		DylibCDHash: cdhash,
		BundleID:    bundleID,
		TeamID:      teamID,
	}
	signTestManifest(key[:], &m)
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(pendingDir, "manifest.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}

	runTimed := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, hostExe, args...)
		cmd.Env = append(os.Environ(), "KONG_STATE_DIR="+stateDir)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Cleanup(func() {
		_, _ = runTimed("--delete-key", "--seed-account="+bundleID)
		_ = exec.Command("/usr/bin/security", "delete-generic-password", "-s", "com.kong.creation.hostkey", "-a", bundleID).Run()
	})

	// 1. Missing key must fail fast with verify_failed_host_key (never block on Keychain UI).
	outMissing, errMissing := runTimed("--slot=pending", "--canary")
	if errMissing != nil {
		t.Fatalf("signed production kong-host failed before seeding key: %v\n%s", errMissing, outMissing)
	}
	if !strings.Contains(outMissing, "LOADED=FACTORY SLOT=factory REASON=verify_failed_host_key") {
		t.Fatalf("expected immediate factory fallback without key, got %q", outMissing)
	}

	// 2. Seed Login Keychain item using SecItemAdd inside the signed binary itself (same partition as mygo.Secrets).
	seedOut, seedErr := runTimed("--seed-account="+bundleID, "--seed-key="+keyHex)
	if seedErr != nil {
		t.Skipf("cannot seed Login Keychain non-interactively (out=%q err=%v)", seedOut, seedErr)
	}

	// 3. Re-run --slot=pending --canary without KONG_CREATION_TEST_HOST_KEY_HEX -> loads pending dylib from Login Keychain.
	outPending, errPending := runTimed("--slot=pending", "--canary")
	if errPending != nil {
		t.Fatalf("signed production kong-host --slot=pending --canary failed after seeding key: %v\n%s", errPending, outPending)
	}
	if !strings.Contains(outPending, "LOADED=PENDING_SIGNED SLOT=pending REASON=") {
		t.Fatalf("expected signed production kong-host to load pending from Login Keychain, got %q", outPending)
	}
}

func TestHostRaisesOpenFileLimitBeforeExecAndDlopen(t *testing.T) {
	f := buildHostFixture(t, strings.Repeat("a", 64))
	cmd := exec.Command("/bin/sh", "-c", `ulimit -Sn 256 && exec "$1" server status`, "kong-host-rlimit", f.hostExe)
	cmd.Env = append(os.Environ(), "KONG_STATE_DIR="+f.stateDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("kong-host server status under ulimit -Sn 256 failed: %v\n%s", err, out)
	}
	text := string(out)
	if strings.Contains(text, "NOFILE=256/") {
		t.Fatalf("expected kong-host to raise RLIMIT_NOFILE above 256, got %q", text)
	}
	if !strings.Contains(text, "/unlimited") {
		t.Fatalf("expected kong-host hard limit to remain unlimited, got %q", text)
	}
}
