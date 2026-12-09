package remotedesktop

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/transport/appleshare"
)

type rdAppleKeyEntry struct {
	keysym     uint32
	keycode    uint16
	useKeyCode bool
}

type rdAppleShareState struct {
	mode               kongproto.RemoteDesktopMode
	preferredMode      kongproto.RemoteDesktopMode
	addr               string // for a Mac with Kong, only when its Kong is down
	derivedAddr        string // what fillAddr set; a different addr was typed
	user               string
	password           string
	keychainKey        string
	authErr            string
	loadedFromKeychain bool
	saveInKeychain     bool
	virtualDisplay     bool
	connecting         bool
	highPerfDisabled   bool
	hpStatus           appleshare.HPStatus

	session     *appleshare.Session
	cancel      context.CancelFunc
	inputCh     chan []kongproto.RemoteHostInputEvent
	writerMu    sync.Mutex
	lastX       int
	lastY       int
	buttonMask  uint8
	pressedKeys map[string]rdAppleKeyEntry
	heldMods    map[string]bool
	resizeTimer *time.Timer
	lastSentW   int
	lastSentH   int
}

type appleShareConnectOpts struct {
	hostKey             string
	secretKey           string
	rec                 kongproto.HostRecord
	dialOpts            appleshare.Options
	preferredMode       kongproto.RemoteDesktopMode
	saveKeychain        bool
	fromKeychain        bool
	fallbackToKongOnErr bool
}

func (st *remoteDesktopState) ensureApple() *rdAppleShareState {
	if st.apple == nil {
		// Without a virtual display some Macs send only a black screen.
		st.apple = &rdAppleShareState{saveInKeychain: true, virtualDisplay: true}
	}
	return st.apple
}

func (st *remoteDesktopState) isAppleShare() bool {
	return st != nil && st.apple != nil && st.apple.mode == kongproto.RemoteDesktopModeAppleShare
}

func (st *remoteDesktopState) applePreferredMode() kongproto.RemoteDesktopMode {
	if st == nil || st.apple == nil {
		return kongproto.RemoteDesktopModeAuto
	}
	if st.apple.preferredMode != "" {
		return kongproto.NormalizeRemoteDesktopMode(st.apple.preferredMode)
	}
	if st.apple.mode == kongproto.RemoteDesktopModeAppleShare {
		return kongproto.RemoteDesktopModeAppleShare
	}
	if st.apple.mode == kongproto.RemoteDesktopModeKong {
		return kongproto.RemoteDesktopModeKong
	}
	return kongproto.RemoteDesktopModeAuto
}

func (st *remoteDesktopState) appleShareSupportsAudio() bool {
	return st != nil && st.apple != nil && st.apple.hpStatus.Active
}

func (st *remoteDesktopState) usesNativeVideoSurface() bool {
	return st != nil && (st.codec.IsVideo() || st.isAppleShare())
}

func (st *remoteDesktopState) hasActiveStreamOrApple() bool {
	return st != nil && (st.stream != nil || (st.isAppleShare() && st.apple.session != nil))
}

func (st *remoteDesktopState) teardownAppleShare() {
	if st == nil || st.apple == nil {
		return
	}
	as := st.apple
	if as.cancel != nil {
		as.cancel()
		as.cancel = nil
	}
	if as.resizeTimer != nil {
		as.resizeTimer.Stop()
		as.resizeTimer = nil
	}
	if as.inputCh != nil {
		close(as.inputCh)
		as.inputCh = nil
	}
	if as.session != nil {
		sess := as.session
		as.session = nil
		go func() { _ = sess.Close() }()
	}
	as.connecting = false
	as.buttonMask = 0
	as.hpStatus = appleshare.HPStatus{}
	as.pressedKeys = nil
	as.heldMods = nil
	as.lastSentW = 0
	as.lastSentH = 0
}

func appleShareHostPort(raw string, keepExplicitPort bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "p2p://") || strings.HasPrefix(lower, "relay://") {
		return ""
	}
	host := ""
	port := ""
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		host = strings.TrimSpace(u.Hostname())
		if keepExplicitPort || strings.EqualFold(u.Scheme, "vnc") || strings.EqualFold(u.Scheme, "rfb") {
			port = u.Port()
		}
	} else {
		if idx := strings.LastIndex(s, "@"); idx >= 0 {
			s = strings.TrimSpace(s[idx+1:])
		}
		if h, p, err := net.SplitHostPort(s); err == nil {
			host = strings.TrimSpace(h)
			if keepExplicitPort {
				port = strings.TrimSpace(p)
			}
		} else {
			host = strings.Trim(strings.TrimSpace(s), "[]")
		}
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return ""
	}
	if port == "" {
		port = "5900"
	}
	return net.JoinHostPort(host, port)
}

func deriveAppleShareIrohDirectAddr(directAddrs []string) string {
	var v6Fallback string
	for _, da := range directAddrs {
		addr := appleShareHostPort(da, false)
		if addr == "" {
			continue
		}
		h, _, err := net.SplitHostPort(addr)
		if err != nil {
			continue
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLinkLocalUnicast() {
			continue
		}
		if strings.Contains(h, ":") {
			if v6Fallback == "" {
				v6Fallback = addr
			}
			continue
		}
		return addr
	}
	return v6Fallback
}

func deriveAppleShareAddr(rec kongproto.HostRecord) string {
	if addr := appleShareHostPort(rec.AppleShareAddr, true); addr != "" {
		return addr
	}
	fixed := kongproto.NormalizeHostRoutePolicy(rec.RoutePolicy).FixedChannel()
	tryTailscale := func() string {
		if rec.Card != nil && rec.Card.Channels.Tailscale.Enabled {
			if dns := appleShareHostPort(rec.Card.Channels.Tailscale.DNSName, false); dns != "" {
				return dns
			}
			for _, ep := range rec.Card.Channels.Tailscale.Endpoints {
				if addr := appleShareHostPort(ep, false); addr != "" {
					return addr
				}
			}
		}
		for _, ep := range rec.Endpoints {
			if kongproto.TransportForEndpoint(ep) == kongproto.HostRouteChannelTailscale {
				if addr := appleShareHostPort(ep, false); addr != "" {
					return addr
				}
			}
		}
		return ""
	}
	tryLAN := func() string {
		if rec.Card != nil && rec.Card.Channels.LAN.Enabled {
			for _, ep := range rec.Card.Channels.LAN.Endpoints {
				if addr := appleShareHostPort(ep, false); addr != "" {
					return addr
				}
			}
		}
		for _, ep := range rec.Endpoints {
			if kongproto.TransportForEndpoint(ep) != kongproto.HostRouteChannelTailscale {
				if addr := appleShareHostPort(ep, false); addr != "" {
					return addr
				}
			}
		}
		return ""
	}
	switch fixed {
	case kongproto.HostRouteChannelLAN:
		if addr := tryLAN(); addr != "" {
			return addr
		}
		return deriveAppleShareIrohDirectAddr(rec.IrohDirectAddrs)
	case kongproto.HostRouteChannelTailscale:
		if addr := tryTailscale(); addr != "" {
			return addr
		}
	}
	if rec.Card != nil && rec.Card.Channels.Tailscale.Enabled {
		if dns := appleShareHostPort(rec.Card.Channels.Tailscale.DNSName, false); dns != "" {
			return dns
		}
		for _, ep := range rec.Card.Channels.Tailscale.Endpoints {
			if addr := appleShareHostPort(ep, false); addr != "" {
				return addr
			}
		}
	}
	for _, ep := range rec.Endpoints {
		if addr := appleShareHostPort(ep, false); addr != "" {
			return addr
		}
	}
	return deriveAppleShareIrohDirectAddr(rec.IrohDirectAddrs)
}

// fillAddr derives the address from the host record when none is set.
func (as *rdAppleShareState) fillAddr(rec kongproto.HostRecord) {
	if strings.TrimSpace(as.addr) == "" {
		as.addr = deriveAppleShareAddr(rec)
		as.derivedAddr = as.addr
	}
}

// appleShareViaKong reports whether Kong on that Mac carries its Apple Screen
// Sharing. The session then works over any route Kong has, and High
// Performance media no longer needs UDP from that Mac to reach this device.
func appleShareViaKong(rec kongproto.HostRecord) bool {
	return len(rec.Endpoints) > 0
}

// appleShareRelay opens the stream to Kong on rec's Mac. The control
// connection under it closes with the stream.
func (r *Controller) appleShareRelay(rec kongproto.HostRecord) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		if r.openRelay != nil {
			return r.openRelay(ctx, rec)
		}
		client, err := r.DialHost(ctx, rec)
		if err != nil {
			return nil, err
		}
		conn, err := client.OpenAppleShareRelay(ctx)
		if err != nil {
			closeKongClientAsync(client)
			return nil, err
		}
		return &relayStreamConn{Conn: conn, client: client}, nil
	}
}

type relayStreamConn struct {
	net.Conn
	client *kongrpc.Client
	once   sync.Once
}

func (c *relayStreamConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { closeKongClientAsync(c.client) })
	return err
}

func deriveAppleShareUser(rec kongproto.HostRecord) string {
	if u := strings.TrimSpace(rec.AppleShareUser); u != "" {
		return u
	}
	for _, ep := range rec.Endpoints {
		s := strings.TrimSpace(ep)
		if !strings.HasPrefix(strings.ToLower(s), "ssh://") {
			continue
		}
		if u, err := url.Parse(s); err == nil && u.User != nil {
			if name := strings.TrimSpace(u.User.Username()); name != "" {
				return name
			}
		}
	}
	return ""
}

func appleShareSecretKey(rec kongproto.HostRecord, addr, user string) string {
	id := strings.TrimSpace(rec.HostID)
	if id == "" {
		id = strings.TrimSpace(rec.ID)
	}
	if id == "" {
		id = strings.TrimSpace(addr)
	}
	if user == "" {
		return id
	}
	return id + ":" + user
}

func (r *Controller) resolveAppleShareRecord(st *remoteDesktopState) kongproto.HostRecord {
	var rec kongproto.HostRecord
	if r != nil && st != nil && st.recordID != "" {
		rec = r.remoteHostRecord(st.recordID)
	}
	if rec.ID == "" && st != nil {
		rec.ID = st.recordID
	}
	if rec.HostID == "" && st != nil {
		rec.HostID = st.hostID
	}
	if rec.Label == "" && st != nil {
		rec.Label = st.label
	}
	return rec
}

func (r *Controller) openAppleShareAuthStage(st *remoteDesktopState, errText string) {
	if st == nil {
		return
	}
	st.teardownAppleShare()
	st.clearVideoSurface()
	st.decoder.jpeg = nil
	st.decoder.videoBitmap = nil
	st.decoder.hasDecodedFrame = false
	st.decoder.transportName = "appleshare"
	st.sessionID = ""
	st.leaseID = ""
	st.busy = false
	st.switching = false

	as := st.ensureApple()
	as.mode = kongproto.RemoteDesktopModeAppleShare
	rec := r.resolveAppleShareRecord(st)
	as.fillAddr(rec)
	if strings.TrimSpace(as.user) == "" {
		as.user = deriveAppleShareUser(rec)
	}
	key := appleShareSecretKey(rec, as.addr, as.user)
	as.keychainKey = key
	if as.password == "" && r.host != nil {
		if saved := r.host.AppleSharePassword(key); saved != "" {
			as.password = saved
			as.loadedFromKeychain = true
		}
	}
	as.saveInKeychain = true
	as.authErr = strings.TrimSpace(errText)
	st.errText = ""
	st.detail = ""
	st.phase = remoteDesktopAppleShareAuth
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) startAppleShareConnect(st *remoteDesktopState, allowPrompt bool) {
	pref := kongproto.RemoteDesktopModeAppleShare
	if st != nil && st.apple != nil && st.apple.preferredMode != "" {
		pref = st.apple.preferredMode
	}
	r.startAppleShareConnectWithOpts(st, allowPrompt, pref, false)
}

func (r *Controller) startAppleShareConnectWithOpts(
	st *remoteDesktopState,
	allowPrompt bool,
	preferredMode kongproto.RemoteDesktopMode,
	fallbackToKongOnErr bool,
) {
	if st == nil || !st.open {
		return
	}
	rec := r.resolveAppleShareRecord(st)
	as := st.ensureApple()
	as.preferredMode = kongproto.NormalizeRemoteDesktopMode(preferredMode)
	as.mode = kongproto.RemoteDesktopModeAppleShare
	as.fillAddr(rec)
	if strings.TrimSpace(as.user) == "" {
		as.user = deriveAppleShareUser(rec)
	}
	addr := appleShareHostPort(as.addr, true)
	user := strings.TrimSpace(as.user)
	if addr != "" {
		as.addr = addr
	}
	key := appleShareSecretKey(rec, addr, user)
	as.keychainKey = key
	if as.password == "" && r.host != nil {
		if saved := r.host.AppleSharePassword(key); saved != "" {
			as.password = saved
			as.loadedFromKeychain = true
		}
	}
	viaKong := appleShareViaKong(rec)
	if (addr == "" && !viaKong) || user == "" || as.password == "" {
		if fallbackToKongOnErr && viaKong {
			r.fallbackAutoToKong(st.gen, rec, "missing_creds")
			return
		}
		if allowPrompt {
			r.openAppleShareAuthStage(st, "")
		} else if viaKong {
			as.authErr = r.host.Msg().RemoteDesktopAppleShareMissingLogin()
			st.phase = remoteDesktopAppleShareAuth
			r.host.InvalidateAllWindows()
		} else {
			as.authErr = r.host.Msg().RemoteDesktopAppleShareMissingCreds()
			st.phase = remoteDesktopAppleShareAuth
			r.host.InvalidateAllWindows()
		}
		return
	}

	viewW, viewH := 0, 0
	if as.virtualDisplay {
		vw, vh := st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH
		if vw <= 0 || vh <= 0 {
			vw, vh = 1440, 900
		}
		viewW, viewH = remoteDesktopVirtualDisplayLogicalSize(float64(vw), float64(vh))
	}

	st.teardownLocal()
	runCtx, runCancel := context.WithCancel(context.Background())
	as.cancel = runCancel
	as.connecting = true
	as.authErr = ""
	as.hpStatus = appleshare.HPStatus{}
	highPerf := !as.highPerfDisabled
	st.codec = ""
	st.decoder.transportName = "appleshare"
	st.decoder.hasDecodedFrame = false
	st.decoder.videoBitmap = nil
	st.decoder.jpeg = nil
	st.errText = ""
	st.detail = ""
	st.phase = remoteDesktopConnecting
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()

	hostKey := st.hostID
	if hostKey == "" {
		hostKey = st.recordID
	}
	var relay func(context.Context) (net.Conn, error)
	if viaKong {
		relay = r.appleShareRelay(rec)
	}
	opts := appleShareConnectOpts{
		hostKey:       hostKey,
		secretKey:     key,
		rec:           rec,
		preferredMode: as.preferredMode,
		dialOpts: appleshare.Options{
			Addr:            addr,
			Relay:           relay,
			Username:        user,
			Password:        as.password,
			ViewWidth:       viewW,
			ViewHeight:      viewH,
			Scale:           2,
			HighPerformance: highPerf,
			Logger: func(msg string) {
				r.recordRDDiag("appleshare_wire", map[string]any{"msg": msg})
			},
		},
		saveKeychain:        as.saveInKeychain,
		fromKeychain:        as.loadedFromKeychain,
		fallbackToKongOnErr: fallbackToKongOnErr,
	}
	go r.dialAndRunAppleShare(st.gen, runCtx, opts)
}

func (r *Controller) fallbackAutoToKong(gen uint64, rec kongproto.HostRecord, reason string) {
	r.recordRDDiag("rd_auto_select", map[string]any{"choice": "kong_fallback", "reason": reason})
	stateDir := r.host.StateDir()
	clientLabel := r.host.ClientLabelLookup()
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.open {
			return
		}
		cur.teardownAppleShare()
		as := cur.ensureApple()
		as.preferredMode = kongproto.RemoteDesktopModeAuto
		as.mode = kongproto.RemoteDesktopModeKong
		cur.codec = ""
		cur.decoder.transportName = ""
		cur.errText = ""
		cur.detail = ""
		cur.phase = remoteDesktopConnecting
		r.syncRemoteDesktopNativeInteraction()
		r.remoteDesktopShowToastSession(cur, r.host.Msg().RemoteDesktopToastAutoFallbackKong())
		ep := r.desktopEndpointFor(rec)
		go r.remoteDesktopConnectAsync(gen, ep, rec, stateDir, clientLabel)
	})
}

func (r *Controller) startRemoteDesktopAutoConnect(st *remoteDesktopState, rec kongproto.HostRecord) {
	r.startRemoteDesktopAutoConnectWithEndpoint(st, rec, "")
}

func (r *Controller) startRemoteDesktopAutoConnectWithEndpoint(st *remoteDesktopState, rec kongproto.HostRecord, preferredEndpoint string) {
	if st == nil || !st.open {
		return
	}
	as := st.ensureApple()
	as.preferredMode = kongproto.RemoteDesktopModeAuto
	if !appleShareViaKong(rec) {
		r.startAppleShareConnectWithOpts(st, true, kongproto.RemoteDesktopModeAuto, false)
		return
	}
	if strings.TrimSpace(as.user) == "" {
		as.user = deriveAppleShareUser(rec)
	}
	user := strings.TrimSpace(as.user)
	pass := as.password
	if pass == "" && r.host != nil && user != "" {
		pass = r.host.AppleSharePassword(appleShareSecretKey(rec, "", user))
	}
	if user == "" || pass == "" {
		ep := strings.TrimSpace(preferredEndpoint)
		if ep == "" {
			ep = r.desktopEndpointFor(rec)
		}
		as.mode = kongproto.RemoteDesktopModeKong
		r.recordRDDiag("rd_auto_select", map[string]any{"choice": "kong", "reason": "no_saved_apple_creds"})
		r.host.InvalidateAllWindows()
		go r.remoteDesktopConnectAsync(st.gen, ep, rec, r.host.StateDir(), r.host.ClientLabelLookup())
		return
	}
	// A saved sign-in tries Apple Screen Sharing through the Mac's Kong first;
	// whatever stops it falls back to Kong's own stream.
	r.recordRDDiag("rd_auto_select", map[string]any{"choice": "appleshare", "reason": "saved_apple_creds"})
	r.startAppleShareConnectWithOpts(st, false, kongproto.RemoteDesktopModeAuto, true)
}

func (r *Controller) dialAndRunAppleShare(gen uint64, runCtx context.Context, opts appleShareConnectOpts) {
	dial := func() (*appleshare.Session, error) {
		dialCtx, dialCancel := context.WithTimeout(runCtx, 15*time.Second)
		defer dialCancel()
		return appleshare.Dial(dialCtx, opts.dialOpts)
	}
	sess, err := dial()
	if errors.Is(err, appleshare.ErrRelayUnavailable) && opts.dialOpts.Addr != "" && runCtx.Err() == nil {
		// Kong on that Mac is down; its Screen Sharing may still answer.
		r.recordRDDiag("appleshare_wire", map[string]any{"msg": "relay unavailable, connecting directly: " + err.Error()})
		opts.dialOpts.Relay = nil
		sess, err = dial()
	}
	if err != nil {
		if runCtx.Err() != nil {
			return
		}
		r.handleAppleShareDialError(gen, err, opts)
		return
	}
	if runCtx.Err() != nil {
		_ = sess.Close()
		return
	}

	if opts.saveKeychain && r.host != nil {
		_ = r.host.SaveAppleSharePassword(opts.secretKey, opts.dialOpts.Password)
	}
	if r.host != nil {
		saved := opts.rec
		if opts.preferredMode != "" {
			saved.RemoteDesktopMode = opts.preferredMode
		} else {
			saved.RemoteDesktopMode = kongproto.RemoteDesktopModeAppleShare
		}
		saved.AppleShareAddr = opts.dialOpts.Addr
		saved.AppleShareUser = opts.dialOpts.Username
		r.host.SaveHostRemoteDesktopPrefs(saved)
	}

	svc, hasSurface, err := r.attachAppleShareSession(runCtx, gen, sess, opts)
	if err != nil {
		_ = sess.Close()
		return
	}
	if opts.fallbackToKongOnErr {
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			r.remoteDesktopShowToastSession(cur, r.host.Msg().RemoteDesktopToastAutoPickedApple())
		})
	}

	frameSignal := make(chan struct{}, 1)
	pumpDone := make(chan struct{})
	stripeCh := make(chan appleshare.HPStripeFrame, 64)
	stripeDone := make(chan struct{})
	audioCh := make(chan appleshare.HPAudioPacket, 32)
	audioDone := make(chan struct{})
	tickerStop := make(chan struct{})
	defer close(tickerStop)

	sess.OnFrame(func() {
		select {
		case frameSignal <- struct{}{}:
		default:
		}
	})
	sess.OnVideoStripe(func(frame appleshare.HPStripeFrame) {
		select {
		case stripeCh <- frame:
		default:
			sess.RequestHPKeyframe()
		}
	})
	sess.OnAudio(func(pkt appleshare.HPAudioPacket) {
		select {
		case audioCh <- pkt:
		default:
		}
	})
	sess.OnHPStatus(func(hs appleshare.HPStatus) {
		r.applyAppleShareHPStatus(gen, sess, hs)
	})
	sess.OnClipboard(func(text string) {
		r.applyAppleShareClipboardFromHost(gen, text)
	})

	var fc atomic.Int64
	go r.runAppleShareFramePump(gen, sess, svc, hasSurface, &fc, frameSignal, pumpDone)
	go r.runAppleShareStripePump(gen, sess, svc, &fc, stripeCh, stripeDone)
	go r.runAppleShareAudioPump(svc, audioCh, audioDone)
	go r.runAppleShareTelemetryTicker(gen, sess, svc, &fc, tickerStop)

	runErr := sess.Run(runCtx)
	close(frameSignal)
	close(stripeCh)
	close(audioCh)
	<-pumpDone
	<-stripeDone
	<-audioDone

	if runCtx.Err() != nil {
		return
	}
	if runErr != nil {
		r.handleAppleShareRunEnded(gen, sess, runErr)
	}
}

func (r *Controller) handleAppleShareDialError(gen uint64, err error, opts appleShareConnectOpts) {
	r.recordRDStreamError("appleshare", "appleshare", err, false, false)
	if opts.fallbackToKongOnErr && len(opts.rec.Endpoints) > 0 {
		if errors.Is(err, appleshare.ErrAuthFailed) && opts.fromKeychain && r.host != nil {
			_ = r.host.DeleteAppleSharePassword(opts.secretKey)
		}
		r.fallbackAutoToKong(gen, opts.rec, err.Error())
		return
	}
	if errors.Is(err, appleshare.ErrAuthFailed) {
		if opts.fromKeychain && r.host != nil {
			_ = r.host.DeleteAppleSharePassword(opts.secretKey)
		}
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			as := cur.ensureApple()
			as.connecting = false
			as.loadedFromKeychain = false
			as.password = ""
			msg := r.host.Msg().RemoteDesktopAppleShareAuthFailed()
			// macOS sometimes says why.
			if reason, ok := strings.CutPrefix(err.Error(), appleshare.ErrAuthFailed.Error()+": "); ok {
				msg += "\n" + reason
			}
			r.openAppleShareAuthStage(cur, msg)
		})
		return
	}
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if cur.apple != nil {
			cur.apple.connecting = false
		}
		msg := err.Error()
		if errors.Is(err, appleshare.ErrNoAnswer) {
			where := opts.dialOpts.Addr
			if opts.dialOpts.Relay != nil {
				where = HostLabel(opts.rec)
			}
			msg = r.host.Msg().RemoteDesktopAppleShareNoAnswer(where)
		}
		cur.phase = remoteDesktopError
		cur.errText = msg
		cur.detail = msg
	})
}

func (r *Controller) handleAppleShareRunEnded(gen uint64, sess *appleshare.Session, err error) {
	r.recordRDStreamError("appleshare", "appleshare", err, false, false)
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if cur.apple == nil || cur.apple.session != sess {
			return
		}
		cur.teardownAppleShare()
		cur.clearVideoSurface()
		if errors.Is(err, appleshare.ErrNoHighPerformance) {
			cur.apple.highPerfDisabled = true
			r.startAppleShareConnect(cur, false)
			r.remoteDesktopShowToastSession(cur, r.host.Msg().RemoteDesktopToastAppleShareStandard())
			return
		}
		msg := err.Error()
		if errors.Is(err, appleshare.ErrEndedByHost) {
			msg = r.host.Msg().RemoteDesktopAppleShareEnded()
		}
		cur.phase = remoteDesktopError
		cur.errText = msg
		cur.detail = msg
	})
}

func (r *Controller) attachAppleShareSession(ctx context.Context, gen uint64, sess *appleshare.Session, opts appleShareConnectOpts) (remoteview.Service, bool, error) {
	var (
		attachedSvc remoteview.Service
		hasSurface  bool
		attachErr   error
	)
	// RunHubUIUpdate only queues the work, so wait for it before handing its
	// results to the frame pumps.
	done := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(done)
		cur := r.sessionByGen(gen)
		if cur == nil || !cur.open || cur.gen != gen {
			attachErr = errors.New("session superseded")
			return
		}
		cur.clearVideoSurface()
		var svc remoteview.Service
		if cur.decoder.newSvc != nil {
			svc, _ = cur.decoder.newSvc()
		} else if created, err := remoteview.New(); err == nil {
			svc = created
		}
		if svc != nil {
			r.bindRemoteDesktopNativeInput(gen, svc)
			if surf, err := svc.Surface(); err == nil && surf != nil {
				cur.surface = surf
				hasSurface = true
			}
			cur.svc = svc
			visible := !cur.residency.parkedInBackground && !cur.residency.occluded
			cur.decoder.svcVisible = visible
			_ = svc.SetVisible(visible)
		}
		attachedSvc = svc
		w, h := sess.Size()
		if w <= 0 || h <= 0 {
			w, h = 1440, 900
		}
		inputCh := make(chan []kongproto.RemoteHostInputEvent, 64)
		as := cur.ensureApple()
		as.connecting = false
		as.authErr = ""
		as.session = sess
		as.inputCh = inputCh
		as.lastSentW, as.lastSentH = opts.dialOpts.ViewWidth, opts.dialOpts.ViewHeight
		as.lastX = w / 2
		as.lastY = h / 2

		cur.phase = remoteDesktopStreaming
		cur.busy = false
		cur.switching = false
		cur.errText = ""
		cur.detail = ""
		cur.codec = ""
		cur.decoder.transportName = "appleshare"
		cur.decoder.frameW = w
		cur.decoder.frameH = h
		cur.decoder.hasDecodedFrame = false
		cur.sessionID = "appleshare"
		cur.target = kongproto.RemoteHostTarget{
			Kind:      "display",
			DisplayID: 1,
		}
		cur.status = kongproto.RemoteHostStatus{
			Available:            true,
			Platform:             "darwin",
			ScreenCaptureReady:   true,
			AccessibilityReady:   true,
			RemoteScreenView:     true,
			RemoteDesktopControl: true,
		}
		if !cur.decoder.userViewOnly {
			cur.leaseID = "appleshare"
		}
		cur.viewportHUD.streamConnectedAt = time.Now()
		cur.cursorClip.canvasPendingFocus = true
		go r.runAppleShareInputWriter(sess, as, inputCh)
		if r.isActiveSession(cur) {
			r.syncRemoteDesktopNativeInteraction()
			r.invalidateRemoteDesktopWindow()
		}
	})
	select {
	case <-done:
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	if attachErr != nil {
		return nil, false, attachErr
	}
	r.recordRDStreamConnected(rdStreamConnectDiag{
		hostID:    opts.hostKey,
		sessionID: "appleshare",
		transport: "appleshare",
		codec:     "rfb",
	})
	return attachedSvc, hasSurface, nil
}

func (r *Controller) switchRemoteDesktopMode(target kongproto.RemoteDesktopMode) {
	st := r.remoteDesktopState()
	if st == nil || !st.open {
		return
	}
	nextMode := kongproto.NormalizeRemoteDesktopMode(target)
	curPref := st.applePreferredMode()
	if curPref == nextMode && (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopConnecting) {
		return
	}
	rec := r.resolveAppleShareRecord(st)
	rec.RemoteDesktopMode = nextMode
	if st.apple != nil {
		if a := appleShareHostPort(st.apple.addr, true); a != "" {
			rec.AppleShareAddr = a
		}
		if u := strings.TrimSpace(st.apple.user); u != "" {
			rec.AppleShareUser = u
		}
	}
	if r.host != nil {
		r.host.SaveHostRemoteDesktopPrefs(rec)
	}

	st.closeMenus()
	st.teardownLocal()
	gen := r.allocateGen()
	st.gen = gen
	as := st.ensureApple()
	as.preferredMode = nextMode
	as.authErr = ""
	if nextMode == kongproto.RemoteDesktopModeAppleShare {
		r.startAppleShareConnect(st, true)
		return
	}
	st.phase = remoteDesktopConnecting
	st.codec = ""
	st.decoder.transportName = ""
	st.errText = ""
	st.detail = ""
	r.syncRemoteDesktopNativeInteraction()
	if nextMode == kongproto.RemoteDesktopModeAuto {
		r.startRemoteDesktopAutoConnect(st, rec)
		return
	}
	as.mode = kongproto.RemoteDesktopModeKong
	r.host.InvalidateAllWindows()
	ep := r.desktopEndpointFor(rec)
	stateDir := r.host.StateDir()
	clientLabel := r.host.ClientLabelLookup()
	go r.remoteDesktopConnectAsync(gen, ep, rec, stateDir, clientLabel)
}
