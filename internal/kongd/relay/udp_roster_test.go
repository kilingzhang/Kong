package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kong/internal/kongnet/mesh"
)

func TestUDPRelayCookieAuthForwardAndReplayRejection(t *testing.T) {
	const token = "secret-relay-token"
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP server: %v", err)
	}
	defer srvConn.Close()
	srvAddr := srvConn.LocalAddr().(*net.UDPAddr)

	udpSrv := NewUDPRelayServer(token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = udpSrv.Serve(ctx, srvConn) }()

	registerPeer := func(peerID [udpPeerIDLen]byte) *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP peer: %v", err)
		}
		var hello [1 + udpPeerIDLen + 8]byte
		hello[0] = udpMsgHello
		copy(hello[1:1+udpPeerIDLen], peerID[:])
		binary.BigEndian.PutUint64(hello[1+udpPeerIDLen:], 0x11223344)
		if _, err := c.WriteToUDP(hello[:], srvAddr); err != nil {
			t.Fatalf("write hello: %v", err)
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 128)
		n, _, err := c.ReadFromUDP(buf)
		if err != nil || n != 1+8+8+udpCookieLen || buf[0] != udpMsgCookie {
			t.Fatalf("read cookie failed: n=%d err=%v", n, err)
		}
		issued := buf[9:17]
		cookie := buf[17 : 17+udpCookieLen]
		auth := ComputeUDPRegisterAuth(token, peerID[:], cookie)

		var reg [1 + udpPeerIDLen + 8 + udpCookieLen + 32]byte
		reg[0] = udpMsgRegister
		copy(reg[1:1+udpPeerIDLen], peerID[:])
		copy(reg[1+udpPeerIDLen:1+udpPeerIDLen+8], issued)
		copy(reg[1+udpPeerIDLen+8:1+udpPeerIDLen+8+udpCookieLen], cookie)
		copy(reg[1+udpPeerIDLen+8+udpCookieLen:], auth)
		if _, err := c.WriteToUDP(reg[:], srvAddr); err != nil {
			t.Fatalf("write register: %v", err)
		}
		return c
	}

	var peerA, peerB [udpPeerIDLen]byte
	peerA[0] = 0xAA
	peerB[0] = 0xBB
	connA := registerPeer(peerA)
	defer connA.Close()
	connB := registerPeer(peerB)
	defer connB.Close()
	time.Sleep(30 * time.Millisecond)

	buildForward := func(seq uint64, payload []byte) []byte {
		pkt := make([]byte, 1+udpPeerIDLen*2+8+len(payload))
		pkt[0] = udpMsgForward
		copy(pkt[1:1+udpPeerIDLen], peerA[:])
		copy(pkt[1+udpPeerIDLen:1+udpPeerIDLen*2], peerB[:])
		binary.BigEndian.PutUint64(pkt[1+udpPeerIDLen*2:1+udpPeerIDLen*2+8], seq)
		copy(pkt[1+udpPeerIDLen*2+8:], payload)
		return pkt
	}

	// Send seq=1 from A -> B.
	pkt1 := buildForward(1, []byte("opaque-ciphertext-1"))
	if _, err := connA.WriteToUDP(pkt1, srvAddr); err != nil {
		t.Fatalf("send pkt1: %v", err)
	}
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	rx := make([]byte, 256)
	n, _, err := connB.ReadFromUDP(rx)
	if err != nil {
		t.Fatalf("peerB did not receive forwarded datagram: %v", err)
	}
	if !bytes.Equal(rx[:n], pkt1) {
		t.Fatalf("forwarded datagram mutated")
	}

	// Replay exact seq=1 must be dropped!
	_, _ = connA.WriteToUDP(pkt1, srvAddr)
	_ = connB.SetReadDeadline(time.Now().Add(80 * time.Millisecond))
	if n2, _, err := connB.ReadFromUDP(rx); err == nil {
		t.Fatalf("expected replayed seq=1 to be dropped, got %d bytes", n2)
	}
}

func TestRelaySignedRosterCoordination(t *testing.T) {
	srv := NewServer("tok-123", nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	roster, err := SignRoster(priv, mesh.SignedRoster{
		NetworkID: "net-xyz",
		Revision:  2,
		Entries: []mesh.RosterEntry{
			{HostID: "mac-1", Label: "Mac Studio"},
			{HostID: "linux-1", Label: "Build Box"},
		},
	})
	if err != nil {
		t.Fatalf("SignRoster: %v", err)
	}
	raw, _ := json.Marshal(roster)

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/mesh/roster", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer tok-123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST roster failed: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Stale revision 1 must be rejected with 409 Conflict.
	stale, _ := SignRoster(priv, mesh.SignedRoster{NetworkID: "net-xyz", Revision: 1})
	staleRaw, _ := json.Marshal(stale)
	reqStale, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/mesh/roster", bytes.NewReader(staleRaw))
	reqStale.Header.Set("Authorization", "Bearer tok-123")
	respStale, err := http.DefaultClient.Do(reqStale)
	if err != nil || respStale.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for stale roster, got %v err=%v", respStale, err)
	}
	respStale.Body.Close()

	// GET returns the signed roster cleanly.
	reqGet, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/mesh/roster?net=net-xyz", nil)
	reqGet.Header.Set("Authorization", "Bearer tok-123")
	respGet, err := http.DefaultClient.Do(reqGet)
	if err != nil || respGet.StatusCode != http.StatusOK {
		t.Fatalf("GET roster failed: resp=%v err=%v", respGet, err)
	}
	defer respGet.Body.Close()
	var got mesh.SignedRoster
	if err := json.NewDecoder(respGet.Body).Decode(&got); err != nil {
		t.Fatalf("decode roster: %v", err)
	}
	if got.Revision != 2 || len(got.Entries) != 2 {
		t.Fatalf("unexpected roster: %+v", got)
	}
}
