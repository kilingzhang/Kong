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
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing translation models requires an authenticated owner or paired device.")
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
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Testing translation backend requires an authenticated owner or paired device.")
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
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Canceling a translation requires an authenticated owner or paired device.")
		}
		var in kongrpc.TranslationCancelInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		return kongrpc.TranslationCancelOutput{Canceled: s.translator.CancelAssistantItem(in.SessionID, in.ItemID)}, nil
	})

	s.RegisterMethod("plugin.translation.cache.stats", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Reading translation cache stats requires an authenticated owner or paired device.")
		}
		return kongrpc.TranslationCacheStatsOutput{Entries: s.translator.cacheCount()}, nil
	})

	s.RegisterMethod("plugin.translation.cache.clear", func(_ context.Context, p kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Clearing translation cache requires an authenticated owner or paired device.")
		}
		return kongrpc.TranslationCacheClearOutput{Cleared: s.translator.clearCache()}, nil
	})

	s.RegisterMethod("plugin.translation.translate", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Translating text requires an authenticated owner or paired device.")
		}
		var in kongrpc.MeshTranslateInvokeInput
		if err := json.Unmarshal(payload, &in); err != nil || (strings.TrimSpace(in.Text) == "" && len(in.Batch) == 0) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "op and text are required")
		}
		if in.Op != "to_english" && in.Op != "analyze_chinese" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "unsupported translation op")
		}
		if !in.Force {
			if cached, ok := s.translator.lookupInvokeCache(in); ok {
				return cached, nil
			}
		}
		backend := kongproto.ResolveTranslationBackend(s.RedactedNodeConfig())
		var localErr *kongproto.APIError
		if backend.Enabled {
			out, apiErr := s.translator.executeLocal(ctx, in, false)
			if apiErr == nil {
				return out, nil
			}
			localErr = apiErr
		}
		if s.transports.peerHub != nil {
			peerRes, bErr := s.translator.invokeBorrow(ctx, in)
			if bErr == nil {
				s.translator.storeInvokeCache(in, peerRes)
				return peerRes, nil
			}
			if localErr != nil {
				return nil, localErr
			}
			if bErr.Error() == "no mesh peer available for translation" {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "no translation backend available on this node or mesh")
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, bErr.Error())
		}
		if localErr != nil {
			return nil, localErr
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 503, "no translation backend available on this node or mesh")
	})

	s.RegisterMethod("mesh.translate.invoke", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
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

func (tp *translatePlugin) executeLocal(ctx context.Context, in kongrpc.MeshTranslateInvokeInput, meshBorrow bool) (kongrpc.MeshTranslateInvokeOutput, *kongproto.APIError) {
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
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Retranslating an item requires an authenticated owner or paired device.")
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
	if !canManageDevice(p) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Retranslating a request requires an authenticated owner or paired device.")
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
