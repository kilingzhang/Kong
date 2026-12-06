//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"kong/internal/aiprovider"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func (s *Server) syncAIProviderRegistry() {
	if s == nil || s.aiProviders == nil {
		return
	}
	ai := s.RedactedNodeConfig().AI
	if os.Getenv("KONG_SYSTEMONE_DISABLE") == "1" {
		ai.SystemOne.Enabled = false
	}
	s.aiProviders.Configure(ai, s.AIProviderAPIKeysSnapshot(), s.SystemOneToken())
}

func (s *Server) resolveChatDriverForRPC(providerID, protocol, baseURL, defaultModel, apiKey string) (aiprovider.ChatCompleter, string, error) {
	pid := strings.TrimSpace(providerID)
	proto := strings.TrimSpace(protocol)
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	model := strings.TrimSpace(defaultModel)
	key := strings.TrimSpace(apiKey)

	if pid != "" && proto == "" && base == "" && model == "" && key == "" {
		if drv, cfg, err := s.aiProviders.Chat(pid); err == nil {
			_, _ = aiprovider.ProviderSummary(drv)
			return drv, cfg.BaseURL, nil
		} else if !errors.Is(err, aiprovider.ErrProviderDisabled) {
			return nil, "", err
		}
	}

	var cfg kongproto.AIProviderConfig
	if pid != "" {
		if saved, ok := kongproto.ResolveAIProvider(s.RedactedNodeConfig().AI, pid); ok {
			cfg = saved
			if key == "" {
				key = s.AIProviderAPIKey(saved.ID)
			}
		}
	}
	if cfg.ID == "" {
		cfg.ID = pid
	}
	if proto != "" {
		cfg.Protocol = proto
	}
	if base != "" {
		cfg.BaseURL = base
	}
	if model != "" {
		cfg.DefaultModel = model
	}
	drv, err := s.aiProviders.BuildChatProbe(cfg, key)
	if err != nil {
		return nil, cfg.BaseURL, err
	}
	return drv, cfg.BaseURL, nil
}

func (s *Server) registerAIProviderMethods() {
	s.RegisterMethod("ai.provider.models", "List available models from a configured or draft AI provider.", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing AI provider models requires an authenticated owner or paired device.")
		}
		var in kongrpc.AIProviderModelsInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		drv, base, err := s.resolveChatDriverForRPC(in.ProviderID, in.Protocol, in.BaseURL, "", in.APIKey)
		if err != nil {
			code := kongproto.ErrCodeBadRequest
			status := 400
			if errors.Is(err, aiprovider.ErrProviderNotFound) {
				code = kongproto.ErrCodeNotFound
				status = 404
			}
			return nil, kongproto.NewAPIError(code, status, err.Error())
		}
		models, err := drv.ListModels(ctx)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, 502, err.Error())
		}
		autoModel := ""
		if len(models) > 0 {
			autoModel = models[0]
		}
		return kongrpc.AIProviderModelsOutput{
			Models:            models,
			AutoResolvedModel: autoModel,
			BaseURL:           base,
		}, nil
	})

	s.RegisterMethod("ai.provider.test", "Test connectivity to a configured or draft AI provider endpoint.", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Testing an AI provider requires an authenticated owner or paired device.")
		}
		var in kongrpc.AIProviderTestInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		drv, base, err := s.resolveChatDriverForRPC(in.ProviderID, in.Protocol, in.BaseURL, in.Model, in.APIKey)
		if err != nil {
			return kongrpc.AIProviderTestOutput{
				OK:      false,
				BaseURL: base,
				Error:   err.Error(),
			}, nil
		}
		probe, err := drv.TestConnection(ctx)
		if err != nil {
			return kongrpc.AIProviderTestOutput{
				OK:        false,
				BaseURL:   firstNonEmptyString(probe.Endpoint, base),
				Models:    probe.Models,
				LatencyMs: probe.LatencyMs,
				Error:     err.Error(),
			}, nil
		}
		return kongrpc.AIProviderTestOutput{
			OK:        true,
			Models:    probe.Models,
			Model:     probe.Model,
			BaseURL:   firstNonEmptyString(probe.Endpoint, base),
			LatencyMs: probe.LatencyMs,
		}, nil
	})

	s.RegisterMethod("ai.systemone.test", "Test connectivity to the configured or draft SystemOne endpoint.", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Testing SystemOne requires an authenticated owner or paired device.")
		}
		var in kongrpc.SystemOneTestInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		epOverride := strings.TrimSpace(in.Endpoint)
		modelOverride := strings.TrimSpace(in.Model)
		tokOverride := strings.TrimSpace(in.Token)
		cur := s.RedactedNodeConfig().AI.SystemOne
		if epOverride == "" && modelOverride == "" && tokOverride == "" && in.TimeoutMs <= 0 {
			if eval, sysCfg, ok := s.aiProviders.SystemOne(); ok {
				probe, err := eval.TestConnection(ctx)
				if err != nil {
					return kongrpc.SystemOneTestOutput{
						OK:        false,
						Endpoint:  firstNonEmptyString(probe.Endpoint, sysCfg.Endpoint),
						Model:     firstNonEmptyString(probe.Model, sysCfg.Model),
						LatencyMs: probe.LatencyMs,
						Error:     err.Error(),
					}, nil
				}
				return kongrpc.SystemOneTestOutput{
					OK:        true,
					Endpoint:  firstNonEmptyString(probe.Endpoint, sysCfg.Endpoint),
					Model:     firstNonEmptyString(probe.Model, sysCfg.Model),
					LatencyMs: probe.LatencyMs,
				}, nil
			}
		}
		cfg := cur
		if epOverride != "" {
			cfg.Endpoint = epOverride
		}
		if strings.TrimSpace(cfg.Endpoint) == "" {
			cfg.Endpoint = kongproto.DefaultSystemOneURL
		}
		if modelOverride != "" {
			cfg.Model = modelOverride
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = kongproto.DefaultSystemOneModel
		}
		if in.TimeoutMs > 0 {
			cfg.TimeoutMs = in.TimeoutMs
		}
		if cfg.TimeoutMs <= 0 {
			cfg.TimeoutMs = kongproto.DefaultSystemOneTimeoutMs
		}
		tok := tokOverride
		if tok == "" {
			tok = s.SystemOneToken()
		}
		drv, err := s.aiProviders.BuildSystemOneProbe(cfg, tok)
		if err != nil {
			return kongrpc.SystemOneTestOutput{
				OK:       false,
				Endpoint: cfg.Endpoint,
				Model:    cfg.Model,
				Error:    err.Error(),
			}, nil
		}
		timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		probe, err := drv.TestConnection(reqCtx)
		if err != nil {
			return kongrpc.SystemOneTestOutput{
				OK:        false,
				Endpoint:  firstNonEmptyString(probe.Endpoint, cfg.Endpoint),
				Model:     firstNonEmptyString(probe.Model, cfg.Model),
				LatencyMs: probe.LatencyMs,
				Error:     err.Error(),
			}, nil
		}
		return kongrpc.SystemOneTestOutput{
			OK:        true,
			Endpoint:  firstNonEmptyString(probe.Endpoint, cfg.Endpoint),
			Model:     firstNonEmptyString(probe.Model, cfg.Model),
			LatencyMs: probe.LatencyMs,
		}, nil
	})
}
