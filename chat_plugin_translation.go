package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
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
	baseURLDraft       string
	modelDraft         string
	draftsInitialized  bool
	models             []string
	modelsLoading      bool
	modelsErr          string
	testBusy           bool
	testOK             bool
	testMsg            string
	autoResolvedModel  string
	inFlightItems      map[string]bool // sessionID + "\x00" + itemID
	pendingUserOverlay map[string]*agentsvc.TurnItemOverlay
	pendingExtraCtx    map[string]string // blockID or sessionID -> extra_context for the next turn send
	sem                chan struct{}
	httpClient         *http.Client
	dispatchMain       func(func())
	persistOverlayFn   func(ctx context.Context, serverID, sessionID, itemID, contentHash string, ov agentsvc.TurnItemOverlay)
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
	model := strings.TrimSpace(overrideModel)
	if model == "" {
		model = strings.TrimSpace(a.prefs.Translation.Model)
	}
	apiKey := a.ensureTranslationAPIKeyLoadedSync()
	a.translation.mu.Lock()
	hc := a.translation.httpClient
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

	cl := a.newTranslateClient("", "")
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

	cl := a.newTranslateClient("", "")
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
					if a.translation.autoResolvedModel == "" {
						a.translation.autoResolvedModel = models[0]
					}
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

	cl := a.newTranslateClient("", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return chatBeforeSendResult{}, err
	}
	a.translation.mu.Lock()
	if a.prefs.Translation.Model == "" && resolvedModel != "" {
		a.translation.autoResolvedModel = resolvedModel
	}
	a.translation.mu.Unlock()

	sentEN, err := cl.TranslateToEnglish(ctx, in.Prompt)
	if err != nil {
		return chatBeforeSendResult{}, err
	}
	ov := &agentsvc.TurnItemOverlay{
		PluginID:     translationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		SourceLang:   a.prefs.Translation.SourceLang,
		TargetLang:   a.prefs.Translation.TargetLang,
		OriginalText: in.Prompt,
		Translated:   sentEN,
		ProviderKey:  translate.ProviderKey(a.prefs.Translation.BaseURL, resolvedModel, a.prefs.Translation.LearningEnabled),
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
		if a.translation.pendingUserOverlay == nil {
			a.translation.pendingUserOverlay = make(map[string]*agentsvc.TurnItemOverlay)
		}
		key := strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(sentPrompt)
		a.translation.pendingUserOverlay[key] = ov.Clone()
		if blockID != "" {
			a.translation.pendingUserOverlay["blk:"+blockID+"\x00"+strings.TrimSpace(sentPrompt)] = ov.Clone()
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

func (a *app) persistTranslationOverlayAsync(sessionID, itemID, contentHash string, ov agentsvc.TurnItemOverlay) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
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
	learning := a.prefs.Translation.LearningEnabled
	baseURL := a.prefs.Translation.BaseURL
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
		SourceLang:  a.prefs.Translation.TargetLang,
		TargetLang:  a.prefs.Translation.SourceLang,
		ProviderKey: provKey,
		UpdatedAtMs: time.Now().UnixMilli(),
	}
	sv.contentSeq++
	a.invalidateAllWindows()

	sourceText := ri.Text
	itemID := ri.ID
	cl := a.newTranslateClient("", "")
	sem := a.translationWorkerSem()

	go func() {
		sem <- struct{}{}
		defer func() {
			<-sem
			a.translation.mu.Lock()
			delete(a.translation.inFlightItems, flightKey)
			a.translation.mu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
		defer cancel()

		resolvedModel, rErr := cl.ResolveModel(ctx)
		if rErr != nil {
			a.finishItemTranslationError(sv, ri, provKey, rErr)
			return
		}
		actualProvKey := translate.ProviderKey(baseURL, resolvedModel, learning)
		res, err := cl.AnalyzeToChinese(ctx, sourceText, learning)
		if err != nil {
			a.finishItemTranslationError(sv, ri, actualProvKey, err)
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
			SourceLang:  a.prefs.Translation.TargetLang,
			TargetLang:  a.prefs.Translation.SourceLang,
			Translated:  res.Translation,
			ReadingText: res.ReadingText,
			Phrases:     phrases,
			ProviderKey: actualProvKey,
			UpdatedAtMs: time.Now().UnixMilli(),
		}
		contentHash := translate.ContentHash(actualProvKey, "en->zh", sourceText)
		a.postTranslationUIUpdate(func() {
			a.translation.mu.Lock()
			if a.prefs.Translation.Model == "" && resolvedModel != "" {
				a.translation.autoResolvedModel = resolvedModel
			}
			a.translation.mu.Unlock()
			if ri.ExtensionOverlays == nil {
				ri.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
			}
			ri.ExtensionOverlays[translationPluginID] = ov.Clone()
			sv.contentSeq++
			a.invalidateAllWindows()
		})
		a.persistTranslationOverlayAsync(sessionID, itemID, contentHash, ov)
	}()
}

func (a *app) finishItemTranslationError(sv *agentSessionView, ri *agentRenderItem, provKey string, err error) {
	if err == nil {
		return
	}
	errMsg := strings.TrimSpace(err.Error())
	a.postTranslationUIUpdate(func() {
		if ri.ExtensionOverlays == nil {
			ri.ExtensionOverlays = make(map[string]*agentsvc.TurnItemOverlay, 1)
		}
		ri.ExtensionOverlays[translationPluginID] = &agentsvc.TurnItemOverlay{
			PluginID:    translationPluginID,
			Kind:        "assistant_translation",
			Status:      "error",
			Error:       errMsg,
			ProviderKey: provKey,
			UpdatedAtMs: time.Now().UnixMilli(),
		}
		sv.contentSeq++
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
