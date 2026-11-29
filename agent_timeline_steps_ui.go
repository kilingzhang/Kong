package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const agentStopTaskConfirmTimeout = 4 * time.Second

// agentCanStopBackgroundTask reports whether the pane's session engine supports
// stopping an individual background task.
func (a *app) agentCanStopBackgroundTask(blockID string) bool {
	if a == nil {
		return false
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" {
		return false
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	if !ok {
		return false
	}
	sid := a.blockWorkspaceServerID(blk)
	if sid == localServerID && sess.ProjectID != "" {
		sid, _ = splitServerEntityID(sess.ProjectID)
	}
	return a.settingsCtrl().ProviderCapabilitiesForServer(sid, sess.EffectiveEngine()).SupportsStopTask
}

// agentStopTaskConfirming tracks the inline two-step stop confirmation window
// and automatically resets it once the timeout expires.
func (a *app) agentStopTaskConfirming(c *ui.Context, confirmKey string) bool {
	if a == nil || confirmKey == "" || a.agent.mediaModals.stopTaskConfirmKey != confirmKey {
		return false
	}
	if a.agent.mediaModals.stopTaskConfirmAt.IsZero() {
		a.agent.mediaModals.stopTaskConfirmAt = c.Now()
	}
	rem := agentStopTaskConfirmTimeout - c.Now().Sub(a.agent.mediaModals.stopTaskConfirmAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	a.agent.mediaModals.stopTaskConfirmKey = ""
	a.agent.mediaModals.stopTaskConfirmAt = time.Time{}
	return false
}

// renderAgentStopTaskButton renders the inline Stop pill with a two-step
// confirmation step before invoking onConfirm.
func (a *app) renderAgentStopTaskButton(c *ui.Context, opts agentStopTaskButtonOpts) {
	p, tones, tx, keyPrefix, confirmKey, hint, padX, marginLeft, disableMotion, onConfirm :=
		opts.p, opts.tones, opts.tx, opts.keyPrefix, opts.confirmKey, opts.hint, opts.padX, opts.marginLeft, opts.disableMotion, opts.onConfirm
	btnH := float32(20)
	btnR := float32(6)
	fontSize := float32(10.5)
	if kit.UsesTouchControls(c) {
		btnH = 32
		btnR = btnH / 2
		fontSize = 11.5
		padX = max(padX, 10)
	}
	if a.agentStopTaskConfirming(c, confirmKey) {
		ui.Row(c.Key(keyPrefix+"-confirm-wrap")).Shrink(0).Gap(4).Margin(0, 0, 0, marginLeft).AlignItems(ui.Center).Children(func() {
			confirmBtn := ui.ButtonBase(c.Key(keyPrefix+"-confirm")).Height(btnH).Padding(0, padX).Radius(btnR).
				Center().Shrink(0).Background(p.Danger.Alpha(0.20)).Border(0.75, p.Danger.Alpha(0.55)).
				Label(tx.AgentStopTaskConfirmAction()).Tooltip(hint)
			if confirmBtn.Pressed() {
				confirmBtn.Background(p.Danger.Alpha(0.36))
			} else if kit.TouchHover(c, confirmBtn) {
				confirmBtn.Background(p.Danger.Alpha(0.28))
			}
			kit.ApplyTouchPressScale(c, confirmBtn, 0.94, disableMotion)
			confirmBtn.Children(func() {
				ui.Text(c, tx.AgentStopTaskConfirmAction()).FontSize(fontSize).FontWeight(600).TextColor(p.DangerOnContainer).SingleLine()
			})
			confirmBtn.OnClick(func() {
				a.wsCtrl().TouchHapticSelection(c)
				a.agent.mediaModals.stopTaskConfirmKey = ""
				a.agent.mediaModals.stopTaskConfirmAt = time.Time{}
				if onConfirm != nil {
					onConfirm()
				}
				c.Services().Invalidate()
			})

			cancelBtn := ui.ButtonBase(c.Key(keyPrefix+"-cancel")).Height(btnH).Padding(0, padX).Radius(btnR).
				Center().Shrink(0).Background(p.Hover).Label(tx.ServerCancel())
			if cancelBtn.Pressed() {
				cancelBtn.Background(p.Selected)
			} else if kit.TouchHover(c, cancelBtn) {
				cancelBtn.Background(p.Pressed)
			}
			kit.ApplyTouchPressScale(c, cancelBtn, 0.94, disableMotion)
			cancelBtn.Children(func() {
				ui.Text(c, tx.ServerCancel()).FontSize(fontSize).FontWeight(500).TextColor(tones.Secondary).SingleLine()
			})
			cancelBtn.OnClick(func() {
				a.wsCtrl().TouchHapticSelection(c)
				a.agent.mediaModals.stopTaskConfirmKey = ""
				a.agent.mediaModals.stopTaskConfirmAt = time.Time{}
				c.Services().Invalidate()
			})
		})
		return
	}

	stopBtn := ui.ButtonBase(c.Key(keyPrefix)).Height(btnH).Padding(0, padX).Margin(0, 0, 0, marginLeft).Radius(btnR).
		Center().Shrink(0).Background(p.DangerContainer).Label(tx.AgentStopTaskAction()).Tooltip(hint)
	if stopBtn.Pressed() {
		stopBtn.Background(p.Danger.Alpha(0.28))
	} else if kit.TouchHover(c, stopBtn) {
		stopBtn.Background(p.Danger.Alpha(0.20))
	}
	kit.ApplyTouchPressScale(c, stopBtn, 0.94, disableMotion)
	stopBtn.Children(func() {
		ui.Text(c, tx.AgentStopTaskAction()).FontSize(fontSize).FontWeight(500).TextColor(p.DangerOnContainer).SingleLine()
	})
	stopBtn.OnClick(func() {
		a.wsCtrl().TouchHapticSelection(c)
		a.agent.mediaModals.stopTaskConfirmKey = confirmKey
		a.agent.mediaModals.stopTaskConfirmAt = c.Now()
		c.Services().Invalidate()
	})
}

type agentAssistantItemArgs struct {
	t              *ui.Theme
	p              kit.Palette
	tones          agentTones
	tx             locales.Messages
	pv             *agentPaneView
	blockID        string
	sv             *agentSessionView
	projectRoot    string
	item           *agentRenderItem
	turnHovered    bool
	isLatestTurn   bool
	terminalAnswer bool
	reserveFooter  bool
}

func (a *app) renderAgentAssistantItem(c *ui.Context, args agentAssistantItemArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	pv, blockID, sv, projectRoot, item := args.pv, args.blockID, args.sv, args.projectRoot, args.item
	reserveFooter := args.reserveFooter
	mdOpts := a.agentMarkdownOptions(c, t, pv, blockID, projectRoot, tx, agentMarkdownChatStyle)
	itemKey := agentchat.ItemKey(item)
	msgCol := ui.Column(c.Key("msg-" + itemKey)).MinWidth(0).Gap(3)
	if pv != nil {
		if pv.mdLayout.itemBounds == nil {
			pv.mdLayout.itemBounds = make(map[string]ui.Rect)
		}
		pv.mdLayout.itemBounds[item.ID] = msgCol.Bounds()
	}
	msgCol.Children(func() {
		if pv != nil && pv.citations.citationMessageElementIDs != nil {
			pv.citations.citationMessageElementIDs[item.ID] = pv.citations.citationMessageElementIDs[item.ID][:0]
		}
		mdEl, streaming := a.renderAgentAssistantBody(c, agentCitationCardArgs{
			t: t, p: p, tones: tones, tx: tx, pv: pv,
			blockID: blockID, projectRoot: projectRoot, item: item, mdOpts: mdOpts,
		})
		if pv != nil && len(pv.citations.citationMessageElementIDs[item.ID]) == 0 {
			if pv.citations.citationMessageIDs == nil {
				pv.citations.citationMessageIDs = make(map[uint64]string)
			}
			pv.citations.citationMessageIDs[mdEl.ID()] = item.ID
			if pv.citations.citationMessageElementIDs == nil {
				pv.citations.citationMessageElementIDs = make(map[string][]uint64)
			}
			pv.citations.citationMessageElementIDs[item.ID] = append(pv.citations.citationMessageElementIDs[item.ID][:0], mdEl.ID())
			a.renderAgentCitationHighlight(c, p, pv, item.ID, mdEl.ID(), msgCol)
		}
		revealed := true
		if streaming {
			revealed = noteChatStreamReveal(pv, mdEl)
		}
		if pv != nil && (!item.Completed || item.Status == "running" || !revealed) {
			pv.creating.streamingActive = true
		}
		if item.DetailMeta.DetailTruncated {
			sessID := ""
			if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
				sessID = blk.SessionID
			}
			a.renderAgentItemPullStatus(c, agentItemPullStatusArgs{t: t, p: p, tones: tones, tx: tx, sessionID: sessID, sv: sv, item: item, key: "assistant-pull-" + itemKey})
		}
		var paneTr *translationui.PaneState
		if pv != nil {
			paneTr = &pv.transUI
		}
		sessIDForTr, engForTr := "", ""
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
			sessIDForTr = blk.SessionID
			engForTr = a.effectivePaneEngine(blk, pv)
		}
		a.translation().RenderAssistantOverlay(c, translationui.AssistantOverlayOpts{
			T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
			CardBg: tones.CardBg, CardBorder: tones.CardBorder, Tx: tx,
			Pane: paneTr, SessionID: sessIDForTr, EffEngine: engForTr,
			Item: translationItemSnapshot(item), DisableMotion: a.agentMotionDisabled(c),
		})

		// Only the terminal assistant message of a turn owns the footer. When
		// one turn includes several final answers, repeating Copy/Fork/Ended
		// under each one makes a single turn look like several turns.
		if !reserveFooter {
			return
		}
		a.renderAgentAssistantFooter(c, args, itemKey, revealed)
	})
}

func (a *app) renderAgentAssistantFooter(c *ui.Context, args agentAssistantItemArgs, itemKey string, revealed bool) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	pv, blockID, sv, projectRoot, item := args.pv, args.blockID, args.sv, args.projectRoot, args.item
	turnHovered, isLatestTurn, terminalAnswer := args.turnHovered, args.isLatestTurn, args.terminalAnswer
	citCount := agentMemoryCitationCount(item.Citations)
	// Always reserve the 22pt footer slot so stream completion never shifts
	// content height by +25pt; keep buttons unmounted until revealed so
	// streaming messages expose no Copy/Fork controls prematurely.
	disableMotion := a.agentMotionDisabled(c)
	footReady := terminalAnswer && item.Completed && revealed
	if !footReady && a.viewport.DockedComposer && a.viewport.IsCompactOrShort() {
		// On compact/short mobile viewports, skip the invisible 44pt touch footer
		// placeholder while streaming so live output stays visible right above the
		// composer (especially with the keyboard open or in landscape).
		return
	}
	touchControls := kit.UsesTouchControls(c)
	btnW, btnH := turnFooterActionSize(c)
	footGap := float32(3)
	actionGap := float32(1)
	if touchControls {
		footGap = 2
		actionGap = 0
	}
	footRow := ui.Row(c.Key("msg-foot-" + itemKey)).Gap(footGap).AlignItems(ui.Center).Wrap()
	if touchControls && footReady {
		footRow.MinHeight(btnH)
	} else {
		footRow.Height(btnH)
	}
	if !footReady {
		turnActionVisibility(footRow, "foot-vis", 0, true)
		footRow.Opacity(0).IgnoreInput(true).AccessHidden(true)
		return
	}
	copied := agentItemCopyState(c, sv, itemKey)
	footTarget := float32(0)
	if touchControls || turnHovered || copied || item.Status == "interrupted" || citCount > 0 || footRow.Hovered() {
		footTarget = 1
	} else if isLatestTurn {
		footTarget = 0.78
	}
	if vis := turnActionVisibility(footRow, "foot-vis", footTarget, disableMotion); vis < 0.999 {
		footRow.Opacity(vis)
	}
	footRow.Children(func() {
		ui.Row(c).Gap(actionGap).AlignItems(ui.Center).Shrink(0).Children(func() {
			renderTurnCopyButton(c, agentTurnCopyOpts{
				tones: tones, p: p,
				btnKey: "msg-copy-" + itemKey, swapKey: "copy-swap-" + itemKey,
				copyLabel: tx.AgentCopyMessage(), copiedLabel: tx.AgentCopiedMessage(), textToCopy: item.Text,
				copied: copied, disableMotion: disableMotion, sv: sv, itemID: itemKey,
			})

			sessID := ""
			engine := ""
			if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
				sessID = blk.SessionID
				engine = a.effectivePaneEngine(blk, pv)
			}
			if sessID != "" && agentTurnCanFork(sv, item) {
				forkKey := agentPendingOpKey(agentPendingFork, sessID)
				forkActive := a.agentPendingOpActive(c, forkKey)
				forkTarget := a.agentPendingOpDetail(forkKey)
				forkPending := forkActive && (forkTarget == item.TurnID || (forkTarget == "" && isLatestTurn))
				forkLabel := tx.AgentTurnForkAction()
				if forkPending {
					forkLabel = tx.AgentForkingAction()
				}
				forkBtn := ui.ButtonBase(c.Key("msg-fork-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
					Label(forkLabel).Tooltip(forkLabel).Disabled(forkPending)
				styleTurnGhostAction(c, forkBtn, p, false, disableMotion)
				forkColor := tones.Secondary
				if kit.TouchHover(c, forkBtn) || forkBtn.Pressed() {
					forkColor = p.Text
				}
				forkBtn.Children(func() {
					if forkPending {
						kit.RenderPixelOrbitSpinner(c, 12.5, t.Dark, p, disableMotion)
						return
					}
					agentForkIcon.StandardView(c, forkColor)
				})
				if !forkPending {
					turnID := item.TurnID
					forkBtn.OnClick(func() {
						a.wsCtrl().TouchHapticMedium(c)
						a.agentForkSession(sessID, turnID)
					})
				}
			}
			a.translation().RenderHoverActionButton(c, translationui.HoverBtnOpts{
				P: p, Secondary: tones.Secondary, Tx: tx, SessionID: sessID, Engine: engine,
				Item: translationItemSnapshot(item), DisableMotion: disableMotion,
			})
		})

		if endMs := agentTurnEndMsFor(sv, item); endMs > 0 {
			endTime := time.UnixMilli(endMs).Local()
			full := endTime.Format("2006-01-02 15:04:05")
			ui.Text(c, tx.AgentTurnEndedAt(formatAgentSentTime(endMs, c.Now()))).FontSize(11).
				FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().
				Tooltip(tx.AgentTurnEndedAt(full))
		}

		if citCount > 0 {
			a.renderAgentMemoryCitations(c, agentMemoryCiteArgs{
				t: t, p: p, tones: tones, tx: tx,
				blockID: blockID, projectRoot: projectRoot, itemKey: itemKey,
				count: citCount, cit: item.Citations,
			})
		}

		if item.Status == "interrupted" {
			intPill := ui.Box(c).Height(20).Padding(0, 8).Center()
			kit.ApplyPillSurface(intPill, c, p, 10, false, a.material == 0)
			intPill.Children(func() {
				ui.Text(c, tx.AgentTurnInterrupted()).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
			})
		}
	})
}

// A running session can fork any completed turn. Only the turn that is
// currently producing output is excluded, because lastTurnId must reference a
// persisted, finished turn.
func agentTurnCanFork(sv *agentSessionView, item *agentRenderItem) bool {
	if sv == nil || item == nil {
		return false
	}
	turnID := strings.TrimSpace(item.TurnID)
	if turnID == "" || !item.Completed || item.Status == "running" {
		return false
	}
	activeTurnID := strings.TrimSpace(sv.ActiveTurnID)
	return activeTurnID == "" || turnID != activeTurnID
}

func (a *app) renderAgentComposer(c *ui.Context, args agentComposerPaneArgs) {
	t, p, tones, tx, blk, pv, sess, paneW :=
		args.t, args.p, args.tones, args.tx, args.blk, args.pv, args.sess, args.paneW
	if sess.IsProviderNativeSubagent() {
		a.companion().RenderProviderSubagentBar(c, p, kit.AgentTones(tones), tx, blk.ID, sess, paneW)
		return
	}
	running := sess.HasActiveWork()
	effEngine := a.effectivePaneEngine(blk, pv)
	sessSID, _ := splitServerEntityID(sess.ID)
	if sessSID == localServerID {
		sessSID = a.blockWorkspaceServerID(blk)
	}
	effModel := pv.pickerUI.modelOverride
	if effModel == "" && effEngine == sess.EffectiveEngine() {
		effModel = sess.UserSelection.Model
	}
	effEffort := pv.pickerUI.effortOverride
	if effEffort == "" && effEngine == sess.EffectiveEngine() {
		effEffort = sess.UserSelection.Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.settingsCtrl().DefaultEffortForEngineModel(sessSID, effEngine, effModel)
	}
	effSandbox := pv.pickerUI.sandboxOverride
	if effSandbox == "" {
		if sess.RuntimeMode != "" {
			effSandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentproto.RuntimeModeFullAccess
		}
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	if !hasProj {
		proj, hasProj = a.agentPaneProject(blk)
	}

	colMaxW := a.agentChatColumnMaxWidth(paneW)
	sidePad := float32(16)
	padTop := float32(4)
	padBot := float32(12)
	if a.viewport.DockedComposer {
		padTop = 6
		padBot = 12
		if a.viewport.IsCompact() {
			sidePad = 12
		}
		if a.viewport.KeyboardOpen {
			padTop = 4
			padBot = 4
			if a.viewport.IsShort() {
				padTop = 2
				padBot = 2
			}
			if a.viewport.IsCompact() {
				sidePad = 10
			}
		}
	}
	lane := a.threadDetails().ResolveChatLane(c, tdBlockRef(blk), pv.tdState(), paneW, sidePad, colMaxW)
	sideChatWidth := float32(0)
	if sess.IsSideChat() && a.wsCtrl().IsDesktopPlatform() && !a.viewport.DockedComposer {
		sideChatWidth = lane.Width
	}
	wrap := ui.Row(c.Key("composer-wrap-"+blk.ID)).Justify(ui.Center).Padding(padTop, sidePad+lane.InsetEnd, padBot, sidePad+lane.InsetStart).MinWidth(0)
	if a.viewport.DockedComposer {
		wrap.FillWidth().Shrink(0).PassThrough()
		if !a.viewport.IsCompactOrShort() {
			wrap.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 0.5}, tones.CardBorder.Alpha(0.55), 0)
			})
		}
	} else {
		wrap.Absolute().Left(0).Right(0).Bottom(0).ZIndex(20).PassThrough()
	}
	wrap.Draw(func(_ *ui.Painter, r ui.Rect) {
		if math.Abs(float64(pv.composerH-r.H)) > 0.5 {
			pv.composerH = r.H
			c.Invalidate()
		}
	})
	wrap.Children(func() {
		ui.Column(c).Grow(1).MaxWidth(colMaxW).MinWidth(0).Gap(8).Children(func() {
			var sv *agentSessionView
			if sess.ID != "" {
				sv = a.agent.ensureSessionView(sess.ID)
			}
			a.approvals().RenderDockedUserInput(c, a.approvalDeckArgs(agentComposerDeckArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, sv: sv}))
			// Setup banners block the next send, so they sit just above the input
			// where the user reads and acts, instead of at the top of a long
			// transcript that scrolls out of view while the session is active.
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, sessSID)
			if blk != nil && pv != nil {
				a.translation().RenderComposerErrorBar(c, translationui.ComposerErrorBarOpts{
					Palette: p, Secondary: tones.Secondary, CardBorder: tones.CardBorder, Tx: tx,
					BlockID: blk.ID, SessionID: blk.SessionID, Draft: pv.draft, Pane: &pv.transUI,
				})
			}
			if sessSID == localServerID {
				if a.gwMgr().ServerConnectionLost() {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				}
			} else if conn, ok := a.gwMgr().RemoteConnSnapshot(sessSID); !ok || !conn.Connected {
				if conn.Connecting {
					a.renderAgentNoticeBanner(c, p, "warning", tx.AgentReconnectingGeneric())
				} else {
					a.renderAgentNoticeBanner(c, p, "warning", tx.RemoteHostNotConnected(a.gwMgr().ServerLabel(sessSID)))
				}
			}
			if sess.ID != "" && sess.BackgroundTaskCount > 0 && (sv == nil || sv.ActiveTurnID == "") {
				a.renderAgentBackgroundTasksBanner(c, t, p, tx, blk.ID, sess)
			} else if kit.SessionHasActiveTurnStall(sess) && sess.ID != "" {
				a.renderAgentTurnStallBanner(c, t, p, tx, blk.ID, sess)
			}
			a.companion().RenderMergeBackNotice(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
			if sess.ID != "" {
				a.renderAgentSessionGoalLine(c, agentComposerDeckArgs{
					t: t, p: p, tones: tones, tx: tx, blockID: blk.ID, sv: sv, sess: sess,
				})
			}
			a.renderAgentUnifiedComposer(c, agentUnifiedComposerArgs{
				t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, proj: proj, hasProj: hasProj,
				effModel: effModel, shownEffort: shownEffort, effSandbox: effSandbox,
				running: running, isDraft: false, sideChatWidth: sideChatWidth,
				onSubmit: func(text string) {
					a.agentSubmitOrSteer(blk.ID, agentPrepareSubmitText(pv, text))
				},
				onInterrupt: func() {
					a.agentInterruptTurn(sess.ID)
				},
			})
		})
	})
}

// renderAgentBackgroundTasksBanner keeps finite background commands running
// after a turn settled visible above the composer with a one-click stop action.
func (a *app) renderAgentBackgroundTasksBanner(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blkID string, sess agentproto.Session) {
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	stalled := sess.BackgroundTaskStalledSinceMs > 0
	bgColor := p.InfoContainer.Alpha(0.72)
	borderColor := p.Info.Alpha(0.30)
	textColor := p.InfoOnContainer
	bannerText := tx.AgentBackgroundTasksRunning(sess.BackgroundTaskCount)
	if stalled {
		if !c.WindowHidden() {
			c.After(time.Minute)
		}
		silentFor := max(time.Minute, c.Now().Sub(time.UnixMilli(sess.BackgroundTaskStalledSinceMs)))
		bgColor = p.WarningContainer.Alpha(0.82)
		borderColor = p.Warning.Alpha(0.35)
		textColor = p.WarningOnContainer
		bannerText = tx.AgentBackgroundTasksNoOutput(sess.BackgroundTaskCount, kit.FormatSidebarDuration(tx, silentFor))
	}
	row := ui.Row(c.Key("bg-tasks-banner-"+blkID)).FillWidth().MinHeight(36).Padding(6, 10).Gap(8).
		AlignItems(ui.Center).Radius(10).
		Background(bgColor).Border(0.5, borderColor)
	row.Children(func() {
		if stalled {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(statusColors.Pending).Shrink(0)
		} else {
			kit.RenderPixelOrbitSpinner(c, 12, t.Dark, kit.SidebarStatusSpritePalette(statusColors.Running), a.agentMotionDisabled(c))
		}
		ui.Text(c, bannerText).FontSize(12).FontWeight(500).TextColor(textColor).Grow(1).MinWidth(0)
		if stalled {
			a.renderAgentBannerActionButton(c, p, "bg-tasks-continue-"+blkID, tx.AgentTurnStallContinueButton(), textColor, func() {
				a.agentExtendTurnStall(sess.ID)
			})
		}
		a.renderAgentBannerActionButton(c, p, "bg-tasks-stop-"+blkID, tx.AgentStop(), textColor, func() {
			a.agentInterruptTurn(sess.ID)
		})
	})
}

func (a *app) renderAgentTurnStallBanner(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blkID string, sess agentproto.Session) {
	if !c.WindowHidden() {
		c.After(time.Minute)
	}
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	textColor := p.WarningOnContainer
	bannerText := formatAgentTurnStallText(tx, c.Now(), sess.TurnStall)
	row := ui.Row(c.Key("turn-stall-banner-"+blkID)).FillWidth().MinHeight(36).Padding(6, 10).Gap(8).
		AlignItems(ui.Center).Radius(10).
		Background(p.WarningContainer.Alpha(0.82)).Border(0.5, p.Warning.Alpha(0.35))
	row.Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Background(statusColors.Pending).Shrink(0)
		ui.Text(c, bannerText).FontSize(12).FontWeight(500).TextColor(textColor).Grow(1).MinWidth(0)
		a.renderAgentBannerActionButton(c, p, "turn-stall-continue-"+blkID, tx.AgentTurnStallContinueButton(), textColor, func() {
			a.agentExtendTurnStall(sess.ID)
		})
		a.renderAgentBannerActionButton(c, p, "turn-stall-stop-"+blkID, tx.AgentStop(), textColor, func() {
			a.agentInterruptTurn(sess.ID)
		})
	})
}

func (a *app) renderAgentBannerActionButton(c *ui.Context, p kit.Palette, key, label string, textColor ui.Color, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Height(kit.WorkspaceControlSize(c, 24)).Padding(0, 10).Radius(12).Center().Shrink(0).
		Label(label)
	if btn.Hovered() {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(textColor).SingleLine()
	})
	if btn.Clicked() {
		onClick()
	}
}

func formatAgentTurnStallText(tx locales.Messages, now time.Time, st *agentproto.SessionStallState) string {
	if st == nil || st.SinceMs <= 0 {
		return ""
	}
	silentFor := max(time.Minute, now.Sub(time.UnixMilli(st.SinceMs)))
	dur := kit.FormatSidebarDuration(tx, silentFor)
	switch st.Kind {
	case agentproto.StallKindSingleCoreSpin:
		if st.ProcessName != "" && st.ProcessPID > 0 {
			return tx.AgentTurnStallSingleCoreSpin(st.ProcessName, strconv.Itoa(st.ProcessPID), int(math.Round(st.CPUPercent)), dur)
		}
	case agentproto.StallKindIdleProcess:
		if st.ProcessName != "" && st.ProcessPID > 0 {
			return tx.AgentTurnStallIdleProcess(st.ProcessName, strconv.Itoa(st.ProcessPID), dur)
		}
	case agentproto.StallKindChannelSilent:
		return tx.AgentTurnStallChannelSilent(dur)
	}
	if cmd := strings.TrimSpace(st.Command); cmd != "" {
		return tx.AgentTurnStallSilentOutputCmd(dur, cmd)
	}
	return tx.AgentTurnStallSilentOutput(dur)
}

const composerCursorDwell = 65 * time.Millisecond

type agentComposerCitation struct {
	start, end  int
	label       string
	text        string
	chromeWidth float32
}

// Snap an interior endpoint outward so mouse selections and word navigation
// never leave an editable caret within the serialized citation.
func (chip agentComposerCitation) selection(anchor, caret int) (int, int) {
	if anchor == caret && chip.start < caret && caret < chip.end {
		return chip.end, chip.end
	}
	from, to := min(anchor, caret), max(anchor, caret)
	if chip.start < from && from < chip.end {
		from = chip.start
	}
	if chip.start < to && to < chip.end {
		to = chip.end
	}
	if anchor > caret {
		return to, from
	}
	return from, to
}

func handleComposerCitationKey(k ui.TextKey, draft string, chips []agentComposerCitation) bool {
	text := k.Text()
	if text != draft {
		chips = make([]agentComposerCitation, 0, len(chips))
		for _, match := range collectAgentPromptReferences(text) {
			start, end := assistantCitationByteRangeToRune(text, match.start, match.end)
			chips = append(chips, agentComposerCitation{start: start, end: end})
		}
	}
	anchor, caret := k.Selection()
	for _, chip := range chips {
		from, to := chip.selection(anchor, caret)
		if from != anchor || to != caret {
			k.SetSelection(from, to)
			anchor, caret = from, to
		}
	}

	mods := k.Mods &^ ui.Shift
	if mods == 0 || mods == ui.Alt || mods == ui.Ctrl {
		extend := k.Mods&ui.Shift != 0
		word := mods != 0
		var runes []rune
		if word {
			runes = []rune(text)
		}
		for _, chip := range chips {
			after := caret == chip.end || word && caret > chip.end && composerCitationWordGap(runes[chip.end:caret])
			before := caret == chip.start || word && caret < chip.start && composerCitationWordGap(runes[caret:chip.start])
			switch k.Key {
			case ui.KeyLeft, ui.KeyRight:
				if anchor != caret && !extend {
					break
				}
				next := caret
				if k.Key == ui.KeyLeft && after {
					next = chip.start
				}
				if k.Key == ui.KeyRight && before {
					next = chip.end
				}
				if next != caret {
					if !extend {
						anchor = next
					}
					k.SetSelection(anchor, next)
					return true
				}
			case ui.KeyBackspace, ui.KeyDelete:
				if anchor == caret && (k.Key == ui.KeyBackspace && after ||
					k.Key == ui.KeyDelete && before) {
					// The editor deletes this selection as its normal, undoable edit.
					k.SetSelection(min(chip.start, caret), max(chip.end, caret))
					return false
				}
			}
		}
	}
	return false
}

func composerCitationWordGap(runes []rune) bool {
	for _, r := range runes {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			return false
		}
	}
	return true
}

func (a *app) renderAgentComposerCitations(
	c *ui.Context, body, in ui.Element, args agentComposerDeckArgs,
) []agentComposerCitation {
	t, p, tx, blk, pv := args.t, args.p, args.tx, args.blk, args.pv
	matches := collectAgentPromptReferences(pv.draft)
	if len(matches) == 0 {
		pv.citations.composerCitationRects = pv.citations.composerCitationRects[:0]
		return nil
	}

	const gap float32 = 3
	fontSize := a.contentFontSize()
	iconSize := min(float32(14), fontSize)
	maxWidth := float32(260)
	if width := in.Bounds().W; width > 0 {
		maxWidth = min(maxWidth, width)
	}
	metrics := (ui.Font{Family: t.Font, Size: fontSize}).Metrics()
	chips := make([]agentComposerCitation, 0, len(matches))
	anchor, caret := in.TextAnchorCaret()
	from, to := anchor, caret
	for _, match := range matches {
		start, end := assistantCitationByteRangeToRune(pv.draft, match.start, match.end)
		label := a.agentPromptReferenceLabel(tx, match)
		text := label
		chromeWidth := iconSize + gap
		if match.session == nil {
			chromeWidth = 2*iconSize + 3*gap
		} else {
			text = "· " + match.session.displayTitle(tx)
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Weight: 500})
		width := min(maxWidth, chromeWidth+float32(math.Ceil(float64(labelWidth))))
		chip := agentComposerCitation{start: start, end: end, label: label, text: text, chromeWidth: chromeWidth}
		chips = append(chips, chip)
		from, to = chip.selection(from, to)
		// The first rune reserves the inline box. The serialized tail stays
		// in the draft and contributes neither visible text nor line height.
		in.TextRanges(
			ui.TextRange{Start: start, End: start + 1, ObjectWidth: width, ObjectHeight: metrics.Ascent, ObjectDescent: metrics.Descent},
			ui.TextRange{Start: start + 1, End: end, Size: 0.0001, Hidden: true},
		)
	}
	if from != anchor || to != caret {
		in.SetTextSelection(from, to)
	}

	// ButtonBase supplies keyboard focus and accessibility for both actions.
	// It takes its position from the previous layout and stays out of text flow.
	ink := p.AccentOnContainer
	bounds := body.LayoutBounds()
	inputBounds := in.LayoutBounds()
	for i, match := range matches {
		if i >= len(pv.citations.composerCitationRects) {
			break
		}
		rect := pv.citations.composerCitationRects[i]
		chip := chips[i]
		if rect.W < chip.chromeWidth || rect.H <= 0 {
			continue
		}
		label := chip.label
		key := blk.ID + "-" + strconv.Itoa(i)
		ui.Row(c.Key("composer-inline-citation-"+key)).
			Absolute().Left(inputBounds.X-bounds.X+rect.X).Top(inputBounds.Y-bounds.Y+rect.Y).Size(rect.W, rect.H).
			AlignItems(ui.Center).Gap(gap).ZIndex(1).Children(func() {
			link := ui.ButtonBase(c.Key("composer-citation-open-" + key)).
				FillHeight().MinWidth(0).Grow(1).Gap(gap).AlignItems(ui.Center).Radius(3).
				Cursor(ui.CursorPointer).Role(ui.RoleLink).Label(label)
			link.Children(func() {
				if match.session == nil {
					ui.Image(c, kit.CitationQuoteSVG).Size(iconSize, iconSize).Shrink(0).TextColor(ink)
				} else {
					kit.EngineBrandIcon(match.session.AgentType).DrawView(c, iconSize, ink, 0, false).Shrink(0)
				}
				text := ui.Text(c, chip.text).FontSize(fontSize).FontWeight(500).TextColor(ink).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if link.Hovered() || link.FocusVisible() {
					text.Underline().UnderlineOffset(2)
				}
			})
			if match.session != nil {
				a.configureAgentSessionReferenceLink(link, match.session, label)
				return
			}
			link.Tooltip(label).OnClick(func() { a.agentRevealCitation(c, blk, pv, match.citation, nil) })

			editLabel := tx.AgentCitationAddComment()
			if citation.Comment(match.citation) != "" {
				editLabel = tx.AgentCitationEditComment()
			}
			edit := ui.ButtonBase(c.Key("composer-citation-comment-" + key)).
				Width(iconSize + gap).FillHeight().Shrink(0).Center().Radius(3).
				Cursor(ui.CursorPointer).Label(editLabel).Tooltip(editLabel)
			if edit.Hovered() || edit.FocusVisible() {
				edit.Background(p.Accent.Alpha(0.12))
			}
			edit.Children(func() {
				ui.Image(c, kit.CitationEditSVG).Size(iconSize-1, iconSize-1).TextColor(ink)
			})
			anchor := rect
			anchor.X, anchor.Y = in.LocalToWindow(rect.X, rect.Y)
			edit.OnClick(func() {
				pv.openAgentCitationComment(match.citation, chip.start, anchor)
				c.Invalidate()
			})
		})
	}

	in.Draw(func(_ *ui.Painter, inputBox ui.Rect) {
		changed := len(pv.citations.composerCitationRects) != len(chips)
		pv.citations.composerCitationRects = slices.Grow(pv.citations.composerCitationRects[:0], len(chips))[:len(chips)]
		for i, chip := range chips {
			var bounds ui.Rect
			for _, rect := range in.TextRangeRects(chip.start, chip.start+1) {
				if rect.W > 1 {
					// Inactive panes can paint into a layer with a different origin.
					rect.X -= inputBox.X
					rect.Y -= inputBox.Y
					bounds = rect
					break
				}
			}
			if pv.citations.composerCitationRects[i] != bounds {
				pv.citations.composerCitationRects[i] = bounds
				changed = true
			}
		}
		if changed {
			c.Invalidate()
		}
	})
	return chips
}
