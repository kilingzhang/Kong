package sim

import (
	"context"
	"errors"
	"io"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongnet/session"
)

// LinkProfile configures deterministic network impairments on a simulated QUIC link.
type LinkProfile struct {
	Seed                 int64
	OneWayLatency        time.Duration
	Jitter               time.Duration
	BandwidthBytesPerSec int // 0 = unlimited
	DropRate             float64
	BurstLossProb        float64
	PMTU                 int
	Blackhole            bool
}

// Network simulates a bidirectional priority-scheduled multiplexed transport
// pair (ClientMux <-> ServerMux) with programmable latency, bandwidth pacing,
// packet loss stats, and blackhole injection.
type Network struct {
	mu      sync.Mutex
	profile LinkProfile
	rng     *rand.Rand

	sentPackets        atomic.Uint64
	lostPackets        atomic.Uint64
	blackholesDetected atomic.Uint64
	blackholed         atomic.Bool

	clientToServer chan *simChunk
	serverToClient chan *simChunk

	clientAccept chan *simStream
	serverAccept chan *simStream

	closed chan struct{}
	once   sync.Once
}

type simChunk struct {
	src      *simStream
	priority int
	stream   *simStream
	data     []byte
	eof      bool
	reset    bool
}

func NewNetwork(profile LinkProfile) (*Mux, *Mux, *Network) {
	if profile.PMTU <= 0 {
		profile.PMTU = 1280
	}
	if profile.Seed == 0 {
		profile.Seed = 42
	}
	n := &Network{
		profile:        profile,
		rng:            rand.New(rand.NewSource(profile.Seed)),
		clientToServer: make(chan *simChunk, 4096),
		serverToClient: make(chan *simChunk, 4096),
		clientAccept:   make(chan *simStream, 512),
		serverAccept:   make(chan *simStream, 512),
		closed:         make(chan struct{}),
	}
	n.blackholed.Store(profile.Blackhole)

	go n.pumpDirection(n.clientToServer)
	go n.pumpDirection(n.serverToClient)

	clientMux := &Mux{net: n, peerID: "sim-server", isClient: true}
	serverMux := &Mux{net: n, peerID: "sim-client", isClient: false}
	return clientMux, serverMux, n
}

func (n *Network) SetBlackhole(v bool) {
	prev := n.blackholed.Swap(v)
	if v && !prev {
		n.blackholesDetected.Add(1)
	}
}

func (n *Network) SetPMTU(mtu int) {
	n.mu.Lock()
	n.profile.PMTU = mtu
	n.mu.Unlock()
}

func (n *Network) Close() {
	n.once.Do(func() {
		close(n.closed)
	})
}

// pumpDirection drains pending chunks in strict priority order (P0 > P1 > P2 > P3 > P4)
// and paces delivery according to BandwidthBytesPerSec and OneWayLatency.
func (n *Network) pumpDirection(in chan *simChunk) {
	var pending []*simChunk
	for {
		if len(pending) == 0 {
			select {
			case <-n.closed:
				return
			case c := <-in:
				pending = append(pending, c)
			}
		}
		// Drain all immediately ready chunks so priority scheduling sees both
		// bulk P4 and interactive P1 chunks sitting in the send queue.
		for {
			select {
			case c := <-in:
				pending = append(pending, c)
			default:
				goto pick
			}
		}
	pick:
		// Strict stream-priority selection matching QUIC semantics: read the
		// stream's LIVE priority (so dynamic ReprioritizeTopic lifts all queued
		// chunks on that stream together) and break ties strictly FIFO so an
		// earlier chunk on the same stream is NEVER overtaken by a later one!
		bestIdx := 0
		bestPrio := pending[0].priority
		if pending[0].src != nil {
			bestPrio = int(pending[0].src.priority.Load())
		}
		for i := 1; i < len(pending); i++ {
			p := pending[i].priority
			if pending[i].src != nil {
				p = int(pending[i].src.priority.Load())
			}
			if p > bestPrio {
				bestPrio = p
				bestIdx = i
			}
		}
		chunk := pending[bestIdx]
		pending = append(pending[:bestIdx], pending[bestIdx+1:]...)

		n.sentPackets.Add(1)
		if n.blackholed.Load() {
			n.lostPackets.Add(1)
			continue
		}

		n.mu.Lock()
		bw := n.profile.BandwidthBytesPerSec
		lat := n.profile.OneWayLatency
		jit := n.profile.Jitter
		drop := n.profile.DropRate
		var extra time.Duration
		if jit > 0 {
			extra = time.Duration(n.rng.Int63n(int64(jit)))
		}
		retransmit := drop > 0 && n.rng.Float64() < drop
		n.mu.Unlock()

		if retransmit {
			n.lostPackets.Add(1)
			// Simulate reliable QUIC stream fast retransmission (1 RTT penalty).
			lat += lat
		}
		if bw > 0 && len(chunk.data) > 0 {
			txTime := time.Duration(float64(len(chunk.data)) / float64(bw) * float64(time.Second))
			if txTime > 0 {
				timer := time.NewTimer(txTime)
				select {
				case <-n.closed:
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
		deliverDelay := lat + extra
		if deliverDelay <= 0 {
			chunk.stream.deliver(chunk)
		} else {
			// Preserve per-stream FIFO byte ordering (matching QUIC stream delivery)
			// by sequencing deliveries through the target stream's ordered inbox.
			chunk.stream.deliverAfter(chunk, deliverDelay)
		}
	}
}

// Mux implements session.Multiplexer over the deterministic simulated Network.
type Mux struct {
	net      *Network
	peerID   string
	isClient bool
}

func (m *Mux) OpenStream(ctx context.Context) (session.Stream, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.net.closed:
		return nil, io.EOF
	default:
	}
	local, remote := newStreamPair(m.net, m.isClient)
	acceptCh := m.net.serverAccept
	if !m.isClient {
		acceptCh = m.net.clientAccept
	}
	select {
	case acceptCh <- remote:
		return local, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.net.closed:
		return nil, io.EOF
	}
}

func (m *Mux) AcceptStream(ctx context.Context) (session.Stream, error) {
	acceptCh := m.net.clientAccept
	if !m.isClient {
		acceptCh = m.net.serverAccept
	}
	select {
	case st := <-acceptCh:
		return st, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-m.net.closed:
		return nil, io.EOF
	}
}

func (m *Mux) RemotePeerID() string { return m.peerID }

func (m *Mux) Stats() (session.TransportStats, bool) {
	m.net.mu.Lock()
	mtu := m.net.profile.PMTU
	rtt := m.net.profile.OneWayLatency.Milliseconds() * 2
	bw := uint64(m.net.profile.BandwidthBytesPerSec * 8)
	m.net.mu.Unlock()
	return session.TransportStats{
		PathKind:           "direct",
		RTTMs:              rtt,
		CurrentMTU:         mtu,
		SentPackets:        m.net.sentPackets.Load(),
		LostPackets:        m.net.lostPackets.Load(),
		BlackHolesDetected: m.net.blackholesDetected.Load(),
		BandwidthBps:       bw,
	}, true
}

func (m *Mux) Close() error {
	m.net.Close()
	return nil
}

type simStream struct {
	net      *Network
	outCh    chan *simChunk
	peer     *simStream
	priority atomic.Int32

	deliverMu    sync.Mutex
	lastDeliver  time.Time
	deliverChain chan struct{}
	mu           sync.Mutex
	buf          []byte
	eof          bool
	reset        bool
	closedWrite  bool
	readDeadline time.Time
	notifyCh     chan struct{}
}

func (s *simStream) deliverAfter(c *simChunk, delay time.Duration) {
	s.deliverMu.Lock()
	target := time.Now().Add(delay)
	if !s.lastDeliver.IsZero() && target.Before(s.lastDeliver) {
		target = s.lastDeliver
	}
	s.lastDeliver = target
	prevDone := s.deliverChain
	myDone := make(chan struct{})
	s.deliverChain = myDone
	s.deliverMu.Unlock()

	go func() {
		defer close(myDone)
		if prevDone != nil {
			select {
			case <-prevDone:
			case <-s.net.closed:
				return
			}
		}
		if wait := time.Until(target); wait > 0 {
			t := time.NewTimer(wait)
			select {
			case <-t.C:
			case <-s.net.closed:
				t.Stop()
				return
			}
		}
		s.deliver(c)
	}()
}

func newStreamPair(n *Network, clientInitiated bool) (*simStream, *simStream) {
	aOut := n.clientToServer
	bOut := n.serverToClient
	if !clientInitiated {
		aOut, bOut = bOut, aOut
	}
	a := &simStream{net: n, outCh: aOut, notifyCh: make(chan struct{}, 1)}
	b := &simStream{net: n, outCh: bOut, notifyCh: make(chan struct{}, 1)}
	a.peer = b
	b.peer = a
	a.priority.Store(session.PriorityInteractive)
	b.priority.Store(session.PriorityInteractive)
	return a, b
}

func (s *simStream) signal() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *simStream) deliver(c *simChunk) {
	s.mu.Lock()
	if c.reset {
		s.reset = true
	} else if c.eof {
		s.eof = true
	} else if len(c.data) > 0 {
		s.buf = append(s.buf, c.data...)
	}
	s.mu.Unlock()
	s.signal()
}

func (s *simStream) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.buf) > 0 {
			n := copy(p, s.buf)
			s.buf = s.buf[n:]
			s.mu.Unlock()
			return n, nil
		}
		if s.reset {
			s.mu.Unlock()
			return 0, errors.New("stream reset by peer")
		}
		if s.eof {
			s.mu.Unlock()
			return 0, io.EOF
		}
		dl := s.readDeadline
		s.mu.Unlock()

		var timer *time.Timer
		var timerCh <-chan time.Time
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(rem)
			timerCh = timer.C
		}
		select {
		case <-s.notifyCh:
			if timer != nil {
				timer.Stop()
			}
		case <-s.net.closed:
			if timer != nil {
				timer.Stop()
			}
			return 0, io.EOF
		case <-timerCh:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (s *simStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	if s.closedWrite {
		s.mu.Unlock()
		return 0, errors.New("write after CloseWrite")
	}
	s.mu.Unlock()

	prio := int(s.priority.Load())
	// Chunk writes into MTU-sized packets so higher-priority streams can preempt
	// mid-transfer between packets just like QUIC frames!
	const chunkSize = 4096
	total := 0
	for len(p) > 0 {
		step := len(p)
		if step > chunkSize {
			step = chunkSize
		}
		cp := make([]byte, step)
		copy(cp, p[:step])
		select {
		case s.outCh <- &simChunk{src: s, priority: prio, stream: s.peer, data: cp}:
		case <-s.net.closed:
			return total, io.EOF
		}
		total += step
		p = p[step:]
	}
	return total, nil
}

func (s *simStream) CloseWrite() error {
	s.mu.Lock()
	if s.closedWrite {
		s.mu.Unlock()
		return nil
	}
	s.closedWrite = true
	s.mu.Unlock()
	select {
	case s.outCh <- &simChunk{src: s, priority: int(s.priority.Load()), stream: s.peer, eof: true}:
	case <-s.net.closed:
	}
	return nil
}

func (s *simStream) Close() error {
	return s.CloseWrite()
}

func (s *simStream) SetPriority(priority int) error {
	s.priority.Store(int32(priority))
	return nil
}

func (s *simStream) Reset(_ uint32) error {
	s.mu.Lock()
	s.closedWrite = true
	s.mu.Unlock()
	select {
	case s.outCh <- &simChunk{src: s, priority: session.PriorityControl, stream: s.peer, reset: true}:
	case <-s.net.closed:
	}
	return nil
}

func (s *simStream) StopSending(_ uint32) error {
	s.mu.Lock()
	s.reset = true
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *simStream) SetDeadline(t time.Time) error {
	return s.SetReadDeadline(t)
}

func (s *simStream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *simStream) SetWriteDeadline(_ time.Time) error {
	return nil
}
