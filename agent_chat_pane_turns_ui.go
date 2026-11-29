package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	outboxui "kong/internal/ui/chat/outbox"
	translationui "kong/internal/ui/chat/translation"
	worktreeui "kong/internal/ui/chat/worktree"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func noteChatStreamReveal(pv *agentPaneView, el ui.Element) bool {
	revealed := markdown.Revealed(el)
	if !revealed && pv != nil {
		pv.scrollAnchor.streamRevealFrames = 2
	}
	return revealed
}

type chatPaneRenderFlags struct {
	hasMobileOutbox       bool
	sessionChanged        bool
	holdingDisclosure     bool
	pendingArtideckReveal bool
	followBottom          bool
}

type chatPaneRenderCtx struct {
	t            *ui.Theme
	p            kit.Palette
	m            kit.UIMetrics
	tx           locales.Messages
	tones        agentTones
	blk          *UIBlock
	pv           *agentPaneView
	sv           *agentSessionView
	sess         agentproto.Session
	proj         agentproto.Project
	lane         chatCanvasLane
	paneW        float32
	colMaxW      float32
	sidePad      float32
	prevMaxY     float32
	effComposerH float32
	bottomPad    float32
	flags        chatPaneRenderFlags
}

type chatTurnSegState struct {
	effectiveActiveTurnID    string
	terminalAnswerKey        string
	rawTerminalAnswerKey     string
	turnHovered              bool
	isLatestTurn             bool
	segIdx                   *int
	seenTraceKeys            map[string]int
	seenAnswered             map[string]bool
	lastAssistantInterrupted *bool
}

func (a *app) resolveChatPaneSessionOrEmpty(c *ui.Context, rc *chatPaneRenderCtx) (agentproto.Session, *agentSessionView, bool) {
	t, p, tones, m, tx := rc.t, rc.p, rc.tones, rc.m, rc.tx
	blk, pv, paneW := rc.blk, rc.pv, rc.paneW
	sess, ok := a.agentFindSession(blk.SessionID)
	var sv *agentSessionView
	if (blk.SessionID == "" || !ok) && kit.IsDraftSideChatBlock(blk) {
		if draftSess, hasDraft := a.companion().DraftSideChatPreviewSession(blk.ID); hasDraft {
			sess = draftSess
			if pv.creating.creatingSession && pv.creating.creatingSessionView != nil {
				sess.Status = "running"
				sv = pv.creating.creatingSessionView
			} else {
				sv = &agentSessionView{
					SessionCore: agentchat.SessionCore{
						Hydration: agentSessionHydrateState{
							Hydrated: true,
						},
					},
				}
			}
			ok = true
		}
	} else if (blk.SessionID == "" || !ok) && pv.creating.creatingSession && pv.creating.creatingSessionView != nil {
		if proj, hasProj := a.agentFindProject(pv.creating.creatingProjectID); hasProj {
			sess = agentproto.Session{
				ProjectID: proj.ID,
				UserSelection: agentproto.ExecutionProfile{
					ID:     agentproto.ProfileSlotInherit,
					Model:  pv.creating.creatingModel,
					Effort: pv.creating.creatingEffort,
				},
				RuntimeMode: pv.creating.creatingSandbox,
				Status:      "running",
			}
			sv = pv.creating.creatingSessionView
			ok = true
		}
	}
	if !ok {
		if len(a.agentUserProjects()) == 0 {
			a.renderAgentEmptyPane(c, agentEmptyPaneArgs{t: t, tones: tones, p: p, m: m, tx: tx, blk: blk, pv: pv})
			return agentproto.Session{}, nil, false
		}
		if proj, hasProj := a.agentPaneProject(blk); hasProj {
			a.renderAgentNewSessionPane(c, agentNewSessionPaneArgs{t: t, p: p, tones: tones, m: m, tx: tx, blk: blk, pv: pv, proj: proj, paneW: paneW})
			return agentproto.Session{}, nil, false
		}
		a.renderAgentEmptyPane(c, agentEmptyPaneArgs{t: t, tones: tones, p: p, m: m, tx: tx, blk: blk, pv: pv})
		return agentproto.Session{}, nil, false
	}

	return sess, sv, true
}

func (a *app) syncChatPaneScrollLock(c *ui.Context, rc *chatPaneRenderCtx) {
	blk, pv, sv, sess := rc.blk, rc.pv, rc.sv, rc.sess
	sessionChanged := pv.scrollAnchor.lastSessionID != sess.ID
	if sessionChanged {
		a.markdown().CloseInlineVideo()
		pv.scrollAnchor.lastDisclosureSeq = sv.Disclosures.DisclosureExpandSeq
		pv.scrollAnchor.holdScrollFrames = 0
		pv.scrollAnchor.streamRevealFrames = 0
		clearAgentDisclosureAnchor(pv)
		pv.creating.pendingChipLabel = ""
		pv.creating.pendingChipError = false
		pv.mdLayout.hasChatSelection = false
		pv.scrollAnchor.scrollMoving = false
		pv.scrollAnchor.lastRenderedScrollY = pv.scroll.Y
		clear(pv.mdLayout.turnHeights)
		clear(pv.mdLayout.turnHeightSegCounts)
	} else {
		if pv.scrollAnchor.streamRevealFrames > 0 {
			pv.scrollAnchor.streamRevealFrames--
		}
		if pv.scrollAnchor.lastDisclosureSeq != sv.Disclosures.DisclosureExpandSeq {
			pv.scrollAnchor.lastDisclosureSeq = sv.Disclosures.DisclosureExpandSeq
			pv.creating.pinnedBottom = false
			// Keep the clicked header stationary for about half a second when the
			// disclosure animates. Motion Off is instant, so two frames are enough
			// to settle without blocking the pinned bottom.
			if a.agentMotionDisabled(c) {
				pv.scrollAnchor.holdScrollFrames = 2
			} else {
				pv.scrollAnchor.holdScrollFrames = 30
			}
		}
	}
	if pv != nil && !sessionChanged {
		pv.scrollAnchor.scrollMoving = pv.scroll.Active() || math.Abs(float64(pv.scroll.Y-pv.scrollAnchor.lastRenderedScrollY)) > 0.5
		pv.scrollAnchor.lastRenderedScrollY = pv.scroll.Y
	}

	prevMaxY := pv.scrollAnchor.lastMaxY
	holdingDisclosure := pv.scrollAnchor.holdScrollFrames > 0
	pendingArtideckReveal := a.subsystems.extUI.HasPendingInlineArtideckReveal(blk.ID, sess.ID)
	if holdingDisclosure && a.agentMotionDisabled(c) {
		c.After(time.Millisecond)
	}
	maxYGrewWhilePinned := !holdingDisclosure && !pendingArtideckReveal && pv.creating.pinnedBottom && pv.scroll.MaxY > prevMaxY && pv.scroll.Y >= prevMaxY-1 && pv.scroll.Y < pv.scroll.MaxY-1
	if !sessionChanged && !pv.scroll.Scrolling() && !maxYGrewWhilePinned && !holdingDisclosure && !pendingArtideckReveal {
		if pv.scroll.MaxY <= 1 {
			pv.creating.pinnedBottom = true
		} else {
			distFromBottom := pv.scroll.MaxY - pv.scroll.Y
			if pv.creating.pinnedBottom && distFromBottom > 1 {
				pv.creating.pinnedBottom = false
			} else if !pv.creating.pinnedBottom && distFromBottom <= 1 {
				pv.creating.pinnedBottom = true
			}
		}
	}
	followBottom := sessionChanged || pv.scrollAnchor.lastContentSeq != sv.ContentSeq || maxYGrewWhilePinned
	pv.scrollAnchor.disclosureAnimating = false
	pv.creating.streamingActive = sess.Status == "running" || sv.Status == "running"
	activeWin := a.wsCtrl().EnsureLayout().ActiveWindow()
	a.observeMobileStreamHaptics(c, sess.ID, sv, activeWin != nil && activeWin.FocusedBlockID == blk.ID)

	rc.prevMaxY = prevMaxY
	rc.flags.sessionChanged = sessionChanged
	rc.flags.holdingDisclosure = holdingDisclosure
	rc.flags.pendingArtideckReveal = pendingArtideckReveal
	rc.flags.followBottom = followBottom
}

func (a *app) renderChatPaneTopStrips(c *ui.Context, rc *chatPaneRenderCtx) {
	p, tones, tx := rc.p, rc.tones, rc.tx
	blk, sv, sess, lane := rc.blk, rc.sv, rc.sess, rc.lane
	sidePad, colMaxW := rc.sidePad, rc.colMaxW
	ownerSID, _ := splitServerEntityID(sess.ID)
	if (ownerSID == "" || ownerSID == localServerID) && strings.TrimSpace(blk.ServerID) != "" {
		ownerSID = normalizeServerID(blk.ServerID)
	}
	a.subsystems.devices.RenderChatHostOfflineStrip(c, devicesui.OfflineStripOpts{
		Palette:       p,
		Tx:            tx,
		CardBorder:    tones.CardBorder,
		TextSecondary: tones.Secondary,
		BlockID:       blk.ID,
		ServerID:      ownerSID,
		SidePad:       sidePad,
		InsetStart:    lane.InsetStart,
		InsetEnd:      lane.InsetEnd,
		ColMaxW:       colMaxW,
	})
	if sess.Lineage.ForkedFromID != "" {
		ui.Row(c.Key("chat-fork-context-wrap-"+blk.ID)).FillWidth().Justify(ui.Center).
			Padding(8, sidePad+lane.InsetEnd, 2, sidePad+lane.InsetStart).Children(func() {
			ui.Box(c.Key("chat-fork-context-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Children(func() {
				a.renderAgentForkContextBanner(c, p, tones, tx, blk, sess)
			})
		})
	}
	if orc := a.effectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
		ui.Row(c.Key("chat-orc-strip-wrap-"+blk.ID)).FillWidth().Justify(ui.Center).
			Padding(8, sidePad+lane.InsetEnd, 2, sidePad+lane.InsetStart).Children(func() {
			ui.Box(c.Key("chat-orc-strip-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Children(func() {
				viewStatus := ""
				hasItems := false
				if sv != nil {
					viewStatus = sv.Status
					hasItems = len(sv.Items) > 0 || len(sv.Sched.SchedulerEvents) > 0
				}
				a.orchestrator().RenderTopStrip(c, orchestratorui.TopStripArgs{
					Palette: p, Tones: tones, Tx: tx, BlockID: blk.ID, SessionID: sess.ID,
					ViewStatus: viewStatus, SessStatus: sess.Status, HasItemsOrEvents: hasItems,
					MessageCount: sess.MessageCount, Orc: orc,
				})
			})
		})
	}
}

func (a *app) renderChatPaneTimelineViewport(c *ui.Context, rc *chatPaneRenderCtx) {
	t, p, tones, tx := rc.t, rc.p, rc.tones, rc.tx
	blk, pv, sv, sess, lane := rc.blk, rc.pv, rc.sv, rc.sess, rc.lane
	sidePad, colMaxW := rc.sidePad, rc.colMaxW
	holdingDisclosure, followBottom := rc.flags.holdingDisclosure, rc.flags.followBottom

	timelineWrap := ui.Box(c.Key("chat-timeline-wrap-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	touchActive := false
	if pv != nil {
		pv.mdLayout.chatViewportBounds = timelineWrap.Bounds()
		clear(pv.citations.citationMessageIDs)
		clear(pv.citations.citationMessageElementIDs)
		clear(pv.mdLayout.itemBounds)
		if pv.scroll.Scrolling() {
			a.clearCitationSelectionFor(pv)
		}
		if a.wsCtrl().UseTouchUI(c) {
			touches := timelineWrap.Touches()
			for _, touch := range touches {
				if touch.Phase != ui.TouchEnded && touch.Phase != ui.TouchCanceled {
					touchActive = true
					break
				}
			}
			if pv.compFocus.composerFocused {
				for _, touch := range touches {
					dx := touch.X - touch.StartX
					dy := touch.Y - touch.StartY
					if dy > 36 && dy > 1.5*max(dx, -dx) {
						pv.compFocus.touchFocusTracked = false
						a.wsCtrl().BlurFocusedInputs(c)
						break
					}
				}
			}
		}
	}
	timelineWrap.Children(func() {
		scroll := ui.Scroll(c.Key("chat-scroll-" + blk.ID)).Fill().TrackScroll(&pv.scroll)
		a.bindChatPaneScrollViewport(c, scroll, rc)
		effComposerH := pv.composerH
		if !a.viewport.DockedComposer && effComposerH <= 0 {
			effComposerH = 112
		}
		rc.effComposerH = effComposerH
		scroll.Children(func() {
			bottomPad := 24 + effComposerH
			if a.viewport.DockedComposer {
				if a.viewport.IsShort() && a.viewport.KeyboardOpen {
					bottomPad = 8
				} else if a.viewport.KeyboardOpen {
					bottomPad = 14
				} else {
					bottomPad = 20
				}
				bottomPad += a.mobileFloatingBottomClearance(c, tx, blk, pv, sv, sess.ID)
			}
			rc.bottomPad = bottomPad
			ui.Row(c).FillWidth().Justify(ui.Center).Padding(18, sidePad+lane.InsetEnd, bottomPad, sidePad+lane.InsetStart).Children(func() {
				chatCol := ui.Column(c.Key("chat-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Gap(14).Selectable()
				if pv != nil {
					chatCol.Bind(&pv.mdLayout.chatColHandle)
					pv.mdLayout.chatColID = chatCol.ID()
					a.attachCitationSelection(c, blk, pv, sess.ID, chatCol)
				}
				chatCol.Children(func() {
					a.renderChatPaneTranscriptBody(c, rc)
				})
			})
		})
		if a.viewport.DockedComposer {
			kit.RenderMobileTopScrollEdge(c, "chat-top-edge-"+blk.ID, p.Canvas, 18, a.wsCtrl().IsDesktopPlatform(), a.material == 0)
		}
		followStream := pv.scrollAnchor.streamRevealFrames > 0
		if pv.creating.pinnedBottom && !pv.scroll.Active() && !touchActive && !holdingDisclosure && !rc.flags.pendingArtideckReveal && !pv.mdLayout.hasChatSelection && (followBottom || followStream) {
			pv.scroll.Y = math.MaxFloat32
		}
		if pv.scrollAnchor.disclosureAnimating && !pv.creating.pinnedBottom {
			if pv.scrollAnchor.holdScrollFrames < 1 {
				pv.scrollAnchor.holdScrollFrames = 1
			}
		} else if pv.scrollAnchor.holdScrollFrames > 0 {
			pv.scrollAnchor.holdScrollFrames--
		}
		pv.scrollAnchor.lastMaxY = pv.scroll.MaxY
		pv.scrollAnchor.lastSessionID = sess.ID
		pv.scrollAnchor.lastContentSeq = sv.ContentSeq

		showJump := !pv.creating.pinnedBottom && !holdingDisclosure && pv.scroll.MaxY > 40 && (pv.scroll.MaxY-pv.scroll.Y) > 70
		pendingLabel := a.agentPendingOverlayLabel(c, tx, pv, sess.ID)
		noticeText := ""
		if pendingLabel == "" {
			noticeText = a.agentActionNoticeActive(c, sess.ID)
		}
		if a.viewport.DockedComposer {
			a.renderMobileFloatingStatusCluster(c, timelineWrap, mobileFloatingStatusArgs{
				t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, sessID: sess.ID,
				lane: lane, colMaxW: colMaxW, showJump: showJump,
				pendingLabel: pendingLabel, noticeText: noticeText,
			})
		} else {
			a.renderDesktopChatFloatingPills(c, timelineWrap, rc, showJump, pendingLabel, noticeText)
		}
		a.renderChatPaneViewportOverlays(c, timelineWrap, rc)
	})
}

func (a *app) bindChatPaneScrollViewport(c *ui.Context, scroll ui.Element, rc *chatPaneRenderCtx) {
	pv, sv, sess := rc.pv, rc.sv, rc.sess
	prevMaxY := rc.prevMaxY
	sessionChanged, holdingDisclosure := rc.flags.sessionChanged, rc.flags.holdingDisclosure
	if pv != nil {
		if a.wsCtrl().UseTouchUI(c) && pv.compFocus.composerFocused {
			if !pv.compFocus.touchFocusTracked {
				pv.compFocus.touchFocusAnchorY = pv.scroll.Y
				pv.compFocus.touchFocusTracked = true
			} else if pv.scroll.Scrolling() {
				pv.compFocus.touchFocusAnchorY = pv.scroll.Y
			} else if pv.creating.pinnedBottom || pv.scroll.MaxY < prevMaxY-0.5 {
				// Shrinking the composer (e.g. deleting draft lines or collapsing
				// the queue deck) reduces scroll.MaxY and clamps scroll.Y downward.
				// Re-anchor instead of treating that layout clamp as a scroll-up blur.
				pv.compFocus.touchFocusAnchorY = pv.scroll.Y
			} else if pv.scroll.Y > pv.compFocus.touchFocusAnchorY {
				pv.compFocus.touchFocusAnchorY = pv.scroll.Y
			} else if pv.scroll.Y < pv.compFocus.touchFocusAnchorY-24 {
				pv.compFocus.touchFocusTracked = false
				a.wsCtrl().BlurFocusedInputs(c)
			}
		} else {
			pv.compFocus.touchFocusTracked = false
		}
	}
	scroll.Draw(func(_ *ui.Painter, r ui.Rect) {
		cc, sc := c, &pv.scroll
		viewportShrank := pv.scrollAnchor.lastViewportH > 0 && r.H > 0 && r.H < pv.scrollAnchor.lastViewportH-1
		if r.H > 0 {
			pv.scrollAnchor.lastViewportH = r.H
		}
		pv.scrollAnchor.lastMaxY = sc.MaxY
		if pv.scrollAnchor.prependAnchor {
			if !sc.Active() {
				delta := sc.MaxY - pv.scrollAnchor.prependAnchorMaxY
				pv.scrollAnchor.prependAnchor = false
				if delta > 0 {
					sc.Y = max(0, min(pv.scrollAnchor.prependAnchorY+delta, sc.MaxY))
					cc.Invalidate()
				}
			}
		} else if !sessionChanged && !sc.Active() && sc.MaxY > 0 && prevMaxY > 0 &&
			sc.Y <= 0.5 && !pv.creating.pinnedBottom && sv.Truncated && !sv.OlderPull.OlderBusy && !sv.OlderPull.OlderError &&
			!sv.olderAutoDeferred() && !a.agentOlderUnsupported(sess.ID, sv) {
			// Scrolling to the top of a budget-truncated timeline pages the
			// next older turns in automatically.
			a.agentLoadOlderSession(sess.ID)
		}
		if pv.creating.pinnedBottom && !sc.Active() && !holdingDisclosure && !pv.mdLayout.hasChatSelection && ((sc.MaxY > sc.Y+0.5) || (viewportShrank && sc.MaxY > 0)) {
			sc.Y = sc.MaxY
			pv.scrollAnchor.lastMaxY = sc.MaxY
			cc.Invalidate()
		} else if !sc.Active() && sc.Y > sc.MaxY+0.5 {
			// When the keyboard dismisses or composer shrinks, viewport height grows
			// and sc.MaxY drops; clamp sc.Y so no empty void lingers below the last turn.
			sc.Y = max(0, sc.MaxY)
			pv.scrollAnchor.lastMaxY = sc.MaxY
			cc.Invalidate()
		}
	})
	scroll.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		applyAgentDisclosureScrollAnchor(c, pv)
	})
}

func (a *app) renderChatPaneTranscriptBody(c *ui.Context, rc *chatPaneRenderCtx) {
	t, p, tones, tx := rc.t, rc.p, rc.tones, rc.tx
	blk, pv, sv, sess := rc.blk, rc.pv, rc.sv, rc.sess
	hasMobileOutbox := rc.flags.hasMobileOutbox
	surf := a.agentSurfaces(t, p)

	isWfSess := companionui.IsWorkflowSession(sess)
	if sess.IsSubagent() && (len(sv.Items) > 0 || isWfSess) {
		a.companion().RenderSubagentContextBanner(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
	} else if sess.IsSideChat() && len(sv.Items) > 0 {
		a.companion().RenderSideChatContextBanner(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
	}
	hasWorkflowScript := false
	for _, it := range sv.Items {
		if it != nil && it.Source == "workflow_script" {
			hasWorkflowScript = true
			break
		}
	}
	if isWfSess && !hasWorkflowScript {
		a.companion().RenderWorkflowOpeningBlock(c, companionui.WorkflowOpeningBlockArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Session: sess, PaneW: rc.paneW,
		})
	}
	if sv.Truncated {
		a.renderAgentHistoryEarlierControl(c, sess.ID, sv, tones, p, tx)
	}
	wtSetupSnap := a.worktreeUI().SetupSnapshot(sess.ID)
	if wtSetupSnap != nil {
		a.worktreeUI().RenderSetupCard(c, worktreeui.SetupCardArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx,
			BlockID: blk.ID, Picker: &pv.wtPicker, Session: sess, Snap: wtSetupSnap,
		})
	}
	if wtSetupSnap == nil && len(sv.Items) == 0 && !isWfSess && sv.TurnError == "" && sv.Hydration.RetryNotice == "" && !sv.Truncated && !hasMobileOutbox {
		if sv.Hydration.Hydrating && !sv.Hydration.Hydrated {
			a.renderAgentSessionLoading(c, p, tones, tx, sess.ID, sv)
		} else {
			emptyLabel := tx.AgentEmptySessionReady()
			if sess.IsSubagent() {
				emptyLabel = tx.AgentSubagentRunsOnItsOwn()
			} else if sess.IsSideChat() {
				emptyLabel = tx.AgentSideChatEmpty()
			}
			ui.Column(c.Key("chat-session-empty-"+sess.ID)).FillWidth().Padding(48, 16, 24, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(36, 36).Radius(10).Center().
					Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
					if sess.IsSubagent() {
						companionui.SubagentProviderIcon(sess.UserSelection.Model, sess.EffectiveEngine()).DrawView(c, 18, tones.Secondary, 0, false)
					} else if sess.IsSideChat() {
						agentSideChatIcon.StandardView(c, tones.Secondary)
					} else {
						kit.RenderPixelPlanetBadge(c, 20, t.Dark, p)
					}
				})
				ui.Text(c, emptyLabel).FontSize(13.5).TextColor(tones.Secondary).TextAlign(ui.Center)
			})
		}
	} else if len(sv.Items) == 0 && sv.TurnError == "" && sv.Hydration.RetryNotice == "" && !hasMobileOutbox {
		ui.Text(c, tx.AgentEmptySessionReady()).FontSize(13).TextColor(tones.Secondary)
	}

	lastAssistantInterrupted := false
	if pv.mdLayout.seenAnswered == nil {
		pv.mdLayout.seenAnswered = make(map[string]bool, 8)
	} else {
		clear(pv.mdLayout.seenAnswered)
	}
	seenAnswered := pv.mdLayout.seenAnswered
	effectiveActiveTurnID := sv.ActiveTurnID
	if effectiveActiveTurnID == "" && (sess.Status == "running" || sv.Status == "running") && len(sv.Items) > 0 {
		if last := sv.Items[len(sv.Items)-1]; last != nil && last.Kind == "user" && last.Phase != "steer" && last.Optimistic {
			effectiveActiveTurnID = "__pending_turn__"
		}
	}
	displayTurns := sv.cachedDisplayTurnsFor(effectiveActiveTurnID, sess.ResourceProtection)
	a.subsystems.extUI.ReconcileInlineArtideckChoice(blk.ID)
	a.renderChatPaneDisplayTurns(c, rc, displayTurns, effectiveActiveTurnID, seenAnswered, &lastAssistantInterrupted)

	if sv != nil {
		a.approvals().RenderAnsweredUserInputs(c, p, tones, tx, sv.Disclosures.AnsweredUserInputs, "", seenAnswered)
	}
	a.outbox().RenderItems(c, t, outboxui.RenderOpts{
		Palette:        p,
		SecondaryColor: tones.Secondary,
		Tx:             tx,
		BlockID:        blk.ID,
		SessionID:      sess.ID,
	})
	a.renderAgentSessionNoticesBar(c, p, tones, surf, tx, sv, sess)
	a.companion().RenderSideChatWaitingBanner(c, p, tx, blk.ID, sess)

	if sv.Interrupted && !lastAssistantInterrupted {
		renderAgentSystemNotice(c, "turn-interrupted-"+sess.ID, tx.AgentTurnInterrupted(), tones)
	}
	if sv.Hydration.RetryNotice != "" && sv.TurnError == "" {
		renderAgentSystemNotice(c, "turn-retry-"+sess.ID, formatAgentReconnectNotice(tx, sv), tones)
	}
	if sv.TurnError != "" {
		a.renderAgentTurnErrorBanner(c, tones, p, tx, blk, sess.ID, sv)
	}
	a.renderAgentClaudePoolCooldownBanner(c, tones, p, tx, blk, pv, sv)
}

func (a *app) renderChatPaneDisplayTurns(
	c *ui.Context, rc *chatPaneRenderCtx,
	displayTurns [][]agentTurnSegment, effectiveActiveTurnID string,
	seenAnswered map[string]bool, lastInterruptedPtr *bool,
) {
	blk, pv, sv, sess := rc.blk, rc.pv, rc.sv, rc.sess
	bottomPad := rc.bottomPad
	sessionChanged, pendingArtideckReveal := rc.flags.sessionChanged, rc.flags.pendingArtideckReveal
	lastAssistantInterrupted := *lastInterruptedPtr
	if len(displayTurns) > 0 {
		if pv.mdLayout.seenTurnKeys == nil {
			pv.mdLayout.seenTurnKeys = make(map[string]int, len(displayTurns))
		} else {
			clear(pv.mdLayout.seenTurnKeys)
		}
		if pv.mdLayout.seenTraceKeys == nil {
			pv.mdLayout.seenTraceKeys = make(map[string]int, len(displayTurns))
		} else {
			clear(pv.mdLayout.seenTraceKeys)
		}
		seenTurnKeys := pv.mdLayout.seenTurnKeys
		seenTraceKeys := pv.mdLayout.seenTraceKeys
		segIdx := 0
		viewH := pv.mdLayout.chatViewportBounds.H
		if viewH <= 0 {
			viewH = 900
		}
		compactTimeline := !a.wsCtrl().IsDesktopPlatform() || a.viewport.IsCompact()
		overscan := max(float32(480), viewH*0.55)
		collapseMinTurns := 8
		keepEdges := 2
		if compactTimeline {
			overscan = max(float32(420), viewH*0.65)
			collapseMinTurns = 6
			keepEdges = 1
		}
		effectiveScrollY := pv.scroll.Y
		if effectiveScrollY > pv.scrollAnchor.lastMaxY {
			effectiveScrollY = pv.scrollAnchor.lastMaxY
		}
		bandTop := effectiveScrollY - overscan
		bandBot := effectiveScrollY + viewH + overscan
		canCollapseOffscreen := len(displayTurns) > collapseMinTurns &&
			pv.scrollAnchor.lastMaxY > 0 &&
			!pv.mdLayout.hasChatSelection &&
			pv.citations.citationPendingReveal == nil &&
			pv.citations.citationHighlight.MessageID == "" &&
			!pendingArtideckReveal &&
			!pv.scrollAnchor.prependAnchor &&
			!sessionChanged
		estY := float32(18)
		estYValid := true
		computeMinimap := pv != nil && !a.wsCtrl().UseTouchUI(c)
		if pv != nil {
			pv.turnMinimapY = pv.turnMinimapY[:0]
			pv.turnMinimapLabels = sv.TurnCache.CachedTurnLabels
		}
		turnsKey := "chat-turns-" + blk.ID
		if sv.RenderEpoch > 0 {
			turnsKey += "-" + strconv.FormatUint(sv.RenderEpoch, 10)
		}
		ui.Column(c.Key(turnsKey)).FillWidth().MinWidth(0).Gap(26).Children(func() {
			for turnIdx, turn := range displayTurns {
				turnGroupKey := agentDisplayTurnKey(turn, turnIdx)
				if count := seenTurnKeys[turnGroupKey]; count > 0 {
					seenTurnKeys[turnGroupKey] = count + 1
					turnGroupKey = turnGroupKey + "-" + strconv.Itoa(count)
				} else {
					seenTurnKeys[turnGroupKey] = 1
				}
				if computeMinimap {
					turnY := estY
					if !estYValid {
						turnY = float32(turnIdx) * 180
					}
					pv.turnMinimapY = append(pv.turnMinimapY, turnY)
				}
				isLatestTurn := turnIdx == len(displayTurns)-1
				if canCollapseOffscreen && estYValid && turnIdx >= keepEdges && turnIdx < len(displayTurns)-keepEdges {
					if cachedH := pv.mdLayout.turnHeights[turnGroupKey]; cachedH > 0 &&
						pv.mdLayout.turnHeightSegCounts[turnGroupKey] == len(turn) &&
						agentDisplayTurnSettled(sv, turn) &&
						(estY+cachedH < bandTop || estY > bandBot) {
						ui.Box(c.Key("turn-grp-" + turnGroupKey)).FillWidth().Height(cachedH).Shrink(0)
						agentAdvanceCollapsedTurnBookkeeping(sv, turn, seenTraceKeys, &segIdx, seenAnswered)
						estY += cachedH + 26
						continue
					}
				}
				rawTerminalAnswerKey := agentTerminalAnswerKey(turn)
				latestTurnActive := isLatestTurn && (sess.HasActiveWork() || (sv.Status == "running" && (sv.ActiveTurnID == "" || agentTurnContainsID(turn, sv.ActiveTurnID))))
				terminalAnswerKey := rawTerminalAnswerKey
				if latestTurnActive {
					terminalAnswerKey = ""
				}
				latestTurnHasCompletedAnswer := false
				if latestTurnActive {
					for _, s := range turn {
						if s.AnswerItem != nil && s.AnswerItem.Completed && s.AnswerItem.Status != "running" {
							latestTurnHasCompletedAnswer = true
							break
						}
					}
				}
				turnCol := ui.Column(c.Key("turn-grp-" + turnGroupKey)).FillWidth().MinWidth(0).Gap(10)
				if latestTurnActive && !latestTurnHasCompletedAnswer && len(displayTurns) >= 2 && !a.viewport.DockedComposer && pv != nil {
					vh := pv.mdLayout.chatViewportBounds.H
					if vh <= 0 {
						vh = pv.scrollAnchor.lastViewportH
					}
					if stageH := vh - bottomPad - 170; stageH > 140 {
						turnCol.MinHeight(stageH)
					}
				}
				turnHovered := !pv.scrollAnchor.scrollMoving && turnCol.Hovered()
				turnCol.Children(func() {
					a.renderChatPaneTurnSegments(c, rc, turn, &chatTurnSegState{
						effectiveActiveTurnID:    effectiveActiveTurnID,
						terminalAnswerKey:        terminalAnswerKey,
						rawTerminalAnswerKey:     rawTerminalAnswerKey,
						turnHovered:              turnHovered,
						isLatestTurn:             isLatestTurn,
						segIdx:                   &segIdx,
						seenTraceKeys:            seenTraceKeys,
						seenAnswered:             seenAnswered,
						lastAssistantInterrupted: &lastAssistantInterrupted,
					})
				})
				bH := turnCol.LayoutBounds().H
				if bH <= 0 {
					bH = turnCol.Bounds().H
				}
				if bH > 0 {
					if pv.mdLayout.turnHeights == nil {
						pv.mdLayout.turnHeights = make(map[string]float32, len(displayTurns))
						pv.mdLayout.turnHeightSegCounts = make(map[string]int, len(displayTurns))
					}
					pv.mdLayout.turnHeights[turnGroupKey] = bH
					pv.mdLayout.turnHeightSegCounts[turnGroupKey] = len(turn)
					estY += bH + 26
				} else if prevH := pv.mdLayout.turnHeights[turnGroupKey]; prevH > 0 {
					estY += prevH + 26
				} else {
					estYValid = false
				}
			}
		})
	}

	*lastInterruptedPtr = lastAssistantInterrupted
}

func (a *app) renderChatPaneTurnSegments(
	c *ui.Context, rc *chatPaneRenderCtx, turn []agentTurnSegment, st *chatTurnSegState,
) {
	t, p, tones, tx := rc.t, rc.p, rc.tones, rc.tx
	blk, pv, sv, sess, proj := rc.blk, rc.pv, rc.sv, rc.sess, rc.proj
	paneW := rc.paneW
	effectiveActiveTurnID := st.effectiveActiveTurnID
	terminalAnswerKey, rawTerminalAnswerKey := st.terminalAnswerKey, st.rawTerminalAnswerKey
	turnHovered, isLatestTurn := st.turnHovered, st.isLatestTurn
	segIdx := *st.segIdx
	seenTraceKeys, seenAnswered := st.seenTraceKeys, st.seenAnswered
	lastAssistantInterrupted := *st.lastAssistantInterrupted
	var seenOmittedTurns map[string]bool
	for _, seg := range turn {
		curIdx := segIdx
		segIdx++
		if seg.UserItem != nil {
			if seg.UserItem.Source == "workflow_script" {
				userKey := agentchat.ItemKey(seg.UserItem)
				a.companion().RenderWorkflowOpeningBlock(c, companionui.WorkflowOpeningBlockArgs{
					Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Session: sess,
					ScriptKey: "wf-script:" + userKey, ScriptText: seg.UserItem.Text, PaneW: paneW,
				})
				continue
			}
			if !isInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
				userKey := agentchat.ItemKey(seg.UserItem)
				if seg.UserItem.DetailMeta.FreshContext {
					a.renderAgentFreshSessionDivider(c, tones, tx, "fresh-ctx-"+userKey)
				}
				// Sent time, worked time, copy and rollback sit on their own
				// line under the bubble, right-aligned to its trailing edge.
				ui.Column(c.Key("user-turn-" + userKey)).FillWidth().MinWidth(0).
					AlignItems(ui.End).Gap(2).ZIndex(2).PassThrough().Children(func() {
					if strings.TrimSpace(seg.UserItem.DetailMeta.ScheduledTaskID) != "" {
						a.renderAgentScheduledPromptCard(c, scheduledPromptCardArgs{tones: tones, p: p, tx: tx, sv: sv, blockID: blk.ID, sessionID: sess.ID, projectRoot: proj.RootPath, item: seg.UserItem, paneW: paneW})
					} else {
						a.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{tones: tones, p: p, tx: tx, sv: sv, blockID: blk.ID, projectRoot: proj.RootPath, item: seg.UserItem, paneW: paneW})
					}
					if seg.UserItem.DetailMeta.DetailTruncated {
						a.renderAgentItemPullStatus(c, agentItemPullStatusArgs{t: t, p: p, tones: tones, tx: tx, sessionID: sess.ID, sv: sv, item: seg.UserItem, key: "user-pull-" + userKey})
					}
					a.renderAgentUserMetaRow(c, agentUserMetaRowArgs{tones: tones, p: p, tx: tx, blockID: blk.ID, item: seg.UserItem, sv: sv, turnHovered: turnHovered})
				})
			} else if seg.TurnID != "" && len(sv.OlderPull.TurnOmitted) > 0 && !seenOmittedTurns[seg.TurnID] {
				if seenOmittedTurns == nil {
					seenOmittedTurns = make(map[string]bool, 4)
				}
				seenOmittedTurns[seg.TurnID] = true
				if om := sv.OlderPull.TurnOmitted[seg.TurnID]; om != nil && om.Count > 0 {
					a.renderAgentTurnOmittedControl(c, agentTurnOmittedArgs{sessionID: sess.ID, turnID: seg.TurnID, om: om, sv: sv, tones: tones, p: p, tx: tx})
				}
			}
			continue
		}
		if seg.TurnID != "" && len(sv.OlderPull.TurnOmitted) > 0 && !seenOmittedTurns[seg.TurnID] {
			if seenOmittedTurns == nil {
				seenOmittedTurns = make(map[string]bool, 4)
			}
			seenOmittedTurns[seg.TurnID] = true
			if om := sv.OlderPull.TurnOmitted[seg.TurnID]; om != nil && om.Count > 0 {
				a.renderAgentTurnOmittedControl(c, agentTurnOmittedArgs{sessionID: sess.ID, turnID: seg.TurnID, om: om, sv: sv, tones: tones, p: p, tx: tx})
			}
		}
		if seg.CompactionItem != nil {
			a.renderAgentCompactionNotice(c, t, p, tones, tx, pv, seg.CompactionItem)
			continue
		}
		if seg.NotificationItem != nil {
			a.companion().RenderNotificationRow(c, companionui.NotificationRowArgs{
				Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
				BlockID: blk.ID, Item: toCompanionRenderItem(seg.NotificationItem),
			})
			continue
		}
		traceKey := agentAllocateTraceKey(seg, curIdx, seenTraceKeys)
		traceInfo := sv.cachedTraceSummaryFor(traceKey, seg, effectiveActiveTurnID)
		if traceInfo.AnyTraceRunning {
			pv.creating.streamingActive = true
		}
		answerReady := agentSegmentAnswerReady(seg.AnswerItem)
		if !traceInfo.Show && !answerReady {
			if seg.AnswerItem != nil {
				pv.creating.streamingActive = true
			} else {
				a.recordAgentTurnSkippedDiag(sess.ID, sv, seg, curIdx)
			}
			continue
		}
		replyGap := float32(7)
		if traceInfo.Show && (sv.Disclosures.ExpandedThoughts[traceKey] || sv.Disclosures.WorkedFor[traceKey]) && traceInfo.HasExpandableSteps {
			replyGap = 10
		}
		ui.Column(c.Key("turn-reply-" + traceKey)).FillWidth().MinWidth(0).Gap(replyGap).PassThrough().Children(func() {
			for _, it := range seg.TraceItems {
				if it != nil && it.Kind == agentproto.TurnItemKindAnsweredInput {
					markAnsweredInputItemSeen(seenAnswered, it)
				}
			}
			if traceInfo.Show {
				a.renderAgentTurnTrace(c, agentTimelineTraceCtx{
					t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blk.ID,
					sv: sv, projectRoot: proj.RootPath, traceKey: traceKey,
				}, sess.ID, seg, traceInfo)
			}
			if answerReady {
				lastAssistantInterrupted = seg.AnswerItem.Status == "interrupted"
				ansKey := agentchat.ItemKey(seg.AnswerItem)
				terminalAnswer := terminalAnswerKey != "" && ansKey == terminalAnswerKey
				reserveFooter := terminalAnswer || (rawTerminalAnswerKey != "" && ansKey == rawTerminalAnswerKey)
				a.renderAgentAssistantItem(c, agentAssistantItemArgs{t: t, p: p, tones: tones, tx: tx, pv: pv, blockID: blk.ID, sv: sv, projectRoot: proj.RootPath, item: seg.AnswerItem, turnHovered: turnHovered, isLatestTurn: isLatestTurn, terminalAnswer: terminalAnswer, reserveFooter: reserveFooter})
			} else if seg.AnswerItem != nil {
				pv.creating.streamingActive = true
			}
		})
	}
	if len(turn) > 0 && turn[0].TurnID != "" && len(sv.OlderPull.TurnOmitted) > 0 && !seenOmittedTurns[turn[0].TurnID] {
		if om := sv.OlderPull.TurnOmitted[turn[0].TurnID]; om != nil && om.Count > 0 {
			a.renderAgentTurnOmittedControl(c, agentTurnOmittedArgs{sessionID: sess.ID, turnID: turn[0].TurnID, om: om, sv: sv, tones: tones, p: p, tx: tx})
		}
	}
	*st.segIdx = segIdx
	*st.lastAssistantInterrupted = lastAssistantInterrupted
}

func (a *app) renderDesktopChatFloatingPills(
	c *ui.Context, timelineWrap ui.Element, rc *chatPaneRenderCtx,
	showJump bool, pendingLabel, noticeText string,
) {
	t, p, tones, tx := rc.t, rc.p, rc.tones, rc.tx
	blk, pv, sess, lane := rc.blk, rc.pv, rc.sess, rc.lane
	effComposerH, colMaxW := rc.effComposerH, rc.colMaxW
	jumpProg := a.agentProgress(timelineWrap, "jump-pill", showJump, c)
	jumpSize := kit.WorkspaceControlSize(c, 32)
	if showJump || jumpProg > 0.01 {
		disableMotion := a.agentMotionDisabled(c)
		jumpBottom := effComposerH + 16
		liveStreamPill := pv.creating.streamingActive
		pillH := jumpSize
		jp := ui.ButtonBase(c.Key("jump-latest-"+blk.ID)).
			Absolute().Bottom(jumpBottom).ZIndex(10).
			Center().
			TranslatePercent(-50, 0).Translate(0, (1-jumpProg)*16).
			Opacity(jumpProg).IgnoreInput(!showJump).
			Label(tx.AgentJumpToLatest())
		if lane.InsetEnd > 0 && lane.Width > 0 {
			jp.Left(lane.Left + lane.Width/2)
		} else {
			jp.LeftPercent(50)
		}
		jp.KeepFocus()
		if liveStreamPill {
			jp.Height(pillH).MinWidth(pillH).Padding(0, 13).Radius(pillH / 2).Gap(7)
		} else {
			jp.Size(jumpSize, jumpSize).Radius(jumpSize / 2)
		}
		if !disableMotion {
			jp.Transition(ui.ElementTransition{Width: true, Colors: true, Duration: 175 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		kit.ApplyPillSurfaceSolid(jp, c, p, pillH/2, jp.Hovered(), jp.Pressed(), a.material == 0)
		if liveStreamPill {
			jp.Border(0.75, p.Accent.Alpha(kit.MapBoolFloat(t.Dark, 0.45, 0.35)))
		}
		var pressScale float32 = 1
		pressTarget := float32(1)
		if jp.Pressed() {
			pressTarget = 0.94
		}
		if disableMotion {
			pressScale = jp.Jump("pill-press", pressTarget)
		} else {
			anim := kit.MotionPressReleaseAnim(kit.MotionMode(a.motion))
			if jp.Pressed() {
				anim = kit.MotionPressDownAnim(kit.MotionMode(a.motion))
			}
			pressScale = jp.AnimateTo("pill-press", pressTarget, anim)
		}
		jumpScale := float32(1)
		if !disableMotion && jumpProg < 0.999 {
			jumpScale = 0.92 + 0.08*jumpProg
		}
		if scale := pressScale * jumpScale; scale != 1 {
			jp.Scale(scale, scale)
		}
		jp.Children(func() {
			if liveStreamPill {
				kit.RenderSessionLoadingSprite(c, sess.ID, 12, t.Dark, p, a.agentMotionDisabled(c))
				ui.Text(c, tx.AgentStreamingLivePill()).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
			}
			ui.Box(c).Size(15, 15).Center().Rotate(90).Children(func() {
				agentChevronRight.StandardView(c, p.Text)
			})
		})
		glideAnim := a.agentScrollGlideAnim()
		jp.OnClick(func() {
			a.wsCtrl().TouchHapticLight(c)
			pv.creating.pinnedBottom = true
			pv.scrollAnchor.holdScrollFrames = 0
			if disableMotion {
				pv.scroll.Y = math.MaxFloat32
			} else {
				pv.scroll.ScrollTo(0, math.MaxFloat32, glideAnim)
			}
		})
	}

	// A slow fork, rewind, review, or compaction keeps a non-blocking chip
	// just above the composer: the action usually starts from a message
	// footer or the composer itself, so the status stays inside the
	// reader's visual path instead of pulling attention to the top of the
	// chat. A failure briefly replaces the spinner with its summary in the
	// same spot, so the result lands where the pending state was watched.
	// The chip stays visible after its trigger scrolls out of view, stacks
	// above the jump pill, and never takes input. Dialogs and popovers that
	// show their own progress suppress it.
	chipLabel := pendingLabel
	chipError := false
	if chipLabel == "" && noticeText != "" {
		chipLabel = noticeText
		chipError = true
	}
	if chipLabel != "" {
		pv.creating.pendingChipLabel = chipLabel
		pv.creating.pendingChipError = chipError
	}
	chipProg := a.agentProgress(timelineWrap, "pending-chip", chipLabel != "", c)
	if chipLabel != "" || (pv.creating.pendingChipLabel != "" && chipProg > 0.01) {
		chipBottom := effComposerH + 16 + (jumpSize+8)*jumpProg
		chip := ui.Row(c.Key("pending-chip-"+blk.ID)).
			Absolute().Bottom(chipBottom).ZIndex(9).
			Height(28).Padding(0, 12).Gap(7).
			AlignItems(ui.Center).Justify(ui.Center).
			MaxWidth(colMaxW).
			TranslatePercent(-50, 0).Translate(0, (1-chipProg)*5).
			Opacity(chipProg).IgnoreInput(true)
		if !a.agentMotionDisabled(c) {
			chip.Transition(ui.ElementTransition{Width: true, Colors: true, Duration: 175 * time.Millisecond, Ease: kit.MotionEaseOut})
		}
		if lane.InsetEnd > 0 && lane.Width > 0 {
			chip.Left(lane.Left + lane.Width/2)
		} else {
			chip.LeftPercent(50)
		}
		kit.ApplyPillSurfaceSolid(chip, c, p, 14, false, false, a.material == 0)
		if pv.creating.pendingChipError {
			chip.Border(0.5, p.Danger.Alpha(0.32))
		}
		chip.Children(func() {
			if pv.creating.pendingChipError {
				tone := kit.ResolvePillTone("error", p)
				kit.RenderPillStatusGlyph(c, "pending-chip-glyph-"+blk.ID, tone.GlyphKind, tone.IndicatorColor, t.Dark, p, a.agentMotionDisabled(c))
				ui.Text(c, pv.creating.pendingChipLabel).FontSize(11.5).FontWeight(500).TextColor(tone.TitleColor).
					MaxWidth(max(float32(80), colMaxW-52)).SingleLine().Ellipsis("…")
				return
			}
			kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, pv.creating.pendingChipLabel).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		})
	} else if pv.creating.pendingChipLabel != "" {
		pv.creating.pendingChipLabel = ""
		pv.creating.pendingChipError = false
	}
}

func (a *app) renderChatPaneViewportOverlays(c *ui.Context, timelineWrap ui.Element, rc *chatPaneRenderCtx) {
	t, p, tones, tx := rc.t, rc.p, rc.tones, rc.tx
	blk, pv, lane := rc.blk, rc.pv, rc.lane
	effComposerH, colMaxW := rc.effComposerH, rc.colMaxW
	if pv != nil {
		// Lightweight bottom feather scrim behind the floating desktop composer
		// (replaces the expensive full-viewport scroll.Masks CPU bitmap).
		if !a.viewport.DockedComposer && effComposerH > 20 {
			_, activeSurface, _, _ := a.mainSurfaces(t, p)
			scrimCol := activeSurface
			if scrimCol.A == 0 {
				scrimCol = p.Canvas
			}
			if a.material != 0 {
				scrimCol.A = 255
			}
			scrimH := min(effComposerH+6, max(float32(48), pv.scrollAnchor.lastViewportH*0.5))
			fadeAt := min(float32(0.45), 34/max(scrimH, 34))
			ui.Box(c.Key("chat-composer-scrim-" + blk.ID)).
				Absolute().Left(0).Right(16).Bottom(0).Height(scrimH).ZIndex(1).
				IgnoreInput(true).
				LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
					{Color: scrimCol.Alpha(0), At: 0},
					{Color: scrimCol, At: fadeAt},
					{Color: scrimCol, At: 1},
				}})
		}
		a.renderAgentTurnMinimap(c, agentTurnMinimapArgs{p: p, tones: tones, tx: tx, blockID: blk.ID, pv: pv, colMaxW: colMaxW, lane: lane})
		if pv.citations.citationPendingReveal != nil {
			cit := *pv.citations.citationPendingReveal
			alt := pv.citations.citationPendingRevealAlt
			if rect, ok := pv.mdLayout.itemBounds[cit.MessageID]; ok && rect.H > 0 {
				pv.citations.citationPendingReveal = nil
				pv.citations.citationPendingRevealAlt = nil
				a.agentScrollToCitation(c, pv, rect, cit, alt)
				c.Invalidate()
			}
		}
		a.renderCitationToolbar(c, timelineWrap, citationToolbarArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv})
		if a.viewport.DockedComposer {
			if blk != nil && pv != nil {
				a.translation().RenderSideOrb(c, translationui.SideOrbOpts{
					T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBorder: tones.CardBorder,
					Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, EffEngine: a.effectivePaneEngine(blk, pv),
					Pane: &pv.transUI, BottomOffset: a.mobileFloatingBottomInset(),
				})
			}
		}
	}
}
