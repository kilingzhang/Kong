package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
)

// HostState represents the disciplined reconnect state of a HostConnector.
type HostState string

const (
	HostStateIdle        HostState = "idle"
	HostStatePaused      HostState = "paused"
	HostStateDialing     HostState = "dialing"
	HostStateConnected   HostState = "connected"
	HostStateBackoffWait HostState = "backoff_wait"
	HostStateAuthFailed  HostState = "auth_failed"
)

// HostBackoffSchedule defines the bounded exponential backoff ladder for soft dial failures.
var HostBackoffSchedule = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	60 * time.Second,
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
	Card                       NodeCard
	RawEndpoints               []string
	SSHEndpoint                string
	RelaySecret                string
	AllowSSH                   bool
	RespectSnapshotForLoopback bool
}

// HostDialPlan contains the filtered candidate channels and full per-channel status table.
type HostDialPlan struct {
	Snapshot   LocalNetSnapshot
	Candidates []ChannelCandidate
	Statuses   []ChannelStatus
}

// DetectLocalNetSnapshot inspects active OS network interfaces in pure Go.
func DetectLocalNetSnapshot() LocalNetSnapshot {
	ifaces, err := net.Interfaces()
	if err != nil {
		return LocalNetSnapshot{PathSignature: "sig:unknown"}
	}
	var parts []string
	var hasAny, hasLAN, tsReady bool
	_, cgnatNet, _ := net.ParseCIDR("100.64.0.0/10")
	_, tsIPv6Net, _ := net.ParseCIDR("fd7a:115c:a1e0::/48")

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(iface.Name))
		isCellular := strings.HasPrefix(name, "pdp_ip") || strings.HasPrefix(name, "rmnet") || strings.HasPrefix(name, "wwan")
		isTunnel := strings.HasPrefix(name, "utun") || strings.HasPrefix(name, "tun") ||
			strings.HasPrefix(name, "tap") || strings.HasPrefix(name, "wg") ||
			strings.HasPrefix(name, "tailscale") || strings.HasPrefix(name, "ipsec") || strings.HasPrefix(name, "ppp")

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
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				if v4.IsLinkLocalUnicast() {
					continue
				}
				hasAny = true
				if cgnatNet != nil && cgnatNet.Contains(v4) {
					tsReady = true
				} else if !isCellular && !isTunnel && v4.IsPrivate() {
					hasLAN = true
				}
				parts = append(parts, fmt.Sprintf("%s=%d.%d.%d", name, v4[0], v4[1], v4[2]))
				continue
			}
			if ip.IsLinkLocalUnicast() {
				continue
			}
			hasAny = true
			if tsIPv6Net != nil && tsIPv6Net.Contains(ip) {
				tsReady = true
			}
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
		rec := HostRecord{
			HostID:    card.HostID,
			Label:     card.Label,
			TLSFingerprint: card.TLSFP,
			Endpoints: slices.Clone(out.RawEndpoints),
			RelayURL:  out.RelaySecret,
		}
		synthesized := NodeCardFromHostRecord(rec)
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
	out.Card = card
	return out
}

// BuildHostDialPlan applies the Pre-Dial Filter so disabled, locally unavailable,
// or path-cooled-down channels never emit a single packet.
func BuildHostDialPlan(rawIn HostDialInput, snap LocalNetSnapshot, lanCooldownSig string) HostDialPlan {
	in := NormalizeHostDialInput(rawIn)
	card := in.Card
	plan := HostDialPlan{Snapshot: snap}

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
		case lanCooldownSig != "" && snap.PathSignature != "" && lanCooldownSig == snap.PathSignature && !loopbackLAN:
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
		enabled := card.Channels.P2P.Enabled && IsIrohEndpointID(epID)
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
	var wsErr *wsHandshakeError
	if errors.As(err, &wsErr) && (wsErr.status == 401 || wsErr.status == 403) {
		return true
	}
	var apiErr *APIError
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
	DialEndpoint   func(ctx context.Context, channel, endpoint string) (T, error)
	CloseConn      func(T)
	OnConnected    func(outcome HostDialOutcome[T], upgraded bool)
	OnDisconnected func(err error, statuses []ChannelStatus)
	OnStateChanged func(state HostState, statuses []ChannelStatus, lastErr string)
	OnRefreshAuth  func(ctx context.Context) (HostDialInput, bool)
	OnAuthFailed   func(authErr string)
}

// HostConnector manages channel filtering, staggered dialing, foreign-LAN cooldown,
// hard-error circuit breaking, Wi-Fi LAN upgrade, and event-driven reconnects for 1 host.
type HostConnector[T any] struct {
	cfg HostConnectorConfig[T]

	mu             sync.Mutex
	input          HostDialInput
	state          HostState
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

	wakeCh    chan struct{}
	lostCh    chan error
	stopCh    chan struct{}
	stoppedCh chan struct{}
	started   bool
}

// NewHostConnector creates a HostConnector for a single target host.
func NewHostConnector[T any](cfg HostConnectorConfig[T]) *HostConnector[T] {
	if cfg.StaggerDelay <= 0 {
		cfg.StaggerDelay = 250 * time.Millisecond
	}
	if cfg.DirectTimeout <= 0 {
		cfg.DirectTimeout = 4 * time.Second
	}
	if cfg.OverlayTimeout <= 0 {
		cfg.OverlayTimeout = 8 * time.Second
	}
	if cfg.SSHTimeout <= 0 {
		cfg.SSHTimeout = 15 * time.Second
	}
	if len(cfg.Backoffs) == 0 {
		cfg.Backoffs = HostBackoffSchedule
	}
	return &HostConnector[T]{
		cfg:    cfg,
		input:  NormalizeHostDialInput(cfg.InitialInput),
		state:  HostStateIdle,
		wakeCh: make(chan struct{}, 1),
		lostCh: make(chan error, 1),
		stopCh: make(chan struct{}),
	}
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
	case ChannelP2P, ChannelRelay:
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

// UpdateInput updates the target host's NodeCard / credentials and optionally clears AuthFailed.
func (hc *HostConnector[T]) UpdateInput(in HostDialInput, resetAuth bool) {
	norm := NormalizeHostDialInput(in)
	hc.mu.Lock()
	hc.input = norm
	if resetAuth {
		hc.authFailed = false
		hc.authErr = ""
	}
	hc.mu.Unlock()
	hc.signalWake()
}

// TriggerReconnect clears cooldowns/auth circuit-breaker and triggers an immediate dial attempt.
func (hc *HostConnector[T]) TriggerReconnect() {
	hc.mu.Lock()
	hc.authFailed = false
	hc.authErr = ""
	hc.lanCooldownSig = ""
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
	if state == HostStateConnected {
		hc.connectedSnap.TailscaleReady = snap.TailscaleReady
	}
	statusesCopy := slices.Clone(hc.statuses)
	lastErr := hc.lastErr
	hc.mu.Unlock()
	if state == HostStateConnected && statusesChanged && hc.cfg.OnStateChanged != nil {
		hc.cfg.OnStateChanged(HostStateConnected, statusesCopy, lastErr)
	}
	if state != HostStateConnected {
		hc.signalWake()
	}
}

func (hc *HostConnector[T]) probeTailscaleUpgrade(in HostDialInput, snap LocalNetSnapshot) {
	defer func() {
		hc.mu.Lock()
		hc.upgradeRunning = false
		hc.mu.Unlock()
	}()
	eps := cleanNonEmptyEndpoints(in.Card.Channels.Tailscale.Endpoints)
	if len(eps) == 0 || hc.cfg.DialEndpoint == nil {
		return
	}
	perEPTimeout := hc.timeoutForChannel(ChannelTailscale)
	var firstErr error
	for _, ep := range eps {
		ctx, cancel := context.WithTimeout(context.Background(), perEPTimeout)
		started := time.Now()
		conn, err := hc.cfg.DialEndpoint(ctx, ChannelTailscale, ep)
		cancel()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		rtt := int(time.Since(started).Milliseconds())
		hc.mu.Lock()
		if hc.state != HostStateConnected || hc.paused {
			hc.mu.Unlock()
			if hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(conn)
			}
			return
		}
		hc.activeChannel = ChannelTailscale
		hc.activeEndpoint = ep
		hc.rttMs = rtt
		hc.connectedSnap = snap
		for i := range hc.statuses {
			hc.statuses[i].Active = hc.statuses[i].Channel == ChannelTailscale
			if hc.statuses[i].Channel == ChannelTailscale {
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
				Channel:  ChannelTailscale,
				Endpoint: ep,
				RTTMs:    rtt,
				Statuses: statusesCopy,
			}, true)
		}
		return
	}
	if firstErr != nil {
		hc.mu.Lock()
		for i := range hc.statuses {
			if hc.statuses[i].Channel == ChannelTailscale {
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
}

func (hc *HostConnector[T]) probeLANUpgrade(in HostDialInput, snap LocalNetSnapshot) {
	defer func() {
		hc.mu.Lock()
		hc.upgradeRunning = false
		hc.mu.Unlock()
	}()
	eps := cleanNonEmptyEndpoints(in.Card.Channels.LAN.Endpoints)
	if len(eps) == 0 || hc.cfg.DialEndpoint == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), hc.cfg.DirectTimeout)
	defer cancel()
	for _, ep := range eps {
		started := time.Now()
		conn, err := hc.cfg.DialEndpoint(ctx, ChannelLAN, ep)
		if err != nil {
			continue
		}
		rtt := int(time.Since(started).Milliseconds())
		hc.mu.Lock()
		if hc.state != HostStateConnected || hc.paused {
			hc.mu.Unlock()
			if hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(conn)
			}
			return
		}
		hc.activeChannel = ChannelLAN
		hc.activeEndpoint = ep
		hc.rttMs = rtt
		hc.connectedSnap = snap
		for i := range hc.statuses {
			hc.statuses[i].Active = hc.statuses[i].Channel == ChannelLAN
			if hc.statuses[i].Channel == ChannelLAN {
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
				Channel:  ChannelLAN,
				Endpoint: ep,
				RTTMs:    rtt,
				Statuses: statusesCopy,
			}, true)
		}
		return
	}
	// LAN upgrade timed out / failed on this Wi-Fi: cool down LAN for this PathSignature.
	if snap.PathSignature != "" {
		hc.mu.Lock()
		hc.lanCooldownSig = snap.PathSignature
		hc.mu.Unlock()
	}
}

// DialOnce runs a single Pre-Dial Filter + staggered intra-host dial pass.
func (hc *HostConnector[T]) DialOnce(ctx context.Context) (outcome HostDialOutcome[T], authHardFailure bool, err error) {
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
			return outcome, false, errors.New("local network unavailable")
		}
		return outcome, false, errors.New("no eligible channels enabled for target host")
	}

	type attemptTarget struct {
		channel  string
		endpoint string
	}
	var targets []attemptTarget
	for _, cand := range plan.Candidates {
		for _, ep := range cand.Endpoints {
			targets = append(targets, attemptTarget{channel: cand.Channel, endpoint: ep})
		}
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	type attemptResult struct {
		target attemptTarget
		conn   T
		rttMs  int
		err    error
	}
	results := make(chan attemptResult, len(targets))
	var wg sync.WaitGroup

	var (
		won          bool
		winRes       attemptResult
		lanAttempted bool
		lanFailed    bool
		hardAuthErr  error
		firstSoftErr error
		chanErrs     = make(map[string]string, len(plan.Candidates))
	)

	launch := func(t attemptTarget) {
		if t.channel == ChannelLAN {
			lanAttempted = true
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			attemptCtx, cancelAttempt := context.WithTimeout(raceCtx, hc.timeoutForChannel(t.channel))
			defer cancelAttempt()
			started := time.Now()
			conn, dErr := hc.cfg.DialEndpoint(attemptCtx, t.channel, t.endpoint)
			if dErr != nil {
				results <- attemptResult{target: t, err: dErr}
				return
			}
			select {
			case <-raceCtx.Done():
				if hc.cfg.CloseConn != nil {
					hc.cfg.CloseConn(conn)
				}
				results <- attemptResult{target: t, err: raceCtx.Err()}
			default:
				results <- attemptResult{
					target: t,
					conn:   conn,
					rttMs:  int(time.Since(started).Milliseconds()),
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
				lanAttempted = true
			}
			if res.err == nil {
				won = true
				winRes = res
				cancelRace()
				goto drain
			}
			if res.target.channel == ChannelLAN {
				lanFailed = true
			}
			chanErrs[res.target.channel] = res.err.Error()
			// An SPKI mismatch on a foreign private LAN IP might be a different host on port 8421;
			// only treat LAN auth/pin errors as host-level AuthFailed if LAN was the only candidate or HTTP 401/403 came from the server.
			if IsAuthOrPinHardError(res.err) {
				isForeignLANCollision := res.target.channel == ChannelLAN &&
					strings.Contains(res.err.Error(), "SPKI fingerprint mismatch") &&
					len(plan.Candidates) > 1
				if !isForeignLANCollision && hardAuthErr == nil {
					hardAuthErr = fmt.Errorf("%s (%s): %w", res.target.channel, res.target.endpoint, res.err)
				}
			}
			if firstSoftErr == nil {
				firstSoftErr = fmt.Errorf("%s (%s): %w", res.target.channel, res.target.endpoint, res.err)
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

	for i := range statuses {
		ch := statuses[i].Channel
		if won && ch == winRes.target.channel {
			statuses[i].Active = true
			statuses[i].RTTMs = winRes.rttMs
			statuses[i].LastError = ""
		} else if errMsg, ok := chanErrs[ch]; ok {
			statuses[i].LastError = errMsg
		}
	}

	// Cool down LAN on this PathSignature if LAN timed out or lost to a remote channel on a non-loopback network.
	allLANLoopback := !in.RespectSnapshotForLoopback && allEndpointsLoopback(in.Card.Channels.LAN.Endpoints)
	if lanAttempted && ((won && winRes.target.channel != ChannelLAN) || (!won && lanFailed)) && snap.PathSignature != "" && !allLANLoopback {
		hc.mu.Lock()
		hc.lanCooldownSig = snap.PathSignature
		hc.mu.Unlock()
	}

	hc.mu.Lock()
	hc.statuses = slices.Clone(statuses)
	if won {
		hc.connectedSnap = snap
	}
	hc.mu.Unlock()

	if won {
		return HostDialOutcome[T]{
			Conn:     winRes.conn,
			Channel:  winRes.target.channel,
			Endpoint: winRes.target.endpoint,
			RTTMs:    winRes.rttMs,
			Statuses: statuses,
		}, false, nil
	}
	if hardAuthErr != nil {
		return outcome, true, hardAuthErr
	}
	if firstSoftErr == nil {
		firstSoftErr = errors.New("all eligible channels failed")
	}
	return outcome, false, firstSoftErr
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
	changed := hc.state != st || hc.lastErr != lastErr
	hc.state = st
	hc.lastErr = lastErr
	if st != HostStateConnected {
		hc.activeChannel = ""
		hc.activeEndpoint = ""
		hc.rttMs = 0
	}
	statusesCopy := slices.Clone(hc.statuses)
	hc.mu.Unlock()
	if changed && hc.cfg.OnStateChanged != nil {
		hc.cfg.OnStateChanged(st, statusesCopy, lastErr)
	}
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

		snap := hc.currentLocalNet(ctx)
		hc.mu.Lock()
		in := hc.input
		cooldown := hc.lanCooldownSig
		hc.mu.Unlock()
		plan := BuildHostDialPlan(in, snap, cooldown)
		if len(plan.Candidates) == 0 {
			hc.mu.Lock()
			hc.statuses = slices.Clone(plan.Statuses)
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
		out, isHardAuth, err := hc.DialOnce(ctx)
		if ctx.Err() != nil {
			if err == nil && hc.cfg.CloseConn != nil {
				hc.cfg.CloseConn(out.Conn)
			}
			return
		}

		if err == nil {
			backoffIdx = 0
			icloudAuthRefreshed = false
			hc.mu.Lock()
			hc.state = HostStateConnected
			hc.activeChannel = out.Channel
			hc.activeEndpoint = out.Endpoint
			hc.rttMs = out.RTTMs
			hc.lastErr = ""
			hc.authFailed = false
			hc.authErr = ""
			hc.mu.Unlock()

			// Drain any stale lost signal before publishing connected session.
			select {
			case <-hc.lostCh:
			default:
			}
			if hc.cfg.OnConnected != nil {
				hc.cfg.OnConnected(out, false)
			}

			// Connected state: ZERO background polling timers! Wait strictly for disconnect, pause, or stop.
			if !hc.waitWhileConnected(ctx) {
				return
			}
			continue
		}

		if isHardAuth {
			if strings.EqualFold(hc.cfg.Source, "icloud") && !icloudAuthRefreshed && hc.cfg.OnRefreshAuth != nil {
				icloudAuthRefreshed = true
				if refreshedIn, ok := hc.cfg.OnRefreshAuth(ctx); ok {
					hc.UpdateInput(refreshedIn, true)
					continue
				}
			}
			hc.mu.Lock()
			hc.authFailed = true
			hc.authErr = err.Error()
			hc.mu.Unlock()
			if hc.cfg.OnAuthFailed != nil {
				hc.cfg.OnAuthFailed(err.Error())
			}
			hc.setState(HostStateAuthFailed, err.Error())
			continue
		}

		delay := hc.cfg.Backoffs[min(backoffIdx, len(hc.cfg.Backoffs)-1)]
		backoffIdx++
		hc.setState(HostStateBackoffWait, err.Error())
		wokeBySignal := hc.waitBackoffOrWake(ctx, delay)
		if ctx.Err() != nil {
			return
		}
		if wokeBySignal {
			backoffIdx = 0
		}
	}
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
			hc.mu.Lock()
			hc.state = HostStateIdle
			hc.activeChannel = ""
			hc.activeEndpoint = ""
			hc.rttMs = 0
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
			hc.mu.Unlock()
			if paused {
				if hc.cfg.OnDisconnected != nil {
					hc.cfg.OnDisconnected(errors.New("paused"), nil)
				}
				return true
			}
		}
	}
}
