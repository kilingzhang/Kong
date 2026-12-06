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
