package relay

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"
)

// Authenticated zero-trust UDP datagram relay embedded in `kong relay serve`.
// Wire protocol (all packets prefixed by 1-byte type):
//   0x01 HELLO:    [0x01][16-byte peerID][8-byte clientNonce]
//   0x02 COOKIE:   [0x02][8-byte clientNonce][8-byte issuedUnix][16-byte hmacCookie]
//   0x03 REGISTER: [0x03][16-byte peerID][8-byte issuedUnix][16-byte hmacCookie][32-byte tokenHMAC]
//   0x04 FORWARD:  [0x04][16-byte srcPeerID][16-byte dstPeerID][8-byte seq][opaque E2E ciphertext...]
//
// Security properties:
//   - Stateless address-proof cookie (HELLO -> COOKIE -> REGISTER) prevents UDP
//     reflection / amplification attacks.
//   - Token HMAC verifies the relay bearer secret without transmitting it in plaintext.
//   - 1024-wide sliding-window sequence bitmap rejects replayed datagrams per peer.
//   - Per-peer token bucket rate limiter bounds forwarding throughput.
const (
	udpMsgHello    byte = 0x01
	udpMsgCookie   byte = 0x02
	udpMsgRegister byte = 0x03
	udpMsgForward  byte = 0x04

	udpPeerIDLen     = 16
	udpCookieLen     = 16
	udpCookieTTL     = 60 * time.Second
	udpReplayWinSize = 1024
	udpPeerIdleTTL   = 5 * time.Minute
	udpMaxPacketSize = 1500
)

type udpPeerState struct {
	peerID     [udpPeerIDLen]byte
	addr       *net.UDPAddr
	lastSeen   time.Time
	maxSeq     uint64
	replayMask [udpReplayWinSize / 64]uint64
	tokens     float64
	lastRefill time.Time
}

func (p *udpPeerState) checkReplay(seq uint64) bool {
	if seq == 0 {
		return false
	}
	if p.maxSeq == 0 {
		p.maxSeq = seq
		p.replayMask[0] = 1
		return true
	}
	if seq > p.maxSeq {
		shift := seq - p.maxSeq
		if shift >= udpReplayWinSize {
			clear(p.replayMask[:])
		} else {
			shiftBitmap(p.replayMask[:], shift)
		}
		p.maxSeq = seq
		p.replayMask[0] |= 1
		return true
	}
	diff := p.maxSeq - seq
	if diff >= udpReplayWinSize {
		return false
	}
	word := diff / 64
	bit := diff % 64
	if (p.replayMask[word] & (1 << bit)) != 0 {
		return false
	}
	p.replayMask[word] |= 1 << bit
	return true
}

func shiftBitmap(words []uint64, shift uint64) {
	wordShift := int(shift / 64)
	bitShift := shift % 64
	for i := len(words) - 1; i >= 0; i-- {
		var v uint64
		if i-wordShift >= 0 {
			v = words[i-wordShift] << bitShift
			if bitShift > 0 && i-wordShift-1 >= 0 {
				v |= words[i-wordShift-1] >> (64 - bitShift)
			}
		}
		words[i] = v
	}
}

func (p *udpPeerState) allowRate(now time.Time, ratePerSec, burst float64) bool {
	if p.lastRefill.IsZero() {
		p.lastRefill = now
		p.tokens = burst
	} else {
		elapsed := now.Sub(p.lastRefill).Seconds()
		if elapsed > 0 {
			p.tokens += elapsed * ratePerSec
			if p.tokens > burst {
				p.tokens = burst
			}
			p.lastRefill = now
		}
	}
	if p.tokens < 1.0 {
		return false
	}
	p.tokens -= 1.0
	return true
}

// UDPRelayServer forwards opaque E2E-encrypted UDP datagrams between
// authenticated Kong peers inside the single `kong relay serve` binary.
type UDPRelayServer struct {
	token       string
	cookieKey   [32]byte
	ratePerSec  float64
	burst       float64
	now         func() time.Time

	mu    sync.Mutex
	conn  *net.UDPConn
	peers map[[udpPeerIDLen]byte]*udpPeerState
}

func NewUDPRelayServer(token string) *UDPRelayServer {
	s := &UDPRelayServer{
		token:      token,
		ratePerSec: 2000, // 2000 pps/peer (~20 Mbps @ 1200B MTU)
		burst:      400,
		now:        time.Now,
		peers:      make(map[[udpPeerIDLen]byte]*udpPeerState),
	}
	_, _ = rand.Read(s.cookieKey[:])
	return s
}

func (s *UDPRelayServer) Serve(ctx context.Context, conn *net.UDPConn) error {
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()

	buf := make([]byte, udpMaxPacketSize+64)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if n < 1 || n > udpMaxPacketSize || src == nil {
			continue
		}
		s.handlePacket(conn, src, buf[:n])
	}
}

func (s *UDPRelayServer) computeCookie(peerID []byte, addr *net.UDPAddr, issuedUnix int64) [udpCookieLen]byte {
	mac := hmac.New(sha256.New, s.cookieKey[:])
	mac.Write(peerID)
	mac.Write(addr.IP.To16())
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], uint16(addr.Port))
	mac.Write(portBuf[:])
	var tsBuf [8]byte
	binary.BigEndian.PutUint64(tsBuf[:], uint64(issuedUnix))
	mac.Write(tsBuf[:])
	sum := mac.Sum(nil)
	var out [udpCookieLen]byte
	copy(out[:], sum[:udpCookieLen])
	return out
}

func ComputeUDPRegisterAuth(token string, peerID []byte, cookie []byte) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("kong.udp.relay.reg.v1:"))
	mac.Write(peerID)
	mac.Write(cookie)
	return mac.Sum(nil)
}

func (s *UDPRelayServer) handlePacket(conn *net.UDPConn, src *net.UDPAddr, pkt []byte) {
	now := s.now().UTC()
	switch pkt[0] {
	case udpMsgHello:
		// [0x01][16B peerID][8B nonce]
		if len(pkt) != 1+udpPeerIDLen+8 {
			return
		}
		peerID := pkt[1 : 1+udpPeerIDLen]
		nonce := pkt[1+udpPeerIDLen : 1+udpPeerIDLen+8]
		issued := now.Unix()
		cookie := s.computeCookie(peerID, src, issued)
		var resp [1 + 8 + 8 + udpCookieLen]byte
		resp[0] = udpMsgCookie
		copy(resp[1:9], nonce)
		binary.BigEndian.PutUint64(resp[9:17], uint64(issued))
		copy(resp[17:17+udpCookieLen], cookie[:])
		_, _ = conn.WriteToUDP(resp[:], src)

	case udpMsgRegister:
		// [0x03][16B peerID][8B issuedUnix][16B cookie][32B tokenHMAC]
		if len(pkt) != 1+udpPeerIDLen+8+udpCookieLen+32 {
			return
		}
		var peerID [udpPeerIDLen]byte
		copy(peerID[:], pkt[1:1+udpPeerIDLen])
		issued := int64(binary.BigEndian.Uint64(pkt[1+udpPeerIDLen : 1+udpPeerIDLen+8]))
		gotCookie := pkt[1+udpPeerIDLen+8 : 1+udpPeerIDLen+8+udpCookieLen]
		gotAuth := pkt[1+udpPeerIDLen+8+udpCookieLen:]

		age := now.Unix() - issued
		if age < -10 || age > int64(udpCookieTTL.Seconds()) {
			return
		}
		wantCookie := s.computeCookie(peerID[:], src, issued)
		if !hmac.Equal(gotCookie, wantCookie[:]) {
			return
		}
		if s.token != "" {
			wantAuth := ComputeUDPRegisterAuth(s.token, peerID[:], gotCookie)
			if !hmac.Equal(gotAuth, wantAuth) {
				return
			}
		}

		s.mu.Lock()
		st := s.peers[peerID]
		if st == nil {
			st = &udpPeerState{peerID: peerID}
			s.peers[peerID] = st
		}
		addrCopy := *src
		st.addr = &addrCopy
		st.lastSeen = now
		s.mu.Unlock()

	case udpMsgForward:
		// [0x04][16B srcPeerID][16B dstPeerID][8B seq][ciphertext...]
		const hdrLen = 1 + udpPeerIDLen + udpPeerIDLen + 8
		if len(pkt) <= hdrLen {
			return
		}
		var srcID, dstID [udpPeerIDLen]byte
		copy(srcID[:], pkt[1:1+udpPeerIDLen])
		copy(dstID[:], pkt[1+udpPeerIDLen:1+udpPeerIDLen*2])
		seq := binary.BigEndian.Uint64(pkt[1+udpPeerIDLen*2 : hdrLen])

		s.mu.Lock()
		srcPeer := s.peers[srcID]
		dstPeer := s.peers[dstID]
		if srcPeer == nil || dstPeer == nil || srcPeer.addr == nil || dstPeer.addr == nil {
			s.mu.Unlock()
			return
		}
		if !srcPeer.addr.IP.Equal(src.IP) || srcPeer.addr.Port != src.Port {
			s.mu.Unlock()
			return
		}
		if now.Sub(dstPeer.lastSeen) > udpPeerIdleTTL {
			delete(s.peers, dstID)
			s.mu.Unlock()
			return
		}
		if !srcPeer.checkReplay(seq) || !srcPeer.allowRate(now, s.ratePerSec, s.burst) {
			s.mu.Unlock()
			return
		}
		srcPeer.lastSeen = now
		dstAddr := *dstPeer.addr
		s.mu.Unlock()

		_, _ = conn.WriteToUDP(pkt, &dstAddr)
	}
}
