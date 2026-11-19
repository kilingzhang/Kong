package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/internal/kongd/relay"
)

// ErrDualSymmetricNAT indicates both peers are behind strict symmetric NATs and no
// self-hosted relay or TURN server is configured.
var ErrDualSymmetricNAT = errors.New("both peers are behind symmetric NAT (configure a self-hosted relay or enable Tailscale)")

// p2pDialHooks allows deterministic unit tests to inject virtual NAT sockets or local STUN servers.
type p2pDialHooks struct {
	listenPacket func() (net.PacketConn, error)
	stunServers  []string
	skipSTUN     bool
	forcedNAT    p2p.NATType
}

// dialP2PHost establishes a cross-network connection to a `p2p://<host_id>` peer:
//  1. When iCloud signaling is available, gathers UDP candidates, exchanges HMAC-signed
//     offers/answers over private iCloud KVS, executes simultaneous KPG1 UDP hole punching,
//     and opens an end-to-end SPKI-pinned QUIC TLS 1.3 connection on the punched UDP socket.
//  2. When both peers sit behind strict symmetric NAT (or hole punching fails / iCloud is unavailable)
//     and a self-hosted `kong-relay://` or standard `turn://` server is configured, automatically
//     falls back to an end-to-end encrypted relayed connection.
func (a *app) dialP2PHost(ctx context.Context, rec kongd.HostRecord, ep string) (kongd.P2PDialResult, error) {
	targetHID := strings.TrimSpace(rec.HostID)
	if parsedHID, ok := kongd.ParseP2PEndpoint(ep); ok && parsedHID != "" {
		targetHID = parsedHID
	}
	if targetHID == "" {
		return kongd.P2PDialResult{}, errors.New("p2p endpoint missing host_id")
	}
	tok := strings.TrimSpace(rec.Token)
	if tok == "" {
		return kongd.P2PDialResult{}, errors.New("p2p connection requires a paired host token")
	}

	relayRaw := a.effectiveRelayURL()
	var relayCfg relay.Config
	if relayRaw != "" {
		if parsed, err := relay.ParseURL(relayRaw); err == nil {
			relayCfg = parsed
		}
	}

	// Attempt 1: Simultaneous UDP/QUIC hole punching via iCloud signaling.
	var lastAnswer p2p.PunchAnswer
	var punchErr error
	svc := a.ensureAppleCloudBackend()
	if svc != nil {
		st, stErr := svc.Status(ctx)
		if stErr == nil && st.State == "available" {
			res, ans, err := a.punchAndDialQUIC(ctx, svc, targetHID, rec.TLSFingerprint, tok)
			if err == nil {
				return res, nil
			}
			lastAnswer = ans
			punchErr = err
		} else {
			punchErr = errors.New("iCloud signaling unavailable")
		}
	} else {
		punchErr = errors.New("iCloud signaling unavailable on this platform")
	}

	// Attempt 2: Encrypted self-hosted relay fallback (`kong-relay://` or standard `turn://`).
	if relayCfg.Kind == relay.KindKongRelay {
		res, rErr := dialKongRelayResult(ctx, relayCfg, targetHID, rec.TLSFingerprint)
		if rErr == nil {
			return res, nil
		}
		if punchErr != nil {
			return kongd.P2PDialResult{}, fmt.Errorf("p2p failed (%v); relay failed (%v)", punchErr, rErr)
		}
		return kongd.P2PDialResult{}, rErr
	}
	if relayCfg.Kind == relay.KindTURN {
		res, tErr := dialTURNQUICResult(ctx, relayCfg, lastAnswer.Candidates, rec.TLSFingerprint)
		if tErr == nil {
			return res, nil
		}
		if punchErr != nil {
			return kongd.P2PDialResult{}, fmt.Errorf("p2p failed (%v); TURN failed (%v)", punchErr, tErr)
		}
		return kongd.P2PDialResult{}, tErr
	}

	if punchErr != nil {
		return kongd.P2PDialResult{}, punchErr
	}
	return kongd.P2PDialResult{}, errors.New("p2p direct connection failed")
}

func (a *app) punchAndDialQUIC(ctx context.Context, svc cloudMeshBackend, targetHID, pinnedFP, bearerToken string) (kongd.P2PDialResult, p2p.PunchAnswer, error) {
	hooks := a.p2pHooks

	var rawPC net.PacketConn
	var err error
	if hooks != nil && hooks.listenPacket != nil {
		rawPC, err = hooks.listenPacket()
	} else {
		rawPC, err = net.ListenPacket("udp", ":0")
	}
	if err != nil {
		return kongd.P2PDialResult{}, p2p.PunchAnswer{}, err
	}
	demux := p2p.NewDemuxPacketConn(rawPC)
	closeDemux := true
	defer func() {
		if closeDemux {
			_ = demux.Close()
		}
	}()

	// Gather local candidates on this exact UDP socket so NAT mappings match QUIC 1:1.
	localNAT := p2p.NATUnknown
	var localCands []p2p.Candidate
	seen := make(map[string]struct{})
	addCand := func(kind, addr string, prio int) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		key := kind + "|" + addr
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			localCands = append(localCands, p2p.Candidate{Kind: kind, Addr: addr, Priority: prio})
		}
	}

	var localPort int
	if udpAddr, ok := rawPC.LocalAddr().(*net.UDPAddr); ok {
		localPort = udpAddr.Port
		if udpAddr.IP != nil && !udpAddr.IP.IsUnspecified() {
			addCand("lan", udpAddr.String(), 60)
		}
	}
	if localPort > 0 && (hooks == nil || hooks.listenPacket == nil) {
		for _, ip6 := range p2p.EnumerateGlobalIPv6s() {
			addCand("ipv6", net.JoinHostPort(ip6.String(), strconv.Itoa(localPort)), 120)
		}
		for _, ip4 := range p2p.EnumeratePrivateLANIPv4s() {
			addCand("lan", net.JoinHostPort(ip4.String(), strconv.Itoa(localPort)), 50)
		}
	}

	if hooks != nil && hooks.forcedNAT != "" {
		localNAT = hooks.forcedNAT
	} else if hooks == nil || !hooks.skipSTUN {
		var stunServers []string
		if hooks != nil && len(hooks.stunServers) > 0 {
			stunServers = hooks.stunServers
		} else if platformDesktop && a.server.connected && strings.TrimSpace(a.server.status.Settings.STUNServers) != "" {
			for _, part := range strings.Split(a.server.status.Settings.STUNServers, ",") {
				if s := strings.TrimSpace(part); s != "" {
					stunServers = append(stunServers, s)
				}
			}
		}
		stunCtx, stunCancel := context.WithTimeout(ctx, 2*time.Second)
		natType, mapped, sErr := p2p.DiscoverNAT(stunCtx, demux, stunServers)
		stunCancel()
		if sErr == nil && mapped != nil {
			localNAT = natType
			addCand("srflx", mapped.String(), 80)
		}
	}

	if len(localCands) == 0 {
		return kongd.P2PDialResult{}, p2p.PunchAnswer{}, errors.New("no local UDP candidates available for P2P")
	}

	var sidBytes [16]byte
	_, _ = rand.Read(sidBytes[:])
	sessionID := hex.EncodeToString(sidBytes[:])
	key := p2p.DerivePunchKey(bearerToken)

	selfHID := strings.TrimSpace(a.server.status.HostID)
	if selfHID == "" {
		selfHID = "mobile-client"
	}
	offer := p2p.PunchOffer{
		SessionID:    sessionID,
		FromHostID:   selfHID,
		TargetHostID: targetHID,
		NATType:      localNAT,
		Candidates:   localCands,
		SentAtUnix:   time.Now().Unix(),
	}
	offer.HMAC = p2p.SignOffer(offer, key)
	offerBytes, _ := json.Marshal(offer)

	reqKey := "req." + targetHID + "." + sessionID
	ansKey := "ans." + sessionID
	if err := svc.PublishP2PSignal(ctx, reqKey, string(offerBytes)); err != nil {
		return kongd.P2PDialResult{}, p2p.PunchAnswer{}, fmt.Errorf("publish P2P offer: %w", err)
	}
	defer func() {
		go func() {
			cCtx, cCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cCancel()
			_ = svc.PublishP2PSignal(cCtx, reqKey, "")
			_ = svc.PublishP2PSignal(cCtx, ansKey, "")
		}()
	}()

	// Wait up to 6s for the peer's signed PunchAnswer (woken immediately on KVS push notification).
	ansWaitCtx, ansCancel := context.WithTimeout(ctx, 6*time.Second)
	defer ansCancel()
	ans, err := a.waitForPunchAnswer(ansWaitCtx, svc, ansKey, key)
	if err != nil {
		return kongd.P2PDialResult{}, p2p.PunchAnswer{}, err
	}

	// Short-circuit dual symmetric NAT when peer has no IPv6/UPnP/public route.
	if localNAT == p2p.NATSymmetric && ans.NATType == p2p.NATSymmetric && !hasDirectNonNATCandidate(ans.Candidates) {
		return kongd.P2PDialResult{}, ans, ErrDualSymmetricNAT
	}

	pc := p2p.NewPunchCoordinator(demux)
	punchCtx, punchCancel := context.WithTimeout(ctx, 4500*time.Millisecond)
	hitAddr, punchErr := pc.Punch(punchCtx, sessionID, key, ans.Candidates, localNAT, ans.NATType)
	punchCancel()
	if punchErr != nil || hitAddr == nil {
		if localNAT == p2p.NATSymmetric && ans.NATType == p2p.NATSymmetric {
			return kongd.P2PDialResult{}, ans, ErrDualSymmetricNAT
		}
		return kongd.P2PDialResult{}, ans, fmt.Errorf("UDP hole punching timed out: %w", punchErr)
	}

	// Dial QUIC TLS 1.3 (SPKI-pinned) over the exact punched UDP 4-tuple!
	tr := &quic.Transport{Conn: demux.QUICConn()}
	tlsCfg := kongd.TLSConfigForP2P(nil, pinnedFP, "kong.local")
	qCfg := &quic.Config{
		KeepAlivePeriod: 15 * time.Second,
		MaxIdleTimeout:  60 * time.Second,
	}
	qDialCtx, qCancel := context.WithTimeout(ctx, 4*time.Second)
	qc, qErr := tr.Dial(qDialCtx, hitAddr, tlsCfg, qCfg)
	qCancel()
	if qErr != nil {
		_ = tr.Close()
		return kongd.P2PDialResult{}, ans, fmt.Errorf("QUIC handshake over punched NAT failed: %w", qErr)
	}

	closeDemux = false
	return kongd.P2PDialResult{
		QUICConn:  qc,
		Transport: tr,
		PathKind:  "p2p",
		CloseFn: func() {
			_ = demux.Close()
		},
	}, ans, nil
}

func (a *app) waitForPunchAnswer(ctx context.Context, svc cloudMeshBackend, ansKey string, key []byte) (p2p.PunchAnswer, error) {
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		sigs, err := svc.FetchP2PSignals(ctx, ansKey)
		if err == nil {
			now := time.Now()
			for _, sig := range sigs {
				if sig.Key != ansKey {
					continue
				}
				var ans p2p.PunchAnswer
				if json.Unmarshal([]byte(sig.Payload), &ans) == nil && p2p.VerifyAnswer(ans, key, now) {
					return ans, nil
				}
			}
		}
		wake := a.p2pSignalWakeChan()
		select {
		case <-ctx.Done():
			return p2p.PunchAnswer{}, errors.New("timed out waiting for peer P2P signaling answer")
		case <-wake:
		case <-ticker.C:
		}
	}
}

func hasDirectNonNATCandidate(cands []p2p.Candidate) bool {
	for _, c := range cands {
		if c.Kind == "ipv6" || c.Kind == "upnp" {
			return true
		}
	}
	return false
}

func dialKongRelayResult(ctx context.Context, cfg relay.Config, targetHID, pinnedFP string) (kongd.P2PDialResult, error) {
	firstConn, err := kongd.DialKongRelayTLS(ctx, cfg, targetHID, pinnedFP)
	if err != nil {
		return kongd.P2PDialResult{}, err
	}
	var mu sync.Mutex
	cached := firstConn
	return kongd.P2PDialResult{
		PathKind: "relay",
		RawDial: func(dCtx context.Context) (net.Conn, error) {
			mu.Lock()
			if cached != nil {
				c := cached
				cached = nil
				mu.Unlock()
				return c, nil
			}
			mu.Unlock()
			return kongd.DialKongRelayTLS(dCtx, cfg, targetHID, pinnedFP)
		},
		CloseFn: func() {
			mu.Lock()
			if cached != nil {
				_ = cached.Close()
				cached = nil
			}
			mu.Unlock()
		},
	}, nil
}

func dialTURNQUICResult(ctx context.Context, cfg relay.Config, peerCandidates []p2p.Candidate, pinnedFP string) (kongd.P2PDialResult, error) {
	var target *net.UDPAddr
	for _, c := range peerCandidates {
		if c.Kind == "upnp" || c.Kind == "srflx" || c.Kind == "ipv6" {
			if addr, err := net.ResolveUDPAddr("udp", c.Addr); err == nil {
				target = addr
				break
			}
		}
	}
	if target == nil {
		return kongd.P2PDialResult{}, errors.New("TURN relay requires at least one public peer candidate")
	}
	turnConn, err := relay.DialTURN(ctx, cfg)
	if err != nil {
		return kongd.P2PDialResult{}, err
	}
	if err := turnConn.CreatePermission(ctx, target); err != nil {
		_ = turnConn.Close()
		return kongd.P2PDialResult{}, err
	}
	tr := &quic.Transport{Conn: turnConn}
	tlsCfg := kongd.TLSConfigForP2P(nil, pinnedFP, "kong.local")
	qCfg := &quic.Config{
		KeepAlivePeriod: 15 * time.Second,
		MaxIdleTimeout:  60 * time.Second,
	}
	qc, err := tr.Dial(ctx, target, tlsCfg, qCfg)
	if err != nil {
		_ = tr.Close()
		_ = turnConn.Close()
		return kongd.P2PDialResult{}, err
	}
	return kongd.P2PDialResult{
		QUICConn:  qc,
		Transport: tr,
		PathKind:  "relay",
		CloseFn: func() {
			_ = turnConn.Close()
		},
	}, nil
}
