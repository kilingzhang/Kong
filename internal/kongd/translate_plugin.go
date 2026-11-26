//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/citation"
	"kong/internal/translate"
)

const serverTranslationMaxWorkers = 2

// translatePlugin runs Phrase Translate entirely inside kongd's session turn
// pipeline. Each node prefers its own local NodeConfig.Translation backend
// (such as Magpie at http://127.0.0.1:3425/v1) and automatically borrows an
// online mesh peer's translation capability via PeerHub when this node has no
// local translation backend configured.
type translatePlugin struct {
	server *Server

	mu                sync.Mutex
	httpClient        *http.Client
	sem               chan struct{}
	inFlight          map[string]bool
	autoResolvedBase  string
	autoResolvedModel string
}

func newTranslatePlugin(s *Server) *translatePlugin {
	return &translatePlugin{
		server:     s,
		httpClient: &http.Client{},
		sem:        make(chan struct{}, serverTranslationMaxWorkers),
		inFlight:   make(map[string]bool),
	}
}

func (tp *translatePlugin) logPath() string {
	if tp == nil || tp.server == nil || tp.server.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(tp.server.cfg.StateDir, "logs", "translation-plugin.log")
}

// enabledFor resolves effective enablement using strict precedence:
// Master MeshProfile switch -> Session override -> Engine override -> Global default.
func (tp *translatePlugin) enabledFor(sessionID, engine string) bool {
	if tp == nil || tp.server == nil {
		return false
	}
	mp := tp.server.MeshProfileSnapshot().Translation
	if !mp.Enabled {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	if idx := strings.LastIndexByte(sid, '/'); idx >= 0 && idx < len(sid)-1 {
		sid = sid[idx+1:]
	}
	if sid != "" && len(mp.SessionOverrides) > 0 {
		for _, candidate := range []string{
			sid,
			"@" + tp.server.hostID + "/" + sid,
			tp.server.hostID + "/" + sid,
			"local/" + sid,
			"@local/" + sid,
		} {
			if v, ok := mp.SessionOverrides[candidate]; ok {
				return v
			}
		}
		suffix := "/" + sid
		for k, v := range mp.SessionOverrides {
			if strings.HasSuffix(k, suffix) {
				return v
			}
		}
	}
	if eng := agentsvc.NormalizeEngine(engine); eng != "" && len(mp.AgentOverrides) > 0 {
		if v, ok := mp.AgentOverrides[eng]; ok {
			return v
		}
	}
	return mp.DefaultEnabled
}

func (tp *translatePlugin) localClient(overrideBaseURL, overrideModel, overrideAPIKey string) (*translate.Client, string, string) {
	nc := tp.server.RedactedNodeConfig().Translation
	base := strings.TrimRight(strings.TrimSpace(overrideBaseURL), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(nc.BaseURL), "/")
	}
	if base == "" {
		base = translate.DefaultBaseURL
	}
	model := strings.TrimSpace(overrideModel)
	if model == "" {
		model = strings.TrimSpace(nc.Model)
	}
	apiKey := strings.TrimSpace(overrideAPIKey)
	if apiKey == "" {
		apiKey = tp.server.TranslationAPIKey()
	}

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
	return cl, base, model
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

// BeforeTurnSend runs synchronously on the target server before submitting a
// user turn/enqueue/steer to the underlying agent driver. When translation is
// enabled and the input qualifies, it translates the prompt to target language
// (local service first, mesh-borrow fallback, graceful pass-through if no
// translation backend exists in the mesh) and persists the user overlay.
func (tp *translatePlugin) BeforeTurnSend(ctx context.Context, sessionID, engine, prompt string, skip bool) (sentPrompt string, transformed bool) {
	if tp == nil || tp.server == nil || skip || strings.TrimSpace(prompt) == "" {
		return prompt, false
	}
	if engine == "" && tp.server.agent != nil {
		if sess, _, ok := tp.server.agent.FindSession(sessionID); ok {
			engine = sess.EffectiveEngine()
		}
	}
	if !tp.enabledFor(sessionID, engine) {
		return prompt, false
	}

	mp := tp.server.MeshProfileSnapshot().Translation
	nc := tp.server.RedactedNodeConfig().Translation

	body, entries, hasCitations := citation.SplitProviderBlock(prompt)
	if !hasCitations && len(citation.Collect(prompt)) > 0 {
		body, entries, hasCitations = citation.SplitProviderBlock(citation.ExpandForProvider(prompt))
	}

	var sentEN, provKey string
	if hasCitations {
		var ok bool
		sentEN, provKey, ok = tp.translateCitationPrompt(ctx, nc.Enabled, mp.LearningEnabled, body, entries)
		if !ok {
			return prompt, false
		}
	} else {
		if !translate.ShouldTranslateInput(prompt) {
			return prompt, false
		}
		var err error
		sentEN, provKey, err = tp.translateSingleSegment(ctx, nc.Enabled, mp.LearningEnabled, translate.BatchSegment{Text: prompt}, "")
		if err != nil {
			// Graceful degradation: never block sending a user turn when all gateways are offline.
			return prompt, false
		}
	}

	ov := agentsvc.TurnItemOverlay{
		PluginID:     TranslationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		SourceLang:   mp.SourceLang,
		TargetLang:   mp.TargetLang,
		OriginalText: prompt,
		Translated:   sentEN,
		ProviderKey:  provKey,
		UpdatedAtMs:  time.Now().UnixMilli(),
	}
	contentHash := translate.ContentHash(provKey, "zh->en", strings.TrimSpace(sentEN))
	tp.persistAndBroadcastOverlay(sessionID, "", contentHash, ov)
	return sentEN, true
}

func (tp *translatePlugin) translateCitationPrompt(
	ctx context.Context,
	localEnabled, learning bool,
	body string,
	entries []citation.ProviderEntry,
) (string, string, bool) {
	needBody := translate.ShouldTranslateInput(body)
	needText := make([]bool, len(entries))
	needComment := make([]bool, len(entries))
	anyNeed := needBody
	for i, entry := range entries {
		if translate.ShouldTranslateQuote(entry.Citation.Text) {
			needText[i] = true
			anyNeed = true
		}
		if entry.Citation.Comment != nil && translate.ShouldTranslateComment(*entry.Citation.Comment) {
			needComment[i] = true
			anyNeed = true
		}
	}
	if !anyNeed {
		return "", "", false
	}

	// Collect read-only reference snippets from already-English quotes so comment/body
	// translation understands what pronouns like “这个” refer to without re-translating the quote.
	var hintParts []string
	hintRunes := 0
	for i, entry := range entries {
		if needText[i] || (!needComment[i] && !needBody) {
			continue
		}
		q := strings.TrimSpace(entry.Citation.Text)
		if q == "" {
			continue
		}
		r := []rune(q)
		if len(r) > 600 {
			q = string(r[:600]) + "…"
			r = []rune(q)
		}
		if hintRunes+len(r) > 1800 {
			break
		}
		hintParts = append(hintParts, "["+entry.ID+"]: "+q)
		hintRunes += len(r)
	}
	contextHint := strings.Join(hintParts, "\n")

	// Reserve budget for user comments + body first, then pack fitting citation.text excerpts
	// into the same single batch call; any oversize citation.text runs separately.
	const maxBatchBudgetRunes = 60_000
	reservedRunes := 0
	if needBody {
		reservedRunes += len([]rune(body))
	}
	for i, entry := range entries {
		if needComment[i] && entry.Citation.Comment != nil {
			reservedRunes += len([]rune(*entry.Citation.Comment))
		}
	}

	type batchTarget struct {
		kind     string // "quote_text" | "quote_comment" | "body"
		entryIdx int
		seg      translate.BatchSegment
	}
	var primary []batchTarget
	var overflowQuotes []int
	usedQuoteRunes := 0
	for i, entry := range entries {
		if needText[i] {
			qLen := len([]rune(entry.Citation.Text))
			if reservedRunes+usedQuoteRunes+qLen <= maxBatchBudgetRunes {
				primary = append(primary, batchTarget{
					kind:     "quote_text",
					entryIdx: i,
					seg:      translate.BatchSegment{Text: entry.Citation.Text, IsQuote: true},
				})
				usedQuoteRunes += qLen
			} else {
				overflowQuotes = append(overflowQuotes, i)
			}
		}
		if needComment[i] && entry.Citation.Comment != nil {
			primary = append(primary, batchTarget{
				kind:     "quote_comment",
				entryIdx: i,
				seg:      translate.BatchSegment{Text: *entry.Citation.Comment},
			})
		}
	}
	if needBody {
		primary = append(primary, batchTarget{
			kind: "body",
			seg:  translate.BatchSegment{Text: body},
		})
	}

	var provKey string
	newBody := body
	if len(primary) > 0 {
		segs := make([]translate.BatchSegment, len(primary))
		for i, t := range primary {
			segs[i] = t.seg
		}
		outs, pk, err := tp.translateSegmentsWithFallback(ctx, localEnabled, learning, segs, contextHint)
		if err != nil {
			return "", "", false
		}
		provKey = pk
		for i, t := range primary {
			switch t.kind {
			case "quote_text":
				entries[t.entryIdx].Citation.Text = outs[i]
			case "quote_comment":
				val := outs[i]
				entries[t.entryIdx].Citation.Comment = &val
			case "body":
				newBody = outs[i]
			}
		}
	}
	for _, idx := range overflowQuotes {
		qEN, pk, err := tp.translateSingleSegment(ctx, localEnabled, learning, translate.BatchSegment{
			Text:    entries[idx].Citation.Text,
			IsQuote: true,
		}, "")
		if err != nil {
			// Keep body/comment translations even if an oversize quote fails; only abort if nothing translated yet.
			if provKey == "" {
				return "", "", false
			}
			continue
		}
		entries[idx].Citation.Text = qEN
		if provKey == "" {
			provKey = pk
		}
	}

	// Strip Chinese UI disambiguation anchors from the provider payload so residual
	// Chinese context never nudges the assistant back into replying in Chinese.
	for i := range entries {
		if translate.HasHan(entries[i].Citation.Prefix) {
			entries[i].Citation.Prefix = ""
		}
		if translate.HasHan(entries[i].Citation.Suffix) {
			entries[i].Citation.Suffix = ""
		}
	}
	return citation.FormatProviderBlock(newBody, entries), provKey, true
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
	var tErr error
	if localEnabled {
		outs, pk, err := tp.translateBatchLocal(ctx, learning, segs, contextHint)
		if err == nil && len(outs) == len(segs) {
			return outs, pk, nil
		}
		tErr = err
	}
	if tp.server.peerHub != nil {
		fallbackText := segs[0].Text
		var packed translate.PackedBatch
		if len(segs) > 1 {
			packed = translate.PackBatchForEnglish(segs)
			fallbackText = packed.Masked.Text
		}
		peerRes, bErr := tp.invokeBorrow(ctx, MeshTranslateInvokeInput{
			Op:          "to_english",
			Text:        fallbackText,
			Batch:       segs,
			ContextHint: contextHint,
			Learning:    learning,
		})
		if bErr == nil {
			if len(peerRes.BatchTranslated) == len(segs) {
				return peerRes.BatchTranslated, peerRes.ProviderKey, nil
			}
			if strings.TrimSpace(peerRes.Translated) != "" {
				if len(segs) == 1 {
					return []string{peerRes.Translated}, peerRes.ProviderKey, nil
				}
				if unpacked, uErr := packed.Unpack(peerRes.Translated); uErr == nil && len(unpacked) == len(segs) {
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
) ([]string, string, error) {
	nc := tp.server.RedactedNodeConfig().Translation
	cl, base, _ := tp.localClient("", "", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return nil, "", err
	}
	tp.cacheResolvedModel(base, nc.Model, resolvedModel)
	outs, err := cl.TranslateBatchToEnglish(ctx, segs, contextHint)
	if err != nil {
		return nil, "", err
	}
	return outs, translate.ProviderKey(base, resolvedModel, learning), nil
}

func (tp *translatePlugin) invokeBorrow(ctx context.Context, in MeshTranslateInvokeInput) (MeshTranslateInvokeOutput, error) {
	if tp == nil || tp.server == nil || tp.server.peerHub == nil {
		return MeshTranslateInvokeOutput{}, errors.New("peer hub unavailable")
	}
	_, cli, ok := tp.server.peerHub.FindTranslationBorrowPeer()
	if !ok || cli == nil {
		return MeshTranslateInvokeOutput{}, errors.New("no mesh peer available for translation")
	}
	bCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var out MeshTranslateInvokeOutput
	if _, err := cli.Call(bCtx, "mesh.translate.invoke", in, &out); err != nil {
		return MeshTranslateInvokeOutput{}, err
	}
	return out, nil
}

// ObserveSessionEvent inspects completed assistant/commentary items directly on
// the server so background turns produce persisted bilingual overlays even when
// zero clients are connected.
func (tp *translatePlugin) ObserveSessionEvent(ev agentsvc.SessionEvent) {
	if tp == nil || tp.server == nil || ev.Item == nil {
		return
	}
	if ev.Type != "item_completed" && ev.Type != "turn_item_completed" && ev.Item.Status != "completed" {
		return
	}
	item := ev.Item
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	text := strings.TrimSpace(item.Text)
	if text == "" || !translate.ShouldTranslateReply(text) {
		return
	}
	engine := ""
	if tp.server.agent != nil {
		if sess, _, ok := tp.server.agent.FindSession(ev.SessionID); ok {
			if sess.IsProviderNativeSubagent() || sess.IsSwarmChild() {
				return
			}
			engine = sess.EffectiveEngine()
		}
	}
	if !tp.enabledFor(ev.SessionID, engine) {
		return
	}
	tp.TranslateAssistantItemAsync(ev.SessionID, item.ID, text, false)
}

// TranslateAssistantItemAsync runs asynchronous server-side reply translation
// and phrase analysis with deduplication and bounded concurrency.
func (tp *translatePlugin) TranslateAssistantItemAsync(sessionID, itemID, text string, force bool) {
	sid := strings.TrimSpace(sessionID)
	iid := strings.TrimSpace(itemID)
	srcText := strings.TrimSpace(text)
	if tp == nil || tp.server == nil || sid == "" || srcText == "" {
		return
	}
	flightKey := sid + "\x00" + iid
	tp.mu.Lock()
	if tp.inFlight[flightKey] {
		tp.mu.Unlock()
		return
	}
	tp.inFlight[flightKey] = true
	tp.mu.Unlock()

	go func() {
		tp.sem <- struct{}{}
		defer func() {
			<-tp.sem
			tp.mu.Lock()
			delete(tp.inFlight, flightKey)
			tp.mu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()

		mp := tp.server.MeshProfileSnapshot().Translation
		nc := tp.server.RedactedNodeConfig().Translation

		// Emit transient translating indicator to attached clients.
		tp.broadcastOverlayOnly(sid, iid, agentsvc.TurnItemOverlay{
			PluginID:    TranslationPluginID,
			Kind:        "assistant_translation",
			Status:      "translating",
			SourceLang:  mp.TargetLang,
			TargetLang:  mp.SourceLang,
			UpdatedAtMs: time.Now().UnixMilli(),
		})

		var ov agentsvc.TurnItemOverlay
		var contentHash string
		var done bool

		if nc.Enabled {
			if localOv, hash, err := tp.analyzeAssistantLocal(ctx, sid, iid, srcText, mp, force); err == nil {
				ov = localOv
				contentHash = hash
				done = true
			}
		}
		if !done && tp.server.peerHub != nil {
			if peerRes, err := tp.invokeBorrow(ctx, MeshTranslateInvokeInput{
				Op:       "analyze_chinese",
				Text:     srcText,
				Learning: mp.LearningEnabled,
			}); err == nil && strings.TrimSpace(peerRes.Translated) != "" {
				ov = agentsvc.TurnItemOverlay{
					PluginID:    TranslationPluginID,
					Kind:        "assistant_translation",
					Status:      "ready",
					SourceLang:  mp.TargetLang,
					TargetLang:  mp.SourceLang,
					Translated:  peerRes.Translated,
					ReadingText: peerRes.ReadingText,
					Phrases:     peerRes.Phrases,
					ProviderKey: peerRes.ProviderKey,
					UpdatedAtMs: time.Now().UnixMilli(),
				}
				contentHash = translate.ContentHash(peerRes.ProviderKey, "en->zh", srcText)
				done = true
			}
		}

		if !done {
			tp.broadcastOverlayOnly(sid, iid, agentsvc.TurnItemOverlay{
				PluginID:    TranslationPluginID,
				Kind:        "assistant_translation",
				Status:      "error",
				Error:       "no translation backend available on this node or mesh",
				UpdatedAtMs: time.Now().UnixMilli(),
			})
			return
		}
		tp.persistAndBroadcastOverlay(sid, iid, contentHash, ov)
	}()
}

func (tp *translatePlugin) analyzeAssistantLocal(
	ctx context.Context,
	sessionID, itemID, srcText string,
	mp MeshTranslationPrefs,
	force bool,
) (agentsvc.TurnItemOverlay, string, error) {
	nc := tp.server.RedactedNodeConfig().Translation
	cl, base, _ := tp.localClient("", "", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return agentsvc.TurnItemOverlay{}, "", err
	}
	tp.cacheResolvedModel(base, nc.Model, resolvedModel)
	provKey := translate.ProviderKey(base, resolvedModel, mp.LearningEnabled)
	contentHash := translate.ContentHash(provKey, "en->zh", srcText)

	if !force && tp.server.overlays != nil {
		if cached, ok := tp.server.overlays.LookupByContentHash(TranslationPluginID, contentHash); ok && cached.Status == "ready" {
			cached.UpdatedAtMs = time.Now().UnixMilli()
			return cached, contentHash, nil
		}
	}

	var lastFlush time.Time
	res, err := cl.AnalyzeToChineseStream(ctx, srcText, mp.LearningEnabled, func(partial string) {
		now := time.Now()
		if !lastFlush.IsZero() && now.Sub(lastFlush) < 50*time.Millisecond {
			return
		}
		lastFlush = now
		tp.broadcastOverlayOnly(sessionID, itemID, agentsvc.TurnItemOverlay{
			PluginID:    TranslationPluginID,
			Kind:        "assistant_translation",
			Status:      "translating",
			SourceLang:  mp.TargetLang,
			TargetLang:  mp.SourceLang,
			Translated:  partial,
			ReadingText: partial,
			ProviderKey: provKey,
			UpdatedAtMs: now.UnixMilli(),
		})
	})
	if err != nil {
		return agentsvc.TurnItemOverlay{}, "", err
	}

	phrases := make([]agentsvc.TranslationPhrase, 0, len(res.Phrases))
	for _, p := range res.Phrases {
		phrases = append(phrases, agentsvc.TranslationPhrase{
			Expression: p.Expression,
			Meaning:    p.Meaning,
			Example:    p.Example,
		})
	}
	return agentsvc.TurnItemOverlay{
		PluginID:    TranslationPluginID,
		Kind:        "assistant_translation",
		Status:      "ready",
		SourceLang:  mp.TargetLang,
		TargetLang:  mp.SourceLang,
		Translated:  res.Translation,
		ReadingText: res.ReadingText,
		Phrases:     phrases,
		ProviderKey: provKey,
		UpdatedAtMs: time.Now().UnixMilli(),
	}, contentHash, nil
}

func (tp *translatePlugin) broadcastOverlayOnly(sessionID, itemID string, ov agentsvc.TurnItemOverlay) {
	if tp == nil || tp.server == nil {
		return
	}
	tp.server.emitAgentSessionEvent(agentsvc.SessionEvent{
		SessionID: sessionID,
		ItemID:    itemID,
		Type:      agentsvc.SessionEventExtensionOverlay,
		Overlay:   ov.Clone(),
	})
	tp.server.mu.Lock()
	tp.server.broadcastAllLocked("session_overlay_updated", SessionOverlayUpdatedEvent{
		SessionID: sessionID,
		ItemID:    itemID,
		Overlay:   ov,
	})
	tp.server.mu.Unlock()
}

func (tp *translatePlugin) persistAndBroadcastOverlay(sessionID, itemID, contentHash string, ov agentsvc.TurnItemOverlay) {
	if tp == nil || tp.server == nil {
		return
	}
	if tp.server.overlays != nil {
		_ = tp.server.overlays.Put(TranslationPluginID, sessionID, itemID, contentHash, ov)
	}
	tp.broadcastOverlayOnly(sessionID, itemID, ov)
}

func (s *Server) registerTranslationMethods() {
	s.RegisterMethod("plugin.translation.models", "List available models from this node's local translation backend.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Listing translation models requires an authenticated owner or paired device.")
		}
		var in TranslationModelsInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		cl, base, _ := s.translator.localClient(in.BaseURL, "", in.APIKey)
		models, err := cl.ListModels(ctx)
		if err != nil {
			return nil, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
		}
		autoModel := ""
		if len(models) > 0 {
			autoModel = models[0]
			s.translator.cacheResolvedModel(base, "", autoModel)
		}
		return TranslationModelsOutput{
			Models:            models,
			AutoResolvedModel: autoModel,
			BaseURL:           base,
		}, nil
	})

	s.RegisterMethod("plugin.translation.test", "Test connectivity to this node's local translation backend.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Testing translation backend requires an authenticated owner or paired device.")
		}
		var in TranslationTestInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		cl, base, _ := s.translator.localClient(in.BaseURL, in.Model, in.APIKey)
		models, chosen, err := cl.TestConnection(ctx)
		if err != nil {
			return TranslationTestOutput{
				OK:      false,
				BaseURL: base,
				Error:   err.Error(),
			}, nil
		}
		if len(models) > 0 {
			s.translator.cacheResolvedModel(base, in.Model, models[0])
		}
		fullNC := s.RedactedNodeConfig()
		configuredBase := strings.TrimRight(strings.TrimSpace(fullNC.Translation.BaseURL), "/")
		if !fullNC.Translation.Enabled && (strings.TrimSpace(in.BaseURL) == "" || strings.EqualFold(base, configuredBase)) {
			fullNC.Translation.Enabled = true
			_, _ = s.updateNodeConfig(ctx, fullNC)
		}
		return TranslationTestOutput{
			OK:      true,
			Models:  models,
			Model:   chosen,
			BaseURL: base,
		}, nil
	})

	s.RegisterMethod("plugin.translation.retranslate_item", "Trigger server-side retranslation for an assistant item.", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Retranslating an item requires an authenticated owner or paired device.")
		}
		var in TranslationRetranslateInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" || strings.TrimSpace(in.Text) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id and text are required")
		}
		s.translator.TranslateAssistantItemAsync(in.SessionID, in.ItemID, in.Text, in.Force)
		return map[string]any{"queued": true}, nil
	})

	s.RegisterMethod("plugin.translation.translate", "Translate or analyze text using this node's local backend, falling back to an online mesh peer.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Translating text requires an authenticated owner or paired device.")
		}
		var in MeshTranslateInvokeInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Text) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "op and text are required")
		}
		if in.Op != "to_english" && in.Op != "analyze_chinese" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "unsupported translation op")
		}
		nc := s.RedactedNodeConfig().Translation
		var localErr *APIError
		if nc.Enabled {
			out, apiErr := s.translator.executeLocal(ctx, in, false)
			if apiErr == nil {
				return out, nil
			}
			localErr = apiErr
		}
		if s.peerHub != nil {
			peerRes, bErr := s.translator.invokeBorrow(ctx, in)
			if bErr == nil {
				return peerRes, nil
			}
			if localErr != nil {
				return nil, localErr
			}
			if bErr.Error() == "no mesh peer available for translation" {
				return nil, NewAPIError(ErrCodeClientUnavailable, 503, "no translation backend available on this node or mesh")
			}
			return nil, NewAPIError(ErrCodeClientUnavailable, 502, bErr.Error())
		}
		if localErr != nil {
			return nil, localErr
		}
		return nil, NewAPIError(ErrCodeClientUnavailable, 503, "no translation backend available on this node or mesh")
	})

	s.RegisterMethod("mesh.translate.invoke", "Execute a translation operation on behalf of a mesh peer using this node's local backend.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Mesh translation invoke requires an authenticated mesh peer.")
		}
		nc := s.RedactedNodeConfig().Translation
		if !nc.Enabled || !nc.AllowMeshBorrow {
			return nil, NewAPIError(ErrCodeNotSupported, 503, "this node does not offer mesh translation borrowing")
		}
		var in MeshTranslateInvokeInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.Text) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "op and text are required")
		}
		out, apiErr := s.translator.executeLocal(ctx, in, true)
		if apiErr != nil {
			return nil, apiErr
		}
		return out, nil
	})
}

func (tp *translatePlugin) executeLocal(ctx context.Context, in MeshTranslateInvokeInput, meshBorrow bool) (MeshTranslateInvokeOutput, *APIError) {
	nc := tp.server.RedactedNodeConfig().Translation
	cl, base, _ := tp.localClient("", "", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
	}
	tp.cacheResolvedModel(base, nc.Model, resolvedModel)
	provPrefix := base
	if meshBorrow {
		provPrefix = "mesh:" + tp.server.hostID
	}
	provKey := translate.ProviderKey(provPrefix, resolvedModel, in.Learning)

	switch in.Op {
	case "to_english":
		if len(in.Batch) > 0 {
			outs, err := cl.TranslateBatchToEnglish(ctx, in.Batch, in.ContextHint)
			if err != nil {
				return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
			}
			first := ""
			if len(outs) > 0 {
				first = outs[0]
			}
			return MeshTranslateInvokeOutput{
				Translated:      first,
				BatchTranslated: outs,
				ProviderKey:     provKey,
				Model:           resolvedModel,
				ProviderNodeID:  tp.server.hostID,
			}, nil
		}
		sentEN, err := cl.TranslateToEnglish(ctx, in.Text)
		if err != nil {
			return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
		}
		return MeshTranslateInvokeOutput{
			Translated:     sentEN,
			ProviderKey:    provKey,
			Model:          resolvedModel,
			ProviderNodeID: tp.server.hostID,
		}, nil
	case "analyze_chinese":
		res, err := cl.AnalyzeToChineseStream(ctx, in.Text, in.Learning, nil)
		if err != nil {
			return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
		}
		phrases := make([]agentsvc.TranslationPhrase, 0, len(res.Phrases))
		for _, ph := range res.Phrases {
			phrases = append(phrases, agentsvc.TranslationPhrase{
				Expression: ph.Expression,
				Meaning:    ph.Meaning,
				Example:    ph.Example,
			})
		}
		return MeshTranslateInvokeOutput{
			Translated:     res.Translation,
			ReadingText:    res.ReadingText,
			Phrases:        phrases,
			ProviderKey:    provKey,
			Model:          resolvedModel,
			ProviderNodeID: tp.server.hostID,
		}, nil
	default:
		return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeBadRequest, 400, "unsupported translation op")
	}
}
