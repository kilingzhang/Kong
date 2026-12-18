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
	"tailscale.com/types/key"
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

// A tailnet node is one of your devices when it belongs to the same person as
// this node, or when every node that belongs to a person on the tailnet
// belongs to one person (then joining the tailnet was the check, tagged nodes
// included). A node shared in from another tailnet never is.
func TestTailnetIsYoursByPerson(t *testing.T) {
	tags := func(t ...string) *views.Slice[string] {
		v := views.SliceOf(t)
		return &v
	}
	st := func(self *ipnstate.PeerStatus, peers ...*ipnstate.PeerStatus) *ipnstate.Status {
		out := &ipnstate.Status{BackendState: "Running", Self: self, Peer: map[key.NodePublic]*ipnstate.PeerStatus{}}
		for _, p := range peers {
			out.Peer[key.NewNode().Public()] = p
		}
		return out
	}
	untaggedSelf := &ipnstate.PeerStatus{ID: "self", UserID: 42, Online: true}
	taggedSelf := &ipnstate.PeerStatus{ID: "self", UserID: 2147455579, Online: true, Tags: tags("tag:dev")}
	otherPerson := &ipnstate.PeerStatus{ID: "other", UserID: 99, Online: true}

	for _, tc := range []struct {
		name   string
		st     *ipnstate.Status
		user   tailcfg.UserID
		tagged bool
		sharee bool
		want   bool
	}{
		{"same person", st(untaggedSelf, otherPerson), 42, false, false, true},
		{"another person", st(untaggedSelf, otherPerson), 99, false, false, false},
		{"a new person on a one-person tailnet", st(untaggedSelf), 43, false, false, false},
		{"tagged node on a one-person tailnet", st(untaggedSelf), 0, true, false, true},
		{"tagged node on a two-person tailnet", st(untaggedSelf, otherPerson), 0, true, false, false},
		{"tagged nodes only (Headscale)", st(taggedSelf), 0, true, false, true},
		{"a person seen from a tagged node", st(taggedSelf, &ipnstate.PeerStatus{ID: "p", UserID: 42, Online: true}), 42, false, false, true},
		{"shared in from another tailnet", st(untaggedSelf), 42, false, true, false},
		{"no status", nil, 42, false, false, false},
	} {
		if got := tailnetIsYours(tc.st, tc.user, tc.tagged, tc.sharee); got != tc.want {
			t.Errorf("%s: tailnetIsYours = %v, want %v", tc.name, got, tc.want)
		}
	}

	s := st(untaggedSelf)
	if tailnetPeerIsYours(s, &ipnstate.PeerStatus{ID: "off", UserID: 42}) {
		t.Error("an offline node was taken for one of your devices")
	}
	if tailnetPeerIsYours(s, untaggedSelf) {
		t.Error("this node was taken for another of your devices")
	}
	if !tailnetPeerIsYours(s, &ipnstate.PeerStatus{ID: "mac", UserID: 42, Online: true}) {
		t.Error("your own online node was not one of your devices")
	}
}

// A tailnet caller that is yours is admitted as such, two tagged nodes keep
// distinct identities, and a caller of another person is not admitted.
func TestTailnetCallerPrincipal(t *testing.T) {
	s := managementServer(t)
	st := runningTailnetStatus()
	tagged := func(name string) *apitype.WhoIsResponse {
		return &apitype.WhoIsResponse{
			Node:        &tailcfg.Node{Name: name, Tags: []string{"tag:dev"}, User: 999},
			UserProfile: &tailcfg.UserProfile{ID: 999, LoginName: "tagged-devices@example.com"},
		}
	}
	pA := classifyTailscaleCaller(tagged("dev-machine.ts.example.net."), st, "100.64.0.2:54321", "tsnet", "tailscale")
	if pA.Kind != kongproto.PrincipalKindExternal || pA.Admission != kongproto.AdmissionTailscale || !s.checkAdmission(pA) {
		t.Fatalf("a tagged node on a one-person tailnet = %+v, want admitted", pA)
	}
	if pA.TailnetLogin != "" || pA.TailnetUserID != 0 {
		t.Fatalf("a tagged node must not carry a person: %+v", pA)
	}
	pB := classifyTailscaleCaller(tagged("other-box.ts.example.net."), st, "100.64.0.8:54321", "tsnet", "tailscale")
	if !s.samePrincipalIdentity(pA, pA) {
		t.Fatal("expected tagged caller A to match itself for terminal ticket redemption")
	}
	if s.samePrincipalIdentity(pA, pB) {
		t.Fatal("expected two distinct tagged nodes to have distinct principal identities")
	}

	owner := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{Name: "laptop.ts.example.net.", User: 42},
		UserProfile: &tailcfg.UserProfile{ID: 42, LoginName: "owner@example.com"},
	}
	if p := classifyTailscaleCaller(owner, st, "100.64.0.3:1", "tsnet", "tailscale"); p.Admission != kongproto.AdmissionTailscale || p.TailnetLogin != "owner@example.com" {
		t.Fatalf("your own login = %+v, want admitted", p)
	}
	other := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{Name: "colleague.ts.example.net.", User: 43},
		UserProfile: &tailcfg.UserProfile{ID: 43, LoginName: "colleague@example.com"},
	}
	if p := classifyTailscaleCaller(other, st, "100.64.0.4:1", "tsnet", "tailscale"); p.Kind != "anonymous" || s.checkAdmission(p) {
		t.Fatalf("another person = %+v, want refused", p)
	}
	shared := &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{Name: "shared.ts.example.net.", User: 42, Sharer: 77},
		UserProfile: &tailcfg.UserProfile{ID: 42, LoginName: "owner@example.com"},
	}
	if p := classifyTailscaleCaller(shared, st, "100.64.0.5:1", "tsnet", "tailscale"); s.checkAdmission(p) {
		t.Fatalf("a node shared in = %+v, want refused", p)
	}
	if p := classifyTailscaleCaller(nil, st, "100.64.0.6:1", "tsnet", "tailscale"); s.checkAdmission(p) {
		t.Fatalf("an unknown caller = %+v, want refused", p)
	}
}
