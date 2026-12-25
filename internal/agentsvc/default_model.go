//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

type providerModelLister interface {
	ListModels(ctx context.Context, providerInstanceID string) ([]agentproto.ModelOption, error)
}

// providerConfiguredDefaultModel lets a driver expose the default model from
// its own effective configuration. That value is authoritative for the
// explicit "Default Model" selection because the catalog's recommended default
// may be a display alias that the provider's configured router cannot serve.
// A project's folder can configure a model of its own.
type providerConfiguredDefaultModel interface {
	ConfiguredDefaultModel(ctx context.Context, providerInstanceID, cwd string) (string, error)
}

// ResolveDefaultModelForProvider turns an authoritative empty model selection
// into the provider's advertised default model for cwd. Providers call it before
// starting a turn so an old live model cannot be inherited accidentally.
func ResolveDefaultModelForProvider(ctx context.Context, drv providerModelLister, providerInstanceID, cwd string) (string, error) {
	if drv == nil {
		return "", errors.New("provider does not expose a model catalog")
	}
	if configured, ok := drv.(providerConfiguredDefaultModel); ok {
		model, err := configured.ConfiguredDefaultModel(ctx, providerInstanceID, cwd)
		if err == nil && strings.TrimSpace(model) != "" {
			return strings.TrimSpace(model), nil
		}
	}
	models, err := drv.ListModels(ctx, providerInstanceID)
	if err != nil {
		return "", fmt.Errorf("resolve provider default model: %w", err)
	}
	opt, ok := agentproto.FindModelOption(models, "")
	if !ok {
		return "", errors.New("provider returned no default model")
	}
	model := strings.TrimSpace(opt.Model)
	if model == "" {
		model = strings.TrimSpace(opt.ID)
	}
	if model == "" {
		return "", errors.New("provider default model is empty")
	}
	return model, nil
}
