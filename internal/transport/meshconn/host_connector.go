package meshconn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"net"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Channel identifiers used across NodeCard, HostConnector, and UI status views.
const (
	ChannelLAN       = "lan"
	ChannelTailscale = "tailscale"
	ChannelP2P       = "p2p"
	ChannelRelay     = "relay"
	ChannelSSH       = "ssh"
)

// ChannelSkipReason explains why Pre-Dial Filter excluded a channel with zero packets sent.
const (
	SkipDisabledOnPeer     = "disabled_on_peer"
	SkipNoLocalLAN         = "no_local_lan"
	SkipLANPathCooldown    = "lan_path_cooldown"
	SkipLocalTailscaleOff  = "local_tailscale_off"
	SkipMissingRelaySecret = "missing_relay_secret"
	SkipClientUnsupported  = "client_unsupported"
	SkipNoNetwork          = "no_network"
	SkipFixedOtherChannel  = "fixed_other_channel"
)

// HostState represents the disciplined reconnect state of a HostConnector.
type HostState string

const (
	HostStateIdle        HostState = "idle"
	HostStatePaused      HostState = "paused"
	HostStateDialing     HostState = "dialing"
	HostStateConnected   HostState = "connected"
	HostStateBackoffWait HostState = "backoff_wait"
	HostStateOffline     HostState = "offline"
	HostStateAuthFailed  HostState = "auth_failed"
)

// HostBackoffSchedule defines the finite recovery ladder for soft dial failures
// before parking in HostStateOffline with zero background timers.
var HostBackoffSchedule = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
}

// LocalNetSnapshot summarizes the local machine's current network interfaces without polling.
type LocalNetSnapshot struct {
	HasAnyNetwork  bool   `json:"has_any_network"`
	HasLAN         bool   `json:"has_lan"`
	TailscaleReady bool   `json:"tailscale_ready"`
	PathSignature  string `json:"path_signature"`
}

// ChannelStatus reports the pre-dial eligibility and most recent dial outcome of one channel.
type ChannelStatus struct {
	Channel       string `json:"channel"`
	Enabled       bool   `json:"enabled"`
	Eligible      bool   `json:"eligible"`
	SkippedReason string `json:"skipped_reason,omitempty"`
	Active        bool   `json:"active,omitempty"`
	RTTMs         int    `json:"rtt_ms,omitempty"`
	LastError     string `json:"last_error,omitempty"`
}

// ChannelCandidate is an eligible channel ready for staggered intra-host dialing.
type ChannelCandidate struct {
	Channel   string
	Endpoints []string
}

// HostDialInput describes everything needed to plan and dial a single target Kong Server.
type HostDialInput struct {
	Card                       kongproto.NodeCard
	RawEndpoints               []string
	SSHEndpoint                string
	RelaySecret                string
	AllowSSH                   bool
	RespectSnapshotForLoopback bool
	RoutePolicy                kongproto.HostRoutePolicy
	P2PPolicy                  kongproto.HostP2PPolicy
}

// HostDialPlan contains the filtered candidate channels and full per-channel status table.
type HostDialPlan struct {
	Snapshot   LocalNetSnapshot
	Candidates []ChannelCandidate
	Statuses   []ChannelStatus
}

var (
	_, localNetCGNATNet, _  = net.ParseCIDR("100.64.0.0/10")
	_, localNetTSIPv6Net, _ = net.ParseCIDR("fd7a:115c:a1e0::/48")
)

// isVirtualBridgeIPv4 excludes host-only VM/container subnets that cannot be
// routed from other machines (Apple Virtualization 192.168.64.0/24 and
// Docker Desktop / OrbStack / Lima 192.168.65.0/24).
func IsVirtualBridgeIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 192 && ip4[1] == 168 && (ip4[2] == 64 || ip4[2] == 65)
}

func classifyLocalNetAddr(ifaceName string, ip net.IP) (isTailscale, isLAN bool) {
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false, false
	}
	name := strings.ToLower(strings.TrimSpace(ifaceName))
	isCellular := strings.HasPrefix(name, "pdp_ip") || strings.HasPrefix(name, "rmnet") || strings.HasPrefix(name, "wwan")
	isTunnel := strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tun") ||
		strings.HasPrefix(name, "tap") || strings.HasPrefix(name, "wg") ||
		strings.HasPrefix(name, "tailscale") || strings.HasPrefix(name, "ipsec") || strings.HasPrefix(name, "ppp")
	if v4 := ip.To4(); v4 != nil {
		if localNetCGNATNet != nil && localNetCGNATNet.Contains(v4) {
			return isTunnel && !isCellular, false
		}
		if !isCellular && !isTunnel && !kongproto.IsVirtualOrNonLANInterface(ifaceName) && v4.IsPrivate() && !IsVirtualBridgeIPv4(v4) {
			return false, true
		}
		return false, false
	}
	if localNetTSIPv6Net != nil && localNetTSIPv6Net.Contains(ip) && !isCellular {
		return true, false
	}
	return false, false
}

// DetectLocalNetSnapshot inspects active OS network interfaces in pure Go.
func DetectLocalNetSnapshot() LocalNetSnapshot {
	ifaces, err := net.Interfaces()
	if err != nil {
		return LocalNetSnapshot{PathSignature: "sig:unknown"}
	}
	var parts []string
	var hasAny, hasLAN, tsReady bool

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(iface.Name))

		addrs, aErr := iface.Addrs()
		if aErr != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
				continue
			}
			isTS, isL := classifyLocalNetAddr(iface.Name, ip)
			if isTS {
				tsReady = true
			}
			if isL {
				hasLAN = true
			}
			if v4 := ip.To4(); v4 != nil {
				hasAny = true
				parts = append(parts, fmt.Sprintf("%s=%d.%d.%d", name, v4[0], v4[1], v4[2]))
				continue
			}
			hasAny = true
			parts = append(parts, name+"="+ip.String())
		}
	}
	if len(parts) == 0 {
		return LocalNetSnapshot{PathSignature: "sig:offline"}
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return LocalNetSnapshot{
		HasAnyNetwork:  hasAny,
		HasLAN:         hasLAN,
		TailscaleReady: tsReady,
		PathSignature:  "sig:" + hex.EncodeToString(sum[:6]),
	}
}

func isLoopbackEndpointAddr(ep string) bool {
	clean := strings.TrimSpace(ep)
	if strings.HasPrefix(clean, "unix://") {
		return true
	}
	for _, prefix := range []string{"tcp://", "http://", "https://", "ws://", "wss://"} {
		if strings.HasPrefix(clean, prefix) {
			u, err := url.Parse(clean)
			if err != nil {
				return false
			}
			h := strings.ToLower(u.Hostname())
			return h == "127.0.0.1" || h == "localhost" || h == "::1"
		}
	}
	return false
}

func allEndpointsLoopback(eps []string) bool {
	if len(eps) == 0 {
		return false
	}
	for _, ep := range eps {
		if !isLoopbackEndpointAddr(ep) {
			return false
		}
	}
	return true
}

// NormalizeHostDialInput populates Card channels from RawEndpoints if Card has not been hydrated yet.
func NormalizeHostDialInput(in HostDialInput) HostDialInput {
	out := in
	card := out.Card.Normalized()
	hasAnyCardChan := card.Channels.LAN.Enabled || card.Channels.Tailscale.Enabled || card.Channels.P2P.Enabled || card.Channels.Relay.Enabled
	if !hasAnyCardChan && len(out.RawEndpoints) > 0 {
		rec := kongproto.HostRecord{
			HostID:         card.HostID,
			Label:          card.Label,
			TLSFingerprint: card.TLSFP,
			Endpoints:      slices.Clone(out.RawEndpoints),
			RelayURL:       out.RelaySecret,
		}
		synthesized := kongproto.NodeCardFromHostRecord(rec)
		card.Channels = synthesized.Channels
	}
	if out.SSHEndpoint == "" {
		for _, ep := range out.RawEndpoints {
			if clean := strings.TrimSpace(ep); strings.HasPrefix(clean, "ssh://") {
				out.SSHEndpoint = clean
				break
			}
		}
	}
	out.RoutePolicy = kongproto.NormalizeHostRoutePolicy(out.RoutePolicy)
	out.P2PPolicy = kongproto.NormalizeHostP2PPolicy(out.P2PPolicy)
	out.Card = card
	return out
}

// BuildHostDialPlan applies the Pre-Dial Filter so disabled, locally unavailable,
// or path-cooled-down channels never emit a single packet.
func BuildHostDialPlan(rawIn HostDialInput, snap LocalNetSnapshot, lanCooldownSig string) HostDialPlan {
	in := NormalizeHostDialInput(rawIn)
	card := in.Card
	plan := HostDialPlan{Snapshot: snap}
	fixedChannel := in.RoutePolicy.FixedChannel()

	// Optional SSH channel (desktop/kongd server outbound only).
	if sshEP := strings.TrimSpace(in.SSHEndpoint); sshEP != "" {
		st := ChannelStatus{Channel: ChannelSSH, Enabled: true}
		loopbackSSH := !in.RespectSnapshotForLoopback && isLoopbackEndpointAddr(sshEP)
		switch {
		case !in.AllowSSH:
			st.SkippedReason = SkipClientUnsupported
		case !snap.HasAnyNetwork && !loopbackSSH:
			st.SkippedReason = SkipNoNetwork
		default:
			st.Eligible = true
			plan.Candidates = append(plan.Candidates, ChannelCandidate{
				Channel:   ChannelSSH,
				Endpoints: []string{sshEP},
			})
		}
		plan.Statuses = append(plan.Statuses, st)
	}

	// 1. LAN channel
	{
		eps := cleanNonEmptyEndpoints(card.Channels.LAN.Endpoints)
		enabled := card.Channels.LAN.Enabled && len(eps) > 0
		st := ChannelStatus{Channel: ChannelLAN, Enabled: enabled}
		loopbackLAN := !in.RespectSnapshotForLoopback && allEndpointsLoopback(eps)
		switch {
		case !enabled:
			st.SkippedReason = SkipDisabledOnPeer
		case !snap.HasAnyNetwork && !loopbackLAN:
			st.SkippedReason = SkipNoNetwork
		case !snap.HasLAN && !loopbackLAN:
			st.SkippedReason = SkipNoLocalLAN
		case fixedChannel != ChannelLAN && lanCooldownSig != "" && snap.PathSignature != "" && lanCooldownSig == snap.PathSignature && !loopbackLAN:
			st.SkippedReason = SkipLANPathCooldown
		default:
			st.Eligible = true
			plan.Candidates = append(plan.Candidates, ChannelCandidate{
				Channel:   ChannelLAN,
				Endpoints: eps,
			})
		}
		plan.Statuses = append(plan.Statuses, st)
	}

	// 2. Tailscale channel
	{
		eps := cleanNonEmptyEndpoints(card.Channels.Tailscale.Endpoints)
		enabled := card.Channels.Tailscale.Enabled && len(eps) > 0
		st := ChannelStatus{Channel: ChannelTailscale, Enabled: enabled}
		switch {
		case !enabled:
			st.SkippedReason = SkipDisabledOnPeer
		case !snap.TailscaleReady:
			st.SkippedReason = SkipLocalTailscaleOff
		default:
			st.Eligible = true
			plan.Candidates = append(plan.Candidates, ChannelCandidate{
				Channel:   ChannelTailscale,
				Endpoints: eps,
			})
		}
		plan.Statuses = append(plan.Statuses, st)
	}

	// 3. P2P (Iroh QUIC) channel
	{
		epID := strings.ToLower(strings.TrimSpace(card.Channels.P2P.EndpointID))
		enabled := card.Channels.P2P.Enabled && kongproto.IsIrohEndpointID(epID)
		st := ChannelStatus{Channel: ChannelP2P, Enabled: enabled}
		switch {
		case !enabled:
			st.SkippedReason = SkipDisabledOnPeer
		case !snap.HasAnyNetwork:
			st.SkippedReason = SkipNoNetwork
		default:
			st.Eligible = true
			plan.Candidates = append(plan.Candidates, ChannelCandidate{
				Channel:   ChannelP2P,
				Endpoints: []string{"p2p://" + epID},
			})
		}
		plan.Statuses = append(plan.Statuses, st)
	}

	// 4. Relay channel
	{
		relayEP := strings.TrimSpace(card.Channels.Relay.Endpoint)
		if relayEP == "" && card.Channels.Relay.Enabled && strings.TrimSpace(card.HostID) != "" {
			relayEP = "relay://" + strings.TrimSpace(card.HostID)
		}
		enabled := card.Channels.Relay.Enabled && relayEP != ""
		st := ChannelStatus{Channel: ChannelRelay, Enabled: enabled}
		switch {
		case !enabled:
			st.SkippedReason = SkipDisabledOnPeer
		case strings.TrimSpace(in.RelaySecret) == "":
			st.SkippedReason = SkipMissingRelaySecret
		case !snap.HasAnyNetwork:
			st.SkippedReason = SkipNoNetwork
		default:
			st.Eligible = true
			plan.Candidates = append(plan.Candidates, ChannelCandidate{
				Channel:   ChannelRelay,
				Endpoints: []string{relayEP},
			})
		}
		plan.Statuses = append(plan.Statuses, st)
	}

	if fixedChannel != "" {
		filtered := plan.Candidates[:0]
		for _, cand := range plan.Candidates {
			if cand.Channel == fixedChannel {
				filtered = append(filtered, cand)
			}
		}
		plan.Candidates = filtered
		for i := range plan.Statuses {
			if plan.Statuses[i].Channel == fixedChannel || !plan.Statuses[i].Enabled || !plan.Statuses[i].Eligible {
				continue
			}
			plan.Statuses[i].Eligible = false
			plan.Statuses[i].SkippedReason = SkipFixedOtherChannel
			plan.Statuses[i].LastError = ""
		}
	}

	return plan
}

func cleanNonEmptyEndpoints(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		ep := strings.TrimSpace(raw)
		if ep == "" {
			continue
		}
		if _, dup := seen[ep]; !dup {
			seen[ep] = struct{}{}
			out = append(out, ep)
		}
	}
	return out
}

// IsAuthOrPinHardError reports whether err is a deterministic authentication rejection
// (HTTP 401/403) or TLS SPKI certificate fingerprint mismatch that must trip the circuit
// breaker instead of entering blind retry loops.
func IsAuthOrPinHardError(err error) bool {
	if err == nil {
		return false
	}
	var wsErr interface{ HTTPStatus() int }
	if errors.As(err, &wsErr) && (wsErr.HTTPStatus() == 401 || wsErr.HTTPStatus() == 403) {
		return true
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && (apiErr.Status == 401 || apiErr.Status == 403) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "SPKI fingerprint mismatch") ||
		strings.Contains(msg, "presented no TLS certificate") ||
		strings.Contains(msg, "HTTP 401") ||
		strings.Contains(msg, "HTTP 403")
}

// HostDialOutcome describes a winning channel connection established by HostConnector.
type HostDialOutcome[T any] struct {
	Conn     T
	Channel  string
	Endpoint string
	RTTMs    int
	Statuses []ChannelStatus
}

// HostConnectorConfig configures a disciplined single-host multi-channel connector.
type HostConnectorConfig[T any] struct {
	InitialInput   HostDialInput
	Source         string // "icloud" | "paired" | "ssh"
	StaggerDelay   time.Duration
	DirectTimeout  time.Duration
	OverlayTimeout time.Duration
	SSHTimeout     time.Duration
	Backoffs       []time.Duration

	LocalNet       func(ctx context.Context) LocalNetSnapshot
	Now            func() time.Time
	DialEndpoint   func(ctx context.Context, channel, endpoint string) (T, error)
	MeasureRTT     func(conn T) (rttMs int, ok bool)
	IsRelayedConn  func(conn T) bool
	CloseConn      func(T)
	OnConnected    func(outcome HostDialOutcome[T], upgraded bool)
	OnDisconnected func(err error, statuses []ChannelStatus)
	OnStateChanged func(state HostState, statuses []ChannelStatus, lastErr string)
	OnRefreshAuth  func(ctx context.Context) (HostDialInput, bool)
	OnAuthFailed   func(authErr string)
}

type hostPresenceState struct {
	state             kongproto.NodePresenceState
	cardState         kongproto.NodePresenceState
	reason            string
	epoch             string
	lastSeenMs        int64
	connectedAtMs     int64
	dormant           bool
	singleShot        bool
	offlineDueToLocal bool
	dialCancel        context.CancelFunc
}

// HostConnector manages channel filtering, staggered dialing, foreign-LAN cooldown,
// hard-error circuit breaking, Wi-Fi LAN upgrade, and event-driven reconnects for 1 host.
type HostConnector[T any] struct {
	cfg HostConnectorConfig[T]

	mu             sync.Mutex
	input          HostDialInput
	authResetGen   uint64
	state          HostState
	publishedState HostState
	paused         bool
	authFailed     bool
	authErr        string
	lastErr        string
	activeChannel  string
	activeEndpoint string
	rttMs          int
	connectedSnap  LocalNetSnapshot
	lanCooldownSig string
	statuses       []ChannelStatus
	upgradeRunning bool
	routing        hostConnectorRoutingState
	presence       hostPresenceState

	wakeCh    chan struct{}
	lostCh    chan error
	stopCh    chan struct{}
	stoppedCh chan struct{}
	started   bool
}

// NewHostConnector creates a HostConnector for a single target host.
// SetInitialAuthFailure marks a newly constructed connector as auth-failed
// before Start() runs so persisted auth failures stay paused until refreshed.
func (c *HostConnector[T]) SetInitialAuthFailure(authErr string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.authFailed = true
	c.authErr = authErr
	c.mu.Unlock()
}

func NewHostConnector[T any](cfg HostConnectorConfig[T]) *HostConnector[T] {
	if cfg.StaggerDelay <= 0 {
		cfg.StaggerDelay = 250 * time.Millisecond
	}
	if cfg.DirectTimeout <= 0 {
		cfg.DirectTimeout = 4 * time.Second
	}
	if cfg.OverlayTimeout <= 0 {
		cfg.OverlayTimeout = 12 * time.Second
	}
	if cfg.SSHTimeout <= 0 {
		cfg.SSHTimeout = 15 * time.Second
	}
	if len(cfg.Backoffs) == 0 {
		cfg.Backoffs = HostBackoffSchedule
	}
	norm := NormalizeHostDialInput(cfg.InitialInput)
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	effState, lastSeenMs, reason := norm.Card.EffectivePresence(nowFn())
	initState := HostStateIdle
	dormant := kongproto.IsDormantPresenceState(effState)
	if dormant {
		initState = HostStateOffline
	}
	return &HostConnector[T]{
		cfg:   cfg,
		input: norm,
		state: initState,
		presence: hostPresenceState{
			state:      effState,
			cardState:  norm.Card.Presence.State,
			reason:     reason,
			epoch:      norm.Card.Presence.Epoch,
			lastSeenMs: lastSeenMs,
			dormant:    dormant,
		},
		wakeCh: make(chan struct{}, 1),
		lostCh: make(chan error, 1),
		stopCh: make(chan struct{}),
	}
}

func (hc *HostConnector[T]) now() time.Time {
	if hc != nil && hc.cfg.Now != nil {
		return hc.cfg.Now()
	}
	return time.Now()
}

func (hc *HostConnector[T]) currentLocalNet(ctx context.Context) LocalNetSnapshot {
	if hc.cfg.LocalNet != nil {
		return hc.cfg.LocalNet(ctx)
	}
	return DetectLocalNetSnapshot()
}

func (hc *HostConnector[T]) timeoutForChannel(ch string) time.Duration {
	switch ch {
	case ChannelSSH:
		return hc.cfg.SSHTimeout
	case ChannelTailscale, ChannelP2P, ChannelRelay:
		return hc.cfg.OverlayTimeout
	default:
		return hc.cfg.DirectTimeout
	}
}

func (hc *HostConnector[T]) signalWake() {
	select {
	case hc.wakeCh <- struct{}{}:
	default:
	}
}

// Snapshot returns the current state and per-channel health statuses.
func (hc *HostConnector[T]) Snapshot() (state HostState, activeChannel, activeEndpoint string, rttMs int, authFailed bool, authErr, lastErr string, statuses []ChannelStatus) {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	return hc.state, hc.activeChannel, hc.activeEndpoint, hc.rttMs, hc.authFailed, hc.authErr, hc.lastErr, slices.Clone(hc.statuses)
}

// SetPaused pauses all timers and dials (e.g. mobile background suspend or disabled host)
// or resumes immediately when unpaused.
func (hc *HostConnector[T]) SetPaused(paused bool) {
	hc.mu.Lock()
	if hc.paused == paused {
		hc.mu.Unlock()
		return
	}
	hc.paused = paused
	hc.mu.Unlock()
	hc.signalWake()
}

// NotifySessionLost informs the connector that the active control session dropped.
func (hc *HostConnector[T]) NotifySessionLost(err error) {
	select {
	case hc.lostCh <- err:
	default:
	}
}

// NotifyNetworkChanged reacts to OS interface or tailnet state changes: clears stale
// foreign-LAN cooldowns, refreshes cached channel eligibility statuses, wakes backoff/paused
// waits immediately, or probes a one-shot LAN / Tailscale upgrade if a better path became ready.
func (hc *HostConnector[T]) NotifyNetworkChanged() {
	snap := hc.currentLocalNet(context.Background())
	hc.mu.Lock()
	if hc.lanCooldownSig != "" && snap.PathSignature != hc.lanCooldownSig {
		hc.lanCooldownSig = ""
	}
	if snap.PathSignature != "" && hc.connectedSnap.PathSignature != "" && snap.PathSignature != hc.connectedSnap.PathSignature {
		hc.routing.resetRescueProbe()
	}
	statusesChanged := false
	if hc.state == HostStateConnected {
		for i := range hc.statuses {
			if hc.statuses[i].Channel != ChannelTailscale || !hc.statuses[i].Enabled {
				continue
			}
			if snap.TailscaleReady && hc.statuses[i].SkippedReason == SkipLocalTailscaleOff {
				hc.statuses[i].Eligible = true
				hc.statuses[i].SkippedReason = ""
				statusesChanged = true
			} else if !snap.TailscaleReady && hc.activeChannel != ChannelTailscale && hc.statuses[i].SkippedReason != SkipLocalTailscaleOff {
				hc.statuses[i].Eligible = false
				hc.statuses[i].SkippedReason = SkipLocalTailscaleOff
				hc.statuses[i].LastError = ""
				statusesChanged = true
			}
		}
	}
	shouldProbeLAN := hc.state == HostStateConnected &&
		!hc.paused &&
		!hc.upgradeRunning &&
		hc.input.RoutePolicy.FixedChannel() == "" &&
		hc.activeChannel != ChannelLAN &&
		hc.activeChannel != ChannelSSH &&
		hc.input.Card.Channels.LAN.Enabled &&
		len(hc.input.Card.Channels.LAN.Endpoints) > 0 &&
		snap.HasLAN &&
		(!hc.connectedSnap.HasLAN || hc.connectedSnap.PathSignature != snap.PathSignature) &&
		(hc.lanCooldownSig == "" || hc.lanCooldownSig != snap.PathSignature)
	shouldProbeTailscale := !shouldProbeLAN &&
		hc.state == HostStateConnected &&
		!hc.paused &&
		!hc.upgradeRunning &&
		hc.input.RoutePolicy.FixedChannel() == "" &&
		hc.activeChannel != ChannelLAN &&
		hc.activeChannel != ChannelSSH &&
		hc.activeChannel != ChannelTailscale &&
		hc.input.Card.Channels.Tailscale.Enabled &&
		len(hc.input.Card.Channels.Tailscale.Endpoints) > 0 &&
		snap.TailscaleReady &&
		!hc.connectedSnap.TailscaleReady
	if shouldProbeLAN {
		hc.upgradeRunning = true
		inputCopy := hc.input
		statusesCopy := slices.Clone(hc.statuses)
		lastErr := hc.lastErr
		hc.mu.Unlock()
		if statusesChanged && hc.cfg.OnStateChanged != nil {
			hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
		}
		go hc.probeLANUpgrade(inputCopy, snap)
		return
	}
	if shouldProbeTailscale {
		hc.upgradeRunning = true
		hc.connectedSnap.TailscaleReady = true
		inputCopy := hc.input
		statusesCopy := slices.Clone(hc.statuses)
		lastErr := hc.lastErr
		hc.mu.Unlock()
		if statusesChanged && hc.cfg.OnStateChanged != nil {
			hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
		}
		go hc.probeTailscaleUpgrade(inputCopy, snap)
		return
	}
	state := hc.state
	var shouldWakeDisconnected bool
	if state == HostStateConnected {
		hc.connectedSnap.TailscaleReady = snap.TailscaleReady
		if !statusesChanged && hc.maybeStartChannelRescueLocked(snap) {
			statusesCopy := slices.Clone(hc.statuses)
			lastErr := hc.lastErr
			hc.mu.Unlock()
			if hc.cfg.OnStateChanged != nil {
				hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
			}
			return
		}
		_ = hc.maybeStartChannelRescueLocked(snap)
	} else if !hc.paused && !hc.authFailed {
		if !hc.presence.dormant {
			shouldWakeDisconnected = true
		} else if hc.presence.state != kongproto.NodePresenceStopped && hc.presence.state != kongproto.NodePresenceSleeping && snap.HasAnyNetwork {
			effState, _, _ := hc.input.Card.EffectivePresence(hc.now())
			isStaleICloud := strings.EqualFold(hc.cfg.Source, "icloud") && kongproto.IsDormantPresenceState(effState)
			if !isStaleICloud && (hc.presence.offlineDueToLocal || !strings.EqualFold(hc.cfg.Source, "icloud")) {
				hc.presence.dormant = false
				hc.presence.singleShot = true
				hc.presence.offlineDueToLocal = false
				shouldWakeDisconnected = true
			}
		}
	}
	statusesCopy := slices.Clone(hc.statuses)
	lastErr := hc.lastErr
	hc.mu.Unlock()
	if state == HostStateConnected && statusesChanged && hc.cfg.OnStateChanged != nil {
		hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
	}
	if shouldWakeDisconnected {
		hc.signalWake()
	}
}
