package meshconn

import (
	"kong/internal/kongproto"
	"slices"
	"strings"
)

// PresenceSnapshot returns the current presence state, reason, last-seen timestamp, and dormant flag.
func (hc *HostConnector[T]) PresenceSnapshot() (state kongproto.NodePresenceState, reason string, lastSeenMs int64, dormant bool) {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	return hc.presence.state, hc.presence.reason, hc.presence.lastSeenMs, hc.presence.dormant
}

func hostDialInputChanged(prev, next HostDialInput) bool {
	if prev.SSHEndpoint != next.SSHEndpoint ||
		prev.RelaySecret != next.RelaySecret ||
		prev.AllowSSH != next.AllowSSH ||
		prev.RoutePolicy != next.RoutePolicy ||
		prev.P2PPolicy != next.P2PPolicy ||
		prev.Card.TLSFP != next.Card.TLSFP ||
		!slices.Equal(prev.RawEndpoints, next.RawEndpoints) ||
		!slices.Equal(prev.Card.AllEndpoints(), next.Card.AllEndpoints()) {
		return true
	}
	return false
}

// UpdateInput updates the target host's NodeCard / credentials and optionally clears AuthFailed.
// Dormant connectors stay silent unless credentials/endpoints/auth changed or the peer
// advertised a fresh online epoch or newer heartbeat.
func (hc *HostConnector[T]) UpdateInput(in HostDialInput, resetAuth bool) {
	norm := NormalizeHostDialInput(in)
	nextState, nextSeenMs, nextReason := norm.Card.EffectivePresence(hc.now())
	nextEpoch := strings.TrimSpace(norm.Card.Presence.Epoch)
	nextCardState := norm.Card.Presence.State

	var shouldWake bool
	var notifyOfflineChange bool
	var triggerLANProbe bool
	var offlineStatuses []ChannelStatus
	var offlineLastErr string

	hc.mu.Lock()
	prevInput := hc.input
	prevState := hc.presence.state
	prevCardState := hc.presence.cardState
	prevEpoch := hc.presence.epoch
	prevSeenMs := hc.presence.lastSeenMs
	wasDormant := hc.presence.dormant
	authCleared := resetAuth && hc.authFailed
	policyChanged := prevInput.RoutePolicy != norm.RoutePolicy || prevInput.P2PPolicy != norm.P2PPolicy
	prevRoutePolicy := prevInput.RoutePolicy
	prevP2PPolicy := prevInput.P2PPolicy

	hc.input = norm
	if resetAuth {
		hc.authFailed = false
		hc.authErr = ""
		hc.authResetGen++
	}
	credsOrEndpointsChanged := hostDialInputChanged(prevInput, norm)
	lanEndpointsAdded := norm.Card.Channels.LAN.Enabled && len(norm.Card.Channels.LAN.Endpoints) > 0 &&
		(!prevInput.Card.Channels.LAN.Enabled || !slices.Equal(prevInput.Card.Channels.LAN.Endpoints, norm.Card.Channels.LAN.Endpoints))
	if hc.state == HostStateConnected && hc.activeChannel != ChannelLAN && hc.activeChannel != ChannelSSH &&
		norm.RoutePolicy.FixedChannel() == "" && lanEndpointsAdded {
		hc.lanCooldownSig = ""
		hc.connectedSnap.HasLAN = false
		enableLANStatus(&hc.statuses)
		triggerLANProbe = true
	}

	switch {
	case kongproto.IsDormantPresenceState(nextState):
		changedMeta := hc.presence.state != nextState || hc.presence.reason != nextReason || nextSeenMs > prevSeenMs
		hc.presence.state = nextState
		hc.presence.cardState = nextCardState
		hc.presence.reason = nextReason
		if nextSeenMs > hc.presence.lastSeenMs {
			hc.presence.lastSeenMs = nextSeenMs
		}
		if nextEpoch != "" {
			hc.presence.epoch = nextEpoch
		}
		if hc.state != HostStateConnected {
			hc.presence.dormant = true
			hc.presence.singleShot = false
			if hc.presence.dialCancel != nil {
				hc.presence.dialCancel()
			}
			if hc.state == HostStateOffline {
				notifyOfflineChange = changedMeta
				offlineStatuses = slices.Clone(hc.statuses)
				offlineLastErr = hc.lastErr
			} else if hc.state != HostStatePaused && hc.state != HostStateAuthFailed {
				shouldWake = true
			}
		} else if (nextState == kongproto.NodePresenceStopped || nextState == kongproto.NodePresenceSleeping) &&
			norm.Card.Presence.StateChangedMs > hc.presence.connectedAtMs {
			hc.presence.dormant = true
			hc.presence.singleShot = false
			hc.lastErr = ""
			shouldWake = true
		}

	case nextState == kongproto.NodePresenceOnline:
		newEpoch := nextEpoch != "" && prevEpoch != "" && nextEpoch != prevEpoch
		firstEpochAfterDormant := nextEpoch != "" && prevEpoch == "" && wasDormant
		freshHeartbeat := norm.Card.Presence.HeartbeatAtMs > prevSeenMs
		flippedToOnline := kongproto.IsDormantPresenceState(prevCardState) || prevCardState == kongproto.NodePresenceRestarting
		hc.presence.cardState = nextCardState
		if nextSeenMs > hc.presence.lastSeenMs {
			hc.presence.lastSeenMs = nextSeenMs
		}
		if nextEpoch != "" {
			hc.presence.epoch = nextEpoch
		}
		if !wasDormant || authCleared || credsOrEndpointsChanged || newEpoch || firstEpochAfterDormant || freshHeartbeat || flippedToOnline {
			hc.presence.state = kongproto.NodePresenceOnline
			hc.presence.reason = ""
			hc.presence.dormant = false
			hc.presence.singleShot = false
			if credsOrEndpointsChanged || newEpoch || flippedToOnline {
				hc.lanCooldownSig = ""
			}
			shouldWake = true
		}

	case nextState == kongproto.NodePresenceRestarting:
		hc.presence.state = kongproto.NodePresenceRestarting
		hc.presence.cardState = nextCardState
		hc.presence.reason = nextReason
		if nextSeenMs > hc.presence.lastSeenMs {
			hc.presence.lastSeenMs = nextSeenMs
		}
		if nextEpoch != "" {
			hc.presence.epoch = nextEpoch
		}
		hc.presence.dormant = false
		hc.presence.singleShot = false
		shouldWake = true

	default:
		hc.presence.cardState = nextCardState
		if nextSeenMs > hc.presence.lastSeenMs {
			hc.presence.lastSeenMs = nextSeenMs
		}
		if nextEpoch != "" {
			hc.presence.epoch = nextEpoch
		}
		if !wasDormant || authCleared || credsOrEndpointsChanged {
			if kongproto.IsDormantPresenceState(prevState) {
				hc.presence.state = kongproto.NodePresenceUnknown
				hc.presence.reason = ""
			}
			hc.presence.dormant = false
			hc.presence.singleShot = false
			shouldWake = true
		}
	}
	hc.mu.Unlock()

	if notifyOfflineChange && hc.cfg.OnStateChanged != nil {
		hc.cfg.OnStateChanged(HostStateOffline, offlineStatuses, offlineLastErr)
	}
	if triggerLANProbe {
		hc.NotifyNetworkChanged()
	}
	if shouldWake {
		hc.signalWake()
	}
	if policyChanged {
		hc.applyRoutePolicyChange(prevRoutePolicy, prevP2PPolicy, norm.RoutePolicy, norm.P2PPolicy)
	}
}

func enableLANStatus(statuses *[]ChannelStatus) {
	if statuses == nil {
		return
	}
	for i := range *statuses {
		if (*statuses)[i].Channel == ChannelLAN {
			(*statuses)[i].Enabled = true
			(*statuses)[i].Eligible = true
			(*statuses)[i].SkippedReason = ""
			(*statuses)[i].LastError = ""
			return
		}
	}
	*statuses = append(*statuses, ChannelStatus{
		Channel:  ChannelLAN,
		Enabled:  true,
		Eligible: true,
	})
}

// NotifyRemotePresence applies a live presence signal (such as server_stopping,
// server_presence_changed, or CloudKit push) to the connector.
func (hc *HostConnector[T]) NotifyRemotePresence(state kongproto.NodePresenceState, reason, epoch string, changedAtMs int64) {
	if hc == nil {
		return
	}
	normState := kongproto.NormalizeNodePresenceState(state)
	cleanReason := strings.TrimSpace(reason)
	cleanEpoch := strings.TrimSpace(epoch)

	hc.mu.Lock()
	if changedAtMs > hc.presence.lastSeenMs {
		hc.presence.lastSeenMs = changedAtMs
	}
	if cleanEpoch != "" {
		hc.presence.epoch = cleanEpoch
	}
	switch {
	case kongproto.IsDormantPresenceState(normState):
		hc.presence.state = normState
		hc.presence.cardState = normState
		hc.presence.reason = cleanReason
		hc.presence.dormant = true
		hc.presence.singleShot = false
		if normState == kongproto.NodePresenceStopped || normState == kongproto.NodePresenceSleeping {
			hc.lastErr = ""
		}
		if hc.presence.dialCancel != nil {
			hc.presence.dialCancel()
		}
		alreadyParked := hc.state == HostStateOffline
		statusesCopy := slices.Clone(hc.statuses)
		lastErr := hc.lastErr
		hc.mu.Unlock()
		if alreadyParked {
			if hc.cfg.OnStateChanged != nil {
				hc.cfg.OnStateChanged(HostStateOffline, statusesCopy, lastErr)
			}
			return
		}
		hc.signalWake()

	case normState == kongproto.NodePresenceRestarting:
		hc.presence.state = kongproto.NodePresenceRestarting
		hc.presence.cardState = kongproto.NodePresenceRestarting
		hc.presence.reason = cleanReason
		hc.presence.dormant = false
		hc.presence.singleShot = false
		shouldWake := hc.state == HostStateOffline || hc.state == HostStateBackoffWait
		hc.mu.Unlock()
		if shouldWake {
			hc.signalWake()
		}

	case normState == kongproto.NodePresenceOnline:
		shouldWake := !hc.paused && !hc.authFailed && hc.state != HostStateConnected
		if shouldWake {
			hc.presence.state = kongproto.NodePresenceOnline
			hc.presence.cardState = kongproto.NodePresenceOnline
			hc.presence.reason = ""
			hc.presence.dormant = false
			hc.presence.singleShot = false
			hc.lanCooldownSig = ""
		}
		hc.mu.Unlock()
		if shouldWake {
			hc.signalWake()
		}

	default:
		hc.mu.Unlock()
	}
}

// WakeFromPeerSignal wakes a dormant or backing-off connector when an authoritative
// peer-online event arrives (inbound peer connection, Tailscale online edge, or CloudKit push).
func (hc *HostConnector[T]) WakeFromPeerSignal(epoch string) {
	if hc == nil {
		return
	}
	cleanEpoch := strings.TrimSpace(epoch)
	hc.mu.Lock()
	if cleanEpoch != "" {
		hc.presence.epoch = cleanEpoch
	}
	shouldWake := !hc.paused && !hc.authFailed && hc.state != HostStateConnected
	if shouldWake {
		hc.presence.state = kongproto.NodePresenceOnline
		hc.presence.cardState = kongproto.NodePresenceOnline
		hc.presence.reason = ""
		hc.presence.dormant = false
		hc.presence.singleShot = false
		hc.lanCooldownSig = ""
	}
	hc.mu.Unlock()
	if shouldWake {
		hc.signalWake()
	}
}

// ProbeOnceIfOffline triggers one non-looping probe for an offline peer whose
// liveness is uncertain (skipping explicitly stopped or sleeping hosts).
func (hc *HostConnector[T]) ProbeOnceIfOffline() {
	if hc == nil {
		return
	}
	hc.mu.Lock()
	if hc.paused || hc.authFailed || hc.state == HostStateConnected || hc.state == HostStateDialing {
		hc.mu.Unlock()
		return
	}
	if hc.presence.state == kongproto.NodePresenceStopped || hc.presence.state == kongproto.NodePresenceSleeping {
		hc.mu.Unlock()
		return
	}
	hc.presence.dormant = false
	hc.presence.singleShot = true
	hc.mu.Unlock()
	hc.signalWake()
}

// TriggerReconnect clears cooldowns/auth circuit-breaker and triggers an immediate dial attempt.
func (hc *HostConnector[T]) TriggerReconnect() {
	hc.mu.Lock()
	hc.authFailed = false
	hc.authErr = ""
	hc.lanCooldownSig = ""
	hc.routing.resetRescueProbe()
	hc.authResetGen++
	hc.presence.dormant = false
	hc.presence.singleShot = false
	if kongproto.IsDormantPresenceState(hc.presence.state) {
		hc.presence.state = kongproto.NodePresenceUnknown
		hc.presence.reason = ""
	}
	hc.mu.Unlock()
	hc.signalWake()
}

// WakeIfDisconnected wakes a backoff, offline, or idle connector immediately without
// clearing latched auth failures or interrupting an already-connected session.
func (hc *HostConnector[T]) WakeIfDisconnected() {
	hc.mu.Lock()
	shouldWake := hc.state != HostStateConnected && !hc.paused && !hc.authFailed
	if shouldWake {
		hc.presence.dormant = false
		hc.presence.singleShot = false
		hc.presence.state = kongproto.NodePresenceOnline
		hc.presence.reason = ""
		hc.lanCooldownSig = ""
	}
	hc.mu.Unlock()
	if shouldWake {
		hc.signalWake()
	}
}
