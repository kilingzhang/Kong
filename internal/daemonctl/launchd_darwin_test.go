//go:build darwin

package daemonctl

import (
	"fmt"
	"strings"
	"testing"

	"kong/internal/fdlimit"
)

func TestLaunchdPlistKeepsDaemonAliveOnlyWhenRequested(t *testing.T) {
	job := LaunchdJob{
		Label:                       "app.kong.server.test",
		ProgramArguments:            []string{"/bin/true"},
		AssociatedBundleIdentifiers: []string{KongAppBundleID},
		KeepAlive:                   true,
	}
	data, err := job.Plist()
	if err != nil {
		t.Fatal(err)
	}
	plist := string(data)
	if !strings.Contains(plist, "<key>AssociatedBundleIdentifiers</key>") || !strings.Contains(plist, "<string>"+KongAppBundleID+"</string>") {
		t.Fatalf("expected the launchd agent to identify its owning bundle, got:\n%s", plist)
	}
	if !strings.Contains(plist, "<key>KeepAlive</key>") {
		t.Fatal("expected KeepAlive in the plist for a self-healing daemon")
	}
	if !strings.Contains(plist, "<key>SuccessfulExit</key>") || !strings.Contains(plist, "<false/>") {
		t.Fatal("expected KeepAlive to restart only after abnormal exits")
	}
	job.AssociatedBundleIdentifiers = nil

	job.KeepAlive = false
	data, err = job.Plist()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "AssociatedBundleIdentifiers") {
		t.Fatal("did not expect AssociatedBundleIdentifiers without an owning bundle")
	}
	if strings.Contains(string(data), "KeepAlive") {
		t.Fatal("did not expect KeepAlive for an isolated daemon")
	}
	wantSoft := fmt.Sprintf("<key>NumberOfFiles</key>\n\t\t<integer>%d</integer>", fdlimit.MaxOpenFiles())
	if !strings.Contains(string(data), "<key>SoftResourceLimits</key>") || !strings.Contains(string(data), wantSoft) {
		t.Fatalf("expected SoftResourceLimits NumberOfFiles in launchd plist, got:\n%s", string(data))
	}
	if strings.Contains(string(data), "<key>HardResourceLimits</key>") {
		t.Fatalf("expected HardResourceLimits to stay unset (unlimited), got:\n%s", string(data))
	}
}

func TestHelperInfoPlistDeclaresLocalNetworkAccess(t *testing.T) {
	for _, want := range []string{
		"<key>CFBundleDevelopmentRegion</key>",
		"<key>CFBundleLocalizations</key>",
		"<key>NSLocalNetworkUsageDescription</key>",
		"<key>NSBonjourServices</key>",
		"<string>_kong._tcp</string>",
		"<key>NSPrincipalClass</key>",
		"<string>NSApplication</string>",
	} {
		if !strings.Contains(HelperAppInfoPlist, want) {
			t.Fatalf("Kong Server Info.plist does not declare %q", want)
		}
	}
}

func TestPersistentLaunchAgentPathGuardrails(t *testing.T) {
	home := t.TempDir()
	defState := home + "/Library/Application Support/Kong"

	prodJob := LaunchdJob{
		Label:                       "app.kong.server.abc123",
		AssociatedBundleIdentifiers: []string{KongAppBundleID},
		WorkingDirectory:            defState,
		KeepAlive:                   true,
	}
	got, ok := persistentLaunchAgentPathFor(prodJob, home, defState)
	want := home + "/Library/LaunchAgents/app.kong.server.abc123.plist"
	if !ok || got != want {
		t.Fatalf("production job path = (%q, %v), want (%q, true)", got, ok, want)
	}

	// Trial job must stay temporary.
	trialJob := prodJob
	trialJob.Label += HelperTrialLabelSuffix
	if p, ok := persistentLaunchAgentPathFor(trialJob, home, defState); ok {
		t.Fatalf("trial job must not persist to LaunchAgents, got %q", p)
	}

	// Isolated state directory must stay temporary.
	isolatedJob := prodJob
	isolatedJob.WorkingDirectory = t.TempDir()
	if p, ok := persistentLaunchAgentPathFor(isolatedJob, home, defState); ok {
		t.Fatalf("isolated state dir must not persist to LaunchAgents, got %q", p)
	}

	// Non-KeepAlive job must stay temporary.
	noKeepAlive := prodJob
	noKeepAlive.KeepAlive = false
	if p, ok := persistentLaunchAgentPathFor(noKeepAlive, home, defState); ok {
		t.Fatalf("non-KeepAlive job must not persist to LaunchAgents, got %q", p)
	}

	// Standalone daemon without owning app must stay temporary.
	noOwner := prodJob
	noOwner.AssociatedBundleIdentifiers = nil
	if p, ok := persistentLaunchAgentPathFor(noOwner, home, defState); ok {
		t.Fatalf("unowned job must not persist to LaunchAgents, got %q", p)
	}

	// Test process itself must never return a persistent LaunchAgents path.
	if p, ok := persistentLaunchAgentPath(prodJob); ok {
		t.Fatalf("test process must never touch real ~/Library/LaunchAgents, got %q", p)
	}
}

func TestParseLaunchdPrintPID(t *testing.T) {
	sample := `gui/501/app.kong.server.abc.trial = {
	active count = 1
	path = /tmp/job.plist
	state = running
	pid = 61339
	last exit code = (never exited)
}`
	if got := ParseLaunchdPrintPID(sample); got != 61339 {
		t.Fatalf("parseLaunchdPrintPID = %d, want 61339", got)
	}
	if got := ParseLaunchdPrintPID("state = not running\n"); got != 0 {
		t.Fatalf("parseLaunchdPrintPID(no pid) = %d, want 0", got)
	}
}
