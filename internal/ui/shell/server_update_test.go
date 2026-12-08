package shell

import "testing"

func TestNoteServerUpdateStatusUsesHostServerDomain(t *testing.T) {
	host := newFakeHost()
	host.serverDomain = "app-server-domain"
	ctl := New(host)

	ctl.NoteServerUpdateStatus("older-server-domain")
	if !ctl.ServerUpdate.UpdatePending {
		t.Fatal("a server built from older inputs must stay pending until it restarts")
	}

	ctl.NoteServerUpdateStatus("app-server-domain")
	if ctl.ServerUpdate.UpdatePending {
		t.Fatal("a server reporting the app's own domain must not be restarted")
	}
}

func TestNoteServerUpdateStatusIgnoresMissingServerDomain(t *testing.T) {
	ctl := New(newFakeHost())
	ctl.NoteServerUpdateStatus("some-server-domain")
	if ctl.ServerUpdate.UpdatePending {
		t.Fatal("an app that cannot identify its server build must not restart anything")
	}
}

func TestRelaunchForInstallUsesExitThenOpenOrFallback(t *testing.T) {
	prevRelaunch := relaunchInstalledBundleFn
	prevQuit := relaunchQuitFn
	prevFallback := relaunchFallbackFn
	t.Cleanup(func() {
		relaunchInstalledBundleFn = prevRelaunch
		relaunchQuitFn = prevQuit
		relaunchFallbackFn = prevFallback
	})

	var quitCalls, fallbackCalls int
	relaunchInstalledBundleFn = func() bool { return true }
	relaunchQuitFn = func() { quitCalls++ }
	relaunchFallbackFn = func() { fallbackCalls++ }

	host := newFakeHost()
	ctl := New(host)
	ctl.RelaunchForInstall()
	if !host.allowQuit {
		t.Fatal("RelaunchForInstall must allow quit")
	}
	if quitCalls != 1 || fallbackCalls != 0 {
		t.Fatalf("expected exit-then-open relaunch: quit=%d fallback=%d", quitCalls, fallbackCalls)
	}

	relaunchInstalledBundleFn = func() bool { return false }
	ctl.RelaunchForInstall()
	if quitCalls != 1 || fallbackCalls != 1 {
		t.Fatalf("expected fallback relaunch when bundle helper declines: quit=%d fallback=%d", quitCalls, fallbackCalls)
	}
}

// An app updated past the protocol change cannot connect to the older server
// still running, so the policy works from that server's status page: it asks
// while turns run, restarts without force once they finish, and forces only
// when the user chose Restart Now.
func TestOutdatedServerFollowsTheUpdatePolicyWithoutConnecting(t *testing.T) {
	host := newFakeHost()
	host.serverDomain = "app-server-domain"
	host.updateSnap = ServerUpdateSnapshot{Outdated: true, ServerDomain: "older-server-domain", ActiveTurns: 2}
	ctl := New(host)

	ctl.NoteServerUpdateStatus("older-server-domain")
	if len(host.updateStops) != 0 || !ctl.ServerUpdate.UpdatePromptOpen {
		t.Fatalf("a busy older server must ask first: stops=%v prompt=%v", host.updateStops, ctl.ServerUpdate.UpdatePromptOpen)
	}

	ctl.ApplyServerUpdateWhenIdle()
	if len(host.updateStops) != 0 {
		t.Fatalf("When Idle must wait for the running turns: stops=%v", host.updateStops)
	}
	host.updateSnap.ActiveTurns = 0
	ctl.NoteServerUpdateStatus("older-server-domain") // the next reconnect attempt
	if len(host.updateStops) != 1 || host.updateStops[0] {
		t.Fatalf("an idle older server must restart without force: stops=%v", host.updateStops)
	}

	busy := newFakeHost()
	busy.serverDomain = "app-server-domain"
	busy.updateSnap = ServerUpdateSnapshot{Outdated: true, ServerDomain: "older-server-domain", ScreenViewers: 1}
	ctl = New(busy)
	ctl.NoteServerUpdateStatus("older-server-domain")
	if len(busy.updateStops) != 0 || !ctl.ServerUpdate.UpdatePromptOpen {
		t.Fatalf("a desktop share on the older server counts as running work: stops=%v", busy.updateStops)
	}
	ctl.applyServerUpdateNow()
	if len(busy.updateStops) != 1 || !busy.updateStops[0] {
		t.Fatalf("Restart Now must force: stops=%v", busy.updateStops)
	}
}
