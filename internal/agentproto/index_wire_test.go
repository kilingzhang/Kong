package agentproto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProjectIndexForWireStripsServerInternalBlobsAndCapsPreviews(t *testing.T) {
	hugeDigest := strings.Repeat("context digest line ", 12000) // ~240 KB
	hugePrompt := strings.Repeat("## Subagent instruction ", 400)
	hugeResult := strings.Repeat("Found issue in module. ", 200)
	hugePlan := strings.Repeat("Step details. ", 500)
	hugeErr := strings.Repeat("err ", 300)
	mergedAt := int64(1700000100)
	startedAt := int64(1700000000)

	raw := IndexSnapshot{
		Revision: 42,
		Projects: []Project{{ID: "proj-1", Name: "Kong", RootPath: "/tmp/kong"}},
		Sessions: []Session{
			{
				ID:        "sess-root-digest-only",
				ProjectID: "proj-1",
				Lineage:   SessionLineage{Kind: LineageKindRoot},
				SideChat: &SideChatState{
					ContextDigest:     hugeDigest,
					ContextFraming:    "framing text",
					MergeBackDigest:   "merge digest",
					MergeBackPrefix:   "prefix",
					MergeBackPrefixes: []string{"p1", "p2"},
					OwnTurnIDs:        []string{"t1", "t2"},
				},
				Schedulers: SessionSchedulers{
					Orchestrator: &OrchestratorState{
						Enabled:    true,
						Phase:      "execute",
						ActivePlan: hugePlan,
					},
				},
				LastError: hugeErr,
			},
			{
				ID:        "sess-sidechat",
				ProjectID: "proj-1",
				Lineage:   SessionLineage{Kind: LineageKindSideChatFleeting, ParentSessionID: "sess-root-digest-only"},
				SideChat: &SideChatState{
					ForkPending:              true,
					ForkedFromParent:         true,
					CompletedTurnID:          "turn-9",
					ContextDelivered:         true,
					ContextDigest:            hugeDigest,
					MergeBackPending:         true,
					MergeBackSourceSessionID: "sess-child",
					MergedBackAt:             &mergedAt,
				},
			},
			{
				ID:        "sess-subagent",
				ProjectID: "proj-1",
				Lineage:   SessionLineage{Kind: LineageKindSubagent, ParentSessionID: "sess-root-digest-only"},
				ProviderSubagent: &ProviderSubagentMeta{
					Origin:     SubagentOriginProviderNative,
					Status:     SubagentStatusCompleted,
					SubagentID: "sub-1",
					AgentPath:  "/root/researcher",
					Role:       "explorer",
					Prompt:     hugePrompt,
					Result:     hugeResult,
					StartedAt:  &startedAt,
				},
			},
		},
	}

	rawBytes, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal raw: %v", err)
	}
	wire := ProjectIndexForWire(raw)
	wireBytes, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal wire: %v", err)
	}

	if len(wireBytes) >= len(rawBytes)/10 {
		t.Fatalf("expected >=10x reduction from wire projection, raw=%d wire=%d", len(rawBytes), len(wireBytes))
	}

	// Original snapshot must remain untouched (no aliasing mutation).
	if raw.Sessions[0].SideChat.ContextDigest != hugeDigest {
		t.Fatal("ProjectIndexForWire mutated source Session.SideChat.ContextDigest")
	}
	if raw.Sessions[2].ProviderSubagent.Prompt != hugePrompt {
		t.Fatal("ProjectIndexForWire mutated source Session.ProviderSubagent.Prompt")
	}

	// Root session with only internal SideChat fields has SideChat cleared.
	if wire.Sessions[0].SideChat != nil {
		t.Fatalf("expected internal-only SideChat to become nil on wire, got %+v", wire.Sessions[0].SideChat)
	}
	if len(wire.Sessions[0].Schedulers.Orchestrator.ActivePlan) > wireOrchestratorActivePlanMaxBytes {
		t.Fatalf("expected ActivePlan capped at %d, got %d", wireOrchestratorActivePlanMaxBytes, len(wire.Sessions[0].Schedulers.Orchestrator.ActivePlan))
	}
	if len(wire.Sessions[0].LastError) > wireLastErrorMaxBytes {
		t.Fatalf("expected LastError capped at %d, got %d", wireLastErrorMaxBytes, len(wire.Sessions[0].LastError))
	}

	// SideChat session retains UI flags/IDs while stripping internal digests.
	sc := wire.Sessions[1].SideChat
	if sc == nil || !sc.ForkPending || !sc.ForkedFromParent || sc.CompletedTurnID != "turn-9" ||
		!sc.ContextDelivered || !sc.MergeBackPending || sc.MergeBackSourceSessionID != "sess-child" ||
		sc.MergedBackAt == nil || *sc.MergedBackAt != mergedAt {
		t.Fatalf("expected UI SideChat fields preserved, got %+v", sc)
	}
	if sc.ContextDigest != "" || sc.ContextFraming != "" || sc.MergeBackDigest != "" || sc.MergeBackPrefix != "" || len(sc.MergeBackPrefixes) != 0 || len(sc.OwnTurnIDs) != 0 {
		t.Fatalf("expected server-internal SideChat fields stripped, got %+v", sc)
	}

	// Settled subagent omits Prompt on the index wire and bounds Result preview while keeping metadata intact.
	sm := wire.Sessions[2].ProviderSubagent
	if sm == nil || sm.SubagentID != "sub-1" || sm.AgentPath != "/root/researcher" || sm.StartedAt == nil || *sm.StartedAt != startedAt {
		t.Fatalf("expected subagent metadata preserved, got %+v", sm)
	}
	if sm.Prompt != "" {
		t.Fatalf("expected settled subagent Prompt omitted on wire, got %q", sm.Prompt)
	}
	if len([]rune(sm.Result)) > wireSettledSubagentResultMaxRunes {
		t.Fatalf("expected settled subagent Result capped at %d runes, got %d", wireSettledSubagentResultMaxRunes, len([]rune(sm.Result)))
	}
	// Active subagent still preserves bounded Prompt and Result previews.
	activeWire := ProjectSessionForWire(Session{
		ID: "sess-subagent-running",
		ProviderSubagent: &ProviderSubagentMeta{
			Origin:     SubagentOriginProviderNative,
			Status:     SubagentStatusRunning,
			SubagentID: "sub-2",
			Prompt:     hugePrompt,
			Result:     hugeResult,
		},
	})
	if activeWire.ProviderSubagent == nil || activeWire.ProviderSubagent.Prompt == "" || len([]rune(activeWire.ProviderSubagent.Prompt)) > wireSubagentPromptMaxRunes {
		t.Fatalf("expected active subagent Prompt preserved and capped at %d runes, got %+v", wireSubagentPromptMaxRunes, activeWire.ProviderSubagent)
	}
	if len([]rune(activeWire.ProviderSubagent.Result)) > wireSubagentResultMaxRunes {
		t.Fatalf("expected active subagent Result capped at %d runes, got %d", wireSubagentResultMaxRunes, len([]rune(activeWire.ProviderSubagent.Result)))
	}
}

func TestComputeAndApplyIndexDeltaRoundTrip(t *testing.T) {
	arch1 := int64(100)
	arch2 := int64(200)
	prev := ProjectIndexForWire(IndexSnapshot{
		Revision: 10,
		Projects: []Project{{ID: "p1", Name: "Alpha", RootPath: "/a"}},
		Sessions: []Session{
			{ID: "s1", ProjectID: "p1", Title: "One", UpdatedAt: 300},
			{ID: "s2", ProjectID: "p1", Title: "Two", UpdatedAt: 200},
		},
		ArchivedSessions: []Session{
			{ID: "a1", ProjectID: "p1", Title: "Arch1", UpdatedAt: 100, ArchivedAt: &arch1},
		},
	})

	// No visible change (e.g., internal ContextDigest changed only).
	sameWire := ProjectIndexForWire(IndexSnapshot{
		Revision: 11,
		Projects: []Project{{ID: "p1", Name: "Alpha", RootPath: "/a"}},
		Sessions: []Session{
			{ID: "s1", ProjectID: "p1", Title: "One", UpdatedAt: 300, SideChat: &SideChatState{ContextDigest: "internal only"}},
			{ID: "s2", ProjectID: "p1", Title: "Two", UpdatedAt: 200},
		},
		ArchivedSessions: []Session{
			{ID: "a1", ProjectID: "p1", Title: "Arch1", UpdatedAt: 100, ArchivedAt: &arch1},
		},
	})
	if _, changed := ComputeIndexDelta(prev, sameWire); changed {
		t.Fatal("expected no wire delta when only server-internal ContextDigest changed")
	}

	// Update s2, remove s1 (archive it), add s3.
	next := ProjectIndexForWire(IndexSnapshot{
		Revision: 12,
		Projects: []Project{{ID: "p1", Name: "Alpha", RootPath: "/a"}},
		Sessions: []Session{
			{ID: "s3", ProjectID: "p1", Title: "Three", UpdatedAt: 500},
			{ID: "s2", ProjectID: "p1", Title: "Two Renamed", UpdatedAt: 400},
		},
		ArchivedSessions: []Session{
			{ID: "s1", ProjectID: "p1", Title: "One", UpdatedAt: 300, ArchivedAt: &arch2},
			{ID: "a1", ProjectID: "p1", Title: "Arch1", UpdatedAt: 100, ArchivedAt: &arch1},
		},
	})

	delta, changed := ComputeIndexDelta(prev, next)
	if !changed {
		t.Fatal("expected changed=true for session mutations")
	}
	if delta.ProjectsReplaced || delta.ProfilesReplaced {
		t.Fatalf("expected projects/profiles untouched in delta, got %+v", delta)
	}
	if len(delta.UpsertedSessions) != 2 || len(delta.RemovedSessionIDs) != 1 || delta.RemovedSessionIDs[0] != "s1" {
		t.Fatalf("unexpected active session delta: %+v", delta)
	}
	if len(delta.UpsertedArchivedSessions) != 1 || delta.UpsertedArchivedSessions[0].ID != "s1" {
		t.Fatalf("unexpected archived session delta: %+v", delta)
	}

	applied, ok := ApplyIndexDelta(prev, delta)
	if !ok {
		t.Fatal("expected ApplyIndexDelta to succeed")
	}
	gotJSON, _ := json.Marshal(applied)
	wantJSON, _ := json.Marshal(next)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("ApplyIndexDelta mismatch:\ngot:  %s\nwant: %s", gotJSON, wantJSON)
	}

	// Revision gap must be rejected so caller resyncs.
	stale := prev
	stale.Revision = 9
	if _, ok := ApplyIndexDelta(stale, delta); ok {
		t.Fatal("expected revision mismatch to return ok=false")
	}

	// BaseMaxRevision window allows clients on skipped internal-only revisions
	// to apply the delta directly without a full resync.
	deltaWithWindow := delta
	deltaWithWindow.BaseMaxRevision = 11
	midRev := prev
	midRev.Revision = 11
	if appliedMid, ok := ApplyIndexDelta(midRev, deltaWithWindow); !ok || appliedMid.Revision != 12 {
		t.Fatalf("expected cur.Revision=11 within [10..11] to apply cleanly, ok=%v rev=%d", ok, appliedMid.Revision)
	}
	tooNew := prev
	tooNew.Revision = 12
	if _, ok := ApplyIndexDelta(tooNew, deltaWithWindow); ok {
		t.Fatal("expected cur.Revision=12 outside [10..11] to be rejected")
	}
	for held, want := range map[uint64]bool{9: false, 10: false, 11: false, 12: true, 13: true} {
		if got := IndexDeltaKnown(held, deltaWithWindow); got != want {
			t.Errorf("an index at %d has the change already: %v, want %v", held, got, want)
		}
	}
	if IndexDeltaKnown(12, IndexDelta{BaseRevision: 12, Revision: 12, RemovedSessionIDs: []string{"s2"}}) {
		t.Error("a change under the revision held counts as known")
	}
}

func TestStripInternalSessionFieldsKeepsFullHydrateDetails(t *testing.T) {
	fullPlan := strings.Repeat("Detailed step. ", 400) // > 4 KiB
	fullPrompt := strings.Repeat("Subagent prompt text. ", 40)
	sess := Session{
		ID: "sess-1",
		SideChat: &SideChatState{
			CompletedTurnID:   "turn-3",
			ContextDigest:     strings.Repeat("digest ", 1000),
			MergeBackPrefixes: []string{"prefix-1"},
		},
		ProviderSubagent: &ProviderSubagentMeta{
			Prompt: fullPrompt,
			Result: "ok",
		},
		Schedulers: SessionSchedulers{
			Orchestrator: &OrchestratorState{
				Enabled:    true,
				Phase:      "execute",
				ActivePlan: fullPlan,
			},
		},
	}
	cleaned := StripInternalSessionFields(sess)
	if cleaned.SideChat == nil || cleaned.SideChat.CompletedTurnID != "turn-3" {
		t.Fatalf("expected UI SideChat fields preserved, got %+v", cleaned.SideChat)
	}
	if cleaned.SideChat.ContextDigest != "" || len(cleaned.SideChat.MergeBackPrefixes) != 0 {
		t.Fatalf("expected internal SideChat payloads stripped, got %+v", cleaned.SideChat)
	}
	if cleaned.Schedulers.Orchestrator.ActivePlan != fullPlan {
		t.Fatal("expected full Orchestrator.ActivePlan preserved for hydrate")
	}
	if cleaned.ProviderSubagent.Prompt != fullPrompt {
		t.Fatal("expected full ProviderSubagent.Prompt preserved for hydrate")
	}
}
