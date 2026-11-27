package kongd

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"

	"kong/internal/irohp2p"
)

// Datagram envelope carried over an authenticated Iroh QUIC connection (RFC 9221):
//
//	byte 0    : version/magic ('K' = 0x4b)
//	byte 1    : packet kind (1 = RTP, 2 = RTCP)
//	bytes 2..5: big-endian uint32 session tag negotiated over the control stream
//	bytes 6.. : raw RTP or RTCP packet bytes
const (
	irohDgramMagic      = byte('K')
	irohDgramKindRTP    = byte(1)
	irohDgramKindRTCP   = byte(2)
	irohDgramKindInput  = byte(3)
	irohDgramKindFEC    = byte(4)
	irohDgramKindAudio  = byte(5)
	irohDgramHeaderSize = 6
)

type irohDgramConn interface {
	SendDatagram(data []byte) error
	ReadDatagram(ctx context.Context) ([]byte, error)
	MaxDatagramSize() (int, error)
}

// irohDatagramHub multiplexes unreliable QUIC datagrams for one or more media
// sessions sharing a single Ed25519-authenticated Iroh QUIC connection.
// When no media session is registered, zero background goroutines run.
type irohDatagramHub struct {
	conn irohDgramConn

	mu         sync.Mutex
	handlers   map[uint32]func(kind byte, payload []byte)
	readCancel context.CancelFunc
	closed     bool
}

func newIrohDatagramHub(conn irohDgramConn) *irohDatagramHub {
	if conn == nil {
		return nil
	}
	return &irohDatagramHub{
		conn:     conn,
		handlers: make(map[uint32]func(kind byte, payload []byte)),
	}
}

// MaxPayloadSize returns the usable RTP/RTCP payload budget per datagram after
// subtracting Kong's 6-byte demux header, or 0 if datagrams are unavailable.
func (h *irohDatagramHub) MaxPayloadSize() int {
	if h == nil || h.conn == nil {
		return 0
	}
	maxSize, err := h.conn.MaxDatagramSize()
	if err != nil || maxSize <= irohDgramHeaderSize {
		return 0
	}
	return maxSize - irohDgramHeaderSize
}

// PathInfo returns live Iroh connection path metadata ("direct", "relay", "mixed" + RTT)
// when the underlying datagram connection is an irohp2p.Conn.
func (h *irohDatagramHub) PathInfo() (irohp2p.ConnInfo, bool) {
	if h == nil || h.conn == nil {
		return irohp2p.ConnInfo{}, false
	}
	if ic, ok := h.conn.(irohp2p.Conn); ok {
		info, err := ic.Info()
		if err == nil {
			return info, true
		}
	}
	return irohp2p.ConnInfo{}, false
}

// Register subscribes a media session tag to incoming datagrams and lazily
// starts the connection's single datagram reader loop. Calling the returned
// unregister function removes the tag and stops the reader loop once idle.
func (h *irohDatagramHub) Register(tag uint32, fn func(kind byte, payload []byte)) func() {
	if h == nil || fn == nil {
		return func() {}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	h.handlers[tag] = fn
	if h.readCancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.readCancel = cancel
		go h.readLoop(ctx, cancel)
	}
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.handlers, tag)
			var cancel context.CancelFunc
			if len(h.handlers) == 0 && h.readCancel != nil {
				cancel = h.readCancel
				h.readCancel = nil
			}
			h.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		})
	}
}

var irohDgramSendPool = sync.Pool{
	New: func() any {
		b := make([]byte, 2048)
		return &b
	},
}

// Send frames one RTP or RTCP packet and transmits it as a single unreliable
// QUIC datagram with zero head-of-line blocking.
func (h *irohDatagramHub) Send(tag uint32, kind byte, payload []byte) error {
	if h == nil || h.conn == nil {
		return errors.New("iroh datagram hub unavailable")
	}
	total := irohDgramHeaderSize + len(payload)
	if total <= 2048 {
		bp := irohDgramSendPool.Get().(*[]byte)
		buf := (*bp)[:total]
		buf[0] = irohDgramMagic
		buf[1] = kind
		binary.BigEndian.PutUint32(buf[2:6], tag)
		copy(buf[irohDgramHeaderSize:], payload)
		err := h.conn.SendDatagram(buf)
		irohDgramSendPool.Put(bp)
		return err
	}
	buf := make([]byte, total)
	buf[0] = irohDgramMagic
	buf[1] = kind
	binary.BigEndian.PutUint32(buf[2:6], tag)
	copy(buf[irohDgramHeaderSize:], payload)
	return h.conn.SendDatagram(buf)
}

// Close tears down the datagram reader loop and rejects further registrations.
func (h *irohDatagramHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.closed = true
	cancel := h.readCancel
	h.readCancel = nil
	clear(h.handlers)
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (h *irohDatagramHub) readLoop(ctx context.Context, myCancel context.CancelFunc) {
	defer func() {
		myCancel()
		h.mu.Lock()
		// Only clear if we are still the active reader.
		if len(h.handlers) == 0 {
			h.readCancel = nil
		}
		h.mu.Unlock()
	}()
	for {
		raw, err := h.conn.ReadDatagram(ctx)
		if err != nil {
			return
		}
		if len(raw) <= irohDgramHeaderSize || raw[0] != irohDgramMagic {
			continue
		}
		kind := raw[1]
		tag := binary.BigEndian.Uint32(raw[2:6])
		payload := raw[irohDgramHeaderSize:]

		h.mu.Lock()
		fn := h.handlers[tag]
		h.mu.Unlock()
		if fn != nil {
			fn(kind, payload)
		}
	}
}

type irohDatagramHubCtxKey struct{}

func withIrohDatagramHub(ctx context.Context, hub *irohDatagramHub) context.Context {
	if hub == nil {
		return ctx
	}
	return context.WithValue(ctx, irohDatagramHubCtxKey{}, hub)
}

func irohDatagramHubFromContext(ctx context.Context) *irohDatagramHub {
	if ctx == nil {
		return nil
	}
	hub, _ := ctx.Value(irohDatagramHubCtxKey{}).(*irohDatagramHub)
	return hub
}

type irohStreamConnCtxKey struct{}

func withIrohStreamConn(ctx context.Context, sc *irohStreamConn) context.Context {
	if sc == nil {
		return ctx
	}
	return context.WithValue(ctx, irohStreamConnCtxKey{}, sc)
}

func irohStreamConnFromContext(ctx context.Context) *irohStreamConn {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(irohStreamConnCtxKey{}).(*irohStreamConn)
	return sc
}

func setIrohStreamPriorityFromContext(ctx context.Context, priority int) {
	if sc := irohStreamConnFromContext(ctx); sc != nil {
		_ = sc.SetPriority(priority)
	}
}

// irohStreamConn binds an accepted Iroh BiStream net.Conn to its parent
// connection's datagram hub and optional pooled connection entry so
// http.Server.ConnContext can expose the exact Ed25519-authenticated QUIC
// connection to /api/control, /api/data, and /api/host/stream.
type irohStreamConn struct {
	net.Conn
	hub       *irohDatagramHub
	pooled    any
	onClose   func()
	closeOnce sync.Once
}

func (c *irohStreamConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(func() {
		if c.onClose != nil {
			c.onClose()
		}
	})
	return err
}

func (c *irohStreamConn) SetPriority(priority int) error {
	if p, ok := c.Conn.(interface{ SetPriority(int) error }); ok {
		return p.SetPriority(priority)
	}
	return nil
}

var _ irohDgramConn = (irohp2p.Conn)(nil)
