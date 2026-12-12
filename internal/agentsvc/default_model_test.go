//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"testing"

	"kong/internal/agentproto"
)

type defaultModelListerStub struct {
	models []agentproto.ModelOption
	err    error
}

func (s defaultModelListerStub) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return s.models, s.err
}

type configuredDefaultModelStub struct {
	defaultModelListerStub
	configured string
	configErr  error
}

func (s configuredDefaultModelStub) ConfiguredDefaultModel(context.Context) (string, error) {
	return s.configured, s.configErr
}

func TestResolveDefaultModelForProvider(t *testing.T) {
	got, err := ResolveDefaultModelForProvider(context.Background(), defaultModelListerStub{
		models: []agentproto.ModelOption{
			{ID: "first", Model: "first"},
			{ID: "default", Model: "provider-default", IsDefault: true},
		},
	}, "codex:default")
	if err != nil {
		t.Fatalf("ResolveDefaultModelForProvider: %v", err)
	}
	if got != "provider-default" {
		t.Fatalf("default model = %q, want provider-default", got)
	}
}

func TestResolveDefaultModelForProviderPrefersConfiguredDefault(t *testing.T) {
	drv := configuredDefaultModelStub{
		defaultModelListerStub: defaultModelListerStub{models: []agentproto.ModelOption{
			{ID: "catalog-default", Model: "catalog-default", IsDefault: true},
		}},
		configured: "configured-default",
	}
	got, err := ResolveDefaultModelForProvider(context.Background(), drv, "codex:default")
	if err != nil {
		t.Fatalf("ResolveDefaultModelForProvider: %v", err)
	}
	if got != "configured-default" {
		t.Fatalf("default model = %q, want configured-default", got)
	}

	drv.configured = ""
	got, err = ResolveDefaultModelForProvider(context.Background(), drv, "codex:default")
	if err != nil {
		t.Fatalf("ResolveDefaultModelForProvider fallback: %v", err)
	}
	if got != "catalog-default" {
		t.Fatalf("fallback default model = %q, want catalog-default", got)
	}
}

func TestResolveDefaultModelForProviderRejectsMissingCatalog(t *testing.T) {
	if _, err := ResolveDefaultModelForProvider(context.Background(), defaultModelListerStub{}, ""); err == nil {
		t.Fatal("expected an error when the provider returns no models")
	}
	if _, err := ResolveDefaultModelForProvider(context.Background(), defaultModelListerStub{err: errors.New("offline")}, ""); err == nil {
		t.Fatal("expected an error when the provider catalog is unavailable")
	}
}

func TestResolveProviderTurnModel(t *testing.T) {
	svc := &Service{}
	drv := defaultModelListerStub{models: []agentproto.ModelOption{
		{ID: "default", Model: "provider-default", IsDefault: true},
	}}

	model, forced, err := svc.resolveProviderTurnModel(context.Background(), drv, agentproto.ExecutionProfile{}, false)
	if err != nil || model != "provider-default" || forced {
		t.Fatalf("automatic empty selection = (%q, %v, %v), want (provider-default, false, nil)", model, forced, err)
	}
	model, forced, err = svc.resolveProviderTurnModel(context.Background(), drv, agentproto.ExecutionProfile{}, true)
	if err != nil || model != "provider-default" || !forced {
		t.Fatalf("explicit empty selection = (%q, %v, %v), want (provider-default, true, nil)", model, forced, err)
	}

	if model, forced, err := svc.resolveProviderTurnModel(context.Background(), defaultModelListerStub{err: errors.New("offline")}, agentproto.ExecutionProfile{}, false); err != nil || model != "" || forced {
		t.Fatalf("automatic catalog failure = (%q, %v, %v), want graceful empty selection", model, forced, err)
	}
	if _, _, err := svc.resolveProviderTurnModel(context.Background(), defaultModelListerStub{err: errors.New("offline")}, agentproto.ExecutionProfile{}, true); err == nil {
		t.Fatal("explicit default switch must fail instead of inheriting stale state")
	}
}
