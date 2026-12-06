package devices

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (d *Controller) remoteHostRecordForPeer(peer kongrpc.MeshPeerLinkStats) (kongproto.HostRecord, bool) {
	id := strings.TrimSpace(peer.ID)
	hostID := strings.TrimSpace(peer.HostID)
	for _, rec := range d.host.RemoteHostsSnapshot() {
		if id != "" && strings.EqualFold(rec.ID, id) {
			return rec, true
		}
		if hostID != "" && strings.EqualFold(strings.TrimSpace(rec.HostID), hostID) {
			return rec, true
		}
	}
	return kongproto.HostRecord{}, false
}

// remoteRoutePolicyChannels lists the channels this host can actually use,
// derived from live channel statuses, dialed routes, and endpoint schemes.
func remoteRoutePolicyChannels(rec kongproto.HostRecord, conn RemoteConnInfo) []string {
	seen := make(map[string]bool, 5)
	var out []string
	add := func(ch string) {
		ch = normalizeRouteChannelKey(ch)
		if ch == "" || seen[ch] || !kongproto.IsHostRouteChannel(ch) {
			return
		}
		seen[ch] = true
		out = append(out, ch)
	}
	for _, cs := range conn.ChannelStatuses {
		add(cs.Channel)
	}
	for _, r := range conn.Routes {
		ch := r.Transport
		if r.SubnetRouted {
			ch = kongproto.HostRouteChannelLAN
		}
		add(ch)
	}
	card := kongproto.NodeCardFromHostRecord(rec)
	if card.Channels.LAN.Enabled {
		add(kongproto.HostRouteChannelLAN)
	}
	if card.Channels.Tailscale.Enabled {
		add(kongproto.HostRouteChannelTailscale)
	}
	if card.Channels.P2P.Enabled {
		add(kongproto.HostRouteChannelP2P)
	}
	if card.Channels.Relay.Enabled {
		add(kongproto.HostRouteChannelRelay)
	}
	for _, ep := range rec.Endpoints {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ep)), "ssh://") {
			add(kongproto.HostRouteChannelSSH)
		}
	}
	order := []string{
		kongproto.HostRouteChannelLAN,
		kongproto.HostRouteChannelTailscale,
		kongproto.HostRouteChannelP2P,
		kongproto.HostRouteChannelRelay,
		kongproto.HostRouteChannelSSH,
	}
	ordered := make([]string, 0, len(out))
	for _, ch := range order {
		if seen[ch] {
			ordered = append(ordered, ch)
		}
	}
	return ordered
}

func remoteRoutePolicyHasChannel(channels []string, channel string) bool {
	for _, ch := range channels {
		if ch == channel {
			return true
		}
	}
	return false
}

func (d *Controller) remoteRoutePolicyOpenPtr(key string) *bool {
	st := &d.RemoteHosts
	if st.RoutePolicyOpen == nil {
		st.RoutePolicyOpen = make(map[string]*bool)
	}
	if ptr, ok := st.RoutePolicyOpen[key]; ok {
		return ptr
	}
	ptr := new(bool)
	st.RoutePolicyOpen[key] = ptr
	return ptr
}

// remoteP2PRelayOption is one concrete relay the user can pin for this peer.
// Peer marks a relay the peer itself advertises, which is the only kind that is
// guaranteed to be reachable without changing the peer's configuration.
type remoteP2PRelayOption struct {
	URL   string
	Label string
	Peer  bool
}

func (d *Controller) remoteP2PRelayOptions(rec kongproto.HostRecord) []remoteP2PRelayOption {
	options := make([]remoteP2PRelayOption, 0, 4)
	index := make(map[string]int, 4)
	add := func(raw string, peer bool) {
		norm, err := meshconn.ValidateIrohRelayURL(raw)
		if err != nil {
			return
		}
		key := strings.ToLower(norm)
		if i, ok := index[key]; ok {
			if peer {
				options[i].Peer = true
			}
			return
		}
		index[key] = len(options)
		options = append(options, remoteP2PRelayOption{
			URL:   norm,
			Label: d.FormatIrohRelayDisplay(norm),
			Peer:  peer,
		})
	}
	add(rec.IrohRelayURL, true)
	p2p := kongproto.NormalizeHostP2PPolicy(rec.P2PPolicy)
	if p2p.RelayOnly() {
		add(p2p.RelayURL, false)
	}
	relays, _ := d.PersonalIrohRelaysSnapshot()
	for _, relay := range relays {
		if !relay.Enabled {
			continue
		}
		add(relay.URL, false)
	}
	return options
}

func sameIrohRelay(a, b string) bool {
	normA, errA := meshconn.ValidateIrohRelayURL(a)
	normB, errB := meshconn.ValidateIrohRelayURL(b)
	if errA != nil || errB != nil {
		return false
	}
	return strings.EqualFold(normA, normB)
}

func (d *Controller) setRemoteHostRoutePolicy(rec kongproto.HostRecord, policy kongproto.HostRoutePolicy) {
	policy = kongproto.NormalizeHostRoutePolicy(policy)
	if latest, ok := d.latestRemoteHostRecord(rec.ID); ok {
		rec = latest
	}
	d.host.SaveRemoteHostPolicies(rec, policy, rec.P2PPolicy)
}

func (d *Controller) setRemoteHostP2PPolicy(rec kongproto.HostRecord, policy kongproto.HostP2PPolicy) {
	policy = kongproto.NormalizeHostP2PPolicy(policy)
	if latest, ok := d.latestRemoteHostRecord(rec.ID); ok {
		rec = latest
	}
	d.host.SaveRemoteHostPolicies(rec, rec.RoutePolicy, policy)
}

// latestRemoteHostRecord returns the freshest copy of a host so changing one
// policy never clobbers the other with a stale snapshot.
func (d *Controller) latestRemoteHostRecord(id string) (kongproto.HostRecord, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return kongproto.HostRecord{}, false
	}
	for _, rec := range d.host.RemoteHostsSnapshot() {
		if strings.EqualFold(rec.ID, id) {
			return rec, true
		}
	}
	if store := d.host.BootstrapStore(); store != nil {
		for _, gw := range store.List() {
			if strings.EqualFold(gw.ID, id) {
				return bootstrapGatewayHostRecord(gw), true
			}
		}
	}
	return kongproto.HostRecord{}, false
}

func bootstrapGatewayHostRecord(gw gateway.BootstrapGateway) kongproto.HostRecord {
	label := gw.Label
	if gw.Card != nil {
		label = kit.FirstDisplayHostLabel(gw.Label, gw.Card.Label, gw.Card.Capabilities.Hostname)
	} else {
		label = kit.FirstDisplayHostLabel(gw.Label)
	}
	return kongproto.HostRecord{
		ID: gw.ID, HostID: gw.HostID, Label: label,
		Endpoints: gw.Endpoints, IrohRelayURL: gw.IrohRelayURL,
		IrohDirectAddrs: gw.IrohDirectAddrs, Card: gw.Card,
		Source: gw.Source, RoutePolicy: gw.RoutePolicy, P2PPolicy: gw.P2PPolicy,
	}
}

// remoteRoutePolicyChannelLabel names a route channel for the policy picker.
// The P2P channel is not the same thing as a direct Iroh path, so it uses the
// plain channel name instead of the "P2P Direct" path badge.
func remoteRoutePolicyChannelLabel(tx locales.Messages, channel string) string {
	if channel == kongproto.HostRouteChannelP2P {
		return "P2P"
	}
	return kit.TransportBadgeText(tx, channel)
}

// renderRemoteRoutePolicyButton renders the compact Auto / Fixed route picker
// used by the device row and the connection monitor. The popover also exposes
// the P2P relay-only policy when this host has a P2P channel.
func (d *Controller) renderRemoteRoutePolicyButton(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	rec kongproto.HostRecord,
	conn RemoteConnInfo,
	height float32,
	keyPrefix string,
) {
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	policy := kongproto.NormalizeHostRoutePolicy(rec.RoutePolicy)
	fixed := policy.FixedChannel()
	channels := remoteRoutePolicyChannels(rec, conn)
	label := tx.RemoteRoutePolicyAuto()
	if fixed != "" {
		label = tx.RemoteRoutePolicyFixedFmt(remoteRoutePolicyChannelLabel(tx, fixed))
	}
	key := keyPrefix + "-" + rec.ID
	btn := kit.SettingsButton(c, key, p, label).
		MinHeight(height).
		Tooltip(tx.RemoteRoutePolicyTitle())
	if fixed != "" {
		btn.Tooltip(tx.RemoteRoutePolicyFixedDetail())
	}
	openPtr := d.remoteRoutePolicyOpenPtr(key)
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		*openPtr = !*openPtr
		d.host.InvalidateAllWindows()
	})
	kit.PhonePopoverOrSheet(c, btn, kit.PhonePopoverSheetOpts{
		Key:              key + "-sheet",
		Open:             openPtr,
		Title:            tx.RemoteRoutePolicyTitle(),
		SheetBg:          popupColor,
		BorderCol:        t.Text.Alpha(.12),
		DragHeaderHeight: 56,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Label(tx.RemoteRoutePolicyTitle()).Width(272).Padding(6).Radius(12).
				Background(popupColor).Border(1, t.Text.Alpha(.12)).
				Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
				AttachTo(btn, ui.AnchorBottomEnd, ui.AnchorTopEnd).AttachEdgeMargin(6)
		} else {
			ui.Text(c, tx.RemoteRoutePolicyTitle()).FontSize(15).FontWeight(600).
				TextColor(p.Text).Padding(2, 4, 6, 4).SingleLine()
		}
		rowH := d.host.TouchControlSize(c, 32)
		rowFont := float32(12.5)
		if sheet {
			rowH = max(rowH, 46)
			rowFont = 14
		}
		renderChoice := func(key, lbl, detail string, active bool, onSelect func()) {
			row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(rowH).
				Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
				Label(lbl).AccessSelected(active)
			if active {
				row.Background(p.Accent.Alpha(.14))
			} else if kit.TouchHover(c, row) {
				row.Background(t.Text.Alpha(.06))
			}
			row.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				*openPtr = false
				onSelect()
			})
			row.Children(func() {
				ui.Column(c).MinWidth(0).Gap(1).Children(func() {
					col := p.Text
					if active {
						col = p.Accent
					}
					ui.Text(c, lbl).FontSize(rowFont).FontWeight(500).TextColor(col).SingleLine()
					if detail != "" {
						ui.Text(c, detail).FontSize(10.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Tooltip(detail)
					}
				})
				if active {
					ui.Box(c).Grow(1)
					ui.Text(c, "✓").FontSize(12).FontWeight(600).TextColor(p.Accent).Shrink(0)
				}
			})
		}
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			renderChoice(
				"remote-route-policy-auto-"+rec.ID,
				tx.RemoteRoutePolicyAuto(),
				tx.RemoteRoutePolicyAutoDetail(),
				fixed == "",
				func() { d.setRemoteHostRoutePolicy(rec, kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto}) },
			)
			if len(channels) > 0 {
				ui.Text(c, tx.RemoteRoutePolicyFixedHint()).FontSize(10.5).
					TextColor(p.Muted).Padding(6, 9, 2, 9)
			}
			for _, ch := range channels {
				channel := ch
				renderChoice(
					"remote-route-policy-ch-"+rec.ID+"-"+channel,
					remoteRoutePolicyChannelLabel(tx, channel),
					"",
					fixed == channel,
					func() {
						d.setRemoteHostRoutePolicy(rec, kongproto.HostRoutePolicy{
							Mode:    kongproto.HostRouteModeFixed,
							Channel: channel,
						})
					},
				)
			}
			if !remoteRoutePolicyHasChannel(channels, kongproto.HostRouteChannelP2P) {
				return
			}
			ui.Box(c).Height(1).FillWidth().Margin(4, 4).Background(t.Text.Alpha(.08))
			ui.Text(c, tx.RemoteP2PPolicyTitle()).FontSize(10.5).FontWeight(600).
				TextColor(p.Muted).Padding(6, 9, 2, 9)
			p2p := kongproto.NormalizeHostP2PPolicy(rec.P2PPolicy)
			relayOnly := p2p.RelayOnly()
			relayOptions := d.remoteP2PRelayOptions(rec)
			activeRelay := strings.TrimSpace(p2p.RelayURL)
			if relayOnly && activeRelay == "" && len(relayOptions) > 0 && relayOptions[0].Peer {
				activeRelay = relayOptions[0].URL
			}
			renderChoice(
				"remote-p2p-policy-auto-"+rec.ID,
				tx.RemoteP2PPolicyAuto(),
				"",
				!relayOnly,
				func() {
					d.setRemoteHostP2PPolicy(rec, kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto})
				},
			)
			for i, option := range relayOptions {
				relay := option
				detail := tx.RemoteP2PRelayNeedsPeer()
				if relay.Peer {
					detail = tx.RemoteP2PRelayPeerDetail()
				}
				renderChoice(
					"remote-p2p-policy-relay-"+rec.ID+"-"+strconv.Itoa(i),
					relay.Label,
					detail,
					relayOnly && sameIrohRelay(activeRelay, relay.URL),
					func() {
						d.setRemoteHostP2PPolicy(rec, kongproto.HostP2PPolicy{
							Mode:     kongproto.HostP2PRouteModeRelayOnly,
							RelayURL: relay.URL,
						})
					},
				)
			}
			if len(relayOptions) == 0 {
				ui.Text(c, tx.RemoteP2PRelayNone()).FontSize(10.5).TextColor(p.Muted).
					Padding(6, 12, 4, 9)
				return
			}
		})
	})
}
