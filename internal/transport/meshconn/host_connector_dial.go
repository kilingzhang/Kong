package meshconn

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"slices"
	"strings"
	"sync"
	"time"
)

func (hc *HostConnector[T]) probeTailscaleUpgrade(in HostDialInput, snap LocalNetSnapshot) {
	eps := hc.prioritizeChannelEndpoints(ChannelTailscale, cleanNonEmptyEndpoints(in.Card.Channels.Tailscale.Endpoints))
	_, _ = hc.probeChannelUpgrade(ChannelTailscale, eps, hc.timeoutForChannel(ChannelTailscale), snap, true, true)
}

func (hc *HostConnector[T]) probeLANUpgrade(in HostDialInput, snap LocalNetSnapshot) {
	eps := hc.prioritizeChannelEndpoints(ChannelLAN, cleanNonEmptyEndpoints(in.Card.Channels.LAN.Endpoints))
	switched, anyOK := hc.probeChannelUpgrade(ChannelLAN, eps, hc.cfg.DirectTimeout, snap, true, false)
	// LAN upgrade timed out / failed on this Wi-Fi: cool down LAN for this PathSignature.
	if !switched && !anyOK && snap.PathSignature != "" {
		hc.mu.Lock()
		hc.lanCooldownSig = snap.PathSignature
		hc.mu.Unlock()
	}
}

// DialOnce runs a single Pre-Dial Filter + staggered intra-host dial pass.
type hostDialAttemptTarget struct {
	channel  string
	endpoint string
}

type hostDialAttemptResult[T any] struct {
	target hostDialAttemptTarget
	conn   T
	rttMs  int
	err    error
}

type hostDialRaceResult[T any] struct {
	won          bool
	winRes       hostDialAttemptResult[T]
	lanAttempted bool
	lanFailed    bool
	hardAuthErr  error
	firstSoftErr error
	chanErrs     map[string]string
	statuses     []ChannelStatus
}

func (hc *HostConnector[T]) prepareDialTargets(ctx context.Context) (LocalNetSnapshot, HostDialInput, HostDialPlan, []hostDialAttemptTarget, error) {
	snap := hc.currentLocalNet(ctx)
	hc.mu.Lock()
	if hc.lanCooldownSig != "" && snap.PathSignature != "" && hc.lanCooldownSig != snap.PathSignature {
		hc.lanCooldownSig = ""
	}
	in := hc.input
	cooldownSig := hc.lanCooldownSig
	hc.mu.Unlock()

	plan := BuildHostDialPlan(in, snap, cooldownSig)
	statuses := slices.Clone(plan.Statuses)
	if len(plan.Candidates) == 0 {
		hc.mu.Lock()
		hc.statuses = slices.Clone(statuses)
		hc.mu.Unlock()
		if !snap.HasAnyNetwork {
			return snap, in, plan, nil, errors.New("local network unavailable")
		}
		return snap, in, plan, nil, errors.New("no eligible channels enabled for target host")
	}

	var targets []hostDialAttemptTarget
	hc.mu.Lock()
	for _, cand := range plan.Candidates {
		for _, ep := range hc.routing.prioritizeEndpoints(cand.Channel, cand.Endpoints) {
			targets = append(targets, hostDialAttemptTarget{channel: cand.Channel, endpoint: ep})
		}
	}
	hc.mu.Unlock()
	return snap, in, plan, targets, nil
}

func (hc *HostConnector[T]) finishDialOutcome(snap LocalNetSnapshot, in HostDialInput, plan HostDialPlan, r hostDialRaceResult[T]) (HostDialOutcome[T], bool, error) {
	var outcome HostDialOutcome[T]
	for i := range r.statuses {
		ch := r.statuses[i].Channel
		if r.won && ch == r.winRes.target.channel {
			r.statuses[i].Active = true
			r.statuses[i].RTTMs = r.winRes.rttMs
			r.statuses[i].LastError = ""
		} else if errMsg, ok := r.chanErrs[ch]; ok {
			r.statuses[i].LastError = errMsg
		}
	}

	// Cool down LAN on this PathSignature if LAN timed out or lost to a remote channel on a non-loopback network.
	allLANLoopback := !in.RespectSnapshotForLoopback && allEndpointsLoopback(in.Card.Channels.LAN.Endpoints)
	if r.lanAttempted && ((r.won && r.winRes.target.channel != ChannelLAN) || (!r.won && r.lanFailed)) && snap.PathSignature != "" && !allLANLoopback {
		hc.mu.Lock()
		hc.lanCooldownSig = snap.PathSignature
		hc.mu.Unlock()
	}

	hc.mu.Lock()
	hc.statuses = slices.Clone(r.statuses)
	if r.won {
		hc.connectedSnap = snap
		hc.routing.recordGoodEndpoint(r.winRes.target.channel, r.winRes.target.endpoint)
	}
	hc.mu.Unlock()

	if r.won {
		return HostDialOutcome[T]{
			Conn:     r.winRes.conn,
			Channel:  r.winRes.target.channel,
			Endpoint: r.winRes.target.endpoint,
			RTTMs:    r.winRes.rttMs,
			Statuses: r.statuses,
		}, false, nil
	}
	if r.hardAuthErr != nil {
		return outcome, true, r.hardAuthErr
	}
	if r.firstSoftErr == nil {
		return outcome, false, errors.New("all eligible channels failed")
	}
	return outcome, false, r.firstSoftErr
}

func (hc *HostConnector[T]) DialOnce(ctx context.Context) (outcome HostDialOutcome[T], authHardFailure bool, err error) {
	snap, in, plan, targets, prepErr := hc.prepareDialTargets(ctx)
	if prepErr != nil {
		return outcome, false, prepErr
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	results := make(chan hostDialAttemptResult[T], len(targets))
	var wg sync.WaitGroup
	r := hostDialRaceResult[T]{
		chanErrs: make(map[string]string, len(plan.Candidates)),
		statuses: slices.Clone(plan.Statuses),
	}

	launch := func(t hostDialAttemptTarget) {
		if t.channel == ChannelLAN {
			r.lanAttempted = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			attemptCtx, cancelAttempt := context.WithTimeout(raceCtx, hc.timeoutForChannel(t.channel))
			defer cancelAttempt()
			started := time.Now()
			conn, dErr := hc.cfg.DialEndpoint(attemptCtx, t.channel, t.endpoint)
			if dErr != nil {
				results <- hostDialAttemptResult[T]{target: t, err: dErr}
				return
			}
			rttMs := hc.resolveConnRTT(conn, int(time.Since(started).Milliseconds()))
			select {
			case <-raceCtx.Done():
				if hc.cfg.CloseConn != nil {
					hc.cfg.CloseConn(conn)
				}
				results <- hostDialAttemptResult[T]{target: t, err: raceCtx.Err()}
			default:
				results <- hostDialAttemptResult[T]{
					target: t,
					conn:   conn,
					rttMs:  rttMs,
				}
			}
		}()
	}

	nextIdx := 0
	launch(targets[nextIdx])
	nextIdx++

	var timer *time.Timer
	var timerCh <-chan time.Time
	resetTimer := func() {
		if nextIdx >= len(targets) {
			timerCh = nil
			return
		}
		if timer == nil {
			timer = time.NewTimer(hc.cfg.StaggerDelay)
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(hc.cfg.StaggerDelay)
		}
		timerCh = timer.C
	}
	resetTimer()
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	completed := 0
	for completed < nextIdx || nextIdx < len(targets) {
		select {
		case <-ctx.Done():
			cancelRace()
			wg.Wait()
			return outcome, false, ctx.Err()
		case <-timerCh:
			if nextIdx < len(targets) {
				launch(targets[nextIdx])
				nextIdx++
				resetTimer()
			}
		case res := <-results:
			completed++
			if res.target.channel == ChannelLAN {
				r.lanAttempted = true
			}
			if res.err == nil {
				r.won = true
				r.winRes = res
				cancelRace()
				goto drain
			}
			if res.target.channel == ChannelLAN {
				r.lanFailed = true
			}
			r.chanErrs[res.target.channel] = res.err.Error()
			// An SPKI mismatch on a foreign private LAN IP might be a different host on port 8421;
			// only treat LAN auth/pin errors as host-level AuthFailed if LAN was the only candidate or HTTP 401/403 came from the server.
			if IsAuthOrPinHardError(res.err) {
				isForeignLANCollision := res.target.channel == ChannelLAN &&
					strings.Contains(res.err.Error(), "SPKI fingerprint mismatch") &&
					len(plan.Candidates) > 1
				if !isForeignLANCollision && r.hardAuthErr == nil {
					r.hardAuthErr = fmt.Errorf("%s (%s): %w", res.target.channel, res.target.endpoint, res.err)
				}
			}
			if r.firstSoftErr == nil {
				r.firstSoftErr = fmt.Errorf("%s (%s): %w", res.target.channel, res.target.endpoint, res.err)
			}
			// Advance next staggered channel immediately upon fast failure.
			if nextIdx < len(targets) {
				launch(targets[nextIdx])
				nextIdx++
				resetTimer()
			}
		}
	}

drain:
	go func() {
		wg.Wait()
		close(results)
		for rem := range results {
			if rem.err == nil && hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(rem.conn)
			}
		}
	}()

	return hc.finishDialOutcome(snap, in, plan, r)
}

// Start launches the background state machine for this host.
func (hc *HostConnector[T]) Start(parent context.Context) {
	hc.mu.Lock()
	if hc.started {
		hc.mu.Unlock()
		return
	}
	hc.started = true
	hc.stoppedCh = make(chan struct{})
	stoppedCh := hc.stoppedCh
	hc.mu.Unlock()

	go func() {
		defer close(stoppedCh)
		hc.runLoop(parent)
	}()
}

// Stop halts the background state machine and waits for clean exit.
func (hc *HostConnector[T]) Stop() {
	hc.mu.Lock()
	if !hc.started {
		hc.mu.Unlock()
		return
	}
	hc.started = false
	stoppedCh := hc.stoppedCh
	select {
	case <-hc.stopCh:
	default:
		close(hc.stopCh)
	}
	hc.mu.Unlock()
	if stoppedCh != nil {
		<-stoppedCh
	}
}

func (hc *HostConnector[T]) setState(st HostState, lastErr string) {
	hc.mu.Lock()
	changed := hc.publishedState != st || hc.state != st || hc.lastErr != lastErr
	hc.state = st
	hc.publishedState = st
	hc.lastErr = lastErr
	if st != HostStateConnected {
		hc.activeChannel = ""
		hc.activeEndpoint = ""
		hc.rttMs = 0
		hc.routing.activeRelayed = false
	}
	statusesCopy := slices.Clone(hc.statuses)
	hc.mu.Unlock()
	if changed && hc.cfg.OnStateChanged != nil {
		hc.cfg.OnStateChanged(st, statusesCopy, lastErr)
	}
}

func (hc *HostConnector[T]) enterDormantOffline(ctx context.Context, errStr string) bool {
	hc.setState(HostStateOffline, errStr)
	return hc.waitWake(ctx, 0)
}

func (hc *HostConnector[T]) handleSoftDialFailure(ctx context.Context, err error, backoffIdx int) (nextBackoff int, ok bool) {
	hc.mu.Lock()
	dormant := hc.presence.dormant
	singleShot := hc.presence.singleShot
	if dormant || singleShot || backoffIdx >= len(hc.cfg.Backoffs) {
		hc.presence.dormant = true
		hc.presence.singleShot = false
		if !kongproto.IsDormantPresenceState(hc.presence.state) {
			hc.presence.state = kongproto.NodePresenceOffline
			hc.presence.reason = "timeout"
		}
		if hc.presence.lastSeenMs == 0 {
			hc.presence.lastSeenMs = hc.now().UnixMilli()
		}
		errMsg := err.Error()
		if hc.presence.state == kongproto.NodePresenceStopped || hc.presence.state == kongproto.NodePresenceSleeping {
			errMsg = ""
		}
		hc.mu.Unlock()
		hc.setState(HostStateOffline, errMsg)
		return 0, true
	}
	delay := hc.cfg.Backoffs[backoffIdx]
	hc.mu.Unlock()

	hc.setState(HostStateBackoffWait, err.Error())
	wokeBySignal := hc.waitBackoffOrWake(ctx, delay)
	if ctx.Err() != nil {
		return 0, false
	}
	if wokeBySignal {
		return 0, true
	}
	return backoffIdx + 1, true
}

func (hc *HostConnector[T]) runLoop(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() {
		select {
		case <-ctx.Done():
		case <-hc.stopCh:
			cancel()
		}
	}()

	backoffIdx := 0
	icloudAuthRefreshed := false

	for {
		if ctx.Err() != nil {
			return
		}

		hc.mu.Lock()
		paused := hc.paused
		authFailed := hc.authFailed
		authErr := hc.authErr
		dormant := hc.presence.dormant
		lastErr := hc.lastErr
		hc.mu.Unlock()

		if paused {
			hc.setState(HostStatePaused, "")
			if !hc.waitWake(ctx, 0) {
				return
			}
			backoffIdx = 0
			continue
		}
		if authFailed {
			hc.setState(HostStateAuthFailed, authErr)
			if !hc.waitWake(ctx, 0) {
				return
			}
			backoffIdx = 0
			icloudAuthRefreshed = false
			continue
		}
		if dormant {
			if !hc.enterDormantOffline(ctx, lastErr) {
				return
			}
			backoffIdx = 0
			continue
		}

		snap := hc.currentLocalNet(ctx)
		hc.mu.Lock()
		in := hc.input
		cooldown := hc.lanCooldownSig
		dialGen := hc.authResetGen
		hc.mu.Unlock()
		plan := BuildHostDialPlan(in, snap, cooldown)
		if len(plan.Candidates) == 0 {
			hc.mu.Lock()
			hc.statuses = slices.Clone(plan.Statuses)
			if !snap.HasAnyNetwork {
				hc.presence.offlineDueToLocal = true
			}
			hc.mu.Unlock()
			reason := "no eligible channels enabled"
			if !snap.HasAnyNetwork {
				reason = "waiting for network connection"
			}
			hc.setState(HostStatePaused, reason)
			if !hc.waitWake(ctx, 0) {
				return
			}
			backoffIdx = 0
			continue
		}

		hc.setState(HostStateDialing, "")
		dialCtx, dialCancel := context.WithCancel(ctx)
		hc.mu.Lock()
		hc.presence.dialCancel = dialCancel
		hc.mu.Unlock()
		out, isHardAuth, err := hc.DialOnce(dialCtx)
		dialCancel()
		hc.mu.Lock()
		hc.presence.dialCancel = nil
		dormantAfterDial := hc.presence.dormant
		hc.mu.Unlock()
		if ctx.Err() != nil {
			if err == nil && hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(out.Conn)
			}
			return
		}
		if dormantAfterDial {
			if err == nil && hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(out.Conn)
			}
			backoffIdx = 0
			continue
		}

		if err == nil {
			backoffIdx = 0
			icloudAuthRefreshed = false
			if !hc.handleConnectedDialOutcome(ctx, out, snap) {
				return
			}
			continue
		}

		if isHardAuth {
			hc.handleHardAuthFailure(ctx, dialGen, err, &backoffIdx, &icloudAuthRefreshed)
			continue
		}

		nextIdx, ok := hc.handleSoftDialFailure(ctx, err, backoffIdx)
		if !ok {
			return
		}
		backoffIdx = nextIdx
	}
}

func (hc *HostConnector[T]) handleConnectedDialOutcome(ctx context.Context, out HostDialOutcome[T], snap LocalNetSnapshot) bool {
	nowMs := hc.now().UnixMilli()
	hc.mu.Lock()
	hc.state = HostStateConnected
	hc.publishedState = HostStateConnected
	hc.activeChannel = out.Channel
	hc.activeEndpoint = out.Endpoint
	hc.rttMs = out.RTTMs
	hc.routing.activeRelayed = hc.resolveConnRelayed(out.Conn)
	hc.lastErr = ""
	hc.authFailed = false
	hc.authErr = ""
	hc.presence.state = kongproto.NodePresenceOnline
	hc.presence.reason = ""
	hc.presence.dormant = false
	hc.presence.singleShot = false
	hc.presence.offlineDueToLocal = false
	hc.presence.connectedAtMs = nowMs
	hc.presence.lastSeenMs = nowMs
	if hc.input.Card.Presence.Epoch != "" {
		hc.presence.epoch = hc.input.Card.Presence.Epoch
	}
	hc.mu.Unlock()

	// Drain any stale lost signal before publishing connected session.
	select {
	case <-hc.lostCh:
	default:
	}
	if hc.cfg.OnConnected != nil {
		hc.cfg.OnConnected(out, false)
	}
	hc.maybeTriggerChannelRescue(snap)

	// Connected state: ZERO background polling timers! Wait strictly for disconnect, pause, or stop.
	return hc.waitWhileConnected(ctx)
}

func (hc *HostConnector[T]) handleHardAuthFailure(ctx context.Context, dialGen uint64, err error, backoffIdx *int, icloudAuthRefreshed *bool) {
	hc.mu.Lock()
	credsChanged := hc.authResetGen != dialGen
	hc.mu.Unlock()
	if credsChanged {
		*backoffIdx = 0
		*icloudAuthRefreshed = false
		return
	}
	if strings.EqualFold(hc.cfg.Source, "icloud") && !*icloudAuthRefreshed && hc.cfg.OnRefreshAuth != nil {
		*icloudAuthRefreshed = true
		if refreshedIn, ok := hc.cfg.OnRefreshAuth(ctx); ok {
			hc.UpdateInput(refreshedIn, true)
			return
		}
		hc.mu.Lock()
		credsChanged = hc.authResetGen != dialGen
		hc.mu.Unlock()
		if credsChanged {
			*backoffIdx = 0
			*icloudAuthRefreshed = false
			return
		}
	}
	hc.mu.Lock()
	if hc.authResetGen != dialGen {
		hc.mu.Unlock()
		*backoffIdx = 0
		*icloudAuthRefreshed = false
		return
	}
	hc.authFailed = true
	hc.authErr = err.Error()
	hc.mu.Unlock()
	if hc.cfg.OnAuthFailed != nil {
		hc.cfg.OnAuthFailed(err.Error())
	}
	hc.setState(HostStateAuthFailed, err.Error())
}

func (hc *HostConnector[T]) waitWake(ctx context.Context, _ time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-hc.wakeCh:
		return true
	}
}

func (hc *HostConnector[T]) waitBackoffOrWake(ctx context.Context, d time.Duration) (wokeEarly bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-hc.wakeCh:
		return true
	case <-timer.C:
		return false
	}
}

func (hc *HostConnector[T]) waitWhileConnected(ctx context.Context) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case dErr := <-hc.lostCh:
			errStr := "disconnected"
			if dErr != nil {
				errStr = dErr.Error()
			}
			nowMs := hc.now().UnixMilli()
			hc.mu.Lock()
			hc.state = HostStateIdle
			hc.activeChannel = ""
			hc.activeEndpoint = ""
			hc.rttMs = 0
			hc.routing.activeRelayed = false
			hc.routing.resetRescueProbe()
			if nowMs > hc.presence.lastSeenMs {
				hc.presence.lastSeenMs = nowMs
			}
			if hc.presence.dormant && (hc.presence.state == kongproto.NodePresenceStopped || hc.presence.state == kongproto.NodePresenceSleeping) {
				errStr = ""
				dErr = nil
			}
			hc.lastErr = errStr
			statusesCopy := slices.Clone(hc.statuses)
			hc.mu.Unlock()
			if hc.cfg.OnDisconnected != nil {
				hc.cfg.OnDisconnected(dErr, statusesCopy)
			}
			return true
		case <-hc.wakeCh:
			hc.mu.Lock()
			paused := hc.paused
			dormant := hc.presence.dormant
			pState := hc.presence.state
			statusesCopy := slices.Clone(hc.statuses)
			if dormant && !paused {
				hc.state = HostStateIdle
				hc.activeChannel = ""
				hc.activeEndpoint = ""
				hc.rttMs = 0
				hc.routing.activeRelayed = false
				hc.routing.resetRescueProbe()
				if pState == kongproto.NodePresenceStopped || pState == kongproto.NodePresenceSleeping {
					hc.lastErr = ""
				}
			}
			hc.mu.Unlock()
			if paused {
				if hc.cfg.OnDisconnected != nil {
					hc.cfg.OnDisconnected(errors.New("paused"), nil)
				}
				return true
			}
			if dormant {
				if hc.cfg.OnDisconnected != nil {
					hc.cfg.OnDisconnected(nil, statusesCopy)
				}
				return true
			}
		}
	}
}
