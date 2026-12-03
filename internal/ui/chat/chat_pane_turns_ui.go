package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	companionui "kong/internal/ui/chat/companion"
	outboxui "kong/internal/ui/chat/outbox"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"strconv"
	"strings"
	"time"
)

func NoteChatStreamReveal(pv *PaneView, el ui.Element) bool {
	revealed := markdown.Revealed(el)
	if !revealed && pv != nil {
		pv.ScrollAnchor.StreamRevealFrames = 2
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
	T            *ui.Theme
	P            kit.Palette
	M            kit.UIMetrics
	Tx           locales.Messages
	Tones        kit.AgentTones
	Blk          *kit.UIBlock
	Pv           *PaneView
	Sv           *SessionView
	Sess         agentproto.Session
	Proj         agentproto.Project
	lane         kit.ChatCanvasLane
	PaneW        float32
	ColMaxW      float32
	sidePad      float32
	prevMaxY     float32
	prevScrollY  float32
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

func (a *Controller) resolveChatPaneSessionOrEmpty(c *ui.Context, rc *chatPaneRenderCtx) (agentproto.Session, *SessionView, bool) {
	t, p, tones, m, tx := rc.T, rc.P, rc.Tones, rc.M, rc.Tx
	blk, pv, paneW := rc.Blk, rc.Pv, rc.PaneW
	sess, ok := a.AgentFindSession(blk.SessionID)
	var sv *SessionView
	if (blk.SessionID == "" || !ok) && kit.IsDraftSideChatBlock(blk) {
		if draftSess, hasDraft := a.Host.Companion().DraftSideChatPreviewSession(blk.ID); hasDraft {
			sess = draftSess
			if pv.Creating.CreatingSession && pv.Creating.CreatingSessionView != nil {
				sess.Status = "running"
				sv = pv.Creating.CreatingSessionView
			} else {
				sv = &SessionView{
					SessionCore: agentchat.SessionCore{
						Hydration: AgentSessionHydrateState{
							Hydrated: true,
						},
					},
				}
			}
			ok = true
		}
	} else if (blk.SessionID == "" || !ok) && pv.Creating.CreatingSession && pv.Creating.CreatingSessionView != nil {
		if proj, hasProj := a.AgentFindProject(pv.Creating.CreatingProjectID); hasProj {
			sess = agentproto.Session{
				ProjectID: proj.ID,
				UserSelection: agentproto.ExecutionProfile{
					ID:     agentproto.ProfileSlotInherit,
					Model:  pv.Creating.CreatingModel,
					Effort: pv.Creating.CreatingEffort,
				},
				RuntimeMode: pv.Creating.CreatingSandbox,
				Status:      "running",
			}
			sv = pv.Creating.CreatingSessionView
			ok = true
		}
	}
	if !ok {
		if len(a.AgentUserProjects()) == 0 {
			a.RenderAgentEmptyPane(c, AgentEmptyPaneArgs{T: t, Tones: tones, P: p, M: m, Tx: tx, Blk: blk, Pv: pv})
			return agentproto.Session{}, nil, false
		}
		if proj, hasProj := a.AgentPaneProject(blk); hasProj {
			a.renderAgentNewSessionPane(c, agentNewSessionPaneArgs{T: t, P: p, Tones: tones, M: m, Tx: tx, Blk: blk, Pv: pv, Proj: proj, PaneW: paneW})
			return agentproto.Session{}, nil, false
		}
		a.RenderAgentEmptyPane(c, AgentEmptyPaneArgs{T: t, Tones: tones, P: p, M: m, Tx: tx, Blk: blk, Pv: pv})
		return agentproto.Session{}, nil, false
	}

	return sess, sv, true
}

func (a *Controller) syncChatPaneScrollLock(c *ui.Context, rc *chatPaneRenderCtx) {
	blk, pv, sv, sess := rc.Blk, rc.Pv, rc.Sv, rc.Sess
	sessionChanged := pv.ScrollAnchor.LastSessionID != sess.ID
	if sessionChanged {
		a.Host.Markdown().CloseInlineVideo()
		pv.ScrollAnchor.LastDisclosureSeq = sv.Disclosures.DisclosureExpandSeq
		pv.ScrollAnchor.HoldScrollFrames = 0
		pv.ScrollAnchor.StreamRevealFrames = 0
		clearAgentDisclosureAnchor(pv)
		pv.Creating.pendingChipLabel = ""
		pv.Creating.pendingChipError = false
		pv.MdLayout.HasChatSelection = false
		pv.ScrollAnchor.ScrollMoving = false
		pv.ScrollAnchor.LastRenderedScrollY = pv.Scroll.Y
		pv.MdLayout.clearTurnHeightCache()
	} else {
		if pv.ScrollAnchor.StreamRevealFrames > 0 {
			pv.ScrollAnchor.StreamRevealFrames--
		}
		if pv.ScrollAnchor.LastDisclosureSeq != sv.Disclosures.DisclosureExpandSeq {
			pv.ScrollAnchor.LastDisclosureSeq = sv.Disclosures.DisclosureExpandSeq
			pv.Creating.PinnedBottom = false
			// Keep the clicked header stationary for about half a second when the
			// disclosure animates. Motion Off is instant, so two frames are enough
			// to settle without blocking the pinned bottom.
			if a.Host.AgentMotionDisabled(c) {
				pv.ScrollAnchor.HoldScrollFrames = 2
			} else {
				pv.ScrollAnchor.HoldScrollFrames = 30
			}
		}
	}
	prevScrollY := pv.Scroll.Y
	if pv != nil && !sessionChanged {
		prevScrollY = pv.ScrollAnchor.LastRenderedScrollY
		pv.ScrollAnchor.ScrollMoving = pv.Scroll.Active() || math.Abs(float64(pv.Scroll.Y-pv.ScrollAnchor.LastRenderedScrollY)) > 0.5
		pv.ScrollAnchor.LastRenderedScrollY = pv.Scroll.Y
	}

	prevMaxY := pv.ScrollAnchor.LastMaxY
	holdingDisclosure := pv.ScrollAnchor.HoldScrollFrames > 0
	pendingArtideckReveal := a.Host.HasPendingInlineArtideckReveal(blk.ID, sess.ID)
	if holdingDisclosure && a.Host.AgentMotionDisabled(c) {
		c.After(time.Millisecond)
	}
	maxYGrewWhilePinned := !holdingDisclosure && !pendingArtideckReveal && pv.Creating.PinnedBottom && pv.Scroll.MaxY > prevMaxY && pv.Scroll.Y >= prevMaxY-1 && pv.Scroll.Y < pv.Scroll.MaxY-1
	if !sessionChanged && !pv.Scroll.Scrolling() && !maxYGrewWhilePinned && !holdingDisclosure && !pendingArtideckReveal {
		if pv.Scroll.MaxY <= 1 {
			pv.Creating.PinnedBottom = true
		} else {
			distFromBottom := pv.Scroll.MaxY - pv.Scroll.Y
			if pv.Creating.PinnedBottom && distFromBottom > 1 {
				pv.Creating.PinnedBottom = false
			} else if !pv.Creating.PinnedBottom && distFromBottom <= 1 {
				pv.Creating.PinnedBottom = true
			}
		}
	}
	followBottom := sessionChanged || pv.ScrollAnchor.LastContentSeq != sv.ContentSeq || maxYGrewWhilePinned
	pv.ScrollAnchor.DisclosureAnimating = false
	pv.Creating.streamingActive = sess.Status == "running" || sv.Status == "running"
	activeWin := a.Host.EnsureLayout().ActiveWindow()
	a.observeMobileStreamHaptics(c, sess.ID, sv, activeWin != nil && activeWin.FocusedBlockID == blk.ID)

	rc.prevMaxY = prevMaxY
	rc.prevScrollY = prevScrollY
	rc.flags.sessionChanged = sessionChanged
	rc.flags.holdingDisclosure = holdingDisclosure
	rc.flags.pendingArtideckReveal = pendingArtideckReveal
	rc.flags.followBottom = followBottom
}

func (a *Controller) renderChatPaneTopStrips(c *ui.Context, rc *chatPaneRenderCtx) {
	p, tones, tx := rc.P, rc.Tones, rc.Tx
	blk, sv, sess, lane := rc.Blk, rc.Sv, rc.Sess, rc.lane
	sidePad, colMaxW := rc.sidePad, rc.ColMaxW
	ownerSID, _ := kit.SplitServerEntityID(sess.ID)
	if (ownerSID == "" || ownerSID == gateway.LocalServerID) && strings.TrimSpace(blk.ServerID) != "" {
		ownerSID = pathfmt.NormalizeServerID(blk.ServerID)
	}
	a.Host.RenderChatHostOfflineStrip(c, ChatHostOfflineStripOpts{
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
	if orc := a.EffectiveSessionOrchestrator(sv, sess); orc != nil && orc.Enabled {
		ui.Row(c.Key("chat-orc-strip-wrap-"+blk.ID)).FillWidth().Justify(ui.Center).
			Padding(8, sidePad+lane.InsetEnd, 2, sidePad+lane.InsetStart).Children(func() {
			ui.Box(c.Key("chat-orc-strip-col-" + blk.ID)).Grow(1).MaxWidth(colMaxW).MinWidth(0).Children(func() {
				viewStatus := ""
				hasItems := false
				if sv != nil {
					viewStatus = sv.Status
					hasItems = len(sv.Items) > 0 || len(sv.Sched.SchedulerEvents) > 0
				}
				a.Host.RenderOrchestratorTopStrip(c, OrchestratorTopStripOpts{
					Palette: p, Tones: tones, Tx: tx, BlockID: blk.ID, SessionID: sess.ID,
					ViewStatus: viewStatus, SessStatus: sess.Status, HasItemsOrEvents: hasItems,
					MessageCount: sess.MessageCount, Orc: orc,
				})
			})
		})
	}
}

func (a *Controller) renderChatPaneTimelineViewport(c *ui.Context, rc *chatPaneRenderCtx) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	blk, pv, sv, sess, lane := rc.Blk, rc.Pv, rc.Sv, rc.Sess, rc.lane
	sidePad, colMaxW := rc.sidePad, rc.ColMaxW
	holdingDisclosure, followBottom := rc.flags.holdingDisclosure, rc.flags.followBottom

	timelineWrap := ui.Box(c.Key("chat-timeline-wrap-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	touchActive := false
	if pv != nil {
		pv.MdLayout.ChatViewportBounds = timelineWrap.Bounds()
		clear(pv.Citations.CitationMessageIDs)
		clear(pv.Citations.CitationMessageElementIDs)
		clear(pv.MdLayout.itemBounds)
		if pv.Scroll.Scrolling() {
			a.ClearCitationSelectionFor(pv)
		}
		if a.Host.UseTouchUI(c) {
			touches := timelineWrap.Touches()
			for _, touch := range touches {
				if touch.Phase != ui.TouchEnded && touch.Phase != ui.TouchCanceled {
					touchActive = true
					break
				}
			}
			if pv.CompFocus.ComposerFocused {
				for _, touch := range touches {
					dx := touch.X - touch.StartX
					dy := touch.Y - touch.StartY
					if dy > 36 && dy > 1.5*max(dx, -dx) {
						pv.CompFocus.touchFocusTracked = false
						a.Host.BlurFocusedInputs(c)
						break
					}
				}
			}
		}
	}
	timelineWrap.Children(func() {
		scroll := ui.Scroll(c.Key("chat-scroll-" + blk.ID)).Fill().TrackScroll(&pv.Scroll)
		a.bindChatPaneScrollViewport(c, scroll, rc)
		effComposerH := pv.ComposerH
		if !a.Host.Viewport().DockedComposer && effComposerH <= 0 {
			effComposerH = 112
		}
		rc.effComposerH = effComposerH
		scroll.Children(func() {
			bottomPad := 24 + effComposerH
			if a.Host.Viewport().DockedComposer {
				if a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen {
					bottomPad = 8
				} else if a.Host.Viewport().KeyboardOpen {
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
					chatCol.Bind(&pv.MdLayout.ChatColHandle)
					pv.MdLayout.ChatColID = chatCol.ID()
					a.attachCitationSelection(c, blk, pv, sess.ID, chatCol)
				}
				chatCol.Children(func() {
					a.renderChatPaneTranscriptBody(c, rc)
				})
			})
		})
		if a.Host.Viewport().DockedComposer {
			kit.RenderMobileTopScrollEdge(c, "chat-top-edge-"+blk.ID, p.Canvas, 18, a.Host.IsDesktopPlatform(), a.Host.Material() == 0)
		}
		followStream := pv.ScrollAnchor.StreamRevealFrames > 0
		if pv.Creating.PinnedBottom && !pv.Scroll.Active() && !touchActive && !holdingDisclosure && !rc.flags.pendingArtideckReveal && !pv.MdLayout.HasChatSelection && (followBottom || followStream) {
			pv.Scroll.Y = math.MaxFloat32
		}
		if pv.ScrollAnchor.DisclosureAnimating && !pv.Creating.PinnedBottom {
			if pv.ScrollAnchor.HoldScrollFrames < 1 {
				pv.ScrollAnchor.HoldScrollFrames = 1
			}
		} else if pv.ScrollAnchor.HoldScrollFrames > 0 {
			pv.ScrollAnchor.HoldScrollFrames--
		}
		pv.ScrollAnchor.LastMaxY = pv.Scroll.MaxY
		pv.ScrollAnchor.LastSessionID = sess.ID
		pv.ScrollAnchor.LastContentSeq = sv.ContentSeq

		showJump := !pv.Creating.PinnedBottom && !holdingDisclosure && pv.Scroll.MaxY > 40 && (pv.Scroll.MaxY-pv.Scroll.Y) > 70
		pendingLabel := a.agentPendingOverlayLabel(c, tx, pv, sess.ID)
		noticeText := ""
		if pendingLabel == "" {
			noticeText = a.AgentActionNoticeActive(c, sess.ID)
		}
		if a.Host.Viewport().DockedComposer {
			a.renderMobileFloatingStatusCluster(c, timelineWrap, mobileFloatingStatusArgs{
				T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, sessID: sess.ID,
				lane: lane, ColMaxW: colMaxW, showJump: showJump,
				pendingLabel: pendingLabel, noticeText: noticeText,
			})
		} else {
			a.renderDesktopChatFloatingPills(c, timelineWrap, rc, showJump, pendingLabel, noticeText)
		}
		a.renderChatPaneViewportOverlays(c, timelineWrap, rc)
	})
}

func (a *Controller) bindChatPaneScrollViewport(c *ui.Context, scroll ui.Element, rc *chatPaneRenderCtx) {
	pv, sv, sess := rc.Pv, rc.Sv, rc.Sess
	prevMaxY := rc.prevMaxY
	sessionChanged, holdingDisclosure := rc.flags.sessionChanged, rc.flags.holdingDisclosure
	if pv != nil {
		if a.Host.UseTouchUI(c) && pv.CompFocus.ComposerFocused {
			if !pv.CompFocus.touchFocusTracked {
				pv.CompFocus.touchFocusAnchorY = pv.Scroll.Y
				pv.CompFocus.touchFocusTracked = true
			} else if pv.Scroll.Scrolling() {
				pv.CompFocus.touchFocusAnchorY = pv.Scroll.Y
			} else if pv.Creating.PinnedBottom || pv.Scroll.MaxY < prevMaxY-0.5 {
				// Shrinking the composer (e.g. deleting draft lines or collapsing
				// the queue deck) reduces scroll.MaxY and clamps scroll.Y downward.
				// Re-anchor instead of treating that layout clamp as a scroll-up blur.
				pv.CompFocus.touchFocusAnchorY = pv.Scroll.Y
			} else if pv.Scroll.Y > pv.CompFocus.touchFocusAnchorY {
				pv.CompFocus.touchFocusAnchorY = pv.Scroll.Y
			} else if pv.Scroll.Y < pv.CompFocus.touchFocusAnchorY-24 {
				pv.CompFocus.touchFocusTracked = false
				a.Host.BlurFocusedInputs(c)
			}
		} else {
			pv.CompFocus.touchFocusTracked = false
		}
	}
	scroll.Draw(func(_ *ui.Painter, r ui.Rect) {
		cc, sc := c, &pv.Scroll
		viewportShrank := pv.ScrollAnchor.LastViewportH > 0 && r.H > 0 && r.H < pv.ScrollAnchor.LastViewportH-1
		if r.H > 0 {
			pv.ScrollAnchor.LastViewportH = r.H
		}
		if prevMaxY > 0 && math.Abs(float64(sc.MaxY-prevMaxY)) > 0.5 {
			// Let already-live turns capture updated LayoutBounds before any new collapse.
			pv.MdLayout.turnCollapseDefer = 1
		}
		pv.ScrollAnchor.LastMaxY = sc.MaxY
		if pv.ScrollAnchor.prependAnchor {
			if !sc.Active() {
				delta := sc.MaxY - pv.ScrollAnchor.prependAnchorMaxY
				pv.ScrollAnchor.prependAnchor = false
				if delta > 0 {
					sc.Y = max(0, min(sc.Y+delta, sc.MaxY))
					cc.Invalidate()
				}
			}
		} else if !sc.Active() && sv.OlderPull.PendingOlder != nil {
			pending := sv.OlderPull.PendingOlder
			sv.OlderPull.PendingOlder = nil
			sessID := sess.ID
			a.Host.PostHubUIUpdate(func() {
				a.ApplyAgentOlderTurns(sessID, *pending)
			})
			cc.Invalidate()
		} else if !sessionChanged && sc.MaxY > 0 && prevMaxY > 0 &&
			!pv.Creating.PinnedBottom && sv.Truncated && !sv.OlderPull.OlderBusy && sv.OlderPull.PendingOlder == nil && !sv.OlderPull.OlderError &&
			!sv.OlderAutoDeferred() && !a.AgentOlderUnsupported(sess.ID, sv) {
			olderPrefetchMargin := max(float32(480), pv.ScrollAnchor.LastViewportH*0.75)
			atTop := sc.Y <= 0.5 && !sc.Active()
			scrollingUpNearTop := !holdingDisclosure &&
				sc.Y <= olderPrefetchMargin &&
				rc.prevScrollY > sc.Y+0.5 &&
				sc.MaxY >= prevMaxY-0.5
			if atTop || scrollingUpNearTop {
				// Prefetch older turns as the user scrolls toward the top (or lands
				// at the top) without mutating Scroll.Y while scrolling is active.
				a.agentLoadOlderSessionWithMode(sess.ID, !atTop)
			}
		}
		if pv.Creating.PinnedBottom && !sc.Active() && !holdingDisclosure && !pv.MdLayout.HasChatSelection && ((sc.MaxY > sc.Y+0.5) || (viewportShrank && sc.MaxY > 0)) {
			sc.Y = sc.MaxY
			pv.ScrollAnchor.LastMaxY = sc.MaxY
			cc.Invalidate()
		} else if !sc.Active() && sc.Y > sc.MaxY+0.5 {
			// When the keyboard dismisses or composer shrinks, viewport height grows
			// and sc.MaxY drops; clamp sc.Y so no empty void lingers below the last turn.
			sc.Y = max(0, sc.MaxY)
			pv.ScrollAnchor.LastMaxY = sc.MaxY
			cc.Invalidate()
		}
	})
	scroll.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		applyAgentDisclosureScrollAnchor(c, pv)
	})
}

func (a *Controller) renderChatPaneTranscriptBody(c *ui.Context, rc *chatPaneRenderCtx) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	blk, pv, sv, sess := rc.Blk, rc.Pv, rc.Sv, rc.Sess
	hasMobileOutbox := rc.flags.hasMobileOutbox
	surf := a.Host.AgentSurfaces(t, p)

	isWfSess := companionui.IsWorkflowSession(sess)
	if sess.IsSubagent() && (len(sv.Items) > 0 || isWfSess) {
		a.Host.Companion().RenderSubagentContextBanner(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
	} else if sess.IsSideChat() && len(sv.Items) > 0 {
		a.Host.Companion().RenderSideChatContextBanner(c, p, kit.AgentTones(tones), tx, blk.ID, sess)
	}
	hasWorkflowScript := false
	for _, it := range sv.Items {
		if it != nil && it.Source == "workflow_script" {
			hasWorkflowScript = true
			break
		}
	}
	if isWfSess && !hasWorkflowScript {
		a.Host.Companion().RenderWorkflowOpeningBlock(c, companionui.WorkflowOpeningBlockArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Session: sess, PaneW: rc.PaneW,
		})
	}
	if sv.Truncated {
		a.renderAgentHistoryEarlierControl(c, sess.ID, sv, tones, p, tx)
	}
	wtSetupSnap := a.Host.WorktreeUI().SetupSnapshot(sess.ID)
	if wtSetupSnap != nil {
		a.Host.WorktreeUI().RenderSetupCard(c, worktreeui.SetupCardArgs{
			Theme: t, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx,
			BlockID: blk.ID, Picker: &pv.WtPicker, Session: sess, Snap: wtSetupSnap,
		})
	}
	if wtSetupSnap == nil && len(sv.Items) == 0 && !isWfSess && !sv.HasVisibleTurnError() && sv.Hydration.RetryNotice == "" && !sv.Truncated && !hasMobileOutbox {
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
	} else if len(sv.Items) == 0 && !sv.HasVisibleTurnError() && sv.Hydration.RetryNotice == "" && !hasMobileOutbox {
		ui.Text(c, tx.AgentEmptySessionReady()).FontSize(13).TextColor(tones.Secondary)
	}

	lastAssistantInterrupted := false
	if pv.MdLayout.seenAnswered == nil {
		pv.MdLayout.seenAnswered = make(map[string]bool, 8)
	} else {
		clear(pv.MdLayout.seenAnswered)
	}
	seenAnswered := pv.MdLayout.seenAnswered
	effectiveActiveTurnID := sv.ActiveTurnID
	if effectiveActiveTurnID == "" && (sess.Status == "running" || sv.Status == "running") && len(sv.Items) > 0 {
		if last := sv.Items[len(sv.Items)-1]; last != nil && last.Kind == "user" && last.Phase != "steer" && last.Optimistic {
			effectiveActiveTurnID = "__pending_turn__"
		}
	}
	displayTurns := sv.CachedDisplayTurnsFor(effectiveActiveTurnID, sess.ResourceProtection)
	a.Host.ReconcileInlineArtideckChoice(blk.ID)
	a.renderChatPaneDisplayTurns(c, rc, displayTurns, effectiveActiveTurnID, seenAnswered, &lastAssistantInterrupted)

	if sv != nil {
		a.Host.Approvals().RenderAnsweredUserInputs(c, p, tones, tx, sv.Disclosures.AnsweredUserInputs, "", seenAnswered)
	}
	a.Host.Outbox().RenderItems(c, t, outboxui.RenderOpts{
		Palette:        p,
		SecondaryColor: tones.Secondary,
		Tx:             tx,
		BlockID:        blk.ID,
		SessionID:      sess.ID,
	})
	a.renderAgentSessionNoticesBar(c, p, tones, surf, tx, sv, sess)
	a.Host.Companion().RenderSideChatWaitingBanner(c, p, tx, blk.ID, sess)

	if sv.Interrupted && !lastAssistantInterrupted {
		renderAgentSystemNotice(c, "turn-interrupted-"+sess.ID, tx.AgentTurnInterrupted(), tones)
	}
	if sv.Hydration.RetryNotice != "" && sv.TurnError == "" {
		a.renderAgentPillNotice(c, p, agentPillNotice{
			key: "turn-retry-" + sess.ID, status: "info", message: formatAgentReconnectNotice(tx, sv), occurrence: sv.LatestTurnID,
		}, nil)
	}
	a.renderAgentTurnErrorBanner(c, tones, p, tx, blk, sess.ID, sv)
	a.RenderAgentClaudePoolCooldownBanner(c, tones, p, tx, blk, pv, sv)
}

const (
	turnVirtLiveUnmeasured uint8 = 0
	turnVirtLiveMeasured   uint8 = 1
	turnVirtCollapsed      uint8 = 2
)

type displayTurnLoopState struct {
	bandTop           float32
	bandBot           float32
	collapseTop       float32
	collapseBot       float32
	estY              float32
	keepEdges         int
	totalTurns        int
	canCollapse       bool
	deferLiveCollapse bool
	estYValid         bool
}

func shouldCollapseDisplayTurn(
	pv *PaneView, sv *SessionView, turn []AgentTurnSegment,
	key string, turnIdx int, st *displayTurnLoopState,
) (float32, bool) {
	if !st.canCollapse || !st.estYValid || turnIdx < st.keepEdges || turnIdx >= st.totalTurns-st.keepEdges {
		return 0, false
	}
	cachedH := pv.MdLayout.TurnHeights[key]
	if cachedH <= 0 || pv.MdLayout.turnHeightSegCounts[key] != len(turn) || !agentDisplayTurnSettled(sv, turn) {
		return 0, false
	}
	switch pv.MdLayout.turnVirtState[key] {
	case turnVirtCollapsed:
		return cachedH, st.estY+cachedH < st.bandTop || st.estY > st.bandBot
	case turnVirtLiveMeasured:
		if st.deferLiveCollapse {
			return 0, false
		}
		return cachedH, st.estY+cachedH < st.collapseTop || st.estY > st.collapseBot
	default:
		// Newly expanded or unmeasured live turns stay mounted until laid out.
		return 0, false
	}
}

func recordLiveDisplayTurnHeight(
	pv *PaneView, key string, segCount int, prevState uint8,
	turnCol ui.Element, st *displayTurnLoopState,
) {
	if pv.MdLayout.TurnHeights == nil {
		n := max(8, st.totalTurns)
		pv.MdLayout.TurnHeights = make(map[string]float32, n)
		pv.MdLayout.turnHeightSegCounts = make(map[string]int, n)
		pv.MdLayout.turnVirtState = make(map[string]uint8, n)
	} else if pv.MdLayout.turnVirtState == nil {
		pv.MdLayout.turnVirtState = make(map[string]uint8, len(pv.MdLayout.TurnHeights))
	}
	if prevState == turnVirtCollapsed {
		// On the expansion frame LayoutBounds still holds no live measurement for turnCol;
		// wait one frame so turnCol settles before updating TurnHeights.
		pv.MdLayout.turnHeightSegCounts[key] = segCount
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		if prevH := pv.MdLayout.TurnHeights[key]; prevH > 0 {
			st.estY += prevH + 26
		} else {
			st.estYValid = false
		}
		return
	}
	bH := turnCol.LayoutBounds().H
	if bH <= 0 {
		bH = turnCol.Bounds().H
	}
	if pv.MdLayout.turnHeightSegCounts[key] != segCount {
		pv.MdLayout.turnHeightSegCounts[key] = segCount
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		if bH > 0 {
			st.estY += bH + 26
		} else if prevH := pv.MdLayout.TurnHeights[key]; prevH > 0 {
			st.estY += prevH + 26
		} else {
			st.estYValid = false
		}
		return
	}
	if bH > 0 {
		pv.MdLayout.TurnHeights[key] = bH
		pv.MdLayout.turnHeightSegCounts[key] = segCount
		pv.MdLayout.turnVirtState[key] = turnVirtLiveMeasured
		st.estY += bH + 26
	} else if prevH := pv.MdLayout.TurnHeights[key]; prevH > 0 {
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		st.estY += prevH + 26
	} else {
		pv.MdLayout.turnVirtState[key] = turnVirtLiveUnmeasured
		st.estYValid = false
	}
}

func (a *Controller) renderChatPaneDisplayTurns(
	c *ui.Context, rc *chatPaneRenderCtx,
	displayTurns [][]AgentTurnSegment, effectiveActiveTurnID string,
	seenAnswered map[string]bool, lastInterruptedPtr *bool,
) {
	blk, pv, sv, sess := rc.Blk, rc.Pv, rc.Sv, rc.Sess
	bottomPad := rc.bottomPad
	sessionChanged, pendingArtideckReveal := rc.flags.sessionChanged, rc.flags.pendingArtideckReveal
	lastAssistantInterrupted := *lastInterruptedPtr
	if len(displayTurns) > 0 {
		if pv.MdLayout.seenTurnKeys == nil {
			pv.MdLayout.seenTurnKeys = make(map[string]int, len(displayTurns))
		} else {
			clear(pv.MdLayout.seenTurnKeys)
		}
		if pv.MdLayout.seenTraceKeys == nil {
			pv.MdLayout.seenTraceKeys = make(map[string]int, len(displayTurns))
		} else {
			clear(pv.MdLayout.seenTraceKeys)
		}
		seenTurnKeys := pv.MdLayout.seenTurnKeys
		seenTraceKeys := pv.MdLayout.seenTraceKeys
		segIdx := 0
		viewH := pv.MdLayout.ChatViewportBounds.H
		if viewH <= 0 {
			viewH = 900
		}
		compactTimeline := !a.Host.IsDesktopPlatform() || a.Host.Viewport().IsCompact()
		overscan := max(float32(480), viewH*0.55)
		collapseMinTurns := 8
		keepEdges := 2
		if compactTimeline {
			overscan = max(float32(420), viewH*0.65)
			collapseMinTurns = 6
			keepEdges = 1
		}
		effectiveScrollY := pv.Scroll.Y
		if effectiveScrollY > pv.ScrollAnchor.LastMaxY {
			effectiveScrollY = pv.ScrollAnchor.LastMaxY
		}
		bandTop := effectiveScrollY - overscan
		bandBot := effectiveScrollY + viewH + overscan
		collapseHysteresis := max(float32(240), viewH*0.25)
		contentChanged := pv.ScrollAnchor.LastContentSeq != sv.ContentSeq
		deferLiveCollapse := pv.MdLayout.turnCollapseDefer > 0 || contentChanged || rc.flags.holdingDisclosure
		if contentChanged || rc.flags.holdingDisclosure {
			pv.MdLayout.turnCollapseDefer = 1
		} else if pv.MdLayout.turnCollapseDefer > 0 {
			pv.MdLayout.turnCollapseDefer--
		}
		loopSt := displayTurnLoopState{
			bandTop:     bandTop,
			bandBot:     bandBot,
			collapseTop: bandTop - collapseHysteresis,
			collapseBot: bandBot + collapseHysteresis,
			estY:        18,
			keepEdges:   keepEdges,
			totalTurns:  len(displayTurns),
			canCollapse: len(displayTurns) > collapseMinTurns &&
				pv.ScrollAnchor.LastMaxY > 0 &&
				!pv.MdLayout.HasChatSelection &&
				pv.Citations.citationPendingReveal == nil &&
				pv.Citations.CitationHighlight.MessageID == "" &&
				!pendingArtideckReveal &&
				!pv.ScrollAnchor.prependAnchor &&
				!sessionChanged,
			deferLiveCollapse: deferLiveCollapse,
			estYValid:         true,
		}
		computeMinimap := pv != nil && !a.Host.UseTouchUI(c)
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
					turnY := loopSt.estY
					if !loopSt.estYValid {
						turnY = float32(turnIdx) * 180
					}
					pv.turnMinimapY = append(pv.turnMinimapY, turnY)
				}
				prevState := pv.MdLayout.turnVirtState[turnGroupKey]
				if cachedH, collapse := shouldCollapseDisplayTurn(pv, sv, turn, turnGroupKey, turnIdx, &loopSt); collapse {
					ui.Box(c.Key("turn-ph-" + turnGroupKey)).FillWidth().Height(cachedH).Shrink(0)
					if pv.MdLayout.turnVirtState == nil {
						pv.MdLayout.turnVirtState = make(map[string]uint8, len(displayTurns))
					}
					pv.MdLayout.turnVirtState[turnGroupKey] = turnVirtCollapsed
					agentAdvanceCollapsedTurnBookkeeping(sv, turn, seenTraceKeys, &segIdx, seenAnswered)
					loopSt.estY += cachedH + 26
					continue
				}
				isLatestTurn := turnIdx == len(displayTurns)-1
				rawTerminalAnswerKey := AgentTerminalAnswerKey(turn)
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
				if latestTurnActive && !latestTurnHasCompletedAnswer && len(displayTurns) >= 2 && !a.Host.Viewport().DockedComposer && pv != nil {
					vh := pv.MdLayout.ChatViewportBounds.H
					if vh <= 0 {
						vh = pv.ScrollAnchor.LastViewportH
					}
					if stageH := vh - bottomPad - 170; stageH > 140 {
						turnCol.MinHeight(stageH)
					}
				}
				turnHovered := !pv.ScrollAnchor.ScrollMoving && turnCol.Hovered()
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
				recordLiveDisplayTurnHeight(pv, turnGroupKey, len(turn), prevState, turnCol, &loopSt)
			}
		})
	}

	*lastInterruptedPtr = lastAssistantInterrupted
}

func (a *Controller) renderChatPaneTurnSegments(
	c *ui.Context, rc *chatPaneRenderCtx, turn []AgentTurnSegment, st *chatTurnSegState,
) {
	t, p, tones, tx := rc.T, rc.P, rc.Tones, rc.Tx
	blk, pv, sv, sess, proj := rc.Blk, rc.Pv, rc.Sv, rc.Sess, rc.Proj
	paneW := rc.PaneW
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
				a.Host.Companion().RenderWorkflowOpeningBlock(c, companionui.WorkflowOpeningBlockArgs{
					Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Session: sess,
					ScriptKey: "wf-script:" + userKey, ScriptText: seg.UserItem.Text, PaneW: paneW,
				})
				continue
			}
			if !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
				userKey := agentchat.ItemKey(seg.UserItem)
				if seg.UserItem.DetailMeta.FreshContext {
					a.renderAgentFreshSessionDivider(c, tones, tx, "fresh-ctx-"+userKey)
				}
				// Sent time, worked time, copy and rollback sit on their own
				// line under the bubble, right-aligned to its trailing edge.
				ui.Column(c.Key("user-turn-" + userKey)).FillWidth().MinWidth(0).
					AlignItems(ui.End).Gap(2).ZIndex(2).PassThrough().Children(func() {
					if strings.TrimSpace(seg.UserItem.DetailMeta.ScheduledTaskID) != "" {
						a.renderAgentScheduledPromptCard(c, ScheduledPromptCardArgs{Tones: tones, P: p, Tx: tx, Sv: sv, BlockID: blk.ID, SessionID: sess.ID, ProjectRoot: proj.RootPath, Item: seg.UserItem, PaneW: paneW})
					} else {
						a.renderAgentUserBubbleBox(c, agentUserBubbleBoxArgs{Tones: tones, P: p, Tx: tx, Sv: sv, BlockID: blk.ID, ProjectRoot: proj.RootPath, Item: seg.UserItem, PaneW: paneW})
					}
					if seg.UserItem.DetailMeta.DetailTruncated {
						a.RenderAgentItemPullStatus(c, AgentItemPullStatusArgs{T: t, P: p, Tones: tones, Tx: tx, SessionID: sess.ID, Sv: sv, Item: seg.UserItem, Key: "user-pull-" + userKey})
					}
					a.renderAgentUserMetaRow(c, agentUserMetaRowArgs{Tones: tones, P: p, Tx: tx, BlockID: blk.ID, Item: seg.UserItem, Sv: sv, turnHovered: turnHovered})
				})
			} else if seg.TurnID != "" && len(sv.OlderPull.TurnOmitted) > 0 && !seenOmittedTurns[seg.TurnID] {
				if seenOmittedTurns == nil {
					seenOmittedTurns = make(map[string]bool, 4)
				}
				seenOmittedTurns[seg.TurnID] = true
				if om := sv.OlderPull.TurnOmitted[seg.TurnID]; om != nil && om.Count > 0 {
					a.renderAgentTurnOmittedControl(c, agentTurnOmittedArgs{SessionID: sess.ID, turnID: seg.TurnID, om: om, Sv: sv, Tones: tones, P: p, Tx: tx})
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
				a.renderAgentTurnOmittedControl(c, agentTurnOmittedArgs{SessionID: sess.ID, turnID: seg.TurnID, om: om, Sv: sv, Tones: tones, P: p, Tx: tx})
			}
		}
		if seg.CompactionItem != nil {
			a.renderAgentCompactionNotice(c, t, p, tones, tx, pv, seg.CompactionItem)
			continue
		}
		if seg.NotificationItem != nil {
			ownerSID, _ := kit.SplitServerEntityID(sess.ID)
			targetBlockID := blk.ID
			a.Host.Companion().RenderNotificationRow(c, companionui.NotificationRowArgs{
				Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
				BlockID: blk.ID, Item: ToCompanionRenderItem(seg.NotificationItem),
				OnOpenSession: func(targetSessionID string) {
					a.BindWorkspaceSession(kit.QualifyServerEntityID(ownerSID, targetSessionID), targetBlockID)
				},
			})
			continue
		}
		traceKey := agentAllocateTraceKey(seg, curIdx, seenTraceKeys)
		traceInfo := sv.cachedTraceSummaryFor(traceKey, seg, effectiveActiveTurnID)
		if traceInfo.AnyTraceRunning {
			pv.Creating.streamingActive = true
		}
		answerReady := agentSegmentAnswerReady(seg.AnswerItem)
		if !traceInfo.Show && !answerReady {
			if seg.AnswerItem != nil {
				pv.Creating.streamingActive = true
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
				a.RenderAgentTurnTrace(c, AgentTimelineTraceCtx{
					T: t, P: p, Tones: tones, Tx: tx, Pv: pv, BlockID: blk.ID,
					Sv: sv, ProjectRoot: proj.RootPath, TraceKey: traceKey,
				}, sess.ID, seg, traceInfo)
			}
			if answerReady {
				lastAssistantInterrupted = seg.AnswerItem.Status == "interrupted"
				ansKey := agentchat.ItemKey(seg.AnswerItem)
				terminalAnswer := terminalAnswerKey != "" && ansKey == terminalAnswerKey
				reserveFooter := terminalAnswer || (rawTerminalAnswerKey != "" && ansKey == rawTerminalAnswerKey)
				a.renderAgentAssistantItem(c, agentAssistantItemArgs{T: t, P: p, Tones: tones, Tx: tx, Pv: pv, BlockID: blk.ID, Sv: sv, ProjectRoot: proj.RootPath, Item: seg.AnswerItem, turnHovered: turnHovered, isLatestTurn: isLatestTurn, terminalAnswer: terminalAnswer, reserveFooter: reserveFooter})
			} else if seg.AnswerItem != nil {
				pv.Creating.streamingActive = true
			}
		})
	}
	if len(turn) > 0 && turn[0].TurnID != "" && len(sv.OlderPull.TurnOmitted) > 0 && !seenOmittedTurns[turn[0].TurnID] {
		if om := sv.OlderPull.TurnOmitted[turn[0].TurnID]; om != nil && om.Count > 0 {
			a.renderAgentTurnOmittedControl(c, agentTurnOmittedArgs{SessionID: sess.ID, turnID: turn[0].TurnID, om: om, Sv: sv, Tones: tones, P: p, Tx: tx})
		}
	}
	*st.segIdx = segIdx
	*st.lastAssistantInterrupted = lastAssistantInterrupted
}
