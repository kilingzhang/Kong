package meshconn

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// Datagram envelope carried over an authenticated Iroh QUIC connection (RFC 9221):
//
//	byte 0    : version/magic ('K' = 0x4b)
//	byte 1    : packet kind (1 = RTP, 2 = RTCP)
//	bytes 2..5: big-endian uint32 session tag negotiated over the control stream
//	bytes 6.. : raw RTP or RTCP packet bytes

type irohDgramConn interface {
	SendDatagram(data []byte) error
	ReadDatagram(ctx context.Context) ([]byte, error)
	MaxDatagramSize() (int, error)
}

// irohDatagramHub multiplexes unreliable QUIC datagrams for one or more media
// sessions sharing a single Ed25519-authenticated Iroh QUIC connection.
// When no media session is registered, zero background goroutines run.
type IrohDatagramHub struct {
	conn irohDgramConn

	mu         sync.Mutex
	handlers   map[uint32]func(kind byte, payload []byte)
	readCancel context.CancelFunc
	closed     bool
	txBytes    atomic.Uint64
	rxBytes    atomic.Uint64
}

func NewIrohDatagramHub(conn irohDgramConn) *IrohDatagramHub {
	if conn == nil {
		return nil
	}
	return &IrohDatagramHub{
		conn:     conn,
		handlers: make(map[uint32]func(kind byte, payload []byte)),
	}
}

// MaxPayloadSize returns the usable RTP/RTCP payload budget per datagram after
// subtracting Kong's 6-byte demux header, or 0 if datagrams are unavailable.
func (h *IrohDatagramHub) MaxPayloadSize() int {
	if h == nil || h.conn == nil {
		return 0
	}
	maxSize, err := h.conn.MaxDatagramSize()
	if err != nil || maxSize <= kongproto.IrohDgramHeaderSize {
		return 0
	}
	return maxSize - kongproto.IrohDgramHeaderSize
}

// PathInfo returns live Iroh connection path metadata ("direct", "relay", "mixed" + RTT)
// when the underlying datagram connection is an irohp2p.Conn.
func (h *IrohDatagramHub) PathInfo() (irohp2p.ConnInfo, bool) {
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

// DatagramPathInfo returns live path RTT in milliseconds and path kind
// ("direct", "relay", "mixed") for transport-agnostic callers.
func (h *IrohDatagramHub) DatagramPathInfo() (rttMs int64, pathKind string, ok bool) {
	info, ok := h.PathInfo()
	if !ok {
		return 0, "", false
	}
	return info.RTTMs, info.PathKind, true
}

// Register subscribes a media session tag to incoming datagrams and lazily
// starts the connection's single datagram reader loop. Calling the returned
// unregister function removes the tag and stops the reader loop once idle.
func (h *IrohDatagramHub) Register(tag uint32, fn func(kind byte, payload []byte)) func() {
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
func (h *IrohDatagramHub) Send(tag uint32, kind byte, payload []byte) error {
	if h == nil || h.conn == nil {
		return errors.New("iroh datagram hub unavailable")
	}
	total := kongproto.IrohDgramHeaderSize + len(payload)
	if total <= 2048 {
		bp := irohDgramSendPool.Get().(*[]byte)
		buf := (*bp)[:total]
		buf[0] = kongproto.IrohDgramMagic
		buf[1] = kind
		binary.BigEndian.PutUint32(buf[2:6], tag)
		copy(buf[kongproto.IrohDgramHeaderSize:], payload)
		err := h.conn.SendDatagram(buf)
		irohDgramSendPool.Put(bp)
		if err == nil {
			h.txBytes.Add(uint64(total))
		}
		return err
	}
	buf := make([]byte, total)
	buf[0] = kongproto.IrohDgramMagic
	buf[1] = kind
	binary.BigEndian.PutUint32(buf[2:6], tag)
	copy(buf[kongproto.IrohDgramHeaderSize:], payload)
	err := h.conn.SendDatagram(buf)
	if err == nil {
		h.txBytes.Add(uint64(total))
	}
	return err
}

// WireBytes returns the total datagram bytes transmitted and received via this hub.
func (h *IrohDatagramHub) WireBytes() (tx, rx uint64) {
	if h == nil {
		return 0, 0
	}
	return h.txBytes.Load(), h.rxBytes.Load()
}

// Close tears down the datagram reader loop and rejects further registrations.
func (h *IrohDatagramHub) Close() {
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

func (h *IrohDatagramHub) readLoop(ctx context.Context, myCancel context.CancelFunc) {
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
		h.rxBytes.Add(uint64(len(raw)))
		if len(raw) <= kongproto.IrohDgramHeaderSize || raw[0] != kongproto.IrohDgramMagic {
			continue
		}
		kind := raw[1]
		tag := binary.BigEndian.Uint32(raw[2:6])
		payload := raw[kongproto.IrohDgramHeaderSize:]

		h.mu.Lock()
		fn := h.handlers[tag]
		h.mu.Unlock()
		if fn != nil {
			fn(kind, payload)
		}
	}
}

type irohDatagramHubCtxKey struct{}

func WithIrohDatagramHub(ctx context.Context, hub *IrohDatagramHub) context.Context {
	if hub == nil {
		return ctx
	}
	return context.WithValue(ctx, irohDatagramHubCtxKey{}, hub)
}

func IrohDatagramHubFromContext(ctx context.Context) *IrohDatagramHub {
	if ctx == nil {
		return nil
	}
	hub, _ := ctx.Value(irohDatagramHubCtxKey{}).(*IrohDatagramHub)
	return hub
}

type irohStreamConnCtxKey struct{}

func WithIrohStreamConn(ctx context.Context, sc *IrohStreamConn) context.Context {
	if sc == nil {
		return ctx
	}
	return context.WithValue(ctx, irohStreamConnCtxKey{}, sc)
}

func IrohStreamConnFromContext(ctx context.Context) *IrohStreamConn {
	if ctx == nil {
		return nil
	}
	sc, _ := ctx.Value(irohStreamConnCtxKey{}).(*IrohStreamConn)
	return sc
}

func SetIrohStreamPriorityFromContext(ctx context.Context, priority int) {
	if sc := IrohStreamConnFromContext(ctx); sc != nil {
		_ = sc.SetPriority(priority)
	}
}

// irohStreamConn binds an accepted Iroh BiStream net.Conn to its parent
// connection's datagram hub and optional pooled connection entry so
// http.Server.ConnContext can expose the exact Ed25519-authenticated QUIC
// connection to /api/control, /api/data, and /api/host/stream.
type IrohStreamConn struct {
	net.Conn
	Hub       *IrohDatagramHub
	Pooled    any
	OnClose   func()
	closeOnce sync.Once
}

func (c *IrohStreamConn) Close() error {
	err := c.Conn.Close()
	c.closeOnce.Do(func() {
		if c.OnClose != nil {
			c.OnClose()
		}
	})
	return err
}

func (c *IrohStreamConn) SetPriority(priority int) error {
	if p, ok := c.Conn.(interface{ SetPriority(int) error }); ok {
		return p.SetPriority(priority)
	}
	return nil
}

var _ irohDgramConn = (irohp2p.Conn)(nil)

const (
	// QUIC send-stream priorities on multiplexed Iroh P2P connections (higher sends first).
	// Control RPCs and interactive terminal/desktop streams preempt bulk file/media transfers.
	IrohStreamPriorityControl     = 100
	IrohStreamPriorityInteractive = 80
	IrohStreamPriorityBulk        = 0
)

func SetIrohStreamPriority(conn net.Conn, priority int) {
	if conn == nil || priority == IrohStreamPriorityBulk {
		return
	}
	if p, ok := conn.(interface{ SetPriority(int) error }); ok {
		_ = p.SetPriority(priority)
	}
}

// P2PDialResult holds an established multiplexed Iroh connection or a stream
// dialer (e.g. end-to-end TLS over kong-relay) returned by ClientOptions.P2PDial.
type P2PDialResult struct {
	IrohConn      irohp2p.Conn
	IrohLocalID   string
	IrohRemoteID  string
	Bidirectional bool
	RawDial       func(ctx context.Context) (net.Conn, error)
	PathKind      string // "p2p" or "relay"
	CloseFn       func()
}
