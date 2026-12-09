package appleshare

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	hpDefaultAudioPort    = 5900
	hpDefaultVideoPort    = 5901
	hpDefaultOfferTimeout = 5 * time.Second
	hpMaxEarlyPackets     = 2048
	hpMaxEarlyBytes       = 16 << 20
	hpNoVideoWatchdogMs   = 6000
)

type hpPhase uint8

const (
	hpPhaseIdle hpPhase = iota
	hpPhaseOffering
	hpPhaseActive
	hpPhaseFallback
	hpPhaseClosed
)

type hpController struct {
	sess *Session

	mu             sync.Mutex
	phase          hpPhase
	remoteIP       net.IP
	audioPort      int
	videoPort      int
	stripes        int
	preferH264     bool
	pendingReoffer bool
	lastOfferAt    time.Time
	lastResizeAt   time.Time
	offerTimer     *time.Timer
	media          *hpMediaSession
	status         HPStatus
}

func newHPController(sess *Session) *hpController {
	stripes := sess.opts.Stripes
	if stripes <= 0 {
		stripes = 4
	}
	if stripes > 4 {
		stripes = 4
	}
	return &hpController{
		sess:       sess,
		remoteIP:   resolveRemoteIP(sess),
		audioPort:  hpDefaultAudioPort,
		videoPort:  hpDefaultVideoPort,
		stripes:    stripes,
		preferH264: sess.opts.PreferH264,
	}
}

func resolveRemoteIP(sess *Session) net.IP {
	if sess != nil && sess.w != nil && sess.w.conn != nil {
		if ta, ok := sess.w.conn.RemoteAddr().(*net.TCPAddr); ok && len(ta.IP) > 0 {
			return ta.IP
		}
	}
	if sess != nil && sess.opts.Addr != "" {
		host, _, err := net.SplitHostPort(strings.TrimSpace(sess.opts.Addr))
		if err == nil {
			if ip := net.ParseIP(host); ip != nil {
				return ip
			}
			if ips, err := net.LookupIP(host); err == nil && len(ips) > 0 {
				return ips[0]
			}
		}
	}
	return net.IPv4(127, 0, 0, 1)
}

func (c *hpController) offerTimeout() time.Duration {
	if c.sess != nil && c.sess.opts.HPTimeout > 0 {
		return c.sess.opts.HPTimeout
	}
	return hpDefaultOfferTimeout
}

func (c *hpController) isActive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.phase == hpPhaseActive
}

func (c *hpController) isNegotiating() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.phase == hpPhaseOffering
}

func (c *hpController) currentStatus() HPStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *hpController) onServerOffersHP() {
	c.mu.Lock()
	shouldOffer := c.phase == hpPhaseIdle
	c.mu.Unlock()
	if shouldOffer {
		c.sendOffer("device info")
	}
}

func (c *hpController) markDisplayLayoutChanged() {
	c.mu.Lock()
	c.lastResizeAt = time.Now()
	shouldReoffer := c.phase == hpPhaseActive
	c.mu.Unlock()
	if shouldReoffer {
		c.reoffer("display layout")
	}
}

func (c *hpController) reoffer(reason string) {
	c.mu.Lock()
	if c.phase == hpPhaseClosed || c.phase == hpPhaseFallback {
		c.mu.Unlock()
		return
	}
	if c.phase == hpPhaseOffering && time.Since(c.lastOfferAt) < 3*time.Second {
		c.pendingReoffer = true
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	c.sendOffer(reason)
}

func (c *hpController) requestKeyframe() {
	c.mu.Lock()
	m := c.media
	c.mu.Unlock()
	if m != nil {
		m.requestKeyframe()
	}
}

func (c *hpController) sendOffer(reason string) {
	now := time.Now()
	c.mu.Lock()
	if c.phase == hpPhaseClosed || c.phase == hpPhaseFallback {
		c.mu.Unlock()
		return
	}
	stripes := c.stripes
	preferH264 := c.preferH264
	audioPort := c.audioPort
	videoPort := c.videoPort
	remoteIP := c.remoteIP
	prevMedia := c.media
	c.media = nil
	if c.offerTimer != nil {
		c.offerTimer.Stop()
		c.offerTimer = nil
	}
	c.mu.Unlock()

	if prevMedia != nil {
		prevMedia.close()
	}

	offerState, offerMsg, err := buildMediaStreamOffer(stripes, preferH264, now)
	if err != nil {
		c.giveUp(fmt.Sprintf("offer build: %v", err))
		return
	}
	path, err := c.sess.openMediaPath(remoteIP, audioPort, videoPort)
	if err != nil {
		c.giveUp(fmt.Sprintf("udp start: %v", err))
		return
	}
	media, err := newHPMediaSession(path, audioPort, videoPort, offerState, c)
	if err != nil {
		path.close()
		c.giveUp(fmt.Sprintf("media start: %v", err))
		return
	}
	media.start()

	timeout := c.offerTimeout()
	c.mu.Lock()
	if c.phase == hpPhaseClosed || c.phase == hpPhaseFallback {
		c.mu.Unlock()
		media.close()
		return
	}
	c.media = media
	c.phase = hpPhaseOffering
	c.lastOfferAt = now
	c.pendingReoffer = false
	c.status.Negotiating = true
	c.offerTimer = time.AfterFunc(timeout, func() {
		c.handleOfferTimeout(media)
	})
	statusCopy := c.status
	c.mu.Unlock()

	c.sess.deliverHPStatus(statusCopy)
	if err := c.sess.w.writeMessage(offerMsg); err != nil {
		c.giveUp(fmt.Sprintf("offer write: %v", err))
		return
	}
	c.sess.opts.log(fmt.Sprintf("appleshare hp: offer sent (%s, stripes=%d)", reason, stripes))
}

func (c *hpController) handleOfferTimeout(expected *hpMediaSession) {
	c.mu.Lock()
	if c.media != expected || c.phase != hpPhaseOffering {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()
	c.giveUp("media negotiation timeout")
}

func (c *hpController) handleMediaMessage(body []byte) {
	msg, err := parseMediaStreamMessage(body)
	if err != nil {
		c.sess.opts.log(fmt.Sprintf("appleshare hp: ignore unreadable 0x3f2 (%v)", err))
		return
	}
	switch msg.kind {
	case hpServerMsgPorts:
		c.mu.Lock()
		if msg.audioPort > 0 {
			c.audioPort = msg.audioPort
		}
		if msg.videoPort > 0 {
			c.videoPort = msg.videoPort
		}
		m := c.media
		phase := c.phase
		aPort, vPort := c.audioPort, c.videoPort
		c.mu.Unlock()
		if m != nil {
			m.setPorts(aPort, vPort)
		}
		c.sess.opts.log(fmt.Sprintf("appleshare hp: server media ports audio=%d video=%d", aPort, vPort))
		if phase == hpPhaseIdle {
			c.sendOffer("media ports")
		}
	case hpServerMsgAnswer:
		c.mu.Lock()
		if c.phase == hpPhaseClosed || c.phase == hpPhaseFallback {
			c.mu.Unlock()
			return
		}
		if c.offerTimer != nil {
			c.offerTimer.Stop()
			c.offerTimer = nil
		}
		if c.pendingReoffer {
			c.pendingReoffer = false
			superseded := c.lastResizeAt.After(c.lastOfferAt)
			if superseded {
				c.mu.Unlock()
				c.sendOffer("queued resize")
				return
			}
		}
		m := c.media
		c.phase = hpPhaseActive
		codec := HPCodecHEVC
		if c.preferH264 {
			codec = HPCodecH264
		}
		c.status = HPStatus{
			Active:      true,
			Negotiating: false,
			Codec:       codec,
			Width:       msg.width,
			Height:      msg.height,
			Stripes:     msg.stripes,
		}
		statusCopy := c.status
		c.mu.Unlock()

		if m != nil {
			m.applyAnswer(msg, codec)
		}
		c.sess.deliverHPStatus(statusCopy)
		c.sess.opts.log(fmt.Sprintf("appleshare hp: active codec=%s %dx%d stripes=%d", codec, msg.width, msg.height, msg.stripes))
	}
}

func (c *hpController) giveUp(reason string) {
	c.mu.Lock()
	if c.phase == hpPhaseClosed || c.phase == hpPhaseFallback {
		c.mu.Unlock()
		return
	}
	if c.offerTimer != nil {
		c.offerTimer.Stop()
		c.offerTimer = nil
	}
	m := c.media
	c.media = nil
	c.phase = hpPhaseFallback
	c.status = HPStatus{
		Active:         false,
		Negotiating:    false,
		FallbackReason: reason,
	}
	statusCopy := c.status
	c.mu.Unlock()

	if m != nil {
		m.close()
	}
	c.sess.deliverHPStatus(statusCopy)
	c.sess.opts.log(fmt.Sprintf("appleshare hp: unavailable (%s)", reason))
	c.sess.setErr(fmt.Errorf("%w: %s", ErrNoHighPerformance, reason))
	_ = c.sess.w.close() // ends Run with that error
}

func (c *hpController) close() {
	c.mu.Lock()
	if c.phase == hpPhaseClosed {
		c.mu.Unlock()
		return
	}
	c.phase = hpPhaseClosed
	if c.offerTimer != nil {
		c.offerTimer.Stop()
		c.offerTimer = nil
	}
	m := c.media
	c.media = nil
	c.mu.Unlock()
	if m != nil {
		m.close()
	}
}

type earlyRTPPacket struct {
	pkt      rtpPacket
	recvMs   int64
	byteSize int64
}

// mediaPath carries the two High-Performance flows: straight over UDP, or
// through Kong on the Mac (relayMedia).
type mediaPath interface {
	// read blocks for the next datagram of one flow.
	read(video bool, buf []byte) (int, error)
	// write sends a datagram of one flow to that port on the Mac.
	write(video bool, port int, b []byte)
	close()
}

func (s *Session) openMediaPath(remoteIP net.IP, audioPort, videoPort int) (mediaPath, error) {
	if s.relay != nil {
		return s.relay.openMedia(), nil
	}
	return newUDPMedia(remoteIP, audioPort, videoPort)
}

// udpMedia exchanges the flows with the Mac directly. macOS sends them to
// ports 5900 and 5901 of the address the session comes from.
type udpMedia struct {
	remoteIP     net.IP
	audio, video *net.UDPConn
}

func newUDPMedia(remoteIP net.IP, audioPort, videoPort int) (*udpMedia, error) {
	audio, err := listenPreferredUDP(audioPort == hpDefaultAudioPort, hpDefaultAudioPort)
	if err != nil {
		return nil, err
	}
	video, err := listenPreferredUDP(videoPort == hpDefaultVideoPort, hpDefaultVideoPort)
	if err != nil {
		_ = audio.Close()
		return nil, err
	}
	return &udpMedia{remoteIP: remoteIP, audio: audio, video: video}, nil
}

func (u *udpMedia) conn(video bool) *net.UDPConn {
	if video {
		return u.video
	}
	return u.audio
}

func (u *udpMedia) read(video bool, buf []byte) (int, error) {
	n, _, err := u.conn(video).ReadFromUDP(buf)
	return n, err
}

func (u *udpMedia) write(video bool, port int, b []byte) {
	_, _ = u.conn(video).WriteToUDP(b, &net.UDPAddr{IP: u.remoteIP, Port: port})
}

func (u *udpMedia) close() {
	_ = u.audio.Close()
	_ = u.video.Close()
}

type hpMediaSession struct {
	ctrl     *hpController
	offer    hpOfferState
	path     mediaPath
	inAudio  *srtpContext
	outAudio *srtpContext
	inVideo  *srtpContext
	outVideo *srtpContext
	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	mu               sync.Mutex
	audioPort        atomic.Int32
	videoPort        atomic.Int32
	hasAnswer        bool
	answer           hpServerMessage
	codec            HPCodec
	assembler        *hpVideoAssembler
	early            []earlyRTPPacket
	earlyBytes       int64
	pendingFrames    []HPStripeFrame
	needKeyCallback  bool
	lastVideoRecvMs  int64
	firstVideoWaitMs int64
	lastKeyReqAt     time.Time
	firSeq           uint8
	videoPkts        uint64
	audioPkts        uint64
	picsDone         uint64
	highestVideoSeq  *uint64
	highestAudioSeq  *uint64
	videoSRNTPMid    uint32
	videoSRAtMs      int64
	audioSRNTPMid    uint32
	audioSRAtMs      int64
}

func newHPMediaSession(path mediaPath, audioPort, videoPort int, offer hpOfferState, ctrl *hpController) (*hpMediaSession, error) {
	outAudio, err := newSRTPContext(offer.audioKeys[:46])
	if err != nil {
		return nil, err
	}
	inAudio, err := newSRTPContext(offer.audioKeys[46:92])
	if err != nil {
		return nil, err
	}
	outVideo, err := newSRTPContext(offer.videoKeys[:46])
	if err != nil {
		return nil, err
	}
	inVideo, err := newSRTPContext(offer.videoKeys[46:92])
	if err != nil {
		return nil, err
	}

	ms := &hpMediaSession{
		ctrl:             ctrl,
		offer:            offer,
		path:             path,
		inAudio:          inAudio,
		outAudio:         outAudio,
		inVideo:          inVideo,
		outVideo:         outVideo,
		stopCh:           make(chan struct{}),
		firstVideoWaitMs: time.Now().UnixMilli(),
	}
	ms.audioPort.Store(int32(audioPort))
	ms.videoPort.Store(int32(videoPort))
	return ms, nil
}

func listenPreferredUDP(preferDefault bool, port int) (*net.UDPConn, error) {
	if preferDefault {
		if c, err := net.ListenUDP("udp", &net.UDPAddr{Port: port}); err == nil {
			return c, nil
		}
	}
	return net.ListenUDP("udp", &net.UDPAddr{Port: 0})
}

func (m *hpMediaSession) start() {
	m.sendInitialPunch()
	m.wg.Add(3)
	go m.readLoop(true)
	go m.readLoop(false)
	go m.rtcpTickerLoop()
}

func (m *hpMediaSession) close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
		m.path.close()
		m.wg.Wait()
	})
}

func (m *hpMediaSession) setPorts(audioPort, videoPort int) {
	if audioPort > 0 {
		m.audioPort.Store(int32(audioPort))
	}
	if videoPort > 0 {
		m.videoPort.Store(int32(videoPort))
	}
	m.sendInitialPunch()
}

func (m *hpMediaSession) sendInitialPunch() {
	m.sendVideoSRTCP(buildStatusAPP(m.offer.clientVideoSSRC, 0, 0, 0))
	m.sendAudioSRTCP(buildEmptyRRSDES(m.offer.clientAudioSSRC))
}

func (m *hpMediaSession) applyAnswer(ans hpServerMessage, codec HPCodec) {
	nowMs := time.Now().UnixMilli()
	m.mu.Lock()
	m.answer = ans
	m.codec = codec
	m.hasAnswer = true
	m.firstVideoWaitMs = nowMs
	m.assembler = newHPVideoAssembler(
		ans.serverVideoSSRC,
		ans.stripes,
		ans.width,
		ans.height,
		codec,
		func(frame HPStripeFrame) {
			m.picsDone++
			m.pendingFrames = append(m.pendingFrames, frame)
		},
		func() {
			m.needKeyCallback = true
		},
	)
	early := m.early
	m.early = nil
	m.earlyBytes = 0
	for _, ep := range early {
		if m.assembler != nil {
			m.assembler.push(ep.pkt, ep.recvMs)
		}
	}
	frames, needKey := m.takePendingLocked()
	m.mu.Unlock()
	m.flushEmitted(frames, needKey)
}

func (m *hpMediaSession) takePendingLocked() ([]HPStripeFrame, bool) {
	frames := m.pendingFrames
	m.pendingFrames = nil
	needKey := m.needKeyCallback
	m.needKeyCallback = false
	return frames, needKey
}

func (m *hpMediaSession) flushEmitted(frames []HPStripeFrame, needKey bool) {
	for _, frame := range frames {
		m.sendVideoSRTCP(buildLTRAppAck(m.offer.clientVideoSSRC, frame.DON))
		if m.ctrl != nil && m.ctrl.sess != nil {
			m.ctrl.sess.deliverVideoStripe(frame)
		}
	}
	if needKey {
		m.requestKeyframe()
	}
}

func (m *hpMediaSession) readLoop(video bool) {
	defer m.wg.Done()
	buf := make([]byte, 65536)
	for {
		n, err := m.path.read(video, buf)
		if err != nil {
			select {
			case <-m.stopCh:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n < 8 {
			continue
		}
		pkt := make([]byte, n)
		copy(pkt, buf[:n])
		if video {
			m.handleIncomingVideoDatagram(pkt)
		} else {
			m.handleIncomingAudioDatagram(pkt)
		}
	}
}

func isRTCPPayloadType(b byte) bool {
	return b >= 192 && b <= 223
}

func (m *hpMediaSession) handleIncomingVideoDatagram(pkt []byte) {
	nowMs := time.Now().UnixMilli()
	if isRTCPPayloadType(pkt[1]) {
		plain, err := m.inVideo.unprotectRTCP(pkt)
		if err != nil {
			return
		}
		if ntpMid, ok := parseServerReportNTP(plain); ok {
			m.mu.Lock()
			m.videoSRNTPMid = ntpMid
			m.videoSRAtMs = nowMs
			m.mu.Unlock()
		}
		return
	}
	rtpPkt, extIdx, err := m.inVideo.unprotectRTP(pkt)
	if err != nil {
		return
	}
	m.mu.Lock()
	m.videoPkts++
	m.lastVideoRecvMs = nowMs
	v := extIdx
	if m.highestVideoSeq == nil || v > *m.highestVideoSeq {
		m.highestVideoSeq = &v
	}
	var frames []HPStripeFrame
	var needKey bool
	if m.hasAnswer && m.assembler != nil {
		m.assembler.push(rtpPkt, nowMs)
		frames, needKey = m.takePendingLocked()
	} else if len(m.early) < hpMaxEarlyPackets && m.earlyBytes+int64(len(rtpPkt.payload)) <= hpMaxEarlyBytes {
		m.early = append(m.early, earlyRTPPacket{pkt: rtpPkt, recvMs: nowMs, byteSize: int64(len(rtpPkt.payload))})
		m.earlyBytes += int64(len(rtpPkt.payload))
	}
	m.mu.Unlock()
	m.flushEmitted(frames, needKey)
}

func (m *hpMediaSession) handleIncomingAudioDatagram(pkt []byte) {
	nowMs := time.Now().UnixMilli()
	if isRTCPPayloadType(pkt[1]) {
		plain, err := m.inAudio.unprotectRTCP(pkt)
		if err != nil {
			return
		}
		if ntpMid, ok := parseServerReportNTP(plain); ok {
			m.mu.Lock()
			m.audioSRNTPMid = ntpMid
			m.audioSRAtMs = nowMs
			m.mu.Unlock()
		}
		return
	}
	rtpPkt, extIdx, err := m.inAudio.unprotectRTP(pkt)
	if err != nil {
		return
	}
	m.mu.Lock()
	m.audioPkts++
	v := extIdx
	if m.highestAudioSeq == nil || v > *m.highestAudioSeq {
		m.highestAudioSeq = &v
	}
	m.mu.Unlock()

	if audioPkt, ok := depayloadHPAudio(rtpPkt); ok && m.ctrl != nil && m.ctrl.sess != nil {
		m.ctrl.sess.deliverAudioPacket(audioPkt)
	}
}

func (m *hpMediaSession) rtcpTickerLoop() {
	defer m.wg.Done()
	statusTick := time.NewTicker(50 * time.Millisecond)
	rrTick := time.NewTicker(1 * time.Second)
	defer statusTick.Stop()
	defer rrTick.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-statusTick.C:
			m.tickStatusAndStalls()
		case <-rrTick.C:
			m.sendPeriodicRRs()
		}
	}
}

func (m *hpMediaSession) tickStatusAndStalls() {
	nowMs := time.Now().UnixMilli()
	m.mu.Lock()
	var frames []HPStripeFrame
	var needKey bool
	if m.assembler != nil {
		m.assembler.tick(nowMs)
		frames, needKey = m.takePendingLocked()
	}
	pics := m.picsDone
	pkts := m.videoPkts
	sinceVideo := int64(65535)
	if m.lastVideoRecvMs > 0 {
		sinceVideo = clampI64(nowMs-m.lastVideoRecvMs, 0, 65535)
	}
	hasAnswer := m.hasAnswer
	noVideoTooLong := hasAnswer && m.lastVideoRecvMs == 0 && nowMs-m.firstVideoWaitMs > hpNoVideoWatchdogMs
	m.mu.Unlock()

	m.flushEmitted(frames, needKey)
	m.sendVideoSRTCP(buildStatusAPP(m.offer.clientVideoSSRC, pics, sinceVideo, pkts))
	if noVideoTooLong && m.ctrl != nil {
		// Fallback closes this session and waits for its loops, so it cannot
		// run on one of them.
		go m.ctrl.giveUp("no UDP video packets received")
	}
}

func (m *hpMediaSession) sendPeriodicRRs() {
	nowMs := time.Now().UnixMilli()
	m.mu.Lock()
	hasAnswer := m.hasAnswer
	ans := m.answer
	var vSeq, aSeq *uint64
	if m.highestVideoSeq != nil {
		v := *m.highestVideoSeq
		vSeq = &v
	}
	if m.highestAudioSeq != nil {
		a := *m.highestAudioSeq
		aSeq = &a
	}
	vNTP, vAt := m.videoSRNTPMid, m.videoSRAtMs
	aNTP, aAt := m.audioSRNTPMid, m.audioSRAtMs
	m.mu.Unlock()

	if !hasAnswer {
		return
	}
	if aSeq != nil {
		dlsr := computeDLSR(nowMs, aAt, aNTP)
		m.sendAudioSRTCP(buildRTCPReceiverReport(m.offer.clientAudioSSRC, ans.serverAudioSSRC, uint32(*aSeq), aNTP, dlsr))
	} else {
		m.sendAudioSRTCP(buildEmptyRRSDES(m.offer.clientAudioSSRC))
	}
	if vSeq != nil {
		dlsr := computeDLSR(nowMs, vAt, vNTP)
		m.sendVideoSRTCP(buildRTCPReceiverReport(m.offer.clientVideoSSRC, ans.serverVideoSSRC, uint32(*vSeq), vNTP, dlsr))
	}
}

func (m *hpMediaSession) requestKeyframe() {
	m.mu.Lock()
	if !m.hasAnswer || time.Since(m.lastKeyReqAt) < 400*time.Millisecond {
		m.mu.Unlock()
		return
	}
	m.lastKeyReqAt = time.Now()
	stripes := max(1, m.answer.stripes)
	base := m.answer.serverVideoSSRC
	m.firSeq++
	seq := m.firSeq
	m.mu.Unlock()

	for i := 0; i < stripes; i++ {
		ssrc := base + uint32(i)
		m.sendVideoSRTCP(buildAVPFFIR(m.offer.clientVideoSSRC, ssrc, seq))
		m.sendVideoSRTCP(buildAVPFPLI(m.offer.clientVideoSSRC, ssrc))
	}
}

func (m *hpMediaSession) sendVideoSRTCP(plain []byte) {
	port := int(m.videoPort.Load())
	if port <= 0 {
		return
	}
	if enc, err := m.outVideo.protectRTCP(plain); err == nil {
		m.path.write(true, port, enc)
	}
}

func (m *hpMediaSession) sendAudioSRTCP(plain []byte) {
	port := int(m.audioPort.Load())
	if port <= 0 {
		return
	}
	if enc, err := m.outAudio.protectRTCP(plain); err == nil {
		m.path.write(false, port, enc)
	}
}

func buildLTRAppAck(clientSSRC uint32, don uint16) []byte {
	out := make([]byte, 16)
	binary.BigEndian.PutUint32(out[0:4], 0x80CC0003)
	binary.BigEndian.PutUint32(out[4:8], clientSSRC)
	binary.BigEndian.PutUint32(out[8:12], 5)
	binary.BigEndian.PutUint32(out[12:16], uint32(don))
	return out
}

func buildStatusAPP(clientSSRC uint32, pics uint64, msSinceVideo int64, pkts uint64) []byte {
	out := make([]byte, 32)
	binary.BigEndian.PutUint32(out[0:4], 0x80CC0007)
	binary.BigEndian.PutUint32(out[4:8], clientSSRC)
	binary.BigEndian.PutUint32(out[8:12], 0x5243524C)
	binary.BigEndian.PutUint32(out[12:16], 0x85000004)
	pic16 := uint16(min(pics, 65535))
	binary.BigEndian.PutUint16(out[16:18], pic16)
	binary.BigEndian.PutUint32(out[18:22], 0)
	binary.BigEndian.PutUint16(out[22:24], uint16(clampI64(msSinceVideo, 0, 65535)))
	binary.BigEndian.PutUint16(out[24:26], 0xFFFF)
	binary.BigEndian.PutUint32(out[26:30], uint32(pkts))
	binary.BigEndian.PutUint16(out[30:32], 60000)
	return out
}

func buildEmptyRRSDES(clientSSRC uint32) []byte {
	out := make([]byte, 20)
	binary.BigEndian.PutUint32(out[0:4], 0x80C90001)
	binary.BigEndian.PutUint32(out[4:8], clientSSRC)
	binary.BigEndian.PutUint32(out[8:12], 0x81CA0002)
	binary.BigEndian.PutUint32(out[12:16], clientSSRC)
	binary.BigEndian.PutUint32(out[16:20], 0x01000000)
	return out
}

func buildRTCPReceiverReport(clientSSRC, serverSSRC, extHighestSeq, lsr, dlsr uint32) []byte {
	out := make([]byte, 44)
	binary.BigEndian.PutUint32(out[0:4], 0x81C90007)
	binary.BigEndian.PutUint32(out[4:8], clientSSRC)
	binary.BigEndian.PutUint32(out[8:12], serverSSRC)
	binary.BigEndian.PutUint32(out[12:16], 0)
	binary.BigEndian.PutUint32(out[16:20], extHighestSeq)
	binary.BigEndian.PutUint32(out[20:24], 0)
	binary.BigEndian.PutUint32(out[24:28], lsr)
	binary.BigEndian.PutUint32(out[28:32], dlsr)
	binary.BigEndian.PutUint32(out[32:36], 0x81CA0002)
	binary.BigEndian.PutUint32(out[36:40], clientSSRC)
	binary.BigEndian.PutUint32(out[40:44], 0x01000000)
	return out
}

func buildAVPFFIR(clientSSRC, mediaSSRC uint32, seq uint8) []byte {
	out := make([]byte, 20)
	binary.BigEndian.PutUint32(out[0:4], 0x84CE0004)
	binary.BigEndian.PutUint32(out[4:8], clientSSRC)
	binary.BigEndian.PutUint32(out[8:12], 0)
	binary.BigEndian.PutUint32(out[12:16], mediaSSRC)
	out[16] = seq
	return out
}

func buildAVPFPLI(clientSSRC, mediaSSRC uint32) []byte {
	out := make([]byte, 12)
	binary.BigEndian.PutUint32(out[0:4], 0x81CE0002)
	binary.BigEndian.PutUint32(out[4:8], clientSSRC)
	binary.BigEndian.PutUint32(out[8:12], mediaSSRC)
	return out
}

func parseServerReportNTP(rtcp []byte) (uint32, bool) {
	if len(rtcp) < 16 || rtcp[1] != 200 {
		return 0, false
	}
	ntpMid := (uint32(binary.BigEndian.Uint16(rtcp[10:12])) << 16) | uint32(binary.BigEndian.Uint16(rtcp[12:14]))
	return ntpMid, true
}

func computeDLSR(nowMs, srAtMs int64, lsr uint32) uint32 {
	if lsr == 0 || srAtMs <= 0 || nowMs <= srAtMs {
		return 0
	}
	deltaMs := nowMs - srAtMs
	return uint32((uint64(deltaMs) * 65536) / 1000)
}

func clampI64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
