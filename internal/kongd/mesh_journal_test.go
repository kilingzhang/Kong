//go:build !ios && !android

package kongd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// TestMeshJournalHoldsTheEvidence checks that a computer's journal holds its
// link events, floods and stalled requests, and the journal a phone
// uploaded on its link, named by that link's key rather than by what the
// upload says.
func TestMeshJournalHoldsTheEvidence(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	const phoneKey = "abababababababababababababababababababababababababababababababab"
	now := time.Now()
	srv.recordLinkEvent(meshconn.LinkEvent{At: now, Peer: "keymac", Event: "connecting", State: meshconn.LinkConnecting})
	srv.recordLinkEvent(meshconn.LinkEvent{At: now, Peer: "keymac", Event: "up", State: meshconn.LinkUp, Path: "relay", RTTMs: 180, PeerBuild: "0.3.0", PeerKind: "computer"})
	srv.recordLinkEvent(meshconn.LinkEvent{At: now, Peer: "keymac", Event: "path_changed", State: meshconn.LinkUp, Reason: "dead", Path: "tailnet", RTTMs: 40,
		Move: &kongproto.PathMove{From: kongproto.PathRoad{Path: "direct", RTTMs: 30, LossPermille: 130}, To: kongproto.PathRoad{Path: "tailnet", RTTMs: 40}}})
	srv.recordPause("keymac", kongrpc.PauseRecord{At: now, Method: "fs.list", For: 5 * time.Second, Cause: kongproto.ErrCodeDeadlineExceeded})
	srv.recordFlood("keymac", kongrpc.FloodRecord{At: now, Method: "fs.list", Rejected: 101})
	srv.recordRequest("keymac", kongrpc.RequestRecord{At: now, Method: "fs.list", Lane: kongproto.LaneNormal, Took: 10 * time.Second, Deadline: 10 * time.Second, Outcome: kongproto.ErrCodeDeadlineExceeded, Path: "relay"})

	phone := kongproto.Principal{Kind: "paired_bearer", PairedClientID: "phone-1", Transport: "link", RemoteAddr: "p2p://" + phoneKey}
	upload := kongproto.MeshJournalUploadInput{Journal: kongproto.MeshJournal{
		Device: "somebody-else", Label: "iPhone", Kind: "phone",
		Requests: []kongproto.RequestJournalEntry{{AtMs: now.UnixMilli(), Device: "keystudio", Method: "session.list", Lane: "normal", DurationMs: 4200, Outcome: "ok", Path: "tailnet"}},
	}}
	payload, _ := json.Marshal(upload)
	if _, apiErr := srv.dispatchMethod(t.Context(), nil, phone, "mesh.journal.upload", payload); apiErr != nil {
		t.Fatalf("upload: %v", apiErr)
	}
	notOnALink := phone
	notOnALink.RemoteAddr = "100.64.0.9:5000"
	if _, apiErr := srv.dispatchMethod(t.Context(), nil, notOnALink, "mesh.journal.upload", payload); apiErr == nil {
		t.Fatal("an upload that did not come on a link was taken")
	}
	if _, apiErr := srv.dispatchMethod(t.Context(), nil, kongproto.Principal{Kind: "anonymous", RemoteAddr: "p2p://x"}, "mesh.links.journal", nil); apiErr == nil {
		t.Fatal("an anonymous caller read the journal")
	}

	raw, apiErr := srv.dispatchMethod(t.Context(), nil, phone, "mesh.links.journal", nil)
	if apiErr != nil {
		t.Fatalf("journal: %v", apiErr)
	}
	var out kongproto.MeshLinksJournalOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	links := out.Self.Links
	if len(links) != 4 || links[0].Event != "up" || links[0].PeerBuild != "0.3.0" || links[0].Path != "relay" ||
		links[1].Event != "path_changed" || links[1].Reason != "dead" || links[1].Move == nil || links[1].Move.From.LossPermille != 130 ||
		links[2].Event != "paused" || links[2].Method != "fs.list" || links[2].PausedMs != 5000 || links[2].Reason != kongproto.ErrCodeDeadlineExceeded ||
		links[3].Event != "flood_detected" || links[3].Method != "fs.list" {
		t.Fatalf("link journal %+v, want the up (not the dial start), the move, the pause and the flood", links)
	}
	if r := out.Self.Requests; len(r) != 1 || r[0].Device != "keymac" || r[0].Outcome != kongproto.ErrCodeDeadlineExceeded || r[0].Path != "relay" {
		t.Fatalf("request journal %+v", r)
	}
	if out.Self.Kind != kongproto.DeviceKindComputer {
		t.Fatalf("self kind %q", out.Self.Kind)
	}
	if len(out.Phones) != 1 || out.Phones[0].Device != phoneKey || out.Phones[0].Label != "iPhone" ||
		len(out.Phones[0].Requests) != 1 || out.Phones[0].UploadedAtMs == 0 {
		t.Fatalf("phone journals %+v", out.Phones)
	}

	// Uploads replace each other, and the oldest phone goes past the bound.
	for i := range maxPhoneJournals + 2 {
		srv.storePhoneJournal(fmt.Sprintf("key%d", i), kongproto.MeshJournal{Label: "phone"})
	}
	if n := len(srv.meshLinksJournal().Phones); n != maxPhoneJournals {
		t.Fatalf("kept %d phone journals, want %d", n, maxPhoneJournals)
	}
}

// TestPairedPhoneOnALinkIsKnownByItsLink checks that a phone that signs in
// with its paired token on its link keeps the link's p2p://<key> address, so
// its journal upload is taken and the link statistics can find its link.
func TestPairedPhoneOnALinkIsKnownByItsLink(t *testing.T) {
	s := managementServer(t)
	const phoneKey = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	h := s.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
		return kongproto.Principal{
			Kind: "anonymous", Admission: kongproto.AdmissionAnonymous,
			Transport: "link", Path: "lan", Display: "lan", RemoteAddr: "p2p://" + phoneKey,
		}, nil
	})
	pair, _ := s.transports.pairing.create(testPairingCard("Phone"), fullDeviceGrants())
	token, err := s.transports.pairing.exchange(pair.Bundle.Token, "iPhone")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(kongproto.MeshJournalUploadInput{Journal: kongproto.MeshJournal{Label: "iPhone", Kind: "phone"}})
	r := httptest.NewRequest("POST", kongproto.RPCPathPrefix+"mesh.journal.upload", bytes.NewReader(body))
	r.RemoteAddr = phoneKey // what the link listener reports: the bare key
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("journal upload on the link: %d %s", w.Code, w.Body.String())
	}
	if p := s.meshLinksJournal().Phones; len(p) != 1 || p[0].Device != phoneKey {
		t.Fatalf("phone journals %+v, want one named by the link key", p)
	}
}
