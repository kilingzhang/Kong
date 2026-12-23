//go:build !ios && !android

package kongd

import (
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestAgentUpdatesAreAutomaticUnlessTurnedOff(t *testing.T) {
	for policy, want := range map[string]string{
		"check":  "auto", // the default of earlier versions, never a choice
		"":       "auto",
		"auto":   "auto",
		"manual": "manual",
		"off":    "manual",
	} {
		cfg := kongproto.NodeConfig{}
		cfg.Integrations.RuntimeUpdatePolicy = policy
		kongrpc.NormalizeNodeConfig(&cfg)
		if got := cfg.Integrations.RuntimeUpdatePolicy; got != want {
			t.Errorf("%q became %q, want %q", policy, got, want)
		}
	}
	if got := kongproto.DefaultNodeConfig(kongproto.ServerSettings{}).Integrations.RuntimeUpdatePolicy; got != "auto" {
		t.Errorf("a new computer starts with %q, want auto", got)
	}
}
