package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RequestContext is passed to registered server-side RPC/stream handlers.
type RequestContext struct {
	Header RequestHeader
	Body   io.Reader
}

// ResponseResult is returned by registered handlers. Body may be nil for pure
// JSON responses or a raw binary reader/bytes for zero-Base64 streaming.
type ResponseResult struct {
	Status         int
	ErrorCode      string
	ErrorMessage   string
	Meta           json.RawMessage
	DependsOnTopic string
	DependsOnSeq   uint64
	Body           io.Reader
	BodyBytes      []byte
	BodyLength     int64
}

// Handler processes a StreamKindRequest invocation on the server side.
type Handler func(ctx context.Context, req RequestContext) ResponseResult

// Options tunes session limits, timeouts, and clock injection.
type Options struct {
	InactivityTimeout time.Duration
	MaxActiveStreams  int
	MaxP4Concurrent   int
	DedupLimit        int
	DedupTTL          time.Duration
	Now               func() time.Time
}

func (o Options) withDefaults() Options {
	if o.InactivityTimeout <= 0 {
		o.InactivityTimeout = 30 * time.Second
	}
	if o.MaxActiveStreams <= 0 {
		o.MaxActiveStreams = 256
	}
	if o.MaxP4Concurrent <= 0 {
		o.MaxP4Concurrent = 8
	}
	if o.DedupLimit <= 0 {
		o.DedupLimit = 256
	}
	if o.DedupTTL <= 0 {
		o.DedupTTL = 5 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// TopicPublisher writes strictly ordered events onto a dedicated topic stream
// whose priority can be dynamically raised/lowered (P2 active <-> P3 background).
type TopicPublisher struct {
	topic  string
	stream Stream
	mu     sync.Mutex
	seq    uint64
	closed bool
}

func (p *TopicPublisher) Publish(payload []byte) (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, ErrSessionClosed
	}
	p.seq++
	seq := p.seq
	if err := writeTopicFrame(p.stream, seq, payload); err != nil {
		return 0, err
	}
	return seq, nil
}

func (p *TopicPublisher) SetPriority(priority int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrSessionClosed
	}
	return p.stream.SetPriority(priority)
}

func (p *TopicPublisher) CurrentSeq() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seq
}

func (p *TopicPublisher) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	return p.stream.Close()
}

// Session implements the KongNet multiplexed priority session over any
// Multiplexer (Iroh QUIC or deterministic simulator).
type Session struct {
	mux  Multiplexer
	opts Options

	ctx    context.Context
	cancel context.CancelFunc
	closed atomic.Bool

	ctrlMu     sync.Mutex
	ctrlStream Stream

	handlerMu sync.RWMutex
	handlers  map[string]Handler

	inflightMu sync.Mutex
	inflight   map[string]context.CancelFunc

	dedup         *dedupCache
	dedupFlightMu sync.Mutex
	dedupFlights  map[string]*dedupFlight

	streamSem chan struct{}
	p4Sem     chan struct{}

	topicMu      sync.Mutex
	topicSeq     map[string]uint64
	topicWaiters map[string][]topicWaiter
	topicSubs    map[string]func(TopicEvent)
	topicPubs    map[string]*TopicPublisher
}

type dedupFlight struct {
	done chan struct{}
	hdr  ResponseHeader
	body []byte
}

type topicWaiter struct {
	target uint64
	ch     chan struct{}
}

// NewSession wraps a Multiplexer into a KongNet Session. Call StartClient
// or StartServer to establish the P0 control stream and begin accept loops.
func NewSession(mux Multiplexer, opts Options) *Session {
	opts = opts.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	return &Session{
		mux:          mux,
		opts:         opts,
		ctx:          ctx,
		cancel:       cancel,
		handlers:     make(map[string]Handler),
		inflight:     make(map[string]context.CancelFunc),
		dedup:        newDedupCache(opts.DedupLimit, opts.DedupTTL),
		dedupFlights: make(map[string]*dedupFlight),
		streamSem:    make(chan struct{}, opts.MaxActiveStreams),
		p4Sem:        make(chan struct{}, opts.MaxP4Concurrent),
		topicSeq:     make(map[string]uint64),
		topicWaiters: make(map[string][]topicWaiter),
		topicSubs:    make(map[string]func(TopicEvent)),
		topicPubs:    make(map[string]*TopicPublisher),
	}
}

func (s *Session) RegisterHandler(method string, h Handler) {
	s.handlerMu.Lock()
	s.handlers[strings.TrimSpace(method)] = h
	s.handlerMu.Unlock()
}

func (s *Session) SubscribeTopic(topic string, fn func(TopicEvent)) {
	s.topicMu.Lock()
	s.topicSubs[topic] = fn
	s.topicMu.Unlock()
}

func (s *Session) Stats() (TransportStats, bool) {
	return s.mux.Stats()
}

// StartClient opens the P0 control stream, performs the KongNet Hello
// handshake, and launches the incoming stream accept loop (for server-pushed topics).
func (s *Session) StartClient(ctx context.Context, peerID string) error {
	ctrl, err := s.mux.OpenStream(ctx)
	if err != nil {
		return err
	}
	_ = ctrl.SetPriority(PriorityControl)
	if _, err := ctrl.Write([]byte{StreamKindControl}); err != nil {
		_ = ctrl.Close()
		return err
	}
	if err := writeJSONFrame(ctrl, ControlMessage{
		Type:           "hello",
		Protocol:       ALPN,
		PeerID:         peerID,
		TimestampMilli: s.opts.Now().UnixMilli(),
	}); err != nil {
		_ = ctrl.Close()
		return err
	}
	var ack ControlMessage
	if err := readJSONFrame(ctrl, maxControlFrameBytes, &ack); err != nil {
		_ = ctrl.Close()
		return err
	}
	if ack.Type != "hello_ack" || ack.Protocol != ALPN {
		_ = ctrl.Close()
		return fmt.Errorf("unexpected control handshake response: %+v", ack)
	}
	s.ctrlMu.Lock()
	s.ctrlStream = ctrl
	s.ctrlMu.Unlock()

	go s.readControlLoop(ctrl)
	go s.acceptLoop()
	return nil
}

// StartServer starts the accept loop handling the P0 control stream,
// StreamKindRequest RPC/binary streams, and StreamKindTopic streams.
func (s *Session) StartServer() {
	go s.acceptLoop()
}

func (s *Session) Close() error {
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	s.cancel()
	s.ctrlMu.Lock()
	if s.ctrlStream != nil {
		_ = s.ctrlStream.Close()
		s.ctrlStream = nil
	}
	s.ctrlMu.Unlock()
	s.inflightMu.Lock()
	for id, fn := range s.inflight {
		fn()
		delete(s.inflight, id)
	}
	s.inflightMu.Unlock()
	return s.mux.Close()
}

func (s *Session) sendControl(msg ControlMessage) error {
	s.ctrlMu.Lock()
	ctrl := s.ctrlStream
	if ctrl == nil {
		s.ctrlMu.Unlock()
		return ErrSessionClosed
	}
	err := writeJSONFrame(ctrl, msg)
	s.ctrlMu.Unlock()
	return err
}

func (s *Session) readControlLoop(ctrl Stream) {
	for {
		var msg ControlMessage
		if err := readJSONFrame(ctrl, maxControlFrameBytes, &msg); err != nil {
			if !s.closed.Load() {
				_ = s.Close()
			}
			return
		}
		switch msg.Type {
		case "cancel":
			if msg.ReqID != "" {
				s.inflightMu.Lock()
				if cancelFn, ok := s.inflight[msg.ReqID]; ok {
					cancelFn()
				}
				s.inflightMu.Unlock()
			}
		case "reprioritize":
			if msg.Topic != "" {
				s.topicMu.Lock()
				pub := s.topicPubs[msg.Topic]
				s.topicMu.Unlock()
				if pub != nil {
					_ = pub.SetPriority(msg.Priority)
				}
			}
		case "ping":
			_ = s.sendControl(ControlMessage{Type: "pong", TimestampMilli: msg.TimestampMilli})
		case "revoke":
			_ = s.Close()
			return
		}
	}
}

func (s *Session) acceptLoop() {
	for {
		st, err := s.mux.AcceptStream(s.ctx)
		if err != nil {
			return
		}
		go s.handleAcceptedStream(st)
	}
}

func (s *Session) handleAcceptedStream(st Stream) {
	var kindBuf [1]byte
	if _, err := io.ReadFull(st, kindBuf[:]); err != nil {
		_ = st.Close()
		return
	}
	switch kindBuf[0] {
	case StreamKindControl:
		s.handleControlStream(st)
	case StreamKindRequest:
		s.handleRequestStream(st)
	case StreamKindTopic:
		s.handleIncomingTopicStream(st)
	default:
		_ = st.Reset(ErrCodeProtocol)
		_ = st.Close()
	}
}

func (s *Session) handleControlStream(st Stream) {
	_ = st.SetPriority(PriorityControl)
	var hello ControlMessage
	if err := readJSONFrame(st, maxControlFrameBytes, &hello); err != nil {
		_ = st.Close()
		return
	}
	if hello.Type != "hello" || hello.Protocol != ALPN {
		_ = st.Reset(ErrCodeProtocol)
		_ = st.Close()
		return
	}
	s.ctrlMu.Lock()
	s.ctrlStream = st
	err := writeJSONFrame(st, ControlMessage{
		Type:           "hello_ack",
		Protocol:       ALPN,
		TimestampMilli: s.opts.Now().UnixMilli(),
	})
	s.ctrlMu.Unlock()
	if err != nil {
		_ = st.Close()
		return
	}
	s.readControlLoop(st)
}

func (s *Session) handleRequestStream(st Stream) {
	defer st.Close()

	// Global receiver concurrency guard so a flood cannot exhaust memory/goroutines.
	select {
	case s.streamSem <- struct{}{}:
		defer func() { <-s.streamSem }()
	default:
		_ = st.Reset(ErrCodeOverloaded)
		return
	}

	var hdr RequestHeader
	if err := readJSONFrame(NewProgressTimeoutReader(st, s.opts.InactivityTimeout, s.opts.Now), maxHeaderBytes, &hdr); err != nil {
		return
	}
	prio := hdr.Priority
	if prio <= 0 {
		prio = PriorityInteractive
	}
	_ = st.SetPriority(prio)

	// Separate bulk (P4) concurrency semaphore so large file transfers NEVER
	// starve P0/P1 interactive RPC streams.
	if prio <= PriorityBulk {
		select {
		case s.p4Sem <- struct{}{}:
			defer func() { <-s.p4Sem }()
		default:
			_ = writeJSONFrame(st, ResponseHeader{
				ReqID:        hdr.ReqID,
				Status:       429,
				ErrorCode:    "overloaded",
				ErrorMessage: ErrOverloaded.Error(),
			})
			_ = st.CloseWrite()
			return
		}
	}

	// Idempotent deduplication cache + in-flight singleflight coalescing so
	// concurrent reconnect retries of the same req_id execute side effects once.
	var ownFlight *dedupFlight
	if hdr.Idempotent && hdr.ReqID != "" {
		if cachedHdr, cachedBody, ok := s.dedup.Get(hdr.ReqID, s.opts.Now()); ok {
			pw := NewProgressTimeoutWriter(st, s.opts.InactivityTimeout, s.opts.Now)
			_ = writeJSONFrame(pw, cachedHdr)
			if len(cachedBody) > 0 {
				_, _ = pw.Write(cachedBody)
			}
			_ = st.CloseWrite()
			return
		}
		s.dedupFlightMu.Lock()
		if cachedHdr, cachedBody, ok := s.dedup.Get(hdr.ReqID, s.opts.Now()); ok {
			s.dedupFlightMu.Unlock()
			pw := NewProgressTimeoutWriter(st, s.opts.InactivityTimeout, s.opts.Now)
			_ = writeJSONFrame(pw, cachedHdr)
			if len(cachedBody) > 0 {
				_, _ = pw.Write(cachedBody)
			}
			_ = st.CloseWrite()
			return
		}
		if existing, busy := s.dedupFlights[hdr.ReqID]; busy {
			s.dedupFlightMu.Unlock()
			select {
			case <-existing.done:
				pw := NewProgressTimeoutWriter(st, s.opts.InactivityTimeout, s.opts.Now)
				_ = writeJSONFrame(pw, existing.hdr)
				if len(existing.body) > 0 {
					_, _ = pw.Write(existing.body)
				}
				_ = st.CloseWrite()
			case <-s.ctx.Done():
			}
			return
		}
		ownFlight = &dedupFlight{done: make(chan struct{})}
		s.dedupFlights[hdr.ReqID] = ownFlight
		s.dedupFlightMu.Unlock()
		defer func() {
			s.dedupFlightMu.Lock()
			if s.dedupFlights[hdr.ReqID] == ownFlight {
				delete(s.dedupFlights, hdr.ReqID)
			}
			s.dedupFlightMu.Unlock()
			select {
			case <-ownFlight.done:
			default:
				close(ownFlight.done)
			}
		}()
	}

	s.handlerMu.RLock()
	h, exists := s.handlers[strings.TrimSpace(hdr.Method)]
	s.handlerMu.RUnlock()
	if !exists {
		_ = writeJSONFrame(st, ResponseHeader{
			ReqID:        hdr.ReqID,
			Status:       404,
			ErrorCode:    "method_not_found",
			ErrorMessage: ErrMethodUnknown.Error(),
		})
		_ = st.CloseWrite()
		return
	}

	reqCtx, cancelReq := context.WithCancel(s.ctx)
	if hdr.ReqID != "" {
		s.inflightMu.Lock()
		s.inflight[hdr.ReqID] = cancelReq
		s.inflightMu.Unlock()
		defer func() {
			s.inflightMu.Lock()
			delete(s.inflight, hdr.ReqID)
			s.inflightMu.Unlock()
			cancelReq()
		}()
	} else {
		defer cancelReq()
	}

	bodyReader := io.Reader(NewProgressTimeoutReader(st, s.opts.InactivityTimeout, s.opts.Now))
	if hdr.BodyLength >= 0 && hdr.BodyLength == 0 {
		// Still allow streaming until EOF if caller sent body without BodyLength.
	}
	res := h(reqCtx, RequestContext{
		Header: hdr,
		Body:   bodyReader,
	})
	if res.Status == 0 {
		if res.ErrorCode != "" || res.ErrorMessage != "" {
			res.Status = 500
		} else {
			res.Status = 200
		}
	}
	respHdr := ResponseHeader{
		ReqID:          hdr.ReqID,
		Status:         res.Status,
		ErrorCode:      res.ErrorCode,
		ErrorMessage:   res.ErrorMessage,
		Meta:           res.Meta,
		DependsOnTopic: res.DependsOnTopic,
		DependsOnSeq:   res.DependsOnSeq,
		BodyLength:     res.BodyLength,
	}
	if len(res.BodyBytes) > 0 && respHdr.BodyLength == 0 {
		respHdr.BodyLength = int64(len(res.BodyBytes))
	}
	if hdr.Idempotent && hdr.ReqID != "" && res.Body == nil {
		s.dedup.Put(hdr.ReqID, respHdr, res.BodyBytes, s.opts.Now())
	}
	if ownFlight != nil {
		ownFlight.hdr = respHdr
		ownFlight.body = append([]byte(nil), res.BodyBytes...)
		close(ownFlight.done)
	}

	pw := NewProgressTimeoutWriter(st, s.opts.InactivityTimeout, s.opts.Now)
	if err := writeJSONFrame(pw, respHdr); err != nil {
		return
	}
	if len(res.BodyBytes) > 0 {
		if _, err := pw.Write(res.BodyBytes); err != nil {
			return
		}
	} else if res.Body != nil {
		_, _ = io.Copy(pw, res.Body)
	}
	_ = st.CloseWrite()
}

// OpenTopic opens a server->client ordered push stream for a topic.
func (s *Session) OpenTopic(ctx context.Context, topic string, priority int) (*TopicPublisher, error) {
	if priority <= 0 {
		priority = PriorityActive
	}
	st, err := s.mux.OpenStream(ctx)
	if err != nil {
		return nil, err
	}
	_ = st.SetPriority(priority)
	if _, err := st.Write([]byte{StreamKindTopic}); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err := writeJSONFrame(st, TopicOpenHeader{Topic: topic, Priority: priority}); err != nil {
		_ = st.Close()
		return nil, err
	}
	pub := &TopicPublisher{topic: topic, stream: st}
	s.topicMu.Lock()
	s.topicPubs[topic] = pub
	s.topicMu.Unlock()
	return pub, nil
}

// ReprioritizeTopic asks the remote peer to change a topic stream's priority
// (e.g., switching an Agent session between P2 active and P3 background).
func (s *Session) ReprioritizeTopic(topic string, priority int) error {
	return s.sendControl(ControlMessage{
		Type:     "reprioritize",
		Topic:    topic,
		Priority: priority,
	})
}

func (s *Session) handleIncomingTopicStream(st Stream) {
	defer st.Close()
	var openHdr TopicOpenHeader
	if err := readJSONFrame(st, maxHeaderBytes, &openHdr); err != nil {
		return
	}
	for {
		seq, payload, err := readTopicFrame(st)
		if err != nil {
			return
		}
		ev := TopicEvent{
			Topic:   openHdr.Topic,
			Seq:     seq,
			Payload: payload,
		}
		s.topicMu.Lock()
		sub := s.topicSubs[openHdr.Topic]
		s.topicMu.Unlock()
		if sub != nil {
			sub(ev)
		}
		s.advanceTopicSeq(openHdr.Topic, seq)
	}
}

func (s *Session) advanceTopicSeq(topic string, seq uint64) {
	s.topicMu.Lock()
	if seq > s.topicSeq[topic] {
		s.topicSeq[topic] = seq
	}
	cur := s.topicSeq[topic]
	waiters := s.topicWaiters[topic]
	if len(waiters) > 0 {
		remaining := waiters[:0]
		for _, w := range waiters {
			if cur >= w.target {
				close(w.ch)
			} else {
				remaining = append(remaining, w)
			}
		}
		if len(remaining) == 0 {
			delete(s.topicWaiters, topic)
		} else {
			s.topicWaiters[topic] = remaining
		}
	}
	s.topicMu.Unlock()
}

// WaitCausalSeq blocks until the local subscriber has processed all topic
// events up to targetSeq, or ctx expires.
func (s *Session) WaitCausalSeq(ctx context.Context, topic string, targetSeq uint64) error {
	if topic == "" || targetSeq == 0 {
		return nil
	}
	s.topicMu.Lock()
	if s.topicSeq[topic] >= targetSeq {
		s.topicMu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	s.topicWaiters[topic] = append(s.topicWaiters[topic], topicWaiter{target: targetSeq, ch: ch})
	s.topicMu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.ctx.Done():
		return ErrSessionClosed
	}
}

// Invoke sends a priority-tagged RPC/binary request on its own QUIC stream,
// supports wire-level cancellation on ctx.Done(), uses progress-based timeouts,
// and enforces causal DependsOnTopic/DependsOnSeq barriers before returning.
func (s *Session) Invoke(
	ctx context.Context,
	hdr RequestHeader,
	body io.Reader,
) (ResponseHeader, []byte, error) {
	if s.closed.Load() {
		return ResponseHeader{}, nil, ErrSessionClosed
	}
	if strings.TrimSpace(hdr.ReqID) == "" {
		var rnd [12]byte
		_, _ = rand.Read(rnd[:])
		hdr.ReqID = hex.EncodeToString(rnd[:])
	}
	if hdr.Priority <= 0 {
		hdr.Priority = PriorityInteractive
	}

	st, err := s.mux.OpenStream(ctx)
	if err != nil {
		return ResponseHeader{}, nil, err
	}
	defer st.Close()
	_ = st.SetPriority(hdr.Priority)

	// Wire-level cancel watcher: on ctx cancellation, send P0 Cancel AND reset stream.
	stopCancelWatch := make(chan struct{})
	defer close(stopCancelWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = s.sendControl(ControlMessage{Type: "cancel", ReqID: hdr.ReqID})
			_ = st.Reset(ErrCodeCanceled)
			_ = st.StopSending(ErrCodeCanceled)
		case <-stopCancelWatch:
		}
	}()

	pw := NewProgressTimeoutWriter(st, s.opts.InactivityTimeout, s.opts.Now)
	if _, err := pw.Write([]byte{StreamKindRequest}); err != nil {
		return ResponseHeader{}, nil, err
	}
	if err := writeJSONFrame(pw, hdr); err != nil {
		return ResponseHeader{}, nil, err
	}
	if body != nil {
		if _, err := io.Copy(pw, body); err != nil {
			if ctx.Err() != nil {
				return ResponseHeader{}, nil, ctx.Err()
			}
			return ResponseHeader{}, nil, err
		}
	}
	if err := st.CloseWrite(); err != nil {
		return ResponseHeader{}, nil, err
	}

	pr := NewProgressTimeoutReader(st, s.opts.InactivityTimeout, s.opts.Now)
	var respHdr ResponseHeader
	if err := readJSONFrame(pr, maxHeaderBytes, &respHdr); err != nil {
		if ctx.Err() != nil {
			return ResponseHeader{}, nil, ctx.Err()
		}
		return ResponseHeader{}, nil, err
	}
	var respBody bytes.Buffer
	if _, err := io.Copy(&respBody, pr); err != nil && !errors.Is(err, io.EOF) {
		if ctx.Err() != nil {
			return ResponseHeader{}, nil, ctx.Err()
		}
		return ResponseHeader{}, nil, err
	}

	// Enforce causal ordering barrier before handing response to caller.
	if respHdr.DependsOnTopic != "" && respHdr.DependsOnSeq > 0 {
		if err := s.WaitCausalSeq(ctx, respHdr.DependsOnTopic, respHdr.DependsOnSeq); err != nil {
			return ResponseHeader{}, nil, err
		}
	}
	return respHdr, respBody.Bytes(), nil
}
