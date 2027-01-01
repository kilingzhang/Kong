//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"kong/internal/agentproto"
)

// proposed has a chat of Codex propose another one, and returns both.
func proposed(t *testing.T, svc *Service, args string) (caller agentproto.Session, proposalID string) {
	t.Helper()
	proj, _, err := svc.AddProject("Demo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller, _, err = svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Engine: agentproto.EngineCodex, Model: "gpt-own", ReasoningEffort: "high", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := svc.HandleSessionStartMCP(t.Context(), caller.ID, json.RawMessage(args))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		ProposalID string `json:"proposal_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ProposalID == "" {
		t.Fatalf("no proposal in %s", raw)
	}
	return caller, out.ProposalID
}

func proposalService(t *testing.T) *Service {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	svc.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.EngineCodex})
	return svc
}

const proposeWork = `{"proposal":true,"title":"Fix it","prompt":"Fix the test"}`

// Started as proposed, the card keeps saying what the chat runs with, also
// after the chat that proposed it changes its own agent.
func TestAStartedProposalSaysWhatItRunsWith(t *testing.T) {
	svc := proposalService(t)
	_, id := proposed(t, svc, proposeWork)
	meta, made, err := svc.StartSessionProposal(t.Context(), id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Agent != agentproto.EngineCodex || meta.Model != "gpt-own" || meta.ReasoningEffort != "high" {
		t.Errorf("the card says %q %q %q", meta.Agent, meta.Model, meta.ReasoningEffort)
	}
	if sel := made.EffectiveUserSelection(); sel.Model != "gpt-own" || sel.Effort != "high" {
		t.Errorf("the chat runs %+v", sel)
	}
}

// What the person picks on the card is what runs, and nothing of the chat that
// proposed it fills in what they left to the agent.
func TestAPersonPicksWhoAProposalRunsWith(t *testing.T) {
	svc := proposalService(t)
	_, id := proposed(t, svc, proposeWork)
	meta, made, err := svc.StartSessionProposal(t.Context(), id, &agentproto.SessionProposalChoice{
		Agent: agentproto.EngineCodex, ReasoningEffort: "low", ServiceTier: agentproto.ServiceTierFast,
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Model != "" || meta.ReasoningEffort != "low" {
		t.Errorf("the card says %q %q", meta.Model, meta.ReasoningEffort)
	}
	if sel := made.EffectiveUserSelection(); sel.Model == "gpt-own" || sel.Effort != "low" || sel.ServiceTier != agentproto.ServiceTierFast {
		t.Errorf("the chat runs %+v", sel)
	}
}

func TestAPersonPicksWhereAProposalRuns(t *testing.T) {
	svc := proposalService(t)
	var sent sessionStartMCPInput
	svc.SetSessionDirectory(SessionDirectory{
		Self:      "here",
		Computers: func() []SessionComputer { return []SessionComputer{{HostID: "pc", Name: "PC", Online: true}} },
		Call: func(_ context.Context, _ string, in agentproto.SessionToolInput) (json.RawMessage, error) {
			return json.RawMessage(`{"session_id":"there"}`), json.Unmarshal(in.Args, &sent)
		},
	})
	_, id := proposed(t, svc, proposeWork)
	meta, made, err := svc.StartSessionProposal(t.Context(), id, &agentproto.SessionProposalChoice{Agent: agentproto.EngineClaude, Model: "opus", ServerID: "pc"})
	if err != nil {
		t.Fatal(err)
	}
	if made.ID != "there" || meta.ServerID != "pc" || meta.Agent != agentproto.EngineClaude {
		t.Errorf("made %q, and the card says %q on %q", made.ID, meta.Agent, meta.ServerID)
	}
	if sent.Agent != agentproto.EngineClaude || sent.Model != "opus" || sent.AgentBy != startedByPerson {
		t.Errorf("the other computer was asked for %+v", sent)
	}
}

func TestACopyKeepsItsAgent(t *testing.T) {
	svc := proposalService(t)
	_, id := proposed(t, svc, `{"proposal":true,"title":"Go on","prompt":"Go on","context":"fork"}`)
	if _, _, err := svc.StartSessionProposal(t.Context(), id, &agentproto.SessionProposalChoice{Agent: agentproto.EngineClaude}); !errors.Is(err, errCopyKeepsAgent) {
		t.Errorf("a copy with another agent answers %v", err)
	}
	if meta, _ := svc.LookupSessionProposal(id); meta.Status != agentproto.SessionProposalPending || meta.Agent != "" {
		t.Errorf("a refused choice changed the proposal to %+v", meta)
	}
}

// Only Kong says what a person picked, never the agent that calls the tool.
func TestAnAgentCannotSayThePersonPicked(t *testing.T) {
	svc := proposalService(t)
	caller, _ := proposed(t, svc, proposeWork)
	raw, err := svc.HandleSessionStartMCP(t.Context(), caller.ID, json.RawMessage(`{"prompt":"go","agent_picked":true}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(raw, &out)
	if made, _, ok := svc.FindSession(out.SessionID); !ok || made.EffectiveUserSelection().Model != "gpt-own" {
		t.Errorf("the chat runs %+v", made.EffectiveUserSelection())
	}
}
