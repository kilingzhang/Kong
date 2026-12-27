//go:build darwin && !ios

package wsfsmount

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestBundledFSKitAppexPathUsesLauncherEnv(t *testing.T) {
	appex := filepath.Join(t.TempDir(), "Kong.app", "Contents", "Extensions", fskitExtensionName)
	if err := os.MkdirAll(appex, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(kongproto.EnvFSKitAppexPath, appex)
	got, ok := bundledFSKitAppexPath()
	if !ok || got != appex {
		t.Fatalf("bundledFSKitAppexPath() = (%q, %v), want (%q, true)", got, ok, appex)
	}
}

func TestBundledFSKitAppexPathRejectsWrongEnvTarget(t *testing.T) {
	notAppex := filepath.Join(t.TempDir(), "Other.appex")
	if err := os.MkdirAll(notAppex, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(kongproto.EnvFSKitAppexPath, notAppex)
	if got, ok := bundledFSKitAppexPath(); ok && got == notAppex {
		t.Fatalf("env path with the wrong bundle name must not be accepted: %q", got)
	}
}

func TestFSKitBundleIdentifierReadsInfoPlistAndFallsBack(t *testing.T) {
	appex := filepath.Join(t.TempDir(), fskitExtensionName)
	if err := os.MkdirAll(filepath.Join(appex, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := fskitBundleIdentifier(appex); got != fskitBundleID {
		t.Fatalf("missing Info.plist must fall back to %q, got %q", fskitBundleID, got)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>app.kong.dev.fskit</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(appex, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := fskitBundleIdentifier(appex); got != "app.kong.dev.fskit" {
		t.Fatalf("fskitBundleIdentifier() = %q, want app.kong.dev.fskit", got)
	}
}

// testFSKitAppex is the path in the pluginkit lines below, which are copies
// of what macOS 26.5 printed in a VM.
const testFSKitAppex = "/Applications/Kong.app/Contents/Extensions/KongFSKitExtension.appex"

func TestParsePluginkitElection(t *testing.T) {
	cases := []struct {
		name       string
		out        string
		registered bool
		elected    bool
		tagged     bool
	}{
		{
			name: "nothing is known",
			out:  "  (no matches)\n",
		},
		{
			name:       "listed without a choice, as macOS 26 lists every file system module",
			out:        "     app.kong.fskit((null))\t7B9C1C30-A0DA-4B24-85D2-E359DFB7D963\t2026-12-11 02:21:17 +0000\t" + testFSKitAppex + "\n (1 plug-in)\n",
			registered: true,
		},
		{
			name:       "elected, as macOS 27 lists the module whether it is on or off",
			out:        "+    app.kong.fskit(1.0)\t7B9C1C30-A0DA-4B24-85D2-E359DFB7D963\t2026-12-11 02:21:17 +0000\t" + testFSKitAppex + "\n",
			registered: true,
			elected:    true,
			tagged:     true,
		},
		{
			name:       "ignored on a release that keeps the choice in pluginkit",
			out:        "-    app.kong.fskit(1.0)\t7B9C1C30-A0DA-4B24-85D2-E359DFB7D963\t2026-12-11 02:21:17 +0000\t" + testFSKitAppex + "\n",
			registered: true,
			tagged:     true,
		},
		{
			name: "another copy of the extension",
			out:  "+    app.kong.fskit(1.0)\t7B9C1C30-A0DA-4B24-85D2-E359DFB7D963\t2026-12-11 02:21:17 +0000\t/Applications/Other.app/Contents/Extensions/KongFSKitExtension.appex\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registered, elected, tagged := parsePluginkitElection(tc.out, testFSKitAppex)
			if registered != tc.registered || elected != tc.elected || tagged != tc.tagged {
				t.Fatalf("parsePluginkitElection() = (%v, %v, %v), want (%v, %v, %v)",
					registered, elected, tagged, tc.registered, tc.elected, tc.tagged)
			}
		})
	}
}

// A user who turned the module on in System Settings kept seeing the device
// report it as off while the report came from the pluginkit tag alone: on
// macOS 26 a file system module is listed without any tag, so the user's
// own record has to be read. On macOS 27 the tag says "+" for a module that
// is off too, so a device reported ready while every mount failed. Another Mac
// with macOS 27 prints no tag and keeps the record from Kong: it reported off
// for a module that was on.
func TestFSKitReportedStateAsksWhatThePluginkitLineLeavesOpen(t *testing.T) {
	const listed = "     app.kong.fskit((null))\t7B9C1C30\t2026-12-11 02:21:17 +0000\t" + testFSKitAppex + "\n"
	const electedLine = "+    app.kong.fskit(1.0)\t7B9C1C30\t2026-12-11 02:21:17 +0000\t" + testFSKitAppex + "\n"
	const ignoredLine = "-    app.kong.fskit(1.0)\t7B9C1C30\t2026-12-11 02:21:17 +0000\t" + testFSKitAppex + "\n"
	cases := []struct {
		name       string
		out        string
		choice     fskitModuleState
		mount      fskitModuleState
		asked      string
		registered bool
		want       fskitModuleState
	}{
		{name: "turned on", out: listed, choice: fskitModuleReady, asked: "record", registered: true, want: fskitModuleReady},
		{name: "turned off", out: listed, choice: fskitModuleOff, asked: "record", registered: true, want: fskitModuleOff},
		{name: "record unreadable and on", out: listed, choice: fskitModuleUnknown, mount: fskitModuleReady, asked: "record, mount", registered: true, want: fskitModuleReady},
		{name: "record unreadable and off", out: listed, choice: fskitModuleUnknown, mount: fskitModuleOff, asked: "record, mount", registered: true, want: fskitModuleOff},
		{name: "elected and on", out: electedLine, choice: fskitModuleOff, mount: fskitModuleReady, asked: "mount", registered: true, want: fskitModuleReady},
		{name: "elected and off", out: electedLine, choice: fskitModuleReady, mount: fskitModuleOff, asked: "mount", registered: true, want: fskitModuleOff},
		{name: "not elected", out: ignoredLine, choice: fskitModuleReady, mount: fskitModuleReady, registered: true, want: fskitModuleOff},
		{name: "not listed", out: "  (no matches)\n", choice: fskitModuleReady, registered: false, want: fskitModuleUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			asked := ""
			registered, state := fskitReportedState(tc.out, testFSKitAppex, func(id string) fskitModuleState {
				asked = "record"
				if id != fskitBundleID {
					t.Fatalf("user choice asked for %q, want %q", id, fskitBundleID)
				}
				return tc.choice
			}, func() fskitModuleState {
				asked = strings.TrimPrefix(asked+", mount", ", ")
				return tc.mount
			})
			if registered != tc.registered || state != tc.want || asked != tc.asked {
				t.Fatalf("fskitReportedState() = (%v, %v) after asking %q, want (%v, %v) after asking %q",
					registered, state, asked, tc.registered, tc.want, tc.asked)
			}
		})
	}
}

// The answers are copies of what mount printed on two Macs with macOS 27.
func TestParseFSKitMountAnswer(t *testing.T) {
	cases := map[string]fskitModuleState{
		"Module app.kong.fskit is disabled!\nmount: Unable to invoke task\n": fskitModuleOff,
		"mount: Loading resource: The operation couldn’t be completed. (KongFSKitExtension.(unknown context at $104de1e04).BridgeError error 1.)\nmount: Unable to invoke task\n": fskitModuleReady,
		"mount: Unable to invoke task\n": fskitModuleUnknown,
		"":                               fskitModuleUnknown,
	}
	for out, want := range cases {
		if got := parseFSKitMountAnswer(out); got != want {
			t.Fatalf("parseFSKitMountAnswer(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestFSKitUserChoiceReadsTheEnabledModuleList(t *testing.T) {
	const list = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><array><string>com.apple.fskit.exfat</string><string>%s</string></array></plist>
`
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	on := write("on.plist", fmt.Sprintf(list, "app.kong.fskit"))
	if got := fskitUserChoice("app.kong.fskit", on); got != fskitModuleReady {
		t.Fatalf("a list that names the module reports %v, want ready", got)
	}
	off := write("off.plist", fmt.Sprintf(list, "app.other.fskit"))
	if got := fskitUserChoice("app.kong.fskit", off); got != fskitModuleOff {
		t.Fatalf("a list that leaves the module out reports %v, want off", got)
	}

	// System Settings may write the same list as a binary plist.
	binary := write("binary.plist", fmt.Sprintf(list, "app.kong.fskit"))
	if out, err := exec.Command("/usr/bin/plutil", "-convert", "binary1", binary).CombinedOutput(); err != nil {
		t.Fatalf("convert the list to a binary plist: %v (%s)", err, out)
	}
	if got := fskitUserChoice("app.kong.fskit", binary); got != fskitModuleReady {
		t.Fatalf("a binary list that names the module reports %v, want ready", got)
	}

	if got := fskitUserChoice("app.kong.fskit", filepath.Join(dir, "absent.plist")); got != fskitModuleUnknown {
		t.Fatalf("a list that is not there reports %v, want unknown", got)
	}
	broken := write("broken.plist", "<plist><array><string>app.kong.fskit</string></array>")
	if got := fskitUserChoice("app.kong.fskit", broken); got != fskitModuleUnknown {
		t.Fatalf("a list that cannot be read reports %v, want unknown", got)
	}
	if got := fskitUserChoice("app.kong.fskit", ""); got != fskitModuleUnknown {
		t.Fatalf("no list path reports %v, want unknown", got)
	}
}

func TestMacOSMajorRelease(t *testing.T) {
	cases := map[string]int{"26.5.2": 26, "15.4": 15, "26": -1, "": -1, "twelve.1": -1}
	for version, want := range cases {
		if got := macOSMajorRelease(version); got != want {
			t.Fatalf("macOSMajorRelease(%q) = %d, want %d", version, got, want)
		}
	}
	if !strings.Contains(fskitSettingsSheetURL, "com.apple.fskit.fsmodule") {
		t.Fatalf("the settings link must name this extension point: %q", fskitSettingsSheetURL)
	}
}

func TestTheSystemsListOfMountsNamesWhatIsMounted(t *testing.T) {
	names, err := mountedNames()
	if err != nil || !slices.Contains(names, "/") {
		t.Fatalf("the list of mounts is %v (%v), want it to name /", names, err)
	}
	if got := listedMountName(t.TempDir()); got != "" {
		t.Fatalf("an ordinary folder is listed as the mount %q", got)
	}
}

// A mount is gone only when the system's list says so: a list that never
// showed it says nothing, and putting back a mount that is there would take
// the folder from under a working agent.
func TestAVolumeIsGoneOnlyWhenTheListSaysSo(t *testing.T) {
	v := &fskitVolume{}
	if !v.stillMounted() {
		t.Fatal("a volume the list never showed is reported gone")
	}
	v.listedAs = "/"
	if !v.stillMounted() {
		t.Fatal("a listed volume is reported gone")
	}
	v.listedAs = filepath.Join(t.TempDir(), "nothing-is-mounted-here")
	if v.stillMounted() {
		t.Fatal("a volume the list no longer has is reported there")
	}
}
