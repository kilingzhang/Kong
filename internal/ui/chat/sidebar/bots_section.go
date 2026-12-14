package sidebar

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

const botsSectionRowGap = float32(2)

// botEntries returns the bots the desktop list shows, or nil when the section
// stays hidden: on the phone root, which has a Bots tab, and until a host has
// answered, so the empty hint never flashes while connecting.
func (s *Controller) botEntries() ([]agentchat.BotEntry, bool) {
	if s.h.UsesPhoneSessionRoot() {
		return nil, false
	}
	b := s.h.Bots()
	if b == nil {
		return nil, false
	}
	entries := b.All()
	if len(entries) == 0 && !b.AnyLoaded() {
		return nil, false
	}
	return entries, true
}

func (s *Controller) botsSectionExpanded() bool {
	return !s.shelves.Triage.BotsCollapsed
}

// botRowHeight matches the full session row, so bot rows share its rhythm.
func (s *Controller) botRowHeight(c *ui.Context, m kit.UIMetrics) float32 {
	return SessionCardHeight(m)
}

// botsSectionHeight is the laid-out height of the Bots section, so the session
// sections under it keep correct row virtualization offsets.
func (s *Controller) botsSectionHeight(c *ui.Context, m kit.UIMetrics, entries []agentchat.BotEntry) float32 {
	h := 3 + s.h.TouchControlSize(c, RowHeight) + 1
	if !s.botsSectionExpanded() {
		return h
	}
	if len(entries) == 0 {
		return h + 1 + s.botRowHeight(c, m)
	}
	n := float32(len(entries))
	return h + 1 + n*s.botRowHeight(c, m) + (n-1)*botsSectionRowGap
}

func (s *Controller) renderBotsSection(c *ui.Context, sec sidebarSectionArgs, entries []agentchat.BotEntry) {
	expanded := s.botsSectionExpanded()
	group := s.agentSidebarDrawer(c, sec.p, "sidebar-bots-section")
	prog := kit.Progress(group, "bots-open", expanded, s.h.Motion(), c)
	group.Children(func() {
		s.renderBotsSectionHeader(c, sec, entries, prog)
		if !expanded && prog <= 0.005 {
			return
		}
		clip := ui.Column(c.Key("sidebar-bots-rows")).MinWidth(0).Shrink(0)
		var content ui.Element
		clip.Children(func() {
			content = ui.Column(c.Key("sidebar-bots-content")).FillWidth().MinWidth(0).Gap(botsSectionRowGap).Shrink(0)
			content.Children(func() {
				if len(entries) == 0 {
					s.renderBotsEmptyHint(c, sec)
					return
				}
				for _, e := range entries {
					s.renderBotRow(c, sec, e)
				}
			})
		})
		if prog < 0.999 {
			contentH := max(content.LayoutBounds().H, s.botsSectionHeight(c, sec.m, entries)-(3+s.h.TouchControlSize(c, RowHeight)+1)-1)
			clip.Height(max(0, contentH*prog)).ClipY().Opacity(max(0, prog)).IgnoreInput(!expanded)
		}
	})
}

func (s *Controller) renderBotsSectionHeader(c *ui.Context, sec sidebarSectionArgs, entries []agentchat.BotEntry, prog float32) {
	p, sideTones, m, tx := sec.p, sec.sideTones, sec.m, sec.tx
	hdrH := s.h.TouchControlSize(c, RowHeight)
	attention := 0
	if !s.botsSectionExpanded() {
		for _, e := range entries {
			if !e.Offline && e.AttentionCount > 0 {
				attention += e.AttentionCount
			}
		}
	}
	ui.Row(c.Key("sidebar-bots-hdr-row")).FillWidth().Height(hdrH).Gap(2).AlignItems(ui.Center).Children(func() {
		label := tx.BotsSectionTitle()
		hdr := ui.ButtonBase(c.Key("sidebar-bots-hdr")).Height(hdrH).Radius(8).Padding(0, 8, 0, 8).Gap(4).
			AlignItems(ui.Center).Justify(ui.Start).Label(label).Grow(1).MinWidth(0)
		tone, countTone, chevronTone := sideTones.Section, sideTones.Meta, sideTones.Meta
		if hdr.Pressed() {
			hdr.Background(p.Pressed)
			tone, countTone, chevronTone = p.Text, sideTones.Section, sideTones.Section
		} else if kit.TouchHover(c, hdr) {
			tone, countTone, chevronTone = p.Text, sideTones.Section, sideTones.Section
		}
		kit.ApplyTouchPressScale(c, hdr, 0.98, kit.MotionDisabled(s.h.Motion(), c))
		hdr.Children(func() {
			ui.Text(c, label).FontSize(max(11, m.FontSize-1.5)).FontWeight(500).TextColor(tone).Grow(1).MinWidth(0).SingleLine()
			if attention > 0 {
				s.renderDrawerAlertBadges(c, sec, DrawerAlertSummary{Pending: attention}, false)
			}
			if len(entries) > 0 {
				ui.Text(c, strconv.Itoa(len(entries))).FontSize(max(11, m.FontSize-1.5)).FontWeight(400).
					FontFeatures("tnum").TextColor(countTone).SingleLine().Shrink(0)
			}
			kit.RenderDisclosureChevron(c, 16, 0.78, prog*90, chevronTone)
		})
		hdr.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.shelves.Triage.BotsCollapsed = !s.shelves.Triage.BotsCollapsed
		})

		addSize := hdrH - 2
		add := ui.ButtonBase(c.Key("sidebar-bots-add")).Size(addSize, addSize).Radius(7).Center().Shrink(0).
			Label(tx.BotsNewBotTooltip()).Tooltip(tx.BotsNewBotTooltip())
		addTone := sideTones.Meta
		if add.Pressed() {
			add.Background(p.Pressed)
			addTone = p.Text
		} else if kit.TouchHover(c, add) {
			add.Background(p.Hover)
			addTone = p.Text
		}
		kit.ApplyHoverColorTransition(c, add)
		add.Children(func() {
			kit.NewTabIcon.DrawView(c, 14, addTone, 0, true)
		})
		add.OnClick(func() {
			s.h.TouchHapticSelection(c)
			s.h.OpenCreateBot()
		})
	})
}

func (s *Controller) renderBotsEmptyHint(c *ui.Context, sec sidebarSectionArgs) {
	p, m, tx, sideTones := sec.p, sec.m, sec.tx, sec.sideTones
	hint := ui.ButtonBase(c.Key("sidebar-bots-empty")).FillWidth().Height(s.botRowHeight(c, m)).Radius(9).
		Padding(0, 8).Gap(8).AlignItems(ui.Center).Label(tx.BotsCreate()).Description(tx.BotsEmptyHint())
	tone := sideTones.Meta
	if hint.Pressed() {
		hint.Background(p.Pressed)
		tone = sideTones.Section
	} else if kit.TouchHover(c, hint) {
		hint.Background(s.botRowHoverBackground(sec))
		tone = sideTones.Section
	}
	kit.ApplyHoverColorTransition(c, hint)
	hint.Children(func() {
		ui.Text(c, tx.BotsEmptyHint()).FontSize(max(11, m.FontSize-2)).TextColor(tone).
			MaxLines(2).Grow(1).MinWidth(0)
	})
	hint.OnClick(func() {
		s.h.TouchHapticSelection(c)
		s.h.OpenCreateBot()
	})
}

func (s *Controller) botRowHoverBackground(sec sidebarSectionArgs) ui.Color {
	t, p := sec.t, sec.p
	glass := s.h.Material() == 0
	switch {
	case !t.Dark && glass:
		return ui.RGBA(255, 255, 255, 0.62)
	case !t.Dark:
		return p.SurfaceRaised.Alpha(0.68)
	case glass:
		return ui.RGBA(255, 255, 255, 0.08)
	default:
		return p.Text.Alpha(0.08)
	}
}

// botHeadline is the second line of a bot row.
func botHeadline(sec sidebarSectionArgs, e agentchat.BotEntry) string {
	tx := sec.tx
	switch {
	case e.Offline:
		return tx.BotsOffline()
	case !e.Enabled:
		return tx.BotsStateDisabled()
	case strings.TrimSpace(e.LatestHeadline) != "":
		return strings.TrimSpace(e.LatestHeadline)
	case strings.TrimSpace(e.Role) != "":
		return strings.TrimSpace(e.Role)
	}
	return botStateLabel(sec, e)
}

func botStateLabel(sec sidebarSectionArgs, e agentchat.BotEntry) string {
	tx := sec.tx
	switch {
	case e.Offline:
		return tx.BotsOffline()
	case !e.Enabled:
		return tx.BotsStateDisabled()
	case e.State == agentproto.BotStateNeedsYou:
		return tx.BotsStateNeedsYou()
	case e.State == agentproto.BotStateWorking:
		return tx.BotsStateWorking()
	}
	return tx.BotsStateQuiet()
}

func botTooltip(sec sidebarSectionArgs, e agentchat.BotEntry, now time.Time) string {
	tx := sec.tx
	lines := []string{e.Name}
	if role := strings.TrimSpace(e.Role); role != "" {
		lines = append(lines, tx.BotsRoleTooltipLine(role))
	}
	lines = append(lines, tx.BotsStateTooltipLine(botStateLabel(sec, e)))
	if next := strings.TrimSpace(e.NextRoutineAt); next != "" && e.Enabled && !e.Offline {
		lines = append(lines, tx.BotsNextRoutine(kit.FormatScheduledRelativeTime(tx, next, now)))
	}
	if e.HostLabel != "" {
		lines = append(lines, tx.BotsHostTooltipLine(e.HostLabel))
	}
	return strings.Join(lines, "\n")
}

func (s *Controller) renderBotRow(c *ui.Context, sec sidebarSectionArgs, e agentchat.BotEntry) {
	t, p, m, sideTones := sec.t, sec.p, sec.m, sec.sideTones
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	key := "bot-row-" + e.ServerID + "-" + e.ID
	active := e.ChatSessionID != "" && e.ChatSessionID == sec.activeSessionID
	dimmed := e.Offline || !e.Enabled
	rowH := s.botRowHeight(c, m)
	headline := botHeadline(sec, e)

	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(rowH).Radius(9).Padding(4, 8).Gap(8).
		AlignItems(ui.Center).Shrink(0).MinWidth(0).
		Label(e.Name).Description(headline).AccessSelected(active).Tooltip(botTooltip(sec, e, c.Now()))
	pressed := row.Pressed()
	hovered := kit.TouchHover(c, row)
	switch {
	case active:
		rc := &sidebarRowRenderCtx{t: t, p: p, flags: sidebarRowFlags{glass: s.h.Material() == 0}}
		s.paintDesktopActiveRowSurface(rc, row)
	case pressed:
		row.Background(p.Pressed)
	case hovered:
		row.Background(s.botRowHoverBackground(sec))
	}
	if !active {
		kit.ApplyHoverColorTransition(c, row)
	}
	kit.ApplyTouchPressScale(c, row, 0.985, kit.MotionDisabled(s.h.Motion(), c))

	nameTone := sideTones.TitleRecede
	switch {
	case dimmed:
		nameTone = sideTones.Meta
	case hovered || active || e.AttentionCount > 0 || e.UnreadCount > 0:
		nameTone = sideTones.TitleActive
	}
	metaTone := sideTones.Meta
	titleLineH := max(float32(18), m.FontSize+5)
	metaLineH := max(float32(15), m.FontSize+2)
	metaSize := max(float32(11), m.FontSize-2)
	nameWeight := 500
	if dimmed {
		nameWeight = 400
	}
	row.Children(func() {
		kit.RenderPixelBotAvatar(c, e.AvatarSeed, 20, t.Dark, p, dimmed)
		ui.Column(c).Grow(1).MinWidth(0).Justify(ui.Center).Children(func() {
			ui.Row(c).FillWidth().Height(titleLineH).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, e.Name).FontSize(m.FontSize).FontWeight(nameWeight).TextColor(nameTone).
					SingleLine().Shrink(1).MinWidth(0)
				if e.HostLabel != "" {
					ui.Text(c, e.HostLabel).FontSize(metaSize).TextColor(sideTones.Meta).
						SingleLine().Shrink(2).MinWidth(0)
				}
				ui.Box(c).Grow(1)
				s.renderBotRowStatus(c, sec, e, statusColors)
			})
			ui.Text(c, headline).FontSize(metaSize).TextColor(metaTone).SingleLine().
				FillWidth().Height(metaLineH).MinWidth(0)
		})
	})
	row.OnClick(func() {
		if e.ChatSessionID == "" {
			return
		}
		s.h.TouchHapticSelection(c)
		s.h.SetCompactSidebarOpen(false)
		s.h.EnterPhoneThreadView()
		s.h.BindActivePaneToSession(e.ChatSessionID)
	})
	s.h.AttachAdaptiveContextMenuLazy(c, p, row, "bot-row-actions-"+e.ServerID+"-"+e.ID, e.Name, func() []kit.ActionSheetItem {
		return s.botContextMenuItems(sec, e)
	})
}

func (s *Controller) renderBotRowStatus(c *ui.Context, sec sidebarSectionArgs, e agentchat.BotEntry, statusColors kit.SidebarSessionColors) {
	t, m, tx := sec.t, sec.m, sec.tx
	if e.Offline || !e.Enabled {
		return
	}
	switch {
	case e.AttentionCount > 0:
		fg := statusColors.Pending
		label := tx.BotsAttentionCount(e.AttentionCount)
		ui.Row(c.Key("bot-attn-"+e.ServerID+"-"+e.ID)).Padding(1, 5).Radius(99).Gap(3).
			AlignItems(ui.Center).Shrink(0).Background(statusColors.PendingBackground).
			Border(0.5, fg.Alpha(0.26)).Label(label).Tooltip(label).Children(func() {
			kit.RenderPixelPendingBeacon(c, 8, t.Dark, kit.SidebarStatusSpritePalette(fg))
			ui.Text(c, strconv.Itoa(e.AttentionCount)).FontSize(max(10, m.FontSize-3)).FontWeight(500).
				FontFeatures("tnum").TextColor(fg).SingleLine()
		})
	case e.State == agentproto.BotStateWorking:
		ui.Box(c).Size(16, 16).Center().Shrink(0).Label(tx.BotsStateWorking()).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Running), kit.MotionDisabled(s.h.Motion(), c))
		})
	case e.UnreadCount > 0:
		label := tx.BotsUnreadCount(e.UnreadCount)
		ui.Box(c.Key("bot-unread-"+e.ServerID+"-"+e.ID)).Size(6, 6).Radius(3).
			Background(statusColors.Completed).Label(label).Tooltip(label).Shrink(0)
	}
}

func (s *Controller) botContextMenuItems(sec sidebarSectionArgs, e agentchat.BotEntry) []kit.ActionSheetItem {
	tx := sec.tx
	items := []kit.ActionSheetItem{
		{Label: tx.BotsPage(), Disabled: e.ChatSessionID == "", Run: func() { s.h.OpenBotPage(e.ChatSessionID) }},
		{Label: tx.BotsNewChat(), Disabled: e.Offline, Run: func() { s.h.Bots().NewChatAsync(e.ServerID, e.ID, nil) }},
	}
	toggle := tx.BotsDisable()
	if !e.Enabled {
		toggle = tx.BotsEnable()
	}
	items = append(items,
		kit.ActionSheetItem{Label: toggle, Disabled: e.Offline, Run: func() { s.h.SetBotEnabled(e.ServerID, e.ID, !e.Enabled) }},
		kit.ActionSheetItem{Separator: true},
		kit.ActionSheetItem{Label: tx.BotsDelete(), Destructive: true, Disabled: e.Offline, Run: func() { s.h.ConfirmDeleteBot(e.ServerID, e.ID) }},
	)
	return items
}
