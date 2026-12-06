package meshconn

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

const (
	// p2pOverTailscaleMarginMs avoids tearing down an active P2P session for a
	// Tailscale endpoint unless Tailscale is meaningfully faster.
	p2pOverTailscaleMarginMs = 20

	// highRTTP2PRescueThresholdMs triggers a one-shot P2P rescue probe when a
	// connection lands on Tailscale or Relay with elevated RTT (e.g., tsnet routed
	// through a remote Fake-IP proxy).
	highRTTP2PRescueThresholdMs = 400

	// highRTTRelayedP2PRescueThresholdMs triggers a one-shot Tailscale rescue probe
	// when a connection lands on relayed P2P (e.g., ICE/QUIC falling back to Iroh
	// relay) with elevated RTT.
	highRTTRelayedP2PRescueThresholdMs = 200

	// liveRTTReportDeltaMs avoids redundant OnStateChanged broadcasts on minor
	// PingPong jitter while still propagating genuine latency shifts.
	liveRTTReportDeltaMs = 15
)

type hostConnectorRoutingState struct {
	lastGoodEndpoint         map[string]string
	p2pRescueAttempted       bool
	tailscaleRescueAttempted bool
	activeRelayed            bool
}

func (r *hostConnectorRoutingState) recordGoodEndpoint(channel, endpoint string) {
	ch := strings.TrimSpace(channel)
	ep := strings.TrimSpace(endpoint)
	if ch == "" || ep == "" {
		return
	}
	if r.lastGoodEndpoint == nil {
		r.lastGoodEndpoint = make(map[string]string, 4)
	}
	r.lastGoodEndpoint[ch] = ep
}

func (r *hostConnectorRoutingState) prioritizeEndpoints(channel string, eps []string) []string {
	if len(eps) <= 1 || r.lastGoodEndpoint == nil {
		return eps
	}
	preferred := strings.TrimSpace(r.lastGoodEndpoint[strings.TrimSpace(channel)])
	if preferred == "" {
		return eps
	}
	idx := slices.Index(eps, preferred)
	if idx <= 0 {
		return eps
	}
	reordered := make([]string, 0, len(eps))
	reordered = append(reordered, eps[idx])
	reordered = append(reordered, eps[:idx]...)
	reordered = append(reordered, eps[idx+1:]...)
	return reordered
}

func (r *hostConnectorRoutingState) resetRescueProbe() {
	r.p2pRescueAttempted = false
	r.tailscaleRescueAttempted = false
}

func (hc *HostConnector[T]) prioritizeChannelEndpoints(channel string, eps []string) []string {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	return hc.routing.prioritizeEndpoints(channel, eps)
}

func (hc *HostConnector[T]) resolveConnRTT(conn T, fallbackMs int) int {
	if fallbackMs < 0 {
		fallbackMs = 0
	}
	if hc.cfg.MeasureRTT != nil {
		if rtt, ok := hc.cfg.MeasureRTT(conn); ok && rtt >= 0 {
			return rtt
		}
	}
	return fallbackMs
}

func (hc *HostConnector[T]) resolveConnRelayed(conn T) bool {
	if hc.cfg.IsRelayedConn != nil {
		return hc.cfg.IsRelayedConn(conn)
	}
	return false
}

// shouldKeepActiveChannelOverLocked decides whether the current active channel
// should remain active instead of switching to a newly dialed upgrade candidate.
// Must be called with hc.mu held.
func (hc *HostConnector[T]) shouldKeepActiveChannelOverLocked(candidateChannel string, candidateRTTMs int) bool {
	if hc.activeChannel == ChannelLAN || hc.activeChannel == ChannelSSH {
		return true
	}
	if candidateChannel == ChannelTailscale && hc.activeChannel == ChannelP2P && hc.rttMs > 0 {
		return candidateRTTMs+p2pOverTailscaleMarginMs >= hc.rttMs
	}
	if candidateChannel == ChannelP2P && (hc.activeChannel == ChannelTailscale || hc.activeChannel == ChannelRelay) {
		if hc.rttMs <= 0 {
			return false
		}
		return candidateRTTMs >= hc.rttMs
	}
	return false
}

// ReportLivePathRelayed updates whether the active connection is traversing a
// relay (for example Iroh relay instead of direct UDP) and starts a one-shot
// Tailscale rescue probe when running on high-RTT relayed P2P.
func (hc *HostConnector[T]) ReportLivePathRelayed(channel, endpoint string, relayed bool) {
	if hc == nil {
		return
	}
	hc.mu.Lock()
	if hc.state != HostStateConnected || hc.paused || hc.activeChannel == "" {
		hc.mu.Unlock()
		return
	}
	if channel != "" && hc.activeChannel != channel {
		hc.mu.Unlock()
		return
	}
	if endpoint != "" && hc.activeEndpoint != "" && hc.activeEndpoint != endpoint {
		hc.mu.Unlock()
		return
	}
	hc.routing.activeRelayed = relayed
	_ = hc.maybeStartChannelRescueLocked(hc.connectedSnap)
	hc.mu.Unlock()
}

// ReportLiveRTT updates the active connection RTT measured by keepalive PingPong
// frames and starts a one-shot rescue probe when running on high-RTT Tailscale/Relay
// or high-RTT relayed P2P.
func (hc *HostConnector[T]) ReportLiveRTT(channel, endpoint string, rttMs int) {
	if hc == nil || rttMs < 0 {
		return
	}
	hc.mu.Lock()
	if hc.state != HostStateConnected || hc.paused || hc.activeChannel == "" {
		hc.mu.Unlock()
		return
	}
	if channel != "" && hc.activeChannel != channel {
		hc.mu.Unlock()
		return
	}
	if endpoint != "" && hc.activeEndpoint != "" && hc.activeEndpoint != endpoint {
		hc.mu.Unlock()
		return
	}
	prevRTT := hc.rttMs
	hc.rttMs = rttMs
	for i := range hc.statuses {
		if hc.statuses[i].Channel == hc.activeChannel {
			hc.statuses[i].RTTMs = rttMs
		}
	}
	rescueStarted := hc.maybeStartChannelRescueLocked(hc.connectedSnap)
	delta := prevRTT - rttMs
	if delta < 0 {
		delta = -delta
	}
	notify := hc.cfg.OnStateChanged != nil && !rescueStarted && (prevRTT == 0 || delta >= liveRTTReportDeltaMs)
	statusesCopy := slices.Clone(hc.statuses)
	lastErr := hc.lastErr
	hc.mu.Unlock()

	if notify {
		hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
	}
}

func (hc *HostConnector[T]) maybeTriggerChannelRescue(snap LocalNetSnapshot) {
	hc.mu.Lock()
	hc.maybeStartChannelRescueLocked(snap)
	hc.mu.Unlock()
}

func (hc *HostConnector[T]) maybeStartChannelRescueLocked(snap LocalNetSnapshot) bool {
	if hc.input.RoutePolicy.FixedChannel() != "" {
		return false
	}
	return hc.maybeStartP2PRescueLocked(snap) || hc.maybeStartTailscaleRescueLocked(snap)
}

// applyRoutePolicyChange switches an already-connected host to a newly pinned
// route without dropping the current connection first. The replacement is only
// promoted after it dials successfully; a failed probe keeps the existing path
// alive and records the failure on the target channel.
func (hc *HostConnector[T]) applyRoutePolicyChange(prevRoute kongproto.HostRoutePolicy, prevP2P kongproto.HostP2PPolicy, nextRoute kongproto.HostRoutePolicy, nextP2P kongproto.HostP2PPolicy) {
	if hc == nil {
		return
	}
	p2pPolicyChanged := prevP2P != nextP2P
	if nextRoute.FixedChannel() == "" {
		hc.mu.Lock()
		hc.routing.resetRescueProbe()
		if prevRoute.FixedChannel() != "" {
			// Leaving fixed mode re-enables automatic upgrades. Mark the cached
			// connection snapshot stale so NotifyNetworkChanged probes LAN and
			// Tailscale instead of assuming they were already evaluated.
			hc.connectedSnap.HasLAN = false
			hc.connectedSnap.TailscaleReady = false
		}
		activeChannel := hc.activeChannel
		connected := hc.state == HostStateConnected
		paused := hc.paused
		hc.mu.Unlock()
		// Returning to auto keeps the current path. Automatic upgrades resume on
		// the next network or presence signal. A live P2P path is re-dialed only
		// when the P2P policy itself changed, so relay-only can fall back to
		// direct.
		if p2pPolicyChanged && connected && !paused && activeChannel == ChannelP2P {
			hc.probeFixedRoute(ChannelP2P, hc.currentLocalNet(context.Background()))
		}
		if connected && !paused {
			// Resume automatic LAN/Tailscale upgrades right away instead of
			// waiting for the next network signal.
			hc.NotifyNetworkChanged()
		}
		return
	}
	snap := hc.currentLocalNet(context.Background())
	hc.mu.Lock()
	activeChannel := hc.activeChannel
	connected := hc.state == HostStateConnected
	paused := hc.paused
	hc.mu.Unlock()
	if !connected || paused {
		return
	}
	target := nextRoute.FixedChannel()
	if target == activeChannel && !(target == ChannelP2P && p2pPolicyChanged) {
		return
	}
	hc.probeFixedRoute(target, snap)
}

func (hc *HostConnector[T]) probeFixedRoute(channel string, snap LocalNetSnapshot) {
	if hc == nil || !kongproto.IsHostRouteChannel(channel) {
		return
	}
	hc.mu.Lock()
	if hc.state != HostStateConnected || hc.paused || hc.upgradeRunning {
		hc.mu.Unlock()
		return
	}
	hc.upgradeRunning = true
	input := hc.input
	cooldown := hc.lanCooldownSig
	hc.mu.Unlock()

	plan := BuildHostDialPlan(input, snap, cooldown)
	var endpoints []string
	for _, cand := range plan.Candidates {
		if cand.Channel == channel {
			endpoints = append([]string(nil), cand.Endpoints...)
			break
		}
	}
	if len(endpoints) == 0 {
		hc.mu.Lock()
		hc.upgradeRunning = false
		msg := "fixed route is not available"
		for i := range hc.statuses {
			if hc.statuses[i].Channel == channel {
				hc.statuses[i].LastError = msg
				break
			}
		}
		statuses := slices.Clone(hc.statuses)
		lastErr := hc.lastErr
		hc.mu.Unlock()
		if hc.cfg.OnStateChanged != nil {
			hc.cfg.OnStateChanged(HostStateConnected, statuses, lastErr)
		}
		return
	}
	endpoints = hc.prioritizeChannelEndpoints(channel, cleanNonEmptyEndpoints(endpoints))
	go hc.probeChannelUpgrade(channel, endpoints, hc.timeoutForChannel(channel), snap, false, true)
}

// maybeStartP2PRescueLocked triggers at most one background P2P dial when the
// host is currently connected over high-RTT Tailscale or Relay.
// Must be called with hc.mu held.
func (hc *HostConnector[T]) maybeStartP2PRescueLocked(snap LocalNetSnapshot) bool {
	if hc.state != HostStateConnected || hc.paused || hc.upgradeRunning || hc.routing.p2pRescueAttempted {
		return false
	}
	if hc.activeChannel != ChannelTailscale && hc.activeChannel != ChannelRelay {
		return false
	}
	if hc.rttMs < highRTTP2PRescueThresholdMs || !snap.HasAnyNetwork {
		return false
	}
	plan := BuildHostDialPlan(hc.input, snap, hc.lanCooldownSig)
	var p2pEndpoints []string
	for _, cand := range plan.Candidates {
		if cand.Channel == ChannelP2P && len(cand.Endpoints) > 0 {
			p2pEndpoints = append([]string(nil), cand.Endpoints...)
			break
		}
	}
	if len(p2pEndpoints) == 0 {
		return false
	}
	hc.routing.p2pRescueAttempted = true
	hc.upgradeRunning = true
	eps := hc.routing.prioritizeEndpoints(ChannelP2P, cleanNonEmptyEndpoints(p2pEndpoints))
	go hc.probeP2PUpgrade(eps, snap)
	return true
}

// maybeStartTailscaleRescueLocked triggers at most one background Tailscale dial
// when the host is connected over relayed or high-RTT P2P and Tailscale is ready.
// Must be called with hc.mu held.
func (hc *HostConnector[T]) maybeStartTailscaleRescueLocked(snap LocalNetSnapshot) bool {
	if hc.state != HostStateConnected || hc.paused || hc.upgradeRunning || hc.routing.tailscaleRescueAttempted {
		return false
	}
	if hc.activeChannel != ChannelP2P || !snap.HasAnyNetwork || !snap.TailscaleReady {
		return false
	}
	highRTT := hc.rttMs >= highRTTP2PRescueThresholdMs ||
		(hc.routing.activeRelayed && hc.rttMs >= highRTTRelayedP2PRescueThresholdMs)
	if !highRTT {
		return false
	}
	plan := BuildHostDialPlan(hc.input, snap, hc.lanCooldownSig)
	var tsEndpoints []string
	for _, cand := range plan.Candidates {
		if cand.Channel == ChannelTailscale && len(cand.Endpoints) > 0 {
			tsEndpoints = append([]string(nil), cand.Endpoints...)
			break
		}
	}
	if len(tsEndpoints) == 0 {
		return false
	}
	hc.routing.tailscaleRescueAttempted = true
	hc.upgradeRunning = true
	eps := hc.routing.prioritizeEndpoints(ChannelTailscale, cleanNonEmptyEndpoints(tsEndpoints))
	go hc.probeTailscaleRescue(eps, snap)
	return true
}

func (hc *HostConnector[T]) probeP2PUpgrade(eps []string, snap LocalNetSnapshot) {
	_, _ = hc.probeChannelUpgrade(ChannelP2P, eps, hc.timeoutForChannel(ChannelP2P), snap, true, true)
}

func (hc *HostConnector[T]) probeTailscaleRescue(eps []string, snap LocalNetSnapshot) {
	_, _ = hc.probeChannelUpgrade(ChannelTailscale, eps, hc.timeoutForChannel(ChannelTailscale), snap, true, true)
}

type probeAttemptResult[T any] struct {
	ep   string
	conn T
	err  error
	rtt  int
}

func (hc *HostConnector[T]) raceChannelUpgrade(
	channel string,
	eps []string,
	perEPTimeout time.Duration,
) (winEP string, winConn T, winRTT int, firstErr error, ok bool) {
	if len(eps) == 1 {
		ctx, cancel := context.WithTimeout(context.Background(), perEPTimeout)
		started := time.Now()
		conn, err := hc.cfg.DialEndpoint(ctx, channel, eps[0])
		cancel()
		if err != nil {
			var zero T
			return "", zero, 0, err, false
		}
		rtt := hc.resolveConnRTT(conn, int(time.Since(started).Milliseconds()))
		return eps[0], conn, rtt, nil, true
	}

	stagger := hc.cfg.StaggerDelay
	if stagger <= 0 {
		stagger = 200 * time.Millisecond
	}
	raceCtx, cancelRace := context.WithCancel(context.Background())
	resCh := make(chan probeAttemptResult[T], len(eps))
	var wg sync.WaitGroup
	launched := 0
	doneCount := 0

	drainUnused := func() {
		cancelRace()
		go func() {
			wg.Wait()
			close(resCh)
			for rem := range resCh {
				if rem.err == nil && hc.cfg.CloseConn != nil {
					hc.cfg.CloseConn(rem.conn)
				}
			}
		}()
	}

	for i, ep := range eps {
		if i > 0 {
			timer := time.NewTimer(stagger)
		waitNext:
			for {
				select {
				case res := <-resCh:
					doneCount++
					if res.err == nil {
						timer.Stop()
						drainUnused()
						return res.ep, res.conn, res.rtt, nil, true
					}
					if firstErr == nil {
						firstErr = res.err
					}
					timer.Stop()
					break waitNext
				case <-timer.C:
					break waitNext
				}
			}
		}
		launched++
		wg.Add(1)
		go func(targetEP string) {
			defer wg.Done()
			attCtx, cancelAtt := context.WithTimeout(raceCtx, perEPTimeout)
			started := time.Now()
			conn, err := hc.cfg.DialEndpoint(attCtx, channel, targetEP)
			cancelAtt()
			if err != nil {
				resCh <- probeAttemptResult[T]{ep: targetEP, err: err}
				return
			}
			rtt := hc.resolveConnRTT(conn, int(time.Since(started).Milliseconds()))
			resCh <- probeAttemptResult[T]{ep: targetEP, conn: conn, rtt: rtt}
		}(ep)
	}

	for doneCount < launched {
		res := <-resCh
		doneCount++
		if res.err == nil {
			drainUnused()
			return res.ep, res.conn, res.rtt, nil, true
		}
		if firstErr == nil {
			firstErr = res.err
		}
	}
	wg.Wait()
	cancelRace()
	var zero T
	return "", zero, 0, firstErr, false
}

// probeChannelUpgrade tries candidate endpoints for channel while connected and
// promotes it when still connected, unpaused, and faster than the current channel.
func (hc *HostConnector[T]) probeChannelUpgrade(
	channel string,
	eps []string,
	perEPTimeout time.Duration,
	snap LocalNetSnapshot,
	checkActiveBetter bool,
	reportFailureStatus bool,
) (switched bool, anyDialOK bool) {
	defer func() {
		hc.mu.Lock()
		hc.upgradeRunning = false
		hc.mu.Unlock()
	}()
	if len(eps) == 0 || hc.cfg.DialEndpoint == nil {
		return false, false
	}
	ep, conn, rtt, firstErr, ok := hc.raceChannelUpgrade(channel, eps, perEPTimeout)
	if ok {
		anyDialOK = true
		hc.mu.Lock()
		if hc.state != HostStateConnected || hc.paused {
			hc.mu.Unlock()
			if hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(conn)
			}
			return false, true
		}
		if checkActiveBetter && hc.shouldKeepActiveChannelOverLocked(channel, rtt) {
			for i := range hc.statuses {
				if hc.statuses[i].Channel == channel {
					hc.statuses[i].Eligible = true
					hc.statuses[i].SkippedReason = ""
					hc.statuses[i].RTTMs = rtt
					hc.statuses[i].LastError = ""
				}
			}
			statusesCopy := slices.Clone(hc.statuses)
			lastErr := hc.lastErr
			hc.mu.Unlock()
			if hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(conn)
			}
			if hc.cfg.OnStateChanged != nil {
				hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
			}
			return false, true
		}
		hc.routing.recordGoodEndpoint(channel, ep)
		hc.routing.activeRelayed = hc.resolveConnRelayed(conn)
		hc.activeChannel = channel
		hc.activeEndpoint = ep
		hc.rttMs = rtt
		hc.connectedSnap = snap
		for i := range hc.statuses {
			hc.statuses[i].Active = hc.statuses[i].Channel == channel
			if hc.statuses[i].Channel == channel {
				hc.statuses[i].Eligible = true
				hc.statuses[i].SkippedReason = ""
				hc.statuses[i].RTTMs = rtt
				hc.statuses[i].LastError = ""
			}
		}
		statusesCopy := slices.Clone(hc.statuses)
		hc.mu.Unlock()
		if hc.cfg.OnConnected != nil {
			hc.cfg.OnConnected(HostDialOutcome[T]{
				Conn:     conn,
				Channel:  channel,
				Endpoint: ep,
				RTTMs:    rtt,
				Statuses: statusesCopy,
			}, true)
		}
		return true, true
	}
	if firstErr != nil && reportFailureStatus {
		hc.mu.Lock()
		for i := range hc.statuses {
			if hc.statuses[i].Channel == channel {
				hc.statuses[i].Eligible = true
				hc.statuses[i].SkippedReason = ""
				hc.statuses[i].LastError = firstErr.Error()
			}
		}
		state := hc.state
		statusesCopy := slices.Clone(hc.statuses)
		lastErr := hc.lastErr
		hc.mu.Unlock()
		if state == HostStateConnected && hc.cfg.OnStateChanged != nil {
			hc.cfg.OnStateChanged(state, statusesCopy, lastErr)
		}
	}
	return false, false
}
