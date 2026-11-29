package main

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

const translationPluginID = "translation"

// translationAgentEngines lists Kong's supported coding-agent engines for the per-Agent settings matrix.
var translationAgentEngines = []string{
	agentproto.EngineCodex,
	agentproto.EngineClaude,
	agentproto.EngineAntigravity,
	agentproto.EngineOpenCode,
	agentproto.EnginePi,
	agentproto.EngineGrok,
	agentproto.EngineKimi,
	agentproto.EngineCursor,
}

// translationPluginRuntime holds ONLY pure UI transient state (settings form
// drafts, server-fetched model list, connection test feedback, highlight cache,
// and selection popup). Zero Keychain secrets, zero HTTP clients, and zero
// background translation workers live in the client; all translation execution
// runs inside kongd's translatePlugin (with automatic mesh borrowing).
type translationPluginRuntime struct {
	mu                  sync.Mutex
	hasAPIKey           bool
	apiKeyDraft         string
	apiKeyErr           string
	baseURLDraft        string
	modelDraft          string
	draftsTargetID      string
	draftsInitialized   bool
	draftsPrefsLoaded   bool
	draftsSyncedBaseURL string
	draftsSyncedModel   string
	testProbe           translationTestProbeState
	autoResolvedBase    string
	autoResolvedModel   string
	agentsMenuOpen      bool
	inFlightItems       map[string]bool
	pendingUserOrig     map[string]string
	highlightCache      map[string]translationHighlightCacheEntry
	cacheState          translationCacheUIState
	dispatchMain        func(func())
}

type translationCacheUIState struct {
	targetID string
	entries  int64
	loaded   bool
	loading  bool
	clearing bool
	err      string
}

type translationTestProbeState struct {
	models        []string
	modelsLoading bool
	modelsErr     string
	testBusy      bool
	testOK        bool
	testMsg       string
}

type translationHighlightCacheEntry struct {
	textLen     int
	updatedAtMs int64
	phraseCount int
	highlighted string
}

type translationSendError struct {
	err error
}

func (e translationSendError) Error() string {
	if e.err == nil {
		return "translation failed"
	}
	return e.err.Error()
}

func (e translationSendError) Unwrap() error { return e.err }

func translationSendErrorMessage(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == kongproto.ErrCodeTranslationFailed {
		if msg := strings.TrimSpace(apiErr.Message); msg != "" {
			return msg, true
		}
		return "translation failed", true
	}
	var te translationSendError
	if errors.As(err, &te) {
		return strings.TrimSpace(te.Error()), true
	}
	return "", false
}

func isTranslationSendError(err error) bool {
	_, ok := translationSendErrorMessage(err)
	return ok
}

type chatBeforeSendInput struct {
	ServerID      string
	SessionID     string
	Engine        string
	Prompt        string
	IsSteer       bool
	IsEnqueue     bool
	SkipTransform bool
}

type chatBeforeSendResult struct {
	SentPrompt   string
	UserOverlay  *agentproto.TurnItemOverlay
	ExtraContext string
}

func (a *app) postTranslationUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	if a.subsystems.translation.dispatchMain != nil {
		a.subsystems.translation.dispatchMain(fn)
		return
	}
	a.postHubUIUpdate(fn)
}

func translationScopedSessionKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	_, rawID := splitServerEntityID(sid)
	return strings.TrimSpace(rawID)
}

func lookupTranslationSessionOverride(overrides map[string]bool, sessionID string) (bool, bool) {
	if len(overrides) == 0 {
		return false, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false, false
	}
	ownerSID, rawID := splitServerEntityID(sid)
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return false, false
	}
	if v, ok := overrides[rawID]; ok {
		return v, true
	}
	if ownerSID != localServerID {
		if q := qualifyServerEntityID(ownerSID, rawID); q != "" {
			if v, ok := overrides[q]; ok {
				return v, true
			}
		}
	}
	suffix := "/" + rawID
	for k, v := range overrides {
		if strings.HasSuffix(k, suffix) {
			return v, true
		}
	}
	return false, false
}

func pruneQualifiedSessionOverrideVariants(overrides map[string]bool, rawID string) bool {
	if len(overrides) == 0 || rawID == "" {
		return false
	}
	removed := false
	suffix := "/" + rawID
	for k := range overrides {
		if k != rawID && strings.HasSuffix(k, suffix) {
			delete(overrides, k)
			removed = true
		}
	}
	return removed
}

func (a *app) translationEnabledFor(sessionID, engine string) bool {
	if a == nil || !a.prefs.Translation.Enabled {
		return false
	}
	if v, ok := lookupTranslationSessionOverride(a.prefs.Translation.SessionOverrides, sessionID); ok {
		return v
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(a.prefs.Translation.AgentOverrides) > 0 {
		if v, ok := a.prefs.Translation.AgentOverrides[eng]; ok {
			return v
		}
	}
	return a.prefs.Translation.DefaultEnabled
}

func (a *app) translationScopeSource(sessionID, engine string) string {
	if a == nil || !a.prefs.Translation.Enabled {
		return "off"
	}
	if _, ok := lookupTranslationSessionOverride(a.prefs.Translation.SessionOverrides, sessionID); ok {
		return "session"
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(a.prefs.Translation.AgentOverrides) > 0 {
		if _, ok := a.prefs.Translation.AgentOverrides[eng]; ok {
			return "agent"
		}
	}
	return "global"
}

func (a *app) translationAgentEnabled(engine string) bool {
	if a == nil {
		return true
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(a.prefs.Translation.AgentOverrides) > 0 {
		if v, ok := a.prefs.Translation.AgentOverrides[eng]; ok {
			return v
		}
	}
	return a.prefs.Translation.DefaultEnabled
}

func (a *app) setTranslationSessionOverride(sessionID string, enabled bool) {
	if a == nil {
		return
	}
	key := translationScopedSessionKey(sessionID)
	if key == "" {
		return
	}
	if a.prefs.Translation.SessionOverrides == nil {
		a.prefs.Translation.SessionOverrides = make(map[string]bool)
	}
	pruned := pruneQualifiedSessionOverrideVariants(a.prefs.Translation.SessionOverrides, key)
	if prev, ok := a.prefs.Translation.SessionOverrides[key]; ok && prev == enabled && !pruned {
		return
	}
	a.prefs.Translation.SessionOverrides[key] = enabled
	a.preferencesChanged()
}

func (a *app) clearTranslationSessionOverride(sessionID string) {
	if a == nil {
		return
	}
	key := translationScopedSessionKey(sessionID)
	if key == "" || len(a.prefs.Translation.SessionOverrides) == 0 {
		return
	}
	_, hadExact := a.prefs.Translation.SessionOverrides[key]
	delete(a.prefs.Translation.SessionOverrides, key)
	pruned := pruneQualifiedSessionOverrideVariants(a.prefs.Translation.SessionOverrides, key)
	if !hadExact && !pruned {
		return
	}
	a.preferencesChanged()
}

func (a *app) setTranslationAgentOverride(engine string, enabled bool) {
	if a == nil {
		return
	}
	eng := agentproto.NormalizeEngine(engine)
	if eng == "" {
		return
	}
	if a.prefs.Translation.AgentOverrides == nil {
		a.prefs.Translation.AgentOverrides = make(map[string]bool)
	}
	if prev, ok := a.prefs.Translation.AgentOverrides[eng]; ok && prev == enabled {
		return
	}
	a.prefs.Translation.AgentOverrides[eng] = enabled
	a.preferencesChanged()
}

func (a *app) setTranslationAllAgentOverrides(enabled bool) {
	if a == nil {
		return
	}
	if a.prefs.Translation.AgentOverrides == nil {
		a.prefs.Translation.AgentOverrides = make(map[string]bool, len(translationAgentEngines))
	}
	for _, eng := range translationAgentEngines {
		a.prefs.Translation.AgentOverrides[eng] = enabled
	}
	a.prefs.Translation.DefaultEnabled = enabled
	a.preferencesChanged()
}

func (a *app) inheritTranslationSessionOverride(parentSessionID, childSessionID string) {
	if a == nil {
		return
	}
	if v, ok := lookupTranslationSessionOverride(a.prefs.Translation.SessionOverrides, parentSessionID); ok {
		a.setTranslationSessionOverride(childSessionID, v)
	}
}

// commitNodeTranslationConfig mutates and persists target node's local
// translation backend settings (BaseURL, Model, AllowMeshBorrow) via config.node.set
// without leaking machine-local endpoints into MeshProfile or other nodes.
func (a *app) commitNodeTranslationConfig(target string, mutate func(*kongproto.NodeTranslationServiceConfig)) {
	if a == nil || mutate == nil {
		return
	}
	nc, _ := a.nodeConfigFor(target)
	mutate(&nc.Translation)
	a.storeNodeConfig(target, nc)
	if normalizeServerID(target) == localServerID {
		a.prefs.Translation.BaseURL = nc.Translation.BaseURL
		a.prefs.Translation.Model = nc.Translation.Model
	}
	a.pushNodeConfigToGatewayAsync(target, nc, nil, false, nil)
}

// loadTranslationAPIKeyAsync refreshes the redacted HasAPIKey badge from the
// selected node's server-owned NodeConfig (never touches local client Keychain).
func (a *app) loadTranslationAPIKeyAsync() {
	if a == nil {
		return
	}
	target := a.effectiveSettingsTarget()
	if nc, ok := a.nodeConfigFor(target); ok {
		a.subsystems.translation.mu.Lock()
		a.subsystems.translation.hasAPIKey = nc.Translation.HasAPIKey
		a.subsystems.translation.apiKeyErr = ""
		a.subsystems.translation.mu.Unlock()
		return
	}
	a.fetchNodeConfigAsync(target, func(nc kongproto.NodeConfig, err error) {
		a.subsystems.translation.mu.Lock()
		if err == nil {
			a.subsystems.translation.hasAPIKey = nc.Translation.HasAPIKey
			a.subsystems.translation.apiKeyErr = ""
		}
		a.subsystems.translation.mu.Unlock()
		a.invalidateSettingsViews()
	})
}

// saveTranslationAPIKeyAsync persists or clears the translation API key strictly
// inside the selected server node's NodeConfig secret store via config.node.set.
func (a *app) saveTranslationAPIKeyAsync(raw string) {
	if a == nil {
		return
	}
	target := a.effectiveSettingsTarget()
	val := strings.TrimSpace(raw)
	nc, _ := a.nodeConfigFor(target)
	a.subsystems.translation.mu.Lock()
	if base := strings.TrimSpace(a.subsystems.translation.baseURLDraft); base != "" {
		nc.Translation.BaseURL = base
	}
	if mod := strings.TrimSpace(a.subsystems.translation.modelDraft); mod != "" {
		nc.Translation.Model = mod
	}
	a.subsystems.translation.mu.Unlock()

	var keyPtr *string
	clearKey := false
	if val == "" {
		clearKey = true
	} else {
		keyPtr = &val
		nc.Translation.Enabled = true
	}
	a.pushNodeConfigToGatewayAsync(target, nc, keyPtr, clearKey, func(out kongproto.NodeConfig, err error) {
		a.subsystems.translation.mu.Lock()
		if err != nil {
			a.subsystems.translation.apiKeyErr = err.Error()
		} else {
			a.subsystems.translation.apiKeyErr = ""
			a.subsystems.translation.hasAPIKey = out.Translation.HasAPIKey
			a.subsystems.translation.apiKeyDraft = ""
		}
		a.subsystems.translation.mu.Unlock()
		a.invalidateSettingsViews()
	})
}

// refreshTranslationModelsAsync fetches available translation models from the
// selected server node via plugin.translation.models RPC.
func (a *app) refreshTranslationModelsAsync() {
	if a == nil {
		return
	}
	target := a.effectiveSettingsTarget()
	a.subsystems.translation.mu.Lock()
	if a.subsystems.translation.testProbe.modelsLoading {
		a.subsystems.translation.mu.Unlock()
		return
	}
	a.subsystems.translation.testProbe.modelsLoading = true
	a.subsystems.translation.testProbe.modelsErr = ""
	overrideBase := strings.TrimSpace(a.subsystems.translation.baseURLDraft)
	overrideKey := strings.TrimSpace(a.subsystems.translation.apiKeyDraft)
	a.subsystems.translation.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out kongrpc.TranslationModelsOutput
		_, err := a.callNode(ctx, target, "plugin.translation.models", kongrpc.TranslationModelsInput{
			BaseURL: overrideBase,
			APIKey:  overrideKey,
		}, &out)
		a.postTranslationUIUpdate(func() {
			a.subsystems.translation.mu.Lock()
			a.subsystems.translation.testProbe.modelsLoading = false
			if err != nil {
				a.subsystems.translation.testProbe.modelsErr = err.Error()
			} else {
				a.subsystems.translation.testProbe.models = append([]string(nil), out.Models...)
				a.subsystems.translation.testProbe.modelsErr = ""
				if out.AutoResolvedModel != "" {
					a.subsystems.translation.autoResolvedBase = overrideBase
					a.subsystems.translation.autoResolvedModel = out.AutoResolvedModel
				}
			}
			a.subsystems.translation.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

// testTranslationConnectionAsync tests the translation backend on the selected
// server node via plugin.translation.test RPC.
func (a *app) testTranslationConnectionAsync() {
	if a == nil {
		return
	}
	target := a.effectiveSettingsTarget()
	a.subsystems.translation.mu.Lock()
	if a.subsystems.translation.testProbe.testBusy {
		a.subsystems.translation.mu.Unlock()
		return
	}
	a.subsystems.translation.testProbe.testBusy = true
	a.subsystems.translation.testProbe.testOK = false
	a.subsystems.translation.testProbe.testMsg = ""
	overrideBase := strings.TrimSpace(a.subsystems.translation.baseURLDraft)
	overrideModel := strings.TrimSpace(a.subsystems.translation.modelDraft)
	overrideKey := strings.TrimSpace(a.subsystems.translation.apiKeyDraft)
	a.subsystems.translation.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out kongrpc.TranslationTestOutput
		_, err := a.callNode(ctx, target, "plugin.translation.test", kongrpc.TranslationTestInput{
			BaseURL: overrideBase,
			Model:   overrideModel,
			APIKey:  overrideKey,
		}, &out)
		a.postTranslationUIUpdate(func() {
			a.subsystems.translation.mu.Lock()
			a.subsystems.translation.testProbe.testBusy = false
			if err != nil {
				a.subsystems.translation.testProbe.testOK = false
				a.subsystems.translation.testProbe.testMsg = err.Error()
			} else {
				a.subsystems.translation.testProbe.testOK = out.OK
				if out.OK {
					a.subsystems.translation.testProbe.testMsg = out.Model
					if out.Model != "" {
						a.subsystems.translation.autoResolvedBase = overrideBase
						a.subsystems.translation.autoResolvedModel = out.Model
					}
				} else {
					a.subsystems.translation.testProbe.testMsg = out.Error
				}
			}
			a.subsystems.translation.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

// runChatBeforeSendTranslation is a pure pass-through on the stateless client:
// kongd's translatePlugin executes input translation server-side in agent.turn.start / steer
// and when queued turns are dispatched or steered.
func (a *app) runChatBeforeSendTranslation(_ context.Context, in chatBeforeSendInput) (chatBeforeSendResult, error) {
	return chatBeforeSendResult{SentPrompt: in.Prompt}, nil
}

// Server-hosted translation owns user overlay creation and persistence; we keep
// only a lightweight UI lookup map so queued-turn edit / rollback / failed-turn
// draft restore can recover the user's original prompt when translated.
func (a *app) recordPendingUserTranslation(sessionID, blockID, sentPrompt string, ov *agentproto.TurnItemOverlay, _ string) {
	if a == nil || ov == nil {
		return
	}
	orig := strings.TrimSpace(ov.OriginalText)
	sent := strings.TrimSpace(sentPrompt)
	if orig == "" || sent == "" {
		return
	}
	a.subsystems.translation.mu.Lock()
	if a.subsystems.translation.pendingUserOrig == nil {
		a.subsystems.translation.pendingUserOrig = make(map[string]string, 8)
	}
	if sessionID != "" {
		a.subsystems.translation.pendingUserOrig[sessionID+"\x00"+sent] = orig
	}
	if blockID != "" {
		a.subsystems.translation.pendingUserOrig["blk:"+blockID+"\x00"+sent] = orig
	}
	a.subsystems.translation.pendingUserOrig[sent] = orig
	a.subsystems.translation.mu.Unlock()
}
func (a *app) consumePendingExtraContext(string, string) string { return "" }
func (a *app) consumePendingUserOverlay(string, string, string) *agentproto.TurnItemOverlay {
	return nil
}
func (a *app) userOverlayContentHash(*agentproto.TurnItemOverlay, string) string { return "" }
func (a *app) attachAndPersistPendingUserOverlay(string, string, string, *agentRenderItem) *agentproto.TurnItemOverlay {
	return nil
}
func (a *app) recordQueuedUserOverlay(string, string, *agentproto.TurnItemOverlay) {}
func (a *app) lookupQueuedUserOverlay(string, string) *agentproto.TurnItemOverlay  { return nil }
func (a *app) userOriginalPromptForSent(sessionID, blockID, sentPrompt string) string {
	if a == nil || sentPrompt == "" {
		return sentPrompt
	}
	sent := strings.TrimSpace(sentPrompt)
	a.subsystems.translation.mu.Lock()
	if a.subsystems.translation.pendingUserOrig != nil && sent != "" {
		if sessionID != "" {
			if orig, ok := a.subsystems.translation.pendingUserOrig[sessionID+"\x00"+sent]; ok && orig != "" {
				a.subsystems.translation.mu.Unlock()
				return orig
			}
		}
		if blockID != "" {
			if orig, ok := a.subsystems.translation.pendingUserOrig["blk:"+blockID+"\x00"+sent]; ok && orig != "" {
				a.subsystems.translation.mu.Unlock()
				return orig
			}
		}
		if orig, ok := a.subsystems.translation.pendingUserOrig[sent]; ok && orig != "" {
			a.subsystems.translation.mu.Unlock()
			return orig
		}
	}
	a.subsystems.translation.mu.Unlock()
	if sessionID != "" {
		if sv := a.agent.sessions[sessionID]; sv != nil {
			for i := len(sv.items) - 1; i >= 0; i-- {
				it := sv.items[i]
				if it != nil && it.Kind == "user" && strings.TrimSpace(it.Text) == sent {
					if orig := a.userOriginalPromptForItem(sessionID, it); orig != "" {
						return orig
					}
				}
			}
		}
	}
	return sentPrompt
}
func (a *app) bindRealUserItemOverlay(string, *agentRenderItem)                                  {}
func (a *app) persistTranslationOverlayAsync(string, string, string, agentproto.TurnItemOverlay) {}
func (a *app) observeCompletedTurnItemForTranslation(string, string, *agentSessionView, *agentRenderItem) {
}

func (a *app) userOriginalPromptForItem(_ string, item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	if item.ExtensionOverlays != nil {
		if ov := item.ExtensionOverlays[translationPluginID]; ov != nil && ov.Kind == "user_translation" {
			if orig := strings.TrimSpace(ov.OriginalText); orig != "" {
				return orig
			}
		}
	}
	return item.Text
}

// requestItemTranslation asks the owning server node to (re-)translate one turn
// item via plugin.translation.retranslate_item RPC.
func (a *app) requestItemTranslation(sessionID, _ string, sv *agentSessionView, ri *agentRenderItem, force bool) {
	if a == nil || sessionID == "" || ri == nil || strings.TrimSpace(ri.ID) == "" {
		return
	}
	ownerSID, rawSessionID := splitServerEntityID(sessionID)
	text := a.itemTextForTranslation(sessionID, sv, ri)
	if strings.TrimSpace(text) == "" {
		text = strings.TrimSpace(ri.Text)
	}
	if text == "" {
		return
	}
	itemID := ri.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var ov agentproto.TurnItemOverlay
		_, err := a.callNode(ctx, ownerSID, "plugin.translation.retranslate_item", kongrpc.TranslationRetranslateInput{
			SessionID: rawSessionID,
			ItemID:    itemID,
			Text:      text,
			Force:     force,
		}, &ov)
		if err != nil {
			return
		}
		if strings.TrimSpace(ov.Status) == "" && strings.TrimSpace(ov.Translated) == "" && strings.TrimSpace(ov.Error) == "" {
			// Server queued an asynchronous retranslation and will push status updates via session_overlay_updated.
			return
		}
		a.postTranslationUIUpdate(func() {
			curSV := a.agent.sessions[sessionID]
			if curSV == nil {
				return
			}
			for _, it := range curSV.items {
				if it != nil && it.ID == itemID {
					if it.ExtensionOverlays == nil {
						it.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
					}
					cp := ov
					it.ExtensionOverlays[translationPluginID] = &cp
					curSV.contentSeq++
					a.invalidateAllWindows()
					return
				}
			}
		})
	}()
}

// stopItemTranslation removes a transient reply translation locally and asks the
// owning node to cancel the in-flight server-side job so it never publishes a
// late result.
func (a *app) stopItemTranslation(sessionID string, item *agentRenderItem) {
	if a == nil || item == nil {
		return
	}
	if item.ExtensionOverlays != nil {
		delete(item.ExtensionOverlays, translationPluginID)
		if len(item.ExtensionOverlays) == 0 {
			item.ExtensionOverlays = nil
		}
	}
	if sv := a.agent.sessions[sessionID]; sv != nil {
		sv.contentSeq++
		a.scheduleClientCacheSaveSession(sessionID)
	}
	a.invalidateAllWindows()
	ownerSID, rawSessionID := splitServerEntityID(sessionID)
	itemID := item.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.TranslationCancelOutput
		_, _ = a.callNode(ctx, ownerSID, "plugin.translation.cancel_item", kongrpc.TranslationCancelInput{
			SessionID: rawSessionID,
			ItemID:    itemID,
		}, &out)
	}()
}

func (a *app) applyAgentExtensionOverlayEvent(sv *agentSessionView, ev agentproto.SessionEvent) {
	if sv == nil || ev.Overlay == nil {
		return
	}
	pid := strings.TrimSpace(ev.Overlay.PluginID)
	if pid == "" {
		pid = translationPluginID
	}
	if ev.Overlay.Kind == "user_translation" {
		sentClean := restoreAssistantCitationsInPrompt(ev.Overlay.Translated)
		origCopy := *ev.Overlay
		origCopy.OriginalText = restoreAssistantCitationsInPrompt(origCopy.OriginalText)
		a.recordPendingUserTranslation(ev.SessionID, "", sentClean, &origCopy, "")
	}
	var target *agentRenderItem
	if strings.TrimSpace(ev.ItemID) != "" {
		target = sv.lookupRenderItem("", ev.ItemID)
		if target == nil {
			for _, it := range sv.items {
				if it != nil && it.ID == ev.ItemID {
					target = it
					break
				}
			}
		}
	}
	if target == nil && ev.Overlay.Kind == "user_translation" && strings.TrimSpace(ev.Overlay.Translated) != "" {
		wantRestored := restoreAssistantCitationsInPrompt(ev.Overlay.Translated)
		want := strings.TrimSpace(wantRestored)
		orig := strings.TrimSpace(restoreAssistantCitationsInPrompt(ev.Overlay.OriginalText))
		rawWant := strings.TrimSpace(ev.Overlay.Translated)
		rawOrig := strings.TrimSpace(ev.Overlay.OriginalText)
		for i := len(sv.items) - 1; i >= 0; i-- {
			it := sv.items[i]
			if it == nil || it.Kind != "user" {
				continue
			}
			cur := strings.TrimSpace(it.Text)
			if cur == want || cur == rawWant || (orig != "" && cur == orig) || (rawOrig != "" && cur == rawOrig) {
				target = it
				if want != "" && cur != want {
					target.Text = wantRestored
				}
				break
			}
		}
	}
	if target == nil {
		return
	}
	if target.ExtensionOverlays != nil {
		if cur := target.ExtensionOverlays[pid]; cur != nil &&
			cur.UpdatedAtMs > 0 && ev.Overlay.UpdatedAtMs > 0 &&
			cur.UpdatedAtMs > ev.Overlay.UpdatedAtMs {
			// Ignore out-of-order replays: a late "translating" frame must never
			// overwrite a newer ready/error overlay, and an older cancel must not
			// discard a translation that finished first.
			return
		}
	}
	if strings.EqualFold(strings.TrimSpace(ev.Overlay.Status), "canceled") {
		// The user stopped this translation: drop the transient overlay so the
		// loading row disappears and the hover Translate action returns.
		if target.ExtensionOverlays != nil {
			delete(target.ExtensionOverlays, pid)
			if len(target.ExtensionOverlays) == 0 {
				target.ExtensionOverlays = nil
			}
		}
		sv.contentSeq++
		a.scheduleClientCacheSaveSession(ev.SessionID)
		return
	}
	if target.ExtensionOverlays == nil {
		target.ExtensionOverlays = make(map[string]*agentproto.TurnItemOverlay, 1)
	}
	target.ExtensionOverlays[pid] = ev.Overlay.Clone()
	sv.contentSeq++
	a.scheduleClientCacheSaveSession(ev.SessionID)
}

type agentTranslationSelectionPopup struct {
	reqID        uint64
	targetNodeID string
	sourceText   string
	direction    string // "en_to_zh" or "zh_to_en"
	anchor       ui.Rect
	loading      bool
	translation  string
	phrases      []agentproto.TranslationPhrase
	errText      string
	copiedUntil  time.Time
	cancel       context.CancelFunc
}

func (p *agentTranslationSelectionPopup) cancelStream() {
	if p != nil && p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

func translationSelectionDirection(text string) string {
	var latin, han int
	for _, r := range text {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		case unicode.Is(unicode.Han, r):
			han++
		}
	}
	if han > 0 && han*2 >= latin {
		return "zh_to_en"
	}
	return "en_to_zh"
}

// selectionTranslationTargetNode resolves the owning server node for a text
// selection (preferring the session's owning node so translation runs on that
// host's local backend first, falling back to mesh borrow).
func (a *app) selectionTranslationTargetNode(blk *UIBlock, pv *agentPaneView, sessionID string) string {
	if a == nil {
		return ""
	}
	tryEntity := func(id string) (string, bool) {
		id = strings.TrimSpace(id)
		if id == "" {
			return "", false
		}
		ownerSID, _ := splitServerEntityID(id)
		if ownerSID != "" && ownerSID != localServerID {
			return ownerSID, true
		}
		return "", false
	}
	if sid, ok := tryEntity(sessionID); ok {
		return sid
	}
	if blk == nil && pv != nil {
		for blockID, pane := range a.agent.panes {
			if pane == pv {
				blk = a.ensureLayout().Blocks[blockID]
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
		cur = a.ensureLayout().Blocks[cur.OwnerChatBlockID]
	}
	return ""
}

func (a *app) startSelectionTranslationForNode(targetNodeID string, pv *agentPaneView, rawText string, anchor ui.Rect) {
	if a == nil || pv == nil || !a.prefs.Translation.Enabled || strings.TrimSpace(rawText) == "" {
		return
	}
	if pv.transUI.transSelectionPopup != nil {
		pv.transUI.transSelectionPopup.cancelStream()
	}
	pv.transUI.transReqSeq++
	reqID := pv.transUI.transReqSeq
	a.runSelectionTranslation(
		targetNodeID,
		rawText,
		anchor,
		reqID,
		func(pop *agentTranslationSelectionPopup) {
			pv.transUI.transSelectionPopup = pop
		},
		func() *agentTranslationSelectionPopup {
			return pv.transUI.transSelectionPopup
		},
	)
}

func (a *app) startPanelSelectionTranslationForNode(targetNodeID string, blockID string, rawText string, anchor ui.Rect) {
	if a == nil || blockID == "" || !a.prefs.Translation.Enabled {
		return
	}
	st := a.ensurePanelSelection(blockID)
	if st == nil {
		return
	}
	if st.transPopup != nil {
		st.transPopup.cancelStream()
	}
	st.transReqSeq++
	reqID := st.transReqSeq
	a.runSelectionTranslation(
		targetNodeID,
		rawText,
		anchor,
		reqID,
		func(pop *agentTranslationSelectionPopup) {
			st.transPopup = pop
		},
		func() *agentTranslationSelectionPopup {
			return st.transPopup
		},
	)
}

func (a *app) runSelectionTranslation(
	targetNodeID string,
	rawText string,
	anchor ui.Rect,
	reqID uint64,
	setPopup func(*agentTranslationSelectionPopup),
	getPopup func() *agentTranslationSelectionPopup,
) {
	if a == nil || !a.prefs.Translation.Enabled {
		return
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return
	}
	dir := translationSelectionDirection(text)
	learning := a.prefs.Translation.LearningEnabled

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	setPopup(&agentTranslationSelectionPopup{
		reqID:        reqID,
		targetNodeID: targetNodeID,
		sourceText:   text,
		direction:    dir,
		anchor:       anchor,
		loading:      true,
		cancel:       cancel,
	})
	a.invalidateAllWindows()

	op := "analyze_chinese"
	if dir == "zh_to_en" {
		op = "to_english"
	}
	go func() {
		defer cancel()
		var out kongrpc.MeshTranslateInvokeOutput
		req := kongrpc.MeshTranslateInvokeInput{
			Op:       op,
			Text:     text,
			Learning: learning,
		}
		_, err := a.callNode(ctx, targetNodeID, "plugin.translation.translate", req, &out)
		if err != nil && ctx.Err() == nil && a.targetNodeID(targetNodeID) != "" {
			var fallbackOut kongrpc.MeshTranslateInvokeOutput
			if _, fbErr := a.callNode(ctx, "", "plugin.translation.translate", req, &fallbackOut); fbErr == nil {
				out = fallbackOut
				err = nil
			}
		}
		a.postTranslationUIUpdate(func() {
			pop := getPopup()
			if pop == nil || pop.reqID != reqID {
				return
			}
			pop.loading = false
			if err != nil {
				pop.errText = strings.TrimSpace(err.Error())
			} else {
				pop.errText = ""
				txt := strings.TrimSpace(out.ReadingText)
				if txt == "" {
					txt = strings.TrimSpace(out.Translated)
				}
				pop.translation = txt
				pop.phrases = out.Phrases
			}
			a.invalidateAllWindows()
		})
	}()
}
