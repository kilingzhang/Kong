package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// botWorkStatusText returns a short live status label and accent tone for a bot work session.
func botWorkStatusText(tx locales.Messages, p kit.Palette, tones kit.AgentTones, sess agentproto.Session) (label string, tone ui.Color, running bool) {
	if sess.Status == "running" || sess.HasActiveWork() {
		return tx.BotsWorkStatusRunning(), p.Accent, true
	}
	if sess.PendingCount > 0 || sess.AwaitingInput {
		return tx.BotsWorkStatusWaiting(), p.Warning, false
	}
	if sess.Status == "error" {
		return tx.BotsWorkStatusFailed(), p.Danger, false
	}
	return tx.BotsWorkStatusDone(), tones.Tertiary, false
}

// renderBotWorkAct draws a compact clickable task row inside a bot's chat for a
// session the bot started or messaged. Returns false when the session no longer
// exists in the index so the caller falls back to the plain grey text line.
func (a *Controller) renderBotWorkAct(c *ui.Context, rc *chatPaneRenderCtx, key string, act botAct) bool {
	ownerSID, _ := kit.SplitServerEntityID(rc.Sess.ID)
	targetID := strings.TrimSpace(act.sessionID)
	if targetID != "" && !strings.HasPrefix(targetID, "@") {
		targetID = kit.QualifyServerEntityID(ownerSID, targetID)
	}
	sess, found := a.AgentFindSessionAny(targetID)
	if !found {
		return false
	}

	p, tones, tx := rc.P, rc.Tones, rc.Tx
	font, metaFont, line := kit.FontBody, kit.FontLabel, float32(18)
	if kit.IsPhoneWorkspace(c) {
		font, line = kit.FontReading, 21
	}

	title := strings.TrimSpace(AgentSessionTitleText(sess.Title))
	if title == "" {
		title = strings.TrimSpace(act.text)
	}
	if title == "" {
		title = tx.AgentUntitledSession()
	}

	projName := ""
	if proj, ok := a.AgentFindProject(sess.ProjectID); ok && !proj.IsBotWorkspace() {
		projName = strings.TrimSpace(kit.ProjectDisplayName(tx, proj))
	}
	statusText, statusTone, running := botWorkStatusText(tx, p, tones, sess)
	metaText := statusText
	if projName != "" {
		metaText = projName + " · " + statusText
	}
	canMove := a.AgentCanShowBotWorkInSessions(sess)
	showFooter := canMove || running || sess.ShowInSessions
	openSession := func() {
		a.Host.TouchHapticSelection(c)
		if sess.ArchivedAt != nil || sess.Status == "archived" {
			a.AgentOpenSessionFromSearch(sess.ID)
			return
		}
		a.BindActivePaneToSession(sess.ID)
	}

	ui.Column(c.Key("bot-work-act-" + key)).FillWidth().MinWidth(0).AlignItems(ui.Center).Children(func() {
		card := ui.Column(c.Key("card")).FillWidth().MaxWidth(400).MaxWidthPercent(92).MinWidth(0).
			Radius(12).Background(p.Text.Alpha(.03)).Border(1, p.Border.Alpha(.75)).Clip()
		card.Children(func() {
			btn := ui.ButtonBase(c.Key("open")).Row().FillWidth().MinWidth(0).
				Padding(8, 11).Gap(8).AlignItems(ui.Center).
				Label(title).Description(metaText)
			if btn.Pressed() {
				card.Background(p.Pressed)
			} else if kit.TouchHover(c, btn) {
				card.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, card)
			btn.Children(func() {
				// It is level with the title.
				ui.Box(c).Size(14, line).AlignSelf(ui.Start).Center().Shrink(0).Children(func() {
					if running {
						kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, kit.SidebarStatusSpritePalette(statusTone), a.Host.AgentMotionDisabled(c))
					} else {
						ui.Box(c).Size(7, 7).Radius(3.5).Background(statusTone)
					}
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Height(line).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(font).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
					})
					metaTone := tones.Tertiary
					if running || sess.PendingCount > 0 || sess.AwaitingInput || sess.Status == "error" {
						metaTone = statusTone
					}
					ui.Text(c, metaText).FontSize(metaFont).TextColor(metaTone).SingleLine().Ellipsis("…")
				})
				kit.ChevronRightIcon.DrawView(c, 12, tones.Tertiary, 0, true).Shrink(0)
			})
			kit.BindTouchClick(c, btn, openSession)
			a.Host.AttachAdaptiveContextMenuLazy(c, p, btn, "bot-work-act-menu-"+key, title, func() []kit.ActionSheetItem {
				return a.buildBotWorkActMenuItems(tx, sess, running, canMove, openSession)
			})

			if showFooter {
				ui.Row(c.Key("actions")).FillWidth().MinWidth(0).Padding(0, 11, 11, 33).Gap(6).AlignItems(ui.Center).Children(func() {
					if sess.ShowInSessions {
						ui.Row(c.Key("in-sessions")).Padding(2, 7).Radius(6).Background(p.Accent.Alpha(.12)).AlignItems(ui.Center).Gap(4).Shrink(0).Children(func() {
							ui.Text(c, tx.BotsWorkInSessions()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
						})
					} else if canMove {
						moveBtn := ui.ButtonBase(c.Key("move")).Padding(3, 8).Radius(6).
							Background(p.Accent.Alpha(.12)).Label(tx.BotsWorkMoveToSessions()).Shrink(0)
						if moveBtn.Pressed() {
							moveBtn.Background(p.Accent.Alpha(.22))
						} else if kit.TouchHover(c, moveBtn) {
							moveBtn.Background(p.Accent.Alpha(.18))
						}
						kit.ApplyHoverColorTransition(c, moveBtn)
						moveBtn.Children(func() {
							ui.Text(c, tx.BotsWorkMoveToSessions()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
						})
						sid := sess.ID
						kit.BindTouchClick(c, moveBtn, func() {
							a.Host.TouchHapticSelection(c)
							a.AgentSetSessionShowInSessions(sid, true)
						})
					}
					if running {
						stopBtn := ui.ButtonBase(c.Key("stop")).Padding(3, 8).Radius(6).
							Background(p.Text.Alpha(.06)).Label(tx.BotsWorkStop()).Shrink(0)
						if stopBtn.Pressed() {
							stopBtn.Background(p.Pressed)
						} else if kit.TouchHover(c, stopBtn) {
							stopBtn.Background(p.Hover)
						}
						kit.ApplyHoverColorTransition(c, stopBtn)
						stopBtn.Children(func() {
							ui.Text(c, tx.BotsWorkStop()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
						})
						sid := sess.ID
						kit.BindTouchClick(c, stopBtn, func() {
							a.Host.TouchHapticSelection(c)
							a.AgentInterruptTurn(sid)
						})
					}
				})
			}
		})
	})
	return true
}

func (a *Controller) buildBotWorkActMenuItems(
	tx locales.Messages, sess agentproto.Session, running, canMove bool, openSession func(),
) []kit.ActionSheetItem {
	openIc := kit.ExternalOpenIcon
	items := []kit.ActionSheetItem{{
		Label: tx.BotsWorkOpen(),
		Icon:  &openIc,
		Run:   openSession,
	}}
	if running {
		stopIc := kit.AgentStopIcon
		sid := sess.ID
		items = append(items, kit.ActionSheetItem{
			Label: tx.BotsWorkStop(),
			Icon:  &stopIc,
			Run:   func() { a.AgentInterruptTurn(sid) },
		})
	}
	if canMove {
		sid := sess.ID
		if sess.ShowInSessions {
			botIc := kit.BotIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.BotsWorkMoveToBot(),
				Icon:  &botIc,
				Run:   func() { a.AgentSetSessionShowInSessions(sid, false) },
			})
		} else {
			sessIc := kit.MobileSessionsIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.BotsWorkMoveToSessions(),
				Icon:  &sessIc,
				Run:   func() { a.AgentSetSessionShowInSessions(sid, true) },
			})
		}
	}
	return items
}

// renderBotWorkPeekBanner shows a top bar when the user opens an unmoved bot
// background session in the Sessions workbench, linking back to the Bot and
// letting the user explicitly move the session into their Sessions list.
func (a *Controller) renderBotWorkPeekBanner(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	blk *kit.UIBlock, sess agentproto.Session,
) {
	if !sess.IsHiddenBotWork() {
		return
	}
	bots := a.Host.Bots()
	var botName, botChatID string
	var face kit.BotFace
	hasBot := false
	if bots != nil {
		if e, ok := bots.Find(kit.AgentSessionServerID(sess), sess.BotID); ok {
			hasBot = true
			botName = strings.TrimSpace(e.Name)
			botChatID = e.ChatSessionID
			face = kit.BotFace{BotAvatar: e.Avatar, Picture: bots.Picture(e), ID: e.ID, Still: true}
		}
	}

	bannerText := tx.BotWorkBannerFromFallback()
	backLabel := tx.BotWorkBannerBackFallback()
	if hasBot && botName != "" {
		bannerText = tx.BotWorkBannerFrom(botName)
		backLabel = tx.BotWorkBannerBack(botName)
	}
	canMove := a.AgentCanShowBotWorkInSessions(sess)
	narrow := kit.IsPhoneWorkspace(c)

	renderLead := func() {
		ui.Row(c.Key("lead")).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			if hasBot {
				kit.RenderBotPicture(c, face, 18)
			} else {
				kit.BotIcon.DrawView(c, 14, tones.Secondary, 0, true).Shrink(0)
			}
			ui.Text(c, bannerText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine().Ellipsis("…").MinWidth(0)
		})
	}
	renderActions := func() {
		ui.Row(c.Key("actions")).Shrink(0).Gap(6).AlignItems(ui.Center).Children(func() {
			if hasBot && botChatID != "" {
				backBtn := ui.ButtonBase(c.Key("back")).Height(24).Padding(0, 8).Radius(6).
					Background(p.Text.Alpha(.06)).Label(backLabel).Shrink(0)
				if backBtn.Pressed() {
					backBtn.Background(p.Pressed)
				} else if kit.TouchHover(c, backBtn) {
					backBtn.Background(p.Hover)
				}
				kit.ApplyHoverColorTransition(c, backBtn)
				backBtn.Children(func() {
					ui.Text(c, backLabel).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
				})
				chatID := botChatID
				kit.BindTouchClick(c, backBtn, func() {
					a.Host.TouchHapticSelection(c)
					a.BindActivePaneToSession(chatID)
				})
			}
			if canMove {
				moveBtn := ui.ButtonBase(c.Key("move")).Height(24).Padding(0, 9).Radius(6).
					Background(p.Accent.Alpha(.14)).Label(tx.BotsWorkMoveToSessions()).Shrink(0)
				if moveBtn.Pressed() {
					moveBtn.Background(p.Accent.Alpha(.24))
				} else if kit.TouchHover(c, moveBtn) {
					moveBtn.Background(p.Accent.Alpha(.20))
				}
				kit.ApplyHoverColorTransition(c, moveBtn)
				moveBtn.Children(func() {
					ui.Text(c, tx.BotsWorkMoveToSessions()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
				})
				sid := sess.ID
				kit.BindTouchClick(c, moveBtn, func() {
					a.Host.TouchHapticSelection(c)
					a.AgentSetSessionShowInSessions(sid, true)
				})
			} else {
				ui.Box(c.Key("in-bot-ws")).Height(24).Padding(0, 8).Radius(6).Center().
					Background(p.Text.Alpha(.05)).Shrink(0).Children(func() {
					ui.Text(c, tx.BotWorkBannerInBotWorkspace()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine()
				})
			}
		})
	}

	key := "bot-work-peek-" + blk.ID
	if narrow {
		ui.Column(c.Key(key)).FillWidth().MinWidth(0).Padding(8, 10).Gap(6).Radius(10).
			Background(p.Text.Alpha(.035)).Border(1, tones.CardBorder).Children(func() {
			renderLead()
			renderActions()
		})
		return
	}
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Padding(6, 10).Gap(10).Radius(10).AlignItems(ui.Center).
		Background(p.Text.Alpha(.035)).Border(1, tones.CardBorder).Children(func() {
		renderLead()
		renderActions()
	})
}
