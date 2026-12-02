package remotertp

import (
	"encoding/binary"
	"errors"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"kong/internal/kongproto"
	"sync"
	"time"
)

func (s *RemoteHostRTPSender) SendFrame(frame kongproto.RemoteHostFrame) error {
	select {
	case <-s.closed:
		return errors.New("remotehost rtp sender closed")
	default:
	}
	s.refreshPathState(time.Now())
	for attempt := 0; attempt < 2; attempt++ {
		s.mu.Lock()
		mtu := s.mtu
		s.mu.Unlock()
		payloads := s.payloader.Packetize(mtu, frame.Data)
		if len(payloads) == 0 {
			return nil
		}

		s.mu.Lock()
		ts := uint32((frame.PTSMicros * 90) / 1000)
		if attempt == 0 {
			if s.hasLast && ts == s.lastTS {
				// Ensure every frame has a distinct 90kHz RTP timestamp so the
				// receiver never merges two consecutive frames into one bucket.
				ts = s.lastTS + 1
			}
			s.lastTS = ts
			s.hasLast = true
		} else {
			ts = s.lastTS + 1
			s.lastTS = ts
		}
		baseSeq := s.seq
		s.seq += uint16(len(payloads))
		s.mu.Unlock()

		// AIMD micro-burst pacer: skip inter-batch sleeps for normal direct
		// P-frames under 24 packets (~28 KB) so 60fps LAN/direct frames never
		// suffer OS timer jitter (1-3ms per time.Sleep). For keyframes, large
		// bursts, relay, or congested links, cap sleep count (<= 4 batches) and
		// bound total elapsed pacing wall time to the target window.
		batchSize := remoteHostBurstSizeDefault
		baseWindowMs := 4
		congState := "normal"
		if s.budget != nil {
			dec := s.budget.Last()
			if dec.BurstSize >= RemoteHostBurstSizeMin {
				batchSize = dec.BurstSize
			}
			if dec.PacingWindowMs > 0 {
				baseWindowMs = dec.PacingWindowMs
			}
			if dec.CongestionState != "" {
				congState = dec.CongestionState
			}
		}
		relayNow, pathRTTMs := s.pathState()
		wanDirect := !relayNow && pathRTTMs >= 25
		if wanDirect && batchSize > 5 {
			batchSize = 5
		}
		paceInterval := time.Duration(0)
		maxPaceWindow := time.Duration(0)
		shouldPace := frame.Keyframe || relayNow || congState != "normal" || len(payloads) >= 24 || (wanDirect && len(payloads) >= 10)
		if shouldPace && len(payloads) >= batchSize*2 {
			// Cap to at most 4 sleep batches per frame so macOS/iOS timer
			// overshoots cannot turn a 4ms window into a 20ms+ stall.
			effectiveBatch := max(batchSize, (len(payloads)+3)/4)
			batchSize = effectiveBatch
			batches := (len(payloads) + batchSize - 1) / batchSize
			if batches > 1 {
				targetWindow := time.Duration(baseWindowMs) * time.Millisecond
				if frame.Keyframe {
					targetWindow = time.Duration(baseWindowMs+2) * time.Millisecond
				}
				if congState == "normal" && !relayNow && targetWindow > 6*time.Millisecond {
					targetWindow = 6 * time.Millisecond
				}
				maxPaceWindow = targetWindow
				paceInterval = targetWindow / time.Duration(batches-1)
				if paceInterval > 1500*time.Microsecond {
					paceInterval = 1500 * time.Microsecond
				}
			}
		}

		shrank := false
		paceStart := time.Now()
		for i, pl := range payloads {
			if paceInterval > 0 && i > 0 && i%batchSize == 0 {
				if elapsed := time.Since(paceStart); elapsed < maxPaceWindow {
					sleepFor := paceInterval
					if rem := maxPaceWindow - elapsed; sleepFor > rem {
						sleepFor = rem
					}
					if sleepFor >= 250*time.Microsecond {
						time.Sleep(sleepFor)
					}
				}
			}
			hdr := &rtp.Header{
				Version:        2,
				PayloadType:    s.pt,
				SequenceNumber: baseSeq + uint16(i),
				Timestamp:      ts,
				SSRC:           s.ssrc,
				Marker:         i == len(payloads)-1,
			}
			if _, err := s.rtpWriter.Write(hdr, pl, interceptor.Attributes{}); err != nil {
				if errors.Is(err, errRemoteHostPMTUShrank) && attempt == 0 {
					shrank = true
					break
				}
				if errors.Is(err, errRemoteHostPMTUShrank) {
					return nil
				}
				return err
			}
		}
		s.mu.Lock()
		s.sentInWindow += len(payloads)
		s.lastPacerUs = time.Since(paceStart).Microseconds()
		s.mu.Unlock()
		if !shrank {
			return nil
		}
	}
	return nil
}

// SendAudio transmits one encoded audio frame over the zero-HOL QUIC audio
// datagram channel (kongproto.IrohDgramKindAudio = 5) when it fits the active datagram MTU.
func (s *RemoteHostRTPSender) SendAudio(frame kongproto.RemoteHostFrame) error {
	if s == nil || s.hub == nil || len(frame.Data) == 0 {
		return errors.New("audio datagram unavailable")
	}
	sr := uint32(frame.Width)
	if sr == 0 {
		sr = 48_000
	}
	ch := uint16(frame.Height)
	if ch == 0 {
		ch = 2
	}
	pkt := encodeRemoteHostAudioDatagram(frame.PTSMicros, sr, ch, frame.Data)
	s.mu.Lock()
	maxP := s.maxPayload
	s.mu.Unlock()
	if maxP > 0 && len(pkt) > maxP {
		return errors.New("audio datagram exceeds MTU")
	}
	return s.hub.Send(s.sessionTag, kongproto.IrohDgramKindAudio, pkt)
}

func (s *RemoteHostRTPSender) TargetBitrate() int {
	if s == nil || s.estimator == nil {
		return 0
	}
	return s.estimator.GetTargetBitrate()
}

func (s *RemoteHostRTPSender) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.closed)
		if s.unregister != nil {
			s.unregister()
		}
		if s.chain != nil {
			s.chain.UnbindLocalStream(s.streamInfo)
			_ = s.chain.Close()
		}
	})
}

// RemoteHostRTPReceiver receives RTP datagrams from an Iroh QUIC connection,
// drives Pion NACK generation & TWCC feedback back to the sender, and
// reassembles complete VideoToolbox-ready frames for RemoteHostStream.ReadFrame.
type RemoteHostRTPReceiver struct {
	hub        DatagramHub
	sessionTag uint32
	ssrc       uint32
	localSSRC  uint32
	pt         uint8
	codec      kongproto.RemoteHostCodec

	chain      interceptor.Interceptor
	streamInfo *interceptor.StreamInfo
	rtpReader  interceptor.RTPReader
	rtcpWriter interceptor.RTCPWriter
	reasm      *remoteHostRTPReassembler
	fecMu      sync.Mutex
	fecDec     *remoteHostFECDecoder

	inDgrams    chan RemoteHostBufferedDatagram
	inRTP       chan []byte
	frames      chan kongproto.RemoteHostFrame
	onAudio     func(data []byte, ptsMicros int64)
	audioJitter *remoteHostAudioJitterBuffer
	unregister  func()
	closed      chan struct{}
	once        sync.Once

	mu           sync.Mutex
	width        int
	height       int
	lastPLISent  time.Time
	firstPktAt   map[uint32]time.Time
	latestTiming kongproto.RemoteHostPipelineTiming
}

type RemoteHostRTPReceiverConfig struct {
	SessionID     string
	Codec         kongproto.RemoteHostCodec
	Hub           DatagramHub
	SessionTag    uint32
	SSRC          uint32
	PayloadType   uint8
	Width         int
	Height        int
	PreBuffered   []RemoteHostBufferedDatagram
	DeferRegister bool
	OnAudio       func(data []byte, ptsMicros int64)
}

func NewRemoteHostRTPReceiver(cfg RemoteHostRTPReceiverConfig) (*RemoteHostRTPReceiver, error) {
	if cfg.Hub == nil {
		return nil, errors.New("remotehost rtp receiver: datagram hub is required")
	}
	pt := cfg.PayloadType
	if pt == 0 {
		pt = remoteHostPayloadTypeForCodec(cfg.Codec)
	}
	info := remoteHostRTPStreamInfo(cfg.SessionID, cfg.Codec, cfg.SSRC, pt)

	nackGenFactory, err := nack.NewGeneratorInterceptor(
		nack.GeneratorSize(2048),
		nack.GeneratorInterval(10*time.Millisecond),
		nack.GeneratorMaxNacksPerPacket(3),
	)
	if err != nil {
		return nil, err
	}
	twccSenderFactory, err := twcc.NewSenderInterceptor(
		twcc.SendInterval(50 * time.Millisecond),
	)
	if err != nil {
		return nil, err
	}

	reg := &interceptor.Registry{}
	reg.Add(nackGenFactory)
	reg.Add(twccSenderFactory)

	chain, err := reg.Build("remotehost-receiver-" + cfg.SessionID)
	if err != nil {
		return nil, err
	}

	r := &RemoteHostRTPReceiver{
		hub:         cfg.Hub,
		sessionTag:  cfg.SessionTag,
		ssrc:        cfg.SSRC,
		localSSRC:   RandomUint32NonZero(),
		pt:          pt,
		codec:       cfg.Codec,
		chain:       chain,
		streamInfo:  info,
		reasm:       NewRemoteHostRTPReassembler(cfg.Codec),
		fecDec:      NewRemoteHostFECDecoder(),
		inDgrams:    make(chan RemoteHostBufferedDatagram, 2048),
		inRTP:       make(chan []byte, 2048),
		frames:      make(chan kongproto.RemoteHostFrame, 6),
		onAudio:     cfg.OnAudio,
		audioJitter: NewRemoteHostAudioJitterBuffer(),
		closed:      make(chan struct{}),
		width:       cfg.Width,
		height:      cfg.Height,
		firstPktAt:  make(map[uint32]time.Time),
	}

	baseRTCPWriter := interceptor.RTCPWriterFunc(func(pkts []rtcp.Packet, _ interceptor.Attributes) (int, error) {
		raw, mErr := rtcp.Marshal(pkts)
		if mErr != nil {
			return 0, mErr
		}
		if sErr := r.hub.Send(r.sessionTag, kongproto.IrohDgramKindRTCP, raw); sErr != nil {
			return 0, sErr
		}
		return len(raw), nil
	})
	r.rtcpWriter = chain.BindRTCPWriter(baseRTCPWriter)

	baseRTPReader := interceptor.RTPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		select {
		case <-r.closed:
			return 0, a, errors.New("remotehost rtp receiver closed")
		case raw := <-r.inRTP:
			n := copy(b, raw)
			return n, a, nil
		}
	})
	r.rtpReader = chain.BindRemoteStream(info, baseRTPReader)

	// Drain any pre-buffered startup datagrams before subscribing live traffic so
	// Frame 1 packets + FEC always enter in arrival order without blocking the hub reader.
	for _, dg := range cfg.PreBuffered {
		r.IngestDatagram(dg.Kind, dg.Payload)
	}
	if !cfg.DeferRegister {
		r.RegisterHub()
	}

	go r.ingestLoop()
	go r.readLoop()
	return r, nil
}

// RegisterHub subscribes this receiver to live datagrams on its SessionTag.
// Callers using DeferRegister invoke it after atomically draining pre-buffered
// datagrams and publishing the receiver pointer so no startup packets drop.
func (r *RemoteHostRTPReceiver) RegisterHub() {
	if r == nil || r.hub == nil {
		return
	}
	select {
	case <-r.closed:
		return
	default:
	}
	unreg := r.hub.Register(r.sessionTag, func(kind byte, payload []byte) {
		r.IngestDatagram(kind, payload)
	})
	r.mu.Lock()
	select {
	case <-r.closed:
		r.mu.Unlock()
		if unreg != nil {
			unreg()
		}
		return
	default:
	}
	prev := r.unregister
	r.unregister = unreg
	r.mu.Unlock()
	if prev != nil {
		prev()
	}
}

// IngestDatagram queues one raw RTP, XOR-FEC, or audio datagram for sequential
// off-hub processing so irohDatagramHub.readLoop never stalls on FEC recovery.
func (r *RemoteHostRTPReceiver) IngestDatagram(kind byte, payload []byte) {
	if r == nil || len(payload) == 0 {
		return
	}
	if kind != kongproto.IrohDgramKindRTP && kind != kongproto.IrohDgramKindFEC && kind != kongproto.IrohDgramKindAudio {
		return
	}
	cp := append([]byte(nil), payload...)
	select {
	case <-r.closed:
	case r.inDgrams <- RemoteHostBufferedDatagram{Kind: kind, Payload: cp}:
	default:
	}
}

func (r *RemoteHostRTPReceiver) ingestLoop() {
	for {
		select {
		case <-r.closed:
			return
		case dg := <-r.inDgrams:
			r.processDatagram(dg.Kind, dg.Payload)
		}
	}
}

func (r *RemoteHostRTPReceiver) processDatagram(kind byte, payload []byte) {
	if len(payload) == 0 {
		return
	}
	switch kind {
	case kongproto.IrohDgramKindRTP:
		select {
		case r.inRTP <- payload:
		default:
		}
		if len(payload) >= 12 {
			seq := binary.BigEndian.Uint16(payload[2:4])
			r.fecMu.Lock()
			recovered := r.fecDec.RecordRTP(seq, payload)
			r.fecMu.Unlock()
			for _, rec := range recovered {
				select {
				case r.inRTP <- rec:
				default:
				}
			}
		}
	case kongproto.IrohDgramKindFEC:
		r.fecMu.Lock()
		recovered := r.fecDec.PushFEC(payload)
		r.fecMu.Unlock()
		for _, rec := range recovered {
			select {
			case r.inRTP <- rec:
			default:
			}
		}
	case kongproto.IrohDgramKindAudio:
		pts, _, _, audioData, ok := decodeRemoteHostAudioDatagram(payload)
		if !ok || len(audioData) == 0 {
			return
		}
		if r.audioJitter != nil {
			if accept, _ := r.audioJitter.Accept(pts); !accept {
				return
			}
		}
		if r.onAudio != nil {
			r.onAudio(audioData, pts)
		}
	}
}

func (r *RemoteHostRTPReceiver) LatestTiming() kongproto.RemoteHostPipelineTiming {
	if r == nil {
		return kongproto.RemoteHostPipelineTiming{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latestTiming
}

func (r *RemoteHostRTPReceiver) UpdateDimensions(codec kongproto.RemoteHostCodec, width, height int) {
	r.mu.Lock()
	if codec.IsVideo() {
		r.codec = codec
	}
	if width > 0 {
		r.width = width
	}
	if height > 0 {
		r.height = height
	}
	r.mu.Unlock()
}

// SetRTT propagates measured link RTT to the frame reassembler so NACK wait
// budgets automatically scale on high-latency links without premature PLI storms.
func (r *RemoteHostRTPReceiver) SetRTT(rtt time.Duration) {
	if r == nil || rtt <= 0 {
		return
	}
	r.mu.Lock()
	r.reasm.SetRTT(rtt)
	r.mu.Unlock()
}

func (r *RemoteHostRTPReceiver) readLoop() {
	buf := make([]byte, 2048)
	var pkt rtp.Packet
	dropWaitIDR := false
	for {
		n, _, err := r.rtpReader.Read(buf, interceptor.Attributes{})
		if err != nil {
			return
		}
		pkt = rtp.Packet{}
		if err := pkt.Unmarshal(buf[:n]); err != nil {
			continue
		}
		if pkt.SSRC != r.ssrc {
			continue
		}
		r.mu.Lock()
		now := time.Now()
		if _, seen := r.firstPktAt[pkt.Timestamp]; !seen {
			if len(r.firstPktAt) > 64 {
				clear(r.firstPktAt)
			}
			r.firstPktAt[pkt.Timestamp] = now
		}
		codec, w, h := r.codec, r.width, r.height
		r.reasm.SetCodec(codec)
		completed, needPLI := r.reasm.Push(&pkt)
		var asmUs int64
		if len(completed) > 0 {
			if startAt, ok := r.firstPktAt[pkt.Timestamp]; ok {
				asmUs = now.Sub(startAt).Microseconds()
				delete(r.firstPktAt, pkt.Timestamp)
			}
			r.latestTiming.AssemblyDelayUs = asmUs
		}
		r.mu.Unlock()
		if needPLI {
			_ = r.SendPLI()
		}
		for _, frame := range completed {
			frame.Width = w
			frame.Height = h
			frame.Timing.AssemblyDelayUs = asmUs
			if dropWaitIDR && !frame.Keyframe {
				continue
			}
			if frame.Keyframe {
				if dropWaitIDR {
					dropWaitIDR = false
					// Flush superseded frames so the fresh IDR jumps to the front.
					for {
						select {
						case <-r.frames:
						default:
							goto sendFrame
						}
					}
				}
			}
		sendFrame:
			select {
			case r.frames <- frame:
			default:
				if frame.Keyframe {
					// Drain stale backlog so the new keyframe is delivered immediately.
					for {
						select {
						case <-r.frames:
						default:
							goto retryKF
						}
					}
				retryKF:
					select {
					case r.frames <- frame:
					default:
					}
				} else {
					// Do not drop a single mid-GOP P-frame and corrupt reference
					// frames; wait cleanly for the next IDR keyframe instead.
					dropWaitIDR = true
					_ = r.SendPLI()
				}
			}
		}
	}
}

// SendPLI sends a throttled RTCP Picture Loss Indication to ask the sender for
// a fresh IDR keyframe without resetting the media connection or blanking UI.
func (r *RemoteHostRTPReceiver) SendPLI() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	now := time.Now()
	if now.Sub(r.lastPLISent) < 250*time.Millisecond {
		r.mu.Unlock()
		return nil
	}
	r.lastPLISent = now
	r.mu.Unlock()
	pli := &rtcp.PictureLossIndication{
		SenderSSRC: r.localSSRC,
		MediaSSRC:  r.ssrc,
	}
	_, err := r.rtcpWriter.Write([]rtcp.Packet{pli}, interceptor.Attributes{})
	return err
}

func (r *RemoteHostRTPReceiver) Frames() <-chan kongproto.RemoteHostFrame {
	return r.frames
}

func (r *RemoteHostRTPReceiver) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		close(r.closed)
		r.mu.Lock()
		unreg := r.unregister
		r.unregister = nil
		r.mu.Unlock()
		if unreg != nil {
			unreg()
		}
		if r.chain != nil {
			r.chain.UnbindRemoteStream(r.streamInfo)
			_ = r.chain.Close()
		}
	})
}
