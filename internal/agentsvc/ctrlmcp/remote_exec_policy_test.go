//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"kong/internal/agentproto"
)

func TestRemoteExecToolDeclaration(t *testing.T) {
	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	list := gw.ListCapabilities(agentproto.CapabilityListRequest{Domain: "remote"})
	if len(list.Capabilities) != 2 || list.Capabilities[1].Name != ToolRemoteControl {
		t.Fatalf("expected remote_exec and remote_control, got %+v", list.Capabilities)
	}
	decl := list.Capabilities[0]
	if decl.Name != ToolRemoteExec || decl.Action != "exec" {
		t.Fatalf("unexpected remote capability name: %+v", decl)
	}
	if decl.Risk != agentproto.CapabilityRiskWrite {
		t.Fatalf("remote_exec is a write-level capability because it runs commands, got %q", decl.Risk)
	}
	if !decl.CLIExposed {
		t.Fatal("remote_exec must be callable from kong remote exec")
	}
	if !exposeRootSessionCapability(&agentproto.Session{RuntimeMode: agentproto.RuntimeModeFullAccess}) {
		t.Fatal("remote_exec must be exposed to root sessions")
	}
	if exposeRootSessionCapability(&agentproto.Session{Lineage: agentproto.SessionLineage{ParentSessionID: "parent"}}) {
		t.Fatal("remote_exec must not be exposed to child sessions")
	}

	var schema struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(decl.InputSchema, &schema); err != nil {
		t.Fatalf("remote_exec schema must be valid JSON: %v", err)
	}
	if !slices.Equal(schema.Required, []string{"command"}) {
		t.Fatalf("only command may be required, got %v", schema.Required)
	}
	for _, property := range []string{"command", "host", "shell", "cwd", "env", "stdin", "timeout_ms", "max_output_bytes"} {
		if _, ok := schema.Properties[property]; !ok {
			t.Errorf("remote_exec schema is missing property %q", property)
		}
	}

	cli := gw.ListCapabilities(agentproto.CapabilityListRequest{CLIOnly: true})
	if !slices.ContainsFunc(cli.Capabilities, func(d agentproto.CapabilityDescriptor) bool { return d.Name == ToolRemoteExec }) {
		t.Fatal("remote_exec must appear in the CLI-exposed capability list")
	}
}

func TestRemoteExecToolFollowsSessionWritePolicy(t *testing.T) {
	root := agentproto.SessionLineage{Kind: agentproto.LineageKindRoot}
	full := &agentproto.Session{ID: "sess-full", RuntimeMode: agentproto.RuntimeModeFullAccess, Lineage: root}
	write := &agentproto.Session{ID: "sess-write", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite, Lineage: root}
	readOnly := &agentproto.Session{ID: "sess-ro", RuntimeMode: agentproto.RuntimeModeReadOnly, Lineage: root}
	child := &agentproto.Session{
		ID:          "sess-child",
		RuntimeMode: agentproto.RuntimeModeFullAccess,
		Lineage:     agentproto.SessionLineage{Kind: agentproto.LineageKindSubagent, ParentSessionID: full.ID},
	}
	sessions := map[string]*agentproto.Session{full.ID: full, write.ID: write, readOnly.ID: readOnly, child.ID: child}
	gw, err := NewGateway(Options{
		DisableHTTP: true,
		SessionLookup: func(id string) (*agentproto.Session, bool) {
			sess, ok := sessions[id]
			return sess, ok
		},
	})
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	defer func() { _ = gw.Close() }()

	allowed := map[string]int{}
	_ = gw.SetToolHandler(ToolRemoteExec, func(_ context.Context, caller CallerIdentity, _ json.RawMessage) (json.RawMessage, error) {
		allowed[caller.SessionID]++
		return json.RawMessage(`{"exit_code":0}`), nil
	})
	for _, sess := range []*agentproto.Session{full, write, readOnly, child} {
		if _, _, err := gw.AttachSession(sess); err != nil {
			t.Fatalf("AttachSession %s: %v", sess.ID, err)
		}
	}
	args := json.RawMessage(`{"command":["echo","hi"]}`)
	for _, sess := range []*agentproto.Session{full, write} {
		if _, err := gw.CallTool(context.Background(), sess.ID, ToolRemoteExec, args); err != nil {
			t.Fatalf("session %s in %s mode must reach remote_exec, got %v", sess.ID, sess.RuntimeMode, err)
		}
	}
	for _, sess := range []*agentproto.Session{readOnly, child} {
		if _, err := gw.CallTool(context.Background(), sess.ID, ToolRemoteExec, args); !errors.Is(err, ErrCapabilityDenied) {
			t.Fatalf("session %s must be denied remote_exec, got %v", sess.ID, err)
		}
	}
	if allowed[full.ID] != 1 || allowed[write.ID] != 1 || len(allowed) != 2 {
		t.Fatalf("only the permitted sessions may reach the handler: %v", allowed)
	}
}
