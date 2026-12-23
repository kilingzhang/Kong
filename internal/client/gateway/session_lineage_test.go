package gateway

import (
	"encoding/json"
	"slices"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
)

func TestQualifyAndUnqualifySessionLineage(t *testing.T) {
	const sid = "srv-remote-1"
	raw := agentproto.Session{
		ID:        "sess-child",
		ProjectID: "proj-1",
		Lineage: agentproto.SessionLineage{
			Kind:                agentproto.LineageKindRoot,
			ParentSessionID:     "sess-p",
			ForkedFromID:        "sess-f",
			SpawnedBySessionID:  "sess-sp",
			WakeParentSessionID: "sess-wk",
		},
	}

	qualified := qualifyAgentSessionStruct(sid, raw)
	want := func(id string) string { return pathfmt.QualifyServerEntityID(sid, id) }
	if qualified.ID != want("sess-child") ||
		qualified.ProjectID != want("proj-1") ||
		qualified.Lineage.ParentSessionID != want("sess-p") ||
		qualified.Lineage.ForkedFromID != want("sess-f") ||
		qualified.Lineage.SpawnedBySessionID != want("sess-sp") ||
		qualified.Lineage.WakeParentSessionID != want("sess-wk") {
		t.Fatalf("unexpected qualified session: %+v", qualified)
	}

	unqualified := unqualifyAgentIndexForCache(sid, agentproto.IndexSnapshot{
		Sessions: []agentproto.Session{qualified},
	})
	if len(unqualified.Sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(unqualified.Sessions))
	}
	got := unqualified.Sessions[0]
	if got.ID != "sess-child" ||
		got.ProjectID != "proj-1" ||
		got.Lineage.ParentSessionID != "sess-p" ||
		got.Lineage.ForkedFromID != "sess-f" ||
		got.Lineage.SpawnedBySessionID != "sess-sp" ||
		got.Lineage.WakeParentSessionID != "sess-wk" {
		t.Fatalf("unexpected unqualified lineage after cache strip: %+v", got.Lineage)
	}
}

func TestQualifyRemotePayloadsAndProposalEvents(t *testing.T) {
	const sid = "srv-remote-1"
	want := func(id string) string { return pathfmt.QualifyServerEntityID(sid, id) }

	raw := json.RawMessage(`{
		"session": {
			"id": "sess-child",
			"project_id": "proj-1",
			"lineage": {
				"kind": "root",
				"spawned_by_session_id": "sess-parent",
				"wake_parent_session_id": "sess-wake"
			}
		},
		"turns": [{
			"turn_id": "turn-1",
			"status": "completed",
			"items": [
				{
					"id": "item-1",
					"kind": "session_proposal",
					"session_proposal": {
						"proposal_id": "prop-1",
						"caller_session_id": "sess-parent",
						"project_id": "proj-1",
						"source_session_id": "self",
						"created_session_id": "sess-child",
						"title": "Self fork",
						"status": "started"
					}
				},
				{
					"id": "item-2",
					"kind": "session_proposal",
					"session_proposal": {
						"proposal_id": "prop-2",
						"caller_session_id": "sess-parent",
						"project_id": "proj-1",
						"source_session_id": "sess-src",
						"created_session_id": "sess-child-2",
						"title": "Explicit source",
						"status": "started"
					}
				}
			]
		}]
	}`)

	qRaw := QualifyAgentRawPayload(sid, raw)
	var hyd agentproto.HydrateResult
	if err := json.Unmarshal(qRaw, &hyd); err != nil {
		t.Fatalf("unmarshal qualified hydrate payload: %v", err)
	}
	if hyd.Session.ID != want("sess-child") ||
		hyd.Session.ProjectID != want("proj-1") ||
		hyd.Session.Lineage.SpawnedBySessionID != want("sess-parent") ||
		hyd.Session.Lineage.WakeParentSessionID != want("sess-wake") {
		t.Fatalf("unexpected qualified hydrate session: %+v", hyd.Session)
	}
	p1 := hyd.Turns[0].Items[0].SessionProposal
	p2 := hyd.Turns[0].Items[1].SessionProposal
	if p1 == nil || p1.CallerSessionID != want("sess-parent") || p1.CreatedSessionID != want("sess-child") || p1.ProjectID != want("proj-1") || p1.SourceSessionID != "self" {
		t.Fatalf("unexpected qualified proposal 1: %+v", p1)
	}
	if p2 == nil || p2.SourceSessionID != want("sess-src") || p2.CreatedSessionID != want("sess-child-2") {
		t.Fatalf("unexpected qualified proposal 2: %+v", p2)
	}

	origProp := &agentproto.SessionProposalMeta{
		ProposalID:       "prop-ev",
		CallerSessionID:  "sess-parent",
		CreatedSessionID: "sess-child",
		ProjectID:        "proj-1",
		SourceSessionID:  "sess-src",
		Title:            "Proposal event",
		Status:           agentproto.SessionProposalStarted,
	}
	selfProp := &agentproto.SessionProposalMeta{
		ProposalID:      "prop-self",
		CallerSessionID: "sess-parent",
		ProjectID:       "proj-1",
		SourceSessionID: "self",
		Title:           "Self offer",
		Status:          agentproto.SessionProposalPending,
	}
	ev := agentproto.SessionEvent{
		Type:      agentproto.SessionEventSessionProposal,
		SessionID: "sess-parent",
		Item:      &agentproto.TurnItem{ID: "it-ev", Kind: agentproto.TurnItemKindSessionProposal, SessionProposal: origProp},
		TurnItems: []agentproto.TurnItem{
			{ID: "it-self", Kind: agentproto.TurnItemKindSessionProposal, SessionProposal: selfProp},
		},
	}
	qEv := qualifyAgentSessionEvent(sid, ev)
	if qEv.SessionID != want("sess-parent") {
		t.Fatalf("expected qualified event session_id, got %q", qEv.SessionID)
	}
	gotItemProp := qEv.Item.SessionProposal
	if gotItemProp == nil || gotItemProp.CallerSessionID != want("sess-parent") || gotItemProp.CreatedSessionID != want("sess-child") || gotItemProp.ProjectID != want("proj-1") || gotItemProp.SourceSessionID != want("sess-src") {
		t.Fatalf("unexpected qualified ev.Item.SessionProposal: %+v", gotItemProp)
	}
	gotTurnProp := qEv.TurnItems[0].SessionProposal
	if gotTurnProp == nil || gotTurnProp.CallerSessionID != want("sess-parent") || gotTurnProp.ProjectID != want("proj-1") || gotTurnProp.SourceSessionID != "self" {
		t.Fatalf("unexpected qualified ev.TurnItems[0].SessionProposal: %+v", gotTurnProp)
	}
	if origProp.CallerSessionID != "sess-parent" || selfProp.CallerSessionID != "sess-parent" {
		t.Fatalf("qualifyAgentSessionEvent mutated original proposal in place: orig=%+v self=%+v", origProp, selfProp)
	}
}

func TestRouteAgentRPCAndQualifyBatchSettleIDs(t *testing.T) {
	const sid = "srv-remote-1"
	rt := NewRuntime()
	p := prefs.Default()
	mgr := NewManager(ManagerConfig{
		RT:    &rt,
		Prefs: &p,
	})

	routedSID, wireParams := mgr.RouteAgentRPC(LocalServerID, map[string]any{
		"session_id":  pathfmt.QualifyServerEntityID(sid, "sess-parent"),
		"session_ids": []string{pathfmt.QualifyServerEntityID(sid, "sess-parent"), pathfmt.QualifyServerEntityID(sid, "sess-child")},
		"settled":     true,
	})
	if routedSID != sid {
		t.Fatalf("routed server = %q, want %q", routedSID, sid)
	}
	wireBytes, err := json.Marshal(wireParams)
	if err != nil {
		t.Fatalf("marshal wireParams: %v", err)
	}
	var gotWire struct {
		SessionID  string   `json:"session_id"`
		SessionIDs []string `json:"session_ids"`
		Settled    bool     `json:"settled"`
	}
	if err := json.Unmarshal(wireBytes, &gotWire); err != nil {
		t.Fatalf("unmarshal wireParams: %v", err)
	}
	if gotWire.SessionID != "sess-parent" || !slices.Equal(gotWire.SessionIDs, []string{"sess-parent", "sess-child"}) || !gotWire.Settled {
		t.Fatalf("unexpected wireParams after routing: %+v", gotWire)
	}

	rawResp := json.RawMessage(`{
		"session": {"id": "sess-parent", "project_id": "proj-1"},
		"settled_ids": ["sess-parent", "sess-child"],
		"archived_ids": ["sess-parent", "sess-child"],
		"unarchived_ids": ["sess-parent", "sess-child"],
		"updated_ids": ["sess-parent", "sess-child"],
		"index": {"sessions": [{"id": "sess-parent", "project_id": "proj-1"}, {"id": "sess-child", "project_id": "proj-1"}]}
	}`)
	qRaw := QualifyAgentRawPayload(sid, rawResp)
	var gotResp struct {
		Session       agentproto.Session       `json:"session"`
		SettledIDs    []string                 `json:"settled_ids"`
		ArchivedIDs   []string                 `json:"archived_ids"`
		UnarchivedIDs []string                 `json:"unarchived_ids"`
		UpdatedIDs    []string                 `json:"updated_ids"`
		Index         agentproto.IndexSnapshot `json:"index"`
	}
	if err := json.Unmarshal(qRaw, &gotResp); err != nil {
		t.Fatalf("unmarshal qualified response: %v", err)
	}
	wantIDs := []string{pathfmt.QualifyServerEntityID(sid, "sess-parent"), pathfmt.QualifyServerEntityID(sid, "sess-child")}
	if gotResp.Session.ID != wantIDs[0] ||
		!slices.Equal(gotResp.SettledIDs, wantIDs) ||
		!slices.Equal(gotResp.ArchivedIDs, wantIDs) ||
		!slices.Equal(gotResp.UnarchivedIDs, wantIDs) ||
		!slices.Equal(gotResp.UpdatedIDs, wantIDs) {
		t.Fatalf("unexpected qualified batch response: %+v", gotResp)
	}
}

// A chat and its project can be on two computers. The chat decides where a call
// about it goes, unless the caller names the server.
func TestRouteAgentRPCFollowsTheChat(t *testing.T) {
	rt := NewRuntime()
	p := prefs.Default()
	mgr := NewManager(ManagerConfig{RT: &rt, Prefs: &p})
	at := pathfmt.QualifyServerEntityID
	for name, tc := range map[string]struct {
		server string
		params map[string]any
		want   string
		wire   map[string]any
	}{
		"chat here, project there": {LocalServerID, map[string]any{"session_id": "s", "project_id": at("pc", "p")}, LocalServerID, map[string]any{"session_id": "s", "project_id": "p"}},
		"chat there, project here": {LocalServerID, map[string]any{"session_id": at("mac", "s"), "project_id": "p"}, "mac", map[string]any{"session_id": "s", "project_id": "p"}},
		"two other computers":      {LocalServerID, map[string]any{"project_id": at("pc", "p"), "parent_session_id": at("mac", "s")}, "mac", map[string]any{"project_id": "p", "parent_session_id": "s"}},
		"only a project":           {LocalServerID, map[string]any{"project_id": at("pc", "p")}, "pc", map[string]any{"project_id": "p"}},
		"the caller decides":       {LocalServerID, map[string]any{"server_id": "pc", "session_id": at("mac", "s")}, "pc", map[string]any{"session_id": "s"}},
		"an ID without a server":   {"mac", map[string]any{"session_id": "s", "project_id": at("pc", "p")}, "mac", map[string]any{"session_id": "s", "project_id": "p"}},
	} {
		sid, wire := mgr.RouteAgentRPC(tc.server, tc.params)
		got, _ := json.Marshal(wire)
		want, _ := json.Marshal(tc.wire)
		if sid != tc.want || string(got) != string(want) {
			t.Errorf("%s: %s %s, want %s %s", name, sid, got, tc.want, want)
		}
	}
}
