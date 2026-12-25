//go:build !ios && !android

package acp

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"testing"

	"github.com/kilingzhang/acp-sdk-go/protocol"
)

func TestSessionGrantKeyCoversTheSameCallOnly(t *testing.T) {
	command := func(title, raw string) protocol.PermissionToolCall {
		return protocol.PermissionToolCall{Title: title, Kind: "execute", RawInput: json.RawMessage(raw)}
	}
	edit := func(paths ...string) protocol.PermissionToolCall {
		call := protocol.PermissionToolCall{Title: "Edit", Kind: "edit"}
		for _, p := range paths {
			call.Locations = append(call.Locations, protocol.ToolLocation{Path: p})
		}
		return call
	}
	for _, tc := range []struct {
		name string
		a, b protocol.PermissionToolCall
		same bool
	}{
		{"same command", command("Terminal", `{"command":"go test"}`), command("Run tests", `{"command":["go","test"],"cwd":"/p"}`), true},
		{"other command, same title", command("Terminal", `{"command":"ls"}`), command("Terminal", `{"command":"rm -rf ."}`), false},
		{"other folder", command("Terminal", `{"command":"make clean"}`), command("Terminal", `{"command":"make clean","cwd":"/q"}`), false},
		{"command under a name Kong does not know", command("Terminal", `{"script":"ls"}`), command("Terminal", `{"script":"rm"}`), false},
		{"same files", edit("/p/a", "/p/b"), edit("/p/b", "/p/a"), true},
		{"other file", edit("/p/a"), edit("/home/.zshrc"), false},
		{"same tool", protocol.PermissionToolCall{Title: "docs.search", Kind: "other", RawInput: json.RawMessage(`{"q":"a"}`)}, protocol.PermissionToolCall{Title: "docs.search", Kind: "other", RawInput: json.RawMessage(`{"q":"b"}`)}, true},
	} {
		a, b := sessionGrantKey(tc.a, "/p"), sessionGrantKey(tc.b, "/p")
		if a == "" || b == "" || (a == b) != tc.same {
			t.Errorf("%s: keys %q and %q, want the same: %v", tc.name, a, b, tc.same)
		}
	}
	for _, call := range []protocol.PermissionToolCall{{}, edit(), {Title: "Terminal", Kind: "execute"}} {
		if key := sessionGrantKey(call, "/p"); key != "" {
			t.Errorf("%+v can't be recognized again, yet has key %q", call, key)
		}
	}
}

// "Allow for session" lets the call run, and the agent hears "once": Kong keeps
// the answer, since an agent's own "always" may be for good.
func TestAllowForSessionAnswersTheAgentOnce(t *testing.T) {
	var seen agentsvc.ApprovalRequest
	s := &Session{cwd: "/p", runtimeMode: agentproto.RuntimeModeWorkspaceWrite,
		onApproval: func(_ context.Context, req agentsvc.ApprovalRequest) (agentproto.RequestDecision, error) {
			seen = req
			return agentproto.RequestDecision{Action: "acceptForSession", GrantScope: "session"}, nil
		}}
	req := protocol.PermissionRequest{
		ToolCall: protocol.PermissionToolCall{ToolCallID: "tc", Title: "Terminal", Kind: "execute", RawInput: json.RawMessage(`{"command":"go test"}`)},
		Options: []protocol.PermissionOption{
			{OptionID: "always", Kind: "allow_always"}, {OptionID: "once", Kind: "allow_once"}, {OptionID: "no", Kind: "reject_once"},
		},
	}
	chosen := func() any {
		t.Helper()
		resp, err := s.handlePermissionRequest(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.(map[string]any)["outcome"].(map[string]any)["optionId"]
	}
	if got := chosen(); got != "once" {
		t.Fatalf("answered %v, want once", got)
	}
	if seen.SessionGrantKey == "" || seen.SuppressAlwaysAllowRule {
		t.Fatalf("the session choice is not offered: %+v", seen)
	}
	req.ToolCall = protocol.PermissionToolCall{ToolCallID: "tc"}
	if chosen(); seen.SessionGrantKey != "" || !seen.SuppressAlwaysAllowRule {
		t.Fatalf("the session choice is offered for a call Kong can't recognize: %+v", seen)
	}
}
