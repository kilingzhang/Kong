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

// botRows holds what the top of the desktop list shows: the assistant, or its
// Get started row when no host has one yet, and any extra bots.
type botRows struct {
	assistant    agentchat.BotEntry
	hasAssistant bool
	extras       []agentchat.BotEntry
}

func (r botRows) count() int { return 1 + len(r.extras) }

// botRowsForList returns the bot rows, or false when they stay hidden: on the
// phone root, which has an Assistant tab, and until a host has answered, so
// Get started never flashes while connecting.
func (s *Controller) botRowsForList() (botRows, bool) {
	if s.h.UsesPhoneSessionRoot() {
		return botRows{}, false
	}
	b := s.h.Bots()
	if b == nil {
		return botRows{}, false
	}
	all := b.All()
	if len(all) == 0 && !b.AnyLoaded() {
		return botRows{}, false
	}
	var rows botRows
	rows.assistant, rows.hasAssistant = b.Assistant()
	rows.extras = b.Extras()
	return rows, true
}

// botRowHeight matches the full session row, so bot rows share its rhythm.
func (s *Controller) botRowHeight(c *ui.Context, m kit.UIMetrics) float32 {
	return SessionCardHeight(m)
}

// botsSectionHeight is the laid-out height of the bot rows, so the session
// sections under them keep correct row virtualization offsets.
func (s *Controller) botsSectionHeight(c *ui.Context, m kit.UIMetrics, rows botRows) float32 {
	n := float32(rows.count())
	return n*s.botRowHeight(c, m) + (n-1)*botsSectionRowGap
}

func (s *Controller) renderBotsSection(c *ui.Context, sec sidebarSectionArgs, rows botRows) {
	ui.Column(c.Key("sidebar-bots-section")).FillWidth().MinWidth(0).Gap(botsSectionRowGap).Shrink(0).Children(func() {
		if rows.hasAssistant {
			s.renderBotRow(c, sec, rows.assistant)
		} else {
			s.renderAssistantGetStarted(c, sec)
		}
		for _, e := range rows.extras {
			s.renderBotRow(c, sec, e)
		}
	})
}

// renderAssistantGetStarted is the assistant row before any host has one.
// It opens the introduction.
func (s *Controller) renderAssistantGetStarted(c *ui.Context, sec sidebarSectionArgs) {
	t, p, m, tx, sideTones := sec.t, sec.p, sec.m, sec.tx, sec.sideTones
	name := tx.BotsAssistantName()
	row := ui.ButtonBase(c.Key("sidebar-assistant-get-started")).FillWidth().Height(s.botRowHeight(c, m)).Radius(9).
		Padding(4, 8).Gap(8).AlignItems(ui.Center).Shrink(0).MinWidth(0).
		Label(name).Description(tx.BotsAssistantGetStarted())
	hovered := kit.TouchHover(c, row)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if hovered {
		row.Background(s.botRowHoverBackground(sec))
	}
	kit.ApplyHoverColorTransition(c, row)
	kit.ApplyTouchPressScale(c, row, 0.985, kit.MotionDisabled(s.h.Motion(), c))
	nameTone := sideTones.TitleRecede
	if hovered {
		nameTone = sideTones.TitleActive
	}
	titleLineH := max(float32(18), m.FontSize+5)
	metaLineH := max(float32(15), m.FontSize+2)
	row.Children(func() {
		kit.RenderPixelBotAvatar(c, assistantPlaceholderSeed, 20, t.Dark, p, true)
		ui.Column(c).Grow(1).MinWidth(0).Justify(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(m.FontSize).FontWeight(500).TextColor(nameTone).
				SingleLine().FillWidth().Height(titleLineH).MinWidth(0)
			ui.Text(c, tx.BotsAssistantGetStarted()).FontSize(max(11, m.FontSize-2)).TextColor(p.Accent).
				SingleLine().FillWidth().Height(metaLineH).MinWidth(0)
		})
	})
	row.OnClick(func() {
		s.h.TouchHapticSelection(c)
		s.h.OpenAssistantIntro()
	})
}

// assistantPlaceholderSeed draws the faded face the Get started row shows.
const assistantPlaceholderSeed = 0xa5515a17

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

func botTooltip(sec sidebarSectionArgs, e agentchat.BotEntry, now time.Time) string {
	tx := sec.tx
	lines := []string{e.Name}
	if role := strings.TrimSpace(e.Role); role != "" {
		lines = append(lines, tx.BotsRoleTooltipLine(role))
	}
	lines = append(lines, tx.BotsStateTooltipLine(kit.BotStateLabel(tx, kit.BotLineFromView(e.BotView, e.Offline))))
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
	headline := kit.BotSubtitle(sec.tx, kit.BotLineFromView(e.BotView, e.Offline), c.Now())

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
		{Label: tx.BotsActivity(), Disabled: e.ChatSessionID == "", Run: func() { s.h.OpenBotActivity(e.ChatSessionID) }},
		{Label: tx.BotsNewChat(), Disabled: e.Offline, Run: func() { s.h.Bots().NewChatAsync(e.ServerID, e.ID, nil) }},
	}
	toggle := tx.BotsPause()
	if !e.Enabled {
		toggle = tx.BotsResume()
	}
	items = append(items,
		kit.ActionSheetItem{Label: toggle, Disabled: e.Offline, Run: func() { s.h.SetBotEnabled(e.ServerID, e.ID, !e.Enabled) }},
		kit.ActionSheetItem{Separator: true},
	)
	if e.Assistant {
		return append(items, kit.ActionSheetItem{Label: tx.BotsNewBot(), Run: func() { s.h.OpenCreateBot() }})
	}
	return append(items, kit.ActionSheetItem{Label: tx.BotsDelete(), Destructive: true, Disabled: e.Offline, Run: func() { s.h.ConfirmDeleteBot(e.ServerID, e.ID) }})
}
