package chat

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
)

func TestAgentUpdateNoticeOnlyWhenTheUserIsNeeded(t *testing.T) {
	ctrl, host, _ := newTestSettleHarness(t, nil)
	st := agentproto.ProviderBinaryState{
		Driver: agentproto.EngineCodex, Installed: true, InstalledVersion: "1.0.0",
		LatestVersion: "2.0.0", UpdateAvailable: true, CanUpdate: true,
		Config: agentproto.ProviderBinaryConfig{UpdatePolicy: agentproto.BinaryUpdatePolicyAuto},
	}
	expect := func(want int, why string) {
		t.Helper()
		if got := len(host.toastSpecs); got != want {
			t.Fatalf("%s: %d notices, want %d", why, got, want)
		}
	}

	ctrl.noteAgentUpdate(st)
	expect(0, "an update that installs itself stays quiet")

	failed := st
	failed.Phase, failed.TargetVersion = agentproto.BinaryPhaseFailed, "2.0.0"
	failed.OperationID = "first"
	ctrl.noteAgentUpdate(failed)
	ctrl.noteAgentUpdate(failed)
	expect(0, "one failed attempt is tried again first")
	failed.OperationID = "second"
	ctrl.noteAgentUpdate(failed)
	ctrl.noteAgentUpdate(failed)
	expect(1, "the second failure is reported once")

	st.CanUpdate = false
	ctrl.noteAgentUpdate(st)
	ctrl.noteAgentUpdate(st)
	expect(2, "an installation that cannot update itself is reported once")

	st.LatestVersion = "2.1.0"
	ctrl.noteAgentUpdate(st)
	expect(3, "it is reported again for the next version")

	st.LatestVersion = "2.2.0"
	st.Config.UpdatePolicy = agentproto.BinaryUpdatePolicyManual
	ctrl.noteAgentUpdate(st)
	expect(3, "manual never reports")
}

func TestAFailedCheckIsNotAFailedUpdate(t *testing.T) {
	ctrl, host, _ := newTestSettleHarness(t, nil)
	st := agentproto.ProviderBinaryState{
		Driver: agentproto.EngineCodex, Installed: true, UpdateAvailable: true, CanUpdate: true, LatestVersion: "2.0.0",
		Phase: agentproto.BinaryPhaseFailed, ErrorKind: "check_failed",
	}
	for range 3 {
		ctrl.noteAgentUpdate(st)
	}
	if len(host.toastSpecs) != 0 {
		t.Fatalf("being offline gave %d notices", len(host.toastSpecs))
	}
}

func TestExpiredLoginNoticeOncePerExpiry(t *testing.T) {
	ctrl, host, _ := newTestSettleHarness(t, nil)
	ok, expired, unknown := agentproto.AccountStatus{SignedIn: true}, agentproto.AccountStatus{LoginExpired: true}, agentproto.AccountStatus{}
	expect := func(want int, why string) {
		t.Helper()
		if got := len(host.toastSpecs); got != want {
			t.Fatalf("%s: %d notices, want %d", why, got, want)
		}
	}
	here, there := gateway.LocalServerID, "other-mac"
	for _, acct := range []agentproto.AccountStatus{ok, expired, unknown, expired} {
		ctrl.noteExpiredLogin(here, agentproto.EngineCodex, acct)
	}
	expect(1, "one expiry is reported once")
	ctrl.gw.Hosts = []kongproto.HostRecord{{ID: there, Label: "Studio"}}
	ctrl.ApplyCodexStatus(there, agentproto.DaemonStatus{Account: expired})
	ctrl.ApplyCodexStatus(there, agentproto.DaemonStatus{Account: expired})
	expect(2, "another computer's login is reported once too")
	if got := host.toastSpecs[1].Title; !strings.Contains(got, "Studio") {
		t.Fatalf("%q does not name the computer", got)
	}
	ctrl.noteExpiredLogin(here, agentproto.EngineCodex, ok)
	ctrl.noteExpiredLogin(here, agentproto.EngineCodex, expired)
	expect(3, "it is reported again after a new sign-in expires")
}
