//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func TestAccessSourceClassification(t *testing.T) {
	uid := os.Getuid()
	cases := []struct {
		name string
		p    kongproto.Principal
		want accessSource
	}{
		{
			name: "local unix owner",
			p:    kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid},
			want: accessLocal,
		},
		{
			name: "paired device",
			p:    kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer, PairedClientID: "paired-1"},
			want: accessPaired,
		},
		{
			name: "tailscale identity",
			p:    kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionTailscale, TailnetLogin: "owner@example.com"},
			want: accessTailscale,
		},
		{
			name: "kong device link",
			p:    kongproto.Principal{Transport: "link", Path: "relay", RemoteAddr: "p2p://" + strings.Repeat("7e", 32)},
			want: accessKongLink,
		},
		{
			name: "anonymous",
			p:    kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous},
			want: accessAnonymous,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := accessSourceOf(tc.p); got != tc.want {
				t.Fatalf("access source = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAccessPolicyKongLinkCapabilities(t *testing.T) {
	// A device link can carry an automatic pairing request on every path. A
	// link only shows that the device can reach this computer: the credential
	// it presents decides whether it is paired, see
	// TestAutoPairRefusesALinkThatHoldsNoCredential.
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	key := strings.Repeat("7f", 32)
	cases := []struct {
		path     string
		autoPair bool
		shortPIN bool
	}{
		{path: "lan", autoPair: true, shortPIN: true},
		{path: "tailnet", autoPair: true, shortPIN: true},
		{path: "relay", autoPair: true, shortPIN: false},
		{path: "direct", autoPair: true, shortPIN: false},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			p := kongproto.Principal{
				Kind:       "anonymous",
				Admission:  kongproto.AdmissionAnonymous,
				Transport:  "link",
				Path:       tc.path,
				RemoteAddr: "p2p://" + key,
			}
			if got := srv.allows(p, capAutoPairDesktop); got != tc.autoPair {
				t.Fatalf("auto pair = %v, want %v", got, tc.autoPair)
			}
			if got := srv.allows(p, capShortPairingPIN); got != tc.shortPIN {
				t.Fatalf("short PIN = %v, want %v", got, tc.shortPIN)
			}
			if srv.allows(p, capManageDevice) {
				t.Fatal("an unpaired device link must not manage the device")
			}
		})
	}
}

func TestAccessPolicyPairedDesktopAndExec(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	_, summary, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{
		Label:              "Manual phone",
		Kind:               "paired",
		HostScreenView:     true,
		HostDesktopControl: false,
		RemoteExec:         true,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: summary.ID,
	}
	if !srv.allows(p, capConnect) {
		t.Fatal("a paired credential must be admitted")
	}
	if !srv.allows(p, capManageDevice) {
		t.Fatal("a paired credential must manage the device")
	}
	if !srv.allows(p, capDesktopView) {
		t.Fatal("screen view must follow the credential flag")
	}
	if srv.allows(p, capDesktopControl) {
		t.Fatal("desktop control must stay off when the credential flag is off")
	}
	if !srv.allows(p, capRemoteExec) {
		t.Fatal("a manually paired device may run commands")
	}
}

func TestAccessPolicyTailscaleExecTrust(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	const peerHostID = "host-tailnet-peer"
	_, summary, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{
		Label:            "Tailnet Mac",
		Kind:             remoteExecTailscaleKind,
		PairingDeviceKey: remoteExecMeshKeyPrefix + peerHostID,
	})
	if err != nil {
		t.Fatal(err)
	}
	p := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: summary.ID,
	}
	if srv.allows(p, capRemoteExec) {
		t.Fatal("a tailnet peer must be trusted before it may run commands")
	}
	srv.remoteExecState().setTrusted(peerHostID, true)
	if !srv.allows(p, capRemoteExec) {
		t.Fatal("a trusted tailnet peer may run commands")
	}
}

func TestSetPairedRemoteExecUsesOneTrustState(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	const peerHostID = "host-tailnet-peer"
	_, summary, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{
		Label:            "Tailnet Mac",
		Kind:             remoteExecTailscaleKind,
		PairingDeviceKey: remoteExecMeshKeyPrefix + peerHostID,
	})
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	local := kongproto.Principal{Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix", UID: &uid}
	updated, apiErr := srv.setPairedClientRemoteExec(local, summary.ID, true)
	if apiErr != nil {
		t.Fatalf("enable remote exec: %v", apiErr)
	}
	if !updated.RemoteExec || !srv.remoteExecState().isTrusted(peerHostID) {
		t.Fatal("enabling remote exec must update the shared trust state")
	}
	updated, apiErr = srv.setPairedClientRemoteExec(local, summary.ID, false)
	if apiErr != nil {
		t.Fatalf("disable remote exec: %v", apiErr)
	}
	if updated.RemoteExec || srv.remoteExecState().isTrusted(peerHostID) {
		t.Fatal("disabling remote exec must update the shared trust state")
	}

	_, manual, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{Label: "Manual", Kind: "paired"})
	if err != nil {
		t.Fatal(err)
	}
	manualUpdated, apiErr := srv.setPairedClientRemoteExec(local, manual.ID, false)
	if apiErr != nil {
		t.Fatalf("manual pairings must allow command execution to be turned off: %v", apiErr)
	}
	if manualUpdated.RemoteExec {
		t.Fatal("manual command execution must be off after the update")
	}
	remote := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: summary.ID,
	}
	if _, apiErr := srv.setPairedClientRemoteExec(remote, summary.ID, true); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("a paired device must not change command execution, got %v", apiErr)
	}
}

func TestNewPairedDeviceGetsEveryGrantAndRepairKeepsChanges(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	_, minted, err := srv.transports.pairing.mint("New phone")
	if err != nil {
		t.Fatal(err)
	}
	if !minted.HostScreenView || !minted.HostDesktopControl || !minted.RemoteExec {
		t.Fatalf("a new pairing must start with all three grants: %+v", minted)
	}

	const deviceKey = "verified-device-key"
	_, first, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{
		Label: "Tablet", Kind: "paired", PairingDeviceKey: deviceKey,
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.transports.pairing.setDesktopPermissions(first.ID, false, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.transports.pairing.setRemoteExec(first.ID, false); err != nil {
		t.Fatal(err)
	}
	_, repaired, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{
		Label: "Tablet", Kind: "paired", PairingDeviceKey: deviceKey,
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if repaired.HostScreenView || repaired.HostDesktopControl || repaired.RemoteExec {
		t.Fatalf("re-pairing must keep the owner's disabled grants: %+v", repaired)
	}
}

func TestManagementPairingUpdateStaysLocal(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	_, summary, _, err := srv.transports.pairing.issueCredentialLocked(pairedCredential{
		Label: "Remote phone", Kind: "paired",
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"client_id":   summary.ID,
		"remote_exec": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	uid := os.Getuid()
	local := kongproto.Principal{Kind: "peer", Transport: "unix", UID: &uid}
	localCaller := &clientState{ID: "local-ui", Principal: local}
	if _, apiErr := srv.dispatchManagement(context.Background(), localCaller, local, "management.pairing.update", payload); apiErr != nil {
		t.Fatalf("local UI must be allowed to update pairing permissions: %v", apiErr)
	}
	if srv.remoteExecAllowedForCredential(summary.ID) {
		t.Fatal("the local update must persist")
	}

	remote := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: summary.ID,
	}
	remoteCaller := &clientState{ID: "remote", Principal: remote}
	if _, apiErr := srv.dispatchManagement(context.Background(), remoteCaller, remote, "management.pairing.update", payload); apiErr == nil || apiErr.Status != 403 {
		t.Fatalf("a paired device must not change its own permissions, got %v", apiErr)
	}
}

func TestDesktopPermissionMutationStaysLocal(t *testing.T) {
	dir := t.TempDir()
	pairing := newPairingService(dir)
	t.Cleanup(func() { _ = pairing.db.Close() })
	_, target, _, err := pairing.issueCredentialLocked(pairedCredential{
		Label: "Bedroom PC", Kind: "paired",
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:     dir,
		DeviceLookup: pairing.pairedCredentialByID,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{remoteHost: manager, transports: networkTransportRuntime{pairing: pairing}}

	remote := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: target.ID,
	}
	if _, apiErr := srv.setDesktopDevicePermissions(remote, target.ID, false, false); apiErr == nil || apiErr.Code != kongproto.ErrCodeLocalActionRequired {
		t.Fatalf("a paired device must not change desktop grants, got %v", apiErr)
	}
	if cred, ok := pairing.pairedCredentialByID(target.ID); !ok || !cred.HostScreenView || !cred.HostDesktopControl {
		t.Fatalf("remote caller changed the stored grants: %+v (ok=%v)", cred, ok)
	}

	uid := os.Getuid()
	local := kongproto.Principal{Kind: "peer", Admission: kongproto.AdmissionPeerCredentials, Transport: "unix", UID: &uid}
	summary, apiErr := srv.setDesktopDevicePermissions(local, target.ID, false, false)
	if apiErr != nil {
		t.Fatalf("the local owner must change desktop grants: %v", apiErr)
	}
	if summary.HostScreenView || summary.HostDesktopControl {
		t.Fatalf("local change did not apply: %+v", summary)
	}
}

func TestSharedICloudDesktopIdentityRequiresDeviceCredential(t *testing.T) {
	dir := t.TempDir()
	pairing := newPairingService(dir)
	t.Cleanup(func() { _ = pairing.db.Close() })
	_, shared, _, err := pairing.ensureSharedICloudToken("iCloud Mesh", "")
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewRemoteHostManager(RemoteHostManagerOptions{
		StateDir:     dir,
		DeviceLookup: pairing.pairedCredentialByID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sharedPrincipal := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: shared.ID,
	}
	if apiErr := manager.authz.Authorize(manager.Subject(sharedPrincipal), remoteHostActionCapture); apiErr == nil || apiErr.Code != kongproto.ErrCodeDesktopIdentityRequired {
		t.Fatalf("shared iCloud credential desktop access = %v, want desktop_identity_required", apiErr)
	}

	_, device, _, err := pairing.issueCredentialLocked(pairedCredential{
		Label: "MacBook", Kind: "icloud", ICloudPeerID: "peer-macbook",
		PairingDeviceKey: "auto:peer-macbook",
		HostScreenView:   true, HostDesktopControl: true, RemoteExec: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	devicePrincipal := kongproto.Principal{
		Kind:           kongproto.PrincipalKindExternal,
		Admission:      kongproto.AdmissionPairedBearer,
		PairedClientID: device.ID,
	}
	if apiErr := manager.authz.Authorize(manager.Subject(devicePrincipal), remoteHostActionCapture); apiErr != nil {
		t.Fatalf("device-bound iCloud credential must view and control: %v", apiErr)
	}
}

// TestAgentMethodsRequireRemoteExec covers the RPC methods that create a
// project or session, start, queue or steer a turn, and answer approvals. An
// anonymous listener and a paired device with every grant off stop at the
// gate; the local owner and a device with Run Commands pass it.
func TestAgentMethodsRequireRemoteExec(t *testing.T) {
	srv, _, _ := startLinkedTestServer(t, daemonctl.Config{})
	pairing := srv.transports.pairing
	pairing.mu.Lock()
	_, zeroGrant, _, err := pairing.issueCredentialLocked(pairedCredential{Label: "Restricted phone", Kind: "paired"})
	if err != nil {
		pairing.mu.Unlock()
		t.Fatal(err)
	}
	_, execCred, _, err := pairing.issueCredentialLocked(pairedCredential{
		Label: "Full phone", Kind: "paired",
		HostScreenView: true, HostDesktopControl: true, RemoteExec: true,
	})
	pairing.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	methods := []string{
		"agent.project.add",
		"agent.session.create",
		"agent.turn.start",
		"agent.turn.enqueue",
		"agent.turn.steer",
		"agent.request.respond",
	}
	for _, caller := range []struct {
		name string
		p    kongproto.Principal
	}{
		{"an anonymous client", kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}},
		{"a paired device with every grant off", pairedPrincipal(zeroGrant.ID)},
	} {
		for _, method := range methods {
			_, apiErr := srv.dispatchMethod(context.Background(), nil, caller.p, method, json.RawMessage(`{}`))
			if apiErr == nil || apiErr.Status != http.StatusForbidden || apiErr.Message != remoteExecRefusedMessage {
				t.Fatalf("%s: %s = %v, want the Run Commands refusal", caller.name, method, apiErr)
			}
		}
	}

	for _, caller := range []struct {
		name string
		p    kongproto.Principal
	}{
		{"the local owner", localTestPrincipal()},
		{"a paired device with Run Commands", pairedPrincipal(execCred.ID)},
	} {
		for _, method := range methods {
			if _, apiErr := srv.dispatchMethod(context.Background(), nil, caller.p, method, json.RawMessage(`{}`)); apiErr != nil && apiErr.Status == http.StatusForbidden && apiErr.Message == remoteExecRefusedMessage {
				t.Fatalf("%s must pass the Run Commands gate for %s", caller.name, method)
			}
		}
	}
}
