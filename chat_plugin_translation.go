package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/translate"
)

const (
	translationPluginID            = "translation"
	translationSecretService       = "app.kong.plugin.translation"
	translationSecretAPIKeyAccount = "api_key"
	translationMaxWorkers          = 2
)

type translationPluginSecretStore interface {
	Get(account string) ([]byte, error)
	Set(account string, value []byte) error
	Delete(account string) error
}

var translationPluginSecrets translationPluginSecretStore = mygo.Secrets.Service(translationSecretService)

// translationAgentEngines lists Kong's supported coding-agent engines for the per-Agent settings matrix.
var translationAgentEngines = []string{
	agentsvc.EngineCodex,
	agentsvc.EngineClaude,
	agentsvc.EngineAntigravity,
	agentsvc.EngineOpenCode,
	agentsvc.EnginePi,
	agentsvc.EngineGrok,
	agentsvc.EngineKimi,
	agentsvc.EngineCursor,
}

type translationPluginRuntime struct {
	mu                 sync.Mutex
	apiKeyLoaded       bool
	apiKey             string
	hasAPIKey          bool
	apiKeyDraft        string
	apiKeyErr          string
	baseURLDraft        string
	modelDraft          string
	draftsTargetID      string
	draftsInitialized   bool
	draftsPrefsLoaded   bool
	draftsSyncedBaseURL string
	draftsSyncedModel   string
	models              []string
	modelsLoading      bool
	modelsErr          string
	testBusy           bool
	testOK             bool
	testMsg            string
	autoResolvedBase   string
	autoResolvedModel  string
	agentsMenuOpen     bool
	inFlightItems      map[string]bool // sessionID + "\x00" + itemID
	pendingUserOverlay  map[string]*agentsvc.TurnItemOverlay
	queuedUserOverlay   map[string]*agentsvc.TurnItemOverlay // sessionID + "\x00" + trimmedPrompt
	boundUserOverlayIDs map[string]bool                      // sessionID + "\x00" + itemID already persisted
	pendingExtraCtx     map[string]string                    // blockID or sessionID -> extra_context for the next turn send
	highlightCache     map[string]translationHighlightCacheEntry
	sem                chan struct{}
	httpClient         *http.Client
	dispatchMain       func(func())
	persistOverlayFn   func(ctx context.Context, serverID, sessionID, itemID, contentHash string, ov agentsvc.TurnItemOverlay)
	lookupOverlayFn    func(ctx context.Context, serverID, contentHash string) (*agentsvc.TurnItemOverlay, bool)
}

type translationHighlightCacheEntry struct {
	textLen     int
	updatedAtMs int64
	phraseCount int
	highlighted string
}

// translationSendError wraps input-translation errors so callers (such as mobile outbox)
// never misclassify gateway network failures as retryable kongd transport drops.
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

func isTranslationSendError(err error) bool {
	var te translationSendError
	return errors.As(err, &te)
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
	Transformed  bool
	SentPrompt   string
	UserOverlay  *agentsvc.TurnItemOverlay
	ExtraContext string
}

func (a *app) postTranslationUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	if a.translation.dispatchMain != nil {
		a.translation.dispatchMain(fn)
		return
	}
	if a.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

func (a *app) translationWorkerSem() chan struct{} {
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	if a.translation.sem == nil {
		a.translation.sem = make(chan struct{}, translationMaxWorkers)
	}
	return a.translation.sem
}

func translationScopedSessionKey(sessionID string) string {
	sid, raw := splitServerEntityID(strings.TrimSpace(sessionID))
	if raw == "" {
		return ""
	}
	return normalizeServerID(sid) + "/" + raw
}

// translationEnabledFor resolves effective enablement using strict precedence:
// Master switch -> Session override -> Agent (engine) override -> Global default.
// When the master switch is off, returns false immediately with zero allocations.
func (a *app) translationEnabledFor(sessionID, engine string) bool {
	if a == nil || !a.prefs.Translation.Enabled {
		return false
	}
	if key := translationScopedSessionKey(sessionID); key != "" && len(a.prefs.Translation.SessionOverrides) > 0 {
		if v, ok := a.prefs.Translation.SessionOverrides[key]; ok {
			return v
		}
	}
	eng := agentsvc.NormalizeEngine(engine)
	if eng != "" && len(a.prefs.Translation.AgentOverrides) > 0 {
		if v, ok := a.prefs.Translation.AgentOverrides[eng]; ok {
			return v
		}
	}
	return a.prefs.Translation.DefaultEnabled
}

// translationScopeSource returns "disabled", "session", "agent", or "global" explaining
// why translationEnabledFor resolved to its current value.
func (a *app) translationScopeSource(sessionID, engine string) string {
	if a == nil || !a.prefs.Translation.Enabled {
		return "disabled"
	}
	if key := translationScopedSessionKey(sessionID); key != "" && len(a.prefs.Translation.SessionOverrides) > 0 {
		if _, ok := a.prefs.Translation.SessionOverrides[key]; ok {
			return "session"
		}
	}
	eng := agentsvc.NormalizeEngine(engine)
	if eng != "" && len(a.prefs.Translation.AgentOverrides) > 0 {
		if _, ok := a.prefs.Translation.AgentOverrides[eng]; ok {
			return "agent"
		}
	}
	return "global"
}

func (a *app) translationAgentEnabled(engine string) bool {
	if a == nil {
		return false
	}
	eng := agentsvc.NormalizeEngine(engine)
	if eng != "" && len(a.prefs.Translation.AgentOverrides) > 0 {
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
	a.prefs.Translation.SessionOverrides[key] = enabled
	a.prefs.Translation.normalize()
	a.preferencesChanged()
	a.invalidateAllWindows()
}

func (a *app) clearTranslationSessionOverride(sessionID string) {
	if a == nil || len(a.prefs.Translation.SessionOverrides) == 0 {
		return
	}
	key := translationScopedSessionKey(sessionID)
	if key == "" {
		return
	}
	if _, ok := a.prefs.Translation.SessionOverrides[key]; ok {
		delete(a.prefs.Translation.SessionOverrides, key)
		a.preferencesChanged()
		a.invalidateAllWindows()
	}
}

func (a *app) setTranslationAgentOverride(engine string, enabled bool) {
	if a == nil {
		return
	}
	eng := agentsvc.NormalizeEngine(engine)
	if eng == "" {
		return
	}
	if a.prefs.Translation.AgentOverrides == nil {
		a.prefs.Translation.AgentOverrides = make(map[string]bool)
	}
	a.prefs.Translation.AgentOverrides[eng] = enabled
	a.preferencesChanged()
	a.invalidateAllWindows()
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
	a.preferencesChanged()
	a.invalidateAllWindows()
}

func (a *app) inheritTranslationSessionOverride(parentSessionID, childSessionID string) {
	if a == nil || !a.prefs.Translation.Enabled || len(a.prefs.Translation.SessionOverrides) == 0 {
		return
	}
	pKey := translationScopedSessionKey(parentSessionID)
	cKey := translationScopedSessionKey(childSessionID)
	if pKey == "" || cKey == "" || pKey == cKey {
		return
	}
	if v, ok := a.prefs.Translation.SessionOverrides[pKey]; ok {
		a.prefs.Translation.SessionOverrides[cKey] = v
		a.prefs.Translation.normalize()
		a.preferencesChanged()
	}
}

func (a *app) cycleTranslationReadingMode() {
	if a == nil {
		return
	}
	switch a.prefs.Translation.ReadingMode {
	case translationModeBilingual:
		a.prefs.Translation.ReadingMode = translationModeChinese
	case translationModeChinese:
		a.prefs.Translation.ReadingMode = translationModeEnglish
	default:
		a.prefs.Translation.ReadingMode = translationModeBilingual
	}
	a.preferencesChanged()
	a.invalidateAllWindows()
}

func (a *app) toggleTranslationLearning() {
	if a == nil {
		return
	}
	if !a.prefs.Translation.LearningEnabled {
		a.prefs.Translation.LearningEnabled = true
		a.prefs.Translation.LearningExpanded = true
	} else {
		a.prefs.Translation.LearningExpanded = !a.prefs.Translation.LearningExpanded
	}
	a.preferencesChanged()
	a.invalidateAllWindows()
}

func (a *app) persistTranslationAPIKey(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return translationPluginSecrets.Delete(translationSecretAPIKeyAccount)
	}
	return translationPluginSecrets.Set(translationSecretAPIKeyAccount, []byte(trimmed))
}

func (a *app) readTranslationAPIKey() (string, string) {
	raw, err := translationPluginSecrets.Get(translationSecretAPIKeyAccount)
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return "", err.Error()
	}
	return strings.TrimSpace(string(raw)), ""
}

func (a *app) ensureTranslationAPIKeyLoadedSync() string {
	a.translation.mu.Lock()
	if a.translation.apiKeyLoaded {
		key := a.translation.apiKey
		a.translation.mu.Unlock()
		return key
	}
	a.translation.mu.Unlock()

	key, errText := a.readTranslationAPIKey()
	a.translation.mu.Lock()
	a.translation.apiKeyLoaded = true
	a.translation.apiKey = key
	a.translation.hasAPIKey = key != ""
	if errText != "" {
		a.translation.apiKeyErr = errText
	}
	a.translation.mu.Unlock()
	return key
}

func (a *app) loadTranslationAPIKeyAsync() {
	if a == nil {
		return
	}
	a.translation.mu.Lock()
	loaded := a.translation.apiKeyLoaded
	a.translation.mu.Unlock()
	if loaded {
		return
	}
	go func() {
		key, errText := a.readTranslationAPIKey()
		a.postTranslationUIUpdate(func() {
			a.translation.mu.Lock()
			a.translation.apiKeyLoaded = true
			a.translation.apiKey = key
			a.translation.hasAPIKey = key != ""
			a.translation.apiKeyErr = errText
			a.translation.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) saveTranslationAPIKeyAsync(raw string) {
	if a == nil {
		return
	}
	trimmed := strings.TrimSpace(raw)
	a.translation.mu.Lock()
	a.translation.apiKeyErr = ""
	a.translation.mu.Unlock()
	go func() {
		err := a.persistTranslationAPIKey(trimmed)
		a.postTranslationUIUpdate(func() {
			a.translation.mu.Lock()
			if err != nil {
				a.translation.apiKeyErr = err.Error()
			} else {
				a.translation.apiKeyLoaded = true
				a.translation.apiKey = trimmed
				a.translation.hasAPIKey = trimmed != ""
				a.translation.apiKeyDraft = ""
				a.translation.apiKeyErr = ""
			}
			a.translation.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) translationLogPath() string {
	if p := preferencesPath(); p != "" {
		return filepath.Join(filepath.Dir(p), "logs", "translation-plugin.log")
	}
	return ""
}

func (a *app) effectiveTranslationModel() string {
	if m := strings.TrimSpace(a.prefs.Translation.Model); m != "" {
		return m
	}
	a.translation.mu.Lock()
	autoM := a.translation.autoResolvedModel
	if autoM == "" && len(a.translation.models) > 0 {
		autoM = a.translation.models[0]
	}
	a.translation.mu.Unlock()
	return autoM
}

func (a *app) newTranslateClient(overrideBaseURL, overrideModel string) *translate.Client {
	base := strings.TrimSpace(overrideBaseURL)
	if base == "" {
		base = strings.TrimSpace(a.prefs.Translation.BaseURL)
	}
	if base == "" {
		base = translate.DefaultBaseURL
	}
	normBase := strings.TrimRight(base, "/")
	model := strings.TrimSpace(overrideModel)
	if model == "" {
		model = strings.TrimSpace(a.prefs.Translation.Model)
	}
	apiKey := a.ensureTranslationAPIKeyLoadedSync()
	a.translation.mu.Lock()
	hc := a.translation.httpClient
	if model == "" && a.translation.autoResolvedModel != "" && a.translation.autoResolvedBase == normBase {
		model = a.translation.autoResolvedModel
	}
	a.translation.mu.Unlock()
	return translate.NewClient(translate.Config{
		BaseURL: base,
		Model:   model,
		APIKey:  apiKey,
		LogFile: a.translationLogPath(),
	}, hc)
}

func (a *app) refreshTranslationModelsAsync() {
	if a == nil {
		return
	}
	a.translation.mu.Lock()
	if a.translation.modelsLoading {
		a.translation.mu.Unlock()
		return
	}
	a.translation.modelsLoading = true
	a.translation.modelsErr = ""
	a.translation.mu.Unlock()
	a.invalidateAllWindows()

	baseSnap := strings.TrimRight(strings.TrimSpace(a.prefs.Translation.BaseURL), "/")
	if baseSnap == "" {
		baseSnap = translate.DefaultBaseURL
	}
	cl := a.newTranslateClient(baseSnap, "")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		models, err := cl.ListModels(ctx)
		a.postTranslationUIUpdate(func() {
			a.translation.mu.Lock()
			a.translation.modelsLoading = false
			if err != nil {
				a.translation.modelsErr = err.Error()
			} else {
				a.translation.models = models
				a.translation.modelsErr = ""
				if len(models) > 0 {
					a.translation.autoResolvedBase = baseSnap
					a.translation.autoResolvedModel = models[0]
				}
			}
			a.translation.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) testTranslationConnectionAsync() {
	if a == nil {
		return
	}
	a.translation.mu.Lock()
	if a.translation.testBusy {
		a.translation.mu.Unlock()
		return
	}
	a.translation.testBusy = true
	a.translation.testOK = false
	a.translation.testMsg = ""
	a.translation.mu.Unlock()
	a.invalidateAllWindows()

	baseSnap := strings.TrimRight(strings.TrimSpace(a.prefs.Translation.BaseURL), "/")
	if baseSnap == "" {
		baseSnap = translate.DefaultBaseURL
	}
	// Pass explicit model directly (do not mask empty model with cached autoResolvedModel during TestConnection).
	explicitModel := strings.TrimSpace(a.prefs.Translation.Model)
	apiKey := a.ensureTranslationAPIKeyLoadedSync()
	a.translation.mu.Lock()
	hc := a.translation.httpClient
	a.translation.mu.Unlock()
	cl := translate.NewClient(translate.Config{
		BaseURL: baseSnap,
		Model:   explicitModel,
		APIKey:  apiKey,
		LogFile: a.translationLogPath(),
	}, hc)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		models, chosen, err := cl.TestConnection(ctx)
		a.postTranslationUIUpdate(func() {
			a.translation.mu.Lock()
			a.translation.testBusy = false
			if err != nil {
				a.translation.testOK = false
				a.translation.testMsg = err.Error()
			} else {
				a.translation.testOK = true
				if len(models) > 0 {
					a.translation.models = models
					a.translation.autoResolvedBase = baseSnap
					a.translation.autoResolvedModel = models[0]
				}
				if chosen != "" {
					a.translation.testMsg = chosen
				} else {
					a.translation.testMsg = "OK"
				}
			}
			a.translation.mu.Unlock()
			a.invalidateAllWindows()
		})
	}()
}

// runChatBeforeSendTranslation runs synchronously (off the UI thread) before sending
// a user message to kongd. It never mutates agent hooks or provider drivers.
func (a *app) runChatBeforeSendTranslation(ctx context.Context, in chatBeforeSendInput) (chatBeforeSendResult, error) {
	if a == nil || in.SkipTransform || !a.translationEnabledFor(in.SessionID, in.Engine) {
		return chatBeforeSendResult{SentPrompt: in.Prompt}, nil
	}
	guidance := translate.EnglishReplyGuidance()
	if !translate.ShouldTranslateInput(in.Prompt) {
		// Even if the prompt is already English (and not a / or ! command), keep English reply guidance active.
		trimmed := strings.TrimSpace(in.Prompt)
		if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "!") {
			return chatBeforeSendResult{SentPrompt: in.Prompt}, nil
		}
		return chatBeforeSendResult{
			SentPrompt:   in.Prompt,
			ExtraContext: guidance,
		}, nil
	}

	// Snapshot config before running network calls so UI edits cannot race this goroutine.
	trCfg := a.prefs.Translation
	normBase := strings.TrimRight(strings.TrimSpace(trCfg.BaseURL), "/")
	if normBase == "" {
		normBase = translate.DefaultBaseURL
	}
	cl := a.newTranslateClient(normBase, trCfg.Model)
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return chatBeforeSendResult{}, translationSendError{err: err}
	}
	a.translation.mu.Lock()
	if strings.TrimSpace(trCfg.Model) == "" && resolvedModel != "" {
		a.translation.autoResolvedBase = normBase
		a.translation.autoResolvedModel = resolvedModel
	}
	a.translation.mu.Unlock()

	sentEN, err := cl.TranslateToEnglish(ctx, in.Prompt)
	if err != nil {
		return chatBeforeSendResult{}, translationSendError{err: err}
	}
	ov := &agentsvc.TurnItemOverlay{
		PluginID:     translationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		SourceLang:   trCfg.SourceLang,
		TargetLang:   trCfg.TargetLang,
		OriginalText: in.Prompt,
		Translated:   sentEN,
		ProviderKey:  translate.ProviderKey(normBase, resolvedModel, trCfg.LearningEnabled),
		UpdatedAtMs:  time.Now().UnixMilli(),
	}
	return chatBeforeSendResult{
		Transformed:  true,
		SentPrompt:   sentEN,
		UserOverlay:  ov,
		ExtraContext: guidance,
	}, nil
}

func (a *app) recordPendingUserTranslation(sessionID, blockID, sentPrompt string, ov *agentsvc.TurnItemOverlay, extraCtx string) {
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	if ov != nil && strings.TrimSpace(sentPrompt) != "" {
		trimmed := strings.TrimSpace(sentPrompt)
		if a.translation.pendingUserOverlay == nil {
			a.translation.pendingUserOverlay = make(map[string]*agentsvc.TurnItemOverlay)
		}
		key := strings.TrimSpace(sessionID) + "\x00" + trimmed
		a.translation.pendingUserOverlay[key] = ov.Clone()
		if blockID != "" {
			a.translation.pendingUserOverlay["blk:"+blockID+"\x00"+trimmed] = ov.Clone()
		}
		// Keep a bounded recent mapping of sentPrompt -> UserOverlay so queued-turn edit,
		// send/RPC error recovery, and late server-echoed user items always recover the
		// user's original prompt even after pendingUserOverlay is consumed.
		if a.translation.queuedUserOverlay == nil {
			a.translation.queuedUserOverlay = make(map[string]*agentsvc.TurnItemOverlay)
		}
		if len(a.translation.queuedUserOverlay) > 256 {
			a.translation.queuedUserOverlay = make(map[string]*agentsvc.TurnItemOverlay)
		}
		if strings.TrimSpace(sessionID) != "" {
			a.translation.queuedUserOverlay[key] = ov.Clone()
		}
		if blockID != "" {
			a.translation.queuedUserOverlay["blk:"+blockID+"\x00"+trimmed] = ov.Clone()
		}
	}
	if strings.TrimSpace(extraCtx) != "" {
		if a.translation.pendingExtraCtx == nil {
			a.translation.pendingExtraCtx = make(map[string]string)
		}
		if sessionID != "" {
			a.translation.pendingExtraCtx["sess:"+sessionID] = extraCtx
		}
		if blockID != "" {
			a.translation.pendingExtraCtx["blk:"+blockID] = extraCtx
		}
	}
}

func (a *app) consumePendingExtraContext(sessionID, blockID string) string {
	if a == nil {
		return ""
	}
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	if len(a.translation.pendingExtraCtx) == 0 {
		return ""
	}
	if sessionID != "" {
		if v, ok := a.translation.pendingExtraCtx["sess:"+sessionID]; ok {
			delete(a.translation.pendingExtraCtx, "sess:"+sessionID)
			if blockID != "" {
				delete(a.translation.pendingExtraCtx, "blk:"+blockID)
			}
			return v
		}
	}
	if blockID != "" {
		if v, ok := a.translation.pendingExtraCtx["blk:"+blockID]; ok {
			delete(a.translation.pendingExtraCtx, "blk:"+blockID)
			return v
		}
	}
	return ""
}

func (a *app) consumePendingUserOverlay(sessionID, blockID, sentPrompt string) *agentsvc.TurnItemOverlay {
	if a == nil || strings.TrimSpace(sentPrompt) == "" {
		return nil
	}
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	if len(a.translation.pendingUserOverlay) == 0 {
		return nil
	}
	trimmed := strings.TrimSpace(sentPrompt)
	if sessionID != "" {
		k := strings.TrimSpace(sessionID) + "\x00" + trimmed
		if ov, ok := a.translation.pendingUserOverlay[k]; ok {
			delete(a.translation.pendingUserOverlay, k)
			return ov.Clone()
		}
	}
	if blockID != "" {
		k := "blk:" + blockID + "\x00" + trimmed
		if ov, ok := a.translation.pendingUserOverlay[k]; ok {
			delete(a.translation.pendingUserOverlay, k)
			return ov.Clone()
		}
	}
	return nil
}

func (a *app) userOverlayContentHash(ov *agentsvc.TurnItemOverlay, sentPrompt string) string {
	provKey := ""
	if ov != nil {
		provKey = ov.ProviderKey
	}
	base := strings.TrimSpace(sentPrompt)
	if base == "" && ov != nil {
		base = strings.TrimSpace(ov.Translated)
	}
	return translate.ContentHash(provKey, "zh->en", base)
}

func (a *app) attachAndPersistPendingUserOverlay(sessionID, blockID, sentPrompt string, item *agentRenderItem) *agentsvc.TurnItemOverlay {
	uOv := a.consumePendingUserOverlay(sessionID, blockID, sentPrompt)
	if uOv == nil {
		return nil
	}
	if item != nil {
		if item.ExtensionOverlays == nil {
			item.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
		}
		item.ExtensionOverlays[translationPluginID] = uOv.Clone()
	}
	if strings.TrimSpace(sessionID) != "" {
		a.persistTranslationOverlayAsync(sessionID, "", a.userOverlayContentHash(uOv, sentPrompt), *uOv)
	}
	return uOv
}

func (a *app) recordQueuedUserOverlay(sessionID, sentPrompt string, ov *agentsvc.TurnItemOverlay) {
	if a == nil || ov == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(sentPrompt) == "" {
		return
	}
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	if a.translation.queuedUserOverlay == nil {
		a.translation.queuedUserOverlay = make(map[string]*agentsvc.TurnItemOverlay)
	}
	if len(a.translation.queuedUserOverlay) > 128 {
		a.translation.queuedUserOverlay = make(map[string]*agentsvc.TurnItemOverlay)
	}
	a.translation.queuedUserOverlay[strings.TrimSpace(sessionID)+"\x00"+strings.TrimSpace(sentPrompt)] = ov.Clone()
}

func (a *app) lookupQueuedUserOverlay(sessionID, sentPrompt string) *agentsvc.TurnItemOverlay {
	if a == nil || strings.TrimSpace(sentPrompt) == "" {
		return nil
	}
	trimmed := strings.TrimSpace(sentPrompt)
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	if strings.TrimSpace(sessionID) != "" {
		if ov := a.translation.queuedUserOverlay[strings.TrimSpace(sessionID)+"\x00"+trimmed]; ov != nil {
			return ov.Clone()
		}
	}
	return nil
}

// userOriginalPromptForSent returns the user's original (pre-translation) prompt
// for a translated sent prompt if recorded in this session/pane, falling back to sentPrompt.
// It intentionally does not gate on Translation.Enabled or ReadingMode so re-editing
// or recovering a failed send always restores what the user originally typed.
func (a *app) userOriginalPromptForSent(sessionID, blockID, sentPrompt string) string {
	if a == nil || strings.TrimSpace(sentPrompt) == "" {
		return sentPrompt
	}
	trimmed := strings.TrimSpace(sentPrompt)
	a.translation.mu.Lock()
	defer a.translation.mu.Unlock()
	lookup := func(m map[string]*agentsvc.TurnItemOverlay) string {
		if len(m) == 0 {
			return ""
		}
		if sid := strings.TrimSpace(sessionID); sid != "" {
			if ov := m[sid+"\x00"+trimmed]; ov != nil && strings.TrimSpace(ov.OriginalText) != "" {
				return ov.OriginalText
			}
		}
		if blockID != "" {
			if ov := m["blk:"+blockID+"\x00"+trimmed]; ov != nil && strings.TrimSpace(ov.OriginalText) != "" {
				return ov.OriginalText
			}
		}
		return ""
	}
	if orig := lookup(a.translation.queuedUserOverlay); orig != "" {
		return orig
	}
	if orig := lookup(a.translation.pendingUserOverlay); orig != "" {
		return orig
	}
	return sentPrompt
}

// userOriginalPromptForItem returns the user's original (pre-translation) prompt
// for a timeline user item (from its persisted user_translation overlay or session
// cache), falling back to item.Text. Used for rollback/re-edit so the composer is
// always repopulated with what the user originally typed.
func (a *app) userOriginalPromptForItem(sessionID string, item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	if item.ExtensionOverlays != nil {
		if ov := item.ExtensionOverlays[translationPluginID]; ov != nil && ov.Kind == "user_translation" {
			if strings.TrimSpace(ov.OriginalText) != "" {
				return ov.OriginalText
			}
		}
	}
	return a.userOriginalPromptForSent(sessionID, "", item.Text)
}

// bindRealUserItemOverlay ensures a live server-echoed user item inherits any
// recorded user_translation overlay (preserving OriginalText) and binds the real
// server item.ID in kongd's persistent OverlayStore.
func (a *app) bindRealUserItemOverlay(sessionID string, item *agentRenderItem) {
	if a == nil || item == nil || item.Kind != "user" || strings.TrimSpace(sessionID) == "" {
		return
	}
	var ov *agentsvc.TurnItemOverlay
	if item.ExtensionOverlays != nil {
		ov = item.ExtensionOverlays[translationPluginID]
	}
	if ov == nil {
		ov = a.consumePendingUserOverlay(sessionID, "", item.Text)
		if ov == nil {
			ov = a.lookupQueuedUserOverlay(sessionID, item.Text)
		}
		if ov != nil {
			if item.ExtensionOverlays == nil {
				item.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
			}
			item.ExtensionOverlays[translationPluginID] = ov.Clone()
		}
	}
	if ov != nil && ov.Kind == "user_translation" && strings.TrimSpace(item.ID) != "" && !item.optimistic {
		bindKey := strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(item.ID)
		a.translation.mu.Lock()
		already := a.translation.boundUserOverlayIDs[bindKey]
		if !already {
			if a.translation.boundUserOverlayIDs == nil || len(a.translation.boundUserOverlayIDs) > 512 {
				a.translation.boundUserOverlayIDs = make(map[string]bool)
			}
			a.translation.boundUserOverlayIDs[bindKey] = true
		}
		a.translation.mu.Unlock()
		if !already {
			a.persistTranslationOverlayAsync(sessionID, item.ID, a.userOverlayContentHash(ov, item.Text), *ov)
		}
	}
}

func (a *app) lookupCachedTranslationOverlay(ctx context.Context, sessionID, contentHash string) (*agentsvc.TurnItemOverlay, bool) {
	if a == nil || strings.TrimSpace(contentHash) == "" {
		return nil, false
	}
	sid, _ := splitServerEntityID(sessionID)
	a.translation.mu.Lock()
	customFn := a.translation.lookupOverlayFn
	a.translation.mu.Unlock()
	if customFn != nil {
		return customFn(ctx, sid, contentHash)
	}
	if !a.runtimeReady {
		return nil, false
	}
	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var out kongd.PluginOverlayGetOutput
	_, _, err := a.callAgentRPCWithGeneration(qCtx, sid, "plugin.overlay.get", kongd.PluginOverlayGetInput{
		PluginID:    translationPluginID,
		ContentHash: strings.TrimSpace(contentHash),
	}, &out)
	if err != nil || !out.Found || out.Overlay == nil {
		return nil, false
	}
	return out.Overlay.Clone(), true
}

func (a *app) persistTranslationOverlayAsync(sessionID, itemID, contentHash string, ov agentsvc.TurnItemOverlay) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if strings.TrimSpace(itemID) == "" && strings.TrimSpace(contentHash) == "" {
		contentHash = a.userOverlayContentHash(&ov, ov.Translated)
	}
	sid, rawSessID := splitServerEntityID(sessionID)
	a.translation.mu.Lock()
	customFn := a.translation.persistOverlayFn
	a.translation.mu.Unlock()
	if customFn != nil {
		go customFn(context.Background(), sid, rawSessID, itemID, contentHash, ov)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		in := kongd.PluginOverlayPutInput{
			PluginID:    translationPluginID,
			SessionID:   rawSessID,
			ItemID:      strings.TrimSpace(itemID),
			ContentHash: strings.TrimSpace(contentHash),
			Overlay:     ov,
		}
		_, _, _ = a.callAgentRPCWithGeneration(ctx, sid, "plugin.overlay.put", in, nil)
	}()
}

// observeCompletedTurnItemForTranslation triggers asynchronous reply translation for
// completed assistant/commentary items on eligible main sessions without polluting history.
func (a *app) observeCompletedTurnItemForTranslation(sessionID, engine string, sv *agentSessionView, ri *agentRenderItem) {
	if a == nil || sv == nil || ri == nil || !a.prefs.Translation.Enabled {
		return
	}
	if ri.Kind != "assistant" && ri.Kind != "commentary" {
		return
	}
	if strings.TrimSpace(ri.Text) == "" {
		return
	}
	if sess, ok := a.agentFindSession(sessionID); ok {
		if sess.IsProviderNativeSubagent() || sess.IsSwarmChild() {
			return
		}
		if engine == "" {
			engine = sess.EffectiveEngine()
		}
	}
	if !a.translationEnabledFor(sessionID, engine) {
		return
	}
	if !translate.ShouldTranslateReply(ri.Text) {
		return
	}
	a.requestItemTranslation(sessionID, engine, sv, ri, false)
}

// requestItemTranslation translates one assistant/commentary TurnItem asynchronously.
// When force is false, already-ready overlays for the current provider configuration are reused.
func (a *app) requestItemTranslation(sessionID, engine string, sv *agentSessionView, ri *agentRenderItem, force bool) {
	if a == nil || sv == nil || ri == nil || strings.TrimSpace(ri.Text) == "" {
		return
	}
	if ri.Kind != "assistant" && ri.Kind != "commentary" {
		return
	}
	trSnap := a.prefs.Translation
	learning := trSnap.LearningEnabled
	baseURL := strings.TrimRight(strings.TrimSpace(trSnap.BaseURL), "/")
	if baseURL == "" {
		baseURL = translate.DefaultBaseURL
	}
	explicitModel := strings.TrimSpace(trSnap.Model)
	srcLang := trSnap.SourceLang
	dstLang := trSnap.TargetLang
	model := a.effectiveTranslationModel()
	provKey := translate.ProviderKey(baseURL, model, learning)

	if !force && ri.ExtensionOverlays != nil {
		if existing := ri.ExtensionOverlays[translationPluginID]; existing != nil {
			if existing.Status == "translating" {
				return
			}
			if existing.Status == "ready" && (existing.ProviderKey == "" || existing.ProviderKey == provKey) {
				return
			}
		}
	}

	flightKey := sessionID + "\x00" + ri.ID
	a.translation.mu.Lock()
	if a.translation.inFlightItems == nil {
		a.translation.inFlightItems = make(map[string]bool)
	}
	if a.translation.inFlightItems[flightKey] {
		a.translation.mu.Unlock()
		return
	}
	a.translation.inFlightItems[flightKey] = true
	a.translation.mu.Unlock()

	if ri.ExtensionOverlays == nil {
		ri.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
	}
	ri.ExtensionOverlays[translationPluginID] = &agentsvc.TurnItemOverlay{
		PluginID:    translationPluginID,
		Kind:        "assistant_translation",
		Status:      "translating",
		SourceLang:  dstLang,
		TargetLang:  srcLang,
		ProviderKey: provKey,
		UpdatedAtMs: time.Now().UnixMilli(),
	}
	sv.contentSeq++
	a.invalidateAllWindows()

	sourceText := ri.Text
	itemID := ri.ID
	cl := a.newTranslateClient(baseURL, explicitModel)
	sem := a.translationWorkerSem()

	resolveLiveItem := func() (*agentSessionView, *agentRenderItem) {
		liveSV := a.agent.sessions[sessionID]
		if liveSV == nil {
			liveSV = sv
		}
		if liveSV == nil {
			return nil, nil
		}
		if itemID != "" {
			if found := liveSV.lookupRenderItem("", itemID); found != nil {
				return liveSV, found
			}
		}
		for i := len(liveSV.items) - 1; i >= 0; i-- {
			it := liveSV.items[i]
			if it != nil && (it.Kind == "assistant" || it.Kind == "commentary") && it.Text == sourceText {
				return liveSV, it
			}
		}
		return liveSV, ri
	}

	go func() {
		sem <- struct{}{}
		defer func() {
			<-sem
			a.translation.mu.Lock()
			delete(a.translation.inFlightItems, flightKey)
			a.translation.mu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()

		resolvedModel, rErr := cl.ResolveModel(ctx)
		if rErr != nil {
			a.finishItemTranslationError(resolveLiveItem, provKey, rErr)
			return
		}
		actualProvKey := translate.ProviderKey(baseURL, resolvedModel, learning)
		contentHash := translate.ContentHash(actualProvKey, "en->zh", sourceText)

		if !force {
			if cached, ok := a.lookupCachedTranslationOverlay(ctx, sessionID, contentHash); ok && cached != nil && cached.Status == "ready" {
				ov := *cached.Clone()
				ov.UpdatedAtMs = time.Now().UnixMilli()
				a.postTranslationUIUpdate(func() {
					a.translation.mu.Lock()
					if explicitModel == "" && resolvedModel != "" {
						a.translation.autoResolvedBase = baseURL
						a.translation.autoResolvedModel = resolvedModel
					}
					a.translation.mu.Unlock()
					liveSV, liveRI := resolveLiveItem()
					if liveSV == nil || liveRI == nil {
						return
					}
					if liveRI.ExtensionOverlays == nil {
						liveRI.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
					}
					liveRI.ExtensionOverlays[translationPluginID] = ov.Clone()
					liveSV.contentSeq++
					a.invalidateAllWindows()
				})
				a.persistTranslationOverlayAsync(sessionID, itemID, contentHash, ov)
				return
			}
		}

		var streamFlushMu sync.Mutex
		var lastStreamFlush time.Time
		var pendingPartial string
		var flushTimer *time.Timer
		dispatchPartial := func(pText string) {
			a.postTranslationUIUpdate(func() {
				liveSV, liveRI := resolveLiveItem()
				if liveSV == nil || liveRI == nil || liveRI.ExtensionOverlays == nil {
					return
				}
				cur := liveRI.ExtensionOverlays[translationPluginID]
				if cur == nil || cur.Status != "translating" || cur.Translated == pText {
					return
				}
				cur.Translated = pText
				cur.ReadingText = pText
				cur.UpdatedAtMs = time.Now().UnixMilli()
				liveSV.contentSeq++
				a.invalidateAllWindows()
			})
		}
		defer func() {
			streamFlushMu.Lock()
			if flushTimer != nil {
				flushTimer.Stop()
				flushTimer = nil
			}
			streamFlushMu.Unlock()
		}()
		res, err := cl.AnalyzeToChineseStream(ctx, sourceText, learning, func(partial string) {
			const minInterval = 45 * time.Millisecond
			streamFlushMu.Lock()
			now := time.Now()
			if lastStreamFlush.IsZero() || now.Sub(lastStreamFlush) >= minInterval {
				lastStreamFlush = now
				pendingPartial = ""
				if flushTimer != nil {
					flushTimer.Stop()
					flushTimer = nil
				}
				streamFlushMu.Unlock()
				dispatchPartial(partial)
				return
			}
			pendingPartial = partial
			if flushTimer == nil {
				wait := minInterval - now.Sub(lastStreamFlush)
				flushTimer = time.AfterFunc(wait, func() {
					streamFlushMu.Lock()
					pText := pendingPartial
					pendingPartial = ""
					flushTimer = nil
					if pText != "" {
						lastStreamFlush = time.Now()
					}
					streamFlushMu.Unlock()
					if pText != "" {
						dispatchPartial(pText)
					}
				})
			}
			streamFlushMu.Unlock()
		})
		if err != nil {
			a.finishItemTranslationError(resolveLiveItem, actualProvKey, err)
			return
		}

		phrases := make([]agentsvc.TranslationPhrase, 0, len(res.Phrases))
		for _, p := range res.Phrases {
			phrases = append(phrases, agentsvc.TranslationPhrase{
				Expression: p.Expression,
				Meaning:    p.Meaning,
				Example:    p.Example,
			})
		}
		ov := agentsvc.TurnItemOverlay{
			PluginID:    translationPluginID,
			Kind:        "assistant_translation",
			Status:      "ready",
			SourceLang:  dstLang,
			TargetLang:  srcLang,
			Translated:  res.Translation,
			ReadingText: res.ReadingText,
			Phrases:     phrases,
			ProviderKey: actualProvKey,
			UpdatedAtMs: time.Now().UnixMilli(),
		}
		a.postTranslationUIUpdate(func() {
			a.translation.mu.Lock()
			if explicitModel == "" && resolvedModel != "" {
				a.translation.autoResolvedBase = baseURL
				a.translation.autoResolvedModel = resolvedModel
			}
			a.translation.mu.Unlock()
			liveSV, liveRI := resolveLiveItem()
			if liveSV == nil || liveRI == nil {
				return
			}
			if liveRI.ExtensionOverlays == nil {
				liveRI.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
			}
			liveRI.ExtensionOverlays[translationPluginID] = ov.Clone()
			liveSV.contentSeq++
			a.invalidateAllWindows()
		})
		a.persistTranslationOverlayAsync(sessionID, itemID, contentHash, ov)
	}()
}

func (a *app) finishItemTranslationError(resolveLiveItem func() (*agentSessionView, *agentRenderItem), provKey string, err error) {
	if err == nil {
		return
	}
	errMsg := strings.TrimSpace(err.Error())
	a.postTranslationUIUpdate(func() {
		liveSV, liveRI := resolveLiveItem()
		if liveSV == nil || liveRI == nil {
			return
		}
		if liveRI.ExtensionOverlays == nil {
			liveRI.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
		}
		liveRI.ExtensionOverlays[translationPluginID] = &agentsvc.TurnItemOverlay{
			PluginID:    translationPluginID,
			Kind:        "assistant_translation",
			Status:      "error",
			Error:       errMsg,
			ProviderKey: provKey,
			UpdatedAtMs: time.Now().UnixMilli(),
		}
		liveSV.contentSeq++
		a.invalidateAllWindows()
	})
}

func (a *app) applyAgentExtensionOverlayEvent(sv *agentSessionView, ev agentsvc.SessionEvent) {
	if sv == nil || ev.Overlay == nil {
		return
	}
	pid := strings.TrimSpace(ev.Overlay.PluginID)
	if pid == "" {
		pid = translationPluginID
	}
	var target *agentRenderItem
	if strings.TrimSpace(ev.ItemID) != "" {
		target = sv.lookupRenderItem("", ev.ItemID)
	}
	if target == nil && ev.Overlay.Kind == "user_translation" && strings.TrimSpace(ev.Overlay.Translated) != "" {
		want := strings.TrimSpace(ev.Overlay.Translated)
		for i := len(sv.items) - 1; i >= 0; i-- {
			it := sv.items[i]
			if it != nil && it.Kind == "user" && strings.TrimSpace(it.Text) == want {
				target = it
				break
			}
		}
	}
	if target == nil {
		return
	}
	if target.ExtensionOverlays == nil {
		target.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
	}
	target.ExtensionOverlays[pid] = ev.Overlay.Clone()
	sv.contentSeq++
}

func (a *app) isTranslationBeforeSendCandidate(blk *UIBlock, pv *agentPaneView, prompt string) bool {
	if a == nil || blk == nil || !a.prefs.Translation.Enabled {
		return false
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if sess.IsProviderNativeSubagent() || sess.IsSwarmChild() {
				return false
			}
		}
	}
	eng := a.effectivePaneEngine(blk, pv)
	return a.translationEnabledFor(blk.SessionID, eng)
}

type agentTranslationSelectionPopup struct {
	reqID       uint64
	sourceText  string
	direction   string // "en_to_zh" or "zh_to_en"
	anchor      ui.Rect
	loading     bool
	translation string
	phrases     []agentsvc.TranslationPhrase
	errText     string
	copiedUntil time.Time
	cancel      context.CancelFunc
}

func (p *agentTranslationSelectionPopup) cancelStream() {
	if p != nil && p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

// translationSelectionDirection chooses zh_to_en when the selected snippet is
// predominantly Chinese (Han), and en_to_zh otherwise.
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

// startSelectionTranslation launches an ephemeral streaming on-demand translation
// for the selected timeline text without touching chat history or sidecar overlays.
func (a *app) startSelectionTranslation(pv *agentPaneView, rawText string, anchor ui.Rect) {
	if a == nil || pv == nil || !a.prefs.Translation.Enabled {
		return
	}
	text := strings.TrimSpace(rawText)
	if text == "" {
		return
	}
	if pv.transSelectionPopup != nil {
		pv.transSelectionPopup.cancelStream()
	}
	pv.transReqSeq++
	reqID := pv.transReqSeq
	dir := translationSelectionDirection(text)
	learning := a.prefs.Translation.LearningEnabled
	baseURL := strings.TrimRight(strings.TrimSpace(a.prefs.Translation.BaseURL), "/")
	if baseURL == "" {
		baseURL = translate.DefaultBaseURL
	}
	explicitModel := strings.TrimSpace(a.prefs.Translation.Model)

	streamCtx, streamCancel := context.WithTimeout(context.Background(), 180*time.Second)
	pv.transSelectionPopup = &agentTranslationSelectionPopup{
		reqID:      reqID,
		sourceText: text,
		direction:  dir,
		anchor:     anchor,
		loading:    true,
		cancel:     streamCancel,
	}
	a.invalidateAllWindows()

	sem := a.translationWorkerSem()
	go func() {
		defer streamCancel()
		select {
		case sem <- struct{}{}:
		case <-streamCtx.Done():
			return
		}
		defer func() { <-sem }()

		cl := a.newTranslateClient("", "")
		resolvedModel, err := cl.ResolveModel(streamCtx)
		if err != nil {
			if errors.Is(streamCtx.Err(), context.Canceled) {
				return
			}
			a.finishSelectionTranslation(pv, reqID, baseURL, explicitModel, "", "", nil, err)
			return
		}

		var selFlushMu sync.Mutex
		var lastFlush time.Time
		var pendingSel string
		var selTimer *time.Timer
		dispatchSelPartial := func(pText string) {
			a.postTranslationUIUpdate(func() {
				pop := pv.transSelectionPopup
				if pop == nil || pop.reqID != reqID || !pop.loading || pop.translation == pText {
					return
				}
				pop.translation = pText
				a.invalidateAllWindows()
			})
		}
		defer func() {
			selFlushMu.Lock()
			if selTimer != nil {
				selTimer.Stop()
				selTimer = nil
			}
			selFlushMu.Unlock()
		}()
		emitPartial := func(partial string) {
			const minInterval = 40 * time.Millisecond
			selFlushMu.Lock()
			now := time.Now()
			if lastFlush.IsZero() || now.Sub(lastFlush) >= minInterval {
				lastFlush = now
				pendingSel = ""
				if selTimer != nil {
					selTimer.Stop()
					selTimer = nil
				}
				selFlushMu.Unlock()
				dispatchSelPartial(partial)
				return
			}
			pendingSel = partial
			if selTimer == nil {
				wait := minInterval - now.Sub(lastFlush)
				selTimer = time.AfterFunc(wait, func() {
					selFlushMu.Lock()
					pText := pendingSel
					pendingSel = ""
					selTimer = nil
					if pText != "" {
						lastFlush = time.Now()
					}
					selFlushMu.Unlock()
					if pText != "" {
						dispatchSelPartial(pText)
					}
				})
			}
			selFlushMu.Unlock()
		}

		if dir == "zh_to_en" {
			out, trErr := cl.TranslateToEnglishStream(streamCtx, text, emitPartial)
			if errors.Is(streamCtx.Err(), context.Canceled) {
				return
			}
			a.finishSelectionTranslation(pv, reqID, baseURL, explicitModel, resolvedModel, out, nil, trErr)
			return
		}
		res, trErr := cl.AnalyzeToChineseStream(streamCtx, text, learning, emitPartial)
		if errors.Is(streamCtx.Err(), context.Canceled) {
			return
		}
		if trErr != nil {
			a.finishSelectionTranslation(pv, reqID, baseURL, explicitModel, resolvedModel, "", nil, trErr)
			return
		}
		phrases := make([]agentsvc.TranslationPhrase, 0, len(res.Phrases))
		for _, p := range res.Phrases {
			phrases = append(phrases, agentsvc.TranslationPhrase{
				Expression: p.Expression,
				Meaning:    p.Meaning,
				Example:    p.Example,
			})
		}
		out := strings.TrimSpace(res.ReadingText)
		if out == "" {
			out = strings.TrimSpace(res.Translation)
		}
		a.finishSelectionTranslation(pv, reqID, baseURL, explicitModel, resolvedModel, out, phrases, nil)
	}()
}

func (a *app) finishSelectionTranslation(
	pv *agentPaneView,
	reqID uint64,
	baseURL, explicitModel, resolvedModel, translated string,
	phrases []agentsvc.TranslationPhrase,
	err error,
) {
	a.postTranslationUIUpdate(func() {
		if explicitModel == "" && resolvedModel != "" {
			a.translation.mu.Lock()
			a.translation.autoResolvedBase = baseURL
			a.translation.autoResolvedModel = resolvedModel
			a.translation.mu.Unlock()
		}
		pop := pv.transSelectionPopup
		if pop == nil || pop.reqID != reqID {
			return
		}
		pop.loading = false
		if err != nil {
			pop.errText = strings.TrimSpace(err.Error())
		} else {
			pop.errText = ""
			pop.translation = strings.TrimSpace(translated)
			pop.phrases = phrases
		}
		a.invalidateAllWindows()
	})
}
