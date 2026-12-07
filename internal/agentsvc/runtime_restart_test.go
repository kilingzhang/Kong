//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"errors"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/claude"
	"kong/internal/agentsvc/codex"
)

// Every first-party driver that keeps long-lived child processes must expose the
// shared restart hook so the Advanced "Restart now" control works for all agents.
var (
	_ agentsvc.RuntimeRestarter = (*codex.Driver)(nil)
	_ agentsvc.RuntimeRestarter = (*claude.Driver)(nil)
	_ agentsvc.RuntimeRestarter = (*antigravity.Driver)(nil)
)

func TestProviderRestartRuntimeRejectsUnknownDriver(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	if _, err := svc.ProviderRestartRuntime(context.Background(), "not-a-driver", false); !errors.Is(err, agentsvc.ErrUnsupportedCapability) {
		t.Fatalf("unknown driver err = %v, want ErrUnsupportedCapability", err)
	}
}
