//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func TestCodexHistoryResumeCreationPolicy(t *testing.T) {
	for _, surface := range []string{"hydrate", "paging", "subagent"} {
		for _, role := range []string{"session", "project", "regular"} {
			for _, enabled := range []bool{false, true} {
				for _, readable := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/enabled=%v/readable=%v", surface, role, enabled, readable), func(t *testing.T) {
						repoDir := t.TempDir()
						liveEnabled := true
						readCalls, resumeCalls := 0, 0
						var instructions string
						transport := &mockTransport{}
						m2BaseTransportHandlers(repoDir, transport, func(_ context.Context, req protocol.Request) (protocol.Response, bool, error) {
							if req.Method != "thread/read" && req.Method != "thread/resume" {
								return protocol.Response{}, false, nil
							}
							var params struct {
								ThreadID              string `json:"threadId"`
								DeveloperInstructions string `json:"developerInstructions"`
							}
							if err := json.Unmarshal(req.Params, &params); err != nil {
								return protocol.Response{}, true, err
							}
							if req.Method == "thread/read" {
								readCalls++
								if !readable {
									return protocol.Response{}, true, errors.New("thread is not loaded")
								}
							} else {
								resumeCalls++
								instructions = params.DeveloperInstructions
							}
							thread := m2ThreadWire(params.ThreadID, repoDir, nil)
							thread["path"] = "/fixture/rollout.jsonl"
							payload := map[string]any{"thread": thread}
							if req.Method == "thread/resume" {
								payload["approvalPolicy"] = "on-request"
								payload["approvalsReviewer"] = "user"
								payload["cwd"] = repoDir
								payload["model"] = "gpt-5.4"
								payload["modelProvider"] = "openai"
								payload["sandbox"] = map[string]any{"type": "workspaceWrite"}
							}
							result, err := json.Marshal(payload)
							return protocol.Response{ID: req.ID, Result: result}, true, err
						})
						svc, driver := newCodexDriverService(t, agentsvc.Options{
							StateDir: t.TempDir(), CreationModeEnabled: func() bool { return liveEnabled },
						}, transport, "/fake/codex")
						var proj agentproto.Project
						var sess agentproto.Session
						var err error
						if role == "project" {
							proj, sess, _, err = svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "History", true)
						} else {
							proj, _, err = svc.AddProject("History", repoDir)
							if err == nil {
								lineageRole := ""
								if role == "session" {
									lineageRole = agentproto.SessionRoleCreation
								}
								sess, _, err = svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Role: lineageRole})
							}
						}
						if err != nil {
							t.Fatal(err)
						}
						sess, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
							if role == "project" {
								st.Lineage.Role = ""
							}
							st.UserSelection.AppendPrompt = "Retain scheduler instructions."
							st.BindProviderThread(agentproto.DriverCodex, "codex:default", "parent-thread", 0)
						})
						if err != nil {
							t.Fatal(err)
						}
						svc.RegisterChildThread("parent-thread", "child-thread")
						proc, _, _, err := driver.ensureProcess(context.Background())
						if err != nil {
							t.Fatal(err)
						}
						liveEnabled = enabled
						blocked := !readable && !enabled && role != "regular"
						var path string
						switch surface {
						case "hydrate":
							var fetched codexHydrateFetchResult
							fetched, err = driver.fetchThreadTurnsForHydrate(context.Background(), sess, proj, "parent-thread", nil, false, turnPageLimit{})
							path = fetched.rolloutPath
						case "paging":
							path, err = driver.ensureHistoryThread(context.Background(), proc, sess, proj, "parent-thread")
						case "subagent":
							header, ok := driver.ReadSubagentThreadHeader(context.Background(), "child-thread")
							if ok == blocked {
								t.Fatalf("subagent header available=%v, blocked=%v", ok, blocked)
							}
							path = header.Path
						}
						if surface != "subagent" && (errors.Is(err, agentsvc.ErrCreationModeDisabled) != blocked || (!blocked && err != nil)) {
							t.Fatalf("history error=%v, blocked=%v", err, blocked)
						}
						wantResumes := 0
						if !readable && !blocked {
							wantResumes = 1
							wantInstructions, _ := svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection)
							if instructions != wantInstructions {
								t.Fatalf("resume instructions=%q, want %q", instructions, wantInstructions)
							}
						}
						if readCalls == 0 || resumeCalls != wantResumes {
							t.Fatalf("reads=%d resumes=%d, want resumes=%d", readCalls, resumeCalls, wantResumes)
						}
						if !blocked && path != "/fixture/rollout.jsonl" {
							t.Fatalf("read-only rollout path=%q", path)
						}
					})
				}
			}
		}
	}
}
