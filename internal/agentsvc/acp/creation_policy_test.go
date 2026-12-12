//go:build !ios && !android

package acp_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
)

func TestACPCreationPolicyFallbackAndExistingBinding(t *testing.T) {
	for _, key := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_MODEL_CATALOG"} {
		t.Setenv(key, "")
	}
	t.Setenv("PATH", t.TempDir())
	var enabled atomic.Bool
	enabled.Store(true)
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), CreationModeEnabled: enabled.Load})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	creationProject, creationSession, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, t.TempDir(), "Creation", true)
	if err != nil {
		t.Fatal(err)
	}
	normalProject, _, err := svc.AddProject("Normal", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	normalSession, _, err := svc.CreateSession(normalProject.ID, "Normal", "", "")
	if err != nil {
		t.Fatal(err)
	}
	peer := &mockGenericACPPeer{supportsFork: true}
	driver := acp.NewDriver(acp.Options{Service: svc, TransportFactory: peer.factory})
	t.Cleanup(func() { _ = driver.Close() })
	ctx := context.Background()
	for _, test := range []struct {
		session  agentproto.Session
		project  agentproto.Project
		creation bool
	}{
		{creationSession, creationProject, true},
		{normalSession, normalProject, false},
	} {
		config := agentsvc.ProviderSessionConfig{SessionID: test.session.ID, ProviderInstanceID: "acp:opencode", Cwd: test.project.RootPath, DeveloperInstructions: "Profile guidance"}
		binding, err := driver.OpenSession(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		peer.mu.Lock()
		before := len(peer.prompts)
		peer.mu.Unlock()
		if _, err := binding.StartTurn(ctx, agentsvc.ProviderTurnRequest{SessionID: test.session.ID, Prompt: "Explain this repository", DeveloperInstr: "Turn guidance"}); err != nil {
			t.Fatal(err)
		}
		var prompt string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			peer.mu.Lock()
			if len(peer.prompts) > before {
				prompt = peer.prompts[before]
			}
			peer.mu.Unlock()
			if prompt != "" {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if prompt == "" || strings.Contains(prompt, "Kong's Creation Mode engineering agent") != test.creation || !strings.Contains(prompt, "Turn guidance") {
			t.Fatalf("creation=%v: unexpected prompt %q", test.creation, prompt)
		}
		if !strings.Contains(prompt, "render_html") {
			t.Fatalf("creation=%v: ACP prompt missing the shared visual answer guidance: %q", test.creation, prompt)
		}
		if test.creation {
			enabled.Store(false)
			if _, err := binding.StartTurn(ctx, agentsvc.ProviderTurnRequest{Prompt: "Must not run"}); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
				t.Fatalf("existing binding bypassed disabled policy: %v", err)
			}
			if _, err := binding.ForkSession(ctx, agentsvc.ProviderForkOptions{}); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
				t.Fatalf("existing binding fork bypassed disabled policy: %v", err)
			}
			if _, err := driver.OpenSession(ctx, config); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
				t.Fatalf("resume bypassed disabled policy: %v", err)
			}
			peer.mu.Lock()
			if len(peer.prompts) != before+1 || peer.forkCalls != 0 {
				t.Error("disabled work reached ACP peer")
			}
			peer.mu.Unlock()
		}
		_ = binding.Close()
	}
}
