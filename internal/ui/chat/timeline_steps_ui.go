package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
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
	sid := a.Host.BlockWorkspaceServerID(blk)
	if sid == gateway.LocalServerID && sess.ProjectID != "" {
		sid, _ = kit.SplitServerEntityID(sess.ProjectID)
	}
	return a.Host.ProviderCapabilitiesForServer(sid, sess.EffectiveEngine()).SupportsStopTask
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

// renderAgentStopTaskButton renders the inline Stop pill with a two-step
// confirmation step before invoking onConfirm.
func (a *Controller) RenderAgentStopTaskButton(c *ui.Context, opts AgentStopTaskButtonOpts) {
	p, tones, tx, keyPrefix, confirmKey, hint, padX, marginLeft, disableMotion, onConfirm :=
		opts.P, opts.Tones, opts.Tx, opts.KeyPrefix, opts.ConfirmKey, opts.Hint, opts.PadX, opts.marginLeft, opts.DisableMotion, opts.OnConfirm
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
					ui.Text(c, tx.AgentStopTaskConfirmAction()).FontSize(fontSize).FontWeight(600).TextColor(p.DangerOnContainer).SingleLine()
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
					ui.Text(c, tx.ServerCancel()).FontSize(fontSize).FontWeight(500).TextColor(tones.Secondary).SingleLine()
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
			ui.Text(c, tx.AgentStopTaskAction()).FontSize(fontSize).FontWeight(500).TextColor(p.DangerOnContainer).SingleLine()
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
			if pv.Citations.CitationMessageIDs == nil {
				pv.Citations.CitationMessageIDs = make(map[uint64]string)
			}
			pv.Citations.CitationMessageIDs[mdEl.ID()] = item.ID
			if pv.Citations.CitationMessageElementIDs == nil {
				pv.Citations.CitationMessageElementIDs = make(map[string][]uint64)
			}
			pv.Citations.CitationMessageElementIDs[item.ID] = append(pv.Citations.CitationMessageElementIDs[item.ID][:0], mdEl.ID())
			a.RenderAgentCitationHighlight(c, p, pv, item.ID, mdEl.ID(), msgCol)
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
		var paneTr *translationui.PaneState
		if pv != nil {
			paneTr = &pv.TransUI
		}
		sessIDForTr, engForTr := "", ""
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
			sessIDForTr = blk.SessionID
			engForTr = a.effectivePaneEngine(blk, pv)
		}
		a.Host.Translation().RenderAssistantOverlay(c, translationui.AssistantOverlayOpts{
			T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
			CardBg: tones.CardBg, CardBorder: tones.CardBorder, Tx: tx,
			Pane: paneTr, SessionID: sessIDForTr, EffEngine: engForTr,
			Item: a.TranslationSnapshotForBlock(blockID, item), DisableMotion: a.Host.AgentMotionDisabled(c),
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
				Tones: tones, P: p,
				btnKey: "msg-copy-" + itemKey, swapKey: "copy-swap-" + itemKey,
				copyLabel: tx.AgentCopyMessage(), copiedLabel: tx.AgentCopiedMessage(), textToCopy: item.Text,
				copied: copied, DisableMotion: disableMotion, Sv: sv, ItemID: itemKey,
			})

			sessID := ""
			engine := ""
			if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
				sessID = blk.SessionID
				engine = a.effectivePaneEngine(blk, pv)
			}
			if sessID != "" && AgentTurnCanFork(sv, item) {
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
			a.Host.Translation().RenderHoverActionButton(c, translationui.HoverBtnOpts{
				P: p, Secondary: tones.Secondary, Tx: tx, SessionID: sessID, Engine: engine,
				Item: a.TranslationSnapshotForBlock(blockID, item), DisableMotion: disableMotion,
			})
		})

		if endMs := AgentTurnEndMsFor(sv, item); endMs > 0 {
			endTime := time.UnixMilli(endMs).Local()
			full := endTime.Format("2006-01-02 15:04:05")
			ui.Text(c, tx.AgentTurnEndedAt(FormatAgentSentTime(endMs, c.Now()))).FontSize(11).
				FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().
				Tooltip(tx.AgentTurnEndedAt(full))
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
				ui.Text(c, tx.AgentTurnInterrupted()).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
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
	sessSID, _ := kit.SplitServerEntityID(sess.ID)
	if sessSID == gateway.LocalServerID {
		sessSID = a.Host.BlockWorkspaceServerID(blk)
	}
	effModel := pv.PickerUI.ModelOverride
	if effModel == "" && effEngine == sess.EffectiveEngine() {
		effModel = sess.UserSelection.Model
	}
	effEffort := pv.PickerUI.EffortOverride
	if effEffort == "" && effEngine == sess.EffectiveEngine() {
		effEffort = sess.UserSelection.Effort
	}
	shownEffort := effEffort
	if shownEffort == "" {
		shownEffort = a.Host.DefaultEffortForEngineModel(sessSID, effEngine, effModel)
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

	colMaxW := a.Host.AgentChatColumnMaxWidth(paneW)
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
	} else if !a.Host.Viewport().IsCompactOrShort() {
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
			a.Host.Approvals().RenderDockedUserInput(c, a.approvalDeckArgs(AgentComposerDeckArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Sv: sv}))
			// Setup banners block the next send, so they sit just above the input
			// where the user reads and acts, instead of at the top of a long
			// transcript that scrolls out of view while the session is active.
			a.renderRuntimeSetupBanners(c, p, tones, tx, blk, effEngine, sessSID)
			if blk != nil && pv != nil {
				a.Host.Translation().RenderComposerErrorBar(c, translationui.ComposerErrorBarOpts{
					Palette: p, Secondary: tones.Secondary, CardBorder: tones.CardBorder, Tx: tx,
					BlockID: blk.ID, SessionID: blk.SessionID, Draft: pv.Draft, Pane: &pv.TransUI,
				})
			}
			a.renderAgentConnectionNotice(c, p, tx, sessSID)
			if sess.ID != "" {
				bCtx := agentComposerBannerCtx{T: t, P: p, Tones: tones, Tx: tx, BlockID: blk.ID, Sess: sess, AvailW: lane.Width, Pv: pv, Sv: sv}
				if sess.BackgroundTaskCount > 0 && (sv == nil || sv.ActiveTurnID == "") {
					a.renderAgentBackgroundTasksBanner(c, bCtx)
				} else if kit.SessionHasActiveTurnStall(sess) {
					a.renderAgentTurnStallBanner(c, bCtx)
				}
			}
			a.Host.Companion().RenderMergeBackNotice(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
			if sess.ID != "" {
				a.renderAgentSessionGoalLine(c, AgentComposerDeckArgs{
					T: t, P: p, Tones: tones, Tx: tx, BlockID: blk.ID, Sv: sv, Sess: sess,
				})
			}
			a.RenderAgentUnifiedComposer(c, AgentUnifiedComposerArgs{
				T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj, HasProj: hasProj,
				EffModel: effModel, ShownEffort: shownEffort, effSandbox: effSandbox,
				Running: running, IsDraft: false, columnWidth: lane.Width, sideChatRow: sideChatRow,
				OnSubmit: func(text string) {
					a.AgentSubmitOrSteer(blk.ID, AgentPrepareSubmitText(pv, text))
				},
				onInterrupt: func() {
					a.AgentInterruptTurn(sess.ID)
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
		actions = append(actions, agentBannerAction{
			Key: "bg-tasks-continue-" + b.BlockID, Label: b.Tx.AgentTurnStallContinueButton(), Primary: true,
			OnClick: func() { a.agentExtendTurnStall(b.Sess.ID) },
		})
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
			{
				Key: "turn-stall-continue-" + b.BlockID, Label: b.Tx.AgentTurnStallContinueButton(), Primary: true,
				OnClick: func() { a.agentExtendTurnStall(b.Sess.ID) },
			},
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
	stacked := hasTwoActions && (a.Host.Viewport().IsCompactOrShort() || kit.NoticeCompactStack(c, args.AvailW))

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
		kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
	}
	renderAction := func(act agentBannerAction) {
		variant := kit.NoticeActionNeutral
		if act.Primary {
			variant = kit.NoticeActionWarningTint
		}
		kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    tones.CardBorder,
			Key:           act.Key,
			Label:         act.Label,
			Variant:       variant,
			DisableMotion: disableMotion,
			OnClick:       act.OnClick,
		})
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
		el := ui.Text(c, args.Text).FontSize(12).FontWeight(500).FontFeatures("tnum").TextColor(style.Text).MinWidth(0)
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

type agentComposerCitation struct {
	Start, End  int
	Label       string
	Text        string
	chromeWidth float32
}

// Snap an interior endpoint outward so mouse selections and word navigation
// never leave an editable caret within the serialized citation.
func (chip agentComposerCitation) selection(anchor, caret int) (int, int) {
	if anchor == caret && chip.Start < caret && caret < chip.End {
		return chip.End, chip.End
	}
	from, to := min(anchor, caret), max(anchor, caret)
	if chip.Start < from && from < chip.End {
		from = chip.Start
	}
	if chip.Start < to && to < chip.End {
		to = chip.End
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
		for _, match := range CollectAgentPromptReferences(text) {
			start, end := AssistantCitationByteRangeToRune(text, match.Start, match.End)
			chips = append(chips, agentComposerCitation{Start: start, End: end})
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
			after := caret == chip.End || word && caret > chip.End && composerCitationWordGap(runes[chip.End:caret])
			before := caret == chip.Start || word && caret < chip.Start && composerCitationWordGap(runes[caret:chip.Start])
			switch k.Key {
			case ui.KeyLeft, ui.KeyRight:
				if anchor != caret && !extend {
					break
				}
				next := caret
				if k.Key == ui.KeyLeft && after {
					next = chip.Start
				}
				if k.Key == ui.KeyRight && before {
					next = chip.End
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
					k.SetSelection(min(chip.Start, caret), max(chip.End, caret))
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

func (a *Controller) renderAgentComposerCitations(
	c *ui.Context, body, in ui.Element, args AgentComposerDeckArgs,
) []agentComposerCitation {
	t, p, tx, blk, pv := args.T, args.P, args.Tx, args.Blk, args.Pv
	matches := CollectAgentPromptReferences(pv.Draft)
	if len(matches) == 0 {
		pv.Citations.ComposerCitationRects = pv.Citations.ComposerCitationRects[:0]
		return nil
	}

	const gap float32 = 3
	fontSize := a.Host.ContentFontSize()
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
		start, end := AssistantCitationByteRangeToRune(pv.Draft, match.Start, match.End)
		label := a.agentPromptReferenceLabel(tx, match)
		text := label
		chromeWidth := iconSize + gap
		if match.Session != nil {
			text = "· " + match.Session.displayTitle(tx)
		} else if !match.Citation.IsFile() {
			chromeWidth = 2*iconSize + 3*gap
		}
		labelWidth, _ := c.MeasureText(0, ui.Span{Text: text, Size: fontSize, Weight: 500})
		width := min(maxWidth, chromeWidth+float32(math.Ceil(float64(labelWidth))))
		chip := agentComposerCitation{Start: start, End: end, Label: label, Text: text, chromeWidth: chromeWidth}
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
		if i >= len(pv.Citations.ComposerCitationRects) {
			break
		}
		rect := pv.Citations.ComposerCitationRects[i]
		chip := chips[i]
		if rect.W < chip.chromeWidth || rect.H <= 0 {
			continue
		}
		label := chip.Label
		key := blk.ID + "-" + strconv.Itoa(i)
		ui.Row(c.Key("composer-inline-citation-"+key)).
			Absolute().Left(inputBounds.X-bounds.X+rect.X).Top(inputBounds.Y-bounds.Y+rect.Y).Size(rect.W, rect.H).
			AlignItems(ui.Center).Gap(gap).ZIndex(1).Children(func() {
			link := ui.ButtonBase(c.Key("composer-citation-open-" + key)).
				FillHeight().MinWidth(0).Grow(1).Gap(gap).AlignItems(ui.Center).Radius(3).
				Cursor(ui.CursorPointer).Role(ui.RoleLink).Label(label)
			link.Children(func() {
				switch {
				case match.Session != nil:
					kit.EngineBrandIcon(match.Session.AgentType).DrawView(c, iconSize, ink, 0, false).Shrink(0)
				case match.Citation.IsFile():
					fileCitationIcon(match.Citation).View(c, iconSize, ink).Shrink(0)
				default:
					ui.Image(c, kit.CitationQuoteSVG).Size(iconSize, iconSize).Shrink(0).TextColor(ink)
				}
				text := ui.Text(c, chip.Text).FontSize(fontSize).FontWeight(500).TextColor(ink).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
				if link.Hovered() || link.FocusVisible() {
					text.Underline().UnderlineOffset(2)
				}
			})
			if match.Session != nil {
				a.configureAgentSessionReferenceLink(link, match.Session, label)
				return
			}
			if match.Citation.IsFile() {
				link.Tooltip(fileCitationTooltip(match.Citation)).OnClick(func() { a.openFileCitation(blk.ID, match.Citation) })
				return
			}
			link.Tooltip(label).OnClick(func() { a.agentRevealCitation(c, blk, pv, match.Citation, nil) })

			editLabel := tx.AgentCitationAddComment()
			if citation.Comment(match.Citation) != "" {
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
				pv.openAgentCitationComment(match.Citation, chip.Start, anchor)
				c.Invalidate()
			})
		})
	}

	in.Draw(func(_ *ui.Painter, inputBox ui.Rect) {
		changed := len(pv.Citations.ComposerCitationRects) != len(chips)
		pv.Citations.ComposerCitationRects = slices.Grow(pv.Citations.ComposerCitationRects[:0], len(chips))[:len(chips)]
		for i, chip := range chips {
			var bounds ui.Rect
			for _, rect := range in.TextRangeRects(chip.Start, chip.Start+1) {
				if rect.W > 1 {
					// Inactive panes can paint into a layer with a different origin.
					rect.X -= inputBox.X
					rect.Y -= inputBox.Y
					bounds = rect
					break
				}
			}
			if pv.Citations.ComposerCitationRects[i] != bounds {
				pv.Citations.ComposerCitationRects[i] = bounds
				changed = true
			}
		}
		if changed {
			c.Invalidate()
		}
	})
	return chips
}
