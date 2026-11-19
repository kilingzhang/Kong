package relay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"encoding/binary"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseRelayURL(t *testing.T) {
	cfg, err := ParseURL("kong-relay://secret123@relay.example.com:8443?fp=sha256:" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatalf("ParseURL kong-relay: %v", err)
	}
	if cfg.Kind != KindKongRelay || cfg.Token != "secret123" || cfg.Host != "relay.example.com:8443" || !cfg.UseTLS {
		t.Fatalf("unexpected kong-relay config: %+v", cfg)
	}

	turnCfg, err := ParseURL("turn://alice:pass456@turn.example.com:3478")
	if err != nil {
		t.Fatalf("ParseURL turn: %v", err)
	}
	if turnCfg.Kind != KindTURN || turnCfg.Username != "alice" || turnCfg.Password != "pass456" || turnCfg.Host != "turn.example.com:3478" {
		t.Fatalf("unexpected turn config: %+v", turnCfg)
	}

	if _, err := ParseURL("ftp://bad.example.com"); err == nil {
		t.Fatalf("expected invalid scheme error")
	}
}

func TestKongRelayEndToEndBytePipeAndAuth(t *testing.T) {
	srv := NewServer("super-secret-relay-token", nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	relayURL := strings.Replace(ts.URL, "http://", "kong-relay://super-secret-relay-token@", 1) + "?insecure=1"
	cfg, err := ParseURL(relayURL)
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}

	hostCtx, cancelHost := context.WithCancel(context.Background())
	defer cancelHost()
	ready := make(chan struct{})
	go func() {
		_ = RunHostSession(hostCtx, cfg, "hostid:1111222233334444", func() {
			close(ready)
		}, func(conn net.Conn) {
			defer conn.Close()
			buf := make([]byte, 128)
			n, err := conn.Read(buf)
			if err != nil && err != io.EOF {
				return
			}
			_, _ = conn.Write(append([]byte("relayed:"), buf[:n]...))
		})
	}()

	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatalf("relay host registration timed out")
	}

	// 1. Valid token -> dials host and exchanges opaque bytes cleanly.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cConn, err := DialKongRelay(ctx, cfg, "hostid:1111222233334444")
	if err != nil {
		t.Fatalf("DialKongRelay valid: %v", err)
	}
	defer cConn.Close()
	if _, err := cConn.Write([]byte("ciphertext-payload")); err != nil {
		t.Fatalf("write relayed: %v", err)
	}
	reply := make([]byte, 128)
	n, err := cConn.Read(reply)
	if err != nil && err != io.EOF {
		t.Fatalf("read relayed: %v", err)
	}
	if !bytes.Equal(reply[:n], []byte("relayed:ciphertext-payload")) {
		t.Fatalf("unexpected relay reply: %q", string(reply[:n]))
	}

	// 2. Wrong relay token MUST fail with 401.
	badCfg := cfg
	badCfg.Token = "wrong-token"
	if badConn, err := DialKongRelay(ctx, badCfg, "hostid:1111222233334444"); err == nil {
		badConn.Close()
		t.Fatalf("expected invalid relay token to fail")
	}

	// 3. Unknown host_id MUST fail.
	if badConn, err := DialKongRelay(ctx, cfg, "hostid:9999999999999999"); err == nil {
		badConn.Close()
		t.Fatalf("expected unregistered host_id to fail")
	}
}

func TestTURNClientAllocateAndDataIndication(t *testing.T) {
	// Start a minimal mock RFC 5766 TURN server requiring long-term credentials.
	turnSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock turn: %v", err)
	}
	defer turnSock.Close()

	peerSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock peer: %v", err)
	}
	defer peerSock.Close()

	const wantUser, wantRealm, wantNonce, wantPass = "konguser", "kong.test", "nonce123", "kongpass"
	relayedAddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 54321}

	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := turnSock.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt := buf[:n]
			if len(pkt) < 20 {
				continue
			}
			msgType := binary.BigEndian.Uint16(pkt[0:2])
			var txID [12]byte
			copy(txID[:], pkt[8:20])
			attrs := parseTURNAttrs(pkt)

			switch msgType {
			case turnMsgType(turnMethodAllocate, turnClassRequest):
				if _, hasMI := attrs[turnAttrMessageIntegrity]; !hasMI {
					// Return 401 Unauthorized with REALM + NONCE
					errAttr := []byte{0, 0, 4, 1}
					resp := buildTURNMessageWithTxID(turnMsgType(turnMethodAllocate, turnClassErrorResp), txID, []turnAttr{
						{typ: turnAttrErrorCode, val: errAttr},
						{typ: turnAttrRealm, val: []byte(wantRealm)},
						{typ: turnAttrNonce, val: []byte(wantNonce)},
					}, "", "", "")
					_, _ = turnSock.WriteToUDP(resp, from)
					continue
				}
				// Verify HMAC-SHA1 Message Integrity over packet before MESSAGE-INTEGRITY attr.
				key := md5.Sum([]byte(wantUser + ":" + wantRealm + ":" + wantPass))
				mac := hmac.New(sha1.New, key[:])
				mac.Write(pkt[:len(pkt)-24])
				if !hmac.Equal(mac.Sum(nil), attrs[turnAttrMessageIntegrity]) {
					continue
				}
				resp := buildTURNMessageWithTxID(turnMsgType(turnMethodAllocate, turnClassSuccessResp), txID, []turnAttr{
					{typ: turnAttrXORRelayedAddress, val: encodeXORAddr(relayedAddr, txID)},
				}, "", "", "")
				_, _ = turnSock.WriteToUDP(resp, from)

			case turnMsgType(turnMethodCreatePermission, turnClassRequest):
				resp := buildTURNMessageWithTxID(turnMsgType(turnMethodCreatePermission, turnClassSuccessResp), txID, nil, "", "", "")
				_, _ = turnSock.WriteToUDP(resp, from)

			case turnMsgType(turnMethodSend, turnClassIndication):
				peer, err := parseXORAddr(attrs[turnAttrXORPeerAddress], txID)
				if err != nil {
					continue
				}
				// Echo back as Data Indication from peer!
				ind := buildTURNMessageWithTxID(turnMsgType(turnMethodData, turnClassIndication), txID, []turnAttr{
					{typ: turnAttrXORPeerAddress, val: encodeXORAddr(peer, txID)},
					{typ: turnAttrData, val: append([]byte("turn-echo:"), attrs[turnAttrData]...)},
				}, "", "", "")
				_, _ = turnSock.WriteToUDP(ind, from)
			}
		}
	}()

	cfg, err := ParseURL("turn://" + wantUser + ":" + wantPass + "@" + turnSock.LocalAddr().String())
	if err != nil {
		t.Fatalf("ParseURL: %v", err)
	}
	tc, err := DialTURN(context.Background(), cfg)
	if err != nil {
		t.Fatalf("DialTURN: %v", err)
	}
	defer tc.Close()
	if tc.RelayedAddr().String() != relayedAddr.String() {
		t.Fatalf("unexpected relayed addr: got %s want %s", tc.RelayedAddr(), relayedAddr)
	}
	if _, err := tc.WriteTo([]byte("hello-turn"), peerSock.LocalAddr()); err != nil {
		t.Fatalf("TURN WriteTo: %v", err)
	}
	_ = tc.SetReadDeadline(time.Now().Add(2 * time.Second))
	got := make([]byte, 128)
	n, from, err := tc.ReadFrom(got)
	if err != nil {
		t.Fatalf("TURN ReadFrom: %v", err)
	}
	if string(got[:n]) != "turn-echo:hello-turn" || from.String() != peerSock.LocalAddr().String() {
		t.Fatalf("unexpected TURN echo: %q from %v", string(got[:n]), from)
	}
}
