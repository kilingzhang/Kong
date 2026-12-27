//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A message that starts a Workflow goes to the computer of its chat, which has
// the project's computer keep the run: the app looks for it there
// (docs/specs/workflows.md 3.3 and 7).
func TestAChatStartsItsRunWhereItsProjectIs(t *testing.T) {
	d := newDeviceTrio(t)
	serveFlows(d.gw)
	d.a.flows().ForgetServers() // they were asked before anybody answered
	type call struct{ node, chat string }
	calls := make(chan call, 1)
	d.gw.Handle("agent.flow.begin_in_chat", func(_ context.Context, node string, raw json.RawMessage) (any, error) {
		var in struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		calls <- call{node, in.SessionID}
		run := agentproto.Flow{FlowSummary: agentproto.FlowSummary{
			ID: "run-" + in.SessionID, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: in.SessionID}, State: agentproto.FlowRunning,
		}}
		return agentproto.FlowChatOutput{Flow: run, Message: agentproto.FlowMessage{TurnID: "msg-" + in.SessionID, Item: agentproto.TurnItem{ID: "msg-" + in.SessionID, Kind: "user", Text: "Do it"}}}, nil
	})
	for _, want := range []struct{ chat, asked, kept string }{
		{"sess-here", localServerID, localServerID},
		{"@" + deviceTestNodeID + "/sess-out", deviceTestNodeID, localServerID},
		{"@" + deviceTestNodeID + "/sess-both", deviceTestNodeID, devicesLaptopNodeID},
		{"@" + devicesLaptopNodeID + "/sess-laptop", devicesLaptopNodeID, devicesLaptopNodeID},
		{"sess-in", localServerID, devicesLaptopNodeID},
	} {
		d.a.chatCtrl().SwitchBlockSession(d.blk, want.chat)
		for range 20 {
			d.settle()
		}
		d.pane().Flow.On = true
		waitTasks(t, d.tt.Tester, "the Workflow in "+want.chat, func() bool { return d.tt.HasText(d.a.msg().FlowWordDevelopment()) })
		d.a.chatCtrl().AgentSubmitOrSteer(d.blk.ID, "Do it")
		_, raw := splitServerEntityID(want.chat)
		select {
		case got := <-calls:
			if normalizeServerID(got.node) != want.asked || got.chat != raw {
				t.Errorf("the message of %s went to %q as %q", want.chat, got.node, got.chat)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("the message of %s went nowhere: %v", want.chat, d.tt.Texts())
		}
		waitTasks(t, d.tt.Tester, "the run of "+want.chat, func() bool { return len(d.a.flows().Of(agentproto.FlowOwnerChat, raw)) == 1 })
		if e := d.a.flows().Of(agentproto.FlowOwnerChat, raw)[0]; normalizeServerID(e.ServerID) != want.kept {
			t.Errorf("the run of %s is looked for on %q, not %q", want.chat, e.ServerID, want.kept)
		}
	}
}

// A computer is found by its ID and by its name, and it keeps its name while
// it is out of reach.
func TestWorkflowsKnowTheUsersComputers(t *testing.T) {
	d := newDeviceTrio(t)
	h := &workflowsUIHost{a: d.a}
	for ref, want := range map[string]string{
		deviceTestHostID:    "build-box " + deviceTestNodeID,
		"BUILD-BOX":         "build-box " + deviceTestNodeID,
		devicesLaptopHostID: "laptop " + devicesLaptopNodeID,
	} {
		if dev, ok := h.Computer(ref); !ok || dev.Away || dev.Label+" "+dev.ServerID != want {
			t.Errorf("%s is %+v, not %s", ref, dev, want)
		}
	}
	if dev, ok := h.Computer(deviceTestThisHostID); !ok || dev.ServerID != localServerID {
		t.Errorf("this computer is %+v", dev)
	}
	if dev, ok := h.Computer("hostid:nobody"); ok || !dev.Away {
		t.Errorf("one nobody knows is %+v", dev)
	}
	if got := len(h.Devices()); got != 3 {
		t.Errorf("%d computers are in reach", got)
	}
}
