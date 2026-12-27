//go:build !ios && !android

package kongd

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/ctrlmcp"
)

// TestABotWorksWithTasks: a Bot makes a task, writes to it, and starts a helper
// and a hive for it. The task shows all of that, though the chat list does not.
func TestABotWorksWithTasks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	hands := newHiveHands()
	b := &issueBench{chatHomePair: newChatHomePair(t, ctx, hands.on), t: t, ctx: ctx}
	name, engine, mode := "Scout", agentproto.NewUserSelectionProfile(agentproto.EngineFake, "", "", ""), agentproto.RuntimeModeWorkspaceWrite
	bot, err := b.chat.agent.UpsertBot(ctx, agentproto.BotUpsertInput{Name: &name, Profile: &engine, RuntimeMode: &mode})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot to be ready", func() bool { return b.chat.idle(bot.ChatSessionID) })
	if _, err := b.project.agent.SetBotComputerAccess(agentproto.BotsFree); err != nil {
		t.Fatal(err)
	}
	isBot := func(by agentproto.IssueAuthor) bool {
		return by.Kind == agentproto.IssueByBot && by.ID == bot.ID && by.Name == "Scout"
	}

	made := b.mustTask(b.chat, bot.ChatSessionID, map[string]any{"action": "create", "title": "Write the three files"})
	ref, ok := agentproto.ParseIssueURI(made.Address)
	if !ok || ref.Device != b.chat.hostID {
		t.Fatalf("made %+v", made)
	}
	if is := b.issue(b.chat, ref.ID); !isBot(is.By) {
		t.Fatalf("made by %+v", is.By)
	}
	b.mustTask(b.chat, bot.ChatSessionID, map[string]any{"action": "comment", "task": made.Task, "text": "The user asked for it this morning."})
	if all := b.issue(b.chat, ref.ID).Comments; len(all) != 1 || !isBot(all[0].By) {
		t.Fatalf("comments %+v", all)
	}
	if found := b.mustTask(b.chat, bot.ChatSessionID, map[string]any{"action": "find", "text": "three files"}); len(found.Tasks) != 1 || found.Tasks[0].Task != made.Task {
		t.Fatalf("found %s", found.raw)
	}

	// A helper it starts works on the task that its job names.
	out, err := b.chat.call(t, ctx, bot.ChatSessionID, ctrlmcp.ToolBotWork, map[string]any{
		"action": "start", "about": "Look around", "task": "Look around for " + made.Address, "project": b.projectID, "computer": b.chat.hostID,
	})
	if err != nil {
		t.Fatal(err)
	}
	work, _ := out["id"].(string)
	b.link(b.chat, ref.ID, work, "the task to link the chat", func(l agentproto.ResourceLink) bool { return l.Relation == agentproto.RelationWorksOn })
	if sess := b.session(t, work); sess.BotID != bot.ID || sess.Issue == nil || !sess.Issue.Is(ref) {
		t.Fatalf("the chat is of %q and works on %+v", sess.BotID, sess.Issue)
	}

	// So does a hive, whose goal names it.
	open := func() agentproto.Resource {
		t.Helper()
		out, err := b.chat.call(t, ctx, bot.ChatSessionID, ctrlmcp.ToolRoomOpen, map[string]any{
			"title": "Build it", "goal": "Build it, for " + made.Address, "project_id": b.projectID, "with": []any{
				map[string]any{"agent": "codex", "name": "Ada"},
				map[string]any{"agent": "codex", "name": "Bo", "computer": b.chat.hostID},
			}})
		if err != nil {
			t.Fatal(err)
		}
		id, _ := out["room_id"].(string)
		return agentproto.Resource{Kind: agentproto.ResourceHive, Device: b.project.hostID, ID: id}
	}
	of := func(hive agentproto.Resource) (link agentproto.ResourceLink, ok bool) {
		links := b.issue(b.chat, ref.ID).Links
		i := slices.IndexFunc(links, func(l agentproto.ResourceLink) bool { return l.Key() == hive.Key() })
		if i < 0 {
			return link, false
		}
		return links[i], true
	}
	conclusions := func() (out []agentproto.IssueCommentView) {
		for _, c := range b.issue(b.chat, ref.ID).Comments {
			if strings.Contains(c.Text, "It is all there") {
				out = append(out, c)
			}
		}
		return out
	}
	hive := open()
	eventually(t, "the task to link the hive", func() bool {
		l, ok := of(hive)
		return ok && l.Relation == agentproto.RelationWorksOn && l.Title == "Build it"
	})
	waitForCondition(t, 60*time.Second, "what came of the hive", func() bool {
		l, _ := of(hive)
		return l.State == agentproto.SeenIdle && len(conclusions()) > 0
	})
	if all := conclusions(); len(all) != 1 || all[0].By.Kind != agentproto.IssueBySession || all[0].By.Name != "Ada" || all[0].By.Device != b.project.hostID {
		t.Errorf("the conclusion stands there as %+v", all)
	}
	b.project.agent.LookForCode()
	eventually(t, "the files of every member", func() bool {
		var files []string
		for _, l := range b.issue(b.chat, ref.ID).Links {
			if l.Kind == agentproto.ResourceCommit {
				files = append(files, l.Files...)
			}
		}
		slices.Sort(files)
		return slices.Equal(slices.Compact(files), []string{"one.txt", "three.txt", "two.txt"})
	})

	// The user takes it off the task, and it stays off.
	b.change(b.chat, ref.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{Resource: &hive}})
	b.project.agent.HiveChanged(hive.ID)
	b.restart(t, ctx, &b.project)
	b.project.agent.HiveChanged(hive.ID)
	time.Sleep(500 * time.Millisecond)
	if l, ok := of(hive); ok {
		t.Errorf("the hive is back on the task: %+v", l)
	}
}
