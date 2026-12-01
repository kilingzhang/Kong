//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestAntigravitySessionMetaCreationInstructions(t *testing.T) {
	advertised := agyInitResult{}
	advertised.AgentCapabilities.Meta = map[string]any{
		"antigravity": map[string]any{"systemPrompt": map[string]any{"append": true}},
	}
	for _, test := range []struct {
		name         string
		init         agyInitResult
		version      string
		instructions string
		wantAppend   string
		wantDisabled bool
	}{
		{name: "default off", init: advertised, version: "1.5.12"},
		{name: "empty policy text", init: advertised, version: "1.5.12", instructions: " \n "},
		{name: "precomputed policy text", init: advertised, version: "1.5.12", instructions: " creation policy \n", wantAppend: "creation policy"},
		{name: "unadvertised fallback", version: "1.5.12", instructions: "creation policy"},
		{name: "legacy disabled tools", version: "1.4.3", wantDisabled: true},
		{name: "legacy implicit append", version: "1.4.5", instructions: "creation policy", wantAppend: "creation policy", wantDisabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := buildAntigravitySessionMeta(test.init, test.version, test.instructions)
			agyMeta, _ := meta["antigravity"].(map[string]any)
			prompt, hasPrompt := agyMeta["systemPrompt"].(map[string]any)
			if hasPrompt != (test.wantAppend != "") || (hasPrompt && prompt["append"] != test.wantAppend) {
				t.Fatalf("system prompt = %#v, want append %q", prompt, test.wantAppend)
			}
			_, hasDisabled := agyMeta["disabledTools"]
			if hasDisabled != test.wantDisabled {
				t.Fatalf("disabled tools = %#v, want present %v", agyMeta["disabledTools"], test.wantDisabled)
			}
			if test.wantAppend == "" && !test.wantDisabled && meta != nil {
				t.Fatalf("unexpected metadata: %#v", meta)
			}
		})
	}
}

func TestAntigravityCreationPolicyBlocksSessionOpen(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	driver := &Driver{svc: svc}
	for _, projectOnly := range []bool{false, true} {
		for _, threadID := range []string{"", "existing-thread"} {
			t.Run(fmt.Sprintf("project=%v/thread=%s", projectOnly, threadID), func(t *testing.T) {
				sess := agentproto.Session{ID: "creation-session"}
				proj := agentproto.Project{RootPath: t.TempDir()}
				if projectOnly {
					proj.Meta = map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}
				} else {
					sess.Lineage.Role = agentproto.SessionRoleCreation
				}
				if threadID != "" {
					sess.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", threadID, 0)
				}
				_, _, _, _, err := driver.ensureAntigravitySession(context.Background(), antigravitySessionSetupParams{sess: sess, proj: proj})
				if !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
					t.Fatalf("open policy error = %v", err)
				}
			})
		}
	}
}

func TestAntigravityCreationFallbackUsesLivePolicy(t *testing.T) {
	enabled := true
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), CreationModeEnabled: func() bool { return enabled }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	driver := &Driver{svc: svc, agy: newAntigravityState(Options{})}
	client := &agyACPClient{runtimeVersion: "1.5.12"}
	for _, projectOnly := range []bool{false, true} {
		sess := agentproto.Session{ID: "creation-session"}
		proj := agentproto.Project{RootPath: t.TempDir()}
		if projectOnly {
			proj.Meta = map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}
		} else {
			sess.Lineage.Role = agentproto.SessionRoleCreation
		}
		enabled = true
		prep, err := driver.prepareAntigravityContextualPrompt(sess, proj, client, agyPromptPrepInput{prompt: "Hello", threadID: "existing-thread"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(fmt.Sprint(prep.blocks), svc.CreationInstructions(sess, proj)) || prep.pendingInstState == nil || !prep.pendingInstState.creationFallback {
			t.Fatalf("missing centralized fallback: %+v", prep)
		}
		enabled = false
		if _, err := driver.prepareAntigravityContextualPrompt(sess, proj, client, agyPromptPrepInput{prompt: "Hello"}); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
			t.Fatalf("disabled turn policy error = %v", err)
		}
	}
}

func TestAntigravityCreationPolicyBlocksExistingBindingStartTurn(t *testing.T) {
	enabled := true
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), CreationModeEnabled: func() bool { return enabled }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	_, sess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, t.TempDir(), "Existing creation", true)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "existing-thread", 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	driver := &Driver{svc: svc}
	binding := newAntigravitySession(driver, agentsvc.ProviderSessionConfig{SessionID: sess.ID})
	enabled = false
	if _, err := binding.StartTurn(context.Background(), agentsvc.ProviderTurnRequest{Prompt: "Continue", Model: "must-not-apply"}); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
		t.Fatalf("existing binding turn policy error = %v", err)
	}
	if binding.CurrentModel() != "" {
		t.Fatal("disabled start mutated the existing binding")
	}
	stored, _, ok := svc.Store().FindSessionAny(sess.ID)
	if !ok || stored.ActiveNativeThreadID() != "existing-thread" {
		t.Fatalf("disabled start changed stored binding: %+v", stored)
	}
}
