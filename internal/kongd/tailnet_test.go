//go:build !kong_core && !kong_no_tailscale

package kongd

import (
	"context"
	"net/netip"
	"slices"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/types/views"
	"testing"

	"kong/internal/kongproto"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
)

func runningTailnetStatus() *ipnstate.Status {
	return &ipnstate.Status{
		BackendState:   "Running",
		HaveNodeKey:    true,
		CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSEnabled: true},
		Self: &ipnstate.PeerStatus{
			DNSName:      "kong.tail.example.",
			UserID:       42,
			TailscaleIPs: []netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::10"), netip.MustParseAddr("100.64.0.16")},
		},
		User: map[tailcfg.UserID]tailcfg.UserProfile{42: {ID: 42, LoginName: "owner@example.com"}},
	}
}

// The tailnet road (link path and introduction service on port 7843) is on
// this device's tailnet addresses, IPv4 first, while serving is on and the
// node runs; turning serving off takes it down.
func TestTailnetRoadFollowsServeSetting(t *testing.T) {
	s := managementServer(t)
	service := newTailnetService(s)
	service.settings = defaultServerSettings()
	st := runningTailnetStatus()
	service.mu.Lock()
	n := service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	want := []string{"100.64.0.16:7843", "[fd7a:115c:a1e0::10]:7843"}
	if !slices.Equal(n.TailscaleAddresses, want) || n.State != "connected" || n.LoginName != "owner@example.com" || !n.SignedIn || n.DNSName != "kong.tail.example" {
		t.Fatalf("running status = %+v, want the road on %v", n, want)
	}
	service.mu.Lock()
	service.settings.Serve = false
	n = service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	if len(n.TailscaleAddresses) != 0 {
		t.Fatalf("serving off still names the road: %v", n.TailscaleAddresses)
	}
	if err := service.Apply(context.Background(), kongproto.ServerSettings{}); err != nil {
		t.Fatal(err)
	}
	if s.network.State != "disabled" || len(s.network.TailscaleAddresses) != 0 {
		t.Fatal(s.network)
	}
	service.Close()
	if err := service.Apply(context.Background(), defaultServerSettings()); err == nil {
		t.Fatal("closed service reopened")
	}
}

func TestTailnetNeedsLoginNeverAdvertisesRoad(t *testing.T) {
	s := managementServer(t)
	service := newTailnetService(s)
	service.settings = defaultServerSettings()
	st := runningTailnetStatus()
	st.BackendState = "NeedsLogin"
	st.AuthURL = "https://login.example/auth"
	n := service.reconcileLocked(st, nil, nil)
	if len(n.TailscaleAddresses) != 0 || n.SignedIn || n.State != "signed-out" || n.AuthURL != st.AuthURL {
		t.Fatal(n)
	}
}

func TestAccountRestrictionRejectsOtherAccountsAndTaggedIdentities(t *testing.T) {
	st := runningTailnetStatus()
	who := &apitype.WhoIsResponse{Node: &tailcfg.Node{User: 42}, UserProfile: &tailcfg.UserProfile{ID: 42}}
	if err := authorizeAccount(who, st); err != nil {
		t.Fatal(err)
	}
	who.UserProfile.ID = 43
	if authorizeAccount(who, st) == nil {
		t.Fatal("other account accepted")
	}
	who.UserProfile.ID = 42
	who.Node.Tags = []string{"tag:server"}
	if authorizeAccount(who, st) == nil {
		t.Fatal("tagged peer accepted")
	}
	who.Node.Tags = nil
	tags := views.SliceOf([]string{"tag:server"})
	st.Self.Tags = &tags
	if authorizeAccount(who, st) == nil {
		t.Fatal("tagged server account restriction accepted")
	}
	if authorizeAccount(nil, nil) == nil {
		t.Fatal("missing identity accepted")
	}
}

func TestTaggedServerTailnetMemberAdmissionAndNodePrincipalIsolation(t *testing.T) {
	s := managementServer(t)
	st := runningTailnetStatus()
	serverTags := views.SliceOf([]string{"tag:remote"})
	st.Self.Tags = &serverTags
	s.mu.Lock()
	s.network.Tags = []string{"tag:remote"}
	s.settings.RestrictAccount = true
	s.settings.AllowTailnetMembers = true
	s.mu.Unlock()

	taggedCallerA := &apitype.WhoIsResponse{
		Node: &tailcfg.Node{
			Name: "dev-machine.ts.example.net.",
			Tags: []string{"tag:dev"},
			User: 999,
		},
		UserProfile: &tailcfg.UserProfile{
			ID:        999,
			LoginName: "shared-tagged-user@example.com",
		},
	}
	taggedCallerB := &apitype.WhoIsResponse{
		Node: &tailcfg.Node{
			Name: "other-box.ts.example.net.",
			Tags: []string{"tag:dev"},
			User: 999,
		},
		UserProfile: &tailcfg.UserProfile{
			ID:        999,
			LoginName: "shared-tagged-user@example.com",
		},
	}

	pA, err := classifyTailscaleCaller(taggedCallerA, st, "100.64.0.2:54321", "tsnet", "tailscale", true, true)
	if err != nil {
		t.Fatalf("classifyTailscaleCaller on tagged server with AllowTailnetMembers=true failed: %v", err)
	}
	if pA.Kind != kongproto.PrincipalKindExternal || pA.Admission != kongproto.AdmissionTailscale {
		t.Fatalf("unexpected principal %+v", pA)
	}
	if !s.checkAdmission(pA) {
		t.Fatalf("expected checkAdmission(true) for tagged server with AllowTailnetMembers=true, got false")
	}

	pB, err := classifyTailscaleCaller(taggedCallerB, st, "100.64.0.8:54321", "tsnet", "tailscale", true, true)
	if err != nil {
		t.Fatalf("classifyTailscaleCaller B failed: %v", err)
	}
	if !s.samePrincipalIdentity(pA, pA) {
		t.Fatal("expected tagged caller A to match itself for terminal ticket redemption")
	}
	if s.samePrincipalIdentity(pA, pB) {
		t.Fatal("expected two distinct tagged nodes sharing an account to have distinct principal identities")
	}

	// Disabling AllowTailnetMembers denies untrusted/anonymous admission.
	pDenied, err := classifyTailscaleCaller(taggedCallerA, st, "100.64.0.2:54321", "tsnet", "tailscale", true, false)
	if err != nil {
		t.Fatalf("classifyTailscaleCaller with AllowTailnetMembers=false returned unexpected error: %v", err)
	}
	if pDenied.Kind != "anonymous" || s.checkAdmission(pDenied) {
		t.Fatalf("expected denial when AllowTailnetMembers=false, got %+v", pDenied)
	}
}

func TestPeerEligibleForTailnetDiscoveryHandlesHeadscaleTaggedPeers(t *testing.T) {
	selfTags := views.SliceOf([]string{"tag:dev"})
	peerTags := views.SliceOf([]string{"tag:device"})

	taggedSelf := &ipnstate.PeerStatus{ID: "self", UserID: 2147455579, Online: true, Tags: &selfTags}
	taggedPeer := &ipnstate.PeerStatus{ID: "peer-magic", UserID: 2147455555, Online: true, Tags: &peerTags}
	offlinePeer := &ipnstate.PeerStatus{ID: "peer-off", UserID: 2147455555, Online: false, Tags: &peerTags}
	shareePeer := &ipnstate.PeerStatus{ID: "peer-ext", UserID: 2147455555, Online: true, Tags: &peerTags, ShareeNode: true}
	untaggedSelf := &ipnstate.PeerStatus{ID: "self-u", UserID: 42, Online: true}
	sameUserPeer := &ipnstate.PeerStatus{ID: "peer-same", UserID: 42, Online: true}
	otherUserPeer := &ipnstate.PeerStatus{ID: "peer-other", UserID: 99, Online: true}

	if !peerEligibleForTailnetDiscovery(taggedSelf, taggedPeer, false, true) {
		t.Fatal("tagged self must discover tagged Headscale peer despite distinct synthetic UserIDs")
	}
	if peerEligibleForTailnetDiscovery(taggedSelf, offlinePeer, false, true) {
		t.Fatal("offline peer must not be eligible")
	}
	if peerEligibleForTailnetDiscovery(taggedSelf, shareePeer, false, true) {
		t.Fatal("externally shared ShareeNode must not be eligible")
	}
	if peerEligibleForTailnetDiscovery(taggedSelf, taggedSelf, false, true) {
		t.Fatal("self must not be eligible")
	}
	if !peerEligibleForTailnetDiscovery(untaggedSelf, sameUserPeer, true, false) {
		t.Fatal("untagged self must discover same-account peer when RestrictAccount=true")
	}
	if !peerEligibleForTailnetDiscovery(untaggedSelf, taggedPeer, true, false) {
		t.Fatal("untagged self must discover tagged device in same tailnet")
	}
	if peerEligibleForTailnetDiscovery(untaggedSelf, otherUserPeer, true, false) {
		t.Fatal("untagged self with RestrictAccount=true must skip other untagged account")
	}
	if !peerEligibleForTailnetDiscovery(untaggedSelf, otherUserPeer, false, true) {
		t.Fatal("untagged self with AllowTailnetMembers=true must discover other tailnet members")
	}
}

func TestPublishNormalizesDefaultRestrictAccountOnTaggedHostTailscaled(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.settings.RestrictAccount = true
	s.settings.AllowTailnetMembers = false
	s.mu.Unlock()

	svc := newTailnetService(s)
	svc.publish(kongproto.NetworkStatus{
		State:               "connected",
		ActiveTailscaleMode: "tailscaled",
		SignedIn:            true,
		Tags:                []string{"tag:device"},
	})

	s.mu.Lock()
	restrict := s.settings.RestrictAccount
	allowMembers := s.settings.AllowTailnetMembers
	s.mu.Unlock()
	if restrict || !allowMembers {
		t.Fatalf("expected tagged node publish to normalize RestrictAccount=false AllowTailnetMembers=true, got restrict=%v allowMembers=%v", restrict, allowMembers)
	}

	// Verify explicit RestrictAccount=false, AllowTailnetMembers=false is NOT overwritten.
	s.mu.Lock()
	s.settings.RestrictAccount = false
	s.settings.AllowTailnetMembers = false
	s.mu.Unlock()
	svc.publish(kongproto.NetworkStatus{
		State:               "connected",
		ActiveTailscaleMode: "tailscaled",
		SignedIn:            true,
		Tags:                []string{"tag:device"},
	})
	s.mu.Lock()
	if s.settings.AllowTailnetMembers {
		s.mu.Unlock()
		t.Fatal("expected explicit RestrictAccount=false AllowTailnetMembers=false to be preserved")
	}
	s.mu.Unlock()
}
