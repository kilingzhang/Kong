//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func tailnetIntroRequest(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, path, rd)
	w := httptest.NewRecorder()
	s.tailnetIntroHandler().ServeHTTP(w, r)
	return w
}

// The introduction service answers only devices the tailnet admits: it
// hands out this device's card and issues one token per device however
// often it is asked.
func TestTailnetIntroductionIssuesOneTokenPerDevice(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.hostID = "hostid:magic-b"
	s.mu.Unlock()
	fake := s.transports.tailnet.(*fakeTailnet)

	// Not admitted: no card, no token.
	fake.ownerPrincipal = &kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionPairedBearer}
	if w := tailnetIntroRequest(t, s, http.MethodGet, tailnetIntroCardPath, nil); w.Code != http.StatusForbidden {
		t.Fatalf("card for a non-tailnet caller = %d, want 403", w.Code)
	}
	if w := tailnetIntroRequest(t, s, http.MethodPost, tailnetIntroTokenPath, tailnetTokenRequest{HostID: "hostid:dev-a"}); w.Code != http.StatusForbidden {
		t.Fatalf("token for a non-tailnet caller = %d, want 403", w.Code)
	}

	fake.ownerPrincipal = &kongproto.Principal{
		Kind:        kongproto.PrincipalKindExternal,
		Admission:   kongproto.AdmissionTailscale,
		Transport:   "tsnet",
		TailnetNode: "kong-dev.ts.example",
	}
	w := tailnetIntroRequest(t, s, http.MethodGet, tailnetIntroCardPath, nil)
	var card kongproto.NodeCard
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &card) != nil || card.HostID != "hostid:magic-b" {
		t.Fatalf("card = %d %s, want this device's card", w.Code, w.Body.String())
	}

	if w := tailnetIntroRequest(t, s, http.MethodPost, tailnetIntroTokenPath, tailnetTokenRequest{HostID: "hostid:magic-b"}); w.Code != http.StatusBadRequest {
		t.Fatalf("token for this device itself = %d, want 400", w.Code)
	}
	var tokens []string
	for range 2 {
		w := tailnetIntroRequest(t, s, http.MethodPost, tailnetIntroTokenPath, tailnetTokenRequest{HostID: "hostid:dev-a", Label: "kong-dev"})
		var out tailnetTokenResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Token == "" {
			t.Fatalf("token = %d %s", w.Code, w.Body.String())
		}
		tokens = append(tokens, out.Token)
	}
	if _, ok := s.transports.pairing.markAuthenticated(tokens[1]); !ok {
		t.Fatal("the issued token does not authenticate")
	}
	clients, err := s.transports.pairing.list()
	if err != nil {
		t.Fatalf("pairing.list: %v", err)
	}
	n := 0
	for _, cl := range clients {
		if cl.Kind == "tailscale" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("tailnet credentials = %d, want 1", n)
	}
}

// A device that reads this device's card and is not known here yet is met
// in return: the tailnet sync wakes and saves it.
func TestTailnetIntroductionMeetsUnknownDevice(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.network.State = "connected"
	s.mu.Unlock()
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.ownerPrincipal = &kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionTailscale, Transport: "tsnet"}
	woke := make(chan struct{}, 1)
	fake.discoverPeers = func(context.Context) ([]kongproto.DiscoveredHost, error) {
		select {
		case woke <- struct{}{}:
		default:
		}
		return []kongproto.DiscoveredHost{testTailnetPeer("hostid:inbound-magic", "dev-magic", "c4", "100.64.0.9")}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sync := newTailscaleMeshSync(s)
	sync.debounce = 5 * time.Millisecond
	s.mu.Lock()
	s.meshSync.tailscaleMesh = sync
	s.mu.Unlock()
	sync.start(ctx)
	defer s.stopTailscaleAutoMesh()

	if w := tailnetIntroRequest(t, s, http.MethodGet, tailnetIntroCardPath+"?host_id=hostid:inbound-magic", nil); w.Code != http.StatusOK {
		t.Fatalf("card = %d", w.Code)
	}
	select {
	case <-woke:
	case <-time.After(2 * time.Second):
		t.Fatal("an unknown device reading the card did not wake the tailnet sync")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		listed, _ := s.transports.hosts.list(false)
		for _, rec := range listed.Hosts {
			if rec.HostID == "hostid:inbound-magic" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the device that introduced itself was not saved")
}

// A card and a token are read from the first of a device's tailnet
// addresses that answers.
func TestFetchTailnetCardAndTokenTryAddressesInOrder(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "This tailnet device is not admitted.", http.StatusForbidden)
	}))
	defer refusing.Close()
	var gotHostID string
	answering := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tailnetIntroCardPath:
			gotHostID = r.URL.Query().Get("host_id")
			writeJSON(w, http.StatusOK, kongproto.NodeCard{
				Version:  kongproto.NodeCardVersion,
				HostID:   "hostid:dev-magic",
				Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("d9", 32)}},
			})
		case tailnetIntroTokenPath:
			writeJSON(w, http.StatusOK, tailnetTokenResponse{Token: "tok-magic"})
		}
	}))
	defer answering.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, tailnetTokenResponse{})
	}))
	defer empty.Close()

	host := func(u string) string { return strings.TrimPrefix(u, "http://") }
	ctx := context.Background()
	hc := answering.Client()
	card, err := fetchTailnetCard(ctx, hc, []string{host(refusing.URL), host(answering.URL)}, "hostid:self")
	if err != nil || card.HostID != "hostid:dev-magic" || card.DeviceKey() != strings.Repeat("d9", 32) {
		t.Fatalf("card = %+v (%v)", card, err)
	}
	if gotHostID != "hostid:self" {
		t.Fatalf("the card request named %q, want this device", gotHostID)
	}
	if _, err := fetchTailnetCard(ctx, hc, []string{host(refusing.URL)}, "hostid:self"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a refusing device gave err=%v, want its 403", err)
	}
	tok, err := fetchTailnetToken(ctx, hc, []string{host(refusing.URL), host(answering.URL)}, tailnetTokenRequest{HostID: "hostid:self"})
	if err != nil || tok != "tok-magic" {
		t.Fatalf("token = %q (%v)", tok, err)
	}
	if _, err := fetchTailnetToken(ctx, hc, []string{host(empty.URL)}, tailnetTokenRequest{HostID: "hostid:self"}); err == nil {
		t.Fatal("an empty token was accepted")
	}
}
