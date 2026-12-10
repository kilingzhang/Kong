//go:build !ios && !android

package ctrlmcp

import (
	"context"
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func TestWorkspaceToolsVisibilityAndForwarding(t *testing.T) {
	t.Parallel()

	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()

	plainSess := &agentproto.Session{
		ID:          "sess-plain",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	}
	for _, td := range gw.VisibleTools(plainSess) {
		if td.Name == ToolWorkspaceExec || td.Name == ToolWorkspaceSearch || td.Name == ToolWorkspaceGit {
			t.Fatalf("unexpected workspace tool %q on plain session", td.Name)
		}
	}

	attachedSess := &agentproto.Session{
		ID:          "sess-attached",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		AttachedWorkspace: &agentproto.AttachedWorkspaceState{
			Mode:      kongproto.WorkspaceAttachModeAttach,
			Ephemeral: true,
			Attachment: &kongproto.WorkspaceAttachment{
				AttachmentID:    "att-1",
				HostDeviceKey:   "host-a",
				CapabilityToken: "tok",
			},
		},
	}
	if _, _, err := gw.AttachSession(attachedSess); err != nil {
		t.Fatal(err)
	}

	seen := map[string]bool{}
	for _, td := range gw.VisibleTools(attachedSess) {
		seen[td.Name] = true
	}
	for _, want := range []string{ToolWorkspaceExec, ToolWorkspaceSearch, ToolWorkspaceGit} {
		if !seen[want] {
			t.Fatalf("missing attached workspace tool %q in VisibleTools", want)
		}
	}

	// Forwarding service_* / device_* intercepts on attached sessions.
	var forwardedName string
	gw.SetAttachedCapabilityForwarder(func(_ context.Context, caller CallerIdentity, name string, args json.RawMessage) (json.RawMessage, error) {
		forwardedName = name
		return json.Marshal(map[string]any{"forwarded": true, "session_id": caller.SessionID})
	})
	if err := gw.SetToolHandler(ToolServiceList, func(context.Context, CallerIdentity, json.RawMessage) (json.RawMessage, error) {
		return []byte(`{"forwarded":false}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	res, err := gw.CallTool(context.Background(), attachedSess.ID, ToolServiceList, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallTool(service_list): %v", err)
	}
	if forwardedName != ToolServiceList || !json.Valid(res) {
		t.Fatalf("expected forwarded call to service_list, got %q res=%s", forwardedName, string(res))
	}
}
