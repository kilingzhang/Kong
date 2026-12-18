//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestCodexCreationPolicyBlocksForkAndCompact(t *testing.T) {
	enabled := true
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), CreationModeEnabled: func() bool { return enabled }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	proj, sess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, t.TempDir(), "Existing creation", true)
	if err != nil {
		t.Fatal(err)
	}
	enabled = false
	driver := &Driver{svc: svc}
	for _, projectOnly := range []bool{false, true} {
		for _, threadID := range []string{"", "existing-thread"} {
			t.Run(fmt.Sprintf("project=%v/thread=%s", projectOnly, threadID), func(t *testing.T) {
				source := sess
				project := proj
				if projectOnly {
					source.Lineage.Role = ""
				} else {
					project.Meta = nil
				}
				if threadID != "" {
					source.BindProviderThread(agentproto.DriverCodex, "codex:default", "", threadID, 0)
				}
				if _, _, err := driver.ForkSession(context.Background(), source, project, agentproto.ForkSessionOptions{}); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
					t.Fatalf("fork policy error = %v", err)
				}
				if err := driver.CompactSession(context.Background(), source, project); !errors.Is(err, agentsvc.ErrCreationModeDisabled) {
					t.Fatalf("compact policy error = %v", err)
				}
				if _, _, ok := svc.Store().FindSessionAny(sess.ID); !ok {
					t.Fatal("disabled policy deleted the existing session")
				}
			})
		}
	}
}

func TestCodexCreationPolicyBlocksPendingSidechat(t *testing.T) {
	enabled := true
	transport := &mockTransport{}
	m2BaseTransportHandlers(t.TempDir(), transport, nil)
	svc, driver := newCodexDriverService(t, agentsvc.Options{
		StateDir: t.TempDir(), CreationModeEnabled: func() bool { return enabled },
	}, transport, "/fake/codex")
	_, parent, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, t.TempDir(), "Creation", true)
	if err != nil {
		t.Fatal(err)
	}
	child, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	enabled = false
	driver.BeforeTurnPrepare(context.Background(), child, nil)
	if driver.procState.proc != nil {
		t.Fatal("disabled sidechat started a provider process")
	}
	stored, _, ok := svc.FindSession(child.ID)
	if !ok || stored.SideChat == nil || !stored.SideChat.ForkPending || stored.ActiveNativeThreadID() != "" {
		t.Fatalf("disabled preparation changed sidechat: %+v", stored)
	}
}

func TestCodexForkUsesCentralizedDeveloperInstructions(t *testing.T) {
	for _, role := range []string{"session", "project", "regular"} {
		t.Run(role, func(t *testing.T) {
			repoDir := t.TempDir()
			var gotInstructions string
			var gotExcludeTurns bool
			forkCalls := 0
			transport := &mockTransport{}
			m2BaseTransportHandlers(repoDir, transport, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
				if req.Method != "thread/fork" {
					return protocol.Response{}, false, nil
				}
				var params struct {
					DeveloperInstructions string `json:"developerInstructions"`
					ExcludeTurns          *bool  `json:"excludeTurns"`
				}
				if err := json.Unmarshal(req.Params, &params); err != nil {
					return protocol.Response{}, true, err
				}
				gotInstructions = params.DeveloperInstructions
				gotExcludeTurns = params.ExcludeTurns != nil && *params.ExcludeTurns
				forkCalls++
				result, err := json.Marshal(map[string]any{
					"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": repoDir,
					"model": "gpt-5.4", "modelProvider": "openai",
					"sandbox": map[string]any{"type": "workspaceWrite"},
					"thread":  m2ThreadWire("forked-thread", repoDir, nil),
				})
				return protocol.Response{ID: req.ID, Result: result}, true, err
			})
			svc, driver := newCodexDriverService(t, agentsvc.Options{
				StateDir: t.TempDir(), CreationModeEnabled: func() bool { return true },
			}, transport, "/fake/codex")
			proj, sess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "Creation fork", true)
			if err != nil {
				t.Fatal(err)
			}
			if role != "session" {
				sess.Lineage.Role = ""
			}
			if role != "project" {
				proj.Meta = nil
			}
			sess.UserSelection.AppendPrompt = "Keep scheduler instructions."
			sess.BindProviderThread(agentproto.DriverCodex, "codex:default", "", "existing-thread", 0)
			if _, _, err := driver.ForkSession(context.Background(), sess, proj, agentproto.ForkSessionOptions{}); err != nil {
				t.Fatal(err)
			}
			want, _ := svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection)
			if forkCalls != 1 || gotInstructions != want || !strings.Contains(gotInstructions, sess.UserSelection.AppendPrompt) {
				t.Fatalf("fork calls=%d, instructions=%q, want %q", forkCalls, gotInstructions, want)
			}
			if strings.Contains(gotInstructions, "Creation Mode engineering agent") != (role != "regular") {
				t.Fatalf("unexpected creation instruction scope: %q", gotInstructions)
			}
			if !gotExcludeTurns {
				t.Fatal("fork asked for the whole history; it only needs the new thread ID")
			}
		})
	}
}
