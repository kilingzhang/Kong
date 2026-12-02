package remotertp

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/interceptor/pkg/nack"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"kong/internal/kongproto"
	"sync"
	"time"
)

const (
	remoteHostTWCCExtID       = 1
	remoteHostTWCCURI         = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"
	RemoteHostPayloadTypeH264 = uint8(96)
	remoteHostPayloadTypeHEVC = uint8(98)

	remoteHostBitrateInitialBps      = 12_000_000
	remoteHostBitrateMinBps          = 1_500_000
	RemoteHostBitrateMaxBps          = 60_000_000
	remoteHostRelayBitrateInitialBps = 2_500_000
	RemoteHostRelayBitrateMinBps     = 600_000
	remoteHostRelayBitrateMaxBps     = 12_000_000
)

// SessionTag returns the datagram multiplexing tag assigned to this sender.
func (s *RemoteHostRTPSender) SessionTag() uint32 {
	if s == nil {
		return 0
	}
	return s.sessionTag
}

// SSRC returns the RTP synchronization source identifier for this sender.
func (s *RemoteHostRTPSender) SSRC() uint32 {
	if s == nil {
		return 0
	}
	return s.ssrc
}

// PayloadType returns the RTP payload type assigned to this sender.
func (s *RemoteHostRTPSender) PayloadType() uint8 {
	if s == nil {
		return 0
	}
	return s.pt
}

func remoteHostPayloadTypeForCodec(codec kongproto.RemoteHostCodec) uint8 {
	if codec == kongproto.RemoteHostCodecHEVC {
		return remoteHostPayloadTypeHEVC
	}
	return RemoteHostPayloadTypeH264
}

func remoteHostMimeTypeForCodec(codec kongproto.RemoteHostCodec) string {
	if codec == kongproto.RemoteHostCodecHEVC {
		return "video/H265"
	}
	return "video/H264"
}

func RandomUint32NonZero() uint32 {
	var b [4]byte
	for {
		_, _ = rand.Read(b[:])
		if v := binary.BigEndian.Uint32(b[:]); v != 0 {
			return v
		}
	}
}

func remoteHostRTPStreamInfo(sessionID string, codec kongproto.RemoteHostCodec, ssrc uint32, pt uint8) *interceptor.StreamInfo {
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
type RemoteHostRTPSender struct {
	hub        DatagramHub
	sessionTag uint32
	ssrc       uint32
	pt         uint8
	mtu        uint16
	codec      kongproto.RemoteHostCodec

	payloader  *remoteHostRTPPayloader
	chain      interceptor.Interceptor
	streamInfo *interceptor.StreamInfo
	rtpWriter  interceptor.RTPWriter
	rtcpReader interceptor.RTCPReader
	estimator  cc.BandwidthEstimator

	onPLI     func()
	onBitrate func(bps int)
	onAdapt   func(dec StreamProtectionDecision)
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
	lastPathRTTMs  int64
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
	lastCaptureUs  int64
	lastEncodeUs   int64
	lastPacerUs    int64
}

type RemoteHostRTPSenderConfig struct {
	SessionID      string
	Codec          kongproto.RemoteHostCodec
	Hub            DatagramHub
	SessionTag     uint32
	SSRC           uint32
	MaxPayload     int
	InitialBitrate int
	IsRelay        bool
	OnPLI          func()
	OnBitrate      func(bps int)
	OnAdapt        func(dec StreamProtectionDecision)
	OnInput        func(payload []byte)
}

var errRemoteHostPMTUShrank = errors.New("remotehost rtp sender: path MTU shrank")

func computeRemoteHostRTPMTU(maxPayload int) (uint16, int) {
	// Reserve 24 bytes for RTP fixed header + TWCC one-byte header extension
	// plus remoteHostFECHeaderSize (6 bytes) so XOR/Cauchy parity packets over
	// full-MTU RTP packets ALWAYS fit inside QUIC MaxDatagramSize without silent
	// drops. Scale dynamically with QUIC DPLPMTUD up to remoteHostRTPMaxMTU so
	// clean 1454-1500B direct/LAN paths emit fewer packets per frame while
	// restricted 1200B/relay paths stay safely bounded.
	mtu := maxPayload - (24 + RemoteHostFECHeaderSize)
	if mtu > remoteHostRTPMaxMTU {
		mtu = remoteHostRTPMaxMTU
	}
	if mtu < 256 {
		mtu = 256
	}
	return uint16(mtu), maxPayload
}

func NewRemoteHostRTPSender(cfg RemoteHostRTPSenderConfig) (*RemoteHostRTPSender, error) {
	if cfg.Hub == nil {
		return nil, errors.New("remotehost rtp sender: datagram hub is required")
	}
	if cfg.SessionTag == 0 {
		cfg.SessionTag = RandomUint32NonZero()
	}
	if cfg.SSRC == 0 {
		cfg.SSRC = RandomUint32NonZero()
	}
	maxPayload := cfg.MaxPayload
	if maxPayload <= 0 {
		maxPayload = cfg.Hub.MaxPayloadSize()
	}
	if maxPayload < RemoteHostRTPMinDatagramMTU {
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
	var senderRef *RemoteHostRTPSender
	ccFactory, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(
			gcc.SendSideBWEInitialBitrate(initBps),
			gcc.SendSideBWEMinBitrate(RemoteHostRelayBitrateMinBps),
			gcc.SendSideBWEMaxBitrate(RemoteHostBitrateMaxBps),
			gcc.SendSideBWEPacer(gcc.NewNoOpPacer()),
		)
	})
	if err != nil {
		return nil, err
	}
	ccFactory.OnNewPeerConnection(func(_ string, estimator cc.BandwidthEstimator) {
		bwe = estimator
		if cfg.OnBitrate != nil || cfg.OnAdapt != nil {
			estimator.OnTargetBitrateChange(func(bps int) {
				if senderRef != nil {
					senderRef.applyGCCBitrate(bps)
					return
				}
				if cfg.IsRelay && bps > remoteHostRelayBitrateMaxBps {
					bps = remoteHostRelayBitrateMaxBps
				}
				if cfg.OnAdapt != nil {
					scale, fps := remoteHostAdaptiveLadder(bps)
					cfg.OnAdapt(StreamProtectionDecision{
						VideoBitrateBps: bps,
						CongestionState: "normal",
						TargetScale:     scale,
						TargetMaxFPS:    fps,
					})
				}
				if cfg.OnBitrate != nil {
					cfg.OnBitrate(bps)
				}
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

	var initRTTMs int64
	if piRTT, _, ok := hubDatagramPathInfo(cfg.Hub); ok && piRTT > 0 {
		initRTTMs = piRTT
	}
	s := &RemoteHostRTPSender{
		hub:           cfg.Hub,
		sessionTag:    cfg.SessionTag,
		ssrc:          cfg.SSRC,
		pt:            pt,
		mtu:           uint16(mtu),
		codec:         cfg.Codec,
		payloader:     NewRemoteHostRTPPayloader(cfg.Codec),
		chain:         chain,
		streamInfo:    info,
		estimator:     bwe,
		onPLI:         cfg.OnPLI,
		onBitrate:     cfg.OnBitrate,
		onAdapt:       cfg.OnAdapt,
		onInput:       cfg.OnInput,
		inRTCP:        make(chan []byte, 64),
		closed:        make(chan struct{}),
		isRelay:       cfg.IsRelay,
		lastPathRTTMs: initRTTMs,
		lastPathCheck: time.Now(),
		maxPayload:    maxPayload,
		budget:        NewRemoteHostProtectionBudgetController(initBps, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps),
	}
	senderRef = s
	s.attachHubTransport(chain, info)
	go s.rtcpLoop()
	return s, nil
}

func (s *RemoteHostRTPSender) attachHubTransport(chain interceptor.Interceptor, info *interceptor.StreamInfo) {
	baseRTPWriter := interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		pkt := rtp.Packet{Header: *header, Payload: payload}
		raw, mErr := pkt.Marshal()
		if mErr != nil {
			return 0, mErr
		}
		if sErr := s.hub.Send(s.sessionTag, kongproto.IrohDgramKindRTP, raw); sErr != nil {
			// Handle dynamic QUIC PMTU shrinks (e.g. direct -> relay, Wi-Fi ->
			// cellular, VPN/WireGuard) gracefully without tearing down the
			// entire viewer session: adapt MTU immediately so SendFrame can
			// re-packetize cleanly within the new ceiling.
			liveMax := s.hub.MaxPayloadSize()
			if liveMax >= RemoteHostRTPMinDatagramMTU && len(raw) > liveMax {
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
		if kind == kongproto.IrohDgramKindInput {
			if s.onInput != nil {
				cp := append([]byte(nil), payload...)
				s.onInput(cp)
			}
			return
		}
		if kind != kongproto.IrohDgramKindRTCP {
			return
		}
		cp := append([]byte(nil), payload...)
		select {
		case s.inRTCP <- cp:
		default:
		}
	})
}

func (s *RemoteHostRTPSender) rtcpLoop() {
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

func (s *RemoteHostRTPSender) recordNACKLoss(nackPkt *rtcp.TransportLayerNack) {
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
	if sent >= 8 {
		s.sentInWindow = 0
		s.nackInWindow = 0
	}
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
	if piRTT, _, ok := hubDatagramPathInfo(s.hub); ok && piRTT > 0 {
		rttMs = float64(piRTT)
	}
	totalBps := 0
	if s.estimator != nil {
		totalBps = s.estimator.GetTargetBitrate()
	}
	dec := budget.Observe(totalBps, lossRatio, rttMs, relayNow, time.Now())
	if s.onAdapt != nil {
		outDec := dec
		if relayNow && outDec.VideoBitrateBps > remoteHostRelayBitrateMaxBps {
			outDec.VideoBitrateBps = remoteHostRelayBitrateMaxBps
		}
		s.onAdapt(outDec)
	}
	if s.onBitrate != nil && dec.VideoBitrateBps > 0 {
		outBps := dec.VideoBitrateBps
		if relayNow && outBps > remoteHostRelayBitrateMaxBps {
			outBps = remoteHostRelayBitrateMaxBps
		}
		s.onBitrate(outBps)
	}
}

func (s *RemoteHostRTPSender) applyGCCBitrate(totalBps int) {
	if s == nil || (s.onBitrate == nil && s.onAdapt == nil) {
		return
	}
	s.mu.Lock()
	relayNow := s.isRelay
	budget := s.budget
	sent := s.sentInWindow
	nacks := s.nackInWindow
	if sent >= 8 {
		s.sentInWindow = 0
		s.nackInWindow = 0
	}
	s.mu.Unlock()

	outBps := totalBps
	var hasDec bool
	var outDec StreamProtectionDecision
	if budget != nil {
		lossRatio := 0.0
		if sent >= 8 {
			lossRatio = float64(nacks) / float64(sent)
			if lossRatio > 1 {
				lossRatio = 1
			}
		} else {
			lossRatio = budget.LastLossRatio()
		}
		rttMs := 0.0
		if s.hub != nil {
			if piRTT, _, ok := hubDatagramPathInfo(s.hub); ok && piRTT > 0 {
				rttMs = float64(piRTT)
			}
		}
		outDec = budget.Observe(totalBps, lossRatio, rttMs, relayNow, time.Now())
		hasDec = true
		if outDec.VideoBitrateBps > 0 {
			outBps = outDec.VideoBitrateBps
		}
	}
	if relayNow && outBps > remoteHostRelayBitrateMaxBps {
		outBps = remoteHostRelayBitrateMaxBps
	}
	if hasDec && s.onAdapt != nil {
		outDec.VideoBitrateBps = outBps
		s.onAdapt(outDec)
	}
	if s.onBitrate != nil {
		s.onBitrate(outBps)
	}
}

func (s *RemoteHostRTPSender) enableFECFor(d time.Duration) {
	s.mu.Lock()
	until := time.Now().Add(d)
	if until.After(s.fecActiveUntil) {
		s.fecActiveUntil = until
	}
	s.mu.Unlock()
}

func (s *RemoteHostRTPSender) pathState() (isRelay bool, rttMs int64) {
	s.mu.Lock()
	isRelay = s.isRelay
	rttMs = s.lastPathRTTMs
	s.mu.Unlock()
	return isRelay, rttMs
}

func directInitialBitrateForRTT(rttMs int64) int {
	if rttMs >= 60 {
		return 8_000_000
	}
	return remoteHostBitrateInitialBps
}

func (s *RemoteHostRTPSender) refreshPathState(now time.Time) {
	s.mu.Lock()
	due := now.Sub(s.lastPathCheck) >= 2*time.Second
	if due {
		s.lastPathCheck = now
	}
	s.mu.Unlock()
	if !due {
		return
	}
	if liveMax := s.hub.MaxPayloadSize(); liveMax >= RemoteHostRTPMinDatagramMTU {
		nextMTU, nextMax := computeRemoteHostRTPMTU(liveMax)
		s.mu.Lock()
		if nextMax != s.maxPayload || nextMTU != s.mtu {
			s.maxPayload = nextMax
			s.mtu = nextMTU
			s.fecGroup = s.fecGroup[:0]
		}
		s.mu.Unlock()
	}
	piRTT, piPathKind, ok := hubDatagramPathInfo(s.hub)
	if !ok {
		return
	}
	relayNow := piPathKind == "relay"
	s.mu.Lock()
	prev := s.isRelay
	s.isRelay = relayNow
	if piRTT > 0 {
		s.lastPathRTTMs = piRTT
	}
	sent := s.sentInWindow
	nacks := s.nackInWindow
	s.sentInWindow = 0
	s.nackInWindow = 0
	budget := s.budget
	upgradedToDirect := prev && !relayNow
	if upgradedToDirect {
		s.fecActiveUntil = time.Time{}
		s.fecGroup = s.fecGroup[:0]
	}
	s.mu.Unlock()
	if upgradedToDirect && budget != nil {
		dec := budget.ResetForPathUpgrade(directInitialBitrateForRTT(piRTT), float64(piRTT), now)
		s.emitAdaptDecision(dec, false)
		return
	}
	if budget != nil && sent > 0 {
		lossRatio := float64(nacks) / float64(sent)
		totalBps := 0
		if s.estimator != nil {
			totalBps = s.estimator.GetTargetBitrate()
		}
		dec := budget.Observe(totalBps, lossRatio, float64(piRTT), relayNow, now)
		s.emitAdaptDecision(dec, relayNow)
	} else if prev != relayNow && s.estimator != nil {
		if bps := s.estimator.GetTargetBitrate(); bps > 0 {
			scale, fps := remoteHostAdaptiveLadder(bps)
			s.emitAdaptDecision(StreamProtectionDecision{
				VideoBitrateBps: bps,
				CongestionState: "normal",
				TargetScale:     scale,
				TargetMaxFPS:    fps,
			}, relayNow)
		}
	}
}

func (s *RemoteHostRTPSender) emitAdaptDecision(dec StreamProtectionDecision, relayNow bool) {
	if dec.VideoBitrateBps <= 0 {
		return
	}
	bps := dec.VideoBitrateBps
	if relayNow && bps > remoteHostRelayBitrateMaxBps {
		bps = remoteHostRelayBitrateMaxBps
	}
	if s.onAdapt != nil {
		out := dec
		out.VideoBitrateBps = bps
		s.onAdapt(out)
	}
	if s.onBitrate != nil {
		s.onBitrate(bps)
	}
}

// TelemetrySnapshot combines the sender's latest frame pipeline timings with
// the active stream protection decision for optional telemetry piggybacking.
func (s *RemoteHostRTPSender) TelemetrySnapshot(dec StreamProtectionDecision) kongproto.RemoteHostStreamTelemetry {
	if s == nil {
		return kongproto.RemoteHostStreamTelemetry{}
	}
	s.mu.Lock()
	captureUs := s.lastCaptureUs
	encodeUs := s.lastEncodeUs
	pacerUs := s.lastPacerUs
	relayNow := s.isRelay
	budget := s.budget
	sent := s.sentInWindow
	nacks := s.nackInWindow
	s.mu.Unlock()

	if dec.VideoBitrateBps <= 0 && budget != nil {
		dec = budget.Last()
	}
	if dec.VideoBitrateBps <= 0 && s.estimator != nil {
		if estBps := s.estimator.GetTargetBitrate(); estBps > 0 {
			dec.VideoBitrateBps = estBps
			dec.TargetScale, dec.TargetMaxFPS = remoteHostAdaptiveLadder(estBps)
		}
	}
	if relayNow && dec.VideoBitrateBps > remoteHostRelayBitrateMaxBps {
		dec.VideoBitrateBps = remoteHostRelayBitrateMaxBps
	}

	var senderLossPct float64
	if budget != nil {
		senderLossPct = budget.LastLossRatio() * 100.0
	}
	if senderLossPct == 0 && sent > 0 && nacks > 0 {
		senderLossPct = float64(nacks) * 100.0 / float64(sent)
	}
	var fecOverheadPct float64
	if totalAlloc := dec.VideoBitrateBps + dec.FECBitrateBps; totalAlloc > 0 && dec.FECBitrateBps > 0 {
		fecOverheadPct = float64(dec.FECBitrateBps) * 100.0 / float64(totalAlloc)
	}
	state := dec.CongestionState
	if state == "" {
		state = "normal"
	}
	return kongproto.RemoteHostStreamTelemetry{
		CaptureDelayUs:   captureUs,
		EncodeDelayUs:    encodeUs,
		PacerDelayUs:     pacerUs,
		SenderLossPct:    senderLossPct,
		FECOverheadPct:   fecOverheadPct,
		TargetBitrateBps: int64(dec.VideoBitrateBps),
		TargetFPS:        dec.TargetMaxFPS,
		TargetScale:      dec.TargetScale,
		CongestionState:  state,
	}
}

func (s *RemoteHostRTPSender) maybeSendFEC(header *rtp.Header, raw []byte) {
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
		desiredRows := 0
		if s.budget != nil {
			desiredRows = s.budget.Last().FECParityRows
		}
		if desiredRows <= 0 {
			desiredRows = 1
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
			_ = s.hub.Send(s.sessionTag, kongproto.IrohDgramKindFEC, fecPayload)
		}
	}
}
