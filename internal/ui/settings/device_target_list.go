package settings

import (
	"sort"
	"strings"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type SettingsDeviceTarget struct {
	ID            string
	HostID        string
	Label         string
	Subtitle      string
	IsLocal       bool
	Connected     bool
	Connecting    bool
	TransportKind string
}

type settingsTargetList struct {
	s             *Controller
	tx            locales.Messages
	gw            *gateway.Manager
	ingressRoute  string
	ingressRTT    int64
	ingressLoss   int64
	srvConnected  bool
	srvConnecting bool
	hosts         []kongproto.HostRecord
	targets       []SettingsDeviceTarget
	seen          map[string]bool
}

func (s *Controller) SettingsDeviceTargets(tx locales.Messages) []SettingsDeviceTarget {
	gw := s.host.GWMgr()
	srvConnected, srvConnecting := s.host.LocalServerConnStatus()
	if gw == nil {
		return []SettingsDeviceTarget{{
			ID:            kit.LocalServerID,
			Label:         s.LocalSettingsTargetLabel(tx),
			Subtitle:      tx.SettingsTargetOnlineBadge(),
			IsLocal:       s.host.PlatformDesktop(),
			Connected:     srvConnected,
			Connecting:    srvConnecting,
			TransportKind: "local",
		}}
	}
	_, _, ingressRoute, ingressRTT, _ := gw.ActiveGatewaySummary()
	nodes := gw.MeshNodesSnapshot()
	hosts := gw.RemoteHostsSnapshot()
	list := &settingsTargetList{
		s:             s,
		tx:            tx,
		gw:            gw,
		ingressRoute:  ingressRoute,
		ingressRTT:    ingressRTT,
		ingressLoss:   gw.ActiveGatewayLossPermille(),
		srvConnected:  srvConnected,
		srvConnecting: srvConnecting,
		hosts:         hosts,
		targets:       make([]SettingsDeviceTarget, 0, len(nodes)+len(hosts)+1),
		seen:          make(map[string]bool, (len(nodes)+len(hosts))*2),
	}
	hasIngress := list.appendMesh(nodes)
	if !hasIngress {
		list.appendLocal()
	}
	list.appendRemote(hosts)
	sortSettingsDeviceTargets(list.targets)
	return list.targets
}

func (l *settingsTargetList) appendMesh(nodes []kongrpc.MeshNodeSummary) bool {
	hasIngress := false
	for _, n := range nodes {
		if n.IsIngress {
			if hasIngress {
				l.markSeen(n.ID, n.HostID)
				continue
			}
			hasIngress = true
			l.targets = append(l.targets, l.ingressTarget(n))
			l.markSeen(kit.LocalServerID, n.ID, n.HostID)
			continue
		}
		rec, hasRec := l.hostRecordForNode(n)
		l.targets = append(l.targets, l.peerTarget(n, rec, hasRec))
		l.markSeen(n.ID, n.HostID)
		if hasRec {
			l.markSeen(rec.ID, rec.HostID)
		}
	}
	return hasIngress
}

func (l *settingsTargetList) ingressTarget(n kongrpc.MeshNodeSummary) SettingsDeviceTarget {
	isLocal := n.IsLocalMachine && l.s.host.PlatformDesktop()
	rec, hasRec := l.hostRecordForNode(n)
	sub := l.tx.SettingsTargetOfflineBadge()
	if isLocal {
		sub = l.tx.ServerStopped()
	}
	switch {
	case l.srvConnected:
		if !isLocal && l.ingressRoute != "" && l.ingressRoute != "local" {
			sub = l.ingressSummary()
		} else {
			sub = l.tx.SettingsTargetOnlineBadge()
		}
	case l.srvConnecting:
		if isLocal {
			sub = l.tx.ServerStarting()
		} else {
			sub = l.tx.SidebarConnecting()
		}
	}
	if isLocal {
		sub = l.tx.SettingsRemoteThisDeviceBadge() + " · " + sub
	}
	lbl := l.nodeTargetLabel(n, rec, hasRec)
	if isLocal {
		lbl = l.s.LocalSettingsTargetLabelFor(l.tx, lbl)
	}
	tk := l.ingressRoute
	if isLocal {
		tk = "local"
	}
	return SettingsDeviceTarget{
		ID:            kit.LocalServerID,
		HostID:        n.HostID,
		Label:         lbl,
		Subtitle:      sub,
		IsLocal:       isLocal,
		Connected:     l.srvConnected,
		Connecting:    l.srvConnecting,
		TransportKind: tk,
	}
}

// ingressSummary is the path, delay and loss of the phone's link to the
// computer it is connected to.
func (l *settingsTargetList) ingressSummary() string {
	return kit.FirstNonEmptyString(kit.LinkSummaryText(l.tx, l.ingressRoute, l.ingressRTT, l.ingressLoss), l.tx.SettingsTargetOnlineBadge())
}

func (l *settingsTargetList) peerTarget(n kongrpc.MeshNodeSummary, rec kongproto.HostRecord, hasRec bool) SettingsDeviceTarget {
	tk, rtt, loss, state := n.LinkPath, int64(n.RTTMs), n.LinkLossPermille, n.LinkState
	if conn, ok := l.gw.RemoteConnSnapshot(n.ID); ok && conn.LinkPath != "" {
		tk, rtt, loss = conn.LinkPath, conn.RttMs, conn.LinkLossPermille
	}
	sub := l.tx.SettingsTargetOfflineBadge()
	switch {
	case kit.LinkStateText(l.tx, state) != "":
		sub = kit.LinkStateText(l.tx, state)
	case n.Connecting:
		sub = l.tx.SidebarConnecting()
	case n.Online:
		sub = kit.FirstNonEmptyString(kit.LinkSummaryText(l.tx, tk, rtt, loss), l.tx.SettingsTargetOnlineBadge())
	}
	targetID := strings.TrimSpace(n.ID)
	if hasRec && strings.TrimSpace(rec.ID) != "" {
		targetID = strings.TrimSpace(rec.ID)
	}
	return SettingsDeviceTarget{
		ID:            targetID,
		HostID:        n.HostID,
		Label:         l.nodeTargetLabel(n, rec, hasRec),
		Subtitle:      sub,
		Connected:     n.Online,
		Connecting:    n.Connecting,
		TransportKind: tk,
	}
}

func (l *settingsTargetList) appendLocal() {
	if l.s.host.PlatformDesktop() {
		sub := l.tx.ServerStopped()
		switch {
		case l.srvConnected:
			sub = l.tx.SettingsTargetOnlineBadge()
		case l.srvConnecting:
			sub = l.tx.ServerStarting()
		}
		l.targets = append(l.targets, SettingsDeviceTarget{
			ID:            kit.LocalServerID,
			Label:         l.s.LocalSettingsTargetLabel(l.tx),
			Subtitle:      l.tx.SettingsRemoteThisDeviceBadge() + " · " + sub,
			IsLocal:       true,
			Connected:     l.srvConnected,
			Connecting:    l.srvConnecting,
			TransportKind: "local",
		})
		l.markSeen(kit.LocalServerID)
		return
	}
	if !l.gw.HasIngressGatewayTarget() {
		return
	}
	sub := l.tx.SettingsTargetOfflineBadge()
	switch {
	case l.srvConnected:
		if l.ingressRoute != "" && l.ingressRoute != "local" {
			sub = l.ingressSummary()
		} else {
			sub = l.tx.SettingsTargetOnlineBadge()
		}
	case l.srvConnecting:
		sub = l.tx.SidebarConnecting()
	}
	lbl := l.gw.IngressGatewayDisplayLabel()
	if lbl == "" {
		lbl = l.tx.GatewayIngressTitle()
	}
	l.targets = append(l.targets, SettingsDeviceTarget{
		ID:            kit.LocalServerID,
		Label:         lbl,
		Subtitle:      sub,
		Connected:     l.srvConnected,
		Connecting:    l.srvConnecting,
		TransportKind: l.ingressRoute,
	})
	l.markSeen(kit.LocalServerID)
}

func (l *settingsTargetList) appendRemote(hosts []kongproto.HostRecord) {
	for _, h := range hosts {
		if l.seen[strings.ToLower(strings.TrimSpace(h.ID))] ||
			(h.HostID != "" && l.seen[strings.ToLower(strings.TrimSpace(h.HostID))]) {
			continue
		}
		conn, _ := l.gw.RemoteConnSnapshot(h.ID)
		tk := conn.LinkPath
		sub := l.tx.SettingsTargetOfflineBadge()
		switch {
		case h.Disabled:
			sub = l.tx.RemoteStatusDisabled()
		case kit.LinkStateText(l.tx, conn.LinkState) != "":
			sub = kit.LinkStateText(l.tx, conn.LinkState)
		case conn.Connecting:
			sub = l.tx.SidebarConnecting()
		case conn.Connected:
			sub = kit.FirstNonEmptyString(kit.LinkSummaryText(l.tx, tk, conn.RttMs, conn.LinkLossPermille), l.tx.SettingsTargetOnlineBadge())
		}
		l.targets = append(l.targets, SettingsDeviceTarget{
			ID:            h.ID,
			HostID:        h.HostID,
			Label:         l.hostTargetLabel(h),
			Subtitle:      sub,
			Connected:     conn.Connected,
			Connecting:    conn.Connecting,
			TransportKind: tk,
		})
		l.markSeen(h.ID, h.HostID)
	}
}

func (l *settingsTargetList) hostRecordForNode(n kongrpc.MeshNodeSummary) (kongproto.HostRecord, bool) {
	var fallback kongproto.HostRecord
	hasFallback := false
	for _, h := range l.hosts {
		match := false
		if n.HostID != "" && h.HostID != "" {
			match = strings.EqualFold(strings.TrimSpace(h.HostID), strings.TrimSpace(n.HostID))
		}
		if !match && n.ID != "" {
			match = strings.EqualFold(strings.TrimSpace(h.ID), strings.TrimSpace(n.ID)) ||
				(h.HostID != "" && strings.EqualFold(strings.TrimSpace(h.HostID), strings.TrimSpace(n.ID)))
		}
		if !match {
			continue
		}
		if h.Card != nil {
			return h, true
		}
		if !hasFallback {
			fallback = h
			hasFallback = true
		}
	}
	return fallback, hasFallback
}

func (l *settingsTargetList) nodeTargetLabel(n kongrpc.MeshNodeSummary, rec kongproto.HostRecord, hasRec bool) string {
	values := make([]string, 0, 10)
	if hasRec {
		values = append(values, hostRecordLabelValues(rec)...)
	}
	values = append(values, n.Label)
	if n.Capabilities != nil {
		values = append(values, n.Capabilities.Hostname)
	}
	if n.NodeCard != nil {
		values = append(values, n.NodeCard.Label, n.NodeCard.Capabilities.Hostname)
	}
	if l.gw != nil {
		values = append(values, l.gw.ServerLabelOrEmpty(n.ID), l.gw.ServerLabelOrEmpty(n.HostID))
	}
	fallback := l.tx.DevicesPairedUnnamed()
	if n.IsIngress {
		fallback = l.tx.GatewayIngressTitle()
	}
	return kit.FirstDisplayHostLabelOr(fallback, values...)
}

func (l *settingsTargetList) hostTargetLabel(rec kongproto.HostRecord) string {
	values := hostRecordLabelValues(rec)
	if l.gw != nil {
		values = append(values, l.gw.ServerLabelOrEmpty(rec.ID), l.gw.ServerLabelOrEmpty(rec.HostID))
	}
	return kit.FirstDisplayHostLabelOr(l.tx.DevicesPairedUnnamed(), values...)
}

func hostRecordLabelValues(rec kongproto.HostRecord) []string {
	values := []string{rec.Label}
	if rec.Card != nil {
		values = append(values, rec.Card.Label, rec.Card.Capabilities.Hostname)
	}
	return values
}

func (l *settingsTargetList) markSeen(values ...string) {
	for _, value := range values {
		if key := strings.ToLower(strings.TrimSpace(value)); key != "" {
			l.seen[key] = true
		}
	}
}

func sortSettingsDeviceTargets(targets []SettingsDeviceTarget) {
	sort.SliceStable(targets, func(i, j int) bool {
		iLocal := targets[i].ID == kit.LocalServerID
		jLocal := targets[j].ID == kit.LocalServerID
		if iLocal != jLocal {
			return iLocal
		}
		iKey := strings.ToLower(strings.TrimSpace(kit.FirstNonEmptyString(targets[i].HostID, targets[i].ID)))
		jKey := strings.ToLower(strings.TrimSpace(kit.FirstNonEmptyString(targets[j].HostID, targets[j].ID)))
		if iKey != jKey {
			return iKey < jKey
		}
		return strings.ToLower(strings.TrimSpace(targets[i].ID)) < strings.ToLower(strings.TrimSpace(targets[j].ID))
	})
}

// EffectiveSettingsTarget resolves the active target device ID.
// Returns kit.LocalServerID (local daemon on desktop, or active ingress server on mobile)
// or a configured remote host ID.
func (s *Controller) EffectiveSettingsTarget() string {
	raw := strings.TrimSpace(s.Scope.TargetServerID)
	gw := s.host.GWMgr()
	if gw == nil {
		if raw != "" {
			return raw
		}
		return kit.LocalServerID
	}
	if raw != "" && !strings.EqualFold(raw, kit.LocalServerID) {
		for _, h := range gw.RemoteHostsSnapshot() {
			if settingsDeviceIdentityMatches(h.ID, h.HostID, raw) {
				if h.ID != "" {
					return h.ID
				}
				return h.HostID
			}
		}
		for _, n := range gw.MeshNodesSnapshot() {
			if !n.IsIngress && settingsDeviceIdentityMatches(n.ID, n.HostID, raw) {
				if n.ID != "" {
					return n.ID
				}
				return n.HostID
			}
		}
		raw = ""
	}
	if strings.EqualFold(raw, kit.LocalServerID) && (s.host.PlatformDesktop() || gw.HasIngressGatewayTarget()) {
		return kit.LocalServerID
	}
	if s.host.PlatformDesktop() {
		return kit.LocalServerID
	}
	// On mobile, prefer the active connected ingress server (LocalServerID),
	// then the first connected remote peer, then the first configured peer,
	// or LocalServerID (unpaired setup view) when none exist.
	srvConnected, _ := s.host.LocalServerConnStatus()
	if srvConnected {
		return kit.LocalServerID
	}
	hosts := gw.RemoteHostsSnapshot()
	for _, h := range hosts {
		if conn, ok := gw.RemoteConnSnapshot(h.ID); ok && conn.Connected {
			return h.ID
		}
	}
	if gw.HasIngressGatewayTarget() {
		return kit.LocalServerID
	}
	if len(hosts) > 0 {
		return hosts[0].ID
	}
	return kit.LocalServerID
}

func settingsDeviceIdentityMatches(id, hostID, raw string) bool {
	want := strings.ToLower(strings.TrimSpace(raw))
	if want == "" {
		return false
	}
	for _, value := range []string{id, hostID} {
		if value != "" && strings.ToLower(strings.TrimSpace(value)) == want {
			return true
		}
	}
	return false
}

// IsCurrentSettingsDevice reports whether rec is the remote device whose
// settings page is open, so the device list can label that row instead of
// presenting the same device as a separately discovered one.
func (s *Controller) IsCurrentSettingsDevice(rec kongproto.HostRecord) bool {
	if s == nil {
		return false
	}
	target := strings.TrimSpace(s.EffectiveSettingsTarget())
	if target == "" || target == kit.LocalServerID {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(rec.ID), target) {
		return true
	}
	hostID := strings.TrimSpace(rec.HostID)
	if hostID != "" && strings.EqualFold(hostID, target) {
		return true
	}
	gw := s.host.GWMgr()
	if gw == nil {
		return false
	}
	// Rows fed from mesh-node summaries may only carry the peer host ID while
	// the settings target is keyed by the host record ID, so resolve the target
	// record and compare both identities.
	for _, targetRec := range gw.RemoteHostsSnapshot() {
		if !strings.EqualFold(strings.TrimSpace(targetRec.ID), target) &&
			(targetRec.HostID == "" || !strings.EqualFold(strings.TrimSpace(targetRec.HostID), target)) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(targetRec.ID), strings.TrimSpace(rec.ID)) {
			return true
		}
		return targetRec.HostID != "" && hostID != "" && strings.EqualFold(strings.TrimSpace(targetRec.HostID), hostID)
	}
	return false
}

// SettingsPreviewServerID returns the concrete server ID whose live state
// populates labels, model catalogs, and control values.
func (s *Controller) SettingsPreviewServerID() string {
	return s.EffectiveSettingsTarget()
}

// SettingsMutationServerIDs returns the target server ID a device-scoped
// settings edit applies to.
func (s *Controller) SettingsMutationServerIDs() []string {
	return []string{s.EffectiveSettingsTarget()}
}

func (s *Controller) SettingsTargetLabel(tx locales.Messages, targetID string) string {
	gw := s.host.GWMgr()
	switch targetID {
	case "", kit.LocalServerID:
		if s.host.PlatformDesktop() {
			return s.LocalSettingsTargetLabel(tx)
		}
		if gw != nil {
			if lbl := gw.IngressGatewayDisplayLabel(); lbl != "" {
				return lbl
			}
		}
		return tx.GatewayIngressTitle()
	default:
		if gw != nil {
			values := make([]string, 0, 10)
			for _, h := range gw.RemoteHostsSnapshot() {
				if settingsDeviceIdentityMatches(h.ID, h.HostID, targetID) {
					values = append(values, hostRecordLabelValues(h)...)
				}
			}
			for _, n := range gw.MeshNodesSnapshot() {
				if !settingsDeviceIdentityMatches(n.ID, n.HostID, targetID) {
					continue
				}
				values = append(values, n.Label)
				if n.Capabilities != nil {
					values = append(values, n.Capabilities.Hostname)
				}
				if n.NodeCard != nil {
					values = append(values, n.NodeCard.Label, n.NodeCard.Capabilities.Hostname)
				}
			}
			values = append(values, gw.ServerLabelOrEmpty(targetID))
			return kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), values...)
		}
		return kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), s.host.ServerLabel(targetID))
	}
}
