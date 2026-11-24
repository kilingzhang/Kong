package kongd

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

const (
	remoteHostTWCCExtID       = 1
	remoteHostTWCCURI         = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"
	remoteHostPayloadTypeH264 = uint8(96)
	remoteHostPayloadTypeHEVC = uint8(98)

	remoteHostBitrateInitialBps      = 12_000_000
	remoteHostBitrateMinBps          = 1_500_000
	remoteHostBitrateMaxBps          = 60_000_000
	remoteHostRelayBitrateInitialBps = 2_500_000
	remoteHostRelayBitrateMinBps     = 600_000
	remoteHostRelayBitrateMaxBps     = 12_000_000
)

func remoteHostPayloadTypeForCodec(codec RemoteHostCodec) uint8 {
	if codec == RemoteHostCodecHEVC {
		return remoteHostPayloadTypeHEVC
	}
	return remoteHostPayloadTypeH264
}

func remoteHostMimeTypeForCodec(codec RemoteHostCodec) string {
	if codec == RemoteHostCodecHEVC {
		return "video/H265"
	}
	return "video/H264"
}

func randomUint32NonZero() uint32 {
	var b [4]byte
	for {
		_, _ = rand.Read(b[:])
		if v := binary.BigEndian.Uint32(b[:]); v != 0 {
			return v
		}
	}
}

func remoteHostRTPStreamInfo(sessionID string, codec RemoteHostCodec, ssrc uint32, pt uint8) *interceptor.StreamInfo {
	return &interceptor.StreamInfo{
		ID:          sessionID,
		SSRC:        ssrc,
		PayloadType: pt,
		MimeType:    remoteHostMimeTypeForCodec(codec),
		ClockRate:   remoteHostRTPClockRate,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{
			{ID: remoteHostTWCCExtID, URI: remoteHostTWCCURI},
		},
		RTCPFeedback: []interceptor.RTCPFeedback{
			{Type: "nack"},
			{Type: "transport-cc"},
		},
	}
}

// remoteHostRTPSender packetizes encoded video frames into RTP and transmits them
// over an Iroh QUIC datagram hub with Pion GCC (send-side bandwidth estimation),
// TWCC header extensions, and NACK selective packet retransmission.
type remoteHostRTPSender struct {
	hub        *irohDatagramHub
	sessionTag uint32
	ssrc       uint32
	pt         uint8
	mtu        uint16
	codec      RemoteHostCodec

	payloader  *remoteHostRTPPayloader
	chain      interceptor.Interceptor
	streamInfo *interceptor.StreamInfo
	rtpWriter  interceptor.RTPWriter
	rtcpReader interceptor.RTCPReader
	estimator  cc.BandwidthEstimator

	onPLI     func()
	onBitrate func(bps int)
	onInput   func(payload []byte)

	inRTCP     chan []byte
	unregister func()
	closed     chan struct{}
	once       sync.Once

	mu             sync.Mutex
	seq            uint16
	lastTS         uint32
	hasLast        bool
	isRelay        bool
	lastPathCheck  time.Time
	maxPayload     int
	fecActiveUntil time.Time
	fecHighSeq     uint16
	fecHasHigh     bool
	fecBaseSeq     uint16
	fecGroup       [][]byte
	budget         *remoteHostProtectionBudgetController
	sentInWindow   int
	nackInWindow   int
	lastPacerUs    int64
}

type remoteHostRTPSenderConfig struct {
	SessionID      string
	Codec          RemoteHostCodec
	Hub            *irohDatagramHub
	SessionTag     uint32
	SSRC           uint32
	MaxPayload     int
	InitialBitrate int
	IsRelay        bool
	OnPLI          func()
	OnBitrate      func(bps int)
	OnInput        func(payload []byte)
}

var errRemoteHostPMTUShrank = errors.New("remotehost rtp sender: path MTU shrank")

func computeRemoteHostRTPMTU(maxPayload int) (uint16, int) {
	// Reserve 24 bytes for RTP fixed header + TWCC one-byte header extension
	// plus remoteHostFECHeaderSize (6 bytes) so XOR parity packets over full-MTU
	// RTP packets ALWAYS fit inside QUIC MaxDatagramSize without silent drops.
	mtu := maxPayload - (24 + remoteHostFECHeaderSize)
	if mtu > remoteHostRTPDefaultMTU {
		mtu = remoteHostRTPDefaultMTU
	}
	if mtu < 256 {
		mtu = 256
	}
	return uint16(mtu), maxPayload
}

func newRemoteHostRTPSender(cfg remoteHostRTPSenderConfig) (*remoteHostRTPSender, error) {
	if cfg.Hub == nil {
		return nil, errors.New("remotehost rtp sender: datagram hub is required")
	}
	if cfg.SessionTag == 0 {
		cfg.SessionTag = randomUint32NonZero()
	}
	if cfg.SSRC == 0 {
		cfg.SSRC = randomUint32NonZero()
	}
	maxPayload := cfg.MaxPayload
	if maxPayload <= 0 {
		maxPayload = cfg.Hub.MaxPayloadSize()
	}
	if maxPayload < remoteHostRTPMinDatagramMTU {
		return nil, errors.New("remotehost rtp sender: datagram MTU too small")
	}
	mtu, maxPayload := computeRemoteHostRTPMTU(maxPayload)
	initBps := cfg.InitialBitrate
	if cfg.IsRelay {
		if initBps <= 0 {
			initBps = remoteHostRelayBitrateInitialBps
		}
	} else if initBps <= 0 {
		initBps = remoteHostBitrateInitialBps
	}

	pt := remoteHostPayloadTypeForCodec(cfg.Codec)
	info := remoteHostRTPStreamInfo(cfg.SessionID, cfg.Codec, cfg.SSRC, pt)

	var bwe cc.BandwidthEstimator
	var senderRef *remoteHostRTPSender
	ccFactory, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(
			gcc.SendSideBWEInitialBitrate(initBps),
			gcc.SendSideBWEMinBitrate(remoteHostRelayBitrateMinBps),
			gcc.SendSideBWEMaxBitrate(remoteHostBitrateMaxBps),
			gcc.SendSideBWEPacer(gcc.NewNoOpPacer()),
		)
	})
	if err != nil {
		return nil, err
	}
	ccFactory.OnNewPeerConnection(func(_ string, estimator cc.BandwidthEstimator) {
		bwe = estimator
		if cfg.OnBitrate != nil {
			estimator.OnTargetBitrateChange(func(bps int) {
				if senderRef != nil && senderRef.isRelayActive() && bps > remoteHostRelayBitrateMaxBps {
					bps = remoteHostRelayBitrateMaxBps
				}
				cfg.OnBitrate(bps)
			})
		}
	})
	twccExtFactory, err := twcc.NewHeaderExtensionInterceptor()
	if err != nil {
		return nil, err
	}
	nackRespFactory, err := nack.NewResponderInterceptor(nack.ResponderSize(2048))
	if err != nil {
		return nil, err
	}

	// Register innermost -> outermost so outbound RTP runs:
	//   nackResponder -> twccHeaderExt -> cc/gcc -> datagram send
	// and inbound RTCP runs:
	//   datagram read -> cc/gcc (TWCC + TargetBitrateKey) -> nackResponder
	reg := &interceptor.Registry{}
	reg.Add(ccFactory)
	reg.Add(twccExtFactory)
	reg.Add(nackRespFactory)

	chain, err := reg.Build("remotehost-sender-" + cfg.SessionID)
	if err != nil {
		return nil, err
	}

	s := &remoteHostRTPSender{
		hub:           cfg.Hub,
		sessionTag:    cfg.SessionTag,
		ssrc:          cfg.SSRC,
		pt:            pt,
		mtu:           uint16(mtu),
		codec:         cfg.Codec,
		payloader:     newRemoteHostRTPPayloader(cfg.Codec),
		chain:         chain,
		streamInfo:    info,
		estimator:     bwe,
		onPLI:         cfg.OnPLI,
		onBitrate:     cfg.OnBitrate,
		onInput:       cfg.OnInput,
		inRTCP:        make(chan []byte, 64),
		closed:        make(chan struct{}),
		isRelay:       cfg.IsRelay,
		lastPathCheck: time.Now(),
		maxPayload:    maxPayload,
		budget:        newRemoteHostProtectionBudgetController(initBps, remoteHostRelayBitrateMinBps, remoteHostBitrateMaxBps),
	}
	senderRef = s

	baseRTPWriter := interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		pkt := rtp.Packet{Header: *header, Payload: payload}
		raw, mErr := pkt.Marshal()
		if mErr != nil {
			return 0, mErr
		}
		if sErr := s.hub.Send(s.sessionTag, irohDgramKindRTP, raw); sErr != nil {
			// Handle dynamic QUIC PMTU shrinks (e.g. direct -> relay, Wi-Fi ->
			// cellular, VPN/WireGuard) gracefully without tearing down the
			// entire viewer session: adapt MTU immediately so SendFrame can
			// re-packetize cleanly within the new ceiling.
			liveMax := s.hub.MaxPayloadSize()
			if liveMax >= remoteHostRTPMinDatagramMTU && len(raw) > liveMax {
				nextMTU, nextMax := computeRemoteHostRTPMTU(liveMax)
				s.mu.Lock()
				s.mtu = nextMTU
				s.maxPayload = nextMax
				s.fecGroup = s.fecGroup[:0]
				s.mu.Unlock()
				return 0, errRemoteHostPMTUShrank
			}
			return 0, sErr
		}
		s.maybeSendFEC(header, raw)
		return len(raw), nil
	})
	s.rtpWriter = chain.BindLocalStream(info, baseRTPWriter)

	baseRTCPReader := interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		select {
		case <-s.closed:
			return 0, a, errors.New("remotehost rtp sender closed")
		case raw := <-s.inRTCP:
			n := copy(b, raw)
			return n, a, nil
		}
	})
	s.rtcpReader = chain.BindRTCPReader(baseRTCPReader)

	s.unregister = s.hub.Register(s.sessionTag, func(kind byte, payload []byte) {
		if len(payload) == 0 {
			return
		}
		if kind == irohDgramKindInput {
			if s.onInput != nil {
				cp := append([]byte(nil), payload...)
				s.onInput(cp)
			}
			return
		}
		if kind != irohDgramKindRTCP {
			return
		}
		cp := append([]byte(nil), payload...)
		select {
		case s.inRTCP <- cp:
		default:
		}
	})

	go s.rtcpLoop()
	return s, nil
}

func (s *remoteHostRTPSender) rtcpLoop() {
	buf := make([]byte, 2048)
	for {
		n, attr, err := s.rtcpReader.Read(buf, interceptor.Attributes{})
		if err != nil {
			return
		}
		var pkts []rtcp.Packet
		if attr != nil {
			pkts, _ = attr.GetRTCPPackets(buf[:n])
		}
		if len(pkts) == 0 {
			pkts, _ = rtcp.Unmarshal(buf[:n])
		}
		for _, pkt := range pkts {
			switch pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				s.enableFECFor(10 * time.Second)
				if s.onPLI != nil {
					s.onPLI()
				}
			case *rtcp.TransportLayerNack:
				s.enableFECFor(10 * time.Second)
				s.recordNACKLoss(pkt.(*rtcp.TransportLayerNack))
			}
		}
	}
}

func (s *remoteHostRTPSender) recordNACKLoss(nackPkt *rtcp.TransportLayerNack) {
	if nackPkt == nil {
		return
	}
	lost := 0
	for _, pair := range nackPkt.Nacks {
		lost++
		for m := pair.LostPackets; m != 0; m &= m - 1 {
			lost++
		}
	}
	if lost <= 0 {
		return
	}
	s.mu.Lock()
	s.nackInWindow += lost
	sent := s.sentInWindow
	nacks := s.nackInWindow
	relayNow := s.isRelay
	budget := s.budget
	s.mu.Unlock()
	if budget == nil || sent < 8 {
		return
	}
	lossRatio := float64(nacks) / float64(sent)
	if lossRatio > 1 {
		lossRatio = 1
	}
	rttMs := 0.0
	if pi, ok := s.hub.PathInfo(); ok && pi.RTTMs > 0 {
		rttMs = float64(pi.RTTMs)
	}
	totalBps := 0
	if s.estimator != nil {
		totalBps = s.estimator.GetTargetBitrate()
	}
	dec := budget.Observe(totalBps, lossRatio, rttMs, relayNow, time.Now())
	if s.onBitrate != nil && dec.VideoBitrateBps > 0 {
		s.onBitrate(dec.VideoBitrateBps)
	}
}

func (s *remoteHostRTPSender) enableFECFor(d time.Duration) {
	s.mu.Lock()
	until := time.Now().Add(d)
	if until.After(s.fecActiveUntil) {
		s.fecActiveUntil = until
	}
	s.mu.Unlock()
}

func (s *remoteHostRTPSender) isRelayActive() bool {
	s.mu.Lock()
	v := s.isRelay
	s.mu.Unlock()
	return v
}

func (s *remoteHostRTPSender) refreshPathState(now time.Time) {
	s.mu.Lock()
	due := now.Sub(s.lastPathCheck) >= 2*time.Second
	if due {
		s.lastPathCheck = now
	}
	s.mu.Unlock()
	if !due {
		return
	}
	if liveMax := s.hub.MaxPayloadSize(); liveMax >= remoteHostRTPMinDatagramMTU {
		nextMTU, nextMax := computeRemoteHostRTPMTU(liveMax)
		s.mu.Lock()
		if nextMax != s.maxPayload || nextMTU != s.mtu {
			s.maxPayload = nextMax
			s.mtu = nextMTU
			s.fecGroup = s.fecGroup[:0]
		}
		s.mu.Unlock()
	}
	pi, ok := s.hub.PathInfo()
	if !ok {
		return
	}
	relayNow := pi.PathKind == "relay" || pi.RTTMs >= 100
	s.mu.Lock()
	prev := s.isRelay
	s.isRelay = relayNow
	sent := s.sentInWindow
	nacks := s.nackInWindow
	s.sentInWindow = 0
	s.nackInWindow = 0
	budget := s.budget
	if !relayNow && prev && time.Now().After(s.fecActiveUntil) {
		s.fecGroup = s.fecGroup[:0]
	}
	s.mu.Unlock()
	if budget != nil && sent > 0 {
		lossRatio := float64(nacks) / float64(sent)
		totalBps := 0
		if s.estimator != nil {
			totalBps = s.estimator.GetTargetBitrate()
		}
		dec := budget.Observe(totalBps, lossRatio, float64(pi.RTTMs), relayNow, now)
		if s.onBitrate != nil && dec.VideoBitrateBps > 0 {
			bps := dec.VideoBitrateBps
			if relayNow && bps > remoteHostRelayBitrateMaxBps {
				bps = remoteHostRelayBitrateMaxBps
			}
			s.onBitrate(bps)
		}
	} else if prev != relayNow && s.onBitrate != nil && s.estimator != nil {
		bps := s.estimator.GetTargetBitrate()
		if bps > 0 {
			if relayNow && bps > remoteHostRelayBitrateMaxBps {
				bps = remoteHostRelayBitrateMaxBps
			}
			s.onBitrate(bps)
		}
	}
}

func (s *remoteHostRTPSender) maybeSendFEC(header *rtp.Header, raw []byte) {
	if header == nil || len(raw) == 0 {
		return
	}
	var fecPayloads [][]byte
	s.mu.Lock()
	seq := header.SequenceNumber
	// Ignore NACK retransmissions (sequence older than the newest transmitted
	// packet) so an out-of-order retransmit can never seed or stall fecGroup.
	if s.fecHasHigh && seqBefore(seq, s.fecHighSeq) {
		s.mu.Unlock()
		return
	}
	s.fecHighSeq = seq + 1
	s.fecHasHigh = true

	now := time.Now()
	if s.budget != nil && s.budget.Last().FECSuppressed {
		s.fecGroup = s.fecGroup[:0]
		s.mu.Unlock()
		return
	}
	active := s.isRelay || now.Before(s.fecActiveUntil)
	if !active {
		s.fecGroup = s.fecGroup[:0]
		s.mu.Unlock()
		return
	}
	if len(s.fecGroup) > 0 && seq != s.fecBaseSeq+uint16(len(s.fecGroup)) {
		// Forward sequence discontinuity: start a clean group instead of stalling.
		s.fecGroup = s.fecGroup[:0]
	}
	if len(s.fecGroup) == 0 {
		s.fecBaseSeq = seq
	}
	s.fecGroup = append(s.fecGroup, append([]byte(nil), raw...))
	if len(s.fecGroup) >= remoteHostFECGroupSize || (header.Marker && len(s.fecGroup) >= 2) {
		desiredRows := 1
		if s.budget != nil {
			if decRows := s.budget.Last().FECParityRows; decRows > desiredRows {
				desiredRows = decRows
			}
		}
		if now.Before(s.fecActiveUntil) && desiredRows < 2 && len(s.fecGroup) >= 3 {
			desiredRows = 2
		}
		if desiredRows > 3 {
			desiredRows = 3
		}
		if len(s.fecGroup) < 3 && desiredRows > 1 {
			desiredRows = 1
		}
		for row := 0; row < desiredRows; row++ {
			if p := encodeRemoteHostCauchyFECPacket(s.fecBaseSeq, byte(row), s.fecGroup); len(p) > 0 {
				fecPayloads = append(fecPayloads, p)
			}
		}
		s.fecGroup = s.fecGroup[:0]
	}
	maxP := s.maxPayload
	s.mu.Unlock()
	for _, fecPayload := range fecPayloads {
		if len(fecPayload) > 0 && (maxP <= 0 || len(fecPayload) <= maxP) {
			_ = s.hub.Send(s.sessionTag, irohDgramKindFEC, fecPayload)
		}
	}
}

func (s *remoteHostRTPSender) SendFrame(frame RemoteHostFrame) error {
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
			if dec.BurstSize >= remoteHostBurstSizeMin {
				batchSize = dec.BurstSize
			}
			if dec.PacingWindowMs > 0 {
				baseWindowMs = dec.PacingWindowMs
			}
			if dec.CongestionState != "" {
				congState = dec.CongestionState
			}
		}
		relayNow := s.isRelayActive()
		paceInterval := time.Duration(0)
		maxPaceWindow := time.Duration(0)
		shouldPace := frame.Keyframe || relayNow || congState != "normal" || len(payloads) >= 24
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
// datagram channel (irohDgramKindAudio = 5) when it fits the active datagram MTU.
func (s *remoteHostRTPSender) SendAudio(frame RemoteHostFrame) error {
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
	return s.hub.Send(s.sessionTag, irohDgramKindAudio, pkt)
}

func (s *remoteHostRTPSender) TargetBitrate() int {
	if s == nil || s.estimator == nil {
		return 0
	}
	return s.estimator.GetTargetBitrate()
}

func (s *remoteHostRTPSender) Close() {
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

// remoteHostRTPReceiver receives RTP datagrams from an Iroh QUIC connection,
// drives Pion NACK generation & TWCC feedback back to the sender, and
// reassembles complete VideoToolbox-ready frames for RemoteHostStream.ReadFrame.
type remoteHostRTPReceiver struct {
	hub        *irohDatagramHub
	sessionTag uint32
	ssrc       uint32
	localSSRC  uint32
	pt         uint8
	codec      RemoteHostCodec

	chain      interceptor.Interceptor
	streamInfo *interceptor.StreamInfo
	rtpReader  interceptor.RTPReader
	rtcpWriter interceptor.RTCPWriter
	reasm      *remoteHostRTPReassembler
	fecMu      sync.Mutex
	fecDec     *remoteHostFECDecoder

	inRTP       chan []byte
	frames      chan RemoteHostFrame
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
	latestTiming RemoteHostPipelineTiming
}

type remoteHostRTPReceiverConfig struct {
	SessionID   string
	Codec       RemoteHostCodec
	Hub         *irohDatagramHub
	SessionTag  uint32
	SSRC        uint32
	PayloadType uint8
	Width       int
	Height      int
	OnAudio     func(data []byte, ptsMicros int64)
}

func newRemoteHostRTPReceiver(cfg remoteHostRTPReceiverConfig) (*remoteHostRTPReceiver, error) {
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

	r := &remoteHostRTPReceiver{
		hub:        cfg.Hub,
		sessionTag: cfg.SessionTag,
		ssrc:       cfg.SSRC,
		localSSRC:  randomUint32NonZero(),
		pt:         pt,
		codec:      cfg.Codec,
		chain:      chain,
		streamInfo: info,
		reasm:      newRemoteHostRTPReassembler(cfg.Codec),
		fecDec:      newRemoteHostFECDecoder(),
		inRTP:       make(chan []byte, 2048),
		frames:      make(chan RemoteHostFrame, 24),
		onAudio:     cfg.OnAudio,
		audioJitter: newRemoteHostAudioJitterBuffer(),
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
		if sErr := r.hub.Send(r.sessionTag, irohDgramKindRTCP, raw); sErr != nil {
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

	r.unregister = r.hub.Register(r.sessionTag, func(kind byte, payload []byte) {
		r.IngestDatagram(kind, payload)
	})

	go r.readLoop()
	return r, nil
}

// IngestDatagram feeds one raw RTP or XOR-FEC datagram into the receiver's
// FEC decoder and Pion RTP reader pipeline.
func (r *remoteHostRTPReceiver) IngestDatagram(kind byte, payload []byte) {
	if r == nil || len(payload) == 0 {
		return
	}
	switch kind {
	case irohDgramKindRTP:
		cp := append([]byte(nil), payload...)
		select {
		case r.inRTP <- cp:
		default:
		}
		if len(cp) >= 12 {
			seq := binary.BigEndian.Uint16(cp[2:4])
			r.fecMu.Lock()
			recovered := r.fecDec.RecordRTP(seq, cp)
			r.fecMu.Unlock()
			for _, rec := range recovered {
				select {
				case r.inRTP <- rec:
				default:
				}
			}
		}
	case irohDgramKindFEC:
		r.fecMu.Lock()
		recovered := r.fecDec.PushFEC(payload)
		r.fecMu.Unlock()
		for _, rec := range recovered {
			select {
			case r.inRTP <- rec:
			default:
			}
		}
	case irohDgramKindAudio:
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

func (r *remoteHostRTPReceiver) LatestTiming() RemoteHostPipelineTiming {
	if r == nil {
		return RemoteHostPipelineTiming{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.latestTiming
}

func (r *remoteHostRTPReceiver) UpdateDimensions(codec RemoteHostCodec, width, height int) {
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
func (r *remoteHostRTPReceiver) SetRTT(rtt time.Duration) {
	if r == nil || rtt <= 0 {
		return
	}
	r.mu.Lock()
	r.reasm.SetRTT(rtt)
	r.mu.Unlock()
}

func (r *remoteHostRTPReceiver) readLoop() {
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
func (r *remoteHostRTPReceiver) SendPLI() error {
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

func (r *remoteHostRTPReceiver) Frames() <-chan RemoteHostFrame {
	return r.frames
}

func (r *remoteHostRTPReceiver) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		close(r.closed)
		if r.unregister != nil {
			r.unregister()
		}
		if r.chain != nil {
			r.chain.UnbindRemoteStream(r.streamInfo)
			_ = r.chain.Close()
		}
	})
}
