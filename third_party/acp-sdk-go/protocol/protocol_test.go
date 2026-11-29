package protocol

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDecodeSessionUpdateAllKinds(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantKind string
		check    func(t *testing.T, ev SessionUpdateEvent)
	}{
		{
			name:     "agent_thought_chunk",
			raw:      `{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"Thinking"}}`,
			wantKind: "agent_thought_chunk",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				u := ev.(ThoughtChunkUpdate)
				if u.Text != "Thinking" {
					t.Fatalf("Text = %q", u.Text)
				}
			},
		},
		{
			name:     "agent_message_chunk",
			raw:      `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Reply"}}`,
			wantKind: "agent_message_chunk",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				if ev.(MessageChunkUpdate).Text != "Reply" {
					t.Fatalf("unexpected text: %+v", ev)
				}
			},
		},
		{
			name:     "user_message_chunk_array",
			raw:      `{"sessionUpdate":"user_message_chunk","content":[{"type":"text","text":"Hi"}]}`,
			wantKind: "user_message_chunk",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				if ev.(UserMessageChunkUpdate).Text != "Hi" {
					t.Fatalf("unexpected user chunk: %+v", ev)
				}
			},
		},
		{
			name:     "tool_call",
			raw:      `{"sessionUpdate":"tool_call","toolCallId":"tc-1","title":"Run test","kind":"execute","status":"in_progress","rawInput":{"command":"go test ./..."}}`,
			wantKind: "tool_call",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				u := ev.(ToolCallUpdate)
				if !u.IsInitial || u.ToolCallID != "tc-1" {
					t.Fatalf("unexpected tool_call: %+v", u)
				}
				cmd, _ := ParseToolRawInput(u.RawInput)
				if cmd != "go test ./..." {
					t.Fatalf("cmd = %q", cmd)
				}
			},
		},
		{
			name:     "tool_call_update",
			raw:      `{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","rawOutput":{"exitCode":0,"stdout":"ok"}}`,
			wantKind: "tool_call_update",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				u := ev.(ToolCallUpdate)
				if u.IsInitial {
					t.Fatal("expected IsInitial=false")
				}
				out, _, ec := ParseToolRawOutput(u.RawOutput)
				if out != "ok" || ec == nil || *ec != 0 {
					t.Fatalf("out=%q ec=%v", out, ec)
				}
			},
		},
		{
			name:     "usage_update",
			raw:      `{"sessionUpdate":"usage_update","used":1200,"size":100000,"inputTokens":900,"outputTokens":300}`,
			wantKind: "usage_update",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				u := ev.(UsageUpdate)
				if u.Used != 1200 || u.Size != 100000 {
					t.Fatalf("usage = %+v", u)
				}
			},
		},
		{
			name:     "config_option_update",
			raw:      `{"sessionUpdate":"config_option_update","configOptions":[{"id":"thought_level","category":"thought_level","type":"select","currentValue":"high","options":[{"options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}]}]}`,
			wantKind: "config_option_update",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				u := ev.(ConfigOptionUpdate)
				if len(u.ConfigOptions) != 1 || len(u.ConfigOptions[0].Choices()) != 2 {
					t.Fatalf("config = %+v", u)
				}
			},
		},
		{
			name:     "current_mode_update",
			raw:      `{"sessionUpdate":"current_mode_update","modeId":"yolo"}`,
			wantKind: "current_mode_update",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				if ev.(CurrentModeUpdate).ModeID != "yolo" {
					t.Fatalf("mode = %+v", ev)
				}
			},
		},
		{
			name:     "available_commands_update",
			raw:      `{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"review"},{"name":"/compact"},{"name":"review"}]}`,
			wantKind: "available_commands_update",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				if !slices.Equal(ev.(AvailableCommandsUpdate).Commands, []string{"/review", "/compact"}) {
					t.Fatalf("cmds = %+v", ev)
				}
			},
		},
		{
			name:     "plan",
			raw:      `{"sessionUpdate":"plan","entries":[{"content":"Inspect","status":"completed"},{"content":"Edit","status":"in_progress"},{"content":"Skip","status":"cancelled"}]}`,
			wantKind: "plan",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				got := ev.(PlanUpdate).FormatChecklist()
				want := "- [x] Inspect\n- [-] Edit"
				if got != want {
					t.Fatalf("checklist = %q, want %q", got, want)
				}
			},
		},
		{
			name:     "unknown",
			raw:      `{"sessionUpdate":"vendor_experimental","x":1}`,
			wantKind: "vendor_experimental",
			check: func(t *testing.T, ev SessionUpdateEvent) {
				if _, ok := ev.(UnknownSessionUpdate); !ok {
					t.Fatalf("expected UnknownSessionUpdate, got %T", ev)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev, err := DecodeSessionNotification(SessionNotification{
				SessionID: "sess-1",
				Update:    json.RawMessage(tc.raw),
			})
			if err != nil {
				t.Fatalf("DecodeSessionNotification: %v", err)
			}
			if ev.SessionID() != "sess-1" || ev.UpdateKind() != tc.wantKind {
				t.Fatalf("meta = (%q, %q)", ev.SessionID(), ev.UpdateKind())
			}
			tc.check(t, ev)
		})
	}
}

func TestBackendsUsageBlocksAndInteractions(t *testing.T) {
	if b, ok := NormalizeBackend("acp:cursor-agent:work"); !ok || b != BackendCursor {
		t.Fatalf("NormalizeBackend = (%q, %v)", b, ok)
	}
	if args := RuntimeArgsForBackend("acp:grok", RuntimeModeFullAccess); !slices.Equal(args, []string{"agent", "--no-leader", "--always-approve", "stdio"}) {
		t.Fatalf("RuntimeArgsForBackend = %v", args)
	}

	in, cached, out, reason, total := NormalizePromptUsage(&PromptUsage{
		InputTokens:      52354,
		CachedReadTokens: 956247,
		OutputTokens:     5119,
		ThoughtTokens:    2276,
		TotalTokens:      1013720,
	})
	if in != 1008601 || cached != 956247 || out != 5119 || reason != 2276 || total != 1013720 {
		t.Fatalf("usage = (%d, %d, %d, %d, %d)", in, cached, out, reason, total)
	}

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	_ = os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\ndata"), 0o644)
	pdfPath := filepath.Join(dir, "doc.pdf")
	_ = os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o644)

	blocks := BuildPromptBlocks(PromptBuildInput{
		Prompt:                "Check files",
		DeveloperInstructions: "Be concise.",
		Media:                 []MediaAttachment{{Kind: "local_image", Path: imgPath}},
		Attachments:           []string{imgPath, pdfPath},
		Capabilities:          PromptCapabilities{Image: true},
	})
	if len(blocks) != 3 || !strings.Contains(blocks[0]["text"].(string), "<kong_instructions>") {
		t.Fatalf("blocks[0] = %+v", blocks)
	}
	if blocks[1]["type"] != "image" || blocks[1]["data"] != base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\ndata")) {
		t.Fatalf("blocks[1] = %+v", blocks[1])
	}
	if blocks[2]["type"] != "resource_link" {
		t.Fatalf("blocks[2] = %+v", blocks[2])
	}

	outcome := BuildPermissionOutcome(PermissionDecision{Action: "allow"}, []PermissionOption{
		{OptionID: "opt-1", Kind: "allow_once"},
	})
	if oc := outcome["outcome"].(map[string]any); oc["optionId"] != "opt-1" {
		t.Fatalf("outcome = %+v", outcome)
	}
	qs := BuildElicitationQuestions("q1", "Choose env", json.RawMessage(`{"properties":{"env":{"title":"Env","enum":["staging","prod"]}}}`))
	if len(qs) != 1 || qs[0].ID != "env" || len(qs[0].Options) != 2 {
		t.Fatalf("questions = %+v", qs)
	}
	resp := BuildElicitationResponse("accept", map[string][]string{"env": {"prod"}})
	if resp["action"] != "accept" || resp["content"].(map[string]any)["env"] != "prod" {
		t.Fatalf("elicitation resp = %+v", resp)
	}
}
