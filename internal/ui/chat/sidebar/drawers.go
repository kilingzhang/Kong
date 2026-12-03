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
		ui.Column(c.Key("sidebar-recents-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
			s.renderAgentShelfHeader(c, sec.sideTones, sec.m, "sidebar-recents-hdr", sec.tx.SidebarRecentsShelf())
			s.renderAgentSidebarFamilyRows(c, agentSidebarFamilyRowsArgs{t: sec.t, p: sec.p, m: sec.m, tx: sec.tx, families: sec.families, activeSessionID: sec.activeSessionID, keyPrefix: "sess-", compact: false, trackRecentPos: true, previews: sec.previews, scrollY: sec.scrollY, viewH: sec.viewH, rowsTopY: rowsTopY, rowGap: rowGap, drag: sec.drag})
		})
	} else if sec.showEmptyHint {
		ui.Row(c.Key("sidebar-empty-sessions")).Padding(8, 10).MinWidth(0).Children(func() {
			ui.Text(c, sec.tx.AgentNoSessionsHint()).FontSize(max(12, sec.m.FontSize-1)).TextColor(sec.sideTones.Meta)
		})
	}
}

func (s *Controller) renderAgentCollapsibleDrawer(
	c *ui.Context,
	sec sidebarSectionArgs,
	drawerKey string,
	progKey string,
	expanded *bool,
	hdrKey string,
	rowsPrefix string,
) {
	const rowGap = 2
	group := s.agentSidebarDrawer(c, sec.p, drawerKey)
	prog := kit.Progress(group, progKey, *expanded, s.h.Motion(), c)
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
			onToggle: func() { *expanded = !*expanded },
		})
		if *expanded || prog > 0.005 {
			clip := ui.Column(c.Key(drawerKey + "-rows")).MinWidth(0).Shrink(0)
			if progKey == "sched-open" {
				clip = ui.Column(c.Key("sidebar-scheduled-rows")).MinWidth(0).Shrink(0)
			} else if progKey == "older-open" {
				clip = ui.Column(c.Key("sidebar-older-rows")).MinWidth(0).Shrink(0)
			} else if progKey == "work-open" {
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
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!*expanded)
			}
		}
	})
}

func (s *Controller) renderAgentScheduledDrawer(c *ui.Context, sec sidebarSectionArgs) {
	s.renderAgentCollapsibleDrawer(c, sec, "sidebar-scheduled-drawer", "sched-open", &s.shelves.ScheduledExpanded, "sidebar-scheduled-hdr", "sched-sess-")
}

func (s *Controller) renderAgentOlderDrawer(c *ui.Context, sec sidebarSectionArgs) {
	s.renderAgentCollapsibleDrawer(c, sec, "sidebar-older-drawer", "older-open", &s.shelves.OlderExpanded, "sidebar-older-hdr", "older-sess-")
}

func (s *Controller) renderAgentWorkingDrawer(c *ui.Context, sec sidebarSectionArgs) {
	s.renderAgentCollapsibleDrawer(c, sec, "sidebar-working-section", "work-open", &s.shelves.WorkingExpanded, "sidebar-working-hdr", "work-sess-")
}

type sidebarSessionPriority int

const (
	sidebarNeedsInput sidebarSessionPriority = iota
	sidebarUnreadFailure
	sidebarUnreadResult
	sidebarOrdinarySession
)

func (s *Controller) SessionPendingCount(sess agentproto.Session) int {
	if info := s.h.SessionViewInfo(sess.ID); info.PendingRequests > 0 {
		return max(sess.PendingCount, info.PendingRequests)
	}
	return sess.PendingCount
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
	hdr := ui.ButtonBase(c.Key(key)).FillWidth().Height(hdrH).Radius(8).Padding(0, 8, 0, 8).Gap(4).
		AlignItems(ui.Center).Justify(ui.Start).Label(label)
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

func (s *Controller) renderAgentShelfHeader(c *ui.Context, sideTones kit.AgentSidebarTones, m kit.UIMetrics, key, label string) {
	if s.h.UsesPhoneSessionRoot() {
		ui.Row(c.Key(key)).Height(28).Padding(4, 4, 2, 4).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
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
		leftRow := ui.Row(c.Key("sidebar-footer-left")).Grow(1).MinWidth(buttonSize).AlignItems(ui.Center)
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

			if desktop && !phoneRoot {
				s.h.RenderSidebarExtensionActions(c, t, p, buttonSize, btnRadius, actionGap, disableMotion)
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
