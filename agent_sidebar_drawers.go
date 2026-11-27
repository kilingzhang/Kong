package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"slices"
	"strconv"
	"strings"
	"time"
)

type agentSidebarVirtualRowsArgs struct {
	t               *ui.Theme
	p               uiPalette
	m               UIMetrics
	tx              locales.Messages
	sessions        []agentsvc.Session
	activeSessionID string
	keyPrefix       string
	previews        *agentSidebarPreviewRequests
	scrollY         float32
	viewH           float32
	rowsTopY        float32
	rowGap          float32
	compact         bool
	trackRecentPos  bool
}

func (a *app) renderAgentSidebarVirtualRows(c *ui.Context, args agentSidebarVirtualRowsArgs) {
	t, p, m, tx := args.t, args.p, args.m, args.tx
	sessions, activeSessionID, keyPrefix := args.sessions, args.activeSessionID, args.keyPrefix
	compact, trackRecentPos, previews := args.compact, args.trackRecentPos, args.previews
	scrollY, viewH, rowsTopY, rowGap := args.scrollY, args.viewH, args.rowsTopY, args.rowGap
	n := len(sessions)
	if n == 0 {
		return
	}
	rowH := a.sidebarSessionRowHeight(c, m, compact)
	overscan := max(float32(280), viewH*0.55)
	first, last, topH, botH, virtual := virtualRowRange(scrollY, viewH, rowsTopY, rowH, rowGap, n, overscan)
	if virtual && a.agent.sidebarSearch.renamingSessionID != "" {
		// Keep the inline rename input mounted whenever a row in this shelf is being renamed.
		for i := range sessions {
			if sessions[i].ID == a.agent.sidebarSearch.renamingSessionID {
				first, last, topH, botH, virtual = 0, n, 0, 0, false
				break
			}
		}
	}
	if !virtual {
		for i, sess := range sessions {
			pos := -1
			if trackRecentPos {
				pos = i
			}
			a.renderAgentSessionRow(c, t, p, m, tx, sess, sess.ID == activeSessionID, keyPrefix, false, pos, previews)
		}
		return
	}
	if first == last {
		if topH > 0 {
			ui.Box(c.Key(keyPrefix + "vpad-all")).FillWidth().Height(topH).Shrink(0)
		}
		return
	}
	if topH > 0 {
		ui.Box(c.Key(keyPrefix + "vpad-top")).FillWidth().Height(topH).Shrink(0)
	}
	for i := first; i < last; i++ {
		pos := -1
		if trackRecentPos {
			pos = i
		}
		a.renderAgentSessionRow(c, t, p, m, tx, sessions[i], sessions[i].ID == activeSessionID, keyPrefix, false, pos, previews)
	}
	if botH > 0 {
		ui.Box(c.Key(keyPrefix + "vpad-bot")).FillWidth().Height(botH).Shrink(0)
	}
}

func agentSidebarScroll(c *ui.Context, key string, scroll *ui.ScrollState) ui.Element {
	list := ui.Scroll(c.Key(key)).Grow(1).MinHeight(0).MinWidth(0).TrackScroll(scroll)
	if usesTouchControls(c) {
		list.ScrollbarAxes(false, true)
		return list
	}
	// Avoid MaskLinearGradient on the always-visible sidebar scroll container:
	// gradient clip masks force CPU software ClipMask rasterization on every
	// rounded child inside the sidebar on every frame of every workspace page.
	list.Scrollbars(false)
	return list
}

// Keep the focused row in place while it is still in Recents.
func (a *app) keepActiveSidebarRecent(activeID string, recents []agentsvc.Session) []agentsvc.Session {
	recentIndex := slices.IndexFunc(recents, func(sess agentsvc.Session) bool { return sess.ID == activeID })
	if recentIndex < 0 {
		a.agent.sidebarShelves.sidebarRecentSessionID = ""
		return recents
	}
	if a.agent.sidebarShelves.sidebarRecentSessionID != activeID {
		a.agent.sidebarShelves.sidebarRecentSessionID = activeID
		a.agent.sidebarShelves.sidebarRecentPosition = recentIndex
		return recents
	}
	if position := a.agent.sidebarShelves.sidebarRecentPosition; position != recentIndex {
		cloned := slices.Clone(recents)
		sess := cloned[recentIndex]
		cloned = slices.Delete(cloned, recentIndex, recentIndex+1)
		return slices.Insert(cloned, min(position, len(cloned)), sess)
	}
	return recents
}

func (a *app) renderAgentPinnedShelf(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	pinned []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	rowGap := float32(2)
	if a.usesPhoneSessionRoot() {
		rowGap = 6
	}
	rowsTopY := sectionY + a.sidebarShelfHeaderHeight() + rowGap
	ui.Column(c.Key("sidebar-pinned-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
		a.renderAgentShelfHeader(c, sideTones, m, "sidebar-pinned-hdr", tx.SidebarPinnedShelf())
		a.renderAgentSidebarVirtualRows(c, agentSidebarVirtualRowsArgs{t: t, p: p, m: m, tx: tx, sessions: pinned, activeSessionID: activeSessionID, keyPrefix: "pin-sess-", compact: false, trackRecentPos: false, previews: previews, scrollY: scrollY, viewH: viewH, rowsTopY: rowsTopY, rowGap: rowGap})
	})
}

func (a *app) renderAgentRecentsShelf(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	activeSessionID string, recents []agentsvc.Session, showEmptyHint bool, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	rowGap := float32(2)
	if a.usesPhoneSessionRoot() {
		rowGap = 6
	}
	if len(recents) > 0 {
		rowsTopY := sectionY + a.sidebarShelfHeaderHeight() + rowGap
		ui.Column(c.Key("sidebar-recents-section")).Gap(rowGap).MinWidth(0).Shrink(0).Children(func() {
			a.renderAgentShelfHeader(c, sideTones, m, "sidebar-recents-hdr", tx.SidebarRecentsShelf())
			a.renderAgentSidebarVirtualRows(c, agentSidebarVirtualRowsArgs{t: t, p: p, m: m, tx: tx, sessions: recents, activeSessionID: activeSessionID, keyPrefix: "sess-", compact: false, trackRecentPos: true, previews: previews, scrollY: scrollY, viewH: viewH, rowsTopY: rowsTopY, rowGap: rowGap})
		})
	} else if showEmptyHint {
		ui.Row(c.Key("sidebar-empty-sessions")).Padding(8, 10).MinWidth(0).Children(func() {
			ui.Text(c, tx.AgentNoSessionsHint()).FontSize(max(12, m.FontSize-1)).TextColor(sideTones.Meta)
		})
	}
}

func (a *app) splitSidebarRecentsByAge(now time.Time, recents []agentsvc.Session) (recent, older []agentsvc.Session) {
	for _, sess := range recents {
		tsMs := max(sess.UpdatedAt, sess.CreatedAt)
		if tsMs > 0 && a.sidebarSessionPendingCount(sess) == 0 && now.Sub(time.UnixMilli(tsMs)) >= 24*time.Hour {
			older = append(older, sess)
			continue
		}
		recent = append(recent, sess)
	}
	return recent, older
}

func (a *app) renderAgentScheduledDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	scheduled []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	const rowGap = 2
	group := a.agentSidebarDrawer(c, p, "sidebar-scheduled-drawer")
	prog := a.agentProgress(group, "sched-open", a.agent.sidebarShelves.scheduledExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-scheduled-hdr", tx.SidebarScheduledShelf(), len(scheduled), prog, func() {
			a.agent.sidebarShelves.scheduledExpanded = !a.agent.sidebarShelves.scheduledExpanded
		})
		if a.agent.sidebarShelves.scheduledExpanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-scheduled-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-scheduled-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					a.renderAgentSidebarVirtualRows(c, agentSidebarVirtualRowsArgs{t: t, p: p, m: m, tx: tx, sessions: scheduled, activeSessionID: activeSessionID, keyPrefix: "sched-sess-", compact: false, trackRecentPos: false, previews: previews, scrollY: scrollY, viewH: viewH, rowsTopY: rowsTopY, rowGap: rowGap})
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(scheduled))*(a.sidebarSessionRowHeight(c, m, false)+rowGap)-rowGap)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.sidebarShelves.scheduledExpanded)
			}
		}
	})
}

func (a *app) renderAgentOlderDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	older []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	const rowGap = 2
	group := a.agentSidebarDrawer(c, p, "sidebar-older-drawer")
	prog := a.agentProgress(group, "older-open", a.agent.sidebarShelves.olderExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-older-hdr", tx.SidebarOlderShelf(), len(older), prog, func() {
			a.agent.sidebarShelves.olderExpanded = !a.agent.sidebarShelves.olderExpanded
		})
		if a.agent.sidebarShelves.olderExpanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-older-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-older-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					a.renderAgentSidebarVirtualRows(c, agentSidebarVirtualRowsArgs{t: t, p: p, m: m, tx: tx, sessions: older, activeSessionID: activeSessionID, keyPrefix: "older-sess-", compact: false, trackRecentPos: false, previews: previews, scrollY: scrollY, viewH: viewH, rowsTopY: rowsTopY, rowGap: rowGap})
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(older))*(a.sidebarSessionRowHeight(c, m, false)+rowGap)-rowGap)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.sidebarShelves.olderExpanded)
			}
		}
	})
}

func (a *app) renderAgentWorkingDrawer(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages,
	working []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests,
	scrollY, viewH, sectionY float32,
) {
	const rowGap = 2
	group := a.agentSidebarDrawer(c, p, "sidebar-working-section")
	prog := a.agentProgress(group, "work-open", a.agent.sidebarShelves.workingExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-working-hdr", tx.SidebarWorkingShelf(), len(working), prog, func() {
			a.agent.sidebarShelves.workingExpanded = !a.agent.sidebarShelves.workingExpanded
		})
		if a.agent.sidebarShelves.workingExpanded || prog > 0.005 {
			clip := ui.Column(c.Key("sidebar-working-rows")).MinWidth(0).Shrink(0)
			var content ui.Element
			clip.Children(func() {
				content = ui.Column(c.Key("sidebar-working-content")).FillWidth().MinWidth(0).Gap(rowGap).Shrink(0)
				content.Children(func() {
					a.renderAgentSidebarVirtualRows(c, agentSidebarVirtualRowsArgs{t: t, p: p, m: m, tx: tx, sessions: working, activeSessionID: activeSessionID, keyPrefix: "work-sess-", compact: false, trackRecentPos: false, previews: previews, scrollY: scrollY, viewH: viewH, rowsTopY: rowsTopY, rowGap: rowGap})
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(working))*(a.sidebarSessionRowHeight(c, m, false)+rowGap)-rowGap)
				clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.sidebarShelves.workingExpanded)
			}
		}
	})
}

type sidebarSessionPriority int

const (
	sidebarNeedsInput sidebarSessionPriority = iota
	sidebarUnreadFailure
	sidebarUnreadResult
	sidebarOrdinarySession
)

func (a *app) sidebarSessionPendingCount(sess agentsvc.Session) int {
	if sv := a.agent.sessions[sess.ID]; sv != nil {
		return max(sess.PendingCount, len(sv.pendingRequests))
	}
	return sess.PendingCount
}

func sidebarPriority(sess agentsvc.Session, pending int) sidebarSessionPriority {
	switch {
	case pending > 0:
		return sidebarNeedsInput
	case sess.HasUnread && sess.Status == "error":
		return sidebarUnreadFailure
	case sess.HasUnread && sess.Status != "running" && sess.Status != "interrupted":
		return sidebarUnreadResult
	default:
		return sidebarOrdinarySession
	}
}

func agentSessionHasActiveWork(sess agentsvc.Session) bool {
	return sess.HasActiveWork()
}

func (a *app) agentSidebarShelfBucketsFull() (working, pinned, recents, scheduled, settled []agentsvc.Session, anyRunning bool) {
	for _, sess := range a.agent.index.Sessions {
		if sess.IsHiddenChild() {
			continue
		}
		if isUntouchedEmptySession(sess) {
			continue
		}
		if !a.agentIsSessionInScope(sess) {
			continue
		}
		running := agentSessionHasActiveWork(sess)
		anyRunning = anyRunning || running
		switch {
		case sess.PinnedAt != nil:
			pinned = append(pinned, sess)
		case sess.SettledAt != nil:
			settled = append(settled, sess)
		case strings.TrimSpace(sess.ScheduledTaskID) != "":
			scheduled = append(scheduled, sess)
		case running:
			working = append(working, sess)
		default:
			recents = append(recents, sess)
		}
	}
	slices.SortStableFunc(working, func(a, b agentsvc.Session) int {
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	// Order keys are scoped to the host that stores them.
	slices.SortStableFunc(pinned, func(a, b agentsvc.Session) int {
		ah, _ := splitServerEntityID(a.ID)
		bh, _ := splitServerEntityID(b.ID)
		switch {
		case ah == bh:
			return agentsvc.ComparePinnedSessions(a, b)
		case ah == localServerID:
			return -1
		case bh == localServerID:
			return 1
		default:
			return strings.Compare(ah, bh)
		}
	})
	slices.SortStableFunc(recents, func(first, second agentsvc.Session) int {
		priorityA := sidebarPriority(first, a.sidebarSessionPendingCount(first))
		priorityB := sidebarPriority(second, a.sidebarSessionPendingCount(second))
		if priorityA != priorityB {
			return int(priorityA - priorityB)
		}
		if first.UpdatedAt != second.UpdatedAt {
			if first.UpdatedAt > second.UpdatedAt {
				return -1
			}
			return 1
		}
		if first.CreatedAt != second.CreatedAt {
			if first.CreatedAt > second.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(first.ID, second.ID)
	})
	slices.SortStableFunc(scheduled, func(first, second agentsvc.Session) int {
		runA := agentSessionHasActiveWork(first)
		runB := agentSessionHasActiveWork(second)
		if runA != runB {
			if runA {
				return -1
			}
			return 1
		}
		priorityA := sidebarPriority(first, a.sidebarSessionPendingCount(first))
		priorityB := sidebarPriority(second, a.sidebarSessionPendingCount(second))
		if priorityA != priorityB {
			return int(priorityA - priorityB)
		}
		if first.UpdatedAt != second.UpdatedAt {
			if first.UpdatedAt > second.UpdatedAt {
				return -1
			}
			return 1
		}
		if first.CreatedAt != second.CreatedAt {
			if first.CreatedAt > second.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(first.ID, second.ID)
	})
	slices.SortStableFunc(settled, func(a, b agentsvc.Session) int {
		var sa, sb int64
		if a.SettledAt != nil {
			sa = *a.SettledAt
		}
		if b.SettledAt != nil {
			sb = *b.SettledAt
		}
		if sa != sb {
			if sa > sb {
				return -1
			}
			return 1
		}
		if a.UpdatedAt != b.UpdatedAt {
			if a.UpdatedAt > b.UpdatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return working, pinned, recents, scheduled, settled, anyRunning
}

// renderCodexDisclosureChevron centers codexChevronRight inside a box whose
// height matches uiIconSize so mygo's Column layout does not pin the 16-DIP
// symbol to the top edge and shift its center downward.
func renderAgentDisclosureChevron(c *ui.Context, width, scale, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(width, uiIconSize).Center().Shrink(0)
	if scale > 0 && scale != 1 {
		box.Scale(scale, scale)
	}
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		agentChevronRight.standardView(c, color)
	})
}

func renderAgentTraceChevron(c *ui.Context, degrees float32, color ui.Color) {
	box := ui.Box(c).Size(11, uiIconSize).Center().Shrink(0).Scale(0.70, 0.70)
	if degrees != 0 {
		box.Rotate(degrees)
	}
	box.Children(func() {
		agentTraceChevronRight.standardView(c, color)
	})
}

func agentTraceLabelColor(dark bool, p uiPalette, active bool) ui.Color {
	if active {
		return p.Text.Alpha(0.84)
	}
	if dark {
		return p.Text.Alpha(0.54)
	}
	return p.Text.Alpha(0.52)
}

func agentTraceMetaColor(dark bool, p uiPalette, active bool) ui.Color {
	if active {
		return p.Text.Alpha(0.68)
	}
	if dark {
		return p.Text.Alpha(0.46)
	}
	return p.Text.Alpha(0.44)
}

func (a *app) renderAgentDrawerHeader(
	c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics,
	key, label string, count int, prog float32, onToggle func(),
) {
	hdrH := a.touchControlSize(c, agentSidebarRowHeight)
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
	} else if touchHover(c, hdr) {
		tone = p.Text
		countTone = sideTones.Section
		chevronTone = sideTones.Section
	}
	applyTouchPressScale(c, hdr, 0.98, a.agentMotionDisabled(c))
	hdr.Children(func() {
		ui.Text(c, label).FontSize(max(11, m.FontSize-1.5)).FontWeight(500).TextColor(tone).Grow(1).MinWidth(0).SingleLine()
		ui.Text(c, strconv.Itoa(count)).FontSize(max(11, m.FontSize-1.5)).FontWeight(400).FontFeatures("tnum").TextColor(countTone).SingleLine().Shrink(0)
		renderAgentDisclosureChevron(c, 16, 0.78, prog*90, chevronTone)
	})
	if onToggle != nil {
		hdr.OnClick(func() {
			a.touchHapticSelection(c)
			onToggle()
		})
	}
}

func (a *app) renderAgentShelfHeader(c *ui.Context, sideTones agentSidebarTones, m UIMetrics, key, label string) {
	if a.usesPhoneSessionRoot() {
		ui.Row(c.Key(key)).Height(28).Padding(4, 4, 2, 4).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
		})
		return
	}
	ui.Row(c.Key(key)).Height(20).Padding(0, 8).Gap(5).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(max(11, m.FontSize-2)).FontWeight(500).TextColor(sideTones.Section).SingleLine().Grow(1).MinWidth(0)
	})
}

func (a *app) agentSidebarDrawer(c *ui.Context, p uiPalette, key string) ui.Element {
	return ui.Column(c.Key(key)).MinWidth(0).Shrink(0).Padding(3, 0, 1, 0).Gap(1)
}

func (a *app) renderAgentSettledDrawer(c *ui.Context, t *ui.Theme, p uiPalette, sideTones agentSidebarTones, m UIMetrics, tx locales.Messages, settled []agentsvc.Session, activeSessionID string, previews *agentSidebarPreviewRequests, scrollY, viewH, sectionY float32) {
	group := a.agentSidebarDrawer(c, p, "sidebar-settled-drawer")
	prog := a.agentProgress(group, "settled-open", a.agent.sidebarShelves.settledExpanded, c)
	rowsTopY := sectionY + 3 + a.touchControlSize(c, agentSidebarRowHeight) + 1
	group.Children(func() {
		a.renderAgentDrawerHeader(c, t, p, sideTones, m, "sidebar-settled-hdr", tx.SidebarSettledShelf(), len(settled), prog, func() {
			a.agent.sidebarShelves.settledExpanded = !a.agent.sidebarShelves.settledExpanded
		})

		if a.agent.sidebarShelves.settledExpanded || prog > 0.005 {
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
						a.renderAgentSidebarVirtualRows(c, agentSidebarVirtualRowsArgs{t: t, p: p, m: m, tx: tx, sessions: settled, activeSessionID: activeSessionID, keyPrefix: "settled-sess-", compact: true, trackRecentPos: false, previews: previews, scrollY: scrollY, viewH: viewH, rowsTopY: rowsTopY, rowGap: rowGap})
					}
				})
			})
			if prog < 0.999 {
				contentH := max(content.LayoutBounds().H, float32(len(settled))*(a.sidebarSessionRowHeight(c, m, true)+rowGap)-rowGap)
				clip.Height(max(28, contentH) * prog).ClipY().Opacity(max(0, prog)).IgnoreInput(!a.agent.sidebarShelves.settledExpanded)
			}
		}
	})
}

func (a *app) renderAgentSidebarFooter(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages) {
	phoneRoot := a.usesPhoneSessionRoot()
	buttonSize := workspaceControlSize(c, 32)
	btnRadius := float32(8)
	barH := buttonSize + 10
	padTop := float32(5)
	if phoneRoot {
		btnRadius = 10
		barH = buttonSize + 12
		padTop = 7
	}
	disableMotion := a.agentMotionDisabled(c)
	footer := ui.Row(c.Key("sidebar-footer")).Height(barH).Shrink(0).Padding(padTop, 0, 5, 0).
		AlignItems(ui.Center)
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
			} else if touchHover(c, appBtn) {
				appBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, appBtn, 0.92, disableMotion)
			appIcon := agentMoonIcon
			if t.Dark {
				appIcon = agentSunIcon
			}
			appBtn.Children(func() {
				appIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, appBtn) || appBtn.Pressed()))
			})
			appBtn.OnClick(func() {
				a.touchHapticSelection(c)
				if t.Dark {
					a.prefs.Interface.Scheme = 1
				} else {
					a.prefs.Interface.Scheme = 2
				}
				a.preferencesChanged()
			})
		})

		const actionGap = 4
		desktop := a.isDesktopPlatform()
		ui.Row(c.Key("sidebar-footer-right")).MinWidth(0).Gap(actionGap).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if desktop {
				a.renderSidebarUpdateButton(c, t, p, tx)
				a.drainCreationMain()
			}

			hasPendingCrash := a.subsystems.feedback.capture.pendingCrash != nil
			fbLabel := tx.SidebarSendFeedback()
			if hasPendingCrash {
				fbLabel = tx.FeedbackSidebarCrashTooltip()
			}
			fbBtn := ui.ButtonBase(c.Key("sidebar-feedback-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(fbLabel).Tooltip(fbLabel)
			if fbBtn.Pressed() || a.subsystems.feedback.open {
				fbBtn.Background(p.Pressed)
			} else if touchHover(c, fbBtn) {
				fbBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, fbBtn, 0.92, disableMotion)
			fbBtn.Children(func() {
				feedbackIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, fbBtn) || fbBtn.Pressed() || a.subsystems.feedback.open))
				if hasPendingCrash {
					ui.Box(c.Key("sidebar-feedback-crash-dot")).Absolute().Top(5).Right(5).Size(6, 6).Radius(3).
						Background(p.Warning).IgnoreInput(true)
				}
			})
			fbBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.compactNavA.compactSidebarOpen = false
				a.openFeedbackDialogWithTrigger(hasPendingCrash, false, "sidebar")
			})

			if desktop {
				a.renderExtensionSidebarActions(c, t, p, buttonSize, btnRadius, actionGap, disableMotion)
			}

			usageBtn := ui.ButtonBase(c.Key("sidebar-usage-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(tx.SidebarOpenUsage()).Tooltip(tx.SidebarOpenUsage())
			if usageBtn.Pressed() || a.usage.open {
				usageBtn.Background(p.Pressed)
			} else if touchHover(c, usageBtn) {
				usageBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, usageBtn, 0.92, disableMotion)
			usageBtn.Children(func() {
				usageIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, usageBtn) || usageBtn.Pressed() || a.usage.open))
			})
			usageBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.openUsage()
			})

			cfgBtn := ui.ButtonBase(c.Key("sidebar-settings-btn")).Size(buttonSize, buttonSize).Shrink(0).Radius(btnRadius).Center().
				Label(tx.SidebarOpenSettings()).Tooltip(tx.SidebarOpenSettings())
			if cfgBtn.Pressed() {
				cfgBtn.Background(p.Pressed)
			} else if touchHover(c, cfgBtn) {
				cfgBtn.Background(p.Hover)
			}
			applyTouchPressScale(c, cfgBtn, 0.92, disableMotion)
			cfgBtn.Children(func() {
				settingsIcon.standardView(c, a.sidebarChromeIconTone(t, p, touchHover(c, cfgBtn) || cfgBtn.Pressed()))
			})
			cfgBtn.OnClick(func() {
				a.touchHapticSelection(c)
				a.compactNavA.compactSidebarOpen = false
				a.openSettings()
			})
		})
	})
}
