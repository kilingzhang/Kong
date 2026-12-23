//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/citation"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/translate"
)

const (
	serverTranslationMaxWorkers = 2
	// serverDocumentRequests is how many requests for documents the model gets
	// at a time from all windows and devices that read through this node. They
	// have their own limit so that a long file never holds up replies.
	serverDocumentRequests = 2
)

// translatePlugin runs Phrase Translate entirely inside kongd's session turn
// pipeline. Each node prefers its own local NodeConfig.Translation backend
// (such as Magpie at http://127.0.0.1:3425/v1) and automatically borrows an
// online mesh peer's translation capability via PeerHub when this node has no
// local translation backend configured.
type translatePlugin struct {
	server *Server
	cache  *translationCache

	mu                sync.Mutex
	httpClient        *http.Client
	sem               chan struct{}
	documentSem       chan struct{}
	inFlight          map[string]*translationFlight
	autoResolvedBase  string
	autoResolvedModel string
}

// translationFlight tracks one in-flight reply translation so a user-initiated
// stop can cancel the backend call before it publishes a late result.
type translationFlight struct {
	cancel   context.CancelFunc
	canceled bool
}

func newTranslatePlugin(s *Server) *translatePlugin {
	return &translatePlugin{
		server:      s,
		cache:       newTranslationCache(),
		httpClient:  &http.Client{},
		sem:         make(chan struct{}, serverTranslationMaxWorkers),
		documentSem: make(chan struct{}, serverDocumentRequests),
		inFlight:    make(map[string]*translationFlight),
	}
}

func (tp *translatePlugin) logPath() string {
	if tp == nil || tp.server == nil || tp.server.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(tp.server.cfg.StateDir, "logs", "translation-plugin.log")
}

// enabledFor resolves effective enablement using strict precedence:
// Master per-device plugin switch -> Session override -> Engine override -> Global default.
func (tp *translatePlugin) enabledFor(sessionID, engine string) bool {
	if tp == nil || tp.server == nil {
		return false
	}
	tr := tp.server.TranslationConfigSnapshot()
	if !tr.Plugin.Enabled {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if idx := strings.LastIndexByte(sid, '/'); idx >= 0 && idx < len(sid)-1 {
		sid = sid[idx+1:]
	}
	if sid != "" && len(tr.Plugin.SessionOverrides) > 0 {
		for _, candidate := range []string{
			sid,
			"@" + tp.server.hostID + "/" + sid,
			tp.server.hostID + "/" + sid,
			"local/" + sid,
			"@local/" + sid,
		} {
			if v, ok := tr.Plugin.SessionOverrides[candidate]; ok {
				return v
			}
		}
		suffix := "/" + sid
		for k, v := range tr.Plugin.SessionOverrides {
			if strings.HasSuffix(k, suffix) {
				return v
			}
		}
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(tr.Plugin.AgentOverrides) > 0 {
		if v, ok := tr.Plugin.AgentOverrides[eng]; ok {
			return v
		}
	}
	return tr.Plugin.DefaultEnabled
}

func (tp *translatePlugin) resolveEffectiveBackend(overrideProviderID, overrideBaseURL, overrideModel, overrideAPIKey string) (kongproto.ResolvedTranslationBackend, string) {
	fullNC := tp.server.RedactedNodeConfig()
	if pRef := strings.TrimSpace(overrideProviderID); pRef != "" {
		fullNC.Translation.ProviderID = pRef
	} else if strings.TrimSpace(overrideBaseURL) != "" || strings.TrimSpace(overrideAPIKey) != "" {
		fullNC.Translation.ProviderID = ""
	}
	res := kongproto.ResolveTranslationBackend(fullNC)
	if !res.UsingProvider {
		if b := strings.TrimRight(strings.TrimSpace(overrideBaseURL), "/"); b != "" {
			res.BaseURL = b
		}
	}
	if m := strings.TrimSpace(overrideModel); m != "" {
		res.Model = m
	}
	apiKey := strings.TrimSpace(overrideAPIKey)
	if apiKey == "" {
		if res.UsingProvider && res.ProviderID != "" {
			apiKey = tp.server.AIProviderAPIKey(res.ProviderID)
		} else {
			apiKey = tp.server.TranslationAPIKey()
		}
	}
	return res, apiKey
}

func (tp *translatePlugin) localClient(overrideProviderID, overrideBaseURL, overrideModel, overrideAPIKey string) (*translate.Client, string, string) {
	res, apiKey := tp.resolveEffectiveBackend(overrideProviderID, overrideBaseURL, overrideModel, overrideAPIKey)
	base := res.BaseURL
	model := res.Model

	tp.mu.Lock()
	hc := tp.httpClient
	if model == "" && tp.autoResolvedModel != "" && tp.autoResolvedBase == base {
		model = tp.autoResolvedModel
	}
	tp.mu.Unlock()

	cl := translate.NewClient(translate.Config{
		BaseURL: base,
		Model:   model,
		APIKey:  apiKey,
		LogFile: tp.logPath(),
	}, hc)
	return cl, base, res.Model
}

func (tp *translatePlugin) cacheResolvedModel(baseURL, explicitModel, resolved string) {
	if strings.TrimSpace(explicitModel) != "" || strings.TrimSpace(resolved) == "" {
		return
	}
	tp.mu.Lock()
	tp.autoResolvedBase = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	tp.autoResolvedModel = strings.TrimSpace(resolved)
	tp.mu.Unlock()
}

// BeforeTurnSend runs synchronously on the target server right before submitting
// a user turn or steer (including queued turns when dispatched or steered) to
// the underlying agent driver. When translation is enabled and the input
// qualifies, it translates the prompt to target language (local service first,
// mesh-borrow fallback) and persists the user overlay. If translation fails
// while enabled and !skip, it fails closed and returns an error so the caller
// does not send untranslated text unexpectedly.
func (tp *translatePlugin) BeforeTurnSend(ctx context.Context, sessionID, engine, prompt string, skip bool) (sentPrompt string, transformed bool, err error) {
	if tp == nil || tp.server == nil || skip || strings.TrimSpace(prompt) == "" {
		return prompt, false, nil
	}
	if engine == "" && tp.server.agent != nil {
		if sess, _, ok := tp.server.agent.FindSession(sessionID); ok {
			engine = sess.EffectiveEngine()
		}
	}
	if !tp.enabledFor(sessionID, engine) {
		return prompt, false, nil
	}

	tr := tp.server.TranslationConfigSnapshot()
	backend := kongproto.ResolveTranslationBackend(tp.server.RedactedNodeConfig())

	body, entries, hasCitations := citation.SplitProviderBlock(prompt)
	if !hasCitations && len(citation.Collect(prompt)) > 0 {
		body, entries, hasCitations = citation.SplitProviderBlock(citation.ExpandForProvider(prompt))
	}

	var sentEN, provKey string
	if hasCitations {
		var ok bool
		sentEN, provKey, ok, err = tp.translateCitationPrompt(ctx, backend.Enabled, tr.Plugin.LearningEnabled, body, entries)
		if err != nil {
			return prompt, false, err
		}
		if !ok {
			return prompt, false, nil
		}
	} else {
		if !translate.ShouldTranslateInput(prompt) {
			return prompt, false, nil
		}
		sentEN, provKey, err = tp.translateSingleSegment(ctx, backend.Enabled, tr.Plugin.LearningEnabled, translate.BatchSegment{Text: prompt}, "")
		if err != nil {
			return prompt, false, err
		}
	}

	ov := agentproto.TurnItemOverlay{
		PluginID:     kongrpc.TranslationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		SourceLang:   tr.Plugin.SourceLang,
		TargetLang:   tr.Plugin.TargetLang,
		OriginalText: prompt,
		Translated:   sentEN,
		ProviderKey:  provKey,
		UpdatedAtMs:  time.Now().UnixMilli(),
	}
	contentHash := translate.ContentHash(provKey, "zh->en", strings.TrimSpace(sentEN))
	tp.persistAndBroadcastOverlay(sessionID, "", contentHash, ov)
	return sentEN, true, nil
}

func (tp *translatePlugin) translateCitationPrompt(
	ctx context.Context,
	localEnabled, learning bool,
	body string,
	entries []citation.ProviderEntry,
) (string, string, bool, error) {
	needBody := translate.ShouldTranslateInput(body)
	needText := make([]bool, len(entries))
	needComment := make([]bool, len(entries))
	anyNeed := needBody
	for i, entry := range entries {
		// Attached excerpts are file contents and must reach the model verbatim.
		if !entry.Citation.IsFile() && translate.ShouldTranslateQuote(entry.Citation.Text) {
			needText[i] = true
			anyNeed = true
		}
		if entry.Citation.Comment != nil && translate.ShouldTranslateComment(*entry.Citation.Comment) {
			needComment[i] = true
			anyNeed = true
		}
	}
	if !anyNeed {
		return "", "", false, nil
	}

	if cachedOut, cachedPK, ok := tp.tryFullCachedCitationPrompt(body, entries, needBody, needText, needComment); ok {
		return cachedOut, cachedPK, true, nil
	}

	var provKey string
	for i, entry := range entries {
		if !needText[i] {
			continue
		}
		if outs, pk, _, ok := tp.lookupSegmentsToEnglish([]translate.BatchSegment{{
			Text:    entry.Citation.Text,
			IsQuote: true,
		}}, ""); ok && len(outs) == 1 && strings.TrimSpace(outs[0]) != "" {
			entries[i].Citation.Text = outs[0]
			needText[i] = false
			if provKey == "" {
				provKey = pk
			}
		}
	}

	// Collect read-only reference snippets from already-English quotes so comment/body
	// translation understands what pronouns like “这个” refer to without re-translating the quote.
	contextHint := buildCitationContextHint(entries, needBody, needText, needComment)
	primary, overflowQuotes := buildCitationBatchPlan(body, entries, needBody, needText, needComment)

	newBody := body
	if len(primary) > 0 {
		segs := make([]translate.BatchSegment, len(primary))
		for i, t := range primary {
			segs[i] = t.seg
		}
		outs, pk, err := tp.translateSegmentsWithFallback(ctx, localEnabled, learning, segs, contextHint)
		if err != nil {
			return "", "", false, err
		}
		if pk != "" {
			provKey = pk
		}
		newBody = applyCitationBatchOutputs(body, entries, primary, outs)
	}
	for _, idx := range overflowQuotes {
		qEN, pk, err := tp.translateSingleSegment(ctx, localEnabled, learning, translate.BatchSegment{
			Text:    entries[idx].Citation.Text,
			IsQuote: true,
		}, "")
		if err != nil {
			// Keep body/comment translations even if an oversize quote fails; only abort if nothing translated yet.
			if provKey == "" {
				return "", "", false, err
			}
			continue
		}
		entries[idx].Citation.Text = qEN
		if provKey == "" {
			provKey = pk
		}
	}

	return finalizeCitationProviderPayload(newBody, entries), provKey, true, nil
}

func (tp *translatePlugin) translateSingleSegment(
	ctx context.Context,
	localEnabled, learning bool,
	seg translate.BatchSegment,
	contextHint string,
) (string, string, error) {
	outs, pk, err := tp.translateSegments(ctx, localEnabled, learning, []translate.BatchSegment{seg}, contextHint)
	if err != nil || len(outs) != 1 || strings.TrimSpace(outs[0]) == "" {
		if err == nil {
			err = errors.New("empty translation")
		}
		return "", "", err
	}
	return outs[0], pk, nil
}

func (tp *translatePlugin) translateSegmentsWithFallback(
	ctx context.Context,
	localEnabled, learning bool,
	segs []translate.BatchSegment,
	contextHint string,
) ([]string, string, error) {
	outs, pk, err := tp.translateSegments(ctx, localEnabled, learning, segs, contextHint)
	if err == nil && len(outs) == len(segs) {
		return outs, pk, nil
	}
	if len(segs) <= 1 {
		return nil, "", err
	}
	// If a multi-segment batch failed due to section-marker formatting on a small model,
	// automatically retry each segment individually before giving up.
	fallbackOuts := make([]string, len(segs))
	var provKey string
	for i, seg := range segs {
		out, spk, sErr := tp.translateSingleSegment(ctx, localEnabled, learning, seg, contextHint)
		if sErr != nil {
			return nil, "", sErr
		}
		fallbackOuts[i] = out
		if provKey == "" {
			provKey = spk
		}
	}
	return fallbackOuts, provKey, nil
}

func (tp *translatePlugin) translateSegments(
	ctx context.Context,
	localEnabled, learning bool,
	segs []translate.BatchSegment,
	contextHint string,
) ([]string, string, error) {
	if len(segs) == 0 {
		return nil, "", nil
	}
	if outs, pk, _, ok := tp.lookupSegmentsToEnglish(segs, contextHint); ok {
		return outs, pk, nil
	}
	var tErr error
	if localEnabled {
		outs, pk, model, err := tp.translateBatchLocal(ctx, learning, segs, contextHint)
		if err == nil && len(outs) == len(segs) {
			tp.storeSegmentsToEnglish(segs, contextHint, outs, pk, model)
			return outs, pk, nil
		}
		tErr = err
	}
	if tp.server.transports.peerHub != nil {
		fallbackText := segs[0].Text
		var packed translate.PackedBatch
		if len(segs) > 1 {
			packed = translate.PackBatchForEnglish(segs)
			fallbackText = packed.Masked.Text
		}
		peerRes, bErr := tp.invokeBorrow(ctx, kongrpc.MeshTranslateInvokeInput{
			Op:          "to_english",
			Text:        fallbackText,
			Batch:       segs,
			ContextHint: contextHint,
			Learning:    learning,
		})
		if bErr == nil {
			if len(peerRes.BatchTranslated) == len(segs) {
				tp.storeSegmentsToEnglish(segs, contextHint, peerRes.BatchTranslated, peerRes.ProviderKey, peerRes.Model)
				return peerRes.BatchTranslated, peerRes.ProviderKey, nil
			}
			if strings.TrimSpace(peerRes.Translated) != "" {
				if len(segs) == 1 {
					outs := []string{peerRes.Translated}
					tp.storeSegmentsToEnglish(segs, contextHint, outs, peerRes.ProviderKey, peerRes.Model)
					return outs, peerRes.ProviderKey, nil
				}
				if unpacked, uErr := packed.Unpack(peerRes.Translated); uErr == nil && len(unpacked) == len(segs) {
					tp.storeSegmentsToEnglish(segs, contextHint, unpacked, peerRes.ProviderKey, peerRes.Model)
					return unpacked, peerRes.ProviderKey, nil
				}
			}
		} else if tErr == nil {
			tErr = bErr
		}
	}
	if tErr == nil {
		tErr = errors.New("empty translation")
	}
	return nil, "", tErr
}

func (tp *translatePlugin) translateBatchLocal(
	ctx context.Context,
	learning bool,
	segs []translate.BatchSegment,
	contextHint string,
) ([]string, string, string, error) {
	cl, base, configuredModel := tp.localClient("", "", "", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return nil, "", "", err
	}
	tp.cacheResolvedModel(base, configuredModel, resolvedModel)
	outs, err := cl.TranslateBatchToEnglish(ctx, segs, contextHint)
	if err != nil {
		return nil, "", "", err
	}
	return outs, translate.ProviderKey(base, resolvedModel, learning), resolvedModel, nil
}

func (tp *translatePlugin) invokeBorrow(ctx context.Context, in kongrpc.MeshTranslateInvokeInput) (kongrpc.MeshTranslateInvokeOutput, error) {
	if tp == nil || tp.server == nil || tp.server.transports.peerHub == nil {
		return kongrpc.MeshTranslateInvokeOutput{}, errors.New("peer hub unavailable")
	}
	_, cli, ok := tp.server.transports.peerHub.FindTranslationBorrowPeer()
	if !ok || cli == nil {
		return kongrpc.MeshTranslateInvokeOutput{}, errors.New("no mesh peer available for translation")
	}
	var out kongrpc.MeshTranslateInvokeOutput
	if err := cli.Call(ctx, "mesh.translate.invoke", in, &out); err != nil {
		return kongrpc.MeshTranslateInvokeOutput{}, err
	}
	return out, nil
}

// ObserveSessionEvent inspects completed assistant/commentary items, newly opened
// interactive requests, and answered input items directly on the server so background
// turns produce persisted bilingual overlays even when zero clients are connected.
func (tp *translatePlugin) ObserveSessionEvent(ev agentproto.SessionEvent) {
	if tp == nil || tp.server == nil {
		return
	}
	if ev.Type == "request_opened" && ev.Request != nil {
		if !tp.sessionTranslationEligible(ev.SessionID) {
			return
		}
		tp.TranslatePendingRequestAsync(*ev.Request, false)
		return
	}
	if ev.Item == nil {
		return
	}
	if ev.Type != "item_completed" && ev.Type != "turn_item_completed" && ev.Item.Status != "completed" {
		return
	}
	item := ev.Item
	if item.Kind == agentproto.TurnItemKindAnsweredInput && item.AnsweredInput != nil {
		if hasReadyQuestionTranslation(item.ExtensionOverlays[kongrpc.TranslationPluginID], *item.AnsweredInput) ||
			hasReadyQuestionTranslation(item.AnsweredInput.ExtensionOverlays[kongrpc.TranslationPluginID], *item.AnsweredInput) {
			return
		}
		if !tp.sessionTranslationEligible(ev.SessionID) {
			return
		}
		tp.TranslateAnsweredInputAsync(ev.SessionID, *item.AnsweredInput, false)
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	text := strings.TrimSpace(item.Text)
	if text == "" || !translate.ShouldTranslateReply(text) {
		return
	}
	if !tp.sessionTranslationEligible(ev.SessionID) {
		return
	}
	tp.TranslateAssistantItemAsync(ev.SessionID, item.ID, text, false)
}

func (tp *translatePlugin) sessionTranslationEligible(sessionID string) bool {
	if tp == nil || tp.server == nil {
		return false
	}
	engine := ""
	if tp.server.agent != nil {
		if sess, _, ok := tp.server.agent.FindSession(sessionID); ok {
			if sess.IsProviderNativeSubagent() {
				return false
			}
			engine = sess.EffectiveEngine()
		}
	}
	return tp.enabledFor(sessionID, engine)
}

// TranslateAssistantItemAsync runs asynchronous server-side reply translation
// and phrase analysis with deduplication and bounded concurrency.
func (tp *translatePlugin) TranslateAssistantItemAsync(sessionID, itemID, text string, force bool) {
	_, _ = tp.translateAssistantItem(sessionID, itemID, text, force)
}

func (tp *translatePlugin) translateAssistantItem(sessionID, itemID, text string, force bool) (*agentproto.TurnItemOverlay, bool) {
	sid := strings.TrimSpace(sessionID)
	iid := strings.TrimSpace(itemID)
	srcText := strings.TrimSpace(text)
	if tp == nil || tp.server == nil || sid == "" || srcText == "" {
		return nil, false
	}
	tr := tp.server.TranslationConfigSnapshot()
	if !force {
		if cached, ok := tp.lookupAnalyzeChinese(srcText, tr.Plugin.LearningEnabled); ok {
			ov := agentproto.TurnItemOverlay{
				PluginID:    kongrpc.TranslationPluginID,
				Kind:        "assistant_translation",
				Status:      "ready",
				SourceLang:  tr.Plugin.TargetLang,
				TargetLang:  tr.Plugin.SourceLang,
				Translated:  cached.Translated,
				ReadingText: cached.ReadingText,
				Phrases:     cached.Phrases,
				ProviderKey: cached.ProviderKey,
				UpdatedAtMs: time.Now().UnixMilli(),
			}
			contentHash := translate.ContentHash(cached.ProviderKey, "en->zh", srcText)
			tp.persistAndBroadcastOverlay(sid, iid, contentHash, ov)
			return ov.Clone(), true
		}
	}

	flightKey := sid + "\x00" + iid
	parentCtx, cancelFlight := context.WithCancel(context.Background())
	flight := &translationFlight{cancel: cancelFlight}
	tp.mu.Lock()
	if existing := tp.inFlight[flightKey]; existing != nil && !existing.canceled {
		tp.mu.Unlock()
		cancelFlight()
		return nil, false
	}
	// A canceled flight may still be unwinding; its cleanup only deletes the map
	// entry when the pointer matches, so installing a fresh flight here is safe
	// and lets Stop -> Translate retry immediately.
	tp.inFlight[flightKey] = flight
	tp.mu.Unlock()

	go func() {
		defer func() {
			cancelFlight()
			tp.mu.Lock()
			if tp.inFlight[flightKey] == flight {
				delete(tp.inFlight, flightKey)
			}
			tp.mu.Unlock()
		}()
		select {
		case tp.sem <- struct{}{}:
		case <-parentCtx.Done():
			return
		}
		defer func() { <-tp.sem }()

		ctx, cancel := context.WithTimeout(parentCtx, 180*time.Second)
		defer cancel()

		tr := tp.server.TranslationConfigSnapshot()
		backend := kongproto.ResolveTranslationBackend(tp.server.RedactedNodeConfig())

		// Emit transient translating indicator to attached clients.
		tp.emitFlightOverlay(flight, sid, iid, agentproto.TurnItemOverlay{
			PluginID:    kongrpc.TranslationPluginID,
			Kind:        "assistant_translation",
			Status:      "translating",
			SourceLang:  tr.Plugin.TargetLang,
			TargetLang:  tr.Plugin.SourceLang,
			UpdatedAtMs: time.Now().UnixMilli(),
		})

		var ov agentproto.TurnItemOverlay
		var contentHash string
		var resolvedModel string
		var done bool
		var lastErr error
		stopRequested := func() bool { return tp.flightCanceled(flight) }

		if backend.Enabled {
			localOv, hash, model, lErr := tp.analyzeAssistantLocal(ctx, sid, iid, srcText, tr, force, flight)
			if lErr == nil {
				ov = localOv
				contentHash = hash
				resolvedModel = model
				done = true
			} else {
				lastErr = lErr
			}
		}
		if !done && !stopRequested() && tp.server.transports.peerHub != nil {
			peerRes, bErr := tp.invokeBorrow(ctx, kongrpc.MeshTranslateInvokeInput{
				Op:       "analyze_chinese",
				Text:     srcText,
				Learning: tr.Plugin.LearningEnabled,
				Force:    force,
			})
			if bErr == nil && strings.TrimSpace(peerRes.Translated) != "" {
				ov = agentproto.TurnItemOverlay{
					PluginID:    kongrpc.TranslationPluginID,
					Kind:        "assistant_translation",
					Status:      "ready",
					SourceLang:  tr.Plugin.TargetLang,
					TargetLang:  tr.Plugin.SourceLang,
					Translated:  peerRes.Translated,
					ReadingText: peerRes.ReadingText,
					Phrases:     peerRes.Phrases,
					ProviderKey: peerRes.ProviderKey,
					UpdatedAtMs: time.Now().UnixMilli(),
				}
				contentHash = translate.ContentHash(peerRes.ProviderKey, "en->zh", srcText)
				resolvedModel = peerRes.Model
				done = true
			} else if lastErr == nil && bErr != nil {
				lastErr = bErr
			}
		}

		if stopRequested() {
			// The user stopped this translation; publish no terminal state.
			return
		}
		if !done {
			errMsg := "no translation backend available on this node or mesh"
			if lastErr != nil && strings.TrimSpace(lastErr.Error()) != "" {
				errMsg = strings.TrimSpace(lastErr.Error())
			}
			tp.finishFlight(flight, sid, iid, "", agentproto.TurnItemOverlay{
				PluginID:    kongrpc.TranslationPluginID,
				Kind:        "assistant_translation",
				Status:      "error",
				Error:       errMsg,
				UpdatedAtMs: time.Now().UnixMilli(),
			})
			return
		}
		tp.storeAnalyzeChinese(srcText, tr.Plugin.LearningEnabled, ov.Translated, ov.ReadingText, ov.Phrases, ov.ProviderKey, resolvedModel)
		tp.finishFlight(flight, sid, iid, contentHash, ov)
	}()
	return nil, false
}

// emitFlightOverlay broadcasts a transient overlay frame only while its flight
// is still live. The cancel flag check and the emit share tp.mu with
// CancelAssistantItem so a stopped translation can never publish a frame after
// the "canceled" event.
func (tp *translatePlugin) emitFlightOverlay(flight *translationFlight, sessionID, itemID string, ov agentproto.TurnItemOverlay) bool {
	if tp == nil || flight == nil {
		return false
	}
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if flight.canceled {
		return false
	}
	tp.broadcastOverlayOnly(sessionID, itemID, ov)
	return true
}

// finishFlight persists and broadcasts a terminal overlay only when the flight
// was not canceled, so a stopped translation never resurfaces from storage.
func (tp *translatePlugin) finishFlight(flight *translationFlight, sessionID, itemID, contentHash string, ov agentproto.TurnItemOverlay) bool {
	if tp == nil || flight == nil {
		return false
	}
	tp.mu.Lock()
	defer tp.mu.Unlock()
	if flight.canceled {
		return false
	}
	tp.persistAndBroadcastOverlay(sessionID, itemID, contentHash, ov)
	return true
}

// CancelAssistantItem cancels one in-flight reply translation. It reports
// whether a live flight was found so callers can tell a real stop apart from a
// stale client-side indicator.
func (tp *translatePlugin) CancelAssistantItem(sessionID, itemID string) bool {
	if tp == nil {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	iid := strings.TrimSpace(itemID)
	if sid == "" {
		return false
	}
	flightKey := sid + "\x00" + iid
	tp.mu.Lock()
	flight := tp.inFlight[flightKey]
	if flight == nil {
		tp.mu.Unlock()
		return false
	}
	flight.canceled = true
	tp.broadcastOverlayOnly(sid, iid, agentproto.TurnItemOverlay{
		PluginID:    kongrpc.TranslationPluginID,
		Kind:        "assistant_translation",
		Status:      "canceled",
		UpdatedAtMs: time.Now().UnixMilli(),
	})
	tp.mu.Unlock()
	if flight.cancel != nil {
		flight.cancel()
	}
	return true
}

func (tp *translatePlugin) flightCanceled(flight *translationFlight) bool {
	if tp == nil || flight == nil {
		return false
	}
	tp.mu.Lock()
	defer tp.mu.Unlock()
	return flight.canceled
}

func (tp *translatePlugin) analyzeAssistantLocal(
	ctx context.Context,
	sessionID, itemID, srcText string,
	tr kongproto.NodeTranslationServiceConfig,
	force bool,
	flight *translationFlight,
) (agentproto.TurnItemOverlay, string, string, error) {
	cl, base, configuredModel := tp.localClient("", "", "", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return agentproto.TurnItemOverlay{}, "", "", err
	}
	tp.cacheResolvedModel(base, configuredModel, resolvedModel)
	provKey := translate.ProviderKey(base, resolvedModel, tr.Plugin.LearningEnabled)
	contentHash := translate.ContentHash(provKey, "en->zh", srcText)

	if !force && tp.server.overlays != nil {
		if cached, ok := tp.server.overlays.LookupByContentHash(kongrpc.TranslationPluginID, contentHash); ok && cached.Status == "ready" {
			cached.UpdatedAtMs = time.Now().UnixMilli()
			tp.storeAnalyzeChinese(srcText, tr.Plugin.LearningEnabled, cached.Translated, cached.ReadingText, cached.Phrases, cached.ProviderKey, resolvedModel)
			return cached, contentHash, resolvedModel, nil
		}
	}

	var lastFlush time.Time
	res, err := cl.AnalyzeToChineseStream(ctx, srcText, tr.Plugin.LearningEnabled, func(partial string) {
		now := time.Now()
		if !lastFlush.IsZero() && now.Sub(lastFlush) < 50*time.Millisecond {
			return
		}
		lastFlush = now
		tp.emitFlightOverlay(flight, sessionID, itemID, agentproto.TurnItemOverlay{
			PluginID:    kongrpc.TranslationPluginID,
			Kind:        "assistant_translation",
			Status:      "translating",
			SourceLang:  tr.Plugin.TargetLang,
			TargetLang:  tr.Plugin.SourceLang,
			Translated:  partial,
			ReadingText: partial,
			ProviderKey: provKey,
			UpdatedAtMs: now.UnixMilli(),
		})
	})
	if err != nil {
		return agentproto.TurnItemOverlay{}, "", "", err
	}

	phrases := make([]agentproto.TranslationPhrase, 0, len(res.Phrases))
	for _, p := range res.Phrases {
		phrases = append(phrases, agentproto.TranslationPhrase{
			Expression: p.Expression,
			Meaning:    p.Meaning,
			Example:    p.Example,
		})
	}
	return agentproto.TurnItemOverlay{
		PluginID:    kongrpc.TranslationPluginID,
		Kind:        "assistant_translation",
		Status:      "ready",
		SourceLang:  tr.Plugin.TargetLang,
		TargetLang:  tr.Plugin.SourceLang,
		Translated:  res.Translation,
		ReadingText: res.ReadingText,
		Phrases:     phrases,
		ProviderKey: provKey,
		UpdatedAtMs: time.Now().UnixMilli(),
	}, contentHash, resolvedModel, nil
}

func (tp *translatePlugin) broadcastOverlayOnly(sessionID, itemID string, ov agentproto.TurnItemOverlay) {
	tp.broadcastRequestOverlay(sessionID, "", itemID, ov)
}

func (tp *translatePlugin) broadcastRequestOverlay(sessionID, requestID, itemID string, ov agentproto.TurnItemOverlay) {
	if tp == nil || tp.server == nil {
		return
	}
	// Deliver overlay updates strictly to clients subscribed to this session
	// (including remote UI clients via peerHub session forwarding) instead of
	// double-broadcasting full translation payloads to every node in the mesh.
	tp.server.emitAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sessionID,
		RequestID: requestID,
		ItemID:    itemID,
		Type:      agentproto.SessionEventExtensionOverlay,
		SessionEventExtensions: agentproto.SessionEventExtensions{
			Overlay: ov.Clone(),
		},
	})
}

func (tp *translatePlugin) persistAndBroadcastOverlay(sessionID, itemID, contentHash string, ov agentproto.TurnItemOverlay) {
	if tp == nil || tp.server == nil {
		return
	}
	if tp.server.overlays != nil {
		_ = tp.server.overlays.Put(kongrpc.TranslationPluginID, sessionID, itemID, contentHash, ov)
	}
	tp.broadcastOverlayOnly(sessionID, itemID, ov)
}
