package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// proposalScene is a chat of Codex on this Mac that suggests another session.
type proposalScene struct {
	*devicePair
	starts chan string
}

func newProposalScene(t *testing.T, prop agentproto.SessionProposalMeta) *proposalScene {
	t.Helper()
	sess := sentSession("sess-here", deviceTestProj, "Looks after the tests", "")
	sess.UserSelection.Model, sess.UserSelection.Effort = "gpt-shared", "medium"
	s := &proposalScene{devicePair: newDevicePair(t, sess), starts: make(chan string, 4)}
	s.gw.Handle("agent.session.start_proposal", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		s.starts <- string(raw)
		return nil, context.Canceled
	})
	s.a.chatCtrl().EnsureModelCatalogsForServerAsync(deviceTestNodeID)
	prop.ProposalID, prop.Status = "prop-1", kit.FirstNonEmptyString(prop.Status, agentproto.SessionProposalPending)
	prop.Title, prop.TLDR = "Fix the flaky worktree test", "Setting up a worktree times out now and then."
	s.a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{Session: sess, LastSeq: 5, Turns: []agentproto.HydrateTurn{{
		TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "t1-user", Kind: "user", Status: "completed", Text: "Are the tests fine?"},
			{ID: agentproto.SessionProposalTurnItemID("prop-1"), Kind: agentproto.TurnItemKindSessionProposal, Status: prop.Status, SessionProposal: &prop},
		},
	}}})
	s.tt.Resize(1180, 820)
	settleTasks(s.tt.Tester)
	return s
}

// press presses the last thing of that name, which is the one on top.
func (s *proposalScene) press(name string) {
	s.Helper()
	var at *ui.AccessInfo
	for _, n := range s.tt.AccessAll() {
		if n.Name == name && !n.Disabled && n.Bounds.W > 0 && n.Role != ui.RoleText {
			at = &n
		}
	}
	if at == nil {
		s.Fatalf("nothing to press named %q; texts=%v", name, s.tt.Texts())
	}
	s.tt.ClickAt(ui.Point{X: at.Bounds.X + at.Bounds.W/2, Y: at.Bounds.Y + at.Bounds.H/2})
	settleTasks(s.tt.Tester)
}

func (s *proposalScene) waits(what string) {
	s.Helper()
	waitTasks(s.T, s.tt.Tester, what, func() bool { return s.tt.HasText(what) })
}

func (s *proposalScene) started() string {
	s.Helper()
	select {
	case got := <-s.starts:
		return got
	case <-s.Context().Done():
	}
	return ""
}

// The card says which agent works on a suggested session, and until it is
// started the person can pick another one, on another computer.
func TestPickWhoWorksOnASuggestedSession(t *testing.T) {
	s := newProposalScene(t, agentproto.SessionProposalMeta{UseWorktree: true, BranchName: "fix/worktree-flake", ProjectRoot: "/Users/someone/Kong"})
	tx := s.a.tx()
	s.waits("GPT Shared · Medium")
	shotTasks(s.tt.Tester, "proposal")

	s.press("Codex")
	s.waits(tx.SessionProposalWhoAbout())
	s.press("build-box")
	s.waits("build-box · GPT Remote · Medium")
	s.press("Claude")
	s.waits("build-box · Opus Remote · High")
	s.snapshot("proposal-card")
	s.tt.Key(0, ui.KeyEscape)
	settleTasks(s.tt.Tester)

	s.press(tx.SessionProposalStart())
	if got := s.started(); got != `{"choice":{"agent":"claude","server_id":"`+deviceTestHostID+`"},"proposal_id":"prop-1"}` {
		t.Errorf("started with %s", got)
	}
	// It did not start, and what was picked is still there.
	s.waits("build-box · Opus Remote · High")
}

func TestStartASuggestedSessionAsItIs(t *testing.T) {
	s := newProposalScene(t, agentproto.SessionProposalMeta{ServerID: "Build-Box", Agent: agentproto.EngineClaude, Model: "opus-remote", ReasoningEffort: "low"})
	s.waits("build-box · Opus Remote · Low")
	s.press(s.a.tx().SessionProposalStart())
	if got := s.started(); got != `{"choice":null,"proposal_id":"prop-1"}` {
		t.Errorf("started with %s", got)
	}
}

// Nothing on the card is an ID, and nobody can change what already runs.
func TestSuggestedSessionThatIsNotToPick(t *testing.T) {
	for name, tc := range map[string]struct {
		prop agentproto.SessionProposalMeta
		says string
	}{
		"started":          {agentproto.SessionProposalMeta{Status: agentproto.SessionProposalStarted, Agent: agentproto.EngineClaude, Model: "opus-remote", ReasoningEffort: "high", ServerID: deviceTestHostID}, "build-box · Opus Remote · High"},
		"dismissed":        {agentproto.SessionProposalMeta{Status: agentproto.SessionProposalDismissed}, "GPT Shared · Medium"},
		"a copy":           {agentproto.SessionProposalMeta{Context: "fork"}, "GPT Shared · Medium"},
		"unknown computer": {agentproto.SessionProposalMeta{Status: agentproto.SessionProposalStarted, Agent: agentproto.EngineCodex, Model: "gpt-shared", ReasoningEffort: "low", ServerID: devicesLaptopHostID}, "Unnamed device · "},
		"Kong picks":       {agentproto.SessionProposalMeta{DeviceRequirements: &kongproto.DeviceRequirements{Labels: []string{"gpu"}}}, "A device Kong picks: gpu · GPT Shared · Medium"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newProposalScene(t, tc.prop)
			waitTasks(t, s.tt.Tester, tc.says, func() bool { return strings.Contains(strings.Join(s.tt.Texts(), "\n"), tc.says) })
			if texts := strings.Join(s.tt.Texts(), "\n"); strings.Contains(texts, "hostid:") {
				t.Errorf("the card shows an ID: %s", texts)
			}
			_, opens := s.tt.AccessByRole(ui.RolePopUpButton, "Codex")
			if want := name == "Kong picks"; opens != want {
				t.Errorf("there is something to pick: %v, want %v", opens, want)
			}
		})
	}
}
