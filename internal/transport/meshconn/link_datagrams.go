package meshconn

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// Datagram envelope carried on a link (RFC 9221 QUIC datagrams):
//
//	byte 0    : version/magic ('K' = 0x4b)
//	byte 1    : packet kind (1 = RTP, 2 = RTCP)
//	bytes 2..5: big-endian uint32 session tag negotiated on a stream
//	bytes 6.. : raw RTP or RTCP packet bytes

// DatagramHub multiplexes a link's datagrams among the media sessions on it.
// There is one per link; with no session registered no goroutine runs.
type DatagramHub struct {
	link Link

	mu         sync.Mutex
	handlers   map[uint32]func(kind byte, payload []byte)
	readCancel context.CancelFunc
	closed     bool
	full       int64 // see RoadWasFull
	fullAt     time.Time
	fullRoad   string
	txBytes    atomic.Uint64
	rxBytes    atomic.Uint64
}

// NewDatagramHub makes the datagram hub of a link. A link makes its own;
// tests make one over a stand-in link.
func NewDatagramHub(l Link) *DatagramHub {
	return &DatagramHub{link: l, handlers: make(map[uint32]func(kind byte, payload []byte))}
}

// LinkDatagrams returns the datagram hub of a link, or nil for a link that
// carries no datagrams.
func LinkDatagrams(l Link) *DatagramHub {
	if h, ok := l.(interface{ datagramHub() *DatagramHub }); ok {
		return h.datagramHub()
	}
	return nil
}

// MaxPayloadSize is the RTP/RTCP payload budget per datagram after Kong's
// 6-byte header, or 0 when datagrams are unavailable right now.
func (h *DatagramHub) MaxPayloadSize() int {
	if h == nil {
		return 0
	}
	n := h.link.MaxDatagramSize()
	if n <= kongproto.IrohDgramHeaderSize {
		return 0
	}
	return n - kongproto.IrohDgramHeaderSize
}

// PathInfo reports the path the link's traffic takes now.
func (h *DatagramHub) PathInfo() (irohp2p.ConnInfo, bool) {
	if h == nil {
		return irohp2p.ConnInfo{}, false
	}
	return LinkPath(h.link)
}

// DatagramLink reports how the link does, for media that sets its own rate.
func (h *DatagramHub) DatagramLink() (kongproto.LinkReading, bool) {
	if h == nil {
		return kongproto.LinkReading{}, false
	}
	handed := h.txBytes.Load()
	st, ok := LinkConnStats(h.link)
	if !ok {
		return kongproto.LinkReading{}, false
	}
	h.mu.Lock()
	full, fullAt := h.full, h.fullAt
	if h.fullRoad != st.SelectedAddr {
		full, fullAt = 0, time.Time{}
	}
	h.mu.Unlock()
	return kongproto.LinkReading{
		Bandwidth: int64(st.BandwidthBps),
		Full:      full,
		FullAt:    fullAt,
		Window:    int64(st.WindowBytes),
		RTT:       time.Duration(st.RTTSampleUs) * time.Microsecond,
		Handed:    handed,
		Waiting:   st.DatagramBacklogBytes,
		Sent:      st.SentPackets,
		Lost:      st.LostPackets,
		SentBytes: st.SentBytes,
		LostBytes: st.LostBytes,
		Relay:     st.PathKind == "relay",
		Road:      st.SelectedAddr,
	}, true
}

// FillRoad keeps the link's road busy for d, with packets of nothing while
// there is nothing else to send, so that bps leave in all. A link that had
// little to send does not know what its road carries, and this is how it finds
// out.
func (h *DatagramHub) FillRoad(d time.Duration, bps int64) {
	if h == nil {
		return
	}
	if l, ok := h.link.(interface{ fillRoad(time.Duration, int64) }); ok {
		l.fillRoad(d, bps)
	}
}

// CarryScreen has the link take a road that carries bps, if there is one, for
// the next 10 s: what goes as datagrams takes the link's road, and that is the
// one answered soonest, often a thin one. carries is what the road it is on
// turned out to carry when that is less, else zero.
func (h *DatagramHub) CarryScreen(bps, carries int64) {
	if h == nil {
		return
	}
	if l, ok := h.link.(interface{ carryScreen(int64, int64) }); ok {
		l.carryScreen(bps, carries)
	}
}

// RoadWasFull remembers what the link knows of its road now as what the road
// carries when it is full.
func (h *DatagramHub) RoadWasFull() {
	if h == nil {
		return
	}
	if st, ok := LinkConnStats(h.link); ok {
		h.mu.Lock()
		h.full, h.fullAt, h.fullRoad = int64(st.BandwidthBps), time.Now(), st.SelectedAddr
		h.mu.Unlock()
	}
}

// Register subscribes a media session tag to the link's datagrams and starts
// the link's single datagram reader. The returned function unregisters it
// and stops the reader once no session is left.
func (h *DatagramHub) Register(tag uint32, fn func(kind byte, payload []byte)) func() {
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
		go h.readLoop(ctx)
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

var datagramSendPool = sync.Pool{
	New: func() any {
		b := make([]byte, 2048)
		return &b
	},
}

// Send frames one RTP or RTCP packet as one datagram.
func (h *DatagramHub) Send(tag uint32, kind byte, payload []byte) error {
	if h == nil {
		return errors.New("link carries no datagrams")
	}
	total := kongproto.IrohDgramHeaderSize + len(payload)
	var buf []byte
	var bp *[]byte
	if total <= 2048 {
		bp = datagramSendPool.Get().(*[]byte)
		buf = (*bp)[:total]
	} else {
		buf = make([]byte, total)
	}
	buf[0] = kongproto.IrohDgramMagic
	buf[1] = kind
	binary.BigEndian.PutUint32(buf[2:6], tag)
	copy(buf[kongproto.IrohDgramHeaderSize:], payload)
	err := h.link.SendDatagram(buf)
	if bp != nil {
		datagramSendPool.Put(bp)
	}
	if err == nil {
		h.txBytes.Add(uint64(total))
	}
	return err
}

// WireBytes returns the datagram bytes sent and received through the hub.
func (h *DatagramHub) WireBytes() (tx, rx uint64) {
	if h == nil {
		return 0, 0
	}
	return h.txBytes.Load(), h.rxBytes.Load()
}

// Close unregisters every session and stops the reader.
func (h *DatagramHub) Close() {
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

func (h *DatagramHub) readLoop(ctx context.Context) {
	for {
		raw, err := h.link.ReadDatagram(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// The link is reconnecting; wait for it instead of spinning.
			select {
			case <-ctx.Done():
				return
			case <-h.link.Done():
			}
			if h.link.State() != LinkUp {
				select {
				case <-ctx.Done():
					return
				case <-linkStateWait(h.link):
				}
			}
			continue
		}
		h.rxBytes.Add(uint64(len(raw)))
		if len(raw) <= kongproto.IrohDgramHeaderSize || raw[0] != kongproto.IrohDgramMagic {
			continue
		}
		kind := raw[1]
		tag := binary.BigEndian.Uint32(raw[2:6])
		h.mu.Lock()
		fn := h.handlers[tag]
		h.mu.Unlock()
		if fn != nil {
			fn(kind, raw[kongproto.IrohDgramHeaderSize:])
		}
	}
}

// LinkStateChanged returns a channel closed at the link's next state change,
// or a closed channel when the link cannot report changes.
func LinkStateChanged(l Link) <-chan struct{} { return linkStateWait(l) }

// LinkReportsState reports whether l announces its state changes, so a
// caller can wait for one instead of polling.
func LinkReportsState(l Link) bool {
	_, ok := l.(interface{ stateChanged() <-chan struct{} })
	return ok
}

func linkStateWait(l Link) <-chan struct{} {
	if w, ok := l.(interface{ stateChanged() <-chan struct{} }); ok {
		return w.stateChanged()
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}

// WaitLinkUp waits until l carries streams. It fails when a dial attempt
// leaves the link down, or when ctx ends first.
func WaitLinkUp(ctx context.Context, l Link) error {
	for {
		ch := linkStateWait(l)
		switch l.State() {
		case LinkUp:
			return nil
		case LinkDown:
			return ErrLinkDown
		case LinkUpdateRequired:
			return fmt.Errorf("%w: update required", ErrLinkDown)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

// LinkPath reports the path a link's traffic takes now, for links that have
// paths. Its kinds, and those of its Paths, are named as PathClass names
// them.
func LinkPath(l Link) (irohp2p.ConnInfo, bool) {
	p, ok := l.(interface {
		livePath() (irohp2p.ConnInfo, bool)
	})
	if !ok {
		return irohp2p.ConnInfo{}, false
	}
	info, ok := p.livePath()
	if !ok {
		return info, false
	}
	info.PathKind = PathClass(info.PathKind, info.SelectedAddr)
	if len(info.Paths) > 0 {
		paths := make([]irohp2p.PathInfo, len(info.Paths))
		for i, pi := range info.Paths {
			pi.Kind = PathClass(pi.Kind, pi.Addr)
			paths[i] = pi
		}
		info.Paths = paths
	}
	return info, true
}

// PathClass names a path the way devices show and record it: "lan" for a
// direct path to a private, link-local or loopback address, so a home
// network reads apart from the internet, otherwise its kind ("direct",
// "tailnet" or "relay").
func PathClass(kind, addr string) string {
	if kind != "direct" {
		return kind
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return kind
	}
	if ip := ap.Addr().Unmap(); ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback() {
		return "lan"
	}
	return kind
}

// LinkUpSince reports when a link that is up came up, or zero.
func LinkUpSince(l Link) time.Time {
	if p, ok := l.(interface{ upSince() time.Time }); ok {
		return p.upSince()
	}
	return time.Time{}
}

// LinkConnStats reports the live counters of a link's connection, for links
// that have one.
func LinkConnStats(l Link) (irohp2p.ConnStats, bool) {
	if p, ok := l.(interface {
		connStats() (irohp2p.ConnStats, bool)
	}); ok {
		return p.connStats()
	}
	return irohp2p.ConnStats{}, false
}

// LinkConn is a stream another device opened on a link, as the server's
// HTTP layer sees it.
type LinkConn struct {
	Stream
	Link Link
}

// Unwrap returns the stream, so lane changes reach it.
func (c *LinkConn) Unwrap() net.Conn { return c.Stream }

type linkConnCtxKey struct{}

// WithLinkConn returns ctx carrying the stream a request arrived on.
func WithLinkConn(ctx context.Context, c *LinkConn) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, linkConnCtxKey{}, c)
}

// LinkConnFromContext returns the stream a request arrived on, or nil for a
// request that did not arrive on a link.
func LinkConnFromContext(ctx context.Context) *LinkConn {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(linkConnCtxKey{}).(*LinkConn)
	return c
}

// SetRequestLane moves the stream a request arrived on to a lane's send
// priority, when it arrived on a link.
func SetRequestLane(ctx context.Context, lane kongproto.Lane) {
	if c := LinkConnFromContext(ctx); c != nil {
		SetStreamLane(c.Stream, lane)
	}
}

// RequestDatagrams returns the datagram hub of the link a request arrived
// on, or nil.
func RequestDatagrams(ctx context.Context) *DatagramHub {
	if c := LinkConnFromContext(ctx); c != nil {
		return LinkDatagrams(c.Link)
	}
	return nil
}

// SetStreamLane moves a stream to a lane's send priority, when conn is a
// link stream.
func SetStreamLane(conn net.Conn, lane kongproto.Lane) {
	for conn != nil {
		if p, ok := conn.(interface{ SetPriority(int) error }); ok {
			_ = p.SetPriority(lane.Policy().Priority)
			return
		}
		u, ok := conn.(interface{ Unwrap() net.Conn })
		if !ok {
			return
		}
		conn = u.Unwrap()
	}
}
