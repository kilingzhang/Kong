package main

import (
	"context"
	chat "kong/internal/ui/chat"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/client/previewfs"
	"kong/internal/kongrpc"
	approvalsui "kong/internal/ui/chat/approvals"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/chat/gitpanel"
	outboxui "kong/internal/ui/chat/outbox"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/locales"
)

func (a *app) wireInspector() *wireinspector.Controller {
	if a != nil && a.subsystems.wireInspector == nil {
		a.subsystems.wireInspector = wireinspector.New(&wireInspectorHost{a: a})
	}
	if a == nil {
		return wireinspector.New(nil)
	}
	return a.subsystems.wireInspector
}

// findWireInspectorBlockInWindow returns an existing blockKindWireInspector owned by sessionID in win.
func (a *app) findWireInspectorBlockInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	if win == nil || sessionID == "" {
		return nil
	}
	wl := a.wsCtrl().EnsureLayout()
	var ids []string
	for _, layer := range win.Layers {
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
	}
	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindWireInspector &&
			(blk.OwnerSessionID == sessionID || blk.SessionID == sessionID) {
			return blk
		}
	}
	return nil
}

// hasWireInspectorSurfaceInWindow reports whether win has a visible Right Panel
// whose active tab is a Wire Inspector surface for sessionID.
func (a *app) hasWireInspectorSurfaceInWindow(win *WorkspaceWindow, sessionID string) bool {
	if win == nil || sessionID == "" || a.layout == nil || a.wsCtrl().RightPanels == nil {
		return false
	}
	wl := a.layout
	for _, layer := range win.Layers {
		if layer == nil || layer.Minimized {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			blk := wl.Blocks[id]
			if blk == nil || blk.Kind != blockKindRightPanel {
				continue
			}
			rp := a.wsCtrl().RightPanels[blk.ID]
			if rp == nil || rp.ActiveSurfaceID == "" {
				continue
			}
			for _, s := range rp.Surfaces {
				if s.ID != rp.ActiveSurfaceID || s.Kind != rpKindWire || s.SubBlockID == "" {
					continue
				}
				if subBlk := wl.Blocks[s.SubBlockID]; subBlk != nil &&
					(subBlk.OwnerSessionID == sessionID || subBlk.SessionID == sessionID) {
					return true
				}
			}
		}
	}
	return false
}

// isWireInspectorOpenForSession reports whether any open window currently hosts a wire inspector pane for sessionID.
func (a *app) isWireInspectorOpenForSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" || a.layout == nil {
		return false
	}
	for _, win := range a.layout.Windows {
		if a.findWireInspectorBlockInWindow(win, sessionID) != nil || a.hasWireInspectorSurfaceInWindow(win, sessionID) {
			return true
		}
	}
	return false
}

// isContextPopoverOpenForSession reports whether any chat pane hosting sessionID currently has the context popover open.
func (a *app) isContextPopoverOpenForSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" || a.layout == nil || a.chatCtrl().State.Panes == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
			if pv := a.chatCtrl().State.Panes[blk.ID]; pv != nil && pv.ReqDeck.ContextPopoverOpen {
				return true
			}
		}
	}
	return false
}

func (a *app) closeWireInspectorBlock(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindWireInspector {
		return
	}
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	if sessID != "" {
		a.wireInspector().CloseSession(sessID)
	}
}

type wireInspectorHost struct {
	a *app
}

func (h *wireInspectorHost) Tx(c *ui.Context) locales.Messages {
	return h.a.tx(c)
}

func (h *wireInspectorHost) MonoFontFamily() string {
	return h.a.monoFontFamily()
}

func (h *wireInspectorHost) MotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}

func (h *wireInspectorHost) SessionEngine(sessionID string) (string, bool) {
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	if !ok {
		return "", false
	}
	return sess.EffectiveEngine(), true
}

func (h *wireInspectorHost) IsWireInspectorOpenForSession(sessionID string) bool {
	return h.a.isWireInspectorOpenForSession(sessionID)
}

func (h *wireInspectorHost) IsContextPopoverOpenForSession(sessionID string) bool {
	return h.a.isContextPopoverOpenForSession(sessionID)
}

func (h *wireInspectorHost) IsRuntimeReady() bool {
	return h.a.winLifecycle.runtimeReady
}

func (h *wireInspectorHost) HasControlBackendForSession(sessionID string) bool {
	ownerSID, _ := splitServerEntityID(sessionID)
	return h.a.gwMgr().HasControlBackendFor(ownerSID)
}

func (h *wireInspectorHost) ServerGenForSession(sessionID string) uint64 {
	ownerSID, _ := splitServerEntityID(sessionID)
	return h.a.gwMgr().ServerGenFor(ownerSID)
}

func (h *wireInspectorHost) CallWireTrace(ctx context.Context, sessionID string, afterOffset int64, limit int) (agentproto.CodexWireTraceSnapshot, error) {
	ownerSID, _ := splitServerEntityID(sessionID)
	var res agentproto.CodexWireTraceSnapshot
	_, err := h.a.gwMgr().CallAgentRPC(ctx, ownerSID, "agent.session.wire_trace", map[string]any{
		"session_id":   sessionID,
		"after_offset": afterOffset,
		"limit":        limit,
	}, &res)
	return res, err
}

func (h *wireInspectorHost) CallWireTraceTurn(ctx context.Context, sessionID string, turnIndex int) (agentproto.CodexWireTurnDetailResult, error) {
	ownerSID, _ := splitServerEntityID(sessionID)
	var res agentproto.CodexWireTurnDetailResult
	_, err := h.a.gwMgr().CallAgentRPC(ctx, ownerSID, "agent.session.wire_trace_turn", map[string]any{
		"session_id": sessionID,
		"turn_index": turnIndex,
	}, &res)
	return res, err
}

func (h *wireInspectorHost) RunAsyncRPC(fn func()) {
	h.a.gwMgr().RunAgentRPC(fn)
}

func (h *wireInspectorHost) InvalidateAllWindows() {
	h.a.invalidateAllWindows()
}

func (h *wireInspectorHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}

func (h *wireInspectorHost) AttachSelectable(c *ui.Context, blockID string, src kit.TextSelectionSource, el ui.Element) {
	h.a.chatCtrl().AttachPanelSelectable(c, blockID, src, el)
}

func (h *wireInspectorHost) IsRightPanelSubBlock(blockID string) bool {
	return h.a.wsCtrl().RightPanelOwningSubBlock(blockID) != ""
}

func (h *wireInspectorHost) RenderSelectionOverlay(c *ui.Context, root ui.Element, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID, surfaceKey string) {
	if h.a.layout == nil {
		return
	}
	blk := h.a.layout.Blocks[blockID]
	if blk == nil {
		return
	}
	h.a.chatCtrl().RenderPanelSelectionOverlay(c, root, chat.PanelSelectionOverlayArgs{
		T: t, P: p, Tones: h.a.agentChatTones(t, p), Tx: tx, Blk: blk, SurfaceKey: surfaceKey,
	})
}

func (a *app) gitPanel() *gitpanel.Controller {
	if a != nil && a.subsystems.gitPanel == nil {
		a.subsystems.gitPanel = gitpanel.New(&gitPanelHost{a: a})
	}
	if a == nil {
		return gitpanel.New(nil)
	}
	return a.subsystems.gitPanel
}

type gitPanelHost struct {
	a *app
}

func (h *gitPanelHost) ResolveTarget(blockID string) (serverID, rootPath, baseRef string, ok bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil || blk.Kind != blockKindGitChanges {
		return "", "", "", false
	}
	if win := wl.WindowContainingBlock(blk.ID); win != nil {
		if owner := h.a.wsCtrl().OwningChatBlockInWindow(win, blk); owner != nil {
			sid, root, proj, hasProj := h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(owner)
			if hasProj && proj.ID != "" {
				blk.ProjectID = proj.ID
			}
			blk.ServerID = sid
			return sid, root, blk.GitChangesBaseRef, true
		}
	}
	sid, root, _, _ := h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
	return sid, root, blk.GitChangesBaseRef, true
}

func (h *gitPanelHost) SetBlockBaseRef(blockID, baseRef string) {
	if h.a.layout != nil {
		if blk := h.a.layout.Blocks[blockID]; blk != nil {
			blk.GitChangesBaseRef = baseRef
		}
	}
}

func (h *gitPanelHost) BlockFileListHeight(blockID string) float32 {
	if h.a.layout != nil {
		if blk := h.a.layout.Blocks[blockID]; blk != nil {
			return blk.GitChangesFileListHeight
		}
	}
	return 0
}

func (h *gitPanelHost) SetBlockFileListHeight(blockID string, height float32) {
	if h.a.layout != nil {
		if blk := h.a.layout.Blocks[blockID]; blk != nil {
			blk.GitChangesFileListHeight = height
		}
	}
}

func (h *gitPanelHost) BlockLastHeight(blockID string) float32 {
	if h.a.layout != nil {
		if blk := h.a.layout.Blocks[blockID]; blk != nil {
			return blk.LastBounds.H
		}
	}
	return 0
}

func (h *gitPanelHost) NormalizeServerID(serverID string) string {
	return normalizeServerID(serverID)
}

func (h *gitPanelHost) GitSummary(serverID, rootPath, baseRef string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return h.a.chatCtrl().AgentGitSummaryForServer(serverID, rootPath, baseRef, force)
}

func (h *gitPanelHost) FetchBranches(serverID, rootPath string, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	h.a.chatCtrl().FetchGitBranchesForServer(serverID, rootPath, onDone)
}

func (h *gitPanelHost) FetchDiff(serverID string, in kongrpc.FSGitDiffInput, onDone func(kongrpc.FSGitDiffOutput, error)) {
	h.a.chatCtrl().FetchGitDiffForServer(serverID, in, onDone)
}

func (h *gitPanelHost) InvalidateAllWindows() {
	h.a.invalidateAllWindows()
}

func (h *gitPanelHost) Tx(c *ui.Context) locales.Messages {
	return h.a.tx(c)
}

func (h *gitPanelHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}

func (h *gitPanelHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}

func (h *gitPanelHost) CardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) gitpanel.CardPalette {
	ct := h.a.agentCardColors(t, p, tones)
	return gitpanel.CardPalette{
		HeaderBg: ct.HeaderBg,
		Sep:      ct.Sep,
		AddBg:    ct.AddBg,
		DelBg:    ct.DelBg,
		HunkBg:   ct.HunkBg,
	}
}

func (h *gitPanelHost) MotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}

func (h *gitPanelHost) DisclosureAnim() ui.Animation {
	return h.a.agentDisclosureAnim()
}

func (h *gitPanelHost) AnimateProgress(el ui.Element, key string, open bool, c *ui.Context) float32 {
	return h.a.agentProgress(el, key, open, c)
}

func (h *gitPanelHost) UseTouchUI(c *ui.Context) bool {
	return h.a.wsCtrl().UseTouchUI(c)
}

func (h *gitPanelHost) TouchControlSize(c *ui.Context, standard float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, standard)
}

func (h *gitPanelHost) TouchHapticSelection(c *ui.Context) {
	h.a.wsCtrl().TouchHapticSelection(c)
}

func (h *gitPanelHost) TouchHapticLight(c *ui.Context) {
	h.a.wsCtrl().TouchHapticLight(c)
}

func (h *gitPanelHost) MonoFontFamily() string {
	return h.a.monoFontFamily()
}

func (h *gitPanelHost) ScaledCardMonoFont(base float32) float32 {
	return h.a.scaledCardMonoFont(base)
}

func (h *gitPanelHost) DockedComposerBottomInset() float32 {
	if h.a.viewport.DockedComposer && !h.a.viewport.KeyboardOpen && h.a.viewport.HWBottom > 0 {
		return h.a.viewport.HWBottom
	}
	return 0
}

func (h *gitPanelHost) IsRightPanelSubBlock(blockID string) bool {
	return h.a.wsCtrl().RightPanelOwningSubBlock(blockID) != ""
}

func (h *gitPanelHost) AttachSelectable(c *ui.Context, blockID string, src kit.TextSelectionSource, el ui.Element) {
	h.a.chatCtrl().AttachPanelSelectable(c, blockID, src, el)
}

func (h *gitPanelHost) RenderSelectionOverlay(c *ui.Context, root ui.Element, args gitpanel.SelectionOverlayArgs) {
	if h.a.layout == nil {
		return
	}
	blk := h.a.layout.Blocks[args.BlockID]
	if blk == nil {
		return
	}
	h.a.chatCtrl().RenderPanelSelectionOverlay(c, root, chat.PanelSelectionOverlayArgs{
		T: args.Theme, P: args.Palette, Tones: args.Tones, Tx: args.Tx, Blk: blk, SurfaceKey: args.SurfaceKey,
	})
}

func (h *gitPanelHost) RenderSummaryActionButton(c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec, tx locales.Messages, blockID string, disableMotion bool) {
	wl := h.a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil {
		return
	}
	var ownerChat *UIBlock
	if win := wl.WindowContainingBlock(blk.ID); win != nil {
		ownerChat = h.a.wsCtrl().OwningChatBlockInWindow(win, blk)
		if ownerChat == nil {
			ownerChat = h.a.chatCtrl().PrimaryChatBlockInWindow(win)
		}
	}
	if ownerChat == nil {
		return
	}
	actMode := prefs.NormalizeDefaultGitAction(h.a.prefs.Interface.DefaultGitAction)
	site := ""
	if gp := h.a.gitPanel().Pane(blockID); gp != nil {
		site = gp.Summary.CodeHost
	}
	actLabel := threaddetails.GitActionLabel(tx, actMode, site)
	actBtn := kit.AgentReqGhostButton(c, kit.AgentReqButtonOpts{
		Palette: p, Surface: surf,
		Key: "changes-commit-" + blk.ID, Label: actLabel,
		DisableMotion: disableMotion,
		OnClick: func() {
			h.a.threadDetails().OpenWorkspaceGitAction(c, ownerChat.ID, actMode)
		},
	})
	actBtn.Padding(0, 8).Background(p.AccentContainer).Children(func() {
		ui.Text(c, actLabel).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).SingleLine()
	})
}

func (h *gitPanelHost) OpenFilePreview(blockID, serverID, rootPath, relPath string) {
	wl := h.a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[blockID]
	anchorID := blockID
	if blk != nil {
		if win := wl.WindowContainingBlock(blk.ID); win != nil {
			if owner := h.a.wsCtrl().OwningChatBlockInWindow(win, blk); owner != nil {
				anchorID = owner.ID
			}
		}
	}
	fullPath := filepath.Join(rootPath, filepath.FromSlash(relPath))
	h.a.explorer().OpenFilePreviewFromBlock(anchorID, rootPath, kit.FilePreviewTarget{
		Path:     fullPath,
		ServerID: serverID,
	})
}

func (h *gitPanelHost) AttachFileMenu(c *ui.Context, p kit.Palette, row ui.Element, key, serverID, rootPath, relPath string) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, row, key, kit.RemotePathBase(relPath), func() []kit.ActionSheetItem {
		return h.a.otherFileSaveItems(serverID, previewfs.JoinRemotePath(rootPath, relPath))
	})
}

func (h *gitPanelHost) RenderMobileTopScrollEdge(c *ui.Context, key string, bg ui.Color, height float32) {
	kit.RenderMobileTopScrollEdge(c, key, bg, height, h.a.wsCtrl().IsDesktopPlatform(), h.a.material == 0)
}

func (h *gitPanelHost) TouchHapticSuccess(c *ui.Context) { h.a.wsCtrl().TouchHapticSuccess(c) }
func (h *gitPanelHost) Msg() locales.Messages            { return h.a.msg() }
func (h *gitPanelHost) Viewport() kit.ViewportProfile    { return h.a.viewport }

func (h *gitPanelHost) SendReviewCommentsToAgent(c *ui.Context, blockID, formattedText string) bool {
	if h.a == nil || blockID == "" || formattedText == "" {
		return false
	}
	wl := h.a.wsCtrl().EnsureLayout()
	blk := wl.Blocks[blockID]
	if blk == nil {
		return false
	}
	var targetChat *UIBlock
	if win := wl.WindowContainingBlock(blk.ID); win != nil {
		targetChat = h.a.wsCtrl().OwningChatBlockInWindow(win, blk)
		if targetChat == nil {
			targetChat = h.a.chatCtrl().PrimaryChatBlockInWindow(win)
		}
	}
	if targetChat == nil {
		if wb := h.a.wsCtrl().WorkbenchContainingBlock(blk.ID); wb != nil {
			if chatID := h.a.wsCtrl().SummonWorkbenchChat(wb.Key); chatID != "" {
				targetChat = wl.Blocks[chatID]
			}
		}
	}
	if targetChat == nil {
		for _, cand := range wl.Blocks {
			if cand != nil && cand.Kind == blockKindAgentChat {
				targetChat = cand
				break
			}
		}
	}
	if targetChat == nil {
		h.a.shell().QueueToast("error", h.a.msg().GitReviewSendToAgent(), h.a.msg().WireInspectorEmptyNoThread())
		return false
	}
	pv := h.a.chatCtrl().State.EnsurePaneView(targetChat.ID)
	if strings.TrimSpace(pv.Draft) == "" {
		pv.Draft = formattedText
	} else {
		pv.Draft = strings.TrimRight(pv.Draft, "\n") + "\n\n" + formattedText
	}
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: math.MaxInt, Text: pv.Draft}
	pv.CompFocus.ComposerFocused = true
	pv.CompFocus.ComposerFocusBind = true
	if win := wl.WindowContainingBlock(targetChat.ID); win != nil {
		win.FocusedBlockID = targetChat.ID
	}
	h.a.wsCtrl().EnterPhoneThreadView()
	h.a.wsCtrl().TouchHapticSuccess(c)
	h.a.invalidateAllWindows()
	return true
}

func (h *gitPanelHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts gitpanel.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key:              opts.Key,
		Sheet:            opts.Sheet,
		Open:             opts.Open,
		OnDismiss:        opts.OnDismiss,
		BaseAlpha:        opts.BaseAlpha,
		BorderColor:      opts.BorderColor,
		DragHeaderHeight: opts.DragHeaderHeight,
		TrackUnderlay:    opts.TrackUnderlay,
	})
}

func (a *app) outbox() *outboxui.Controller {
	if a != nil && a.subsystems.outbox == nil {
		a.subsystems.outbox = outboxui.NewController(&outboxHost{a: a})
	}
	if a == nil {
		return outboxui.NewController(nil)
	}
	return a.subsystems.outbox
}

type outboxHost struct {
	a *app
}

func (h *outboxHost) IsDesktopPlatform() bool     { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *outboxHost) RuntimeReady() bool          { return h.a.winLifecycle.runtimeReady }
func (h *outboxHost) AgentStateDir() string       { return h.a.chatCtrl().AgentStateDir() }
func (h *outboxHost) ActiveGatewayHostID() string { return h.a.gwMgr().ActiveIngressHostID() }
func (h *outboxHost) MatchesGatewayHostID(saved string) bool {
	return h.a.gwMgr().MatchesIngressHostID(saved)
}
func (h *outboxHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *outboxHost) BumpSessionContentSeq(sessionID string) {
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil {
		sv.ContentSeq++
	}
}
func (h *outboxHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *outboxHost) RestoreDraftToBlock(blockID, prompt string, atts []string, media []agentproto.MediaInput, skills []agentproto.SkillInput, mentions []agentproto.MentionInput) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		chat.RestoreAgentFailedDraft(pv, prompt, atts, media, skills, mentions)
		pv.CompFocus.ComposerFocused = true
		pv.CompFocus.ComposerFocusBind = true
	}
}
func (h *outboxHost) DispatchEntry(entry outboxui.Entry, onResult func(error)) {
	dispatchOutbox := func(sendPrompt string) {
		sel := h.a.chatCtrl().AgentResolveDeferredTurnSelection(entry.SessionID, entry.BlockID, chat.AgentDeferredSelection{
			Engine:      entry.Engine,
			Model:       entry.Model,
			Effort:      entry.Effort,
			SandboxMode: entry.SandboxMode,
			ServiceTier: entry.ServiceTier,
		})
		h.a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
			SessionID:       entry.SessionID,
			BlockID:         entry.BlockID,
			Prompt:          sendPrompt,
			ClientMessageID: entry.ClientMessageID,
			Engine:          sel.Engine,
			Model:           sel.Model,
			Effort:          sel.Effort,
			SandboxMode:     sel.SandboxMode,
			ServiceTier:     sel.ServiceTier,
			Attachments:     entry.Attachments,
			Media:           entry.Media,
			Skills:          entry.Skills,
			Mentions:        entry.Mentions,
			PreserveDraft:   true,
			SkipTranslation: entry.SkipTranslation,
			OnStart:         onResult,
		})
	}
	if !entry.SkipTranslation && h.a.translation().EnabledFor(entry.SessionID, entry.Engine) {
		run := func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			res, err := h.a.translation().RunBeforeSend(ctx, translationui.BeforeSendInput{
				ServerID:  entry.ServerID,
				SessionID: entry.SessionID,
				Engine:    entry.Engine,
				Prompt:    entry.Prompt,
			})
			h.a.translation().PostUIUpdate(func() {
				if err != nil {
					onResult(err)
					return
				}
				h.a.translation().RecordPendingUser(entry.SessionID, entry.BlockID, res.SentPrompt, res.UserOverlay, res.ExtraContext)
				dispatchOutbox(res.SentPrompt)
			})
		}
		if h.a.winLifecycle.runtimeReady {
			go run()
		} else {
			run()
		}
		return
	}
	dispatchOutbox(entry.Prompt)
}
func (h *outboxHost) DeliveredClientMessage(sessionID, clientMessageID string) bool {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	return sv != nil && sv.HasDeliveredClientMessage(clientMessageID)
}
func (h *outboxHost) TranslationEnabledFor(sessionID, engine string) bool {
	return h.a.translation().EnabledFor(sessionID, engine)
}
func (h *outboxHost) IsTranslationError(err error) bool { return translationui.IsSendError(err) }
func (h *outboxHost) FormatError(err error) string      { return h.a.gwMgr().FormatAppError(err) }
func (h *outboxHost) ContentFontSize() float32          { return h.a.contentFontSize() }
func (h *outboxHost) ProseLineHeight() float32          { return h.a.proseLineHeight() }
func (h *outboxHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *outboxHost) TouchControlSize(c *ui.Context, minPx float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, minPx)
}
func (h *outboxHost) TouchHapticLight(c *ui.Context)     { h.a.wsCtrl().TouchHapticLight(c) }
func (h *outboxHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *outboxHost) IsAudioPath(path string) bool       { return chat.AgentIsAudioPath(path) }
func (h *outboxHost) FileIcon(path string) kit.IconRef   { return chat.AgentComposerFileIcon(path) }
func (h *outboxHost) OptimisticMediaLabel(trimmed string, media []agentproto.MediaInput, atts []string) string {
	return chat.AgentOptimisticMediaLabel(trimmed, media, atts)
}

func (a *app) approvals() *approvalsui.Controller {
	if a != nil && a.subsystems.approvals == nil {
		a.subsystems.approvals = approvalsui.New(&approvalsHost{a: a})
	}
	if a == nil {
		return approvalsui.New(nil)
	}
	return a.subsystems.approvals
}

type approvalsHost struct {
	a *app
}

func (h *approvalsHost) Messages(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *approvalsHost) Viewport() kit.ViewportProfile           { return h.a.viewport }
func toChatMarkdownStyle(style approvalsui.AgentMarkdownStyle) chat.AgentMarkdownStyle {
	switch style {
	case approvalsui.AgentMarkdownPreviewStyle:
		return chat.AgentMarkdownPreviewStyle
	case approvalsui.AgentMarkdownCardStyle:
		return chat.AgentMarkdownCardStyle
	default:
		return chat.AgentMarkdownChatStyle
	}
}

func (h *approvalsHost) RenderAgentMarkdown(c *ui.Context, opts approvalsui.AgentMarkdownOpts) ui.Element {
	return h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
		BlockID: opts.BlockID, Tx: h.a.tx(c),
		Source: opts.Source, Style: toChatMarkdownStyle(opts.Style),
		Tone: opts.Tone, ToneOverride: opts.ToneOverride,
		MaxLines: opts.MaxLines, Streaming: opts.Streaming,
	})
}
func (h *approvalsHost) TranslationPrefsForSession(sessionID string) (bool, string) {
	if h == nil || h.a == nil {
		return false, ""
	}
	tp := h.a.translation().PrefsForSession(sessionID)
	return tp.Enabled, tp.ReadingMode
}
func (h *approvalsHost) RequestPendingRequestTranslation(sessionID string, req agentproto.PendingRequest, force bool) {
	if h == nil || h.a == nil {
		return
	}
	h.a.translation().RequestPendingRequestTranslation(sessionID, req, force)
}
func (h *approvalsHost) RequestAnsweredInputTranslation(sessionID, requestID string, rec approvalsui.AnsweredUserInput, force bool) {
	if h == nil || h.a == nil {
		return
	}
	var atMs int64
	if !rec.At.IsZero() {
		atMs = rec.At.UnixMilli()
	}
	h.a.translation().RequestAnsweredInputTranslation(sessionID, requestID, agentproto.AnsweredInputRecord{
		ID:        requestID,
		TurnID:    rec.TurnID,
		ItemID:    rec.ItemID,
		AtMs:      atMs,
		Questions: rec.Questions,
		Answers:   rec.Answers,
	}, force)
}
func (h *approvalsHost) RenderBilingualRailBlock(c *ui.Context, opts approvalsui.BilingualRailBlockOpts) {
	if h == nil || h.a == nil || strings.TrimSpace(opts.ZhMarkdown) == "" {
		return
	}
	tx := h.a.tx(c)
	mdOpts := h.a.chatCtrl().AgentMarkdownOptions(
		c, opts.Theme, nil, opts.BlockID, h.PaneProjectRoot(opts.BlockID), tx, toChatMarkdownStyle(opts.Style),
	)
	h.a.translation().RenderTranslatedText(c, translationui.ReplyOpts{
		T:         opts.Theme,
		P:         opts.Palette,
		Secondary: opts.Secondary,
		Tertiary:  opts.Tertiary,
		MdOpts:    mdOpts,
		BlockID:   opts.BlockID,
		Key:       "card-" + opts.Key,
		Text:      opts.ZhMarkdown,
	}, opts.Key)
}
func (h *approvalsHost) Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *approvalsHost) MotionDisabled(c *ui.Context) bool     { return h.a.agentMotionDisabled(c) }
func (h *approvalsHost) OverdriveMotion(c *ui.Context) bool    { return h.a.isOverdriveMotion(c) }
func (h *approvalsHost) HD2DEnergyScale(c *ui.Context) float32 { return h.a.hd2dEnergyScale(c) }
func (h *approvalsHost) Progress(el ui.Element, key string, open bool, c *ui.Context) float32 {
	return h.a.agentProgress(el, key, open, c)
}
func (h *approvalsHost) MonoFontFamily() string                  { return h.a.monoFontFamily() }
func (h *approvalsHost) ScaledDocFont(base float32) float32      { return h.a.scaledDocFont(base) }
func (h *approvalsHost) ScaledCardMonoFont(base float32) float32 { return h.a.scaledCardMonoFont(base) }
func (h *approvalsHost) UseTouchUI(c *ui.Context) bool           { return h.a.wsCtrl().UseTouchUI(c) }
func (h *approvalsHost) TouchControlSize(c *ui.Context, minPx float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, minPx)
}
func (h *approvalsHost) TouchHapticSelection(c *ui.Context)   { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *approvalsHost) TouchHapticLight(c *ui.Context)       { h.a.wsCtrl().TouchHapticLight(c) }
func (h *approvalsHost) TouchHapticSuccess(c *ui.Context)     { h.a.wsCtrl().TouchHapticSuccess(c) }
func (h *approvalsHost) FolderIcon() kit.IconRef              { return agentFolderIcon }
func (h *approvalsHost) ShieldReadIcon() kit.IconRef          { return agentShieldReadIcon }
func (h *approvalsHost) SquarePenIcon() kit.IconRef           { return agentSquarePenIcon }
func (h *approvalsHost) ToolFileIcon(path string) kit.IconRef { return kit.ToolFileIcon(path) }
func (h *approvalsHost) DeckState(blockID string, create bool) *approvalsui.DeckState {
	if st := chat.GetAgentDeckUIState(h.a.chatCtrl(), blockID, create); st != nil {
		return &st.Deck
	}
	return nil
}
func (h *approvalsHost) IsBlockFocused(blockID string) bool {
	if h.a == nil || blockID == "" {
		return false
	}
	wl := h.a.wsCtrl().EnsureLayout()
	if wl == nil {
		return false
	}
	for _, w := range wl.Windows {
		if w != nil && w.FocusedBlockID == blockID {
			return true
		}
	}
	return false
}
func (h *approvalsHost) RequestInFlight(requestID string) bool {
	return h.a != nil && h.a.chatCtrl().State.ReqInFlight != nil && h.a.chatCtrl().State.ReqInFlight[requestID]
}
func (h *approvalsHost) HasBlockingPopover(blockID string) bool {
	if h.a == nil {
		return false
	}
	if h.a.chatCtrl().State.PaletteNav.PaletteOpen {
		return true
	}
	pv := h.a.chatCtrl().State.Panes[blockID]
	td := h.a.paneTD(blockID, false)
	return (pv != nil && (pv.PickerUI.ModelPickerOpen || pv.ReqDeck.ContextPopoverOpen || pv.ReqDeck.CreationPopoverOpen)) ||
		(td != nil && td.wsGitA.WorkspacePopoverOpen)
}
func (h *approvalsHost) HasComposerDraftOrTrigger(blockID string) bool {
	if h.a == nil {
		return false
	}
	pv := h.a.chatCtrl().State.Panes[blockID]
	return pv != nil && (pv.TriggerUI.ComposerTriggerKind != "" || strings.TrimSpace(pv.Draft) != "")
}
func (h *approvalsHost) PaneProjectRoot(blockID string) string {
	if h.a == nil || h.a.layout == nil {
		return ""
	}
	proj, _ := h.a.chatCtrl().AgentPaneProject(h.a.layout.Blocks[blockID])
	return proj.RootPath
}
func (h *approvalsHost) ResolvePendingRequestFallback(sessionID string, req agentproto.PendingRequest) agentproto.PendingRequest {
	if h.a == nil {
		return req
	}
	return chat.ResolvePendingRequestItemFallback(h.a.chatCtrl().State.Sessions[sessionID], req)
}
func (h *approvalsHost) RespondRequest(sessionID, requestID string, decision agentproto.RequestDecision) {
	h.a.chatCtrl().AgentRespondRequest(sessionID, requestID, decision)
}
func (h *approvalsHost) RecordAnsweredUserInput(sessionID string, req agentproto.PendingRequest, answers map[string][]string, now time.Time) {
	if h.a == nil {
		return
	}
	if sv := h.a.chatCtrl().State.Sessions[sessionID]; sv != nil {
		chat.AgentRecordAnsweredUserInput(sv, req, answers, now)
	}
}
func (h *approvalsHost) OpenSubagentPane(subagentSessionID, sourceBlockID string) {
	h.a.companion().OpenSubagentPane(subagentSessionID, sourceBlockID)
}
func (h *approvalsHost) OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, target)
}
func (h *approvalsHost) ActionBlockedToast(action, detail string) {
	h.a.shell().ActionBlockedToast(action, detail)
}
func (h *approvalsHost) OpenInternalBrowserURL(blockID, sessionID, rawURL string) {
	sid, _ := splitServerEntityID(sessionID)
	if sid == localServerID && blockID != "" {
		sid = h.a.blockWorkspaceServerIDByID(blockID)
	}
	h.a.openInternalBrowserURL(blockID, sid, rawURL)
}
func (h *approvalsHost) TrySideChatFromOther(tx locales.Messages, blockID, raw string, onDone func()) bool {
	if h.a == nil || h.a.layout == nil {
		return false
	}
	blk := h.a.layout.Blocks[blockID]
	if blk == nil {
		return false
	}
	if prompt, sideChat := companionui.ParseSideChatCommand(raw); sideChat && h.a.companion().SideChatDisabledReason(tx, blk.ID) == "" {
		h.a.companion().StartSideChatInternal(blk.ID, "", prompt, false, onDone)
		return true
	}
	return false
}
func (h *approvalsHost) FocusComposer(c *ui.Context, blockID string) {
	if h.a == nil {
		return
	}
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.CompFocus.ComposerHandle.Focus(c)
	}
}
