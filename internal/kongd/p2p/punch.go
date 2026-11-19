package p2p

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	punchPacketLen = 48
	punchKindProbe = 1
	punchKindAck   = 2

	punchProbeInterval    = 150 * time.Millisecond
	symmetricPortSprayRad = 12
)

// EncodePunchPacket constructs a 48-byte authenticated KPG1 UDP punch packet.
// Layout: [0]=0x1b, [1..5]="KPG1", [5]=kind, [6..22]=sessionID16, [22..46]=HMAC-SHA256[:24], [46..48]=seq
func EncodePunchPacket(kind byte, sessionID [16]byte, key []byte, seq uint16) []byte {
	pkt := make([]byte, punchPacketLen)
	pkt[0] = punchMagicByte
	pkt[1] = 'K'
	pkt[2] = 'P'
	pkt[3] = 'G'
	pkt[4] = '1'
	pkt[5] = kind
	copy(pkt[6:22], sessionID[:])
	binary.BigEndian.PutUint16(pkt[46:48], seq)

	mac := hmac.New(sha256.New, key)
	mac.Write(pkt[0:22])
	mac.Write(pkt[46:48])
	sum := mac.Sum(nil)
	copy(pkt[22:46], sum[:24])
	return pkt
}

// VerifyPunchPacket validates a 48-byte KPG1 packet against key, returning kind and sessionID.
func VerifyPunchPacket(pkt []byte, key []byte) (byte, [16]byte, bool) {
	var sid [16]byte
	if !isPunchPacket(pkt) || len(key) == 0 {
		return 0, sid, false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write(pkt[0:22])
	mac.Write(pkt[46:48])
	expected := mac.Sum(nil)
	if !hmac.Equal(pkt[22:46], expected[:24]) {
		return 0, sid, false
	}
	copy(sid[:], pkt[6:22])
	return pkt[5], sid, true
}

// SignOffer computes the hex HMAC-SHA256 authenticating a PunchOffer with the target host's punch key.
func SignOffer(o PunchOffer, key []byte) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "offer|%s|%s|%s|%s|%d|", o.SessionID, o.FromHostID, o.TargetHostID, o.NATType, o.SentAtUnix)
	for _, c := range o.Candidates {
		fmt.Fprintf(mac, "%s=%s;", c.Kind, c.Addr)
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyOffer validates a PunchOffer's HMAC and freshness window (<= 60s old).
func VerifyOffer(o PunchOffer, key []byte, now time.Time) bool {
	if len(key) == 0 || strings.TrimSpace(o.SessionID) == "" || strings.TrimSpace(o.HMAC) == "" {
		return false
	}
	if o.SentAtUnix <= 0 {
		return false
	}
	age := now.Unix() - o.SentAtUnix
	if age < -30 || age > 60 {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(o.HMAC))
	if err != nil {
		return false
	}
	want, _ := hex.DecodeString(SignOffer(o, key))
	return hmac.Equal(got, want)
}

// SignAnswer computes the hex HMAC-SHA256 authenticating a PunchAnswer with the target host's punch key.
func SignAnswer(a PunchAnswer, key []byte) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "answer|%s|%s|%s|%d|", a.SessionID, a.FromHostID, a.NATType, a.SentAtUnix)
	for _, c := range a.Candidates {
		fmt.Fprintf(mac, "%s=%s;", c.Kind, c.Addr)
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyAnswer validates a PunchAnswer's HMAC and freshness window.
func VerifyAnswer(a PunchAnswer, key []byte, now time.Time) bool {
	if len(key) == 0 || strings.TrimSpace(a.SessionID) == "" || strings.TrimSpace(a.HMAC) == "" {
		return false
	}
	age := now.Unix() - a.SentAtUnix
	if age < -30 || age > 60 {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(a.HMAC))
	if err != nil {
		return false
	}
	want, _ := hex.DecodeString(SignAnswer(a, key))
	return hmac.Equal(got, want)
}

type punchSession struct {
	id        [16]byte
	key       []byte
	expiresAt time.Time
	hitCh     chan *net.UDPAddr
}

// PunchCoordinator manages concurrent authenticated UDP hole punching sessions on top of
// a DemuxPacketConn. Unauthenticated packets are dropped silently with zero outbound traffic.
type PunchCoordinator struct {
	demux *DemuxPacketConn

	mu       sync.Mutex
	sessions map[[16]byte]*punchSession
}

// NewPunchCoordinator attaches a punch coordinator to demux.
func NewPunchCoordinator(demux *DemuxPacketConn) *PunchCoordinator {
	pc := &PunchCoordinator{
		demux:    demux,
		sessions: make(map[[16]byte]*punchSession),
	}
	demux.SetPunchHandler(pc.handlePacket)
	return pc
}

func (pc *PunchCoordinator) handlePacket(pkt []byte, from net.Addr) {
	if !isPunchPacket(pkt) {
		return
	}
	udpFrom, ok := from.(*net.UDPAddr)
	if !ok {
		return
	}
	var sid [16]byte
	copy(sid[:], pkt[6:22])

	pc.mu.Lock()
	sess := pc.sessions[sid]
	now := time.Now()
	if sess != nil && now.After(sess.expiresAt) {
		delete(pc.sessions, sid)
		sess = nil
	}
	pc.mu.Unlock()
	if sess == nil {
		// Unknown or expired session: silently drop (no UDP reflection).
		return
	}
	kind, _, valid := VerifyPunchPacket(pkt, sess.key)
	if !valid {
		return
	}
	if kind == punchKindProbe {
		seq := binary.BigEndian.Uint16(pkt[46:48])
		ack := EncodePunchPacket(punchKindAck, sid, sess.key, seq)
		_, _ = pc.demux.WriteRaw(ack, udpFrom)
	}
	select {
	case sess.hitCh <- cloneUDPAddr(udpFrom):
	default:
	}
}

// Punch actively sends authenticated KPG1 probes to peerCandidates until the peer's NAT hole
// opens (receiving a valid KPG1 probe or ack from the peer) or ctx expires.
func (pc *PunchCoordinator) Punch(ctx context.Context, sessionID string, key []byte, peerCandidates []Candidate, localNAT, peerNAT NATType) (*net.UDPAddr, error) {
	if len(key) == 0 {
		return nil, errors.New("missing punch key")
	}
	targets := expandPunchTargets(peerCandidates, localNAT, peerNAT)
	if len(targets) == 0 {
		return nil, errors.New("no valid UDP punch candidates")
	}

	sid := SessionIDBytes(sessionID)
	sess := &punchSession{
		id:        sid,
		key:       append([]byte(nil), key...),
		expiresAt: time.Now().Add(20 * time.Second),
		hitCh:     make(chan *net.UDPAddr, 8),
	}
	pc.mu.Lock()
	pc.sessions[sid] = sess
	pc.mu.Unlock()
	defer func() {
		pc.mu.Lock()
		if pc.sessions[sid] == sess {
			delete(pc.sessions, sid)
		}
		pc.mu.Unlock()
	}()

	var seq uint16 = 1
	sendBurst := func() {
		pkt := EncodePunchPacket(punchKindProbe, sid, key, seq)
		seq++
		for _, target := range targets {
			_, _ = pc.demux.WriteRaw(pkt, target)
		}
	}

	sendBurst()
	ticker := time.NewTicker(punchProbeInterval)
	defer ticker.Stop()

	for {
		select {
		case hit := <-sess.hitCh:
			// Send one confirming probe/ack back so the peer's hitCh also wakes immediately.
			confirm := EncodePunchPacket(punchKindAck, sid, key, seq)
			_, _ = pc.demux.WriteRaw(confirm, hit)
			return hit, nil
		case <-ticker.C:
			sendBurst()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func expandPunchTargets(candidates []Candidate, localNAT, peerNAT NATType) []*net.UDPAddr {
	var out []*net.UDPAddr
	seen := make(map[string]struct{})
	add := func(ip net.IP, port int) {
		if ip == nil || port <= 0 || port > 65535 {
			return
		}
		addr := &net.UDPAddr{IP: ip, Port: port}
		key := addr.String()
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, addr)
		}
	}

	for _, c := range candidates {
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(c.Addr))
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if ip == nil {
			continue
		}
		add(ip, port)
		// Easy-Symmetric assist: when peer has sequential/nearby symmetric port allocation
		// and local side is cone/public, probe a tight ±12 port window around its srflx port.
		if c.Kind == "srflx" && peerNAT == NATSymmetric && (localNAT == NATCone || localNAT == NATPublic) {
			for d := 1; d <= symmetricPortSprayRad; d++ {
				if port+d <= 65535 {
					add(ip, port+d)
				}
				if port-d >= 1024 {
					add(ip, port-d)
				}
			}
		}
	}
	return out
}

func cloneUDPAddr(a *net.UDPAddr) *net.UDPAddr {
	if a == nil {
		return nil
	}
	cp := *a
	if a.IP != nil {
		cp.IP = append(net.IP(nil), a.IP...)
	}
	return &cp
}
