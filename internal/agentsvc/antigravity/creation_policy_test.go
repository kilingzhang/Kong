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
	}{
		{name: "default off", init: advertised, version: "1.5.12"},
		{name: "empty policy text", init: advertised, version: "1.5.12", instructions: " \n "},
		{name: "precomputed policy text", init: advertised, version: "1.5.12", instructions: " creation policy \n", wantAppend: "creation policy"},
		{name: "unadvertised fallback", version: "1.5.12", instructions: "creation policy"},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := buildAntigravitySessionMeta(test.init, test.version, test.instructions, nil)
			agyMeta, _ := meta["antigravity"].(map[string]any)
			prompt, hasPrompt := agyMeta["systemPrompt"].(map[string]any)
			if hasPrompt != (test.wantAppend != "") || (hasPrompt && prompt["append"] != test.wantAppend) {
				t.Fatalf("system prompt = %#v, want append %q", prompt, test.wantAppend)
			}
			if test.wantAppend == "" && meta != nil {
				t.Fatalf("unexpected metadata: %#v", meta)
			}
		})
	}
}

func TestAntigravitySessionMetaLoadsKongToolsEagerly(t *testing.T) {
	kong := []map[string]any{{"name": "user-server"}, {"name": agyKongMCPServerName}}
	userOnly := []map[string]any{{"name": "user-server"}}
	for _, test := range []struct {
		name      string
		version   string
		servers   []map[string]any
		wantEager bool
	}{
		{name: "before 1.5.26", version: "1.5.25", servers: kong},
		{name: "unknown version", servers: kong},
		{name: "kong tools from 1.5.26", version: "1.5.26", servers: kong, wantEager: true},
		{name: "later runtime", version: "1.6.1", servers: kong, wantEager: true},
		{name: "no kong server", version: "1.6.1", servers: userOnly},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := buildAntigravitySessionMeta(agyInitResult{}, test.version, "", test.servers)
			agyMeta, _ := meta["antigravity"].(map[string]any)
			eager, hasEager := agyMeta["eagerMcpServers"].([]string)
			if hasEager != test.wantEager {
				t.Fatalf("eagerMcpServers = %#v, want present %v", agyMeta["eagerMcpServers"], test.wantEager)
			}
			if hasEager && (len(eager) != 1 || eager[0] != agyKongMCPServerName) {
				t.Fatalf("eagerMcpServers = %#v, want only Kong's server", eager)
			}
			if !test.wantEager && meta != nil {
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
