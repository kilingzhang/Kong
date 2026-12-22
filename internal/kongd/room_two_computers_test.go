//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
	"kong/internal/kongproto"
)

// installedDriver is the recording agent of a computer that says whether it
// has the agent installed, whatever the machine running the test has.
type installedDriver struct {
	*recordingDriver
	agentsvc.BinaryManagerProvider
	installed bool
}

func (d *installedDriver) BinaryStatus(context.Context) (agentproto.ProviderBinaryState, error) {
	return agentproto.ProviderBinaryState{Driver: d.name, Installed: d.installed}, nil
}

// accountDriver is an installedDriver whose agent keeps an account of its own.
type accountDriver struct {
	*installedDriver
	agentsvc.StatusProvider
	signedIn bool
}

func (d *accountDriver) Status(context.Context, agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	return agentproto.ProviderStatusSnapshot{Driver: d.name, Installed: d.installed, Authenticated: d.signedIn}, nil
}

// TestMemberRunsWhatTheOtherComputerHas is Group 12's check between two
// linked servers (docs/specs/hive.md 4.1, 4.9): Codex is only on the other
// computer, so a member can be Codex there and not here, with a model that
// computer lists, on this computer's files.
func TestMemberRunsWhatTheOtherComputerHas(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pair := newAttachedPairRunning(t, ctx, agentproto.EngineCodex)
	pair.runner.agent.RegisterDriver(&installedDriver{recordingDriver: pair.runnerAgent, installed: true})
	agentHere := func(engine string) *recordingDriver {
		return &recordingDriver{name: engine, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: pair.host.agent})}
	}
	pair.host.agent.RegisterDriver(&installedDriver{recordingDriver: agentHere(agentproto.EngineCodex)})
	pair.host.agent.RegisterDriver(agentHere(agentproto.EngineFake))
	pair.runner.agent.RegisterDriver(&installedDriver{recordingDriver: &recordingDriver{
		name: agentproto.EngineAntigravity, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: pair.runner.agent}),
	}})
	// The runner's files come from the test's own mounter, not from what the
	// machine running the test can mount.
	setMount := func(status string) {
		t.Helper()
		h := pair.host.transports.peerHub
		h.mu.RLock()
		defer h.mu.RUnlock()
		for _, p := range h.peers {
			p.mu.Lock()
			if p.caps.card != nil {
				card := *p.caps.card
				card.Capabilities.SupportsAttachedWorkspace = status == kongproto.AttachedWorkspaceStatusReady
				card.Capabilities.AttachedWorkspaceStatus = status
				p.caps.card = &card
			}
			p.mu.Unlock()
		}
	}

	lead, _, err := pair.host.agent.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID: pair.projectID, Title: "Login check", Engine: agentproto.EngineFake,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	open := func(member map[string]string) (json.RawMessage, error) {
		args, _ := json.Marshal(map[string]any{"title": "Check it", "goal": "Check the login", "with": []any{member}})
		return pair.host.sched.Gateway.CallTool(ctx, lead.ID, ctrlmcp.ToolRoomOpen, args)
	}
	there := pair.runnerServerID
	before := len(pair.host.agent.Index().Sessions)
	setMount(kongproto.AttachedWorkspaceStatusReady)
	for _, tc := range []struct {
		member map[string]string
		want   string
	}{
		{map[string]string{"agent": "codex"}, "codex is not installed"},
		{map[string]string{"agent": "antigravity", "computer": there}, "antigravity is not installed"},
		{map[string]string{"agent": "codex", "model": "not-a-model", "computer": there}, "has no model not-a-model"},
	} {
		if _, err := open(tc.member); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%v gives %v, want %q", tc.member, err, tc.want)
		}
	}
	setMount(kongproto.AttachedWorkspaceStatusFSKitDisabled)
	if _, err := open(map[string]string{"agent": "codex", "computer": there}); err == nil || !strings.Contains(err.Error(), "Set Up") {
		t.Fatalf("a computer that cannot open the files gives %v", err)
	}
	if got := len(pair.host.agent.Index().Sessions); got != before {
		t.Fatalf("refused hives left %d sessions behind", got-before)
	}

	setMount(kongproto.AttachedWorkspaceStatusReady)
	raw, err := open(map[string]string{"agent": "codex", "model": "fake-gpt-5", "computer": there})
	if err != nil {
		t.Fatalf("room_open: %v", err)
	}
	id := regexp.MustCompile(`room-[0-9]+-[0-9]+`).FindString(string(raw))
	hive, ok := pair.host.sched.Room.Room(id)
	if !ok || len(hive.Members) != 2 {
		t.Fatalf("hive %s: %+v", raw, hive)
	}
	mem := hive.Members[1]
	if mem.Computer != there || mem.Agent != agentproto.EngineCodex {
		t.Fatalf("member %+v", mem)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		d, _ := pair.host.sched.Room.Delta(id, 0, 0)
		for _, r := range d.Records {
			b, _ := json.Marshal(r)
			t.Logf("record %s", b)
		}
		pair.runnerAgent.mu.Lock()
		defer pair.runnerAgent.mu.Unlock()
		for _, turn := range pair.runnerAgent.turns {
			t.Logf("the runner's agent was asked, on model %q: %s\n%s", turn.Model, turn.Prompt, strings.Join(turn.UserTurnContext, "\n"))
		}
	})
	if apiErr := callRPCJSON(t, pair.host, "agent.room.say", map[string]any{"room_id": id, "to": mem.Name, "text": "Start with the logs"}, nil); apiErr != nil {
		t.Fatalf("agent.room.say: %v", apiErr)
	}
	eventually(t, "the member to read the message on the other computer", func() bool {
		pair.runnerAgent.mu.Lock()
		defer pair.runnerAgent.mu.Unlock()
		for _, turn := range pair.runnerAgent.turns {
			if turn.Model == "fake-gpt-5" && strings.Contains(turn.Prompt+strings.Join(turn.UserTurnContext, "\n"), "Start with the logs") {
				return true
			}
		}
		return false
	})
	pair.requireMounted(t, mem.SessionID)
}
