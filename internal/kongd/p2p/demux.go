package p2p

import (
	"encoding/binary"
	"errors"
	"net"
	"os"
	"sync"
	"time"
)

const (
	stunMagicCookie uint32 = 0x2112A442
	punchMagicByte  byte   = 0x1b
	maxPacketBytes         = 4096
)

type rawPacket struct {
	data []byte
	addr net.Addr
}

// DemuxPacketConn multiplexes RFC 5389 STUN packets, Kong KPG1 punch probes,
// and QUIC packets on a single underlying net.PacketConn (typically one *net.UDPConn),
// guaranteeing STUN, hole punching, and QUIC share the exact same OS UDP port and NAT mapping.
type DemuxPacketConn struct {
	base net.PacketConn

	quicCh  chan rawPacket
	stunCh  chan rawPacket
	closeCh chan struct{}

	mu           sync.RWMutex
	onPunch      func(pkt []byte, from net.Addr)
	onSTUN       func(pkt []byte, from net.Addr) bool
	closed       bool
	readDeadline time.Time
	deadlineCh   chan struct{}
}

// NewDemuxPacketConn wraps base and immediately starts the single-goroutine demux loop.
func NewDemuxPacketConn(base net.PacketConn) *DemuxPacketConn {
	d := &DemuxPacketConn{
		base:       base,
		quicCh:     make(chan rawPacket, 256),
		stunCh:     make(chan rawPacket, 64),
		closeCh:    make(chan struct{}),
		deadlineCh: make(chan struct{}),
	}
	go d.readLoop()
	return d
}

// SetPunchHandler installs the callback invoked for incoming KPG1 packets.
func (d *DemuxPacketConn) SetPunchHandler(fn func(pkt []byte, from net.Addr)) {
	d.mu.Lock()
	d.onPunch = fn
	d.mu.Unlock()
}

// SetSTUNHandler installs an optional synchronous interceptor for incoming STUN/TURN packets.
// If it returns true, the packet is consumed and not queued to stunCh.
func (d *DemuxPacketConn) SetSTUNHandler(fn func(pkt []byte, from net.Addr) bool) {
	d.mu.Lock()
	d.onSTUN = fn
	d.mu.Unlock()
}

// Base returns the underlying net.PacketConn.
func (d *DemuxPacketConn) Base() net.PacketConn { return d.base }

// LocalAddr returns the local UDP address of the multiplexed socket.
func (d *DemuxPacketConn) LocalAddr() net.Addr { return d.base.LocalAddr() }

// WriteRaw transmits a non-QUIC packet (STUN or KPG1 punch) out the shared socket.
func (d *DemuxPacketConn) WriteRaw(p []byte, addr net.Addr) (int, error) {
	return d.base.WriteTo(p, addr)
}

// ReadSTUN blocks until a STUN packet arrives, ctx/deadline expires, or the demux closes.
func (d *DemuxPacketConn) ReadSTUN(deadline time.Time) ([]byte, net.Addr, error) {
	var timer *time.Timer
	var timerCh <-chan time.Time
	if !deadline.IsZero() {
		wait := time.Until(deadline)
		if wait <= 0 {
			return nil, nil, os.ErrDeadlineExceeded
		}
		timer = time.NewTimer(wait)
		defer timer.Stop()
		timerCh = timer.C
	}
	select {
	case pkt := <-d.stunCh:
		return pkt.data, pkt.addr, nil
	case <-timerCh:
		return nil, nil, os.ErrDeadlineExceeded
	case <-d.closeCh:
		return nil, nil, net.ErrClosed
	}
}

// QUICConn returns a net.PacketConn view containing only QUIC traffic (>= 0x40),
// safe to hand directly to quic.Transport{Conn: d.QUICConn()}.
func (d *DemuxPacketConn) QUICConn() net.PacketConn {
	return &quicPacketView{d: d}
}

// Close closes the underlying socket and stops the demux loop.
func (d *DemuxPacketConn) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	close(d.closeCh)
	d.mu.Unlock()
	return d.base.Close()
}

func (d *DemuxPacketConn) readLoop() {
	buf := make([]byte, maxPacketBytes)
	for {
		n, addr, err := d.base.ReadFrom(buf)
		if err != nil {
			d.mu.RLock()
			closed := d.closed
			d.mu.RUnlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			// Transient UDP error (e.g. ICMP port unreachable on some OSes): keep reading.
			continue
		}
		if n <= 0 {
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])

		switch {
		case isSTUNPacket(pkt):
			d.mu.RLock()
			fn := d.onSTUN
			d.mu.RUnlock()
			if fn != nil && fn(pkt, addr) {
				continue
			}
			select {
			case d.stunCh <- rawPacket{data: pkt, addr: addr}:
			default:
			}
		case isPunchPacket(pkt):
			d.mu.RLock()
			fn := d.onPunch
			d.mu.RUnlock()
			if fn != nil {
				fn(pkt, addr)
			}
		default:
			select {
			case d.quicCh <- rawPacket{data: pkt, addr: addr}:
			default:
			}
		}
	}
}

// isSTUNPacket checks RFC 5389 framing (top 2 bits == 00 and magic cookie 0x2112A442 at offset 4..8).
func isSTUNPacket(pkt []byte) bool {
	if len(pkt) < 20 {
		return false
	}
	if pkt[0]&0xC0 != 0 {
		return false
	}
	return binary.BigEndian.Uint32(pkt[4:8]) == stunMagicCookie
}

// isPunchPacket checks Kong's KPG1 authenticated punch wire header (0x1b "KPG1", 48 bytes).
func isPunchPacket(pkt []byte) bool {
	return len(pkt) == punchPacketLen &&
		pkt[0] == punchMagicByte &&
		pkt[1] == 'K' && pkt[2] == 'P' && pkt[3] == 'G' && pkt[4] == '1'
}

type quicPacketView struct {
	d *DemuxPacketConn
}

func (q *quicPacketView) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		q.d.mu.RLock()
		dl := q.d.readDeadline
		dlCh := q.d.deadlineCh
		closed := q.d.closed
		q.d.mu.RUnlock()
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
		case pkt := <-q.d.quicCh:
			if timer != nil {
				timer.Stop()
			}
			n := copy(p, pkt.data)
			return n, pkt.addr, nil
		case <-timerCh:
			return 0, nil, os.ErrDeadlineExceeded
		case <-dlCh:
			if timer != nil {
				timer.Stop()
			}
			continue
		case <-q.d.closeCh:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		}
	}
}

func (q *quicPacketView) WriteTo(p []byte, addr net.Addr) (int, error) {
	return q.d.base.WriteTo(p, addr)
}

func (q *quicPacketView) Close() error {
	return q.d.Close()
}

func (q *quicPacketView) LocalAddr() net.Addr {
	return q.d.base.LocalAddr()
}

func (q *quicPacketView) SetDeadline(t time.Time) error {
	return q.SetReadDeadline(t)
}

func (q *quicPacketView) SetReadDeadline(t time.Time) error {
	q.d.mu.Lock()
	q.d.readDeadline = t
	close(q.d.deadlineCh)
	q.d.deadlineCh = make(chan struct{})
	q.d.mu.Unlock()
	return nil
}

func (q *quicPacketView) SetWriteDeadline(t time.Time) error {
	return q.d.base.SetWriteDeadline(t)
}
