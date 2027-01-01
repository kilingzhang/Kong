package chat

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	companionui "kong/internal/ui/chat/companion"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"math"
	"strings"
)

func (a *Controller) RenderAgentChatBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *kit.UIBlock, fadeContent bool, paneW float32) {
	tx := a.Host.Tx(c)
	tones := a.Host.AgentChatTones(t, p)
	pv := a.State.EnsurePaneView(blk.ID)
	a.AgentScheduleAudioPlaybackRefresh(c, a.Host.AgentMotionDisabled(c))

	root := ui.Column(c.Key("chat-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	root.Draw(func(_ *ui.Painter, r ui.Rect) {
		a.Host.SetTDChatPaneBounds(blk.ID, r)
	})

	root.Children(func() {
		back := p.Canvas
		if fadeContent {
			_, _, back, _ = kit.MainSurfaces(a.Host.Material(), a.Host.IsDesktopPlatform(), t, p)
			defer kit.RenderInactivePaneFadeScrim(c, t.Dark, p, back)
		}
		if blk.RoomID == "" && blk.SessionID != "" {
			// The chat on screen became a group: show the group in its place.
			if key := a.chatGroupKey(blk, blk.SessionID); key != "" {
				blk.RoomID = key
				a.Host.InvalidateAllWindows()
			}
		}
		a.showRoomHome(blk)
		if blk.RoomID != "" {
			a.Host.RenderRoomPane(c, RoomPaneOpts{Theme: t, Palette: p, Tx: tx, Block: blk, PaneW: paneW})
			return
		}
		defer a.Host.RenderTDResidentOverlay(c, TDResidentOverlayOpts{Theme: t, Palette: p, Tx: tx, Block: blk, PaneW: paneW})
		a.Host.ReconcilePaneProjectPicker(blk)
		rc := &chatPaneRenderCtx{
			T: t, P: p, Tx: tx, Tones: tones,
			Blk: blk, Pv: pv, PaneW: paneW, back: back,
		}
		sess, sv, ok := a.resolveChatPaneSessionOrEmpty(c, rc)
		if !ok {
			return
		}
		if sv == nil {
			sv = a.State.EnsureSessionView(sess.ID)
		}
		a.ensurePaneComposerDraftRestored(blk, pv, "")
		if a.Host.IsCompanionBlock(blk) {
			a.Host.Companion().RenderCompanionTabStrip(c, companionui.CompanionTabStripArgs{
				Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Session: sess,
			})
		} else if sess.ID != "" {
			a.Host.RenderRoomMemberLine(c, RoomMemberLineOpts{Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, SessionID: sess.ID})
		}
		if sess.ID != "" && !sv.Hydration.Hydrated && !sv.Hydration.AttachInFlight && a.gwMgr.IsInlineTestGateway() {
			ownerSID, _ := kit.SplitServerEntityID(sess.ID)
			if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
				SessionID: sess.ID,
				Hydrate:   true,
			}); err == nil {
				a.ApplyAgentHydrateResult(hyd)
			}
		}
		proj, _ := a.AgentFindProject(sess.ProjectID)
		hasMobileOutbox := len(a.Host.Outbox().EntriesForSession(sess.ID)) > 0
		// A bot chat never shows the new session hero: its empty state offers
		// things to ask instead.
		if !sess.IsHiddenChild() && !sess.IsBotChat() && strings.TrimSpace(sess.ActiveNativeThreadID()) == "" && len(sv.Items) == 0 && len(sv.Sched.QueuedTurns) == 0 && len(sv.Sched.PendingSystemEvents) == 0 && !hasMobileOutbox && sess.MessageCount == 0 && sv.TurnError == "" && sv.Hydration.RetryNotice == "" && !sv.Truncated && sess.Status != "running" && a.Host.WorktreeUI().SetupSnapshot(sess.ID) == nil && !a.startedFlow(sess) {
			if pv.ScrollAnchor.PinnedTopSessionID != "" && pv.ScrollAnchor.PinnedTopSessionID != sess.ID {
				clearChatPanePinTop(pv)
			}
			pv.ScrollAnchor.LastSessionID = sess.ID
			pv.ScrollAnchor.LastContentSeq = sv.ContentSeq
			a.renderAgentNewSessionPane(c, agentNewSessionPaneArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Proj: proj, Sess: sess, hasSession: true, PaneW: paneW})
			return
		}

		colMaxW := a.chatColumnMaxWidth(sess, paneW)
		sidePad := float32(16)
		lane := a.Host.ResolveTDChatLane(c, blk, paneW, sidePad, colMaxW)
		rf := &pv.MdLayout.ResizeFreeze
		if kit.WorkspaceResizeMoving(c) {
			if !rf.frozen {
				if curColW := pv.MdLayout.ChatColHandle.Bounds(c).W; curColW > 1 {
					*rf = chatResizeFreeze{
						frozen:        true,
						frozenColW:    curColW,
						frozenColMaxW: colMaxW,
						frozenPaneW:   paneW,
						frozenLane:    lane,
					}
				}
			}
		} else {
			rf.frozen = false
		}
		transcriptColMaxW, transcriptPaneW, transcriptLane := colMaxW, paneW, lane
		if rf.frozen {
			transcriptColMaxW = rf.frozenColMaxW
			transcriptPaneW = rf.frozenPaneW
			transcriptLane = rf.frozenLane
		}
		a.noteTurnMetrics(c, pv, sess.ID, sv, transcriptColMaxW)
		rc.Sv = sv
		rc.Sess = sess
		rc.Proj = proj
		rc.lane = transcriptLane
		rc.PaneW = transcriptPaneW
		rc.livePaneW = paneW
		rc.ColMaxW = transcriptColMaxW
		rc.sidePad = sidePad
		rc.flags = chatPaneRenderFlags{hasMobileOutbox: hasMobileOutbox}
		a.syncChatPaneScrollLock(c, rc)
		a.renderChatPaneTopStrips(c, rc)
		a.renderChatPaneTimelineViewport(c, rc)

		if (sess.IsCreation() || proj.IsCreation()) && !a.creationEnabledForProject(sess.ProjectID) && !sess.HasActiveWork() {
			a.RenderAgentNoticeBanner(c, p, "creation-disabled-"+sess.ID, "info", tx.CreationModeDisabled())
			return
		}
		a.RenderAgentComposer(c, AgentComposerPaneArgs{T: t, P: p, Tones: tones, Tx: tx, Blk: blk, Pv: pv, Sess: sess, PaneW: paneW})
		if pv != nil && !a.Host.Viewport().DockedComposer {
			orbH := pv.ComposerH
			if orbH <= 0 {
				orbH = 112
			}
			a.Host.Translation().RenderSideOrb(c, translationui.SideOrbOpts{
				T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBorder: tones.CardBorder,
				Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, EffEngine: a.effectivePaneEngine(blk, pv),
				Pane: &pv.TransUI, BottomOffset: max(float32(158), orbH+14),
				HasMessages: (sv != nil && len(sv.Items) > 0) || sess.MessageCount > 0,
			})
		}
	})
}

func (a *Controller) turnHeightsTranslationSig(sessionID string) uint8 {
	if a == nil || a.prefs == nil {
		return 0
	}
	tp := a.Host.Translation().PrefsForSession(sessionID)
	var sig uint8
	if tp.Enabled {
		sig |= 1 << 0
	}
	if tp.LearningEnabled {
		sig |= 1 << 1
	}
	if tp.LearningExpanded {
		sig |= 1 << 2
	}
	switch tp.ReadingMode {
	case prefs.TranslationModeChinese:
		sig |= 1 << 3
	case prefs.TranslationModeEnglish:
		sig |= 2 << 3
	}
	return sig
}

func (a *Controller) noteTurnMetrics(c *ui.Context, pv *PaneView, sessionID string, sv *SessionView, colMaxW float32) {
	fontSz, lineHt, touchMode := a.Host.ContentFontSize(), a.Host.ProseLineHeight(), kit.UsesTouchControls(c)
	if !a.Host.IsDesktopPlatform() {
		touchMode = true
	}
	transSig := a.turnHeightsTranslationSig(sessionID)
	key := pv.MdLayout.turnHeightKey
	if math.Abs(float64(colMaxW-key.colW)) > 0.5 ||
		key.fontSize != fontSz ||
		key.lineHeight != lineHt ||
		key.transSig != transSig ||
		key.touch != touchMode {
		// The turns off screen keep the height they had, as a guess: measuring
		// them again takes drawing all of them.
		if sv != nil {
			clear(sv.Disclosures.UserMsgMeasured)
			clear(sv.Disclosures.UserMsgOverflow)
		}
		pv.MdLayout.turnHeightKey = paneTurnHeightKey{
			colW: colMaxW, fontSize: fontSz, lineHeight: lineHt, transSig: transSig, touch: touchMode,
		}
	}
}

func AgentDisplayTurnPreviewLabel(turn []AgentTurnSegment) string {
	for _, seg := range turn {
		if seg.UserItem != nil && !IsInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
			line := FirstSingleLine(citation.PromptDisplayText(seg.UserItem.Text))
			if line == "" {
				continue
			}
			runes := []rune(line)
			if len(runes) > 42 {
				return string(runes[:42]) + "…"
			}
			return line
		}
	}
	return ""
}
