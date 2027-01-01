//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// openedChat makes a chat that has answered once.
func openedChat(t *testing.T, svc *Service, project string, change func(*agentproto.Session)) string {
	t.Helper()
	sess, _, err := svc.CreateSession(project, "Chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.store.UpdateSession(sess.ID, func(s *agentproto.Session) {
		s.MessageCount = 2
		if change != nil {
			change(s)
		}
	}); err != nil {
		t.Fatal(err)
	}
	return sess.ID
}

func isSettled(t *testing.T, svc *Service, id string) bool {
	t.Helper()
	sess, _, ok := svc.store.FindSession(id)
	if !ok {
		t.Fatalf("the chat %s is gone", id)
	}
	return sess.SettledAt != nil
}

// A helper settles once nothing of it is open, and nothing else does.
func TestHelpersPutThemselvesAway(t *testing.T) {
	svc, _, project := newLifecycleService(t)
	lead := openedChat(t, svc, project.ID, nil)
	helper := func(change func(*agentproto.Session)) func(*agentproto.Session) {
		return func(s *agentproto.Session) {
			s.Lineage.SpawnedBySessionID, s.Lineage.ReportsBack = lead, true
			if change != nil {
				change(s)
			}
		}
	}
	now := time.Now().UnixMilli()
	for _, tc := range []struct {
		name   string
		change func(*agentproto.Session)
		goes   bool
	}{
		{"it is done", helper(nil), true},
		{"it failed", helper(func(s *agentproto.Session) { s.Status, s.LastError, s.MessageCount = "error", "no key", 0 }), true},
		{"it was stopped", helper(func(s *agentproto.Session) { s.Status = "interrupted" }), true},
		{"it has unread words", helper(func(s *agentproto.Session) { s.HasUnread = true }), true},
		{"it was in a hive that ended", func(s *agentproto.Session) {
			s.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember, SpawnedBySessionID: lead}
		}, true},
		{"its opener is gone", helper(func(s *agentproto.Session) { s.Lineage.SpawnedBySessionID = "gone" }), true},
		{"work of a Bot", func(s *agentproto.Session) { s.BotID = "bot-1" }, true},

		{"it works", helper(func(s *agentproto.Session) { s.Status = "running" }), false},
		{"its opener was not told yet", helper(func(s *agentproto.Session) { s.Lineage.WakeParentSessionID = lead }), false},
		{"it has not begun", helper(func(s *agentproto.Session) { s.MessageCount = 0 }), false},
		{"it waits for an answer", helper(func(s *agentproto.Session) { s.AwaitingInput = true }), false},
		{"it waits for a limit to end", helper(func(s *agentproto.Session) { s.UsageLimitRecovery = &agentproto.UsageLimitRecoveryState{} }), false},
		{"it waits for its folder", helper(func(s *agentproto.Session) { s.FolderWait = &agentproto.FolderWait{} }), false},
		{"it is in a hive", func(s *agentproto.Session) {
			s.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindRoomMember, SpawnedBySessionID: lead}
			s.Schedulers.Room = &agentproto.RoomBinding{}
		}, false},
		{"its run goes on elsewhere", func(s *agentproto.Session) {
			s.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindFlowNode, SpawnedBySessionID: lead}
			s.Schedulers.Flow = &agentproto.FlowSeat{Home: "studio", Flow: "f", Node: "n"}
		}, false},
		{"its run elsewhere is over", func(s *agentproto.Session) {
			s.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindFlowNode, SpawnedBySessionID: lead}
			s.Schedulers.Flow = &agentproto.FlowSeat{Home: "studio", Flow: "f", Node: "n", Over: true}
		}, true},
		{"the user has it in the list", helper(func(s *agentproto.Session) { s.ShowInSessions = true }), false},
		{"the user pinned it", helper(func(s *agentproto.Session) { s.PinnedAt = &now }), false},
		{"nobody waits for it", func(s *agentproto.Session) { s.Lineage.SpawnedBySessionID = lead }, false},
		{"a schedule opened it", func(s *agentproto.Session) { s.ScheduledTaskID = "t" }, false},
		{"the user opened it", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := openedChat(t, svc, project.ID, tc.change)
			svc.sweepHelpers()
			if got := isSettled(t, svc, id); got != tc.goes {
				t.Fatalf("settled = %v, want %v", got, tc.goes)
			}
		})
	}

	// One that asks another chat, or is asked by one, waits.
	asker, asked := openedChat(t, svc, project.ID, helper(nil)), openedChat(t, svc, project.ID, nil)
	sess, _, _ := svc.store.FindSession(asker)
	ask, err := svc.beginAskFor(context.Background(), sess)
	if err != nil {
		t.Fatal(err)
	}
	svc.askTo(ask.ID, asked, "Chat")
	svc.sweepHelpers()
	if isSettled(t, svc, asker) {
		t.Fatal("a helper that waits for another chat was put away")
	}
	svc.withdrawAsks(asker, asked)
	svc.sweepHelpers()
	if !isSettled(t, svc, asker) {
		t.Fatal("a helper that took its question back stays open")
	}
}

// It happens by itself once the service was told to, and not while closing.
func TestHelpersGoOnTheirOwn(t *testing.T) {
	grace := sessionWakeRestartGrace
	sessionWakeRestartGrace = 0
	t.Cleanup(func() { sessionWakeRestartGrace = grace })
	svc, _, project := newLifecycleService(t)
	svc.StartPuttingAway()
	id := openedChat(t, svc, project.ID, func(s *agentproto.Session) {
		s.Lineage.SpawnedBySessionID, s.Lineage.ReportsBack = "lead", true
	})
	svc.notifyIndexChanged(svc.store.Snapshot())
	for deadline := time.Now().Add(10 * time.Second); !isSettled(t, svc, id); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the helper stays open")
		}
	}
	svc.closeHelperSweep()
	svc.sweepHelpersSoon()
	if svc.archiveSweep.helpers.timer != nil {
		t.Fatal("a service that closes looks for helpers")
	}
}

// Writing in a helper, or asking for it, gives it a row until it is settled. The
// user who opens it again gets it back in the list.
func TestAHelperTheUserMakesTheirOwn(t *testing.T) {
	svc, _, project := newLifecycleService(t)
	mine := func(id string) bool {
		t.Helper()
		sess, _, _ := svc.store.FindSession(id)
		return agentproto.InUserList(&sess)
	}
	opened := func() string {
		return openedChat(t, svc, project.ID, func(s *agentproto.Session) {
			s.Lineage.SpawnedBySessionID, s.Lineage.ReportsBack = "lead", true
		})
	}
	for name, take := range map[string]func(id string) error{
		"writes": func(id string) error { svc.NoteUserWrote(id, "Go on with the table."); return nil },
		"pins":   func(id string) error { _, _, err := svc.SetSessionPinned(id, true); return err },
		"asks":   func(id string) error { _, _, err := svc.SetSessionShowInSessions(id, true); return err },
		"opens again": func(id string) error {
			if _, _, err := svc.SetSessionsSettled([]string{id}, true); err != nil {
				return err
			}
			_, _, err := svc.SetSessionsSettled([]string{id}, false)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			id := opened()
			if mine(id) {
				t.Fatal("a helper has a row")
			}
			if err := take(id); err != nil {
				t.Fatal(err)
			}
			svc.sweepHelpers()
			if !mine(id) || isSettled(t, svc, id) {
				t.Fatal("it is not in the user's list")
			}
			if _, _, err := svc.SetSessionsSettled([]string{id}, true); err != nil || mine(id) {
				t.Fatalf("it is a row after the user was done with it: %v", err)
			}
		})
	}

	id := opened()
	svc.NoteUserWrote(id, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionMessage, Body: "Go on."}))
	if mine(id) {
		t.Fatal("a message of an agent took the chat into the user's list")
	}
	if _, _, err := svc.SetSessionShowInSessions(id, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.SetSessionShowInSessions(id, false); err != nil || mine(id) {
		t.Fatalf("it stays in the list: %v", err)
	}
	own := openedChat(t, svc, project.ID, nil)
	if _, _, err := svc.SetSessionShowInSessions(own, false); err == nil || !mine(own) {
		t.Fatal("a chat of the user's own left the list")
	}
}

// Changes that are merged nowhere keep a helper open, wherever they are.
func TestAHelperKeepsWorkThatIsMergedNowhere(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(dir, name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(root, "init", "-q", "-b", "main")
	write(root, "first")
	run(root, "add", ".")
	run(root, "commit", "-qm", "first")
	run(root, "remote", "add", "origin", root)
	tree := func(name string) string {
		dir := filepath.Join(t.TempDir(), name)
		run(root, "worktree", "add", "-q", "-b", name, dir, "main")
		run(root, "config", "branch."+name+".kong-base", "main")
		return dir
	}
	commit := func(dir, name string) {
		write(dir, name)
		run(dir, "add", ".")
		run(dir, "commit", "-qm", name)
	}
	check := func(what, dir string, want bool) {
		t.Helper()
		if got, err := checkoutUnmerged(ctx, dir); got != want || err != nil {
			t.Errorf("%s: unmerged = %v, %v, want %v", what, got, err, want)
		}
	}

	fresh := tree("fresh")
	check("nothing was changed", fresh, false)
	write(fresh, "new")
	check("a new file", fresh, true)

	done := tree("done")
	commit(done, "done")
	check("a commit of its own", done, true)
	run(done, "update-ref", "refs/remotes/origin/done", "HEAD")
	check("a commit pushed to its own branch", done, true)
	run(root, "merge", "-q", "--no-edit", "done")
	check("a merged commit", done, false)

	picked := tree("picked")
	commit(picked, "picked")
	commit(root, "between")
	run(root, "cherry-pick", "picked")
	check("a commit that was picked", picked, false)
	commit(picked, "later")
	check("one more after it", picked, true)

	loose := tree("loose")
	run(loose, "checkout", "-q", "--detach")
	check("no branch, no commits", loose, false)
	commit(loose, "loose")
	check("a commit on no branch", loose, true)
	check("a folder that is gone", filepath.Join(root, "gone"), false)

	svc, _, project := newLifecycleService(t)
	helper := func(dir string) string {
		return openedChat(t, svc, project.ID, func(s *agentproto.Session) {
			s.Lineage.SpawnedBySessionID, s.Lineage.ReportsBack, s.WorktreePath = "lead", true, dir
		})
	}
	holds, merged := helper(picked), helper(done)
	svc.sweepHelpers()
	if isSettled(t, svc, holds) || !isSettled(t, svc, merged) {
		t.Fatalf("settled with work of its own: %v, with all merged: %v", isSettled(t, svc, holds), isSettled(t, svc, merged))
	}
	run(root, "cherry-pick", "picked")
	at := time.Now().Add(2 * helperFolderRecheck)
	svc.now = func() time.Time { return at }
	svc.sweepHelpers()
	if !isSettled(t, svc, holds) {
		t.Fatal("it stays open after its work was merged")
	}
	// In the folder of a chat of the user, the work is that one's.
	openedChat(t, svc, project.ID, func(s *agentproto.Session) { s.WorktreePath = fresh })
	guest := helper(fresh)
	svc.sweepHelpers()
	if !isSettled(t, svc, guest) {
		t.Fatal("a guest in the user's folder stays open")
	}
}

type roomsAPI = Rooms

// oldHives are the hives of a computer from before Kong noted the chat of the
// hive on its members.
type oldHives struct {
	roomsAPI
	rooms []agentproto.Room
}

func (h oldHives) Rooms(string) ([]agentproto.Room, error) { return h.rooms, nil }

func TestMembersOfOldHivesFindTheirChat(t *testing.T) {
	svc, _, project := newLifecycleService(t)
	member := func(s *agentproto.Session) { s.Lineage.Kind = agentproto.LineageKindRoomMember }
	home, lyra, own := openedChat(t, svc, project.ID, member), openedChat(t, svc, project.ID, member), openedChat(t, svc, project.ID, nil)
	svc.SetRooms(oldHives{rooms: []agentproto.Room{
		{ID: "r1", Home: home, Members: []agentproto.RoomMember{{ID: "m1", SessionID: home}, {ID: "m2", SessionID: lyra}, {ID: "m3", SessionID: own}, {ID: "m4", SessionID: "on-another-computer"}}},
		{ID: "r2", Home: "gone", Members: []agentproto.RoomMember{{ID: "m2", SessionID: own}}},
	}})
	svc.sweepHelpers()
	for id, want := range map[string]string{home: "", lyra: home, own: ""} {
		if sess, _, _ := svc.store.FindSession(id); sess.Lineage.SpawnedBySessionID != want {
			t.Errorf("%s works for %q, want %q", id, sess.Lineage.SpawnedBySessionID, want)
		}
	}
}

// Chats that agents opened before Kong noted who waits for them are told apart
// by their first message, once.
func TestOldHelpersAreNoted(t *testing.T) {
	svc, _, project := newLifecycleService(t)
	opened := func(text string) string {
		id := openedChat(t, svc, project.ID, func(s *agentproto.Session) {
			s.Lineage.SpawnedBySessionID = "lead"
			s.UserSelection = agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "", "", "")
		})
		svc.saveLocalHistory(LocalHistoryNamespaceClaude, id, PersistedSessionHistory{SessionID: id, Turns: []agentproto.HydrateTurn{{
			TurnID: "turn-1", Status: "completed", Items: []agentproto.TurnItem{{ID: "i1", Kind: "user", Text: text}, {ID: "i2", Kind: "assistant", Text: "Done."}},
		}}})
		return id
	}
	event := func(ref string) string {
		return agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionHandoff, SourceSessionID: "lead", Ref: ref, Body: "Count the files."})
	}
	waits, sent, wrote := opened(event("ask-1")), opened(event("")), opened("Count the files.")
	svc.sweepHelpers()
	for id, want := range map[string]bool{waits: true, sent: false, wrote: false} {
		if sess, _, _ := svc.store.FindSession(id); sess.Lineage.ReportsBack != want || agentproto.InUserList(&sess) == want || (sess.SettledAt != nil) != want {
			t.Errorf("%s: %+v, want a helper: %v", id, sess.Lineage, want)
		}
	}
	later := opened(event("ask-2"))
	svc.sweepHelpers()
	if sess, _, _ := svc.store.FindSession(later); sess.Lineage.ReportsBack {
		t.Error("the look back was done twice")
	}
}
