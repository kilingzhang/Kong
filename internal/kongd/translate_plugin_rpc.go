//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/translate"
)

func (s *Server) registerTranslationMethods() {
	s.RegisterMethod("plugin.translation.models", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing translation models is only for your devices.")
		}
		var in kongrpc.TranslationModelsInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		cl, base, _ := s.translator.localClient(in.ProviderID, in.BaseURL, "", in.APIKey)
		models, err := cl.ListModels(ctx)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
		}
		autoModel := ""
		if len(models) > 0 {
			autoModel = models[0]
			s.translator.cacheResolvedModel(base, "", autoModel)
		}
		return kongrpc.TranslationModelsOutput{
			Models:            models,
			AutoResolvedModel: autoModel,
			BaseURL:           base,
		}, nil
	})

	s.RegisterMethod("plugin.translation.test", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Testing translation backend is only for your devices.")
		}
		var in kongrpc.TranslationTestInput
		if len(payload) > 0 {
			_ = json.Unmarshal(payload, &in)
		}
		cl, base, _ := s.translator.localClient(in.ProviderID, in.BaseURL, in.Model, in.APIKey)
		models, chosen, err := cl.TestConnection(ctx)
		if err != nil {
			return kongrpc.TranslationTestOutput{
				OK:      false,
				BaseURL: base,
				Error:   err.Error(),
			}, nil
		}
		if len(models) > 0 {
			s.translator.cacheResolvedModel(base, in.Model, models[0])
		}
		fullNC := s.RedactedNodeConfig()
		res := kongproto.ResolveTranslationBackend(fullNC)
		configuredBase := strings.TrimRight(strings.TrimSpace(fullNC.Translation.BaseURL), "/")
		if !res.UsingProvider && strings.TrimSpace(in.ProviderID) == "" &&
			!fullNC.Translation.Enabled && (strings.TrimSpace(in.BaseURL) == "" || strings.EqualFold(base, configuredBase)) {
			fullNC.Translation.Enabled = true
			_, _ = s.updateNodeConfig(ctx, fullNC)
		}
		return kongrpc.TranslationTestOutput{
			OK:      true,
			Models:  models,
			Model:   chosen,
			BaseURL: base,
		}, nil
	})

	s.RegisterMethod("plugin.translation.retranslate_item", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		return s.handleRetranslateItem(p, payload)
	})

	s.RegisterMethod("plugin.translation.retranslate_request", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		return s.handleRetranslateRequest(p, payload)
	})

	s.RegisterMethod("plugin.translation.cancel_item", func(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Canceling a translation is only for your devices.")
		}
		var in kongrpc.TranslationCancelInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		return kongrpc.TranslationCancelOutput{Canceled: s.translator.CancelAssistantItem(in.SessionID, in.ItemID)}, nil
	})

	s.RegisterMethod("plugin.translation.cache.stats", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading translation cache stats is only for your devices.")
		}
		return kongrpc.TranslationCacheStatsOutput{Entries: s.translator.cacheCount()}, nil
	})

	s.RegisterMethod("plugin.translation.cache.clear", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Clearing translation cache is only for your devices.")
		}
		return kongrpc.TranslationCacheClearOutput{Cleared: s.translator.clearCache()}, nil
	})

	s.RegisterMethod("plugin.translation.translate", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Translating text is only for your devices.")
		}
		var in kongrpc.MeshTranslateInvokeInput
		if err := json.Unmarshal(payload, &in); err != nil || (strings.TrimSpace(in.Text) == "" && len(in.Batch) == 0) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "op and text are required")
		}
		if in.Op != "to_english" && in.Op != "analyze_chinese" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "unsupported translation op")
		}
		var out kongrpc.MeshTranslateInvokeOutput
		var apiErr *kongproto.APIError
		if in.Document {
			out, apiErr = s.translator.translateDocument(ctx, in)
		} else {
			out, apiErr = s.translator.translateAnywhere(ctx, in)
		}
		if apiErr != nil {
			return nil, apiErr
		}
		return out, nil
	})

	s.RegisterMethod("mesh.translate.invoke", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Mesh translation invoke requires an authenticated mesh peer.")
		}
		backend := kongproto.ResolveTranslationBackend(s.RedactedNodeConfig())
		if !backend.Enabled || !backend.AllowMeshBorrow {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 503, "this node does not offer mesh translation borrowing")
		}
		var in kongrpc.MeshTranslateInvokeInput
		if err := json.Unmarshal(payload, &in); err != nil || (strings.TrimSpace(in.Text) == "" && len(in.Batch) == 0) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "op and text are required")
		}
		out, apiErr := s.translator.executeLocal(ctx, in, true)
		if apiErr != nil {
			return nil, apiErr
		}
		return out, nil
	})
}

// translateAnywhere answers from the cache, this node's backend, or a peer's.
func (tp *translatePlugin) translateAnywhere(ctx context.Context, in kongrpc.MeshTranslateInvokeInput) (kongrpc.MeshTranslateInvokeOutput, *kongproto.APIError) {
	if !in.Force {
		if cached, ok := tp.lookupInvokeCache(in); ok {
			return cached, nil
		}
	}
	unavailable := kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "no translation backend available on this node or mesh")
	var localErr *kongproto.APIError
	if kongproto.ResolveTranslationBackend(tp.server.RedactedNodeConfig()).Enabled {
		out, apiErr := tp.executeLocal(ctx, in, false)
		if apiErr == nil {
			return out, nil
		}
		localErr = apiErr
	}
	if tp.server.transports.peerHub != nil {
		peerRes, err := tp.invokeBorrow(ctx, in)
		if err == nil {
			tp.storeInvokeCache(in, peerRes)
			return peerRes, nil
		}
		if err.Error() != "no mesh peer available for translation" {
			unavailable = kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
		}
	}
	if localErr != nil {
		return kongrpc.MeshTranslateInvokeOutput{}, localErr
	}
	return kongrpc.MeshTranslateInvokeOutput{}, unavailable
}

// translateDocument asks only for the pieces of in that are not cached, so an
// edited document costs what changed in it.
func (tp *translatePlugin) translateDocument(ctx context.Context, in kongrpc.MeshTranslateInvokeInput) (kongrpc.MeshTranslateInvokeOutput, *kongproto.APIError) {
	pieces := make([]string, len(in.Batch))
	asked := in
	asked.Batch = nil
	var at []int
	for i, seg := range in.Batch {
		if !in.Force {
			if ent, ok := tp.lookupDocumentPiece(in.Op, seg.Text); ok {
				pieces[i] = ent.Translated
				continue
			}
		}
		asked.Batch = append(asked.Batch, seg)
		at = append(at, i)
	}
	if len(at) == 0 {
		return kongrpc.MeshTranslateInvokeOutput{BatchTranslated: pieces, Cached: true}, nil
	}
	out, apiErr := tp.translateAnywhere(ctx, asked)
	if apiErr != nil {
		return kongrpc.MeshTranslateInvokeOutput{}, apiErr
	}
	if len(out.BatchTranslated) != len(at) {
		return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, "translation does not match the document")
	}
	for i, translated := range out.BatchTranslated {
		pieces[at[i]] = translated
	}
	out.Translated, out.BatchTranslated = "", pieces
	return out, nil
}

func (tp *translatePlugin) executeLocal(ctx context.Context, in kongrpc.MeshTranslateInvokeInput, meshBorrow bool) (kongrpc.MeshTranslateInvokeOutput, *kongproto.APIError) {
	if in.Document {
		// Another window may have the pieces translated by the time it is this
		// request's turn, so the cache is looked at after the wait.
		select {
		case tp.documentSem <- struct{}{}:
			defer func() { <-tp.documentSem }()
		case <-ctx.Done():
			return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeCancelled, 499, "cancelled")
		}
	}
	if !in.Force {
		if cached, ok := tp.lookupInvokeCache(in); ok {
			cached.ProviderNodeID = tp.server.hostID
			return cached, nil
		}
	}
	cl, base, configuredModel := tp.localClient("", "", "", "")
	resolvedModel, err := cl.ResolveModel(ctx)
	if err != nil {
		return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
	}
	tp.cacheResolvedModel(base, configuredModel, resolvedModel)
	provPrefix := base
	if meshBorrow {
		provPrefix = "mesh:" + tp.server.hostID
	}
	provKey := translate.ProviderKey(provPrefix, resolvedModel, in.Learning)
	if in.Document && len(in.Batch) > 0 {
		pieces := make([]string, len(in.Batch))
		for i, seg := range in.Batch {
			pieces[i] = seg.Text
		}
		target := translate.DocumentToChinese
		if in.Op == "to_english" {
			target = translate.DocumentToEnglish
		}
		outs, err := cl.TranslateDocument(ctx, pieces, target, in.ContextHint)
		if err != nil {
			return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
		}
		out := kongrpc.MeshTranslateInvokeOutput{
			BatchTranslated: outs, ProviderKey: provKey, Model: resolvedModel, ProviderNodeID: tp.server.hostID,
		}
		tp.storeInvokeCache(in, out)
		return out, nil
	}

	switch in.Op {
	case "to_english":
		if len(in.Batch) > 0 {
			outs, err := cl.TranslateBatchToEnglish(ctx, in.Batch, in.ContextHint)
			if err != nil {
				return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
			}
			first := ""
			if len(outs) > 0 {
				first = outs[0]
			}
			out := kongrpc.MeshTranslateInvokeOutput{
				Translated:      first,
				BatchTranslated: outs,
				ProviderKey:     provKey,
				Model:           resolvedModel,
				ProviderNodeID:  tp.server.hostID,
			}
			tp.storeInvokeCache(in, out)
			return out, nil
		}
		sentEN, err := cl.TranslateToEnglish(ctx, in.Text)
		if err != nil {
			return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
		}
		out := kongrpc.MeshTranslateInvokeOutput{
			Translated:     sentEN,
			ProviderKey:    provKey,
			Model:          resolvedModel,
			ProviderNodeID: tp.server.hostID,
		}
		tp.storeInvokeCache(in, out)
		return out, nil
	case "analyze_chinese":
		if len(in.Batch) > 0 {
			texts := make([]string, len(in.Batch))
			for i, seg := range in.Batch {
				texts[i] = seg.Text
			}
			outs, err := cl.TranslateBatchToChinese(ctx, texts)
			if err != nil {
				return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
			}
			first := ""
			for _, s := range outs {
				if strings.TrimSpace(s) != "" {
					first = s
					break
				}
			}
			out := kongrpc.MeshTranslateInvokeOutput{
				Translated:      first,
				BatchTranslated: outs,
				ProviderKey:     provKey,
				Model:           resolvedModel,
				ProviderNodeID:  tp.server.hostID,
			}
			tp.storeInvokeCache(in, out)
			return out, nil
		}
		res, err := cl.AnalyzeToChineseStream(ctx, in.Text, in.Learning, nil)
		if err != nil {
			return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
		}
		phrases := make([]agentproto.TranslationPhrase, 0, len(res.Phrases))
		for _, ph := range res.Phrases {
			phrases = append(phrases, agentproto.TranslationPhrase{
				Expression: ph.Expression,
				Meaning:    ph.Meaning,
				Example:    ph.Example,
			})
		}
		out := kongrpc.MeshTranslateInvokeOutput{
			Translated:     res.Translation,
			ReadingText:    res.ReadingText,
			Phrases:        phrases,
			ProviderKey:    provKey,
			Model:          resolvedModel,
			ProviderNodeID: tp.server.hostID,
		}
		tp.storeInvokeCache(in, out)
		return out, nil
	default:
		return kongrpc.MeshTranslateInvokeOutput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "unsupported translation op")
	}
}

func (s *Server) handleRetranslateItem(p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Retranslating an item is only for your devices.")
	}
	var in kongrpc.TranslationRetranslateInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	if in.AnsweredInput != nil {
		if ov, hit := s.translator.translateAnsweredInput(in.SessionID, *in.AnsweredInput, in.Force); hit && ov != nil {
			return *ov, nil
		}
		return map[string]any{"queued": true}, nil
	}
	if strings.TrimSpace(in.Text) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id and text are required")
	}
	if ov, hit := s.translator.translateAssistantItem(in.SessionID, in.ItemID, in.Text, in.Force); hit && ov != nil {
		return *ov, nil
	}
	return map[string]any{"queued": true}, nil
}

func (s *Server) handleRetranslateRequest(p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if !isYourDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Retranslating a request is only for your devices.")
	}
	var in kongrpc.TranslationRetranslateRequestInput
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
	}
	if in.AnsweredInput != nil {
		if ov, hit := s.translator.translateAnsweredInput(in.SessionID, *in.AnsweredInput, in.Force); hit && ov != nil {
			return *ov, nil
		}
		return map[string]any{"queued": true}, nil
	}
	var req agentproto.PendingRequest
	var found bool
	if reqID := strings.TrimSpace(in.RequestID); reqID != "" && s.agent != nil {
		req, found = s.agent.LookupPendingRequest(in.SessionID, reqID)
	}
	if !found && in.Request != nil && strings.TrimSpace(in.Request.ID) != "" {
		req = agentproto.ClonePendingRequest(*in.Request)
		if strings.TrimSpace(req.SessionID) == "" {
			req.SessionID = strings.TrimSpace(in.SessionID)
		}
		found = true
	}
	if !found && s.agent != nil {
		if reqIDOrItem := strings.TrimSpace(in.RequestID); reqIDOrItem != "" {
			for _, rec := range s.agent.AnsweredInputsForSession(in.SessionID) {
				if rec.ID == reqIDOrItem {
					if ov, hit := s.translator.translateAnsweredInput(in.SessionID, rec, in.Force); hit && ov != nil {
						return *ov, nil
					}
					return map[string]any{"queued": true}, nil
				}
			}
		}
	}
	if !found {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "pending request or answered_input is required")
	}
	if ov, hit := s.translator.translatePendingRequest(req, in.Force); hit && ov != nil {
		return *ov, nil
	}
	return map[string]any{"queued": true}, nil
}
