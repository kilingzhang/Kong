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

// The introduction service swaps cards only with devices Tailscale shows to
// be the user's: the caller joins the user's devices here and gets this
// device's card back, so each side adds the other even when the tailnet lets
// only one of them reach the other.
func TestTailnetCardSwapAddsTheCaller(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.hostID = "hostid:magic-b"
	s.mu.Unlock()
	fake := s.transports.tailnet.(*fakeTailnet)
	caller := testTailnetPeer("hostid:dev-a", "kong-dev", "a1", "100.64.0.7")

	// Not yours: no card, and the caller is not added.
	fake.ownerPrincipal = &kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tsnet"}
	if w := tailnetIntroRequest(t, s, http.MethodPost, tailnetIntroCardPath, caller.Card); w.Code != http.StatusForbidden {
		t.Fatalf("card for a caller that is not yours = %d, want 403", w.Code)
	}
	if _, member := s.devicesList().member(caller.IrohEndpointID); member {
		t.Fatal("a caller that is not yours was added")
	}

	fake.ownerPrincipal = &kongproto.Principal{
		Kind:        kongproto.PrincipalKindExternal,
		Admission:   kongproto.AdmissionTailscale,
		Transport:   "tsnet",
		TailnetNode: "kong-dev.ts.example",
	}
	if w := tailnetIntroRequest(t, s, http.MethodGet, tailnetIntroCardPath, nil); w.Code == http.StatusOK {
		t.Fatal("the card is handed out without a card in return")
	}
	w := tailnetIntroRequest(t, s, http.MethodPost, tailnetIntroCardPath, caller.Card)
	var card kongproto.NodeCard
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &card) != nil || card.HostID != "hostid:magic-b" {
		t.Fatalf("card = %d %s, want this device's card", w.Code, w.Body.String())
	}
	entry, member := s.devicesList().member(caller.IrohEndpointID)
	if !member || entry.AddedVia != kongproto.DeviceAddedTailscale {
		t.Fatalf("caller entry = %+v member=%v, want added by its Tailscale account", entry, member)
	}
	if hostRecordFor(s, "hostid:dev-a") == "" {
		t.Fatal("no record to reach the caller by")
	}

	// A card naming this device adds nothing.
	self := testTailnetPeer("hostid:magic-b", "me", "b2", "100.64.0.8")
	if w := tailnetIntroRequest(t, s, http.MethodPost, tailnetIntroCardPath, self.Card); w.Code != http.StatusOK {
		t.Fatalf("own card = %d", w.Code)
	}
	if _, member := s.devicesList().member(self.IrohEndpointID); member {
		t.Fatal("a card naming this device added a device")
	}
}

// Cards are swapped with the first of a device's tailnet addresses that
// answers.
func TestSwapTailnetCardsTriesAddressesInOrder(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "This tailnet device is not one of your devices.", http.StatusForbidden)
	}))
	defer refusing.Close()
	var sent kongproto.NodeCard
	answering := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tailnetIntroCardPath || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		writeJSON(w, http.StatusOK, kongproto.NodeCard{
			Version:  kongproto.NodeCardVersion,
			HostID:   "hostid:dev-magic",
			Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("d9", 32)}},
		})
	}))
	defer answering.Close()

	host := func(u string) string { return strings.TrimPrefix(u, "http://") }
	ctx := context.Background()
	hc := answering.Client()
	self := *testTailnetPeer("hostid:self", "self", "e5", "100.64.0.1").Card
	card, err := swapTailnetCards(ctx, hc, []string{host(refusing.URL), host(answering.URL)}, self)
	if err != nil || card.HostID != "hostid:dev-magic" || card.DeviceKey() != strings.Repeat("d9", 32) {
		t.Fatalf("card = %+v (%v)", card, err)
	}
	if sent.HostID != "hostid:self" || sent.DeviceKey() != self.DeviceKey() {
		t.Fatalf("the device got %+v, want this device's card", sent)
	}
	if _, err := swapTailnetCards(ctx, hc, []string{host(refusing.URL)}, self); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a refusing device gave err=%v, want its 403", err)
	}
}
