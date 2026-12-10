package chat

import (
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestAgentComposerCommandToken(t *testing.T) {
	for _, tc := range []struct {
		draft     string
		start     int
		end       int
		name      string
		wantMatch bool
	}{
		{draft: "/btw xxxxxx", start: 0, end: 4, name: "btw", wantMatch: true},
		{draft: "  /goal fix it", start: 2, end: 7, name: "goal", wantMatch: true},
		{draft: "/btw\nnext line", start: 0, end: 4, name: "btw", wantMatch: true},
		{draft: "/btw", wantMatch: false},
		{draft: "/btw/foo", wantMatch: false},
		{draft: "text /btw x", wantMatch: false},
		{draft: " / ", wantMatch: false},
	} {
		start, end, name, ok := agentComposerCommandToken(tc.draft)
		if ok != tc.wantMatch || start != tc.start || end != tc.end || name != tc.name {
			t.Errorf("%q => (%d, %d, %q, %v), want (%d, %d, %q, %v)",
				tc.draft, start, end, name, ok, tc.start, tc.end, tc.name, tc.wantMatch)
		}
	}
}

func TestAgentComposerTokenChipSelection(t *testing.T) {
	chip := agentComposerTokenChip{Start: 2, End: 8}
	for _, tc := range []struct {
		anchor     int
		caret      int
		wantAnchor int
		wantCaret  int
	}{
		// Interior single caret snaps to chip end.
		{anchor: 3, caret: 3, wantAnchor: 8, wantCaret: 8},
		{anchor: 7, caret: 7, wantAnchor: 8, wantCaret: 8},
		// Boundary carets stay unchanged.
		{anchor: 2, caret: 2, wantAnchor: 2, wantCaret: 2},
		{anchor: 8, caret: 8, wantAnchor: 8, wantCaret: 8},
		// Forward range selection ending inside expands to End.
		{anchor: 0, caret: 5, wantAnchor: 0, wantCaret: 8},
		// Forward range selection starting inside expands to Start.
		{anchor: 4, caret: 10, wantAnchor: 2, wantCaret: 10},
		// Reverse range selection preserves direction while snapping outward.
		{anchor: 10, caret: 5, wantAnchor: 10, wantCaret: 2},
		{anchor: 5, caret: 0, wantAnchor: 8, wantCaret: 0},
		// Outside range stays unchanged.
		{anchor: 9, caret: 12, wantAnchor: 9, wantCaret: 12},
	} {
		gotA, gotC := chip.selection(tc.anchor, tc.caret)
		if gotA != tc.wantAnchor || gotC != tc.wantCaret {
			t.Errorf("chip.selection(%d, %d) = (%d, %d), want (%d, %d)",
				tc.anchor, tc.caret, gotA, gotC, tc.wantAnchor, tc.wantCaret)
		}
	}
}

func TestAgentComposerDraftHasSkill(t *testing.T) {
	for _, tc := range []struct {
		name   string
		draft  string
		skill  string
		start  int
		end    int
		want   bool
	}{
		{name: "same skill elsewhere", draft: "plan $slides $app", skill: "slides", start: 13, end: 16, want: true},
		{name: "only the trigger", draft: "plan $slides", skill: "slides", start: 5, end: 12, want: false},
		{name: "different skill", draft: "plan $other", skill: "slides", start: 5, end: 11, want: false},
		{name: "empty skill", draft: "plan $slides", skill: "", start: 0, end: 0, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentComposerDraftHasSkill(tc.draft, tc.skill, tc.start, tc.end); got != tc.want {
				t.Fatalf("agentComposerDraftHasSkill(%q, %q, %d, %d) = %v, want %v",
					tc.draft, tc.skill, tc.start, tc.end, got, tc.want)
			}
		})
	}
}

type composerChipsTestHost struct {
	*backgroundRunningTestHost
}

func (h *composerChipsTestHost) EngineInstalledStatusForServer(string, string) (bool, bool) {
	return true, true
}

func TestAgentComposerTokenChipRangesWithMentions(t *testing.T) {
	root := t.TempDir()
	specDir := filepath.Join(root, "docs", "specs")
	if err := os.MkdirAll(specDir, 0o755); err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(specDir, "remote-attached-workspaces.md")
	if err := os.WriteFile(specPath, []byte("# Spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	ctrl.Host = &composerChipsTestHost{backgroundRunningTestHost: &backgroundRunningTestHost{fakeChatHost: fake}}
	blk := &kit.UIBlock{ID: "blk-chips", ProjectID: "proj-1", SessionID: "sess-1"}
	pv := ctrl.State.EnsurePaneView(blk.ID)
	pv.Mentions = []agentproto.MentionInput{{
		Name: "docs/specs/remote-attached-workspaces.md",
		Path: specPath,
	}}
	args := agentComposerTokenChipArgs{
		Blk:     blk,
		Pv:      pv,
		Proj:    agentproto.Project{ID: "proj-1", RootPath: root},
		HasProj: true,
	}

	draft := "/goal 彻底实现 @docs/specs/remote-attached-workspaces.md "
	chips := ctrl.agentComposerTokenChipRanges(draft, args)
	if len(chips) != 2 {
		t.Fatalf("expected 2 chips (/goal + @mention), got %+v", chips)
	}
	if chips[0].Kind != composerChipCommand || chips[0].Text != "/goal" {
		t.Fatalf("unexpected command chip: %+v", chips[0])
	}
	if chips[1].Kind != composerChipMention || chips[1].Text != "@docs/specs/remote-attached-workspaces.md" {
		t.Fatalf("unexpected mention chip: %+v", chips[1])
	}

	// While the @ completion popup is open on the trailing mention, leave it editable.
	trailing := "/goal @docs/specs/remote-attached-workspaces.md"
	args.Trig = AgentComposerTrigger{Kind: "@", Start: 6, End: len([]rune(trailing))}
	chips = ctrl.agentComposerTokenChipRanges(trailing, args)
	if len(chips) != 1 || chips[0].Kind != composerChipCommand {
		t.Fatalf("expected active trailing @mention to stay editable, got %+v", chips)
	}
}
