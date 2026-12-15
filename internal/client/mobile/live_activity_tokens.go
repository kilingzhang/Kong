package mobile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (c *Controller) liveActivityDeviceID() string {
	c.LiveActivity.mu.Lock()
	if c.LiveActivity.deviceID != "" {
		id := c.LiveActivity.deviceID
		c.LiveActivity.mu.Unlock()
		return id
	}
	c.LiveActivity.mu.Unlock()

	path := filepath.Join(c.host.AgentStateDir(), "mobile-liveactivity-device-id")
	var id string
	if raw, err := os.ReadFile(path); err == nil {
		id = strings.TrimSpace(string(raw))
	}
	if id == "" {
		var buf [16]byte
		_, _ = rand.Read(buf[:])
		id = "ios-" + hex.EncodeToString(buf[:])
		if dir := filepath.Dir(path); dir != "" {
			_ = os.MkdirAll(dir, 0o700)
			_ = os.WriteFile(path, []byte(id+"\n"), 0o600)
		}
	}

	c.LiveActivity.mu.Lock()
	if c.LiveActivity.deviceID == "" {
		c.LiveActivity.deviceID = id
	} else {
		id = c.LiveActivity.deviceID
	}
	c.LiveActivity.mu.Unlock()
	return id
}

func (c *Controller) hasIngressGateway(mesh MeshSnapshot) bool {
	if c == nil || c.host == nil || c.host.IsDesktopPlatform() {
		return false
	}
	for _, st := range mesh.Nodes {
		if st.IsIngress && (st.Online || st.Connected) {
			return true
		}
	}
	if mesh.IsInlineTestGateway {
		return false
	}
	return mesh.ServerConnected || mesh.GatewayConnected
}

func (c *Controller) liveActivityTargetServers(mesh MeshSnapshot, hasHook bool) []string {
	if c == nil || c.host == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var targets []string
	add := func(sid string) {
		norm := normalizeServerID(sid)
		if norm == "" || c.host.IsLocalMachineNode(norm) {
			return
		}
		if _, dup := seen[norm]; dup {
			return
		}
		seen[norm] = struct{}{}
		targets = append(targets, norm)
	}
	if c.hasIngressGateway(mesh) {
		add(localServerID)
	}
	gwConnected := mesh.GatewayConnected || mesh.ServerConnected
	for _, st := range mesh.Nodes {
		if st.IsIngress {
			continue
		}
		if st.Connected && (st.HasClient || hasHook || gwConnected) {
			add(st.ServerID)
		}
	}
	sort.Strings(targets)
	return targets
}

func (c *Controller) isMultiHost(mesh MeshSnapshot) bool {
	if c == nil {
		return false
	}
	seen := make(map[string]struct{})
	var ingressHostID string
	if c.hasIngressGateway(mesh) {
		ingressHostID = strings.ToLower(strings.TrimSpace(firstNonEmptyString(mesh.GatewayHostID, mesh.ServerStatusHostID)))
		if ingressHostID != "" {
			seen[ingressHostID] = struct{}{}
		} else {
			seen[localServerID] = struct{}{}
		}
	}
	for _, h := range mesh.Hosts {
		if h.Disabled {
			continue
		}
		if hid := strings.ToLower(strings.TrimSpace(h.HostID)); hid != "" && hid == ingressHostID {
			continue
		}
		if sid := normalizeServerID(h.ServerID); sid != "" && sid != localServerID {
			seen[firstNonEmptyString(strings.ToLower(strings.TrimSpace(h.HostID)), sid)] = struct{}{}
		}
	}
	for _, st := range mesh.Nodes {
		if !st.IsIngress && st.Connected && st.ServerID != "" && st.ServerID != localServerID {
			seen[firstNonEmptyString(strings.ToLower(strings.TrimSpace(st.HostID)), st.ServerID)] = struct{}{}
		}
	}
	return len(seen) > 1
}

func (c *Controller) buildRegisterInputForServer(serverID string, mesh MeshSnapshot, multiHost bool) (kongrpc.LiveActivityRegisterInput, string, bool) {
	c.LiveActivity.mu.Lock()
	upd := c.LiveActivity.lastPushToken
	start := c.LiveActivity.lastStartToken
	alertTok, alertsOff := c.LiveActivity.alertToken, c.LiveActivity.alertsOff
	c.LiveActivity.mu.Unlock()

	pushTok, actID := "", ""
	if upd.Active && strings.TrimSpace(upd.TokenHex) != "" {
		pushTok = strings.ToLower(strings.TrimSpace(upd.TokenHex))
		actID = strings.TrimSpace(upd.ActivityID)
	}
	startTok := ""
	if start.Active && strings.TrimSpace(start.TokenHex) != "" {
		startTok = strings.ToLower(strings.TrimSpace(start.TokenHex))
	}
	if pushTok == "" && startTok == "" && alertTok == "" {
		return kongrpc.LiveActivityRegisterInput{}, "", false
	}
	if alertsOff {
		alertTok = ""
	}
	env := firstNonEmptyString(upd.Environment, start.Environment, "production")
	relayURL := firstNonEmptyString(os.Getenv("KONG_APNS_RELAY_URL"), kongrpc.DefaultAPNSRelayURL)
	relayTok := strings.TrimSpace(os.Getenv("KONG_APNS_RELAY_TOKEN"))
	sid := normalizeServerID(serverID)
	hostLabel := strings.TrimSpace(c.host.ServerLabel(sid))

	targetHostID := ""
	if sid == localServerID {
		targetHostID = firstNonEmptyString(mesh.ServerStatusHostID, mesh.GatewayHostID, mesh.ActiveGatewayID)
	} else {
		for _, st := range mesh.Nodes {
			if normalizeServerID(st.ServerID) == sid {
				targetHostID = strings.TrimSpace(st.HostID)
				break
			}
		}
	}

	wireServerID := sid
	if wireServerID == localServerID {
		wireServerID = ""
	}
	in := kongrpc.LiveActivityRegisterInput{
		DeviceID:         c.liveActivityDeviceID(),
		ActivityID:       actID,
		PushToken:        pushTok,
		PushToStartToken: startTok,
		AlertToken:       alertTok,
		AlertsOff:        alertsOff,
		Environment:      env,
		Locale:           c.LocaleTag(),
		RelayURL:         relayURL,
		RelayToken:       relayTok,
		ServerID:         wireServerID,
		HostLabel:        hostLabel,
		MultiHost:        multiHost,
	}
	sig := strings.Join([]string{
		targetHostID,
		in.DeviceID,
		in.ActivityID,
		in.PushToken,
		in.PushToStartToken,
		in.AlertToken,
		strconv.FormatBool(in.AlertsOff),
		in.Environment,
		in.Locale,
		in.RelayURL,
		in.ServerID,
		in.HostLabel,
		strconv.FormatBool(in.MultiHost),
	}, "|")
	return in, sig, true
}

// ResetLiveActivitySyncState clears cached APNs token registration signatures.
func (c *Controller) ResetLiveActivitySyncState() {
	if c == nil {
		return
	}
	c.LiveActivity.mu.Lock()
	c.LiveActivity.syncedByServer = make(map[string]string)
	c.LiveActivity.unsupportedClients = make(map[string]*kongrpc.Client)
	c.LiveActivity.mu.Unlock()
}

// SyncLiveActivityTokensToAllServers syncs APNs tokens to every eligible connected server.
func (c *Controller) SyncLiveActivityTokensToAllServers() {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	c.LiveActivity.mu.Lock()
	hasHook := c.LiveActivity.TestRegisterHook != nil
	c.LiveActivity.mu.Unlock()

	mesh := c.host.LiveActivityMeshSnapshot()
	for _, sid := range c.liveActivityTargetServers(mesh, hasHook) {
		c.SyncLiveActivityTokensToServer(sid)
	}
}

// SyncLiveActivityTokensToServer pushes dirty-checked APNs tokens to a single server.
func (c *Controller) SyncLiveActivityTokensToServer(serverID string) {
	if c == nil || c.host == nil || c.host.AllowQuit() {
		return
	}
	sid := normalizeServerID(serverID)
	if c.host.IsLocalMachineNode(sid) {
		return
	}
	mesh := c.host.LiveActivityMeshSnapshot()
	in, sig, ok := c.buildRegisterInputForServer(sid, mesh, c.isMultiHost(mesh))
	if !ok {
		return
	}

	c.LiveActivity.mu.Lock()
	if c.LiveActivity.syncedByServer == nil {
		c.LiveActivity.syncedByServer = make(map[string]string)
	}
	if c.LiveActivity.syncedByServer[sid] == sig {
		c.LiveActivity.mu.Unlock()
		return
	}
	hook := c.LiveActivity.TestRegisterHook
	c.LiveActivity.syncedByServer[sid] = sig
	c.LiveActivity.mu.Unlock()

	if hook != nil {
		if err := hook(sid, in); err != nil {
			c.LiveActivity.mu.Lock()
			if c.LiveActivity.syncedByServer[sid] == sig {
				delete(c.LiveActivity.syncedByServer, sid)
			}
			c.LiveActivity.mu.Unlock()
		}
		return
	}

	if !c.host.HasControlBackendFor(sid) {
		c.LiveActivity.mu.Lock()
		if c.LiveActivity.syncedByServer[sid] == sig {
			delete(c.LiveActivity.syncedByServer, sid)
		}
		c.LiveActivity.mu.Unlock()
		return
	}
	cl := c.host.ActiveKongdClient()
	if cl == nil {
		cl = c.host.ServerClientFor(sid)
	}
	c.LiveActivity.mu.Lock()
	if cl != nil && c.LiveActivity.unsupportedClients[sid] == cl {
		c.LiveActivity.mu.Unlock()
		return
	}
	c.LiveActivity.mu.Unlock()

	go c.registerTokensRPC(sid, sig, cl, in)
}

func (c *Controller) registerTokensRPC(sid, sig string, cl *kongrpc.Client, in kongrpc.LiveActivityRegisterInput) {
	ctx := context.Background()
	err := c.host.CallServerNode(ctx, sid, "liveactivity.register", in, nil)
	if err == nil {
		return
	}
	isUnsupported := kongproto.IsUnsupportedByPeer(err)
	c.LiveActivity.mu.Lock()
	if isUnsupported && cl != nil {
		if c.LiveActivity.unsupportedClients == nil {
			c.LiveActivity.unsupportedClients = make(map[string]*kongrpc.Client)
		}
		c.LiveActivity.unsupportedClients[sid] = cl
	} else if c.LiveActivity.syncedByServer[sid] == sig {
		delete(c.LiveActivity.syncedByServer, sid)
	}
	c.LiveActivity.mu.Unlock()
	if !isUnsupported {
		c.host.RecordDiag("mobile", "live_activity_register_error", map[string]any{
			"server_id": sid,
			"error":     truncateDiagError(err.Error(), 160),
		})
	}
}

func (c *Controller) unregisterLiveActivityOnAllServers(activityID string) {
	if c == nil || c.host == nil {
		return
	}
	in := kongrpc.LiveActivityUnregisterInput{
		DeviceID:   c.liveActivityDeviceID(),
		ActivityID: strings.TrimSpace(activityID),
	}
	c.LiveActivity.mu.Lock()
	c.LiveActivity.syncedByServer = make(map[string]string)
	hook := c.LiveActivity.TestUnregisterHook
	c.LiveActivity.mu.Unlock()

	mesh := c.host.LiveActivityMeshSnapshot()
	for _, sid := range c.liveActivityTargetServers(mesh, hook != nil) {
		if hook != nil {
			_ = hook(sid, in)
			continue
		}
		targetSID := sid
		go func() {
			ctx := context.Background()
			_ = c.host.CallServerNode(ctx, targetSID, "liveactivity.unregister", in, nil)
		}()
	}
}
