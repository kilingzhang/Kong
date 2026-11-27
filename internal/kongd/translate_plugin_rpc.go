//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/translate"
)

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
		if ov, hit := s.translator.translateAssistantItem(in.SessionID, in.ItemID, in.Text, in.Force); hit && ov != nil {
			return *ov, nil
		}
		return map[string]any{"queued": true}, nil
	})

	s.RegisterMethod("plugin.translation.cancel_item", "Cancel one in-flight assistant reply translation.", true, func(_ context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Canceling a translation requires an authenticated owner or paired device.")
		}
		var in TranslationCancelInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.SessionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "session_id is required")
		}
		return TranslationCancelOutput{Canceled: s.translator.CancelAssistantItem(in.SessionID, in.ItemID)}, nil
	})

	s.RegisterMethod("plugin.translation.cache.stats", "Return cached translation entry count for this node.", false, func(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Reading translation cache stats requires an authenticated owner or paired device.")
		}
		return TranslationCacheStatsOutput{Entries: s.translator.cacheCount()}, nil
	})

	s.RegisterMethod("plugin.translation.cache.clear", "Clear persisted translation cache entries on this node.", true, func(_ context.Context, p Principal, _ json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Clearing translation cache requires an authenticated owner or paired device.")
		}
		return TranslationCacheClearOutput{Cleared: s.translator.clearCache()}, nil
	})

	s.RegisterMethod("plugin.translation.translate", "Translate or analyze text using this node's local backend, falling back to an online mesh peer.", false, func(ctx context.Context, p Principal, payload json.RawMessage) (any, *APIError) {
		if !canManageDevice(p) {
			return nil, NewAPIError(ErrCodeRefused, 403, "Translating text requires an authenticated owner or paired device.")
		}
		var in MeshTranslateInvokeInput
		if err := json.Unmarshal(payload, &in); err != nil || (strings.TrimSpace(in.Text) == "" && len(in.Batch) == 0) {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "op and text are required")
		}
		if in.Op != "to_english" && in.Op != "analyze_chinese" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "unsupported translation op")
		}
		if !in.Force {
			if cached, ok := s.translator.lookupInvokeCache(in); ok {
				return cached, nil
			}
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
		if err := json.Unmarshal(payload, &in); err != nil || (strings.TrimSpace(in.Text) == "" && len(in.Batch) == 0) {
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
	if !in.Force {
		if cached, ok := tp.lookupInvokeCache(in); ok {
			cached.ProviderNodeID = tp.server.hostID
			return cached, nil
		}
	}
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
			out := MeshTranslateInvokeOutput{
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
			return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeClientUnavailable, 502, err.Error())
		}
		out := MeshTranslateInvokeOutput{
			Translated:     sentEN,
			ProviderKey:    provKey,
			Model:          resolvedModel,
			ProviderNodeID: tp.server.hostID,
		}
		tp.storeInvokeCache(in, out)
		return out, nil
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
		out := MeshTranslateInvokeOutput{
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
		return MeshTranslateInvokeOutput{}, NewAPIError(ErrCodeBadRequest, 400, "unsupported translation op")
	}
}
