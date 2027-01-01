//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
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

func (d *installedDriver) ConfigureBinary(ctx context.Context, _ agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	return d.BinaryStatus(ctx)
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
	p := newChatHomePair(t, ctx)
	agent := func(hs *homeServer, engine string, installed bool) *recordingDriver {
		d := &recordingDriver{name: engine, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: hs.agent})}
		hs.agent.RegisterDriver(&installedDriver{recordingDriver: d, installed: installed})
		return d
	}
	codex := agent(p.chat, agentproto.EngineCodex, true)
	agent(p.chat, agentproto.EngineAntigravity, false)
	agent(p.project, agentproto.EngineCodex, false)
	lead := p.local(t, "Login check", agentproto.RuntimeModeWorkspaceWrite)
	open := func(member map[string]string) (json.RawMessage, error) {
		args, _ := json.Marshal(map[string]any{"title": "Check it", "goal": "Check the login", "with": []any{member}})
		return p.project.sched.Gateway.CallTool(ctx, lead.ID, ctrlmcp.ToolRoomOpen, args)
	}
	there := p.chat.hostID
	setPeerMounts(p.project.Server, kongproto.AttachedWorkspaceStatusReady)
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
	setPeerMounts(p.project.Server, kongproto.AttachedWorkspaceStatusFSKitDisabled)
	if _, err := open(map[string]string{"agent": "codex", "computer": there}); err == nil || !strings.Contains(err.Error(), "Set Up") {
		t.Fatalf("a computer that cannot open the files gives %v", err)
	}
	if here, there := len(p.project.agent.Index().Sessions), len(p.chat.agent.Index().Sessions); here != 1 || there != 0 {
		t.Fatalf("refused hives left chats behind: %d here, %d there", here, there)
	}

	setPeerMounts(p.project.Server, kongproto.AttachedWorkspaceStatusReady)
	raw, err := open(map[string]string{"agent": "codex", "model": "fake-gpt-5", "computer": there})
	if err != nil {
		t.Fatalf("room_open: %v", err)
	}
	hive := p.project.hive(t, p.projectID)
	if len(hive.Members) != 2 || !strings.Contains(string(raw), hive.ID) {
		t.Fatalf("hive %s: %+v", raw, hive)
	}
	mem := hive.Members[1]
	if mem.Computer != there || mem.Agent != agentproto.EngineCodex {
		t.Fatalf("member %+v", mem)
	}
	callInto(t, ctx, p.project.rpc, "agent.room.say", map[string]any{"room_id": hive.ID, "to": mem.Name, "text": "Start with the logs"}, nil)
	eventually(t, "the member to read the message on the other computer", func() bool {
		codex.mu.Lock()
		defer codex.mu.Unlock()
		for _, turn := range codex.turns {
			if turn.Model == "fake-gpt-5" && strings.Contains(turn.Prompt+strings.Join(turn.UserTurnContext, "\n"), "Start with the logs") {
				return true
			}
		}
		return false
	})
	if !p.mounted(mem.SessionID) {
		t.Fatal("the member works without the project's folder")
	}
}
