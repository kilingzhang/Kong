package main

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	chat "kong/internal/ui/chat"
	translationui "kong/internal/ui/chat/translation"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) translation() *translationui.Controller {
	if a != nil && a.subsystems.translation == nil {
		a.subsystems.translation = translationui.NewController(&translationHost{a: a})
	}
	if a == nil {
		return translationui.NewController(nil)
	}
	return a.subsystems.translation
}

func (a *app) recordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string) {
	if a == nil || blockID == "" {
		return
	}
	pv := a.chatCtrl().State.EnsurePaneView(blockID)
	pv.TransUI.Err = strings.TrimSpace(errMsg)
	pv.TransUI.FailedDraft = prompt
	pv.TransUI.FailedSteer = steerNow
}

func (a *app) recordFollowUpSendError(sv *chat.SessionView, blockID, prompt string, steerNow bool, err error) {
	if msg, isTransErr := translationui.SendErrorMessage(err); isTransErr {
		if sv != nil {
			sv.ClearTurnError()
			sv.ContentSeq++
		}
		a.recordComposerTranslationSendFailure(blockID, prompt, steerNow, msg)
		return
	}
	if sv != nil {
		sv.SetTurnError(a.gwMgr().FormatAppError(err), "", "")
		sv.ContentSeq++
	}
}

func (a *app) selectionTranslationTargetNode(blk *UIBlock, pv *chat.PaneView, sessionID string) string {
	if a == nil {
		return ""
	}
	tryEntity := func(id string) (string, bool) {
		id = strings.TrimSpace(id)
		if id == "" {
			return "", false
		}
		if ownerSID, _ := splitServerEntityID(id); ownerSID != "" && ownerSID != localServerID {
			return ownerSID, true
		}
		return "", false
	}
	if sid, ok := tryEntity(sessionID); ok {
		return sid
	}
	if blk == nil && pv != nil {
		for blockID, pane := range a.chatCtrl().State.Panes {
			if pane == pv {
				blk = a.wsCtrl().EnsureLayout().Blocks[blockID]
				break
			}
		}
	}
	for cur, depth := blk, 0; cur != nil && depth < 4; depth++ {
		for _, id := range []string{cur.SessionID, cur.OwnerSessionID, cur.AgentSessionID, cur.TurnDiffSessionID, cur.ProjectID} {
			if sid, ok := tryEntity(id); ok {
				return sid
			}
		}
		if s := normalizeServerID(cur.ServerID); s != "" && s != localServerID {
			return s
		}
		if cur.OwnerChatBlockID == "" {
			break
		}
		cur = a.wsCtrl().EnsureLayout().Blocks[cur.OwnerChatBlockID]
	}
	return ""
}

type translationHost struct {
	a *app
}

func (h *translationHost) TranslationPrefs(serverID string) prefs.TranslationPluginPreferences {
	return h.a.gwMgr().TranslationPluginPrefsFor(serverID)
}
func (h *translationHost) NodeConfigFor(target string) (kongproto.NodeConfig, bool) {
	return h.a.gwMgr().NodeConfigFor(target)
}
func (h *translationHost) StoreNodeConfig(target string, nc kongproto.NodeConfig) {
	h.a.gwMgr().StoreNodeConfig(target, nc)
}
func (h *translationHost) PushNodeConfigAsync(target string, nc kongproto.NodeConfig, apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().PushNodeConfigAsync(target, nc, apiKey, clearAPIKey, onDone)
}
func (h *translationHost) MutateNodeConfigAsync(target string, mutate func(*kongproto.NodeConfig), apiKey *string, clearAPIKey bool, onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().MutateNodeConfigAsync(target, mutate, apiKey, clearAPIKey, onDone)
}
func (h *translationHost) FetchNodeConfigAsync(target string, onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().FetchNodeConfigAsync(target, onDone)
}
func (h *translationHost) RuntimeReady() bool { return h.a.winLifecycle.runtimeReady }
func (h *translationHost) EffectiveSettingsTarget() string {
	return h.a.settingsCtrl().EffectiveSettingsTarget()
}
func (h *translationHost) SettingsTargetLabel(tx locales.Messages, targetID string) string {
	return h.a.settingsCtrl().SettingsTargetLabel(tx, targetID)
}
func (h *translationHost) HasControlBackendFor(target string) bool {
	return h.a.gwMgr().HasControlBackendFor(target)
}
func (h *translationHost) TargetNodeID(sid string) string { return h.a.gwMgr().TargetNodeID(sid) }
func (h *translationHost) CallNode(ctx context.Context, nodeID, method string, params, out any) error {
	return h.a.gwMgr().CallNode(ctx, nodeID, method, params, out)
}
func (h *translationHost) NavigateSubpage(sub string) { h.a.settings.NavigateSubpage(sub) }
func (h *translationHost) OpenSettingsCategory(cat string) {
	h.a.settingsCtrl().OpenSettingsCategory(cat)
}
func (h *translationHost) PostHubUIUpdate(fn func())         { h.a.postHubUIUpdate(fn) }
func (h *translationHost) InvalidateAllWindows()             { h.a.invalidateAllWindows() }
func (h *translationHost) InvalidateSettingsViews()          { h.a.invalidateSettingsViews() }
func (h *translationHost) Tx(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *translationHost) Messages() locales.Messages        { return h.a.msg() }
func (h *translationHost) IsDesktopPlatform() bool           { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *translationHost) CompactDockedComposer() bool {
	return h.a.viewport.DockedComposer && h.a.viewport.IsCompact()
}
func (h *translationHost) UseGlassMaterial() bool { return h.a.material == 0 }
func (h *translationHost) UseAdaptiveSheetViewport() bool {
	return h.a.viewport.IsCompactOrShort() || h.a.viewport.KeyboardOpen
}
func (h *translationHost) MotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
func (h *translationHost) ContentFontSize() float32          { return h.a.contentFontSize() }
func (h *translationHost) ProseLineHeight() float32          { return h.a.proseLineHeight() }
func (h *translationHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *translationHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, sheet bool, borderColor ui.Color) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet: sheet, BorderColor: borderColor, DesktopRadius: 12,
		TopPad: 12, HorizPad: 12, BottomPad: 12,
	})
}
func (h *translationHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, key string, sheet bool, onDismiss func(), borderColor ui.Color) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key: key, Sheet: sheet, OnDismiss: onDismiss, BaseAlpha: 0.36, BorderColor: borderColor,
		DragHeaderHeight: 56, TrackUnderlay: true,
	})
}
func (h *translationHost) TouchHapticLight(c *ui.Context) { h.a.wsCtrl().TouchHapticLight(c) }
func (h *translationHost) IsSubagentOrSwarmSession(sessionID string) bool {
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	return ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild())
}
func (h *translationHost) ItemTextForTranslation(sessionID, itemID string) string {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return ""
	}
	for _, it := range sv.Items {
		if it != nil && it.ID == itemID {
			return h.a.chatCtrl().ItemTextForTranslation(sessionID, sv, it)
		}
	}
	return ""
}
func (h *translationHost) ApplyDirectItemOverlay(sessionID, itemID string, ov *agentproto.TurnItemOverlay) {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil || ov == nil {
		return
	}
	for _, it := range sv.Items {
		if it != nil && it.ID == itemID {
			if it.ExtensionOverlays == nil {
				it.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
			}
			it.ExtensionOverlays[translationui.PluginID] = ov.Clone()
			sv.ContentSeq++
			h.a.invalidateAllWindows()
			return
		}
	}
}
func (h *translationHost) ApplyDirectRequestOverlay(sessionID, requestID string, ov *agentproto.TurnItemOverlay) {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil || ov == nil {
		return
	}
	if chat.ApplyRequestExtensionOverlay(sv, requestID, translationui.PluginID, ov) {
		sv.ContentSeq++
		h.a.gwMgr().ScheduleClientCacheSaveSession(sessionID)
		h.a.invalidateAllWindows()
	}
}
func (h *translationHost) DeleteDirectItemOverlay(sessionID, itemID string) {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return
	}
	for _, it := range sv.Items {
		if it != nil && it.ID == itemID && it.ExtensionOverlays != nil {
			delete(it.ExtensionOverlays, translationui.PluginID)
			if len(it.ExtensionOverlays) == 0 {
				it.ExtensionOverlays = nil
			}
			sv.ContentSeq++
			h.a.gwMgr().ScheduleClientCacheSaveSession(sessionID)
			h.a.invalidateAllWindows()
			return
		}
	}
}
func (h *translationHost) UserOriginalPromptInSession(sessionID, sent string) string {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return ""
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it != nil && it.Kind == "user" && strings.TrimSpace(it.Text) == sent {
			if orig := translationui.UserOriginalPromptForItem(chat.TranslationItemSnapshot(it)); orig != "" {
				return orig
			}
		}
	}
	return ""
}
func (h *translationHost) ScheduleClientCacheSaveSession(sessionID string) {
	h.a.gwMgr().ScheduleClientCacheSaveSession(sessionID)
}
func (h *translationHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }
func (h *translationHost) SubmitOrSteer(blockID, prompt string, steerNow, skipTranslation bool) {
	if skipTranslation {
		h.a.chatCtrl().AgentSubmitOrSteerSkipTranslation(blockID, prompt, steerNow)
		return
	}
	h.a.chatCtrl().AgentSubmitOrSteerMode(blockID, prompt, steerNow)
}
func (h *translationHost) PromptReferenceSpans(text string) []translationui.TextSpan {
	refs := chat.CollectAgentPromptReferences(text)
	if len(refs) == 0 {
		return nil
	}
	out := make([]translationui.TextSpan, len(refs))
	for i, r := range refs {
		out[i] = translationui.TextSpan{Start: r.Start, End: r.End}
	}
	return out
}
func (h *translationHost) RegisterBilingualCitationElement(c *ui.Context, p kit.Palette, blockID, itemID string, mdEl ui.Element) {
	pv := h.a.chatCtrl().State.Panes[blockID]
	if pv == nil || !mdEl.Valid() {
		return
	}
	if pv.Citations.CitationMessageIDs == nil {
		pv.Citations.CitationMessageIDs = make(map[uint64]string)
	}
	pv.Citations.CitationMessageIDs[mdEl.ID()] = itemID
	if pv.Citations.CitationMessageElementIDs == nil {
		pv.Citations.CitationMessageElementIDs = make(map[string][]uint64)
	}
	pv.Citations.CitationMessageElementIDs[itemID] = append(pv.Citations.CitationMessageElementIDs[itemID], mdEl.ID())
	h.a.chatCtrl().RenderAgentCitationHighlight(c, p, pv, itemID, mdEl.ID(), mdEl)
}
func (h *translationHost) NoteStreamReveal(blockID string, el ui.Element) {
	chat.NoteChatStreamReveal(h.a.chatCtrl().State.Panes[blockID], el)
}
func (h *translationHost) TurnFooterActionSize(c *ui.Context) (float32, float32) {
	return chat.TurnFooterActionSize(c)
}
func (h *translationHost) StyleTurnGhostAction(c *ui.Context, btn ui.Element, p kit.Palette, activeAccent, disableMotion bool) ui.Element {
	return chat.StyleTurnGhostAction(c, btn, p, activeAccent, disableMotion)
}
func (h *translationHost) IsTextSpeakable(text string) bool { return voiceui.HasSpeakableText(text) }
func (h *translationHost) IsSpeakingText(text string) bool  { return h.a.voice().IsSpeakingText(text) }
func (h *translationHost) ToggleSpeakText(c *ui.Context, text, lang string) {
	h.a.voice().ToggleSpeakText(c, text, lang)
}

func (h *companionHost) TranslationInheritSessionOverride(fromSessionID, toSessionID string) {
	h.a.translation().InheritSessionOverride(fromSessionID, toSessionID)
}
func (h *companionHost) TranslationEnabledFor(sessionID, engine string) bool {
	return h.a.translation().EnabledFor(sessionID, engine)
}
func (h *companionHost) TranslationRunBeforeSend(ctx context.Context, serverID, sessionID, engine, prompt string) (string, *agentproto.TurnItemOverlay, string, error) {
	res, err := h.a.translation().RunBeforeSend(ctx, translationui.BeforeSendInput{
		ServerID: serverID, SessionID: sessionID, Engine: engine, Prompt: prompt,
	})
	return res.SentPrompt, res.UserOverlay, res.ExtraContext, err
}
func (h *companionHost) TranslationPostUIUpdate(fn func()) { h.a.translation().PostUIUpdate(fn) }
func (h *companionHost) TranslationRecordPendingUser(sessionID, blockID, sentPrompt string, userOverlay *agentproto.TurnItemOverlay, extraContext string) {
	h.a.translation().RecordPendingUser(sessionID, blockID, sentPrompt, userOverlay, extraContext)
}
func (h *companionHost) TranslationUserOriginalPromptForSent(sessionID, blockID, prompt string) string {
	return h.a.translation().UserOriginalPromptForSent(sessionID, blockID, prompt)
}
