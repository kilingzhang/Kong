package main

import (
	chat "kong/internal/ui/chat"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"testing"
)

func TestRouteAgentRPC_WrappedProfileUpsertPreservesServerID(t *testing.T) {
	a := &app{}
	prof := agentproto.ExecutionProfile{
		ID:                 "remote-gpu-worker",
		Driver:             agentproto.DriverRemote,
		ProviderInstanceID: "remote:linux-gpu",
		ServerID:           "host:linux-gpu",
		Model:              "claude-opus-4-6",
		Effort:             "high",
		PreferHeteroAuthor: true,
		FailoverChain:      []string{agentproto.ProfileSlotExecutor},
	}

	// agentUpsertProfile wraps profile under {"profile": ...} so routeAgentRPC routes to the
	// target daemon (localServerID) instead of rerouting or stripping ExecutionProfile.ServerID.
	routedServer, rewritten := a.gwMgr().RouteAgentRPC(localServerID, map[string]any{
		"profile": prof,
	})
	if routedServer != localServerID {
		t.Fatalf("expected wrapped agent.profile.upsert to route to %q, got %q", localServerID, routedServer)
	}
	raw, err := json.Marshal(rewritten)
	if err != nil {
		t.Fatalf("marshal rewritten params: %v", err)
	}
	var decoded struct {
		Profile agentproto.ExecutionProfile `json:"profile"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal rewritten params: %v", err)
	}
	if decoded.Profile.ServerID != "host:linux-gpu" {
		t.Fatalf("expected ExecutionProfile.ServerID preserved across routeAgentRPC, got %q", decoded.Profile.ServerID)
	}
	if decoded.Profile.ID != prof.ID || !decoded.Profile.PreferHeteroAuthor {
		t.Fatalf("unexpected decoded profile: %+v", decoded.Profile)
	}
}

func TestQualifyAgentResponseJSON_QualifiesSwarmSenderSessionID(t *testing.T) {
	raw := []byte(`{
		"swarm_id":"swarm-1",
		"last_seq":2,
		"members":[{"name":"worker-1","session_id":"sess-w1"}],
		"messages":[{"seq":2,"sender":"worker-1","sender_session_id":"sess-w1","text":"hi"}]
	}`)
	qualified := gateway.QualifyAgentRawPayload("host:linux-gpu", raw)
	var out agentproto.SwarmBoardDelta
	if err := json.Unmarshal(qualified, &out); err != nil {
		t.Fatalf("unmarshal qualified delta: %v", err)
	}
	wantSessID := qualifyServerEntityID("host:linux-gpu", "sess-w1")
	if len(out.Members) != 1 || out.Members[0].SessionID != wantSessID {
		t.Fatalf("expected member session_id %q, got %+v", wantSessID, out.Members)
	}
	if len(out.Messages) != 1 || out.Messages[0].SenderSessionID != wantSessID {
		t.Fatalf("expected message sender_session_id %q, got %+v", wantSessID, out.Messages)
	}
}

func TestApplyAgentSwarmBoardDelta_ZeroLastSeqDoesNotAdvanceCursor(t *testing.T) {
	a := &app{}
	a.chatCtrl().State.Sessions = make(map[string]*chat.SessionView)

	a.chatCtrl().ApplyAgentSwarmBoardDelta("sess-1", agentproto.SwarmBoardDelta{
		SwarmID: "swarm-1",
		LastSeq: 3,
		Messages: []agentproto.SwarmBoardMessage{
			{Seq: 1, Sender: "coord", Text: "m1"},
			{Seq: 3, Sender: "worker", Text: "m3"},
		},
	})
	// Simulate an envelope-trimmed fallback notification (LastSeq=0, HasMore=true, Messages=nil).
	a.chatCtrl().ApplyAgentSwarmBoardDelta("sess-1", agentproto.SwarmBoardDelta{
		SwarmID: "swarm-1",
		LastSeq: 0,
		HasMore: true,
	})
	sv := a.chatCtrl().State.Sessions["sess-1"]
	if sv == nil || sv.SwarmBoard == nil {
		t.Fatal("expected swarmBoard view initialized")
	}
	if sv.SwarmBoard.LastSeq != 3 {
		t.Fatalf("expected LastSeq preserved at 3, got %d", sv.SwarmBoard.LastSeq)
	}
	if !sv.SwarmBoard.HasMore {
		t.Fatal("expected HasMore=true propagated from trimmed delta")
	}
	if len(sv.SwarmBoard.Messages) != 2 {
		t.Fatalf("expected existing 2 messages retained, got %d", len(sv.SwarmBoard.Messages))
	}
}
