//go:build !ios && !android

package agentsvc_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"kong/internal/agentsvc"
)

type complianceCodexPeer struct {
	mu       sync.Mutex
	notifyFn agentsvc.MockJSONRPCNotificationHandler
	reqFn    agentsvc.MockJSONRPCRequestHandler
	turnSeq  int
	steerChs map[string]chan string
	intrChs  map[string]chan struct{}
}

func newComplianceCodexPeer() *complianceCodexPeer {
	return &complianceCodexPeer{
		steerChs: make(map[string]chan string),
		intrChs:  make(map[string]chan struct{}),
	}
}

func (p *complianceCodexPeer) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	switch req.Method {
	case "initialize":
		return okMockResp(req.ID, map[string]any{"userAgent": "codex-compliance/1.0"}), nil
	case "model/list":
		return okMockResp(req.ID, map[string]any{
			"data": []any{
				map[string]any{
					"id":                     "gpt-5.4",
					"model":                  "gpt-5.4",
					"displayName":            "GPT-5.4",
					"isDefault":              true,
					"defaultReasoningEffort": "medium",
					"supportedReasoningEfforts": []any{
						map[string]any{"reasoningEffort": "medium", "description": "Medium"},
					},
				},
			},
		}), nil
	case "skills/list":
		return okMockResp(req.ID, map[string]any{"data": []any{}}), nil
	case "thread/start":
		var params struct {
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(req.Params, &params)
		return okMockResp(req.ID, map[string]any{
			"approvalPolicy":    "on-request",
			"approvalsReviewer": "user",
			"cwd":               params.Cwd,
			"model":             "gpt-5.4",
			"modelProvider":     "openai",
			"sandbox":           map[string]any{"type": "workspaceWrite"},
			"thread": map[string]any{
				"id": "thr-comp-1", "projectId": nil, "sessionId": "wire-thr-comp-1", "cwd": params.Cwd, "modelProvider": "openai", "cliVersion": "1.0.0",
				"createdAt": 1700000000, "updatedAt": 1700000000, "preview": "", "source": "exec",
				"status": map[string]any{"type": "idle"}, "turns": []any{}, "ephemeral": false,
			},
		}), nil
	case "turn/start":
		return p.handleTurnStart(ctx, req)
	case "turn/steer":
		var params struct {
			ExpectedTurnID string `json:"expectedTurnId"`
			Input          []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		_ = json.Unmarshal(req.Params, &params)
		prompt := ""
		if len(params.Input) > 0 {
			prompt = strings.TrimSpace(params.Input[0].Text)
		}
		p.mu.Lock()
		ch := p.steerChs[params.ExpectedTurnID]
		p.mu.Unlock()
		if ch != nil {
			select {
			case ch <- prompt:
			default:
			}
		}
		return okMockResp(req.ID, map[string]any{"turnId": params.ExpectedTurnID}), nil
	case "turn/interrupt":
		var params struct {
			TurnID string `json:"turnId"`
		}
		_ = json.Unmarshal(req.Params, &params)
		p.mu.Lock()
		ch := p.intrChs[params.TurnID]
		delete(p.intrChs, params.TurnID)
		p.mu.Unlock()
		if ch != nil {
			close(ch)
		}
		return okMockResp(req.ID, map[string]any{}), nil
	default:
		return okMockResp(req.ID, map[string]any{}), nil
	}
}

func (p *complianceCodexPeer) handleTurnStart(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	var params struct {
		ThreadID string `json:"threadId"`
		Input    []struct {
			Text string `json:"text"`
		} `json:"input"`
	}
	_ = json.Unmarshal(req.Params, &params)
	prompt := ""
	if len(params.Input) > 0 {
		prompt = strings.TrimSpace(params.Input[0].Text)
	}
	threadID := params.ThreadID
	if threadID == "" {
		threadID = "thr-comp-1"
	}

	p.mu.Lock()
	p.turnSeq++
	turnID := fmt.Sprintf("turn-codex-comp-%d", p.turnSeq)
	steerCh := make(chan string, 1)
	intrCh := make(chan struct{})
	p.steerChs[turnID] = steerCh
	p.intrChs[turnID] = intrCh
	p.mu.Unlock()

	go p.runCodexTurnScenario(threadID, turnID, prompt, steerCh, intrCh)
	return okMockResp(req.ID, map[string]any{
		"turn": map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
	}), nil
}

func (p *complianceCodexPeer) runCodexTurnScenario(threadID, turnID, prompt string, steerCh <-chan string, intrCh <-chan struct{}) {
	ctx := context.Background()
	p.emit(ctx, "turn/started", map[string]any{
		"threadId": threadID,
		"turn":     map[string]any{"id": turnID, "status": "inProgress", "items": []any{}},
	})

	switch prompt {
	case "compliance:interleave":
		p.emitCodexThought(ctx, threadID, turnID, "rs-1", "Checking workspace", "Checking workspace...")
		p.emitCodexCommand(ctx, threadID, turnID, "cmd-1", "ls -la", "README.md\n", 0)
		p.emitCodexThought(ctx, threadID, turnID, "rs-2", "Synthesizing", "Preparing response...")
		p.emitCodexMessage(ctx, threadID, turnID, "msg-1", "Found README.md.")
		p.emit(ctx, "turn/completed", map[string]any{
			"threadId": threadID,
			"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 40, "items": []any{}},
		})

	case "compliance:interrupt":
		p.emit(ctx, "item/started", map[string]any{
			"threadId": threadID, "turnId": turnID, "startedAtMs": 1000,
			"item": map[string]any{"type": "reasoning", "id": "rs-int", "startedAtMs": 1000},
		})
		p.emit(ctx, "item/reasoning/summaryTextDelta", map[string]any{
			"threadId": threadID, "turnId": turnID, "itemId": "rs-int", "summaryIndex": 0, "delta": "Long step...",
		})
		<-intrCh
		p.emit(ctx, "item/completed", map[string]any{
			"threadId": threadID, "turnId": turnID, "completedAtMs": 1050,
			"item": map[string]any{"type": "reasoning", "id": "rs-int", "startedAtMs": 1000, "completedAtMs": 1050, "summary": []string{"Long step..."}},
		})
		p.emit(ctx, "turn/completed", map[string]any{
			"threadId": threadID,
			"turn":     map[string]any{"id": turnID, "status": "interrupted", "durationMs": 50, "items": []any{}},
		})

	case "compliance:steer":
		p.emit(ctx, "item/started", map[string]any{
			"threadId": threadID, "turnId": turnID, "startedAtMs": 1000,
			"item": map[string]any{"type": "reasoning", "id": "rs-st", "startedAtMs": 1000},
		})
		p.emit(ctx, "item/reasoning/summaryTextDelta", map[string]any{
			"threadId": threadID, "turnId": turnID, "itemId": "rs-st", "summaryIndex": 0, "delta": "Starting...",
		})
		select {
		case steered := <-steerCh:
			p.emit(ctx, "item/completed", map[string]any{
				"threadId": threadID, "turnId": turnID, "completedAtMs": 1020,
				"item": map[string]any{"type": "reasoning", "id": "rs-st", "startedAtMs": 1000, "completedAtMs": 1020, "summary": []string{"Starting..."}},
			})
			p.emitCodexMessage(ctx, threadID, turnID, "msg-st", "Steered: "+steered)
			p.emit(ctx, "turn/completed", map[string]any{
				"threadId": threadID,
				"turn":     map[string]any{"id": turnID, "status": "completed", "durationMs": 30, "items": []any{}},
			})
		case <-intrCh:
			p.emit(ctx, "turn/completed", map[string]any{
				"threadId": threadID,
				"turn":     map[string]any{"id": turnID, "status": "interrupted", "items": []any{}},
			})
		}

	case "compliance:error":
		p.emit(ctx, "turn/completed", map[string]any{
			"threadId": threadID,
			"turn": map[string]any{
				"id":     turnID,
				"status": "failed",
				"error":  map[string]any{"message": "synthetic upstream failure"},
				"items":  []any{},
			},
		})

	default:
		p.emitCodexMessage(ctx, threadID, turnID, "msg-default", "ok")
		p.emit(ctx, "turn/completed", map[string]any{
			"threadId": threadID,
			"turn":     map[string]any{"id": turnID, "status": "completed", "items": []any{}},
		})
	}
}

func (p *complianceCodexPeer) emitCodexThought(ctx context.Context, threadID, turnID, itemID, summary, text string) {
	p.emit(ctx, "item/started", map[string]any{
		"threadId": threadID, "turnId": turnID, "startedAtMs": 1000,
		"item": map[string]any{"type": "reasoning", "id": itemID, "startedAtMs": 1000},
	})
	p.emit(ctx, "item/reasoning/summaryTextDelta", map[string]any{
		"threadId": threadID, "turnId": turnID, "itemId": itemID, "summaryIndex": 0, "delta": summary,
	})
	p.emit(ctx, "item/reasoning/textDelta", map[string]any{
		"threadId": threadID, "turnId": turnID, "itemId": itemID, "contentIndex": 0, "delta": text,
	})
	p.emit(ctx, "item/completed", map[string]any{
		"threadId": threadID, "turnId": turnID, "completedAtMs": 1020,
		"item": map[string]any{
			"type": "reasoning", "id": itemID, "startedAtMs": 1000, "completedAtMs": 1020,
			"summary": []string{summary}, "content": []string{text},
		},
	})
}

func (p *complianceCodexPeer) emitCodexCommand(ctx context.Context, threadID, turnID, itemID, cmd, out string, exitCode int32) {
	actions := []any{map[string]any{"type": "unknown", "command": cmd}}
	p.emit(ctx, "item/started", map[string]any{
		"threadId": threadID, "turnId": turnID, "startedAtMs": 1030,
		"item": map[string]any{
			"type": "commandExecution", "id": itemID, "command": cmd, "commandActions": actions, "cwd": "/tmp/repo",
			"status": "inProgress", "startedAtMs": 1030,
		},
	})
	p.emit(ctx, "item/commandExecution/outputDelta", map[string]any{
		"threadId": threadID, "turnId": turnID, "itemId": itemID, "delta": out,
	})
	p.emit(ctx, "item/completed", map[string]any{
		"threadId": threadID, "turnId": turnID, "completedAtMs": 1045,
		"item": map[string]any{
			"type": "commandExecution", "id": itemID, "command": cmd, "commandActions": actions, "cwd": "/tmp/repo",
			"aggregatedOutput": out, "exitCode": exitCode, "status": "completed",
			"startedAtMs": 1030, "completedAtMs": 1045, "durationMs": 15,
		},
	})
}

func (p *complianceCodexPeer) emitCodexMessage(ctx context.Context, threadID, turnID, itemID, text string) {
	p.emit(ctx, "item/started", map[string]any{
		"threadId": threadID, "turnId": turnID, "startedAtMs": 1060,
		"item": map[string]any{"type": "agentMessage", "id": itemID, "text": "", "phase": "final_answer", "startedAtMs": 1060},
	})
	p.emit(ctx, "item/agentMessage/delta", map[string]any{
		"threadId": threadID, "turnId": turnID, "itemId": itemID, "delta": text,
	})
	p.emit(ctx, "item/completed", map[string]any{
		"threadId": threadID, "turnId": turnID, "completedAtMs": 1080,
		"item": map[string]any{
			"type": "agentMessage", "id": itemID, "text": text, "phase": "final_answer",
			"startedAtMs": 1060, "completedAtMs": 1080,
		},
	})
}

func (p *complianceCodexPeer) Notify(context.Context, agentsvc.MockJSONRPCNotification) error {
	return nil
}

func (p *complianceCodexPeer) OnRequest(fn agentsvc.MockJSONRPCRequestHandler) {
	p.mu.Lock()
	p.reqFn = fn
	p.mu.Unlock()
}

func (p *complianceCodexPeer) OnNotify(fn agentsvc.MockJSONRPCNotificationHandler) {
	p.mu.Lock()
	p.notifyFn = fn
	p.mu.Unlock()
}

func (p *complianceCodexPeer) Close() error { return nil }

func (p *complianceCodexPeer) emit(ctx context.Context, method string, params any) {
	p.mu.Lock()
	fn := p.notifyFn
	p.mu.Unlock()
	if fn == nil {
		return
	}
	raw, _ := json.Marshal(params)
	fn(ctx, agentsvc.MockJSONRPCNotification{JSONRPC: "2.0", Method: method, Params: raw})
}

func okMockResp(id agentsvc.MockJSONRPCID, payload any) agentsvc.MockJSONRPCResponse {
	b, _ := json.Marshal(payload)
	return agentsvc.MockJSONRPCResponse{JSONRPC: "2.0", ID: id, Result: b}
}

func complianceClaudePipeFactory() agentsvc.StdioPipeFactory {
	return func(_ context.Context, _ string, _ []string, _ string, _ []string) (agentsvc.StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			serveComplianceClaudeNDJSON(serverIn, serverOut)
		}()
		return agentsvc.StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait: func() error {
				wg.Wait()
				return nil
			},
			Kill: func() error {
				_ = clientOut.Close()
				_ = serverOut.Close()
				return nil
			},
		}, nil
	}
}

func serveComplianceClaudeNDJSON(in io.ReadCloser, out io.WriteCloser) {
	defer func() {
		_ = in.Close()
		_ = out.Close()
	}()
	var writeMu sync.Mutex
	send := func(v any) {
		raw, _ := json.Marshal(v)
		raw = append(raw, '\n')
		writeMu.Lock()
		_, _ = out.Write(raw)
		writeMu.Unlock()
	}

	var (
		mu              sync.Mutex
		firstPromptUUID string
		curModel        = "claude-sonnet-4-6"
		curEffort       = "medium"
		steerCh         chan struct {
			uuid   string
			prompt string
		}
		intrCh chan struct{}
	)

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var raw map[string]any
		if json.Unmarshal(sc.Bytes(), &raw) != nil {
			continue
		}
		switch raw["type"] {
		case "control_request":
			reqID, _ := raw["request_id"].(string)
			reqObj, _ := raw["request"].(map[string]any)
			sub, _ := reqObj["subtype"].(string)
			switch sub {
			case "initialize":
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response": map[string]any{
							"session_id": "claude-comp-1",
							"models": []map[string]any{
								{"value": "claude-sonnet-4-6", "displayName": "Claude Sonnet 4.6"},
							},
						},
					},
				})
				send(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-comp-1"})
			case "set_model":
				if m, _ := reqObj["model"].(string); m != "" {
					mu.Lock()
					curModel = m
					mu.Unlock()
				}
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}}})
			case "apply_flag_settings":
				if st, ok := reqObj["settings"].(map[string]any); ok {
					if eff, _ := st["effortLevel"].(string); eff != "" {
						mu.Lock()
						curEffort = eff
						mu.Unlock()
					}
				}
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}}})
			case "get_settings":
				mu.Lock()
				m, eff := curModel, curEffort
				mu.Unlock()
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype":    "success",
						"request_id": reqID,
						"response": map[string]any{
							"effective": map[string]any{"model": m, "effortLevel": eff, "showThinkingSummaries": true},
						},
					},
				})
			case "interrupt":
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}}})
				mu.Lock()
				ch := intrCh
				intrCh = nil
				mu.Unlock()
				if ch != nil {
					close(ch)
				}
			default:
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID, "response": map[string]any{}}})
			}

		case "user":
			uuid, _ := raw["uuid"].(string)
			priority, _ := raw["priority"].(string)
			promptText := extractClaudeUserPromptText(raw)
			if priority == "next" {
				mu.Lock()
				ch := steerCh
				mu.Unlock()
				if ch != nil {
					select {
					case ch <- struct {
						uuid   string
						prompt string
					}{uuid: uuid, prompt: promptText}:
					default:
					}
				}
				continue
			}

			mu.Lock()
			firstPromptUUID = uuid
			sCh := make(chan struct {
				uuid   string
				prompt string
			}, 1)
			iCh := make(chan struct{})
			steerCh = sCh
			intrCh = iCh
			mu.Unlock()

			go runClaudeComplianceScenario(send, "claude-comp-1", firstPromptUUID, promptText, sCh, iCh)
		}
	}
}

func runClaudeComplianceScenario(
	send func(any),
	sessionID, promptUUID, prompt string,
	steerCh <-chan struct {
		uuid   string
		prompt string
	},
	intrCh <-chan struct{},
) {
	send(map[string]any{
		"type":         "command_lifecycle",
		"command_uuid": promptUUID,
		"state":        "started",
		"session_id":   sessionID,
	})

	switch strings.TrimSpace(prompt) {
	case "compliance:interleave":
		send(map[string]any{
			"type":              "stream_event",
			"session_id":        sessionID,
			"user_message_uuid": promptUUID,
			"event":             map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-cl-1", "model": "claude-sonnet-4-6"}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}}})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Checking workspace..."}}})
		send(map[string]any{
			"type": "assistant", "session_id": sessionID, "uuid": "u-cl-1",
			"message": map[string]any{"id": "msg-cl-1", "model": "claude-sonnet-4-6", "role": "assistant", "content": []map[string]any{{"type": "thinking", "thinking": "Checking workspace..."}}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_stop", "index": 0}})

		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "tool_use", "id": "toolu-bash-1", "name": "Bash"}}})
		send(map[string]any{
			"type": "assistant", "session_id": sessionID, "uuid": "u-cl-2",
			"message": map[string]any{"id": "msg-cl-1", "model": "claude-sonnet-4-6", "role": "assistant", "content": []map[string]any{{"type": "tool_use", "id": "toolu-bash-1", "name": "Bash", "input": map[string]any{"command": "ls -la"}}}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_stop", "index": 1}})
		send(map[string]any{
			"type": "user", "session_id": sessionID, "uuid": "u-cl-3",
			"message":         map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "toolu-bash-1", "content": "README.md\n", "is_error": false}}},
			"tool_use_result": map[string]any{"stdout": "README.md\n", "stderr": "", "interrupted": false},
		})

		send(map[string]any{
			"type": "stream_event", "session_id": sessionID,
			"event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-cl-2", "model": "claude-sonnet-4-6"}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}}})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Preparing response..."}}})
		send(map[string]any{
			"type": "assistant", "session_id": sessionID, "uuid": "u-cl-4",
			"message": map[string]any{"id": "msg-cl-2", "model": "claude-sonnet-4-6", "role": "assistant", "content": []map[string]any{{"type": "thinking", "thinking": "Preparing response..."}}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_stop", "index": 0}})

		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "text"}}})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": "Found README.md."}}})
		send(map[string]any{
			"type": "assistant", "session_id": sessionID, "uuid": "u-cl-5",
			"message": map[string]any{"id": "msg-cl-2", "model": "claude-sonnet-4-6", "role": "assistant", "content": []map[string]any{{"type": "text", "text": "Found README.md."}}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_stop", "index": 1}})
		send(map[string]any{
			"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID,
			"result": "Found README.md.", "user_message_uuid": promptUUID,
		})

	case "compliance:interrupt":
		send(map[string]any{
			"type": "stream_event", "session_id": sessionID, "user_message_uuid": promptUUID,
			"event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-cl-int", "model": "claude-sonnet-4-6"}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}}})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Long step..."}}})
		<-intrCh
		send(map[string]any{
			"type": "result", "subtype": "interrupted", "session_id": sessionID, "user_message_uuid": promptUUID,
		})

	case "compliance:steer":
		send(map[string]any{
			"type": "stream_event", "session_id": sessionID, "user_message_uuid": promptUUID,
			"event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-cl-st1", "model": "claude-sonnet-4-6"}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}}})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Starting..."}}})
		send(map[string]any{
			"type": "assistant", "session_id": sessionID, "uuid": "u-cl-st-1",
			"message": map[string]any{"id": "msg-cl-st1", "model": "claude-sonnet-4-6", "role": "assistant", "content": []map[string]any{{"type": "thinking", "thinking": "Starting..."}}},
		})
		send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_stop", "index": 0}})

		select {
		case st := <-steerCh:
			send(map[string]any{
				"type": "result", "subtype": "error_during_execution", "is_error": true,
				"terminal_reason": "aborted_streaming", "session_id": sessionID, "user_message_uuid": promptUUID,
			})
			reply := "Steered: " + strings.TrimSpace(st.prompt)
			send(map[string]any{"type": "command_lifecycle", "command_uuid": st.uuid, "state": "started", "session_id": sessionID})
			send(map[string]any{
				"type": "stream_event", "session_id": sessionID, "user_message_uuid": st.uuid,
				"event": map[string]any{"type": "message_start", "message": map[string]any{"id": "msg-cl-st2", "model": "claude-sonnet-4-6"}},
			})
			send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text"}}})
			send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": reply}}})
			send(map[string]any{
				"type": "assistant", "session_id": sessionID, "uuid": "u-cl-st-2",
				"message": map[string]any{"id": "msg-cl-st2", "model": "claude-sonnet-4-6", "role": "assistant", "content": []map[string]any{{"type": "text", "text": reply}}},
			})
			send(map[string]any{"type": "stream_event", "session_id": sessionID, "event": map[string]any{"type": "content_block_stop", "index": 0}})
			send(map[string]any{
				"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID,
				"result": reply, "user_message_uuid": st.uuid,
			})
		case <-intrCh:
			send(map[string]any{"type": "result", "subtype": "interrupted", "session_id": sessionID, "user_message_uuid": promptUUID})
		}

	case "compliance:error":
		send(map[string]any{
			"type": "result", "subtype": "error_during_execution", "is_error": true,
			"session_id": sessionID, "errors": []string{"synthetic upstream failure"},
			"user_message_uuid": promptUUID,
		})

	default:
		send(map[string]any{
			"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID,
			"result": "ok", "user_message_uuid": promptUUID,
		})
	}
}

func extractClaudeUserPromptText(raw map[string]any) string {
	msg, _ := raw["message"].(map[string]any)
	switch c := msg["content"].(type) {
	case string:
		return strings.TrimSpace(c)
	case []any:
		var parts []string
		for _, item := range c {
			blk, _ := item.(map[string]any)
			if blk["type"] == "text" {
				if txt, _ := blk["text"].(string); strings.TrimSpace(txt) != "" {
					parts = append(parts, txt)
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}

func complianceACPPipeFactory() agentsvc.StdioPipeFactory {
	return func(_ context.Context, _ string, _ []string, _ string, _ []string) (agentsvc.StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		go serveComplianceACP(serverIn, serverOut)
		return agentsvc.StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill: func() error {
				_ = clientOut.Close()
				_ = serverOut.Close()
				return nil
			},
		}, nil
	}
}

func serveComplianceACP(in io.ReadCloser, out io.WriteCloser) {
	defer func() {
		_ = in.Close()
		_ = out.Close()
	}()
	var (
		writeMu  sync.Mutex
		cancelMu sync.Mutex
		cancelCh chan struct{}
	)
	send := func(v any) {
		raw, _ := json.Marshal(v)
		raw = append(raw, '\n')
		writeMu.Lock()
		_, _ = out.Write(raw)
		writeMu.Unlock()
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method,omitempty"`
			Params map[string]any  `json:"params,omitempty"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Method == "" {
			continue
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{
				"jsonrpc": "2.0", "id": msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "compliance-acp", "version": "1.0.0"},
					"agentCapabilities": map[string]any{
						"loadSession":         true,
						"sessionCapabilities": map[string]any{"resume": map[string]any{}, "fork": map[string]any{}},
					},
				},
			})
		case "session/new", "session/resume", "session/load":
			send(map[string]any{
				"jsonrpc": "2.0", "id": msg.ID,
				"result": map[string]any{"sessionId": "acp-comp-1"},
			})
		case "session/cancel":
			cancelMu.Lock()
			ch := cancelCh
			cancelCh = nil
			cancelMu.Unlock()
			if ch != nil {
				close(ch)
			}
		case "session/prompt":
			sid, _ := msg.Params["sessionId"].(string)
			promptText := extractACPPromptText(msg.Params)
			cCh := make(chan struct{})
			cancelMu.Lock()
			cancelCh = cCh
			cancelMu.Unlock()
			go runACPCompliancePrompt(send, msg.ID, sid, promptText, cCh)
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		}
	}
}

func runACPCompliancePrompt(send func(any), id json.RawMessage, sid, prompt string, cancelCh <-chan struct{}) {
	emitUpdate := func(upd map[string]any) {
		send(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params":  map[string]any{"sessionId": sid, "update": upd},
		})
	}
	switch strings.TrimSpace(prompt) {
	case "compliance:interleave":
		emitUpdate(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Checking workspace..."}})
		emitUpdate(map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "acp-cmd-1", "kind": "execute", "title": "Bash",
			"status": "in_progress", "rawInput": map[string]any{"command": "ls -la"},
		})
		emitUpdate(map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "acp-cmd-1", "kind": "execute",
			"status": "completed", "rawOutput": map[string]any{"stdout": "README.md\n", "exitCode": 0},
		})
		emitUpdate(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Preparing response..."}})
		emitUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Found README.md."}})
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})

	case "compliance:interrupt":
		emitUpdate(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Long step..."}})
		<-cancelCh
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "cancelled"}})

	case "compliance:steer":
		emitUpdate(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Starting..."}})
		<-cancelCh
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "cancelled"}})

	case "compliance:error":
		send(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32000, "message": "synthetic upstream failure"},
		})

	default:
		reply := "ok"
		if strings.HasPrefix(strings.TrimSpace(prompt), "focus ") {
			reply = "Steered: " + strings.TrimSpace(prompt)
		}
		emitUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply}})
		send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
	}
}

func extractACPPromptText(params map[string]any) string {
	blocks, _ := params["prompt"].([]any)
	var parts []string
	for _, b := range blocks {
		m, _ := b.(map[string]any)
		if m["type"] == "text" {
			if txt, _ := m["text"].(string); strings.TrimSpace(txt) != "" {
				parts = append(parts, txt)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func compliancePiPipeFactory() agentsvc.StdioPipeFactory {
	return func(_ context.Context, _ string, _ []string, _ string, _ []string) (agentsvc.StdioPipes, error) {
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		go serveCompliancePi(serverIn, serverOut)
		return agentsvc.StdioPipes{
			Stdin:  clientOut,
			Stdout: clientIn,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill: func() error {
				_ = clientOut.Close()
				_ = serverOut.Close()
				return nil
			},
		}, nil
	}
}

func serveCompliancePi(in io.ReadCloser, out io.WriteCloser) {
	defer func() {
		_ = in.Close()
		_ = out.Close()
	}()
	var (
		writeMu sync.Mutex
		ctrlMu  sync.Mutex
		abortCh chan struct{}
		steerCh chan string
	)
	send := func(v any) {
		raw, _ := json.Marshal(v)
		raw = append(raw, '\n')
		writeMu.Lock()
		_, _ = out.Write(raw)
		writeMu.Unlock()
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for sc.Scan() {
		var cmd map[string]any
		if json.Unmarshal(sc.Bytes(), &cmd) != nil {
			continue
		}
		id, _ := cmd["id"].(string)
		typ, _ := cmd["type"].(string)
		switch typ {
		case "get_available_models":
			send(map[string]any{
				"id": id, "type": "response", "command": typ, "success": true,
				"data": map[string]any{"models": []map[string]any{
					{"id": "pi-default", "provider": "anthropic", "name": "Pi Default", "contextWindow": 200000},
				}},
			})
		case "get_commands":
			send(map[string]any{
				"id": id, "type": "response", "command": typ, "success": true,
				"data": map[string]any{"commands": []map[string]any{}},
			})
		case "get_state":
			send(map[string]any{
				"id": id, "type": "response", "command": typ, "success": true,
				"data": map[string]any{"sessionFile": "/tmp/pi-compliance.jsonl", "isStreaming": false},
			})
		case "abort":
			ctrlMu.Lock()
			ch := abortCh
			abortCh = nil
			ctrlMu.Unlock()
			send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
			if ch != nil {
				close(ch)
			}
		case "prompt":
			behavior, _ := cmd["streamingBehavior"].(string)
			msg, _ := cmd["message"].(string)
			send(map[string]any{"id": id, "type": "response", "command": typ, "success": true})
			if behavior == "steer" {
				ctrlMu.Lock()
				sCh := steerCh
				ctrlMu.Unlock()
				if sCh != nil {
					sCh <- strings.TrimSpace(msg)
				}
				continue
			}
			aCh := make(chan struct{})
			sCh := make(chan string, 1)
			ctrlMu.Lock()
			abortCh = aCh
			steerCh = sCh
			ctrlMu.Unlock()
			go runPiCompliancePrompt(send, strings.TrimSpace(msg), aCh, sCh)
		}
	}
}

func runPiCompliancePrompt(send func(any), prompt string, abortCh <-chan struct{}, steerCh <-chan string) {
	sendMsgUpdate := func(kind, delta string) {
		send(map[string]any{
			"type": "message_update",
			"assistantMessageEvent": map[string]any{
				"type":  kind,
				"delta": delta,
			},
		})
	}
	sendDone := func(stopReason, errMsg string, aborted bool) {
		msg := map[string]any{"role": "assistant", "stopReason": stopReason}
		if errMsg != "" {
			msg["errorMessage"] = errMsg
		}
		send(map[string]any{"type": "message_end", "message": msg})
		endEv := map[string]any{"type": "agent_end", "willRetry": false}
		if errMsg != "" {
			endEv["error"] = errMsg
		}
		send(endEv)
		send(map[string]any{"type": "agent_settled", "aborted": aborted})
	}

	switch prompt {
	case "compliance:interleave":
		send(map[string]any{"type": "agent_start"})
		sendMsgUpdate("thinking_delta", "Checking workspace...")
		send(map[string]any{
			"type": "tool_execution_start", "toolCallId": "pi-cmd-1",
			"toolName": "bash", "args": map[string]any{"command": "ls -la"},
		})
		send(map[string]any{
			"type": "tool_execution_update", "toolCallId": "pi-cmd-1",
			"partialResult": map[string]any{"output": "README.md\n"},
		})
		send(map[string]any{
			"type": "tool_execution_end", "toolCallId": "pi-cmd-1",
			"toolName": "bash", "isError": false,
			"result": map[string]any{"output": "README.md\n"},
		})
		sendMsgUpdate("thinking_delta", "Preparing response...")
		sendMsgUpdate("text_delta", "Found README.md.")
		sendDone("stop", "", false)

	case "compliance:interrupt":
		send(map[string]any{"type": "agent_start"})
		sendMsgUpdate("thinking_delta", "Long step...")
		<-abortCh
		sendDone("aborted", "", true)

	case "compliance:steer":
		send(map[string]any{"type": "agent_start"})
		sendMsgUpdate("thinking_delta", "Starting...")
		steered := <-steerCh
		sendMsgUpdate("text_delta", "Steered: "+steered)
		sendDone("stop", "", false)

	case "compliance:error":
		send(map[string]any{"type": "agent_start"})
		sendDone("error", "synthetic upstream failure", false)
	}
}
