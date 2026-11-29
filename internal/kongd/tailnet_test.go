//go:build !kong_core && !kong_no_tailscale

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/types/views"
	"testing"
	"time"

	"kong/internal/kongproto"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

// inertListener exercises HTTP/TLS lifecycle without opening any network socket.
type inertListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *inertListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l *inertListener) Close() error              { l.once.Do(func() { close(l.closed) }); return nil }
func (*inertListener) Addr() net.Addr              { return &net.TCPAddr{Port: 443} }
func runningTailnetStatus() *ipnstate.Status {
	return &ipnstate.Status{BackendState: "Running", HaveNodeKey: true, CertDomains: []string{"kong.tail.example"}, CurrentTailnet: &ipnstate.TailnetStatus{MagicDNSEnabled: true}, Self: &ipnstate.PeerStatus{DNSName: "kong.tail.example.", UserID: 42}, User: map[tailcfg.UserID]tailcfg.UserProfile{42: {ID: 42, LoginName: "owner@example.com"}}}
}
func TestTailnetRunningServeTransitionsAndTLSRequirements(t *testing.T) {
	s := managementServer(t)
	service := newTailnetService(s)
	service.settings = defaultServerSettings()
	ln := &inertListener{closed: make(chan struct{})}
	calls := 0
	service.listen = func(*tsnet.Server) (net.Listener, error) { calls++; return ln, nil }
	st := runningTailnetStatus()
	service.mu.Lock()
	n := service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	if n.Address != "https://kong.tail.example" || n.State != "connected" || n.LoginName != "owner@example.com" || !n.SignedIn || calls != 1 {
		t.Fatal(n, calls)
	}
	service.mu.Lock()
	n = service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	if calls != 1 {
		t.Fatal("duplicated listener")
	}
	service.mu.Lock()
	service.settings.Serve = false
	n = service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	if n.Address != "" || service.listener != nil {
		t.Fatal("disabled serving advertised address")
	}
	select {
	case <-ln.closed:
	default:
		t.Fatal("listener not closed")
	}
	service.mu.Lock()
	service.settings.Serve = true
	st.CertDomains = nil
	n = service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	if n.Address != "" || n.Error == "" || calls != 1 {
		t.Fatal("TLS requirements bypassed", n)
	}
	st = runningTailnetStatus()
	service.listen = func(*tsnet.Server) (net.Listener, error) { return nil, errors.New("listener unavailable") }
	service.mu.Lock()
	n = service.reconcileLocked(st, nil, nil)
	service.mu.Unlock()
	if n.Address != "" || n.Error != "listener unavailable" {
		t.Fatal("listener failure hidden", n)
	}
	if err := service.Apply(context.Background(), kongproto.ServerSettings{}); err != nil {
		t.Fatal(err)
	}
	if s.network.State != "disabled" || s.network.Address != "" {
		t.Fatal(s.network)
	}
	service.Close()
	if err := service.Apply(context.Background(), defaultServerSettings()); err == nil {
		t.Fatal("closed service reopened")
	}
}
func TestTailnetNeedsLoginNeverAdvertisesRemoteAddress(t *testing.T) {
	s := managementServer(t)
	service := newTailnetService(s)
	service.settings = defaultServerSettings()
	st := runningTailnetStatus()
	st.BackendState = "NeedsLogin"
	st.AuthURL = "https://login.example/auth"
	n := service.reconcileLocked(st, nil, nil)
	if n.Address != "" || n.SignedIn || n.State != "signed-out" || n.AuthURL != st.AuthURL {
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

type failingListener struct{ inertListener }

func (*failingListener) Accept() (net.Conn, error) { return nil, errors.New("accept failed") }
func TestTailnetServeFailureClearsAdvertisedAddress(t *testing.T) {
	s := managementServer(t)
	service := newTailnetService(s)
	service.settings = defaultServerSettings()
	ln := &failingListener{inertListener{closed: make(chan struct{})}}
	service.listen = func(*tsnet.Server) (net.Listener, error) { return ln, nil }
	service.mu.Lock()
	s.mu.Lock()
	s.network = service.reconcileLocked(runningTailnetStatus(), nil, nil)
	s.mu.Unlock()
	service.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		n := s.network
		s.mu.Unlock()
		if n.Error == "accept failed" {
			if n.Address != "" || n.State != "error" {
				t.Fatal(n)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Serve failure was not published", n)
		}
		time.Sleep(time.Millisecond)
	}
	service.Close()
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

func TestBuildTailscaleAddressesExcludesDirectPortIPsInTsnetMode(t *testing.T) {
	s := managementServer(t)
	s.transports.direct = &directListenerService{port: 53497}
	service := newTailnetService(s)
	service.settings = defaultServerSettings()
	st := runningTailnetStatus()
	st.Self.TailscaleIPs = []netip.Addr{
		netip.MustParseAddr("100.64.0.16"),
		netip.MustParseAddr("fd7a:115c:a1e0::10"),
	}

	tsnetAddrs := service.buildTailscaleAddresses(st, false)
	wantTsnet := []string{"https://kong.tail.example"}
	if !slices.Equal(tsnetAddrs, wantTsnet) {
		t.Fatalf("tsnet TailscaleAddresses = %v, want %v", tsnetAddrs, wantTsnet)
	}

	hostAddrs := service.buildTailscaleAddresses(st, true)
	wantHost := []string{
		"https://100.64.0.16:53497",
		"https://[fd7a:115c:a1e0::10]:53497",
		"https://kong.tail.example",
	}
	if !slices.Equal(hostAddrs, wantHost) {
		t.Fatalf("host tailscaled TailscaleAddresses = %v, want %v", hostAddrs, wantHost)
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

func TestProbeTailnetPeerURLsStaggersPastHungPrimaryURL(t *testing.T) {
	hungCh := make(chan struct{})
	defer close(hungCh)
	hungSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-hungCh:
		}
	}))
	defer hungSrv.Close()

	fastSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(kongproto.ServerStatus{
			Running:   true,
			HostID:    "hostid:dev-magic",
			HostLabel: "kong-build-pc",
		})
	}))
	defer fastSrv.Close()

	start := time.Now()
	hit, ok := probeTailnetPeerURLs(context.Background(), fastSrv.Client(), []string{hungSrv.URL, fastSrv.URL}, "hostid:self")
	elapsed := time.Since(start)
	if !ok {
		t.Fatal("expected staggered probe to succeed via fallback URL")
	}
	if hit.url != fastSrv.URL || hit.status.HostID != "hostid:dev-magic" {
		t.Fatalf("unexpected probe hit: %+v", hit)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("expected staggered probe to bypass hung primary quickly, took %v", elapsed)
	}
}
