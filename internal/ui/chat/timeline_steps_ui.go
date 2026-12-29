package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

const agentStopTaskConfirmTimeout = 4 * time.Second

// agentCanStopBackgroundTask reports whether the pane's session engine supports
// stopping an individual background task.
func (a *Controller) agentCanStopBackgroundTask(blockID string) bool {
	if a == nil {
		return false
	}
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || strings.TrimSpace(blk.SessionID) == "" {
		return false
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok {
		return false
	}
	return a.paneSupports(blk, nil, sess.EffectiveEngine(), a.supportsStopTask)
}

func (a *Controller) supportsStopTask(serverID, engine string) bool {
	return a.Host.ProviderCapabilitiesForServer(serverID, engine).SupportsStopTask
}

// agentStopTaskConfirming tracks the inline two-step stop confirmation window
// and automatically resets it once the timeout expires.
func (a *Controller) agentStopTaskConfirming(c *ui.Context, confirmKey string) bool {
	if a == nil || confirmKey == "" || a.State.MediaModals.stopTaskConfirmKey != confirmKey {
		return false
	}
	if a.State.MediaModals.stopTaskConfirmAt.IsZero() {
		a.State.MediaModals.stopTaskConfirmAt = c.Now()
	}
	rem := agentStopTaskConfirmTimeout - c.Now().Sub(a.State.MediaModals.stopTaskConfirmAt)
	if rem > 0 {
		c.After(rem)
		return true
	}
	a.State.MediaModals.stopTaskConfirmKey = ""
	a.State.MediaModals.stopTaskConfirmAt = time.Time{}
	return false
}

// IsAgentStopTaskConfirming reports whether confirmKey is currently awaiting confirmation.
func (a *Controller) IsAgentStopTaskConfirming(c *ui.Context, confirmKey string) bool {
	if a == nil || confirmKey == "" || a.State.MediaModals.stopTaskConfirmKey != confirmKey {
		return false
	}
	if a.State.MediaModals.stopTaskConfirmAt.IsZero() {
		return true
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	return now.Sub(a.State.MediaModals.stopTaskConfirmAt) < agentStopTaskConfirmTimeout
}

// renderAgentStopTaskButton renders the inline Stop pill with a two-step
// confirmation step before invoking onConfirm.
func (a *Controller) RenderAgentStopTaskButton(c *ui.Context, opts AgentStopTaskButtonOpts) {
	p, tones, tx, keyPrefix, confirmKey, hint, padX, marginLeft, disableMotion, onConfirm :=
		opts.P, opts.Tones, opts.Tx, opts.KeyPrefix, opts.ConfirmKey, opts.Hint, opts.PadX, opts.marginLeft, opts.DisableMotion, opts.OnConfirm
	btnH := float32(20)
	btnR := float32(6)
	fontSize := kit.FontCaption
	if kit.UsesTouchControls(c) {
		btnH = 32
		btnR = btnH / 2
		fontSize = kit.FontLabel
		padX = max(padX, 10)
	}
	if a.agentStopTaskConfirming(c, confirmKey) {
		ui.Row(c.Key(keyPrefix+"-confirm-wrap")).Shrink(0).Gap(4).Margin(0, 0, 0, marginLeft).AlignItems(ui.Center).Children(func() {
			confirmBtn := ui.ButtonBase(c.Key(keyPrefix + "-confirm")).Height(btnH).Radius(btnR).
				Center().Shrink(0).Label(tx.AgentStopTaskConfirmAction()).Tooltip(hint)
			confirmBtn.Children(func() {
				vis := ui.Box(c).FillHeight().Padding(0, padX).Radius(btnR).Center().
					Background(p.Danger.Alpha(0.20)).Border(0.75, p.Danger.Alpha(0.55))
				if confirmBtn.Pressed() {
					vis.Background(p.Danger.Alpha(0.36))
				} else if kit.TouchHover(c, confirmBtn) {
					vis.Background(p.Danger.Alpha(0.28))
				}
				kit.ApplyTouchPressScaleTarget(c, confirmBtn, vis, 0.92, disableMotion)
				vis.Children(func() {
					ui.Text(c, tx.AgentStopTaskConfirmAction()).FontSize(fontSize).FontWeight(kit.WeightStrong).TextColor(p.DangerOnContainer).SingleLine()
				})
			})
			confirmBtn.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				a.State.MediaModals.stopTaskConfirmKey = ""
				a.State.MediaModals.stopTaskConfirmAt = time.Time{}
				if onConfirm != nil {
					onConfirm()
				}
				c.Services().Invalidate()
			})

			cancelBtn := ui.ButtonBase(c.Key(keyPrefix + "-cancel")).Height(btnH).Radius(btnR).
				Center().Shrink(0).Label(tx.ServerCancel())
			cancelBtn.Children(func() {
				vis := ui.Box(c).FillHeight().Padding(0, padX).Radius(btnR).Center().Background(p.Hover)
				if cancelBtn.Pressed() {
					vis.Background(p.Selected)
				} else if kit.TouchHover(c, cancelBtn) {
					vis.Background(p.Pressed)
				}
				kit.ApplyTouchPressScaleTarget(c, cancelBtn, vis, 0.92, disableMotion)
				vis.Children(func() {
					ui.Text(c, tx.ServerCancel()).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).SingleLine()
				})
			})
			cancelBtn.OnClick(func() {
				a.Host.TouchHapticSelection(c)
				a.State.MediaModals.stopTaskConfirmKey = ""
				a.State.MediaModals.stopTaskConfirmAt = time.Time{}
				c.Services().Invalidate()
			})
		})
		return
	}

	stopBtn := ui.ButtonBase(c.Key(keyPrefix)).Height(btnH).Margin(0, 0, 0, marginLeft).Radius(btnR).
		Center().Shrink(0).Label(tx.AgentStopTaskAction()).Tooltip(hint)
	stopBtn.Children(func() {
		vis := ui.Box(c).FillHeight().Padding(0, padX).Radius(btnR).Center().Background(p.DangerContainer)
		if stopBtn.Pressed() {
			vis.Background(p.Danger.Alpha(0.28))
		} else if kit.TouchHover(c, stopBtn) {
			vis.Background(p.Danger.Alpha(0.20))
		}
		kit.ApplyTouchPressScaleTarget(c, stopBtn, vis, 0.92, disableMotion)
		vis.Children(func() {
			ui.Text(c, tx.AgentStopTaskAction()).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(p.DangerOnContainer).SingleLine()
		})
	})
	stopBtn.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		a.State.MediaModals.stopTaskConfirmKey = confirmKey
		a.State.MediaModals.stopTaskConfirmAt = c.Now()
		c.Services().Invalidate()
	})
}

type agentAssistantItemArgs struct {
	T              *ui.Theme
	P              kit.Palette
	Tones          kit.AgentTones
	Tx             locales.Messages
	Pv             *PaneView
	BlockID        string
	Sv             *SessionView
	ProjectRoot    string
	Item           *AgentRenderItem
	turnHovered    bool
	isLatestTurn   bool
	terminalAnswer bool
	reserveFooter  bool
}

func (a *Controller) renderAgentAssistantItem(c *ui.Context, args agentAssistantItemArgs) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	pv, blockID, sv, projectRoot, item := args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.Item
	reserveFooter := args.reserveFooter
	mdOpts := a.AgentMarkdownOptions(c, t, pv, blockID, projectRoot, tx, AgentMarkdownChatStyle)
	itemKey := agentchat.ItemKey(item)
	msgCol := ui.Column(c.Key("msg-" + itemKey)).MinWidth(0).Gap(3)
	if pv != nil {
		if pv.MdLayout.itemBounds == nil {
			pv.MdLayout.itemBounds = make(map[string]ui.Rect)
		}
		pv.MdLayout.itemBounds[item.ID] = msgCol.Bounds()
	}
	msgCol.Children(func() {
		if pv != nil && pv.Citations.CitationMessageElementIDs != nil {
			pv.Citations.CitationMessageElementIDs[item.ID] = pv.Citations.CitationMessageElementIDs[item.ID][:0]
		}
		mdEl, streaming := a.renderAgentAssistantBody(c, agentCitationCardArgs{
			T: t, P: p, Tones: tones, Tx: tx, Pv: pv,
			BlockID: blockID, ProjectRoot: projectRoot, Item: item, mdOpts: mdOpts,
		})
		if pv != nil && len(pv.Citations.CitationMessageElementIDs[item.ID]) == 0 {
			a.registerAgentCitationRoot(c, p, pv, item.ID, mdEl, msgCol)
		}
		revealed := true
		if streaming {
			revealed = NoteChatStreamReveal(pv, mdEl)
		}
		if pv != nil && (!item.Completed || item.Status == "running" || !revealed) {
			pv.Creating.streamingActive = true
		}
		if item.DetailMeta.DetailTruncated {
			sessID := ""
			if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
				sessID = blk.SessionID
			}
			a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{T: t, P: p, Tones: tones, Tx: tx, SessionID: sessID, Sv: sv, Item: item, Key: "assistant-pull-" + itemKey})
		}
		sessID, engine := "", ""
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
			engine = a.effectivePaneEngine(blk, pv)
		}
		translated := itemTranslationArgs{
			T: t, P: p, Tones: tones, Tx: tx, Pv: pv, BlockID: blockID, SessionID: sessID, Engine: engine,
			Item: a.TranslationSnapshotForBlock(blockID, item), Gap: 3,
		}
		over := ui.Element{}
		if !reserveFooter {
			over = msgCol
		}
		a.renderItemTranslation(c, translated, over)
		a.renderAgentWellbeingNote(c, p, tones, tx, itemKey, item)

		// Only the terminal assistant message of a turn owns the footer. When
		// one turn includes several final answers, repeating Copy/Fork/Ended
		// under each one makes a single turn look like several turns.
		if !reserveFooter {
			return
		}
		a.renderAgentAssistantFooter(c, args, itemKey, revealed)
	})
}

type itemTranslationArgs struct {
	T         *ui.Theme
	P         kit.Palette
	Tones     kit.AgentTones
	Tx        locales.Messages
	Pv        *PaneView
	BlockID   string
	SessionID string
	Engine    string
	Item      translationui.ItemSnapshot
	// Gap is what the column puts between its parts.
	Gap float32
}

// renderItemTranslation shows what a translation adds below a text. Over is the
// text when it has no footer to hold the translation's controls.
func (a *Controller) renderItemTranslation(c *ui.Context, args itemTranslationArgs, over ui.Element) {
	var pane *translationui.PaneState
	if args.Pv != nil {
		pane = &args.Pv.TransUI
	}
	still := a.Host.AgentMotionDisabled(c)
	// Its place is there before it, and takes no gap of the column's.
	ui.Column(c.Key("translation-more")).FillWidth().MinWidth(0).Margin(-args.Gap, 0, 0, 0).Children(func() {
		a.Host.Translation().RenderAssistantOverlay(c, translationui.AssistantOverlayOpts{
			T: args.T, P: args.P, Secondary: args.Tones.Secondary, Tertiary: args.Tones.Tertiary,
			CardBg: args.Tones.CardBg, CardBorder: args.Tones.CardBorder, Tx: args.Tx,
			Pane: pane, BlockID: args.BlockID, SessionID: args.SessionID, EffEngine: args.Engine, Item: args.Item, DisableMotion: still,
		})
	})
	action := translationui.ItemActionOpts{
		T: args.T, P: args.P, Secondary: args.Tones.Secondary, Tx: args.Tx,
		SessionID: args.SessionID, Engine: args.Engine, Item: args.Item, DisableMotion: still,
	}
	if !over.Valid() || !a.Host.Translation().HasItemAction(action) {
		return
	}
	if kit.UsesTouchControls(c) {
		a.Host.Translation().RenderItemAction(c, action)
		return
	}
	if !over.Hovered() {
		return
	}
	// Over the text: a row that came with the pointer would push what follows.
	ui.Row(c.Key("translation-action-"+args.Item.Key)).Absolute().Right(0).Bottom(0).Radius(99).
		Background(args.P.SurfaceRaised).Border(0.5, args.Tones.CardBorder).
		Children(func() { a.Host.Translation().RenderItemAction(c, action) })
}

func (a *Controller) renderAgentAssistantFooter(c *ui.Context, args agentAssistantItemArgs, itemKey string, revealed bool) {
	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	pv, blockID, sv, projectRoot, item := args.Pv, args.BlockID, args.Sv, args.ProjectRoot, args.Item
	turnHovered, isLatestTurn, terminalAnswer := args.turnHovered, args.isLatestTurn, args.terminalAnswer
	citCount := agentMemoryCitationCount(item.Citations)
	// Always reserve the 22pt footer slot so stream completion never shifts
	// content height by +25pt; keep buttons unmounted until revealed so
	// streaming messages expose no Copy/Fork controls prematurely.
	disableMotion := a.Host.AgentMotionDisabled(c)
	footReady := terminalAnswer && item.Completed && revealed
	if !footReady && a.Host.Viewport().DockedComposer && a.Host.Viewport().IsCompactOrShort() {
		// On compact/short mobile viewports, skip the invisible 44pt touch footer
		// placeholder while streaming so live output stays visible right above the
		// composer (especially with the keyboard open or in landscape).
		return
	}
	touchControls := kit.UsesTouchControls(c)
	btnW, btnH := TurnFooterActionSize(c)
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
	if touchControls || turnHovered || copied || item.Status == "interrupted" || citCount > 0 || footRow.Hovered() ||
		a.Host.Translation().Translating(a.TranslationSnapshotForBlock(blockID, item)) {
		footTarget = 1
	} else if isLatestTurn {
		footTarget = 0.78
	}
	if vis := turnActionVisibility(footRow, "foot-vis", footTarget, disableMotion); vis < 0.999 {
		footRow.Opacity(vis)
	}
	sessID := ""
	engine := ""
	botChat := false
	if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
		engine = a.effectivePaneEngine(blk, pv)
		botChat = a.isBotChatBlock(blk)
	}
	translation := translationui.ItemActionOpts{
		T: t, P: p, Secondary: tones.Secondary, Tx: tx, SessionID: sessID, Engine: engine,
		Item: a.TranslationSnapshotForBlock(blockID, item), DisableMotion: disableMotion,
	}
	footRow.Children(func() {
		ui.Row(c).Gap(actionGap).AlignItems(ui.Center).Shrink(0).Margin(0, -turnActionInset(c), 0, -turnActionInset(c)).Children(func() {
			renderTurnCopyButton(c, agentTurnCopyOpts{
				Tones: tones, P: p,
				btnKey: "msg-copy-" + itemKey, swapKey: "copy-swap-" + itemKey,
				copyLabel: tx.AgentCopyMessage(), copiedLabel: tx.AgentCopiedMessage(), textToCopy: item.Text,
				copied: copied, DisableMotion: disableMotion, Sv: sv, ItemID: itemKey,
			})

			// A bot's chat is one conversation, so it offers no fork.
			if sessID != "" && !botChat && AgentTurnCanFork(sv, item) {
				forkKey := AgentPendingOpKey(AgentPendingFork, sessID)
				forkActive := a.AgentPendingOpActive(c, forkKey)
				forkTarget := a.AgentPendingOpDetail(forkKey)
				forkPending := forkActive && (forkTarget == item.TurnID || (forkTarget == "" && isLatestTurn))
				forkLabel := tx.AgentTurnForkAction()
				if forkPending {
					forkLabel = tx.AgentForkingAction()
				}
				forkBtn := ui.ButtonBase(c.Key("msg-fork-"+itemKey)).Size(btnW, btnH).Radius(min(btnW, btnH) / 2).Center().
					Label(forkLabel).Tooltip(forkLabel).Disabled(forkPending)
				StyleTurnGhostAction(c, forkBtn, p, false, disableMotion)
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
						a.Host.TouchHapticMedium(c)
						a.AgentForkSession(sessID, turnID)
					})
				}
			}
			// Have another agent check: the last reply of a resting session.
			if sessID != "" && !botChat && isLatestTurn && AgentTurnCanFork(sv, item) {
				a.renderCheckReplyButton(c, checkReplyButton{t: t, p: p, tones: tones, tx: tx, itemKey: itemKey, sessionID: sessID, w: btnW, h: btnH, disableMotion: disableMotion})
			}
			a.Host.Translation().RenderItemAction(c, translation)
		})

		if endMs := AgentTurnEndMsFor(sv, item); endMs > 0 {
			endTime := time.UnixMilli(endMs).Local()
			full := endTime.Format("2006-01-02 15:04:05")
			// A bot's chat stamps its messages like a messenger: the time alone.
			label, tip := tx.AgentTurnEndedAt(FormatAgentSentTime(endMs, c.Now())), tx.AgentTurnEndedAt(full)
			if botChat {
				label, tip = FormatAgentSentTime(endMs, c.Now()), full
			}
			ui.Text(c, label).FontSize(kit.FontCaption).
				FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().
				Tooltip(tip)
		}

		if citCount > 0 {
			a.renderAgentMemoryCitations(c, agentMemoryCiteArgs{
				T: t, P: p, Tones: tones, Tx: tx,
				BlockID: blockID, ProjectRoot: projectRoot, itemKey: itemKey,
				count: citCount, cit: item.Citations,
			})
		}

		if item.Status == "interrupted" {
			intPill := ui.Box(c).Height(20).Padding(0, 8).Center()
			kit.ApplyPillSurface(intPill, c, p, 10, false, a.Host.Material() == 0)
			intPill.Children(func() {
				ui.Text(c, tx.AgentTurnInterrupted()).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine()
			})
		}
	})
}

// A running session can fork any completed turn. Only the turn that is
// currently producing output is excluded, because lastTurnId must reference a
// persisted, finished turn.
func AgentTurnCanFork(sv *SessionView, item *AgentRenderItem) bool {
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

func (a *Controller) RenderAgentComposer(c *ui.Context, args AgentComposerPaneArgs) {
	t, p, tones, tx, blk, pv, sess, paneW :=
		args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv, args.Sess, args.PaneW
	if sess.IsProviderNativeSubagent() {
		a.Host.Companion().RenderProviderSubagentBar(c, p, kit.AgentTones(tones), tx, blk.ID, sess, paneW)
		return
	}
	running := sess.HasActiveWork()
	effEngine := a.effectivePaneEngine(blk, pv)
	execSID := a.paneExecutionServerID(blk, pv)
	effModel := pv.PickerUI.ModelOverride
	if effModel == "" && effEngine == sess.EffectiveUserSelectionEngine() {
		effModel = sess.EffectiveUserSelection().Model
	}
	effEffort := pv.PickerUI.EffortOverride
	if effEffort == "" && effEngine == sess.EffectiveUserSelectionEngine() {
		effEffort = sess.EffectiveUserSelection().Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.Host.DefaultEffortForEngineModel(execSID, effEngine, effModel)
	}
	effSandbox := pv.PickerUI.SandboxOverride
	if effSandbox == "" {
		if sess.RuntimeMode != "" {
			effSandbox = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		} else {
			effSandbox = agentproto.RuntimeModeFullAccess
		}
	}
	proj, hasProj := a.AgentFindProject(sess.ProjectID)
	if !hasProj {
		proj, hasProj = a.AgentPaneProject(blk)
	}

	colMaxW := a.chatColumnMaxWidth(sess, paneW)
	sidePad := float32(16)
	padTop := float32(8)
	padBot := float32(12)
	if a.Host.Viewport().DockedComposer {
		padTop = 6
		padBot = 12
		if a.Host.Viewport().IsCompact() {
			sidePad = 12
		}
		if a.Host.Viewport().KeyboardOpen {
			padTop = 4
			padBot = 4
			if a.Host.Viewport().IsShort() {
				padTop = 2
				padBot = 2
			}
			if a.Host.Viewport().IsCompact() {
				sidePad = 10
			}
		}
	}
	lane := a.Host.ResolveTDChatLane(c, blk, paneW, sidePad, colMaxW)
	sideChatRow := sess.IsSideChat() && a.Host.IsDesktopPlatform() && !a.Host.Viewport().DockedComposer
	// The composer takes its own space below the transcript. Floating it over the
	// messages let text show through, because Glass pane surfaces are translucent.
	wrap := ui.Row(c.Key("composer-wrap-"+blk.ID)).Justify(ui.Center).Padding(padTop, sidePad+lane.InsetEnd, padBot, sidePad+lane.InsetStart).FillWidth().MinWidth(0).Shrink(0).PassThrough()
	if !a.Host.Viewport().DockedComposer {
		wrap.ZIndex(20)
	} else if !a.Host.Viewport().IsCompactOrShort() && !sess.IsBotChat() {
		wrap.DrawOver(func(pt *ui.Painter, r ui.Rect) {
			pt.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 0.5}, tones.CardBorder.Alpha(0.55), 0)
		})
	}
	wrap.Draw(func(_ *ui.Painter, r ui.Rect) {
		if math.Abs(float64(pv.ComposerH-r.H)) > 0.5 {
			pv.ComposerH = r.H
			c.Invalidate()
		}
	})
	wrap.Children(func() {
		ui.Column(c).Grow(1).MaxWidth(colMaxW).MinWidth(0).Gap(8).Children(func() {
			var sv *SessionView
			if sess.ID != "" {
				sv = a.State.EnsureSessionView(sess.ID)
			}
			if !sess.IsBotChat() { // a bot asks in the chat
				a.Host.Approvals().RenderDockedUserInput(c, a.approvalDeckArgs(AgentComposerDeckArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Sv: sv}))
			}
			// Setup banners block the next send, so they sit just above the input
			// where the user reads and acts, instead of at the top of a long
			// transcript that scrolls out of view while the session is active.
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, execSID)
			if blk != nil && pv != nil {
				a.Host.Translation().RenderComposerErrorBar(c, translationui.ComposerErrorBarOpts{
					Palette: p, Secondary: tones.Secondary, CardBorder: tones.CardBorder, Tx: tx,
					BlockID: blk.ID, SessionID: blk.SessionID, Draft: pv.Draft, Pane: &pv.TransUI,
				})
			}
			if !a.renderSendFailure(c, p, tx, blk, pv, sv) {
				a.renderFilesOffNotice(c, p, tx, blk, sess, sv)
			}
			a.renderOpenFilesNotice(c, p, tx, blk, sess)
			// Only a sent chat's messages wait in the outbox for its device.
			offline := sess.ID != "" && a.Host.RenderChatHostOfflineStrip(c, ChatHostOfflineStripOpts{
				Palette: p, Tx: tx, CardBorder: tones.CardBorder, TextSecondary: tones.Secondary,
				BlockID: blk.ID, ServerID: chatOwnerServerID(blk, sess), FilesServerID: kit.SessionFilesServerID(sess), FilesWait: sess.FolderWait != nil, ColMaxW: colMaxW,
			})
			a.renderAgentConnectionNotice(c, p, tx, a.paneChatServerID(blk), sv, offline)
			if sess.ID != "" {
				bCtx := agentComposerBannerCtx{T: t, P: p, Tones: tones, Tx: tx, BlockID: blk.ID, Sess: sess, AvailW: lane.Width, Pv: pv, Sv: sv}
				if sess.BackgroundTaskCount > 0 && (sv == nil || sv.ActiveTurnID == "") {
					a.renderAgentBackgroundTasksBanner(c, bCtx)
				} else if kit.SessionHasActiveTurnStall(sess) {
					a.renderAgentTurnStallBanner(c, bCtx)
				} else if rb := sess.Rollback; rb != nil && !rb.Unfinished {
					a.renderAgentRolledBackBanner(c, bCtx)
				}
			}
			a.Host.Companion().RenderMergeBackNotice(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
			if sess.ID != "" {
				a.renderAgentSessionGoalLine(c, AgentComposerDeckArgs{
					T: t, P: p, Tones: tones, Tx: tx, BlockID: blk.ID, Pv: pv, Sv: sv, Sess: sess,
					ProjectRoot: proj.RootPath,
				})
				a.Host.RenderFlowLine(c, t, p, blk, sess, lane.Width)
			}
			a.RenderAgentUnifiedComposer(c, AgentUnifiedComposerArgs{
				T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj, HasProj: hasProj,
				EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox,
				Running: running, IsDraft: false, columnWidth: lane.Width, sideChatRow: sideChatRow,
				OnSubmit: func(text string) {
					a.AgentSubmitOrSteer(blk.ID, AgentPrepareSubmitText(pv, text))
				},
			})
		})
	})
}

type agentComposerBannerCtx struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	Tx      locales.Messages
	BlockID string
	Sess    agentproto.Session
	AvailW  float32
	Pv      *PaneView
	Sv      *SessionView
}

type agentBannerAction struct {
	Key     string
	Label   string
	Primary bool
	OnClick func()
	// Menu, when set, draws the choices behind an arrow at the button's end.
	Menu      func(c *ui.Context, anchor ui.Element, m *keepWaitingMenu)
	MenuLabel string
}

type agentStatusBannerArgs struct {
	T           *ui.Theme
	P           kit.Palette
	Tones       kit.AgentTones
	Tx          locales.Messages
	Key         string
	Text        string
	Warning     bool
	AvailW      float32
	Actions     []agentBannerAction
	OnTextClick func()
	JumpLabel   string
	Icon        *kit.IconRef // instead of the spinner, when nothing is running
	Long        bool         // a text that needs its own row on a phone
}

// renderAgentBackgroundTasksBanner keeps finite background commands running
// after a turn settled visible above the composer with a one-click stop action.
func (a *Controller) renderAgentBackgroundTasksBanner(c *ui.Context, b agentComposerBannerCtx) {
	stalled := b.Sess.BackgroundTaskStalledSinceMs > 0
	bannerText := b.Tx.AgentBackgroundTasksRunning(b.Sess.BackgroundTaskCount)
	var actions []agentBannerAction
	if stalled {
		silentFor := max(time.Minute, c.Now().Sub(time.UnixMilli(b.Sess.BackgroundTaskStalledSinceMs)))
		bannerText = b.Tx.AgentBackgroundTasksNoOutput(b.Sess.BackgroundTaskCount, kit.FormatSidebarDuration(b.Tx, silentFor))
		actions = append(actions, a.keepWaitingAction(b, "bg-tasks-continue-"))
	}
	actions = append(actions, agentBannerAction{
		Key: "bg-tasks-stop-" + b.BlockID, Label: b.Tx.AgentStop(),
		OnClick: func() { a.AgentInterruptTurn(b.Sess.ID) },
	})
	occ := struct {
		count        int
		stalledSince int64
	}{b.Sess.BackgroundTaskCount, b.Sess.BackgroundTaskStalledSinceMs}
	var onTextClick func()
	jumpLabel := ""
	if target := agentchat.BackgroundTaskRevealItem(b.Sv.core(), b.Sess.BackgroundTaskItemID); target != nil {
		onTextClick = func() { a.agentRevealTimelineItem(c, b.Pv, b.Sv, target) }
		jumpLabel = b.Tx.AgentJumpToBackgroundTask()
	}
	renderAgentSessionStatusBanner(a, c, agentStatusBannerArgs{
		T: b.T, P: b.P, Tones: b.Tones, Tx: b.Tx,
		Key:         "bg-tasks-banner-" + b.BlockID + "-" + b.Sess.ID,
		Text:        bannerText,
		Warning:     stalled,
		AvailW:      b.AvailW,
		Actions:     actions,
		OnTextClick: onTextClick,
		JumpLabel:   jumpLabel,
	}, occ, func() {
		if stalled && !c.WindowHidden() {
			c.After(time.Minute)
		}
	})
}

func (a *Controller) renderAgentTurnStallBanner(c *ui.Context, b agentComposerBannerCtx) {
	occ := struct {
		since  int64
		warned int64
	}{b.Sess.TurnStall.SinceMs, b.Sess.TurnStall.WarnedAtMs}
	renderAgentSessionStatusBanner(a, c, agentStatusBannerArgs{
		T: b.T, P: b.P, Tones: b.Tones, Tx: b.Tx,
		Key:     "turn-stall-banner-" + b.BlockID + "-" + b.Sess.ID,
		Text:    FormatAgentTurnStallText(b.Tx, c.Now(), b.Sess.TurnStall),
		Warning: true,
		AvailW:  b.AvailW,
		Actions: []agentBannerAction{
			a.keepWaitingAction(b, "turn-stall-continue-"),
			{
				Key: "turn-stall-stop-" + b.BlockID, Label: b.Tx.AgentStop(),
				OnClick: func() { a.AgentInterruptTurn(b.Sess.ID) },
			},
		},
	}, occ, func() {
		if !c.WindowHidden() {
			c.After(time.Minute)
		}
	})
}

func renderAgentSessionStatusBanner[T comparable](
	a *Controller, c *ui.Context, args agentStatusBannerArgs, occurrence T, onActive func(),
) {
	hasTwoActions := len(args.Actions) > 1
	stacked := (hasTwoActions || args.Long) && (a.Host.Viewport().IsCompactOrShort() || kit.NoticeCompactStack(c, args.AvailW))

	var container ui.Element
	if stacked {
		container = ui.Column(c.Key(args.Key))
	} else {
		container = ui.Row(c.Key(args.Key))
	}
	dismiss := kit.NoticeDismissAction(container, occurrence)
	if dismiss == nil {
		return
	}
	if onActive != nil {
		onActive()
	}

	t, p, tones, tx := args.T, args.P, args.Tones, args.Tx
	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	touch := kit.UsesTouchControls(c)

	noticeTone := kit.NoticeToneNeutral
	if args.Warning {
		noticeTone = kit.NoticeToneWarning
	}
	rowH := kit.NoticeRowHeight(c)
	radius := rowH / 2
	if stacked {
		radius = 16
	}
	style := kit.ApplyNoticeSurface(container, c, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: tones.CardBorder,
		BaseBg:     surf.PopoverBg,
		Tone:       noticeTone,
		Radius:     radius,
	})

	renderIndicator := func() {
		if args.Warning {
			kit.RenderPixelStateDot(c, 6, p.Warning, p.Warning.Mix(ui.Hex("#ffffff"), 0.30), false, disableMotion)
			return
		}
		if args.Icon != nil {
			args.Icon.StandardView(c, tones.Secondary).Shrink(0)
			return
		}
		kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
	}
	renderAction := func(act agentBannerAction) {
		variant := kit.NoticeActionNeutral
		if act.Primary {
			variant = kit.NoticeActionWarningTint
		}
		opts := kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    tones.CardBorder,
			Key:           act.Key,
			Label:         act.Label,
			Variant:       variant,
			DisableMotion: disableMotion,
			OnClick:       act.OnClick,
		}
		if act.Menu == nil {
			kit.NoticeActionButton(c, opts)
			return
		}
		m := ui.Local(container, act.Key+"-menu", func() keepWaitingMenu { return keepWaitingMenu{} })
		act.Menu(c, kit.NoticeSplitButton(c, opts, act.MenuLabel, &m.open), m)
	}
	pillH := rowH - 8
	if stacked {
		pillH = 22
		if touch {
			pillH = 28
		}
	}

	if !stacked {
		padEnd := float32(5)
		if touch {
			padEnd = 4
		}
		container.FillWidth().MinWidth(0).MinHeight(rowH).Padding(4, padEnd, 4, 12).Gap(7).AlignItems(ui.Center)
		container.Children(func() {
			renderIndicator()
			a.renderAgentBannerMessage(c, args, style, pillH, !hasTwoActions)
			for _, act := range args.Actions {
				renderAction(act)
			}
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		return
	}

	container.FillWidth().MinWidth(0).Padding(5, 6, 6, 12).Gap(5)
	container.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			renderIndicator()
			a.renderAgentBannerMessage(c, args, style, pillH, false)
			kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
		})
		ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
			for _, act := range args.Actions {
				renderAction(act)
			}
		})
	})
}

// renderAgentBannerMessage draws a banner message across its text channel. A
// message that jumps somewhere is a transparent button filling the channel; its
// hover pill and the trailing chevron hug the text, so only the chevron makes
// the message wider.
func (a *Controller) renderAgentBannerMessage(c *ui.Context, args agentStatusBannerArgs, style kit.NoticeSurfaceStyle, pillH float32, singleLine bool) {
	text := func() ui.Element {
		el := ui.Text(c, args.Text).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(style.Text).MinWidth(0)
		if singleLine {
			el.SingleLine().Ellipsis("…").Tooltip(args.Text)
		}
		return el
	}
	if args.OnTextClick == nil {
		text().Grow(1)
		return
	}
	p, tones := args.P, args.Tones
	disableMotion := a.Host.AgentMotionDisabled(c)
	btn := ui.ButtonBase(c.Key(args.Key + "-jump")).Grow(1).MinWidth(0).MinHeight(pillH).
		Justify(ui.Start).AlignItems(ui.Center).KeepFocus().Label(args.Text).Tooltip(args.JumpLabel)
	btn.Children(func() {
		pill := ui.Row(c.Key(args.Key+"-jump-pill")).MaxWidthPercent(100).MinWidth(0).MinHeight(pillH).
			Padding(0, 6).Margin(0, 0, 0, -6).Radius(7).Gap(4).AlignItems(ui.Center)
		if btn.Pressed() {
			pill.Background(p.Pressed)
		} else if btn.Hovered() {
			pill.Background(p.Hover)
		}
		kit.ApplyTouchPressScaleTarget(c, btn, pill, 0.97, disableMotion)
		pill.Children(func() {
			text().Shrink(1)
			kit.RenderAgentTraceChevron(c, 0, tones.Secondary)
		})
	})
	btn.OnClick(args.OnTextClick)
}

func FormatAgentTurnStallText(tx locales.Messages, now time.Time, st *agentproto.SessionStallState) string {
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
