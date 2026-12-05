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
	remoteHostRelayBitrateInitialBps = 3_500_000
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

type remoteHostSenderFECState struct {
	highSeq          uint16
	hasHigh          bool
	baseSeq          uint16
	group            [][]byte
	keyframeStartSeq uint16
	keyframeEndSeq   uint16
	keyframeActive   bool
}

// RemoteHostRTPSender packetizes encoded video frames into RTP and transmits them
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

	mu              sync.Mutex
	seq             uint16
	lastTS          uint32
	hasLast         bool
	isRelay         bool
	lastPathRTTMs   int64
	lastPathCheck   time.Time
	maxPayload      int
	fecActiveUntil  time.Time
	fecState        remoteHostSenderFECState
	nackDedup       remoteHostNACKDeduper
	budget          *remoteHostProtectionBudgetController
	sendWindow      remoteHostSenderWindow
	highRTTSince    time.Time
	lastGuardDropAt time.Time
	lastRawGCCBps   int
	lastGuardedBps  int
	lastCaptureUs   int64
	lastEncodeUs    int64
	lastPacerUs     int64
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
	var initRTTMs int64
	if piRTT, _, ok := hubDatagramPathInfo(cfg.Hub); ok && piRTT > 0 {
		initRTTMs = piRTT
	}
	initBps := cfg.InitialBitrate
	if initBps <= 0 {
		initBps = RemoteHostInitialBitrateForPath(initRTTMs, cfg.IsRelay)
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
				s.fecState.group = s.fecState.group[:0]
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
	now := time.Now()
	s.mu.Lock()
	lost := s.nackDedup.CountNew(nackPkt, now, time.Duration(s.lastPathRTTMs)*time.Millisecond)
	if lost <= 0 {
		s.mu.Unlock()
		return
	}
	s.sendWindow.AddNACK(now, lost)
	sent, sentBytes, framesSent, nacks, elapsedSec := s.sendWindow.Snapshot(now)
	relayNow := s.isRelay
	budget := s.budget
	s.mu.Unlock()
	if budget == nil || (sent < 16 && !(sent >= 8 && nacks >= 4)) {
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
	prevDec := budget.Last()
	prevTotal := prevDec.VideoBitrateBps + prevDec.FECBitrateBps
	totalBps = s.guardWindowBitrate(alrGuardInput{
		totalBps:    totalBps,
		prevDec:     prevDec,
		budget:      budget,
		isRelay:     relayNow,
		sentPackets: sent,
		framesSent:  framesSent,
		nacks:       nacks,
		sentBytes:   sentBytes,
		elapsedSec:  elapsedSec,
		lossRatio:   lossRatio,
		rttMs:       rttMs,
	}, now)
	dec := budget.ObserveWithContext(BudgetObservation{
		TotalBps:   totalBps,
		LossRatio:  lossRatio,
		RTTMs:      rttMs,
		IsRelay:    relayNow,
		Now:        now,
		NACKs:      nacks,
		AppLimited: isRemoteHostAppLimited(sent, framesSent, sentBytes, elapsedSec, prevTotal),
	})
	s.emitAdaptDecision(dec, relayNow)
}

func (s *RemoteHostRTPSender) LastRTTMs() int64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	rtt := s.lastPathRTTMs
	s.mu.Unlock()
	return rtt
}

type alrGuardInput struct {
	totalBps       int
	prevDec        StreamProtectionDecision
	budget         *remoteHostProtectionBudgetController
	isRelay        bool
	sustainedQueue bool
	canStepDown    bool
	sentPackets    int
	framesSent     int
	nacks          int
	sentBytes      int64
	elapsedSec     float64
	lossRatio      float64
	rttMs          float64
}

func (s *RemoteHostRTPSender) updateQueueTiming(budget *remoteHostProtectionBudgetController, rttMs float64, now time.Time) (sustainedQueue, canStepDown bool) {
	if s == nil || budget == nil {
		return false, true
	}
	minRTT := budget.MinRTTMs()
	rttInflation := 0.0
	if minRTT > 0 && rttMs > minRTT {
		rttInflation = rttMs - minRTT
	}
	enterQueueRTT := max(25.0, minRTT*0.45)
	clearQueueRTT := max(20.0, minRTT*0.30)
	s.mu.Lock()
	if rttInflation >= enterQueueRTT {
		if s.highRTTSince.IsZero() {
			s.highRTTSince = now
		}
		sustainedQueue = now.Sub(s.highRTTSince) >= 3*time.Second
	} else if rttMs > 0 && rttInflation < clearQueueRTT {
		s.highRTTSince = time.Time{}
	}
	canStepDown = s.lastGuardDropAt.IsZero() || now.Sub(s.lastGuardDropAt) >= 2*time.Second
	s.mu.Unlock()
	return sustainedQueue, canStepDown
}

func (s *RemoteHostRTPSender) guardWindowBitrate(in alrGuardInput, now time.Time) int {
	sustainedQueue, canStepDown := s.updateQueueTiming(in.budget, in.rttMs, now)
	in.sustainedQueue = sustainedQueue
	in.canStepDown = canStepDown
	guarded := guardAppLimitedBitrate(in)
	prevTotal := in.prevDec.VideoBitrateBps + in.prevDec.FECBitrateBps
	s.mu.Lock()
	s.lastRawGCCBps = in.totalBps
	s.lastGuardedBps = guarded
	if prevTotal > 0 && guarded < prevTotal {
		s.lastGuardDropAt = now
	}
	s.mu.Unlock()
	return guarded
}

// guardAppLimitedBitrate prevents unpaced GCC ALR decay from collapsing a healthy
// or app-limited desktop stream under transient RTT glitches, flat-RTT random
// packet loss (which Cauchy FEC handles), or 1-frame bursts, and caps direct
// congestion backoffs to bounded 25% steps every 2s instead of compounding cliffs.
func guardAppLimitedBitrate(in alrGuardInput) int {
	prevTotal := in.prevDec.VideoBitrateBps + in.prevDec.FECBitrateBps
	if in.budget == nil || prevTotal <= 0 || in.totalBps <= 0 || in.totalBps >= prevTotal {
		return in.totalBps
	}
	minRTT := in.budget.MinRTTMs()
	rttInflation := 0.0
	if minRTT > 0 && in.rttMs > minRTT {
		rttInflation = in.rttMs - minRTT
	}
	corrRTTThresh := max(10.0, minRTT*0.18)
	severeRTTThresh := max(35.0, minRTT*0.50)
	flatRTTThresh := max(12.0, minRTT*0.20)
	stepDownFloor := max(in.totalBps, (prevTotal*3)/4)

	var actualSendBps float64
	if in.elapsedSec >= 0.4 {
		actualSendBps = float64(in.sentBytes) * 8.0 / in.elapsedSec
	}
	lowFPS := in.elapsedSec >= 0.4 && float64(in.framesSent)/in.elapsedSec < 15.0
	lowByteRate := in.elapsedSec >= 0.4 && actualSendBps < float64(prevTotal)*0.75

	severeCongestion := in.lossRatio >= 0.03 && rttInflation >= severeRTTThresh
	realLoss := (in.lossRatio >= 0.12 && in.nacks >= 6) ||
		(in.lossRatio >= 0.025 && in.nacks >= 3 && in.sentPackets >= 20 && rttInflation >= corrRTTThresh)
	if realLoss {
		if severeCongestion {
			return prevTotal
		}
		if !in.canStepDown {
			return prevTotal
		}
		return stepDownFloor
	}
	if in.sustainedQueue && in.sentPackets >= 40 && in.elapsedSec >= 0.4 && !lowFPS && actualSendBps >= 500_000 {
		if !in.canStepDown {
			return prevTotal
		}
		if !in.isRelay && in.lossRatio < 0.015 {
			return max(stepDownFloor, min(prevTotal, 1_500_000))
		}
		return stepDownFloor
	}
	if in.sentPackets == 0 || in.elapsedSec < 0.4 || lowFPS || lowByteRate {
		return prevTotal
	}
	if !in.isRelay {
		if rttInflation < flatRTTThresh {
			return prevTotal
		}
		if !in.canStepDown {
			return prevTotal
		}
		if floorBps := int(actualSendBps); floorBps > in.totalBps {
			return min(prevTotal, max(floorBps, stepDownFloor))
		}
		return stepDownFloor
	}
	return in.totalBps
}

func remoteHostWindowLossRatio(sent, nacks int, budget *remoteHostProtectionBudgetController) float64 {
	if sent >= 8 {
		lossRatio := float64(nacks) / float64(sent)
		if lossRatio > 1 {
			return 1
		}
		return lossRatio
	}
	if nacks > 0 && budget != nil {
		return budget.LastLossRatio()
	}
	return 0
}

func (s *RemoteHostRTPSender) applyGCCBitrate(totalBps int) {
	if s == nil || (s.onBitrate == nil && s.onAdapt == nil) {
		return
	}
	now := time.Now()
	s.mu.Lock()
	relayNow := s.isRelay
	budget := s.budget
	sent, sentBytes, framesSent, nacks, elapsedSec := s.sendWindow.Snapshot(now)
	s.mu.Unlock()

	outBps := totalBps
	var hasDec bool
	var outDec StreamProtectionDecision
	if budget != nil {
		lossRatio := remoteHostWindowLossRatio(sent, nacks, budget)
		rttMs := 0.0
		if s.hub != nil {
			if piRTT, _, ok := hubDatagramPathInfo(s.hub); ok && piRTT > 0 {
				rttMs = float64(piRTT)
			}
		}
		prevDec := budget.Last()
		prevTotal := prevDec.VideoBitrateBps + prevDec.FECBitrateBps
		totalBps = s.guardWindowBitrate(alrGuardInput{
			totalBps:    totalBps,
			prevDec:     prevDec,
			budget:      budget,
			isRelay:     relayNow,
			sentPackets: sent,
			framesSent:  framesSent,
			nacks:       nacks,
			sentBytes:   sentBytes,
			elapsedSec:  elapsedSec,
			lossRatio:   lossRatio,
			rttMs:       rttMs,
		}, now)
		outDec = budget.ObserveWithContext(BudgetObservation{
			TotalBps:   totalBps,
			LossRatio:  lossRatio,
			RTTMs:      rttMs,
			IsRelay:    relayNow,
			Now:        now,
			NACKs:      nacks,
			AppLimited: isRemoteHostAppLimited(sent, framesSent, sentBytes, elapsedSec, prevTotal),
		})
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

// directInitialBitrateForRTT tiers the starting bitrate by path RTT. A high-RTT
// link usually also has limited capacity, and an 8-12 Mbps first keyframe on
// such a path only queues behind itself before GCC can react.
func directInitialBitrateForRTT(rttMs int64) int {
	switch {
	case rttMs >= 120:
		return 1_000_000
	case rttMs >= 60:
		return 2_000_000
	case rttMs >= 30:
		return 6_000_000
	default:
		return remoteHostBitrateInitialBps
	}
}

// RemoteHostInitialBitrateForPath returns the bitrate a fresh stream should
// start at before any congestion feedback exists. Relay paths keep the
// conservative relay rate; direct paths scale down with RTT.
func RemoteHostInitialBitrateForPath(rttMs int64, isRelay bool) int {
	if isRelay {
		return remoteHostRelayBitrateInitialBps
	}
	return directInitialBitrateForRTT(rttMs)
}

// InitialDecision returns the stream protection decision the sender starts
// with, derived from the path RTT before any feedback has arrived.
func (s *RemoteHostRTPSender) InitialDecision() StreamProtectionDecision {
	if s == nil || s.budget == nil {
		return StreamProtectionDecision{}
	}
	return s.budget.Last()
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
			s.fecState.group = s.fecState.group[:0]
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
	sent, sentBytes, framesSent, nacks, elapsedSec := s.sendWindow.Snapshot(now)
	budget := s.budget
	upgradedToDirect := prev && !relayNow
	if upgradedToDirect {
		s.fecActiveUntil = time.Time{}
		s.fecState.group = s.fecState.group[:0]
		s.sendWindow.Reset()
	}
	s.mu.Unlock()
	if upgradedToDirect && budget != nil {
		dec := budget.ResetForPathUpgrade(directInitialBitrateForRTT(piRTT), float64(piRTT), now)
		s.emitAdaptDecision(dec, false)
		return
	}
	if budget != nil && sent > 0 {
		lossRatio := remoteHostWindowLossRatio(sent, nacks, budget)
		totalBps := 0
		if s.estimator != nil {
			totalBps = s.estimator.GetTargetBitrate()
		}
		prevDec := budget.Last()
		prevTotal := prevDec.VideoBitrateBps + prevDec.FECBitrateBps
		totalBps = s.guardWindowBitrate(alrGuardInput{
			totalBps:    totalBps,
			prevDec:     prevDec,
			budget:      budget,
			isRelay:     relayNow,
			sentPackets: sent,
			framesSent:  framesSent,
			nacks:       nacks,
			sentBytes:   sentBytes,
			elapsedSec:  elapsedSec,
			lossRatio:   lossRatio,
			rttMs:       float64(piRTT),
		}, now)
		dec := budget.ObserveWithContext(BudgetObservation{
			TotalBps:   totalBps,
			LossRatio:  lossRatio,
			RTTMs:      float64(piRTT),
			IsRelay:    relayNow,
			Now:        now,
			NACKs:      nacks,
			AppLimited: isRemoteHostAppLimited(sent, framesSent, sentBytes, elapsedSec, prevTotal),
		})
		s.emitAdaptDecision(dec, relayNow)
	} else if prev != relayNow && budget != nil {
		dec := budget.Last()
		if !relayNow && dec.VideoBitrateBps < directInitialBitrateForRTT(piRTT) {
			dec = budget.ResetForPathUpgrade(directInitialBitrateForRTT(piRTT), float64(piRTT), now)
		}
		s.emitAdaptDecision(dec, relayNow)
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
	sent, _, _, nacks, _ := s.sendWindow.Snapshot(time.Now())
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

func seqInClosedRange(seq, start, end uint16) bool {
	return uint16(seq-start) <= uint16(end-start)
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
	if s.fecState.hasHigh && seqBefore(seq, s.fecState.highSeq) {
		s.mu.Unlock()
		return
	}
	s.fecState.highSeq = seq + 1
	s.fecState.hasHigh = true

	proactiveKF := false
	if s.fecState.keyframeActive {
		if seqInClosedRange(seq, s.fecState.keyframeStartSeq, s.fecState.keyframeEndSeq) {
			proactiveKF = true
			if seq == s.fecState.keyframeStartSeq {
				s.fecState.group = s.fecState.group[:0]
			}
		}
		if seq == s.fecState.keyframeEndSeq || seqBefore(s.fecState.keyframeEndSeq, seq) {
			s.fecState.keyframeActive = false
		}
	}

	now := time.Now()
	if s.budget != nil && s.budget.Last().FECSuppressed {
		s.fecState.group = s.fecState.group[:0]
		s.mu.Unlock()
		return
	}
	reactiveActive := s.isRelay || now.Before(s.fecActiveUntil)
	if !reactiveActive && !proactiveKF {
		s.fecState.group = s.fecState.group[:0]
		s.mu.Unlock()
		return
	}
	if len(s.fecState.group) > 0 && seq != s.fecState.baseSeq+uint16(len(s.fecState.group)) {
		// Forward sequence discontinuity: start a clean group instead of stalling.
		s.fecState.group = s.fecState.group[:0]
	}
	if len(s.fecState.group) == 0 {
		s.fecState.baseSeq = seq
	}
	s.fecState.group = append(s.fecState.group, append([]byte(nil), raw...))
	if len(s.fecState.group) >= remoteHostFECGroupSize || (header.Marker && len(s.fecState.group) >= 2) {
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
		if !reactiveActive && proactiveKF {
			desiredRows = 1
		}
		if len(s.fecState.group) < 3 && desiredRows > 1 {
			desiredRows = 1
		}
		for row := 0; row < desiredRows; row++ {
			if p := encodeRemoteHostCauchyFECPacket(s.fecState.baseSeq, byte(row), s.fecState.group); len(p) > 0 {
				fecPayloads = append(fecPayloads, p)
			}
		}
		s.fecState.group = s.fecState.group[:0]
	}
	maxP := s.maxPayload
	s.mu.Unlock()
	for _, fecPayload := range fecPayloads {
		if len(fecPayload) > 0 && (maxP <= 0 || len(fecPayload) <= maxP) {
			_ = s.hub.Send(s.sessionTag, kongproto.IrohDgramKindFEC, fecPayload)
		}
	}
}
