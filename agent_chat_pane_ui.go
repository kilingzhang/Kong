package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	companionui "kong/internal/ui/chat/companion"
	translationui "kong/internal/ui/chat/translation"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
	"math"
	"strings"
)

func (a *app) renderAgentChatBlock(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, blk *UIBlock, fadeContent bool, paneW float32) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	pv := a.agent.ensurePaneView(blk.ID)
	a.agentScheduleAudioPlaybackRefresh(c, a.agentMotionDisabled(c))

	root := ui.Column(c.Key("chat-root-" + blk.ID)).Grow(1).MinHeight(0).MinWidth(0)
	root.Draw(func(_ *ui.Painter, r ui.Rect) {
		pv.tdLayout.ChatPaneBounds = r
	})

	root.Children(func() {
		if fadeContent {
			_, _, inact, _ := kit.MainSurfaces(a.material, a.wsCtrl().IsDesktopPlatform(), a.prefs.Interface.GlassPanes, a.prefs.Interface.Tint, t, p)
			defer kit.RenderInactivePaneFadeScrim(c, t.Dark, p, inact, a.prefs.Interface.Tint)
		}
		defer a.threadDetails().RenderResidentOverlay(c, threaddetails.ResidentOverlayArgs{Theme: t, Palette: p, Tx: tx, Block: tdBlockRef(blk), PaneW: paneW})
		a.wsCtrl().ReconcilePaneProjectPicker(blk)
		rc := &chatPaneRenderCtx{
			t: t, p: p, m: m, tx: tx, tones: tones,
			blk: blk, pv: pv, paneW: paneW,
		}
		sess, sv, ok := a.resolveChatPaneSessionOrEmpty(c, rc)
		if !ok {
			return
		}
		if sv == nil {
			sv = a.agent.ensureSessionView(sess.ID)
		}
		a.ensurePaneComposerDraftRestored(blk, pv, "")
		if sess.IsHiddenChild() {
			a.companion().RenderCompanionTabStrip(c, companionui.CompanionTabStripArgs{
				Theme: t, Palette: p, Tones: kit.AgentTones(tones), Tx: tx, BlockID: blk.ID, Session: sess,
			})
		}
		if sess.ID != "" && !sv.Hydration.Hydrated && !sv.Hydration.AttachInFlight && a.gwMgr().IsInlineTestGateway() {
			ownerSID, _ := splitServerEntityID(sess.ID)
			if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
				SessionID: sess.ID,
				Hydrate:   true,
			}); err == nil {
				a.applyAgentHydrateResult(hyd)
			}
		}
		proj, _ := a.agentFindProject(sess.ProjectID)
		hasMobileOutbox := len(a.outbox().EntriesForSession(sess.ID)) > 0
		if !sess.IsHiddenChild() && strings.TrimSpace(sess.ActiveNativeThreadID()) == "" && len(sv.Items) == 0 && len(sv.Sched.QueuedTurns) == 0 && !hasMobileOutbox && sess.MessageCount == 0 && sv.TurnError == "" && sv.Hydration.RetryNotice == "" && !sv.Truncated && sess.Status != "running" && a.worktreeUI().SetupSnapshot(sess.ID) == nil {
			pv.scrollAnchor.lastSessionID = sess.ID
			pv.scrollAnchor.lastContentSeq = sv.ContentSeq
			a.renderAgentNewSessionPane(c, agentNewSessionPaneArgs{t: t, p: p, tones: tones, m: m, tx: tx, blk: blk, pv: pv, proj: proj, sess: sess, hasSession: true, paneW: paneW})
			return
		}

		colMaxW := a.agentChatColumnMaxWidth(paneW)
		a.resetTurnHeightCacheIfMetricsChanged(c, pv, colMaxW)
		sidePad := float32(16)
		lane := a.threadDetails().ResolveChatLane(c, tdBlockRef(blk), pv.tdState(), paneW, sidePad, colMaxW)
		rc.sv = sv
		rc.sess = sess
		rc.proj = proj
		rc.lane = lane
		rc.colMaxW = colMaxW
		rc.sidePad = sidePad
		rc.flags = chatPaneRenderFlags{hasMobileOutbox: hasMobileOutbox}
		a.syncChatPaneScrollLock(c, rc)
		a.renderChatPaneTopStrips(c, rc)
		a.renderChatPaneTimelineViewport(c, rc)

		a.renderAgentComposer(c, agentComposerPaneArgs{t: t, p: p, tones: tones, tx: tx, blk: blk, pv: pv, sess: sess, paneW: paneW})
		if pv != nil && !a.viewport.DockedComposer {
			orbH := pv.composerH
			if orbH <= 0 {
				orbH = 112
			}
			a.translation().RenderSideOrb(c, translationui.SideOrbOpts{
				T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary, CardBorder: tones.CardBorder,
				Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, EffEngine: a.effectivePaneEngine(blk, pv),
				Pane: &pv.transUI, BottomOffset: max(float32(158), orbH+14),
			})
		}
	})
}

func (a *app) resetTurnHeightCacheIfMetricsChanged(c *ui.Context, pv *agentPaneView, colMaxW float32) {
	fontSz, lineHt, touchMode := a.contentFontSize(), a.proseLineHeight(), kit.UsesTouchControls(c)
	if !a.wsCtrl().IsDesktopPlatform() {
		touchMode = true
	}
	if math.Abs(float64(colMaxW-pv.mdLayout.turnHeightsW)) > 0.5 ||
		pv.mdLayout.turnHeightsFontSize != fontSz ||
		pv.mdLayout.turnHeightsLineHeight != lineHt ||
		pv.mdLayout.turnHeightsTouch != touchMode {
		clear(pv.mdLayout.turnHeights)
		clear(pv.mdLayout.turnHeightSegCounts)
		pv.mdLayout.turnHeightsW = colMaxW
		pv.mdLayout.turnHeightsFontSize = fontSz
		pv.mdLayout.turnHeightsLineHeight = lineHt
		pv.mdLayout.turnHeightsTouch = touchMode
	}
}

func agentDisplayTurnPreviewLabel(turn []agentTurnSegment) string {
	for _, seg := range turn {
		if seg.UserItem != nil && !isInternalSchedulerHandoffPrompt(seg.UserItem.Text) {
			line := firstSingleLine(seg.UserItem.Text)
			if fb, ok := extensionsui.ParseExtensionEventMessage(seg.UserItem.Text); ok {
				line = firstSingleLine(fb.Summary)
				if line == "" {
					p := strings.TrimSpace(fb.Plugin)
					if p == "" || agentproto.IsArtideckPluginID(p) {
						line = "Artideck"
					} else {
						line = p
					}
				}
			}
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
