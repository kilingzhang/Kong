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
	hostCapTWCCExtID       = 1
	hostCapTWCCURI         = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01"
	hostCapPayloadTypeH264 = uint8(96)
	hostCapPayloadTypeHEVC = uint8(98)

	hostCapBitrateInitialBps = 3_500_000
	hostCapBitrateMinBps     = 400_000
	hostCapBitrateMaxBps     = 12_000_000
)

func hostCapPayloadTypeForCodec(codec HostCapCodec) uint8 {
	if codec == HostCapCodecHEVC {
		return hostCapPayloadTypeHEVC
	}
	return hostCapPayloadTypeH264
}

func hostCapMimeTypeForCodec(codec HostCapCodec) string {
	if codec == HostCapCodecHEVC {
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

func hostCapRTPStreamInfo(sessionID string, codec HostCapCodec, ssrc uint32, pt uint8) *interceptor.StreamInfo {
	return &interceptor.StreamInfo{
		ID:          sessionID,
		SSRC:        ssrc,
		PayloadType: pt,
		MimeType:    hostCapMimeTypeForCodec(codec),
		ClockRate:   hostCapRTPClockRate,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{
			{ID: hostCapTWCCExtID, URI: hostCapTWCCURI},
		},
		RTCPFeedback: []interceptor.RTCPFeedback{
			{Type: "nack"},
			{Type: "transport-cc"},
		},
	}
}

// hostCapRTPSender packetizes encoded video frames into RTP and transmits them
// over an Iroh QUIC datagram hub with Pion GCC (send-side bandwidth estimation),
// TWCC header extensions, and NACK selective packet retransmission.
type hostCapRTPSender struct {
	hub        *irohDatagramHub
	sessionTag uint32
	ssrc       uint32
	pt         uint8
	mtu        uint16
	codec      HostCapCodec

	payloader  *hostCapRTPPayloader
	chain      interceptor.Interceptor
	streamInfo *interceptor.StreamInfo
	rtpWriter  interceptor.RTPWriter
	rtcpReader interceptor.RTCPReader
	estimator  cc.BandwidthEstimator

	onPLI     func()
	onBitrate func(bps int)

	inRTCP     chan []byte
	unregister func()
	closed     chan struct{}
	once       sync.Once

	mu      sync.Mutex
	seq     uint16
	lastTS  uint32
	hasLast bool
}

type hostCapRTPSenderConfig struct {
	SessionID      string
	Codec          HostCapCodec
	Hub            *irohDatagramHub
	SessionTag     uint32
	SSRC           uint32
	MaxPayload     int
	InitialBitrate int
	OnPLI          func()
	OnBitrate      func(bps int)
}

func newHostCapRTPSender(cfg hostCapRTPSenderConfig) (*hostCapRTPSender, error) {
	if cfg.Hub == nil {
		return nil, errors.New("hostcap rtp sender: datagram hub is required")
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
	if maxPayload < hostCapRTPMinDatagramMTU {
		return nil, errors.New("hostcap rtp sender: datagram MTU too small")
	}
	// Reserve 24 bytes for RTP fixed header + TWCC one-byte header extension.
	mtu := maxPayload - 24
	if mtu > hostCapRTPDefaultMTU {
		mtu = hostCapRTPDefaultMTU
	}
	initBps := cfg.InitialBitrate
	if initBps <= 0 {
		initBps = hostCapBitrateInitialBps
	}

	pt := hostCapPayloadTypeForCodec(cfg.Codec)
	info := hostCapRTPStreamInfo(cfg.SessionID, cfg.Codec, cfg.SSRC, pt)

	var bwe cc.BandwidthEstimator
	ccFactory, err := cc.NewInterceptor(func() (cc.BandwidthEstimator, error) {
		return gcc.NewSendSideBWE(
			gcc.SendSideBWEInitialBitrate(initBps),
			gcc.SendSideBWEMinBitrate(hostCapBitrateMinBps),
			gcc.SendSideBWEMaxBitrate(hostCapBitrateMaxBps),
			gcc.SendSideBWEPacer(gcc.NewNoOpPacer()),
		)
	})
	if err != nil {
		return nil, err
	}
	ccFactory.OnNewPeerConnection(func(_ string, estimator cc.BandwidthEstimator) {
		bwe = estimator
		if cfg.OnBitrate != nil {
			estimator.OnTargetBitrateChange(cfg.OnBitrate)
		}
	})
	twccExtFactory, err := twcc.NewHeaderExtensionInterceptor()
	if err != nil {
		return nil, err
	}
	nackRespFactory, err := nack.NewResponderInterceptor(nack.ResponderSize(512))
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

	chain, err := reg.Build("hostcap-sender-" + cfg.SessionID)
	if err != nil {
		return nil, err
	}

	s := &hostCapRTPSender{
		hub:        cfg.Hub,
		sessionTag: cfg.SessionTag,
		ssrc:       cfg.SSRC,
		pt:         pt,
		mtu:        uint16(mtu),
		codec:      cfg.Codec,
		payloader:  newHostCapRTPPayloader(cfg.Codec),
		chain:      chain,
		streamInfo: info,
		estimator:  bwe,
		onPLI:      cfg.OnPLI,
		onBitrate:  cfg.OnBitrate,
		inRTCP:     make(chan []byte, 64),
		closed:     make(chan struct{}),
	}

	baseRTPWriter := interceptor.RTPWriterFunc(func(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
		pkt := rtp.Packet{Header: *header, Payload: payload}
		raw, mErr := pkt.Marshal()
		if mErr != nil {
			return 0, mErr
		}
		if sErr := s.hub.Send(s.sessionTag, irohDgramKindRTP, raw); sErr != nil {
			return 0, sErr
		}
		return len(raw), nil
	})
	s.rtpWriter = chain.BindLocalStream(info, baseRTPWriter)

	baseRTCPReader := interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		select {
		case <-s.closed:
			return 0, a, errors.New("hostcap rtp sender closed")
		case raw := <-s.inRTCP:
			n := copy(b, raw)
			return n, a, nil
		}
	})
	s.rtcpReader = chain.BindRTCPReader(baseRTCPReader)

	s.unregister = s.hub.Register(s.sessionTag, func(kind byte, payload []byte) {
		if kind != irohDgramKindRTCP || len(payload) == 0 {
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

func (s *hostCapRTPSender) rtcpLoop() {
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
				if s.onPLI != nil {
					s.onPLI()
				}
			}
		}
	}
}

func (s *hostCapRTPSender) SendFrame(frame HostCapFrame) error {
	select {
	case <-s.closed:
		return errors.New("hostcap rtp sender closed")
	default:
	}
	payloads := s.payloader.Packetize(s.mtu, frame.Data)
	if len(payloads) == 0 {
		return nil
	}

	s.mu.Lock()
	ts := uint32((frame.PTSMicros * 90) / 1000)
	if s.hasLast && ts == s.lastTS {
		// Ensure every frame has a distinct 90kHz RTP timestamp so the
		// receiver never merges two consecutive frames into one bucket.
		ts = s.lastTS + 1
	}
	s.lastTS = ts
	s.hasLast = true
	baseSeq := s.seq
	s.seq += uint16(len(payloads))
	s.mu.Unlock()

	for i, pl := range payloads {
		if len(payloads) > 24 && i > 0 && i%12 == 0 {
			// Micro-pace large keyframes so UDP/QUIC datagram queues never
			// overflow on a single-frame burst (~4 ms for a 120-packet IDR).
			time.Sleep(400 * time.Microsecond)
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
			return err
		}
	}
	return nil
}

func (s *hostCapRTPSender) TargetBitrate() int {
	if s == nil || s.estimator == nil {
		return 0
	}
	return s.estimator.GetTargetBitrate()
}

func (s *hostCapRTPSender) Close() {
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

// hostCapRTPReceiver receives RTP datagrams from an Iroh QUIC connection,
// drives Pion NACK generation & TWCC feedback back to the sender, and
// reassembles complete VideoToolbox-ready frames for HostCapStream.ReadFrame.
type hostCapRTPReceiver struct {
	hub        *irohDatagramHub
	sessionTag uint32
	ssrc       uint32
	localSSRC  uint32
	pt         uint8
	codec      HostCapCodec

	chain      interceptor.Interceptor
	streamInfo *interceptor.StreamInfo
	rtpReader  interceptor.RTPReader
	rtcpWriter interceptor.RTCPWriter
	reasm      *hostCapRTPReassembler

	inRTP      chan []byte
	frames     chan HostCapFrame
	unregister func()
	closed     chan struct{}
	once       sync.Once

	mu          sync.Mutex
	width       int
	height      int
	lastPLISent time.Time
}

type hostCapRTPReceiverConfig struct {
	SessionID  string
	Codec      HostCapCodec
	Hub        *irohDatagramHub
	SessionTag uint32
	SSRC       uint32
	PayloadType uint8
	Width      int
	Height     int
}

func newHostCapRTPReceiver(cfg hostCapRTPReceiverConfig) (*hostCapRTPReceiver, error) {
	if cfg.Hub == nil {
		return nil, errors.New("hostcap rtp receiver: datagram hub is required")
	}
	pt := cfg.PayloadType
	if pt == 0 {
		pt = hostCapPayloadTypeForCodec(cfg.Codec)
	}
	info := hostCapRTPStreamInfo(cfg.SessionID, cfg.Codec, cfg.SSRC, pt)

	nackGenFactory, err := nack.NewGeneratorInterceptor(
		nack.GeneratorSize(512),
		nack.GeneratorInterval(25*time.Millisecond),
		nack.GeneratorMaxNacksPerPacket(3),
	)
	if err != nil {
		return nil, err
	}
	twccSenderFactory, err := twcc.NewSenderInterceptor(
		twcc.SendInterval(100 * time.Millisecond),
	)
	if err != nil {
		return nil, err
	}

	reg := &interceptor.Registry{}
	reg.Add(nackGenFactory)
	reg.Add(twccSenderFactory)

	chain, err := reg.Build("hostcap-receiver-" + cfg.SessionID)
	if err != nil {
		return nil, err
	}

	r := &hostCapRTPReceiver{
		hub:        cfg.Hub,
		sessionTag: cfg.SessionTag,
		ssrc:       cfg.SSRC,
		localSSRC:  randomUint32NonZero(),
		pt:         pt,
		codec:      cfg.Codec,
		chain:      chain,
		streamInfo: info,
		reasm:      newHostCapRTPReassembler(cfg.Codec),
		inRTP:      make(chan []byte, 256),
		frames:     make(chan HostCapFrame, 8),
		closed:     make(chan struct{}),
		width:      cfg.Width,
		height:     cfg.Height,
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
			return 0, a, errors.New("hostcap rtp receiver closed")
		case raw := <-r.inRTP:
			n := copy(b, raw)
			return n, a, nil
		}
	})
	r.rtpReader = chain.BindRemoteStream(info, baseRTPReader)

	r.unregister = r.hub.Register(r.sessionTag, func(kind byte, payload []byte) {
		if kind != irohDgramKindRTP || len(payload) == 0 {
			return
		}
		cp := append([]byte(nil), payload...)
		select {
		case r.inRTP <- cp:
		default:
		}
	})

	go r.readLoop()
	return r, nil
}

func (r *hostCapRTPReceiver) UpdateDimensions(codec HostCapCodec, width, height int) {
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

func (r *hostCapRTPReceiver) readLoop() {
	buf := make([]byte, 2048)
	var pkt rtp.Packet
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
		codec, w, h := r.codec, r.width, r.height
		r.mu.Unlock()
		r.reasm.SetCodec(codec)
		completed, needPLI := r.reasm.Push(&pkt)
		if needPLI {
			_ = r.SendPLI()
		}
		for _, frame := range completed {
			frame.Width = w
			frame.Height = h
			select {
			case r.frames <- frame:
			default:
				// Drop oldest unread frame if viewer is momentarily behind.
				select {
				case <-r.frames:
				default:
				}
				select {
				case r.frames <- frame:
				default:
				}
			}
		}
	}
}

// SendPLI sends a throttled RTCP Picture Loss Indication to ask the sender for
// a fresh IDR keyframe without resetting the media connection or blanking UI.
func (r *hostCapRTPReceiver) SendPLI() error {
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

func (r *hostCapRTPReceiver) Frames() <-chan HostCapFrame {
	return r.frames
}

func (r *hostCapRTPReceiver) Close() {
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
