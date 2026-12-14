package workspace

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// RenderPhoneBotsTab renders the phone Bots tab: one card per bot across the
// connected hosts, with create in the top bar and an empty state.
func (w *Controller) RenderPhoneBotsTab(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, barHeight float32) {
	tx := w.host.Tx(c)
	vp := w.host.Viewport()
	hwBottom, kbOpen := kit.PhoneBottomInsets(c, vp)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	cards, loaded := w.host.MobileBotCards()

	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := kit.PhoneTopBarRowHeight
	if w.IsDesktopPlatform() {
		rowH = max(barHeight, kit.PhoneTopBarRowHeight)
	}
	totalTopH := topInset + rowH
	padBottom := kit.PhoneDockScrollPadBottom(vp, hwBottom, kbOpen)
	emptyMinH := max(float32(320), vp.WindowH-totalTopH-padBottom-28)

	ui.Box(c.Key("phone-bots-tab")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Children(func() {
		scroll := ui.Scroll(c.Key("phone-bots-scroll")).Absolute().Top(totalTopH).Right(0).Bottom(0).Left(0).
			TrackScroll(&w.PhoneShell.BotsScroll).ScrollbarAxes(false, true)
		if w.UseTouchUI(c) {
			if rc := w.host.MobileRefreshControl(); rc != nil {
				if rc.Refreshing && w.PhoneShell.BotsScroll.Y > 1 {
					rc.Refreshing = false
				}
				if scroll.PullToRefresh(rc) {
					w.host.MobileTriggerRefresh()
				}
			}
		}
		scroll.Children(func() {
			ui.Column(c.Key("phone-bots-content")).FillWidth().MinWidth(0).
				Padding(4, 14+vp.SafeRight, padBottom, 14+vp.SafeLeft).Gap(10).Children(func() {
				if len(cards) == 0 {
					w.renderPhoneBotsEmpty(c, t, p, tx, emptyMinH, loaded, disableMotion)
					return
				}
				now := time.Now()
				for _, card := range cards {
					w.renderPhoneBotCard(c, t, p, tx, card, now, disableMotion)
				}
			})
		})

		if !kbOpen {
			dockFadeH := kit.PhoneDockBottomOffset(vp, hwBottom) + kit.PhoneDockHeightFor(vp)*0.65
			kit.RenderMobileBottomScrollEdge(c, "phone-bots-bottom-edge", kit.PhonePageCanvas(t.Dark, p), dockFadeH, w.IsDesktopPlatform(), w.host.Material() == 0)
		}

		w.renderPhoneBotsTopBar(c, phoneTabTopBarArgs{
			t: t, p: p, tx: tx, vp: vp, topInset: topInset, rowH: rowH, disableMotion: disableMotion,
		})
	})
}

func (w *Controller) renderPhoneBotsTopBar(c *ui.Context, args phoneTabTopBarArgs) {
	t, p, tx, vp := args.t, args.p, args.tx, args.vp
	topInset, rowH, disableMotion := args.topInset, args.rowH, args.disableMotion
	bar := ui.Row(c.Key("phone-bots-topbar")).Absolute().Top(0).Left(0).Right(0).
		Height(topInset+rowH).Padding(topInset, 14+vp.SafeRight, 0, 14+vp.SafeLeft).
		Gap(8).AlignItems(ui.Center).ZIndex(6)
	scrolled := w.PhoneShell.BotsScroll.Y > 4
	if scrolled {
		kit.ApplyMobileTopBarFrostedGlass(c, bar, kit.PhonePageCanvas(t.Dark, p), w.IsDesktopPlatform(), w.host.Material() == 0)
	}
	bar.Children(func() {
		kit.PhoneHomeTopBarTitle(c, kit.PhoneHomeTopBarTitleOpts{
			Key:           "phone-bots-title",
			Title:         tx.MobileTabBots(),
			Theme:         t,
			Palette:       p,
			Running:       w.host.AnySessionRunning(),
			DisableMotion: disableMotion,
			Height:        w.TouchControlSize(c, 28),
			OnClick: func() {
				if w.PhoneShell.BotsScroll.Y > 1 {
					w.TouchHapticLight(c)
					w.scrollPhoneStateToTop(&w.PhoneShell.BotsScroll, disableMotion)
					c.Invalidate()
				}
			},
		})
		ui.Spacer(c)
		ui.Row(c.Key("phone-bots-top-actions")).Gap(kit.PhoneTopBarActionGap).
			Margin(0, kit.PhoneTopBarActionRightBleed, 0, 0).AlignItems(ui.Center).Children(func() {
			w.renderPhoneHomeTopBarUtilities(c, t, p, tx, "phone-bots", disableMotion, kit.PhoneTopBarUtilityItem{
				Key:   "phone-bots-add-btn",
				Label: tx.BotsNewBotTooltip(),
				Icon:  kit.NewTabIcon,
				OnClick: func() {
					w.TouchHapticSelection(c)
					w.BlurFocusedInputs(c)
					w.host.MobileCreateBot()
				},
			})
		})
		if scrolled {
			kit.PhoneHomeTopBarScrollHairline(c, "phone-bots-topbar-hairline", p)
		}
	})
}

// renderPhoneBotsEmpty shows the planet badge and the create action. Until a
// host has answered, the action stays hidden so it never offers to create a
// bot with nowhere to run it.
func (w *Controller) renderPhoneBotsEmpty(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	minH float32,
	loaded bool,
	disableMotion bool,
) {
	ui.Column(c.Key("phone-bots-empty")).FillWidth().MinHeight(max(float32(320), minH)).Center().
		Padding(24, 20).Gap(10).Children(func() {
		ui.Box(c).Size(64, 64).Radius(18).Center().Background(p.Accent.Alpha(0.10)).Children(func() {
			kit.RenderPixelPlanetBadge(c, 36, t.Dark, p)
		})
		ui.Text(c, tx.BotsPhoneEmptyTitle()).FontSize(17).FontWeight(600).
			TextColor(p.Text).TextAlign(ui.Center).Margin(2, 0, 0, 0)
		ui.Text(c, tx.BotsEmptyHint()).FontSize(13).TextColor(p.Muted).
			TextAlign(ui.Center).MaxWidth(286)
		if !loaded {
			return
		}
		label := tx.BotsCreate()
		btn := ui.ButtonBase(c.Key("phone-bots-create-btn")).MinHeight(kit.MinTouchTarget).Shrink(0).
			Center().Label(label).Margin(4, 0, 0, 0)
		btn.Children(func() {
			fg := phoneNodesOnAccent(p)
			bg := p.Accent
			if btn.Pressed() {
				bg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
			}
			vis := ui.Row(c).Height(38).Radius(19).Padding(0, 16).Gap(6).Center().Background(bg)
			kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.94, disableMotion)
			vis.Children(func() {
				kit.AddIcon.DrawView(c, 14.5, fg, 0, true)
				ui.Text(c, label).FontSize(14).FontWeight(600).TextColor(fg).SingleLine()
			})
		})
		kit.BindTouchClick(c, btn, func() {
			w.TouchHapticSelection(c)
			w.host.MobileCreateBot()
		})
	})
}

func phoneBotStateLabel(tx locales.Messages, card kit.MobileBotCardItem) string {
	switch {
	case card.Offline:
		return tx.BotsOffline()
	case !card.Enabled:
		return tx.BotsStateDisabled()
	case card.State == agentproto.BotStateNeedsYou:
		return tx.BotsStateNeedsYou()
	case card.State == agentproto.BotStateWorking:
		return tx.BotsStateWorking()
	}
	return tx.BotsStateQuiet()
}

func (w *Controller) renderPhoneBotCard(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	card kit.MobileBotCardItem,
	now time.Time,
	disableMotion bool,
) {
	cardBg, cardBorder := kit.PhoneCardSurface(t.Dark, p)
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	dimmed := card.Offline || !card.Enabled
	live := !dimmed
	attention := live && card.AttentionCount > 0
	cardKey := "phone-bot-" + card.ServerID + "-" + card.BotID
	if attention {
		cardBorder = statusColors.Pending.Alpha(0.34)
	}

	headline := strings.TrimSpace(card.LatestHeadline)
	if headline == "" {
		headline = strings.TrimSpace(card.Role)
	}
	stateLabel := phoneBotStateLabel(tx, card)
	stateCol := p.Muted
	switch {
	case attention || (live && card.State == agentproto.BotStateNeedsYou):
		stateCol = statusColors.Pending
	case live && card.State == agentproto.BotStateWorking:
		stateCol = statusColors.Running
	}
	next := ""
	if live && strings.TrimSpace(card.NextRoutineAt) != "" {
		next = tx.BotsNextRoutine(kit.FormatScheduledRelativeTime(tx, card.NextRoutineAt, now))
	}

	// The card is one button, so its marks reach VoiceOver through the
	// description instead of as separate elements.
	spoken := []string{stateLabel}
	if live && card.AttentionCount > 0 {
		spoken = append(spoken, tx.BotsAttentionCount(card.AttentionCount))
	}
	if live && card.UnreadCount > 0 {
		spoken = append(spoken, tx.BotsUnreadCount(card.UnreadCount))
	}
	if headline != "" {
		spoken = append(spoken, headline)
	}
	if next != "" {
		spoken = append(spoken, next)
	}

	outer := ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).
		Background(cardBg).Border(0.5, cardBorder).Clip()
	kit.ApplyPhoneCardElevation(outer, t.Dark)
	outer.Children(func() {
		btn := ui.ButtonBase(c.Key(cardKey+"-open")).Row().FillWidth().MinWidth(0).MinHeight(72).
			Padding(12, 14, 12, 12).Gap(12).AlignItems(ui.Center).Label(card.Name).Description(strings.Join(spoken, ", "))
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if kit.TouchHover(c, btn) {
			btn.Background(p.Hover)
		}
		btn.Children(func() {
			vis := ui.Row(c).FillWidth().MinWidth(0).Gap(12).AlignItems(ui.Center)
			kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.99, disableMotion)
			vis.Children(func() {
				tileBg := p.Text.Alpha(0.05)
				if t.Dark {
					tileBg = ui.RGBA(255, 255, 255, 0.07)
				}
				ui.Box(c).Size(40, 40).Radius(12).Center().Shrink(0).Background(tileBg).AccessHidden(true).Children(func() {
					kit.RenderPixelBotAvatar(c, card.AvatarSeed, 28, t.Dark, p, dimmed)
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Justify(ui.Center).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						nameCol := p.Text
						if dimmed {
							nameCol = p.Muted
						}
						ui.Text(c, card.Name).FontSize(15.5).FontWeight(600).TextColor(nameCol).
							SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
						if card.HostLabel != "" {
							ui.Box(c).Height(18).Padding(0, 6).Radius(9).Center().
								Background(p.Text.Alpha(0.06)).Shrink(0).Children(func() {
								ui.Text(c, card.HostLabel).FontSize(10.5).FontWeight(600).
									TextColor(p.Muted).SingleLine()
							})
						}
						ui.Spacer(c)
						w.renderPhoneBotCardMark(c, t, tx, card, statusColors, disableMotion)
					})
					if headline != "" {
						ui.Text(c, headline).FontSize(13).TextColor(p.Text.Mix(p.Muted, 0.35)).
							SingleLine().Ellipsis("…")
					}
					ui.Row(c).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, stateLabel).FontSize(12).FontWeight(500).TextColor(stateCol).SingleLine().Shrink(0)
						if next != "" {
							ui.Text(c, "·").FontSize(12).TextColor(p.Muted.Alpha(0.5)).Shrink(0)
							ui.Text(c, next).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
						}
					})
				})
			})
		})
		kit.BindTouchClick(c, btn, func() {
			if card.ChatSessionID == "" {
				return
			}
			w.TouchHapticSelection(c)
			w.host.MobileOpenSessionInThread(card.ChatSessionID)
		})
		w.AttachAdaptiveContextMenuLazy(c, p, btn, cardKey+"-menu", card.Name, func() []kit.ActionSheetItem {
			page, chat := kit.BotIcon, kit.SquarePenIcon
			return []kit.ActionSheetItem{
				{Label: tx.BotsPage(), Icon: &page, Disabled: card.ChatSessionID == "", Run: func() {
					w.host.OpenBotPage(card.ChatSessionID)
				}},
				{Label: tx.BotsNewChat(), Icon: &chat, Disabled: card.Offline || card.ChatSessionID == "", Run: func() {
					w.host.BotNewChat(card.ChatSessionID)
					w.host.MobileOpenSessionInThread(card.ChatSessionID)
				}},
			}
		})
	})
}

// renderPhoneBotCardMark shows the attention count, the working spinner, or
// the unread dot, matching the sidebar row's status column.
func (w *Controller) renderPhoneBotCardMark(
	c *ui.Context,
	t *ui.Theme,
	tx locales.Messages,
	card kit.MobileBotCardItem,
	statusColors kit.SidebarSessionColors,
	disableMotion bool,
) {
	if card.Offline || !card.Enabled {
		return
	}
	switch {
	case card.AttentionCount > 0:
		fg := statusColors.Pending
		ui.Row(c).Height(21).Padding(0, 7).Radius(10.5).Gap(4).Center().Shrink(0).
			Background(fg.Alpha(0.14)).Label(tx.BotsAttentionCount(card.AttentionCount)).Children(func() {
			kit.RenderPixelPendingBeacon(c, 9, t.Dark, kit.SidebarStatusSpritePalette(fg))
			kit.ApplyNumericRollTransition(c, ui.Text(c, strconv.Itoa(card.AttentionCount)).FontSize(11).FontWeight(600).
				FontFeatures("tnum").TextColor(fg).SingleLine(), false)
		})
	case card.State == agentproto.BotStateWorking:
		ui.Box(c).Size(18, 18).Center().Shrink(0).Label(tx.BotsStateWorking()).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 13, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Running), disableMotion)
		})
	case card.UnreadCount > 0:
		ui.Box(c).Size(8, 8).Radius(4).Shrink(0).Background(statusColors.Completed).
			Label(tx.BotsUnreadCount(card.UnreadCount))
	}
}
