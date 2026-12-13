package sidebar

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func agentSidebarScroll(c *ui.Context, key string, scroll *ui.ScrollState) ui.Element {
	list := ui.Scroll(c.Key(key)).Grow(1).MinHeight(0).MinWidth(0).TrackScroll(scroll)
	if kit.UsesTouchControls(c) {
		list.ScrollbarAxes(false, true)
		return list
	}
	// Avoid MaskLinearGradient on the always-visible sidebar scroll container:
	// gradient clip masks force CPU software ClipMask rasterization on every
	// rounded child inside the sidebar on every frame of every workspace page.
	list.Scrollbars(false)
	return list
}

type sidebarSectionArgs struct {
	t               *ui.Theme
	p               kit.Palette
	sideTones       kit.AgentSidebarTones
	m               kit.UIMetrics
	tx              locales.Messages
	families        []SessionFamily
	activeSessionID string
	previews        *sidebarPreviewRequests
	scrollY         float32
	viewH           float32
	sectionY        float32
	showEmptyHint   bool
	drag            *sidebarDragFrame
}

type agentSidebarDrawerHeaderSpec struct {
	key      string
	label    string
	count    int
	prog     float32
	alerts   DrawerAlertSummary
	onToggle func()
}

func (s *Controller) renderAgentPinnedShelf(c *ui.Context, sec sidebarSectionArgs) {
	rowGap := float32(2)
	if s.h.UsesPhoneSessionRoot() {
		rowGap = 6
	}
	rowsTopY := sec.sectionY + s.sidebarShelfHeaderHeight() + rowGap
	ui.Column(c.Key("sidebar-pinned-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
		s.renderAgentShelfHeader(c, sec.sideTones, sec.m, "sidebar-pinned-hdr", sec.tx.SidebarPinnedShelf())
		s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{t: sec.t, p: sec.p, m: sec.m, tx: sec.tx, families: sec.families, activeSessionID: sec.activeSessionID, keyPrefix: "pin-sess-", compact: false, trackRecentPos: false, previews: sec.previews, scrollY: sec.scrollY, viewH: sec.viewH, rowsTopY: rowsTopY, rowGap: rowGap, drag: sec.drag})
	})
}

func (s *Controller) renderAgentRecentsShelf(c *ui.Context, sec sidebarSectionArgs) {
	rowGap := float32(2)
	if s.h.UsesPhoneSessionRoot() {
		rowGap = 6
	}
	if len(sec.families) > 0 {
		rowsTopY := sec.sectionY + s.sidebarShelfHeaderHeight() + rowGap
		var settleIDs []string
		if !s.h.UsesPhoneSessionRoot() {
			settleIDs = s.recentsSettleableIDs(sec.families)
		}
		ui.Column(c.Key("sidebar-recents-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
			if s.h.UsesPhoneSessionRoot() {
				s.renderAgentShelfHeader(c, sec.sideTones, sec.m, "sidebar-recents-hdr", sec.tx.SidebarRecentsShelf())
			} else {
				var settleAction func(bool)
				if len(settleIDs) > 0 {
					ids := settleIDs
					settleAction = func(hdrHovered bool) {
						tip := sec.tx.SidebarSettleReadTooltip(len(ids))
						btn := ui.ButtonBase(c.Key("sidebar-recents-settle-read")).
							Height(18).Padding(0, 6).Radius(5).Gap(3).
							AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
							Label(sec.tx.SidebarSettleRead()).Tooltip(tip)
						tone := sec.sideTones.Meta
						if hdrHovered {
							tone = sec.sideTones.TitleRecede
						}
						if btn.Pressed() {
							btn.Background(sec.p.Pressed)
							tone = sec.p.Text
						} else if btn.Hovered() {
							btn.Background(sec.p.Hover)
							tone = sec.p.Text
						}
						kit.ApplyHoverColorTransition(c, btn)
						btn.Children(func() {
							kit.AgentSettleCheckIcon.DrawView(c, 11, tone, 0, true)
							ui.Text(c, sec.tx.SidebarSettleRead()).
								FontSize(max(10.5, sec.m.FontSize-2.5)).FontWeight(500).
								TextColor(tone).SingleLine().Shrink(0)
						})
						btn.OnClick(func() {
							s.h.TouchHapticSelection(c)
							s.RequestBatchSettleRead(ids)
						})
					}
				}
				s.renderDesktopShelfHeaderWithCount(c, sec, "sidebar-recents-hdr", sec.tx.SidebarRecentsShelf(), len(sec.families), settleAction)
			}
			s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{t: sec.t, p: sec.p, m: sec.m, tx: sec.tx, families: sec.families, activeSessionID: sec.activeSessionID, keyPrefix: "sess-", compact: false, trackRecentPos: true, previews: sec.previews, scrollY: sec.scrollY, viewH: sec.viewH, rowsTopY: rowsTopY, rowGap: rowGap, drag: sec.drag})
		})
	} else if sec.showEmptyHint {
		ui.Row(c.Key("sidebar-empty-sessions")).Padding(8, 10).MinWidth(0).Children(func() {
			ui.Text(c, sec.tx.AgentNoSessionsHint()).FontSize(max(12, sec.m.FontSize-1)).TextColor(sec.sideTones.Meta)
		})
	}
}

func (s *Controller) renderDesktopShelfHeaderWithCount(
	c *ui.Context,
	sec sidebarSectionArgs,
	key string,
	label string,
	count int,
	trailingAction func(hdrHovered bool),
) {
	hdr := ui.Row(c.Key(key)).Height(20).Padding(0, 8).Gap(5).AlignItems(ui.Center)
	hovered := hdr.Hovered()
	hdr.Children(func() {
		ui.Text(c, label).FontSize(max(11, sec.m.FontSize-2)).FontWeight(500).
			TextColor(sec.sideTones.Section).SingleLine().Grow(1).MinWidth(0)
		if trailingAction != nil {
			trailingAction(hovered)
		}
		if count > 0 {
			kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(count)).FontSize(max(10.5, sec.m.FontSize-2.5)).FontWeight(400).
				FontFeatures("tnum").TextColor(sec.sideTones.Meta).SingleLine().Shrink(0), false)
		}
	})
}

func (s *Controller) renderDrawerAlertBadges(c *ui.Context, sec sidebarSectionArgs, alerts DrawerAlertSummary, showRunning bool) {
	statusColors := kit.SidebarSessionStatusColors(sec.t.Dark)
	fontSize := max(float32(10.5), sec.m.FontSize-2.5)
	attn := alerts.Pending + alerts.Stalled
	if attn > 0 {
		ui.Row(c).Gap(2.5).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(statusColors.Pending).Shrink(0)
			ui.Text(c, strconv.Itoa(attn)).FontSize(fontSize).FontWeight(500).
				FontFeatures("tnum").TextColor(statusColors.Pending).SingleLine()
		})
	}
	if alerts.Failed > 0 {
		ui.Row(c).Gap(2.5).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(statusColors.Failed).Shrink(0)
			ui.Text(c, strconv.Itoa(alerts.Failed)).FontSize(fontSize).FontWeight(500).
				FontFeatures("tnum").TextColor(statusColors.Failed).SingleLine()
		})
	}
	if showRunning && alerts.Running > 0 {
		ui.Row(c).Gap(2.5).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(statusColors.Running).Shrink(0)
			ui.Text(c, strconv.Itoa(alerts.Running)).FontSize(fontSize).FontWeight(500).
				FontFeatures("tnum").TextColor(statusColors.Running).SingleLine()
		})
	}
	if alerts.Unread > 0 && attn == 0 && alerts.Failed == 0 {
		ui.Row(c).Gap(2.5).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(statusColors.Completed).Shrink(0)
			ui.Text(c, strconv.Itoa(alerts.Unread)).FontSize(fontSize).FontWeight(500).
				FontFeatures("tnum").TextColor(statusColors.Completed).SingleLine()
		})
	}
}

type agentCollapsibleDrawerSpec struct {
	drawerKey  string
	progKey    string
	isOpen     bool
	hdrKey     string
	rowsPrefix string
	alerts     DrawerAlertSummary
	onToggle   func()
}

func (s *Controller) renderAgentCollapsibleDrawerVal(
	c *ui.Context,
	sec sidebarSectionArgs,
	spec agentCollapsibleDrawerSpec,
) {
	const rowGap = 2
	drawerKey, progKey, isOpen := spec.drawerKey, spec.progKey, spec.isOpen
	hdrKey, rowsPrefix, alerts, onToggle := spec.hdrKey, spec.rowsPrefix, spec.alerts, spec.onToggle
	group := s.agentSidebarDrawer(c, sec.p, drawerKey)
	prog := kit.Progress(group, progKey, isOpen, s.h.Motion(), c)
	rowsTopY := sec.sectionY + 3 + s.h.TouchControlSize(c, RowHeight) + 1
	label := sec.tx.SidebarWorkingShelf()
	switch progKey {
	case "sched-open":
		label = sec.tx.SidebarScheduledShelf()
	case "older-open":
		label = sec.tx.SidebarOlderShelf()
	}
	group.Children(func() {
		s.renderAgentDrawerHeader(c, sec, agentSidebarDrawerHeaderSpec{
			key: hdrKey, label: label, count: len(sec.families), prog: prog,
			alerts: alerts, onToggle: onToggle,
		})
		if isOpen || prog > 0.005 {
			clip := ui.Column(c.Key(drawerKey + "-rows")).MinWidth(0).Shrink(0)
			switch progKey {
			case "sched-open":
				clip = ui.Column(c.Key("sidebar-scheduled-rows")).MinWidth(0).Shrink(0)
			case "older-open":
				clip = ui.Column(c.Key("sidebar-older-rows")).MinWidth(0).Shrink(0)
			case "work-open":
				clip = ui.Column(c.Key("sidebar-working-rows")).MinWidth(0).Shrink(0)
			}
			var content ui.Element
			clip.Children(func() {
				contentKey := drawerKey + "-content"
				switch progKey {
				case "sched-open":
					contentKey = "sidebar-scheduled-content"
				case "older-open":
					contentKey = "sidebar-older-content"
				case "work-open":
					contentKey = "sidebar-working-content"
				}
				content = ui.Column(c.Key(contentKey)).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{t: sec.t, p: sec.p, m: sec.m, tx: sec.tx, families: sec.families, activeSessionID: sec.activeSessionID, keyPrefix: rowsPrefix, compact: false, trackRecentPos: false, previews: sec.previews, scrollY: sec.scrollY, viewH: sec.viewH, rowsTopY: rowsTopY, rowGap: rowGap, drag: sec.drag})
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, s.sectionFamiliesHeight(c, sec.m, false, sec.families, rowGap, sec.activeSessionID))
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!isOpen)
			}
		}
	})
}

func (s *Controller) renderAgentScheduledDrawer(c *ui.Context, sec sidebarSectionArgs) {
	var alerts DrawerAlertSummary
	if !s.shelves.ScheduledExpanded {
		alerts = s.summarizeBucketAlerts(sec.families)
	}
	s.renderAgentCollapsibleDrawerVal(c, sec, agentCollapsibleDrawerSpec{
		drawerKey: "sidebar-scheduled-drawer", progKey: "sched-open",
		isOpen: s.shelves.ScheduledExpanded, hdrKey: "sidebar-scheduled-hdr",
		rowsPrefix: "sched-sess-", alerts: alerts,
		onToggle: func() { s.shelves.ScheduledExpanded = !s.shelves.ScheduledExpanded },
	})
}

func (s *Controller) renderAgentOlderDrawer(c *ui.Context, sec sidebarSectionArgs) {
	s.renderAgentCollapsibleDrawerVal(c, sec, agentCollapsibleDrawerSpec{
		drawerKey: "sidebar-older-drawer", progKey: "older-open",
		isOpen: s.shelves.OlderExpanded, hdrKey: "sidebar-older-hdr",
		rowsPrefix: "older-sess-",
		onToggle:   func() { s.shelves.OlderExpanded = !s.shelves.OlderExpanded },
	})
}

func (s *Controller) renderAgentWorkingDrawer(c *ui.Context, sec sidebarSectionArgs) {
	var alerts DrawerAlertSummary
	if !s.shelves.WorkingExpanded {
		alerts = s.summarizeBucketAlerts(sec.families)
	}
	s.renderAgentCollapsibleDrawerVal(c, sec, agentCollapsibleDrawerSpec{
		drawerKey: "sidebar-working-section", progKey: "work-open",
		isOpen: s.shelves.WorkingExpanded, hdrKey: "sidebar-working-hdr",
		rowsPrefix: "work-sess-", alerts: alerts,
		onToggle: func() { s.shelves.WorkingExpanded = !s.shelves.WorkingExpanded },
	})
}

type sidebarSessionPriority int

const (
	sidebarNeedsInput sidebarSessionPriority = iota
	sidebarUnreadFailure
	sidebarUnreadResult
	sidebarOrdinarySession
)

func (s *Controller) SessionPendingCounts(sess agentproto.Session) (total, approvals int) {
	total = sess.PendingCount
	approvals = sess.PendingApprovalCount
	if info := s.h.SessionViewInfo(sess.ID); info.PendingRequests > 0 {
		if info.PendingRequests >= total {
			total = info.PendingRequests
			approvals = info.PendingApprovals
		} else if info.PendingApprovals > approvals {
			approvals = info.PendingApprovals
		}
	}
	return total, approvals
}

func (s *Controller) SessionPendingCount(sess agentproto.Session) int {
	total, _ := s.SessionPendingCounts(sess)
	return total
}

func sidebarPriority(sess agentproto.Session, pending int) sidebarSessionPriority {
	switch {
	case pending > 0:
		return sidebarNeedsInput
	case !sess.HasActiveWork() && sess.HasUnread && sess.Status == "error":
		return sidebarUnreadFailure
	case !sess.HasActiveWork() && sess.HasUnread:
		return sidebarUnreadResult
	default:
		return sidebarOrdinarySession
	}
}

// ShelfBucketsFull returns flattened visible session buckets derived from grouped families.
func (s *Controller) ShelfBucketsFull() (working, pinned, recents, scheduled, settled []agentproto.Session, anyRunning bool) {
	wf, pf, rf, scf, stf, anyRunning := s.ShelfFamilyBucketsFull()
	return flattenFamilies(wf), flattenFamilies(pf), flattenFamilies(rf), flattenFamilies(scf), flattenFamilies(stf), anyRunning
}

func (s *Controller) renderAgentDrawerHeader(
	c *ui.Context, sec sidebarSectionArgs, hdrSpec agentSidebarDrawerHeaderSpec,
) {
	p, sideTones, m := sec.p, sec.sideTones, sec.m
	key, label, count, prog, onToggle := hdrSpec.key, hdrSpec.label, hdrSpec.count, hdrSpec.prog, hdrSpec.onToggle
	hdrH := s.h.TouchControlSize(c, RowHeight)
	drawHeaderButton := func(fillWidth bool) {
		hdr := ui.ButtonBase(c.Key(key)).Height(hdrH).Radius(8).Padding(0, 8, 0, 8).Gap(4).
			AlignItems(ui.Center).Justify(ui.Start).Label(label)
		if fillWidth {
			hdr.FillWidth()
		} else {
			hdr.Grow(1).MinWidth(0)
		}
		tone := sideTones.Section
		countTone := sideTones.Meta
		chevronTone := sideTones.Meta
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
			tone = p.Text
			countTone = sideTones.Section
			chevronTone = sideTones.Section
		} else if kit.TouchHover(c, hdr) {
			tone = p.Text
			countTone = sideTones.Section
			chevronTone = sideTones.Section
		}
		kit.ApplyTouchPressScale(c, hdr, 0.98, kit.MotionDisabled(s.h.Motion(), c))
		hdr.Children(func() {
			ui.Text(c, label).FontSize(max(11, m.FontSize-1.5)).FontWeight(500).TextColor(tone).Grow(1).MinWidth(0).SingleLine()
			s.renderDrawerAlertBadges(c, sec, hdrSpec.alerts, key == "sidebar-scheduled-hdr")
			ui.Text(c, strconv.Itoa(count)).FontSize(max(11, m.FontSize-1.5)).FontWeight(400).FontFeatures("tnum").TextColor(countTone).SingleLine().Shrink(0)
			kit.RenderDisclosureChevron(c, 16, 0.78, prog*90, chevronTone)
		})
		if onToggle != nil {
			hdr.OnClick(func() {
				s.h.TouchHapticSelection(c)
				onToggle()
			})
		}
	}
	drawHeaderButton(true)
}

func (s *Controller) renderAgentShelfHeader(c *ui.Context, sideTones kit.AgentSidebarTones, m kit.UIMetrics, key, label string) {
	if s.h.UsesPhoneSessionRoot() {
		ui.Row(c.Key(key)).Height(28).Padding(4, 2, 2, 2).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12.5).FontWeight(600).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
		})
		return
	}
	ui.Row(c.Key(key)).Height(20).Padding(0, 8).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(max(11, m.FontSize-2)).FontWeight(500).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
	})
}

func (s *Controller) agentSidebarDrawer(c *ui.Context, p kit.Palette, key string) ui.Element {
	return ui.Column(c.Key(key)).MinWidth(0).Shrink(0).Padding(3, 0, 1, 0).Gap(1)
}

func (s *Controller) renderAgentSettledDrawer(c *ui.Context, sec sidebarSectionArgs) {
	t, p, sideTones, m, tx := sec.t, sec.p, sec.sideTones, sec.m, sec.tx
	settled := sec.families
	group := s.agentSidebarDrawer(c, p, "sidebar-settled-drawer")
	prog := kit.Progress(group, "settled-open", s.shelves.SettledExpanded, s.h.Motion(), c)
	rowsTopY := sec.sectionY + 3 + s.h.TouchControlSize(c, RowHeight) + 1
	group.Children(func() {
		s.renderAgentDrawerHeader(c, sec, agentSidebarDrawerHeaderSpec{
			key: "sidebar-settled-hdr", label: tx.SidebarSettledShelf(), count: len(settled), prog: prog,
			onToggle: func() { s.shelves.SettledExpanded = !s.shelves.SettledExpanded },
		})

		if s.shelves.SettledExpanded || prog > 0.005 {
			const rowGap = 1
			clip := ui.Column(c.Key("sidebar-settled-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-settled-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					if len(settled) == 0 {
						ui.Row(c.Key("sidebar-settled-empty")).Height(28).Padding(0, 10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.AgentSettledEmpty()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Meta).SingleLine()
						})
					} else {
						s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{t: t, p: p, m: m, tx: tx, families: settled, activeSessionID: sec.activeSessionID, keyPrefix: "settled-sess-", compact: true, trackRecentPos: false, previews: sec.previews, scrollY: sec.scrollY, viewH: sec.viewH, rowsTopY: rowsTopY, rowGap: rowGap, drag: sec.drag})
					}
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, s.sectionFamiliesHeight(c, m, true, settled, rowGap, sec.activeSessionID))
				clip.Height(max(28, contentH) * prog).ClipY().Opacity(max(0, prog)).IgnoreInput(!s.shelves.SettledExpanded)
			}
		}
	})
}

func (s *Controller) renderAgentSidebarFooter(c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages) {
	phoneRoot := s.h.UsesPhoneSessionRoot()
	buttonSize := kit.WorkspaceControlSize(c, 32)
	btnRadius := float32(8)
	barH := buttonSize + 10
	padTop := float32(5)
	if phoneRoot {
		btnRadius = 10
		barH = buttonSize + 12
		padTop = 7
	}
	disableMotion := kit.MotionDisabled(s.h.Motion(), c)
	footer := ui.Row(c.Key("sidebar-footer")).Height(barH).Shrink(0).Padding(padTop, 0, 5, 0).
		AlignItems(ui.Center)
	footerIconTone := func(active bool) ui.Color {
		if phoneRoot {
			if active {
				return p.Text
			}
			return p.Text.Mix(p.Muted, 0.32)
		}
		return kit.SidebarChromeIconTone(s.h.Material(), t, p, active)
	}
	footer.Children(func() {
		if phoneRoot {
			ui.Box(c.Key("phone-root-footer-hairline")).Absolute().Left(-14).Right(-14).Top(0).Height(0.5).
				Background(p.Border.Alpha(0.65)).IgnoreInput(true)
		}
		leftRow := ui.Row(c.Key("sidebar-footer-left")).Grow(1).MinWidth(buttonSize).Gap(4).AlignItems(ui.Center)
		leftRow.Children(func() {
			appBtn := ui.ButtonBase(c.Key("sidebar-theme-toggle")).Size(buttonSize, buttonSize).Radius(btnRadius).Center().
				Label(tx.SidebarToggleAppearance()).Tooltip(tx.SidebarToggleAppearance())
			if appBtn.Pressed() {
				appBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, appBtn) {
				appBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, appBtn, 0.92, disableMotion)
			appIcon := kit.AgentMoonIcon
			if t.Dark {
				appIcon = kit.AgentSunIcon
			}
			appBtn.Children(func() {
				appIcon.StandardView(c, footerIconTone(kit.TouchHover(c, appBtn) || appBtn.Pressed()))
			})
			kit.BindTouchClick(c, appBtn, func() {
				s.h.TouchHapticSelection(c)
				if t.Dark {
					s.h.SetPreferencesScheme(1)
				} else {
					s.h.SetPreferencesScheme(2)
				}
				s.h.PreferencesChanged()
			})

			s.renderSidebarOpenFolderButton(c, p, tx, buttonSize, btnRadius, disableMotion, footerIconTone)
		})

		actionGap := float32(4)
		if phoneRoot {
			actionGap = 8
		}
		desktop := s.h.IsDesktopPlatform()
		ui.Row(c.Key("sidebar-footer-right")).MinWidth(0).Gap(actionGap).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if desktop {
				s.h.DrainCreationMain()
				if !phoneRoot {
					s.h.RenderSidebarUpdateButton(c, t, p, tx)
				}
			}

			feedbackOpen, hasPendingCrash := s.h.FeedbackState()
			fbLabel := tx.SidebarSendFeedback()
			if hasPendingCrash {
				fbLabel = tx.FeedbackSidebarCrashTooltip()
			}
			fbBtn := ui.ButtonBase(c.Key("sidebar-feedback-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(fbLabel).Tooltip(fbLabel)
			if fbBtn.Pressed() || feedbackOpen {
				fbBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, fbBtn) {
				fbBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, fbBtn, 0.92, disableMotion)
			fbBtn.Children(func() {
				kit.FeedbackIcon.StandardView(c, footerIconTone(kit.TouchHover(c, fbBtn) || fbBtn.Pressed() || feedbackOpen))
				if hasPendingCrash {
					ui.Box(c.Key("sidebar-feedback-crash-dot")).Absolute().Top(5).Right(5).Size(6, 6).Radius(3).
						Background(p.Warning).IgnoreInput(true)
				}
			})
			kit.BindTouchClick(c, fbBtn, func() {
				s.h.TouchHapticSelection(c)
				s.h.SetCompactSidebarOpen(false)
				s.h.OpenFeedbackDialog(hasPendingCrash)
			})

			if connInd := s.h.ConnectionsMonitorIndicator(); connInd.Visible {
				connBtn := ui.ButtonBase(c.Key("sidebar-connections-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
					Label(tx.SidebarOpenConnections()).Tooltip(tx.SidebarOpenConnections())
				if connBtn.Pressed() || connInd.Open {
					connBtn.Background(p.Pressed)
				} else if kit.TouchHover(c, connBtn) {
					connBtn.Background(p.Hover)
				}
				kit.ApplyTouchPressScale(c, connBtn, 0.92, disableMotion)
				connBtn.Children(func() {
					kit.NetworkLinksIcon.StandardView(c, footerIconTone(kit.TouchHover(c, connBtn) || connBtn.Pressed() || connInd.Open))
					if connInd.AnyRelay || connInd.AnyOnline {
						dotColor := p.Success
						if connInd.AnyRelay {
							dotColor = p.Warning
						}
						ui.Box(c.Key("sidebar-connections-dot")).Absolute().Bottom(5).Right(5).Size(6, 6).Radius(3).
							Background(dotColor).IgnoreInput(true)
					}
				})
				kit.BindTouchClick(c, connBtn, func() {
					s.h.TouchHapticSelection(c)
					s.h.OpenConnectionsMonitor()
				})
			}

			usageBtn := ui.ButtonBase(c.Key("sidebar-usage-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(tx.SidebarOpenUsage()).Tooltip(tx.SidebarOpenUsage())
			if usageBtn.Pressed() || s.h.UsageOpen() {
				usageBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, usageBtn) {
				usageBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, usageBtn, 0.92, disableMotion)
			usageBtn.Children(func() {
				kit.UsageIcon.StandardView(c, footerIconTone(kit.TouchHover(c, usageBtn) || usageBtn.Pressed() || s.h.UsageOpen()))
			})
			kit.BindTouchClick(c, usageBtn, func() {
				s.h.TouchHapticSelection(c)
				s.h.OpenUsageModal()
			})

			cfgBtn := ui.ButtonBase(c.Key("sidebar-settings-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(tx.SidebarOpenSettings()).Tooltip(tx.SidebarOpenSettings())
			if cfgBtn.Pressed() {
				cfgBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, cfgBtn) {
				cfgBtn.Background(p.Hover)
			}
			kit.ApplyTouchPressScale(c, cfgBtn, 0.92, disableMotion)
			cfgBtn.Children(func() {
				kit.SettingsIcon.StandardView(c, footerIconTone(kit.TouchHover(c, cfgBtn) || cfgBtn.Pressed()))
			})
			kit.BindTouchClick(c, cfgBtn, func() {
				s.h.TouchHapticSelection(c)
				s.h.SetCompactSidebarOpen(false)
				s.h.OpenSettings()
			})
		})
	})
}
