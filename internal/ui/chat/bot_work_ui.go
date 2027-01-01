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
	canMove := a.AgentMayShowInList(sess)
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
						kit.RenderStatusDot(c, 7, statusTone)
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
							ui.Text(c, tx.HelperInList()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
						})
					} else if canMove {
						moveBtn := ui.ButtonBase(c.Key("move")).Padding(3, 8).Radius(6).
							Background(p.Accent.Alpha(.12)).Label(tx.HelperShowInList()).Shrink(0)
						if moveBtn.Pressed() {
							moveBtn.Background(p.Accent.Alpha(.22))
						} else if kit.TouchHover(c, moveBtn) {
							moveBtn.Background(p.Accent.Alpha(.18))
						}
						kit.ApplyHoverColorTransition(c, moveBtn)
						moveBtn.Children(func() {
							ui.Text(c, tx.HelperShowInList()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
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
			listIc := kit.AgentListMinusIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.HelperTakeOutOfList(),
				Icon:  &listIc,
				Run:   func() { a.AgentSetSessionShowInSessions(sid, false) },
			})
		} else {
			listIc := kit.AgentListPlusIcon
			items = append(items, kit.ActionSheetItem{
				Label: tx.HelperShowInList(),
				Icon:  &listIc,
				Run:   func() { a.AgentSetSessionShowInSessions(sid, true) },
			})
		}
	}
	return items
}
