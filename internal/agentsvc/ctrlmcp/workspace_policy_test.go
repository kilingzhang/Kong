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

// A room member on another computer sees the room's member tools, and its
// calls run on the workspace host, where the room lives (docs/specs/hive.md 4.9).
func TestRoomToolsOfAMemberOnAnotherComputerRunOnTheHost(t *testing.T) {
	t.Parallel()

	gw, err := NewGateway(Options{DisableHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()

	attached := func(id, room string) *agentproto.Session {
		return &agentproto.Session{
			ID:          id,
			RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
			AttachedWorkspace: &agentproto.AttachedWorkspaceState{
				Mode:      kongproto.WorkspaceAttachModeAttach,
				Ephemeral: true,
				Attachment: &kongproto.WorkspaceAttachment{
					AttachmentID:    "att-" + id,
					HostDeviceKey:   "host-a",
					CapabilityToken: "tok",
					Room:            room,
				},
			},
		}
	}
	member, plain := attached("sess-member", "room-1"), attached("sess-plain", "")
	for _, sess := range []*agentproto.Session{member, plain} {
		if _, _, err := gw.AttachSession(sess); err != nil {
			t.Fatal(err)
		}
	}
	visible := func(sess *agentproto.Session) map[string]bool {
		seen := map[string]bool{}
		for _, td := range gw.VisibleTools(sess) {
			seen[td.Name] = true
		}
		return seen
	}
	seen := visible(member)
	for _, want := range []string{ToolRoomSay, ToolRoomTask, ToolRoomRead, ToolRoomInvite} {
		if !seen[want] {
			t.Fatalf("a member on another computer misses %q", want)
		}
	}
	if seen[ToolRoomOpen] {
		t.Fatal("a member on another computer is offered room_open")
	}
	if seen := visible(plain); seen[ToolRoomTask] || seen[ToolRoomSay] {
		t.Fatal("an attached session in no room is offered the room's tools")
	}

	var forwarded, as string
	gw.SetAttachedCapabilityForwarder(func(_ context.Context, caller CallerIdentity, name string, _ json.RawMessage) (json.RawMessage, error) {
		forwarded, as = name, caller.SessionID
		return []byte(`{"forwarded":true}`), nil
	})
	if err := gw.SetToolHandler(ToolRoomTask, func(context.Context, CallerIdentity, json.RawMessage) (json.RawMessage, error) {
		return []byte(`{"forwarded":false}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	res, err := gw.CallTool(context.Background(), member.ID, ToolRoomTask, json.RawMessage(`{"action":"take"}`))
	if err != nil {
		t.Fatalf("room_task: %v", err)
	}
	if forwarded != ToolRoomTask || as != member.ID || string(res) != `{"forwarded":true}` {
		t.Fatalf("room_task ran here: forwarded %q as %q, result %s", forwarded, as, res)
	}

	// The workspace host's own session holds the same lease; the call it gets
	// forwarded runs there and is not sent on again.
	host := attached("sess-host", "room-1")
	host.AttachedWorkspace.Ephemeral = false
	host.Schedulers.Room = &agentproto.RoomBinding{RoomID: "room-1"}
	if _, _, err := gw.AttachSession(host); err != nil {
		t.Fatal(err)
	}
	forwarded = ""
	res, err = gw.CallTool(context.Background(), host.ID, ToolRoomTask, json.RawMessage(`{"action":"take"}`))
	if err != nil {
		t.Fatalf("room_task on the host: %v", err)
	}
	if forwarded != "" || string(res) != `{"forwarded":false}` {
		t.Fatalf("the host's session sent the call on: forwarded %q, result %s", forwarded, res)
	}
}
