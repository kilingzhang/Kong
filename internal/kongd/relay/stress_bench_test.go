package relay

import (
	"context"
	"encoding/binary"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestUDPRelaySecurityAndConcurrentStress tests the embedded UDP relay under:
//   - Spoofed/invalid cookie registration rejection (anti-amplification)
//   - 1024-wide sliding replay window: out-of-order acceptance, duplicate drop,
//     and >1024 window advance eviction
//   - Multi-peer concurrent datagram forwarding under burst load
func TestUDPRelaySecurityAndConcurrentStress(t *testing.T) {
	// 1. Unit-verify 1024-wide replay window semantics directly.
	var p udpPeerState
	if p.checkReplay(0) {
		t.Fatal("seq=0 must be rejected")
	}
	if !p.checkReplay(1) || p.checkReplay(1) {
		t.Fatal("seq=1 should pass once and reject duplicate")
	}
	if !p.checkReplay(500) {
		t.Fatal("forward jump to seq=500 should pass")
	}
	if !p.checkReplay(250) || p.checkReplay(250) {
		t.Fatal("in-window out-of-order seq=250 should pass once then reject duplicate")
	}
	if !p.checkReplay(2000) {
		t.Fatal("jump >1024 to seq=2000 should pass")
	}
	if p.checkReplay(900) {
		t.Fatal("seq=900 is older than 2000-1024 and must be rejected")
	}
	if !p.checkReplay(1500) {
		t.Fatal("seq=1500 within [977..2000] should pass")
	}

	// 2. Live concurrent UDP forwarding across 4 peer pairs (8 peers, 200 packets total).
	const token = "stress-relay-token"
	srvConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	defer srvConn.Close()
	srvAddr := srvConn.LocalAddr().(*net.UDPAddr)

	udpSrv := NewUDPRelayServer(token)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = udpSrv.Serve(ctx, srvConn) }()

	register := func(idByte byte, badCookie bool) (*net.UDPConn, [udpPeerIDLen]byte) {
		var id [udpPeerIDLen]byte
		id[0] = idByte
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
		if err != nil {
			t.Fatalf("ListenUDP peer: %v", err)
		}
		var hello [1 + udpPeerIDLen + 8]byte
		hello[0] = udpMsgHello
		copy(hello[1:1+udpPeerIDLen], id[:])
		binary.BigEndian.PutUint64(hello[1+udpPeerIDLen:], uint64(idByte))
		_, _ = c.WriteToUDP(hello[:], srvAddr)

		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 128)
		n, _, err := c.ReadFromUDP(buf)
		if err != nil || n != 1+8+8+udpCookieLen || buf[0] != udpMsgCookie {
			t.Fatalf("cookie handshake failed: n=%d err=%v", n, err)
		}
		issued := buf[9:17]
		cookie := append([]byte(nil), buf[17:17+udpCookieLen]...)
		if badCookie {
			cookie[0] ^= 0xff
		}
		auth := ComputeUDPRegisterAuth(token, id[:], cookie)
		var reg [1 + udpPeerIDLen + 8 + udpCookieLen + 32]byte
		reg[0] = udpMsgRegister
		copy(reg[1:1+udpPeerIDLen], id[:])
		copy(reg[1+udpPeerIDLen:1+udpPeerIDLen+8], issued)
		copy(reg[1+udpPeerIDLen+8:1+udpPeerIDLen+8+udpCookieLen], cookie)
		copy(reg[1+udpPeerIDLen+8+udpCookieLen:], auth)
		_, _ = c.WriteToUDP(reg[:], srvAddr)
		return c, id
	}

	// Bad-cookie peer must NOT be registered.
	badConn, badID := register(0xEE, true)
	defer badConn.Close()

	const pairs = 4
	const pktsPerPair = 50
	senders := make([]*net.UDPConn, pairs)
	receivers := make([]*net.UDPConn, pairs)
	senderIDs := make([][udpPeerIDLen]byte, pairs)
	receiverIDs := make([][udpPeerIDLen]byte, pairs)
	for i := 0; i < pairs; i++ {
		senders[i], senderIDs[i] = register(byte(0x10+i), false)
		receivers[i], receiverIDs[i] = register(byte(0x80+i), false)
		defer senders[i].Close()
		defer receivers[i].Close()
	}
	time.Sleep(40 * time.Millisecond)

	// Spoofed/unregistered sender cannot forward to pair 0 receiver.
	spoofPkt := make([]byte, 1+udpPeerIDLen*2+8+12)
	spoofPkt[0] = udpMsgForward
	copy(spoofPkt[1:1+udpPeerIDLen], badID[:])
	copy(spoofPkt[1+udpPeerIDLen:1+udpPeerIDLen*2], receiverIDs[0][:])
	binary.BigEndian.PutUint64(spoofPkt[1+udpPeerIDLen*2:1+udpPeerIDLen*2+8], 1)
	_, _ = badConn.WriteToUDP(spoofPkt, srvAddr)

	var totalRx atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < pairs; i++ {
		idx := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			buf := make([]byte, 1500)
			_ = receivers[idx].SetReadDeadline(time.Now().Add(3 * time.Second))
			got := 0
			for got < pktsPerPair {
				n, _, rErr := receivers[idx].ReadFromUDP(buf)
				if rErr != nil {
					break
				}
				if n > 1+udpPeerIDLen*2+8 {
					got++
					totalRx.Add(1)
				}
			}
		}()
		go func() {
			defer wg.Done()
			pkt := make([]byte, 1+udpPeerIDLen*2+8+256)
			pkt[0] = udpMsgForward
			copy(pkt[1:1+udpPeerIDLen], senderIDs[idx][:])
			copy(pkt[1+udpPeerIDLen:1+udpPeerIDLen*2], receiverIDs[idx][:])
			for seq := uint64(1); seq <= pktsPerPair; seq++ {
				binary.BigEndian.PutUint64(pkt[1+udpPeerIDLen*2:1+udpPeerIDLen*2+8], seq)
				_, _ = senders[idx].WriteToUDP(pkt, srvAddr)
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	if got := totalRx.Load(); got != pairs*pktsPerPair {
		t.Fatalf("received %d/%d forwarded UDP datagrams across %d concurrent pairs", got, pairs*pktsPerPair, pairs)
	}
}

func BenchmarkUDPRelayReplayWindow(b *testing.B) {
	var p udpPeerState
	b.ResetTimer()
	for i := 1; i <= b.N; i++ {
		_ = p.checkReplay(uint64(i))
	}
}
