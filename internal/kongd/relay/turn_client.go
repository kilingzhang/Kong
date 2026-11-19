package relay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"
)

const (
	turnMagicCookie uint32 = 0x2112A442

	turnMethodAllocate         uint16 = 0x0003
	turnMethodRefresh          uint16 = 0x0004
	turnMethodSend             uint16 = 0x0006
	turnMethodData             uint16 = 0x0007
	turnMethodCreatePermission uint16 = 0x0008

	turnClassRequest     uint16 = 0x0000
	turnClassIndication  uint16 = 0x0010
	turnClassSuccessResp uint16 = 0x0100
	turnClassErrorResp   uint16 = 0x0110

	turnAttrUsername           uint16 = 0x0006
	turnAttrMessageIntegrity   uint16 = 0x0008
	turnAttrErrorCode          uint16 = 0x0009
	turnAttrLifetime           uint16 = 0x000d
	turnAttrXORPeerAddress     uint16 = 0x0012
	turnAttrData               uint16 = 0x0013
	turnAttrRealm              uint16 = 0x0014
	turnAttrNonce              uint16 = 0x0015
	turnAttrXORRelayedAddress  uint16 = 0x0016
	turnAttrRequestedTransport uint16 = 0x0019
)

func turnMsgType(method, class uint16) uint16 {
	// RFC 5389 message type bit interleaving.
	m := (method & 0x000f) | ((method & 0x0070) << 1) | ((method & 0x0f80) << 2)
	c := ((class & 0x0010) << 0) | ((class & 0x0100) << 0)
	return m | c
}

type turnPacket struct {
	data []byte
	from *net.UDPAddr
}

// TURNConn implements net.PacketConn over a standard RFC 5766 UDP TURN allocation,
// allowing quic-go to run end-to-end TLS 1.3 QUIC streams through any standard TURN server.
type TURNConn struct {
	udp        *net.UDPConn
	serverAddr *net.UDPAddr
	relayed    *net.UDPAddr
	username   string
	password   string
	realm      string
	nonce      string

	dataCh  chan turnPacket
	respCh  chan []byte
	closeCh chan struct{}

	mu           sync.Mutex
	perms        map[string]time.Time
	closed       bool
	readDeadline time.Time
	deadlineCh   chan struct{}
}

// DialTURN allocates a UDP relay address on a standard RFC 5766 TURN server.
func DialTURN(ctx context.Context, cfg Config) (*TURNConn, error) {
	if cfg.Kind != KindTURN {
		return nil, errors.New("DialTURN requires a turn:// config")
	}
	serverAddr, err := net.ResolveUDPAddr("udp4", cfg.Host)
	if err != nil {
		return nil, err
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	tc := &TURNConn{
		udp:        udp,
		serverAddr: serverAddr,
		username:   cfg.Username,
		password:   cfg.Password,
		dataCh:     make(chan turnPacket, 256),
		respCh:     make(chan []byte, 32),
		closeCh:    make(chan struct{}),
		perms:      make(map[string]time.Time),
		deadlineCh: make(chan struct{}),
	}
	go tc.readLoop()

	if err := tc.allocate(ctx); err != nil {
		_ = tc.Close()
		return nil, err
	}
	go tc.refreshLoop()
	return tc, nil
}

// RelayedAddr returns the TURN server's allocated public UDP relay address.
func (c *TURNConn) RelayedAddr() *net.UDPAddr { return c.relayed }

// LocalAddr returns the relayed UDP address (the peer-visible source address).
func (c *TURNConn) LocalAddr() net.Addr {
	if c.relayed != nil {
		return c.relayed
	}
	return c.udp.LocalAddr()
}

func (c *TURNConn) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, _, err := c.udp.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 20 || binary.BigEndian.Uint32(buf[4:8]) != turnMagicCookie {
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		msgType := binary.BigEndian.Uint16(pkt[0:2])
		if msgType == turnMsgType(turnMethodData, turnClassIndication) {
			peer, data, ok := parseDataIndication(pkt)
			if ok {
				select {
				case c.dataCh <- turnPacket{data: data, from: peer}:
				default:
				}
			}
			continue
		}
		select {
		case c.respCh <- pkt:
		default:
		}
	}
}

func (c *TURNConn) transact(ctx context.Context, req []byte, txID [12]byte) ([]byte, error) {
	tCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := c.udp.WriteToUDP(req, c.serverAddr); err != nil {
		return nil, err
	}
	retry := time.NewTicker(600 * time.Millisecond)
	defer retry.Stop()
	for {
		select {
		case pkt := <-c.respCh:
			if len(pkt) >= 20 && bytes.Equal(pkt[8:20], txID[:]) {
				return pkt, nil
			}
		case <-retry.C:
			_, _ = c.udp.WriteToUDP(req, c.serverAddr)
		case <-tCtx.Done():
			return nil, tCtx.Err()
		case <-c.closeCh:
			return nil, net.ErrClosed
		}
	}
}

func (c *TURNConn) allocate(ctx context.Context) error {
	// Step 1: initial Allocate request (gets 401 with realm + nonce if auth is enabled).
	req1, tx1 := buildTURNMessage(turnMsgType(turnMethodAllocate, turnClassRequest), []turnAttr{
		{typ: turnAttrRequestedTransport, val: []byte{17, 0, 0, 0}}, // UDP
	}, "", "", "")
	resp, err := c.transact(ctx, req1, tx1)
	if err != nil {
		return fmt.Errorf("TURN allocate: %w", err)
	}
	msgType := binary.BigEndian.Uint16(resp[0:2])
	attrs := parseTURNAttrs(resp)

	if msgType == turnMsgType(turnMethodAllocate, turnClassErrorResp) {
		code := parseTURNErrorCode(attrs[turnAttrErrorCode])
		if code != 401 {
			return fmt.Errorf("TURN allocate rejected with error %d", code)
		}
		c.realm = string(attrs[turnAttrRealm])
		c.nonce = string(attrs[turnAttrNonce])
		req2, tx2 := buildTURNMessage(turnMsgType(turnMethodAllocate, turnClassRequest), []turnAttr{
			{typ: turnAttrRequestedTransport, val: []byte{17, 0, 0, 0}},
			{typ: turnAttrLifetime, val: uint32Bytes(600)},
		}, c.username, c.realm, c.nonce, c.password)
		resp, err = c.transact(ctx, req2, tx2)
		if err != nil {
			return fmt.Errorf("TURN authenticated allocate: %w", err)
		}
		msgType = binary.BigEndian.Uint16(resp[0:2])
		attrs = parseTURNAttrs(resp)
	}
	if msgType != turnMsgType(turnMethodAllocate, turnClassSuccessResp) {
		return fmt.Errorf("TURN allocate failed (type=0x%04x, err=%d)", msgType, parseTURNErrorCode(attrs[turnAttrErrorCode]))
	}
	var respTx [12]byte
	copy(respTx[:], resp[8:20])
	relayed, err := parseXORAddr(attrs[turnAttrXORRelayedAddress], respTx)
	if err != nil {
		return fmt.Errorf("TURN missing XOR-RELAYED-ADDRESS: %w", err)
	}
	c.relayed = relayed
	return nil
}

// CreatePermission installs a TURN permission for peerAddr's IP address so the relay will
// forward packets between peerAddr and this allocation.
func (c *TURNConn) CreatePermission(ctx context.Context, peerAddr *net.UDPAddr) error {
	if peerAddr == nil || peerAddr.IP == nil {
		return errors.New("nil peer address")
	}
	ipKey := peerAddr.IP.String()
	c.mu.Lock()
	if exp, ok := c.perms[ipKey]; ok && time.Until(exp) > time.Minute {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	var txID [12]byte
	_, _ = rand.Read(txID[:])
	xorVal := encodeXORAddr(peerAddr, txID)
	req := buildTURNMessageWithTxID(turnMsgType(turnMethodCreatePermission, turnClassRequest), txID, []turnAttr{
		{typ: turnAttrXORPeerAddress, val: xorVal},
	}, c.username, c.realm, c.nonce, c.password)
	resp, err := c.transact(ctx, req, txID)
	if err != nil {
		return err
	}
	if binary.BigEndian.Uint16(resp[0:2]) != turnMsgType(turnMethodCreatePermission, turnClassSuccessResp) {
		attrs := parseTURNAttrs(resp)
		return fmt.Errorf("TURN CreatePermission rejected (err=%d)", parseTURNErrorCode(attrs[turnAttrErrorCode]))
	}
	c.mu.Lock()
	c.perms[ipKey] = time.Now().Add(4 * time.Minute)
	c.mu.Unlock()
	return nil
}

func (c *TURNConn) refreshLoop() {
	ticker := time.NewTicker(4 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-c.closeCh:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			req, tx := buildTURNMessage(turnMsgType(turnMethodRefresh, turnClassRequest), []turnAttr{
				{typ: turnAttrLifetime, val: uint32Bytes(600)},
			}, c.username, c.realm, c.nonce, c.password)
			_, _ = c.transact(ctx, req, tx)
			cancel()
		}
	}
}

func (c *TURNConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		c.mu.Lock()
		dl := c.readDeadline
		dlCh := c.deadlineCh
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return 0, nil, net.ErrClosed
		}
		var timer *time.Timer
		var timerCh <-chan time.Time
		if !dl.IsZero() {
			wait := time.Until(dl)
			if wait <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timerCh = timer.C
		}
		select {
		case pkt := <-c.dataCh:
			if timer != nil {
				timer.Stop()
			}
			n := copy(p, pkt.data)
			return n, pkt.from, nil
		case <-timerCh:
			return 0, nil, os.ErrDeadlineExceeded
		case <-dlCh:
			if timer != nil {
				timer.Stop()
			}
			continue
		case <-c.closeCh:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		}
	}
}

func (c *TURNConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	peer, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, net.InvalidAddrError("TURN requires *net.UDPAddr")
	}
	// Ensure TURN permission exists for this peer IP lazily.
	c.mu.Lock()
	exp, okPerm := c.perms[peer.IP.String()]
	c.mu.Unlock()
	if !okPerm || time.Until(exp) < 30*time.Second {
		_ = c.CreatePermission(context.Background(), peer)
	}
	var txID [12]byte
	_, _ = rand.Read(txID[:])
	ind := buildTURNMessageWithTxID(turnMsgType(turnMethodSend, turnClassIndication), txID, []turnAttr{
		{typ: turnAttrXORPeerAddress, val: encodeXORAddr(peer, txID)},
		{typ: turnAttrData, val: p},
	}, "", "", "")
	if _, err := c.udp.WriteToUDP(ind, c.serverAddr); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *TURNConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	close(c.closeCh)
	c.mu.Unlock()

	if c.relayed != nil {
		req, _ := buildTURNMessage(turnMsgType(turnMethodRefresh, turnClassRequest), []turnAttr{
			{typ: turnAttrLifetime, val: uint32Bytes(0)},
		}, c.username, c.realm, c.nonce, c.password)
		_, _ = c.udp.WriteToUDP(req, c.serverAddr)
	}
	return c.udp.Close()
}

func (c *TURNConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }
func (c *TURNConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	close(c.deadlineCh)
	c.deadlineCh = make(chan struct{})
	c.mu.Unlock()
	return nil
}
func (c *TURNConn) SetWriteDeadline(t time.Time) error { return c.udp.SetWriteDeadline(t) }

type turnAttr struct {
	typ uint16
	val []byte
}

func uint32Bytes(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func buildTURNMessage(msgType uint16, attrs []turnAttr, user, realm, nonce string, passwordOpt ...string) ([]byte, [12]byte) {
	var txID [12]byte
	_, _ = rand.Read(txID[:])
	return buildTURNMessageWithTxID(msgType, txID, attrs, user, realm, nonce, passwordOpt...), txID
}

func buildTURNMessageWithTxID(msgType uint16, txID [12]byte, attrs []turnAttr, user, realm, nonce string, passwordOpt ...string) []byte {
	all := append([]turnAttr(nil), attrs...)
	password := ""
	if len(passwordOpt) > 0 {
		password = passwordOpt[0]
	}
	withIntegrity := user != "" && realm != ""
	if withIntegrity {
		all = append(all,
			turnAttr{typ: turnAttrUsername, val: []byte(user)},
			turnAttr{typ: turnAttrRealm, val: []byte(realm)},
			turnAttr{typ: turnAttrNonce, val: []byte(nonce)},
		)
	}

	var body bytes.Buffer
	for _, a := range all {
		var hdr [4]byte
		binary.BigEndian.PutUint16(hdr[0:2], a.typ)
		binary.BigEndian.PutUint16(hdr[2:4], uint16(len(a.val)))
		body.Write(hdr[:])
		body.Write(a.val)
		if pad := (4 - (len(a.val) % 4)) % 4; pad > 0 {
			body.Write(make([]byte, pad))
		}
	}

	msgLen := body.Len()
	if withIntegrity {
		msgLen += 24 // 4-byte attr header + 20-byte HMAC-SHA1
	}
	pkt := make([]byte, 20+body.Len())
	binary.BigEndian.PutUint16(pkt[0:2], msgType)
	binary.BigEndian.PutUint16(pkt[2:4], uint16(msgLen))
	binary.BigEndian.PutUint32(pkt[4:8], turnMagicCookie)
	copy(pkt[8:20], txID[:])
	copy(pkt[20:], body.Bytes())

	if withIntegrity {
		key := md5.Sum([]byte(user + ":" + realm + ":" + password))
		mac := hmac.New(sha1.New, key[:])
		mac.Write(pkt)
		sum := mac.Sum(nil)
		var hdr [4]byte
		binary.BigEndian.PutUint16(hdr[0:2], turnAttrMessageIntegrity)
		binary.BigEndian.PutUint16(hdr[2:4], 20)
		pkt = append(pkt, hdr[:]...)
		pkt = append(pkt, sum...)
	}
	return pkt
}

func parseTURNAttrs(pkt []byte) map[uint16][]byte {
	out := make(map[uint16][]byte)
	if len(pkt) < 20 {
		return out
	}
	msgLen := int(binary.BigEndian.Uint16(pkt[2:4]))
	end := 20 + msgLen
	if end > len(pkt) {
		end = len(pkt)
	}
	off := 20
	for off+4 <= end {
		typ := binary.BigEndian.Uint16(pkt[off : off+2])
		l := int(binary.BigEndian.Uint16(pkt[off+2 : off+4]))
		off += 4
		if off+l > end {
			break
		}
		cp := make([]byte, l)
		copy(cp, pkt[off:off+l])
		out[typ] = cp
		if rem := l % 4; rem != 0 {
			l += 4 - rem
		}
		off += l
	}
	return out
}

func parseTURNErrorCode(val []byte) int {
	if len(val) < 4 {
		return 0
	}
	class := int(val[2] & 0x07)
	num := int(val[3])
	return class*100 + num
}

func encodeXORAddr(addr *net.UDPAddr, txID [12]byte) []byte {
	if ip4 := addr.IP.To4(); ip4 != nil {
		b := make([]byte, 8)
		b[1] = 0x01
		binary.BigEndian.PutUint16(b[2:4], uint16(addr.Port)^uint16(turnMagicCookie>>16))
		var m [4]byte
		binary.BigEndian.PutUint32(m[:], turnMagicCookie)
		for i := 0; i < 4; i++ {
			b[4+i] = ip4[i] ^ m[i]
		}
		return b
	}
	ip16 := addr.IP.To16()
	b := make([]byte, 20)
	b[1] = 0x02
	binary.BigEndian.PutUint16(b[2:4], uint16(addr.Port)^uint16(turnMagicCookie>>16))
	var mask [16]byte
	binary.BigEndian.PutUint32(mask[0:4], turnMagicCookie)
	copy(mask[4:16], txID[:])
	for i := 0; i < 16; i++ {
		b[4+i] = ip16[i] ^ mask[i]
	}
	return b
}

func parseXORAddr(val []byte, txID [12]byte) (*net.UDPAddr, error) {
	if len(val) < 8 {
		return nil, errors.New("xor addr too short")
	}
	port := int(binary.BigEndian.Uint16(val[2:4]) ^ uint16(turnMagicCookie>>16))
	switch val[1] {
	case 0x01:
		ip := make(net.IP, 4)
		var m [4]byte
		binary.BigEndian.PutUint32(m[:], turnMagicCookie)
		for i := 0; i < 4; i++ {
			ip[i] = val[4+i] ^ m[i]
		}
		return &net.UDPAddr{IP: ip, Port: port}, nil
	case 0x02:
		if len(val) < 20 {
			return nil, errors.New("xor ipv6 addr too short")
		}
		ip := make(net.IP, 16)
		var mask [16]byte
		binary.BigEndian.PutUint32(mask[0:4], turnMagicCookie)
		copy(mask[4:16], txID[:])
		for i := 0; i < 16; i++ {
			ip[i] = val[4+i] ^ mask[i]
		}
		return &net.UDPAddr{IP: ip, Port: port}, nil
	default:
		return nil, fmt.Errorf("unknown xor address family 0x%02x", val[1])
	}
}

func parseDataIndication(pkt []byte) (*net.UDPAddr, []byte, bool) {
	attrs := parseTURNAttrs(pkt)
	var txID [12]byte
	copy(txID[:], pkt[8:20])
	peer, err := parseXORAddr(attrs[turnAttrXORPeerAddress], txID)
	if err != nil {
		return nil, nil, false
	}
	data, ok := attrs[turnAttrData]
	if !ok {
		return nil, nil, false
	}
	return peer, data, true
}
