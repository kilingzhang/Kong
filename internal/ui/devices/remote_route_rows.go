package devices

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
	"kong/locales"
)

type remoteRoutesToggleBarArgs struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	hostID        string
	hostRec       kongproto.HostRecord
	conn          RemoteConnInfo
	toggleLbl     string
	toggleH       float32
	routeCount    int
	expanded      bool
	anyProbing    bool
	allProbing    bool
	disableMotion bool
}

type remoteHostRoutesCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	hostRec       kongproto.HostRecord
	conn          RemoteConnInfo
	segmentColor  ui.Color
	activeRowWash ui.Color
	routeDivider  ui.Color
	actH          float32
	routeCount    int
	desktop       bool
	canReorder    bool
	disableMotion bool
}

func (d *Controller) mergeRemoteHostRouteList(hostRec kongproto.HostRecord, conn RemoteConnInfo) ([]RouteEndpointState, []meshconn.ChannelStatus) {
	routeList := slices.Clone(conn.Routes)
	if len(routeList) != len(hostRec.Endpoints) {
		routeList = d.host.BuildInitialRouteStates(hostRec.Endpoints, d.host.LocalServerSnapshot().Status.Network)
	}
	chByKey := make(map[string]meshconn.ChannelStatus, len(conn.ChannelStatuses))
	for _, cs := range conn.ChannelStatuses {
		key := normalizeRouteChannelKey(cs.Channel)
		if key != "" {
			chByKey[key] = cs
		}
	}
	coveredChannels := make(map[string]bool, len(routeList))
	for i := range routeList {
		// Active is a per-snapshot fact. Clearing it here prevents an old
		// channel from keeping its active badge after traffic moved to a
		// different route.
		routeList[i].Active = false
		key := normalizeRouteChannelKey(routeList[i].Transport)
		if routeList[i].SubnetRouted {
			key = meshconn.ChannelLAN
		}
		if key != "" {
			coveredChannels[key] = true
		}
		if cs, ok := chByKey[key]; ok {
			if cs.Active {
				routeList[i].Active = true
				if cs.RTTMs > 0 && routeList[i].RTTMs == 0 {
					routeList[i].RTTMs = int64(cs.RTTMs)
				}
			}
			if cs.LastError != "" && routeList[i].LastErr == "" {
				routeList[i].LastErr = cs.LastError
			}
			if cs.SkippedReason != "" && !routeList[i].Active {
				routeList[i].SkippedReason = cs.SkippedReason
			}
		}
	}
	var extraChannels []meshconn.ChannelStatus
	for _, cs := range conn.ChannelStatuses {
		key := normalizeRouteChannelKey(cs.Channel)
		if key == "" || coveredChannels[key] {
			continue
		}
		coveredChannels[key] = true
		extraChannels = append(extraChannels, cs)
	}

	return routeList, extraChannels
}

func (d *Controller) renderRemoteRoutesToggleBar(c *ui.Context, args remoteRoutesToggleBarArgs) {
	t, p, tx := args.t, args.p, args.tx
	toggleLbl, toggleH := args.toggleLbl, args.toggleH
	expanded, anyProbing, allProbing, disableMotion := args.expanded, args.anyProbing, args.allProbing, args.disableMotion
	st := &d.RemoteHosts
	hostID := args.hostID
	ui.Row(c.Key("remote-routes-bar-" + hostID)).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
		routeBtn := ui.ButtonBase(c.Key("remote-routes-toggle-"+hostID)).
			Height(toggleH).Padding(0, 8, 0, 6).Margin(0, 0, 0, -6).Radius(6).Shrink(0).
			AlignItems(ui.Center).Justify(ui.Start).
			Label(toggleLbl).Expanded(expanded).
			OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				if st.Disc.RoutesExpanded == nil {
					st.Disc.RoutesExpanded = make(map[string]bool)
				}
				st.Disc.RoutesExpanded[hostID] = !st.Disc.RoutesExpanded[hostID]
				d.host.InvalidateAllWindows()
			})
		hovered := kit.TouchHover(c, routeBtn)
		switch {
		case routeBtn.Pressed():
			routeBtn.Background(p.Pressed)
		case hovered:
			routeBtn.Background(p.Hover)
		}
		kit.ApplyInteractivePressScale(c, routeBtn, 0.97, 0.95, disableMotion)

		targetDeg := float32(0)
		if expanded {
			targetDeg = 90
		}
		var chevDeg float32
		if disableMotion {
			chevDeg = routeBtn.Jump("routes-chev-deg", targetDeg)
		} else {
			chevDeg = routeBtn.AnimateTo("routes-chev-deg", targetDeg, d.host.DisclosureAnim(c))
		}
		labelColor := p.Muted
		if expanded || hovered {
			labelColor = p.Text
		}
		routeBtn.Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				kit.RenderDisclosureChevron(c, 11, 0.68, chevDeg, labelColor)
				ui.Text(c, toggleLbl).FontSize(11.5).FontWeight(500).TextColor(labelColor).SingleLine()
			})
		})

		d.renderRemoteRoutePolicyButton(c, p, tx, args.hostRec, args.conn, toggleH, "remote-route-policy")

		if expanded && args.routeCount > 1 {
			ui.Box(c).Grow(1)
			allLbl := tx.RemoteRoutesTestAll()
			if allProbing {
				allLbl = tx.RemoteRouteTesting()
			}
			allBtn := ui.ButtonBase(c.Key("remote-routes-test-all-"+hostID)).
				Height(toggleH).Padding(0, 8).Margin(0, -8, 0, 0).Radius(6).Shrink(0).Center().
				Label(allLbl).Disabled(anyProbing).
				OnClick(func() {
					kit.PlayTouchHapticSelection(c)
					d.host.PingAllEndpointsAsync(hostID)
				})
			allHovered := !anyProbing && kit.TouchHover(c, allBtn)
			if anyProbing {
				if !allProbing {
					allBtn.Opacity(0.45)
				}
			} else {
				switch {
				case allBtn.Pressed():
					allBtn.Background(p.Pressed)
				case allHovered:
					allBtn.Background(p.Hover)
				}
				kit.ApplyInteractivePressScale(c, allBtn, 0.96, 0.95, disableMotion)
			}
			allBtn.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					if allProbing {
						kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
					}
					fg := p.Muted
					if allHovered {
						fg = p.Text
					}
					ui.Text(c, allLbl).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
				})
			})
		}
	})
}

func (d *Controller) renderRemoteRouteReorderButtons(c *ui.Context, rc *remoteHostRoutesCtx, idxCopy int) {
	p, tx, hostRec, actH, disableMotion := rc.p, rc.tx, rc.hostRec, rc.actH, rc.disableMotion
	renderMoveBtn := func(key, label string, deg float32, disabled bool, delta int) {
		mb := ui.ButtonBase(c.Key(key)).Size(actH, actH).Radius(6).Center().Shrink(0).
			Label(label).Tooltip(label).Disabled(disabled).
			OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				d.host.MoveHostEndpoint(hostRec, idxCopy, delta)
			})
		iconCol := p.Muted
		if disabled {
			iconCol = p.Muted.Alpha(.38)
		} else {
			switch {
			case mb.Pressed():
				mb.Background(p.Pressed)
				iconCol = p.Text
			case kit.TouchHover(c, mb):
				mb.Background(p.Hover)
				iconCol = p.Text
			}
			kit.ApplyInteractivePressScale(c, mb, 0.94, 0.92, disableMotion)
		}
		mb.Children(func() {
			kit.RenderDisclosureChevron(c, 11, 0.78, deg, iconCol)
		})
	}
	renderMoveBtn(fmt.Sprintf("remote-route-up-%s-%d", hostRec.ID, idxCopy), tx.RemoteRouteMoveUp(), -90, idxCopy == 0, -1)
	renderMoveBtn(fmt.Sprintf("remote-route-down-%s-%d", hostRec.ID, idxCopy), tx.RemoteRouteMoveDown(), 90, idxCopy == rc.routeCount-1, +1)
}

// renderRemoteRoutePinButton pins this device to one route. Pinning is the
// only alternative to Auto: a pinned route that cannot be dialed reports the
// failure instead of falling back to another channel.
func (d *Controller) renderRemoteRoutePinButton(c *ui.Context, rc *remoteHostRoutesCtx, key, channel string) {
	p, tx, hostRec, actH, disableMotion := rc.p, rc.tx, rc.hostRec, rc.actH, rc.disableMotion
	channel = normalizeRouteChannelKey(channel)
	if channel == "" {
		return
	}
	fixed := kongproto.NormalizeHostRoutePolicy(hostRec.RoutePolicy).FixedChannel()
	pinned := fixed == channel
	lbl := tx.RemoteRoutePolicyPin()
	if pinned {
		lbl = tx.RemoteRoutePolicyPinned()
	}
	btn := ui.ButtonBase(c.Key(key)).Height(actH).Padding(0, 8).Radius(6).Center().Shrink(0).
		Label(lbl).Tooltip(tx.RemoteRoutePolicyPinTooltip())
	if pinned {
		btn.Background(p.Accent.Alpha(.16)).Border(1, p.Accent.Alpha(.38))
	} else if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	if !pinned {
		kit.ApplyInteractivePressScale(c, btn, 0.96, 0.95, disableMotion)
	}
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		d.setRemoteHostRoutePolicy(hostRec, kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: channel,
		})
	})
	btn.Children(func() {
		col := p.Text
		if pinned {
			col = p.Accent
		}
		ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
	})
}

func (d *Controller) renderRemoteRouteCopyAndTestButtons(c *ui.Context, rc *remoteHostRoutesCtx, idxCopy int, route RouteEndpointState) {
	t, p, tx, hostRec := rc.t, rc.p, rc.tx, rc.hostRec
	segmentColor, actH, disableMotion := rc.segmentColor, rc.actH, rc.disableMotion
	services := c.Services()
	now := c.Now()
	copiedUntil := ui.Local(c.Root(), "remote-route-copied-"+hostRec.ID+"|"+route.Endpoint, func() time.Time { return time.Time{} })
	isCopied := false
	if rem := copiedUntil.Sub(now); rem > 0 {
		isCopied = true
		c.After(rem)
	}
	copyLbl := tx.RemoteRouteCopy()
	if isCopied {
		copyLbl = tx.RemoteRouteCopied()
	}
	copyBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-route-copy-%s-%d", hostRec.ID, idxCopy))).
		Size(actH, actH).Radius(6).Center().Shrink(0).
		Label(copyLbl).Tooltip(copyLbl).
		OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			services.WriteClipboard(route.Endpoint)
			*copiedUntil = c.Now().Add(2 * time.Second)
			d.host.InvalidateAllWindows()
		})
	copyCol := p.Muted
	if isCopied {
		copyCol = p.Success
	} else if copyBtn.Pressed() {
		copyBtn.Background(p.Pressed)
		copyCol = p.Text
	} else if kit.TouchHover(c, copyBtn) {
		copyBtn.Background(p.Hover)
		copyCol = p.Text
	}
	kit.ApplyInteractivePressScale(c, copyBtn, 0.94, 0.92, disableMotion)
	copyBtn.Children(func() {
		if isCopied {
			kit.CopiedIcon.StandardView(c, copyCol)
		} else {
			kit.CopyIcon.StandardView(c, copyCol)
		}
	})

	testLbl := tx.RemoteRouteTest()
	if route.Probing {
		testLbl = tx.RemoteRouteTesting()
	}
	testBtn := ui.ButtonBase(c.Key(fmt.Sprintf("remote-route-test-%s-%d", hostRec.ID, idxCopy))).
		Height(actH).Padding(0, 9).Radius(6).Center().Shrink(0).
		Label(testLbl).Disabled(route.Probing).
		OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			d.host.PingSingleEndpointAsync(hostRec.ID, idxCopy)
		})
	testHovered := !route.Probing && kit.TouchHover(c, testBtn)
	testPressed := !route.Probing && testBtn.Pressed()
	testBtn.Background(kit.SettingsButtonFill(t, segmentColor, testHovered, testPressed)).
		Border(1, t.Text.Alpha(.11))
	if !route.Probing {
		kit.ApplyInteractivePressScale(c, testBtn, 0.96, 0.95, disableMotion)
	}
	testBtn.Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
			if route.Probing {
				kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, disableMotion)
				ui.Text(c, testLbl).FontSize(11.5).TextColor(p.Muted).SingleLine()
			} else {
				ui.Text(c, testLbl).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			}
		})
	})
}

func (d *Controller) renderRemoteRouteEndpointRow(c *ui.Context, rc *remoteHostRoutesCtx, idxCopy int, route RouteEndpointState) {
	t, p, tx, hostRec := rc.t, rc.p, rc.tx, rc.hostRec
	activeRowWash, desktop, canReorder := rc.activeRowWash, rc.desktop, rc.canReorder
	dotColor := p.Muted.Alpha(.38)
	switch {
	case route.Probing:
		dotColor = p.Warning
	case route.LastErr != "":
		dotColor = p.Danger
	case route.Active:
		dotColor = p.Success
	case route.SkippedReason == meshconn.SkipLANPathCooldown || route.SkippedReason == meshconn.SkipMissingRelaySecret:
		dotColor = p.Warning
	}
	renderRouteDot := func() {
		showHalo := route.Active && !route.Probing && route.LastErr == ""
		ui.Box(c).Size(12, 12).Center().Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			dot := ui.Rect{X: r.X + 2.75, Y: r.Y + 2.75, W: 6.5, H: 6.5}
			if showHalo {
				halo := ui.Rect{X: r.X + 0.5, Y: r.Y + 0.5, W: 11, H: 11}
				pt.Fill(halo, dotColor.Alpha(.18), halo.W/2)
			}
			pt.Fill(dot, dotColor, dot.W/2)
		})
	}

	irohKind := route.IrohPathKind
	if irohKind == "" && route.Active {
		irohKind = rc.conn.IrohPathKind
	}
	tsRelay, tsDirect := "", ""
	if route.Active && strings.EqualFold(route.Transport, "tailscale") {
		tsRelay = rc.conn.TailscaleRelay
		tsDirect = rc.conn.TailscaleDirectAddr
	}
	routeBadge, isRelay := kit.TransportPathBadgeWithSubnet(
		tx, route.Transport, irohKind, tsRelay, tsDirect,
		route.Active && rc.conn.Connected, route.SubnetRouted,
	)
	renderRouteBadge := func() {
		badge := ui.Box(c).Height(20).Padding(0, 7).Radius(5).Center().Shrink(0)
		if desktop {
			badge.MinWidth(70)
		}
		badgeTextColor := p.Text.Alpha(.82)
		if route.Active {
			if isRelay {
				badge.Background(p.WarningContainer).Border(1, p.Warning.Alpha(.24))
				badgeTextColor = p.WarningOnContainer
			} else {
				badge.Background(p.SuccessContainer).Border(1, p.Success.Alpha(.24))
				badgeTextColor = p.SuccessOnContainer
			}
		} else {
			badge.Background(t.Text.Alpha(.055)).Border(1, t.Text.Alpha(.08))
		}
		badge.Children(func() {
			ui.Text(c, routeBadge).FontSize(10.5).FontWeight(500).TextColor(badgeTextColor).SingleLine()
		})
	}

	renderRouteStatus := func(singleLine bool) {
		switch {
		case route.Probing:
			ui.Text(c, tx.RemoteRouteTesting()).FontSize(11).TextColor(p.Muted).SingleLine()
		case route.LastErr != "":
			errTxt := ui.Text(c, route.LastErr).FontSize(11).TextColor(p.Danger).Tooltip(route.LastErr).Selectable()
			if singleLine {
				errTxt.SingleLine().Ellipsis("…")
			}
		case route.Active && route.RTTMs > 0:
			ui.Text(c, fmt.Sprintf("%s · %d ms", tx.RemoteRouteActive(), route.RTTMs)).
				FontSize(11).FontFeatures("tnum").TextColor(p.Success).SingleLine()
		case route.Active:
			ui.Text(c, tx.RemoteRouteActive()).FontSize(11).TextColor(p.Success).SingleLine()
		case route.RTTMs > 0:
			ui.Text(c, fmt.Sprintf("%d ms", route.RTTMs)).
				FontSize(11).FontFeatures("tnum").TextColor(p.Muted).SingleLine()
		case route.SkippedReason != "":
			skipCol := p.Muted.Alpha(.78)
			if route.SkippedReason == meshconn.SkipLANPathCooldown || route.SkippedReason == meshconn.SkipMissingRelaySecret {
				skipCol = p.Warning
			}
			skipTxt := ui.Text(c, remoteChannelSkipReasonText(tx, route.SkippedReason)).
				FontSize(11).TextColor(skipCol)
			if singleLine {
				skipTxt.SingleLine().Ellipsis("…")
			}
		default:
			ui.Text(c, tx.RemoteRouteStandby()).FontSize(11).TextColor(p.Muted.Alpha(.72)).SingleLine()
		}
	}

	pinChannel := route.Transport
	if route.SubnetRouted {
		pinChannel = meshconn.ChannelLAN
	}

	renderReorderButtons := func() { d.renderRemoteRouteReorderButtons(c, rc, idxCopy) }
	renderCopyAndTestButtons := func() { d.renderRemoteRouteCopyAndTestButtons(c, rc, idxCopy, route) }

	if desktop {
		row := ui.Row(c.Key(fmt.Sprintf("remote-route-%s-%d", hostRec.ID, idxCopy))).
			FillWidth().Padding(9, 12).Gap(10).AlignItems(ui.Center)
		if route.Active {
			row.Background(activeRowWash)
		}
		row.Children(func() {
			if rc.routeCount > 1 {
				ui.Text(c, fmt.Sprintf("%d", idxCopy+1)).
					FontSize(10.5).Font(d.host.MonoFontFamily()).FontFeatures("tnum").
					TextColor(p.Muted.Alpha(.72)).Width(12).TextAlign(ui.End).Shrink(0)
			}
			renderRouteDot()
			renderRouteBadge()
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, route.Endpoint).FontSize(12).Font(d.host.MonoFontFamily()).
					TextColor(p.Text).SingleLine().Ellipsis("…").Tooltip(route.Endpoint)
				renderRouteStatus(true)
			})
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				if canReorder {
					renderReorderButtons()
				}
				d.renderRemoteRoutePinButton(c, rc, fmt.Sprintf("remote-route-pin-%s-%d", hostRec.ID, idxCopy), pinChannel)
				renderCopyAndTestButtons()
			})
		})
	} else {
		row := ui.Column(c.Key(fmt.Sprintf("remote-route-%s-%d", hostRec.ID, idxCopy))).
			FillWidth().Padding(10, 12).Gap(6)
		if route.Active {
			row.Background(activeRowWash)
		}
		row.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if rc.routeCount > 1 {
					ui.Text(c, fmt.Sprintf("%d", idxCopy+1)).
						FontSize(10.5).Font(d.host.MonoFontFamily()).FontFeatures("tnum").
						TextColor(p.Muted.Alpha(.72)).Shrink(0)
				}
				renderRouteDot()
				renderRouteBadge()
				ui.Box(c).Grow(1)
				if route.LastErr == "" {
					renderRouteStatus(true)
				}
			})
			if canReorder {
				ui.Text(c, route.Endpoint).FontSize(12).Font(d.host.MonoFontFamily()).
					TextColor(p.Text).SingleLine().Ellipsis("…").Tooltip(route.Endpoint).FillWidth()
				if route.LastErr != "" {
					renderRouteStatus(false)
				}
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					renderReorderButtons()
					ui.Box(c).Grow(1)
					d.renderRemoteRoutePinButton(c, rc, fmt.Sprintf("remote-route-pin-%s-%d", hostRec.ID, idxCopy), pinChannel)
					renderCopyAndTestButtons()
				})
			} else {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, route.Endpoint).FontSize(12).Font(d.host.MonoFontFamily()).
						TextColor(p.Text).SingleLine().Ellipsis("…").Tooltip(route.Endpoint).
						Grow(1).MinWidth(0)
					ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
						d.renderRemoteRoutePinButton(c, rc, fmt.Sprintf("remote-route-pin-%s-%d", hostRec.ID, idxCopy), pinChannel)
						renderCopyAndTestButtons()
					})
				})
				if route.LastErr != "" {
					renderRouteStatus(false)
				}
			}
		})
	}
}

func (d *Controller) renderRemoteExtraChannelRow(c *ui.Context, rc *remoteHostRoutesCtx, ch meshconn.ChannelStatus) {
	t, p, tx, hostRec, activeRowWash, desktop := rc.t, rc.p, rc.tx, rc.hostRec, rc.activeRowWash, rc.desktop
	dotCol := p.Muted.Alpha(.38)
	statusTxt := tx.RemoteRouteStandby()
	statusCol := p.Muted.Alpha(.72)
	switch {
	case ch.Active && ch.RTTMs > 0:
		dotCol = p.Success
		statusTxt = fmt.Sprintf("%s · %d ms", tx.RemoteRouteActive(), ch.RTTMs)
		statusCol = p.Success
	case ch.Active:
		dotCol = p.Success
		statusTxt = tx.RemoteRouteActive()
		statusCol = p.Success
	case ch.LastError != "":
		dotCol = p.Danger
		statusTxt = ch.LastError
		statusCol = p.Danger
	case ch.SkippedReason != "":
		statusTxt = remoteChannelSkipReasonText(tx, ch.SkippedReason)
		statusCol = p.Muted.Alpha(.78)
		if ch.SkippedReason == meshconn.SkipLANPathCooldown || ch.SkippedReason == meshconn.SkipMissingRelaySecret {
			dotCol = p.Warning
			statusCol = p.Warning
		}
	}
	badgeLbl := kit.TransportBadgeText(tx, normalizeRouteChannelKey(ch.Channel))
	row := ui.Row(c.Key(fmt.Sprintf("remote-channel-%s-%s", hostRec.ID, ch.Channel))).
		FillWidth().Padding(8, 12).Gap(10).AlignItems(ui.Center)
	if ch.Active {
		row.Background(activeRowWash)
	}
	row.Children(func() {
		ui.Box(c).Size(12, 12).Center().Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			dot := ui.Rect{X: r.X + 2.75, Y: r.Y + 2.75, W: 6.5, H: 6.5}
			pt.Fill(dot, dotCol, dot.W/2)
		})
		badge := ui.Box(c).Height(20).Padding(0, 7).Radius(5).Center().Shrink(0).
			Background(t.Text.Alpha(.055)).Border(1, t.Text.Alpha(.08))
		if desktop {
			badge.MinWidth(70)
		}
		badge.Children(func() {
			ui.Text(c, badgeLbl).FontSize(10.5).FontWeight(500).TextColor(p.Text.Alpha(.78)).SingleLine()
		})
		ui.Text(c, statusTxt).FontSize(11).TextColor(statusCol).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		d.renderRemoteRoutePinButton(c, rc, "remote-channel-pin-"+hostRec.ID+"-"+ch.Channel, ch.Channel)
	})
}
