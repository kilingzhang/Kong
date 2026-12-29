//go:build !ios && !android

package kongd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/agentsvc/fake"
	"kong/internal/agentsvc/flow"
)

// TestAWorkflowOfABotOnThisComputer: on a whole server a bot has a Workflow run
// for its user. The chats of its nodes are the bot's work, with its rules and
// its mode and without the tools with which its helpers speak to the user. The
// bot tells what the run asks, passes the answer on, and tells how it ended
// (docs/specs/workflows.md 7).
func TestAWorkflowOfABotOnThisComputer(t *testing.T) {
	agent := &hiveAgent{emits: map[string]func(agentproto.SessionEvent){}}
	b := newFlowBench(t, func(hs *homeServer) {
		hs.engine = &recordingDriver{name: agentproto.EngineCodex, Driver: fake.NewDriverWithOptions(fake.Options{ComplianceMode: true, Service: hs.agent})}
		agent.recordingDriver = hs.engine
		hs.agent.RegisterDriver(agent)
	})
	name, engine, mode := "Scout", agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.3-codex", "medium", ""), agentproto.RuntimeModeWorkspaceWrite
	bot, err := b.hs.agent.UpsertBot(b.ctx, agentproto.BotUpsertInput{Name: &name, Profile: &engine, RuntimeMode: &mode, CheckIn: &agentproto.BotCheckIn{Off: true}})
	if err != nil {
		t.Fatal(err)
	}
	chat := bot.ChatSessionID
	eventually(t, "the bot to be ready", func() bool { return b.hs.idle(chat) })
	rules, err := filepath.Glob(filepath.Join(b.hs.dir, "*", bot.ID, agentproto.BotFileAgents))
	if err != nil || len(rules) != 1 {
		t.Fatalf("AGENTS.md of the bot: %v, %v", rules, err)
	}
	if err := os.WriteFile(rules[0], []byte("Never push on a Friday."), 0o600); err != nil {
		t.Fatal(err)
	}
	// In every turn the bot does one thing with its tools, and the test ends it.
	b.hs.engine.setHold(true)
	inTurn := func(text string, args map[string]any) (map[string]any, error) {
		t.Helper()
		n := len(b.toldTo(chat))
		callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{"session_id": chat, "prompt": text, "skip_translation": true}, nil)
		b.turnsOf(chat, n+1)
		defer func() {
			agent.end(chat, "completed")
			eventually(t, "the bot's turn to end", func() bool { return b.hs.idle(chat) })
		}()
		return b.hs.call(t, b.ctx, chat, ctrlmcp.ToolBotWork, args)
	}
	// hears waits until the bot was woken with the run's news, and ends the turn.
	hears := func(wants ...string) {
		t.Helper()
		told := ""
		eventually(t, "the bot to hear "+wants[0], func() bool {
			all := b.toldTo(chat)
			told = all[len(all)-1]
			return strings.Contains(told, wants[0]) && b.hs.agent.HasActiveTurn(chat)
		})
		for _, want := range wants {
			if !strings.Contains(told, want) {
				t.Fatalf("the bot was not told %q:\n%s", want, told)
			}
		}
		agent.end(chat, "completed")
		eventually(t, "the bot's turn to end", func() bool { return b.hs.idle(chat) })
	}

	b.seen = b.turns() + 1
	out, err := inTurn("The title has a typo, please have it fixed.", map[string]any{"action": "start", "workflow": "Small fix", "about": "Title", "task": "Fix the typo in the title.", "project": "Game"})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := out["id"].(string)
	f := b.run(id)
	if f.Owner != (agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: bot.ID, Title: "Scout"}) || !f.Worktree || f.Project == nil || f.Project.ID != b.projectID || !strings.Contains(f.Wanted, "please have it fixed") {
		t.Fatalf("the run: %+v on %q, project %+v", f.Owner, f.Wanted, f.Project)
	}
	builder := b.working(id, "build", 1)
	sess, _, _ := b.hs.agent.FindSession(builder)
	if sess.BotID != bot.ID || sess.Helper != nil || sess.Lineage.Kind != agentproto.LineageKindFlowNode || sess.Lineage.SpawnedBySessionID != chat || sess.WorktreePath != f.Folder {
		t.Fatalf("the node's chat: %+v", sess)
	}
	if sess.RuntimeMode != mode || sess.EffectiveUserSelection().Model != "gpt-5.3-codex" || !sess.IsBotWork() {
		t.Errorf("it works as %q on %q, the bot's work: %v", sess.RuntimeMode, sess.EffectiveUserSelection().Model, sess.IsBotWork())
	}
	if _, brief := b.lastTurnOf(builder); !strings.Contains(brief, "Fix the typo in the title.") || !strings.Contains(brief, "Never push on a Friday.") || strings.Contains(brief, "Your answer goes") {
		t.Errorf("it is told:\n%s", brief)
	}
	tools := func(sessionID string) []string {
		t.Helper()
		sess, _, _ := b.hs.agent.FindSession(sessionID)
		var names []string
		for _, tool := range b.hs.sched.Gateway.VisibleTools(&sess) {
			names = append(names, tool.Name)
		}
		return names
	}
	if has := tools(builder); !slices.Contains(has, agentproto.CtrlMCPToolFlow) || slices.Contains(has, ctrlmcp.ToolBotSay) || slices.Contains(has, ctrlmcp.ToolBotProgress) || slices.Contains(has, ctrlmcp.ToolBotKeep) {
		t.Errorf("the node's chat has the tools %q", has)
	}
	if has := b.hs.agent.BotHelpers(bot.ID); len(has) != 0 {
		t.Errorf("it counts as a helper: %+v", has)
	}

	// A stricter mode of the bot counts for the chat at once, a looser never.
	setMode := func(mode string) {
		t.Helper()
		if _, err := b.hs.agent.UpsertBot(b.ctx, agentproto.BotUpsertInput{ID: bot.ID, RuntimeMode: &mode}); err != nil {
			t.Fatal(err)
		}
	}
	modeOf := func() string { sess, _, _ := b.hs.agent.FindSession(builder); return sess.RuntimeMode }
	setMode(agentproto.RuntimeModeFullAccess)
	if got := modeOf(); got != mode {
		t.Errorf("the bot may do all, its run works as %q", got)
	}
	setMode(agentproto.RuntimeModeReadOnly)
	if got := modeOf(); got != agentproto.RuntimeModeReadOnly {
		t.Errorf("the bot only reads, its run works as %q", got)
	}
	setMode(mode)

	// The node is done and the run asks: the bot tells the user, and passes on
	// what they say.
	if err := os.WriteFile(filepath.Join(f.Folder, "title.txt"), []byte("Title\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.must(builder, map[string]any{"action": "done", "text": "Fixed the typo in title.txt.", "short": "The title is right."})
	agent.end(builder, "completed")
	hears(`waits for the user at "You accept"`, "Is this what you wanted?", "The title is right.", "Build: Fixed the typo in title.txt.", "exit is one of: ok, no")
	if out, err = inTurn("No, the subtitle has one too", map[string]any{"action": "answer", "id": id, "exit": "no"}); err != nil || out["ok"] != true {
		t.Fatalf("the answer: %v, %v", out, err)
	}
	b.seen = 0
	if again := b.working(id, "build", 2); again != builder {
		t.Fatalf("the second round is done by %s, not %s", again, builder)
	}
	eventually(t, "the second round to be told", func() bool { return len(b.toldTo(builder)) == 2 })
	if _, brief := b.lastTurnOf(builder); !strings.Contains(brief, "No, the subtitle has one too") {
		t.Fatalf("the second round is not told what the user said:\n%s", brief)
	}

	// The user ends it by the bot, which needs no news of that.
	n := len(b.toldTo(chat))
	if _, err = inTurn("Leave it, stop that", map[string]any{"action": "stop", "id": id}); err != nil {
		t.Fatal(err)
	}
	if f = b.run(id); f.State != agentproto.FlowOver || f.EndedHow != agentproto.FlowStopped {
		t.Fatalf("stopped it is %s %q", f.State, f.EndedHow)
	}
	eventually(t, "the node's chat to stop", func() bool { return !b.hs.agent.HasActiveTurn(builder) })

	// A helper starts one with the flow tool: it is the bot's all the same,
	// without the user's words, but not with a yes ahead in their name.
	if out, err = inTurn("Look after the title", map[string]any{"action": "start", "about": "Titles", "task": "Keep the titles right.", "project": "Game"}); err != nil {
		t.Fatal(err)
	}
	helper, _ := out["id"].(string)
	eventually(t, "the helper to work", func() bool { return b.hs.agent.HasActiveTurn(helper) })
	start := map[string]any{"action": "start", "workflow": flow.BuiltInSmallFix, "wanted": "Fix the subtitle.", "yes": []string{"merge"}}
	b.refused(helper, "only the person can", start)
	delete(start, "yes")
	theirs := b.run(b.must(helper, start).Run)
	if theirs.Owner != (agentproto.FlowOwner{Kind: agentproto.FlowOwnerBot, ID: bot.ID, Title: "Scout"}) {
		t.Errorf("the run of a helper belongs to %+v", theirs.Owner)
	}
	if read := b.must(helper, map[string]any{"action": "read"}); read.Run != theirs.ID {
		t.Errorf("the helper reads %s", read.raw)
	}
	if got := len(b.toldTo(chat)); got != n+2 {
		t.Errorf("the bot had %d turns, want the user's two: %q", got-n, b.toldTo(chat)[n:])
	}
}
