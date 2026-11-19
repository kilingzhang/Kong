package p2p

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

// simulatedNAT mimics a stateful home/enterprise NAT gateway over loopback UDP:
//   - "cone": Endpoint-Independent Mapping (one external port per internal socket) + Address-Restricted filtering
//     (drops unsolicited inbound packets until internal host sends a packet to that external IP).
//   - "symmetric": Endpoint-Dependent Mapping (allocates a brand new external port per destination IP:Port).
type simulatedNAT struct {
	mode     NATType // NATCone or NATSymmetric
	mu       sync.Mutex
	internal *net.UDPAddr
	// destKey -> external socket (for symmetric) or "" -> external socket (for cone)
	extConns map[string]*net.UDPConn
	allowed  map[string]bool // remote IP allowed back through NAT
	closed   bool
}

type natPacketConn struct {
	nat      *simulatedNAT
	inCh     chan rawPacket
	closeCh  chan struct{}
	deadline time.Time
	mu       sync.Mutex
}

func newSimulatedNATClient(t *testing.T, mode NATType) *natPacketConn {
	t.Helper()
	n := &simulatedNAT{
		mode:     mode,
		extConns: make(map[string]*net.UDPConn),
		allowed:  make(map[string]bool),
	}
	return &natPacketConn{
		nat:     n,
		inCh:    make(chan rawPacket, 256),
		closeCh: make(chan struct{}),
	}
}

func (c *natPacketConn) getOrCreateExt(dst *net.UDPAddr) (*net.UDPConn, error) {
	c.nat.mu.Lock()
	defer c.nat.mu.Unlock()
	if c.nat.closed {
		return nil, net.ErrClosed
	}
	key := ""
	if c.nat.mode == NATSymmetric {
		key = dst.String()
	}
	c.nat.allowed[dst.String()] = true
	if conn, ok := c.nat.extConns[key]; ok {
		return conn, nil
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, err
	}
	c.nat.extConns[key] = conn
	go c.forwardLoop(conn)
	return conn, nil
}

func (c *natPacketConn) forwardLoop(ext *net.UDPConn) {
	buf := make([]byte, maxPacketBytes)
	for {
		n, from, err := ext.ReadFromUDP(buf)
		if err != nil {
			return
		}
		// Stateful NAT filter: DROP any inbound packet from a remote address we haven't sent to!
		c.nat.mu.Lock()
		allowed := c.nat.allowed[from.String()]
		closed := c.nat.closed
		c.nat.mu.Unlock()
		if closed {
			return
		}
		if !allowed {
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		select {
		case c.inCh <- rawPacket{data: pkt, addr: from}:
		default:
		}
	}
}

func (c *natPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	select {
	case pkt := <-c.inCh:
		n := copy(p, pkt.data)
		return n, pkt.addr, nil
	case <-c.closeCh:
		return 0, nil, net.ErrClosed
	}
}

func (c *natPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	udpAddr, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, net.InvalidAddrError("expected *net.UDPAddr")
	}
	ext, err := c.getOrCreateExt(udpAddr)
	if err != nil {
		return 0, err
	}
	return ext.WriteToUDP(p, udpAddr)
}

func (c *natPacketConn) Close() error {
	c.nat.mu.Lock()
	if c.nat.closed {
		c.nat.mu.Unlock()
		return nil
	}
	c.nat.closed = true
	for _, conn := range c.nat.extConns {
		_ = conn.Close()
	}
	c.nat.mu.Unlock()
	close(c.closeCh)
	return nil
}

func (c *natPacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 8421}
}
func (c *natPacketConn) SetDeadline(t time.Time) error      { return nil }
func (c *natPacketConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *natPacketConn) SetWriteDeadline(t time.Time) error { return nil }

func startMockSTUNServer(t *testing.T) string {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen mock stun: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if !isSTUNPacket(buf[:n]) {
				continue
			}
			var txID [12]byte
			copy(txID[:], buf[8:20])
			resp := BuildSTUNBindingResponse(txID, from)
			_, _ = conn.WriteToUDP(resp, from)
		}
	}()
	return conn.LocalAddr().String()
}

func generateTestCert(t *testing.T) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-peer"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"kong.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

func TestSTUNClassifiesConeAndSymmetricNAT(t *testing.T) {
	stun1 := startMockSTUNServer(t)
	stun2 := startMockSTUNServer(t)

	// Cone NAT -> both STUN servers see identical mapped port
	coneClient := newSimulatedNATClient(t, NATCone)
	defer coneClient.Close()
	coneDemux := NewDemuxPacketConn(coneClient)
	defer coneDemux.Close()

	natType, addr, err := DiscoverNAT(context.Background(), coneDemux, []string{stun1, stun2})
	if err != nil {
		t.Fatalf("DiscoverNAT cone: %v", err)
	}
	if natType != NATCone {
		t.Fatalf("expected cone NAT, got %q (addr=%v)", natType, addr)
	}

	// Symmetric NAT -> STUN servers see different mapped ports
	symClient := newSimulatedNATClient(t, NATSymmetric)
	defer symClient.Close()
	symDemux := NewDemuxPacketConn(symClient)
	defer symDemux.Close()

	symType, symAddr, err := DiscoverNAT(context.Background(), symDemux, []string{stun1, stun2})
	if err != nil {
		t.Fatalf("DiscoverNAT symmetric: %v", err)
	}
	if symType != NATSymmetric {
		t.Fatalf("expected symmetric NAT, got %q (addr=%v)", symType, symAddr)
	}
}

func TestPunchRejectsInvalidHMACSilently(t *testing.T) {
	serverUDP, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen server udp: %v", err)
	}
	defer serverUDP.Close()
	demux := NewDemuxPacketConn(serverUDP)
	defer demux.Close()
	pc := NewPunchCoordinator(demux)

	// Register a valid session with realKey
	sid := SessionIDBytes("session-valid-1")
	realKey := DerivePunchKey("real-bearer-token")
	pc.mu.Lock()
	pc.sessions[sid] = &punchSession{
		id:        sid,
		key:       realKey,
		expiresAt: time.Now().Add(10 * time.Second),
		hitCh:     make(chan *net.UDPAddr, 1),
	}
	pc.mu.Unlock()

	attacker, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen attacker: %v", err)
	}
	defer attacker.Close()

	// Send forged KPG1 with wrong key
	forged := EncodePunchPacket(punchKindProbe, sid, DerivePunchKey("wrong-token"), 1)
	if _, err := attacker.WriteToUDP(forged, serverUDP.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatalf("write forged: %v", err)
	}
	_ = attacker.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	buf := make([]byte, 128)
	if n, _, err := attacker.ReadFromUDP(buf); err == nil {
		t.Fatalf("expected silent drop for forged HMAC, got %d-byte reply", n)
	}
}

func TestVirtualNATConeToConeHolePunchAndQUIC(t *testing.T) {
	stun1 := startMockSTUNServer(t)
	stun2 := startMockSTUNServer(t)

	// Both peers sit behind stateful Cone NATs that DROP unsolicited inbound packets!
	natA := newSimulatedNATClient(t, NATCone)
	defer natA.Close()
	demuxA := NewDemuxPacketConn(natA)
	defer demuxA.Close()

	natB := newSimulatedNATClient(t, NATCone)
	defer natB.Close()
	demuxB := NewDemuxPacketConn(natB)
	defer demuxB.Close()

	typeA, addrA, err := DiscoverNAT(context.Background(), demuxA, []string{stun1, stun2})
	if err != nil || typeA != NATCone {
		t.Fatalf("peer A STUN failed: type=%q err=%v", typeA, err)
	}
	typeB, addrB, err := DiscoverNAT(context.Background(), demuxB, []string{stun1, stun2})
	if err != nil || typeB != NATCone {
		t.Fatalf("peer B STUN failed: type=%q err=%v", typeB, err)
	}

	// Verify Offer/Answer HMAC signing
	key := DerivePunchKey("shared-kong-token")
	sessionID := "0123456789abcdef0123456789abcdef"
	now := time.Now()
	offer := PunchOffer{
		SessionID:    sessionID,
		FromHostID:   "hostid:peerA",
		TargetHostID: "hostid:peerB",
		NATType:      typeA,
		Candidates:   []Candidate{{Kind: "srflx", Addr: addrA.String(), Priority: 80}},
		SentAtUnix:   now.Unix(),
	}
	offer.HMAC = SignOffer(offer, key)
	if !VerifyOffer(offer, key, now) {
		t.Fatalf("VerifyOffer failed for valid offer")
	}
	if VerifyOffer(offer, DerivePunchKey("wrong"), now) {
		t.Fatalf("VerifyOffer accepted wrong key")
	}

	// Start QUIC listener on Peer B's SAME demux socket
	serverCert := generateTestCert(t)
	trB := &quic.Transport{Conn: demuxB.QUICConn()}
	defer trB.Close()
	lnB, err := trB.Listen(&tls.Config{
		Certificates: []tls.Certificate{serverCert},
		NextProtos:   []string{ALPN},
	}, &quic.Config{KeepAlivePeriod: 5 * time.Second})
	if err != nil {
		t.Fatalf("quic listen B: %v", err)
	}
	defer lnB.Close()

	serverErrCh := make(chan error, 1)
	go func() {
		conn, err := lnB.Accept(context.Background())
		if err != nil {
			serverErrCh <- err
			return
		}
		stream, err := conn.AcceptStream(context.Background())
		if err != nil {
			serverErrCh <- err
			return
		}
		sc := NewStreamConn(stream, conn.LocalAddr(), conn.RemoteAddr())
		defer sc.Close()
		buf := make([]byte, 64)
		n, err := sc.Read(buf)
		if err != nil && err != io.EOF {
			serverErrCh <- err
			return
		}
		_, err = sc.Write(append([]byte("echo:"), buf[:n]...))
		serverErrCh <- err
	}()

	// Simultaneous hole punching on both Cone NATs!
	pcA := NewPunchCoordinator(demuxA)
	pcB := NewPunchCoordinator(demuxB)

	punchCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	var hitA, hitB *net.UDPAddr
	var errA, errB error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		hitA, errA = pcA.Punch(punchCtx, sessionID, key, []Candidate{{Kind: "srflx", Addr: addrB.String(), Priority: 80}}, typeA, typeB)
	}()
	go func() {
		defer wg.Done()
		// Peer B starts slightly after A (realistic iCloud signaling latency)
		time.Sleep(120 * time.Millisecond)
		hitB, errB = pcB.Punch(punchCtx, sessionID, key, offer.Candidates, typeB, typeA)
	}()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("simultaneous hole punch failed: errA=%v errB=%v", errA, errB)
	}
	if hitA == nil || hitB == nil {
		t.Fatalf("expected non-nil punched addrs: hitA=%v hitB=%v", hitA, hitB)
	}

	// Dial QUIC from Peer A over the exact punched hole on demuxA!
	trA := &quic.Transport{Conn: demuxA.QUICConn()}
	defer trA.Close()
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer dialCancel()
	qConn, err := trA.Dial(dialCtx, hitA, &tls.Config{
		InsecureSkipVerify: true,
		NextProtos:         []string{ALPN},
	}, &quic.Config{KeepAlivePeriod: 5 * time.Second})
	if err != nil {
		t.Fatalf("quic dial over punched NAT failed: %v", err)
	}
	defer qConn.CloseWithError(0, "done")

	stream, err := qConn.OpenStreamSync(dialCtx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	sc := NewStreamConn(stream, qConn.LocalAddr(), qConn.RemoteAddr())
	if _, err := sc.Write([]byte("hello-p2p")); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	reply := make([]byte, 64)
	n, err := sc.Read(reply)
	if err != nil && err != io.EOF {
		t.Fatalf("read stream: %v", err)
	}
	sc.Close()
	if !bytes.Equal(reply[:n], []byte("echo:hello-p2p")) {
		t.Fatalf("unexpected echo payload: %q", string(reply[:n]))
	}
	if sErr := <-serverErrCh; sErr != nil {
		t.Fatalf("server stream error: %v", sErr)
	}
}

func TestGlobalIPv6Filter(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"2001:db8::1", true},
		{"240e:390:1234::5", true},
		{"fe80::1", false},               // link-local
		{"::1", false},                   // loopback
		{"fd7a:115c:a1e0::1234", false},  // Tailscale ULA
		{"fc00::1", false},               // ULA
		{"192.168.1.10", false},          // IPv4
		{"ff02::1", false},               // multicast
	}
	for _, tc := range cases {
		if got := IsGlobalUnicastIPv6(net.ParseIP(tc.ip)); got != tc.want {
			t.Fatalf("IsGlobalUnicastIPv6(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
	for _, bad := range []string{"bridge100", "utun4", "awdl0", "llw0", "docker0", "vmenet0"} {
		if !IsVirtualOrNonP2PInterface(bad) {
			t.Fatalf("expected virtual interface %q to be excluded", bad)
		}
	}
	for _, good := range []string{"en0", "en1", "eth0"} {
		if IsVirtualOrNonP2PInterface(good) {
			t.Fatalf("expected physical interface %q to be allowed", good)
		}
	}
}
