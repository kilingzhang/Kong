//go:build !ios && !android

package servercli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"os"
	"strings"
	"testing"
)

func TestParseCapabilityCLIArgsAndHelp(t *testing.T) {
	schema := json.RawMessage(`{
		"type":"object",
		"properties":{
			"session_ids":{"type":"array","items":{"type":"string"},"description":"Sessions to delete"},
			"force_worktree_cleanup":{"type":"boolean","description":"Force cleanup"},
			"limit":{"type":"integer","description":"Max items"},
			"reason":{"type":"string","description":"Why"}
		},
		"required":["session_ids"]
	}`)

	parsed, err := parseCapabilityCLIArgs(schema, []string{
		"--session-ids", "s1,s2",
		"--session-ids", "s3",
		"--force-worktree-cleanup",
		"--limit", "10",
		"--reason", "cleanup",
		"--yes",
	})
	if err != nil {
		t.Fatalf("parseCapabilityCLIArgs: %v", err)
	}
	if !parsed.yes {
		t.Fatal("expected --yes parsed")
	}
	if parsed.args["limit"] != int64(10) {
		t.Fatalf("expected limit=10, got %#v", parsed.args["limit"])
	}
	if parsed.args["force_worktree_cleanup"] != true {
		t.Fatalf("expected bool true, got %#v", parsed.args["force_worktree_cleanup"])
	}
	ids, ok := parsed.args["session_ids"].([]string)
	if !ok || len(ids) != 3 || ids[0] != "s1" || ids[2] != "s3" {
		t.Fatalf("unexpected session_ids: %#v", parsed.args["session_ids"])
	}

	var buf bytes.Buffer
	formatActionHelp(&buf, agentproto.CapabilityDescriptor{
		Name:        "session_delete",
		Domain:      "session",
		Action:      "delete",
		Risk:        agentproto.CapabilityRiskConfirm,
		Description: "Delete sessions",
		InputSchema: schema,
	})
	if !strings.Contains(buf.String(), "--session-ids*") || !strings.Contains(buf.String(), "Risk: confirm") {
		t.Fatalf("unexpected help output:\n%s", buf.String())
	}
}

// TestCapabilityActions: a tool that covers a domain is listed by its actions.
func TestCapabilityActions(t *testing.T) {
	caps := capabilityActions([]agentproto.CapabilityDescriptor{
		{Name: "device_list", Domain: "device", Action: "list", Description: "List devices", InputSchema: json.RawMessage(`{"type":"object"}`)},
		{Name: "task", Domain: "task", Risk: agentproto.CapabilityRiskWrite, InputSchema: json.RawMessage(`{"type":"object","required":["action"],"properties":{
			"action":{"type":"string","enum":["find","read"],"description":"find: tasks by query.\nread: one task."},"query":{"type":"string"}}}`)},
	})
	if len(caps) != 3 || caps[1].Action != "find" || caps[1].Description != "tasks by query." || caps[2].Description != "one task." {
		t.Fatalf("the actions are %+v", caps)
	}
	parsed, err := parseCapabilityCLIArgs(caps[1].InputSchema, []string{"--query", "crash"})
	if err != nil || parsed.args["query"] != "crash" {
		t.Errorf("find takes %+v, %v", parsed.args, err)
	}
	if _, err := parseCapabilityCLIArgs(caps[1].InputSchema, []string{"--action", "delete"}); err == nil {
		t.Error("the action can be given a second time")
	}
}

type fakeCapBackend struct {
	caps   []agentproto.CapabilityDescriptor
	called agentproto.CapabilityInvokeRequest
}

func (f *fakeCapBackend) List(_ context.Context, _ agentproto.CapabilityListRequest) ([]agentproto.CapabilityDescriptor, error) {
	return f.caps, nil
}

func (f *fakeCapBackend) Invoke(_ context.Context, req agentproto.CapabilityInvokeRequest) (agentproto.CapabilityInvokeResult, error) {
	f.called = req
	return agentproto.CapabilityInvokeResult{
		Name:   req.Name,
		Domain: "session",
		Action: "list",
		Risk:   agentproto.CapabilityRiskRead,
		Result: json.RawMessage(`{"sessions":[],"total":0}`),
	}, nil
}

func TestStdioCapabilityMCPServer(t *testing.T) {
	backend := &fakeCapBackend{
		caps: []agentproto.CapabilityDescriptor{{
			Name:        "session_list",
			Domain:      "session",
			Action:      "list",
			Description: "List sessions",
			Risk:        agentproto.CapabilityRiskRead,
			CLIExposed:  true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer"}}}`),
		}},
	}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"session_list","arguments":{"limit":5}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := runStdioCapabilityMCPServer(context.Background(), backend, "sess-1", strings.NewReader(input), &out); err != nil {
		t.Fatalf("runStdioCapabilityMCPServer: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], `"session_list"`) {
		t.Fatalf("tools/list missing session_list: %s", lines[1])
	}
	if backend.called.Name != "session_list" || backend.called.SessionID != "sess-1" {
		t.Fatalf("unexpected invoke request: %+v", backend.called)
	}
	var callResp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &callResp); err != nil {
		t.Fatalf("unmarshal tools/call response: %v (%s)", err, lines[2])
	}
	if len(callResp.Result.Content) == 0 || !strings.Contains(callResp.Result.Content[0].Text, `"total":0`) {
		t.Fatalf("tools/call missing result payload: %s", lines[2])
	}
}

func TestInvokeWithDynamicConfirmRetry(t *testing.T) {
	calls := 0
	var errBuf bytes.Buffer
	raw, err := invokeWithDynamicConfirm(
		context.Background(),
		func(_ context.Context, req agentproto.CapabilityInvokeRequest) (json.RawMessage, error) {
			calls++
			if !req.Confirmed {
				return nil, errors.New(`confirmation_required (session_update): capability "session_update" requires explicit confirmation (--yes)`)
			}
			return json.RawMessage(`{"runtime_mode":"full-access"}`), nil
		},
		agentproto.CapabilityInvokeRequest{Name: "session_update", Domain: "session", Action: "update"},
		"Confirm `kong session update`?",
		nil,
		&errBuf,
		func(prompt string, _ *os.File, _ io.Writer) (bool, error) {
			if !strings.Contains(prompt, "session update") {
				t.Fatalf("unexpected confirm prompt: %q", prompt)
			}
			return true, nil
		},
	)
	if err != nil || calls != 2 || !strings.Contains(string(raw), "full-access") {
		t.Fatalf("expected dynamic confirm retry success, calls=%d raw=%s err=%v", calls, string(raw), err)
	}
}
