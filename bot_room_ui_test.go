package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

const botRoomTestID = "room-1700000000000-7"

// botRoom is a room the primary bot opened for the person: one task done,
// one under way, and a question for the person.
func botRoom(state string) (r agentproto.Room) {
	r = agentproto.Room{
		ID: botRoomTestID, ProjectID: "proj-1", Title: "Upload timeouts", Bot: "b1", State: state,
		Mode: agentproto.RoomModeSplit, Files: agentproto.RoomFilesOwn, Opener: "m1",
		Goal: "Find why large uploads time out and fix it.",
		Members: []agentproto.RoomMember{
			{ID: "m1", Name: "Kai", SessionID: "bot-work-1", Agent: "codex", Done: 1},
			{ID: "m2", Name: "Mira", SessionID: "bot-work-2", Agent: "claude"},
		},
		Tasks: []agentproto.RoomTask{
			{ID: "t1", Title: "Find the cause", State: agentproto.RoomTaskDone, Holder: "m1", Result: "The proxy cuts requests after 30 seconds."},
			{ID: "t2", Title: "Raise the proxy limit", State: agentproto.RoomTaskAsking, Holder: "m2", Question: "Raise it on staging only, or on live too?"},
		},
		OpenedAtMs: time.Now().Add(-12 * time.Minute).UnixMilli(), ChangedMs: time.Now().UnixMilli(),
	}
	defer func() { r.LastSeq = int64(len(botRoomRecords(r))) }()
	if state == agentproto.RoomStateFinished {
		r.Tasks[1].State, r.Tasks[1].Question, r.Tasks[1].Result = agentproto.RoomTaskDone, "", "Raised the limit to 5 minutes on staging."
		r.Members[1].Done = 1
		r.Conclusion = "Large uploads no longer time out on staging. The proxy `read_timeout` is now 5 minutes; live still needs the same change.\n\n" +
			"## What changed\n\n- **Proxy**: `read_timeout` went from 30 seconds to 5 minutes on staging.\n- **Uploads**: a 2 GB file now goes through in about 3 minutes.\n\n" +
			"## Still to do\n\nRaise the same limit on live once you say so, then upload one large file there to check it."
	}
	return r
}

// botRoomRecords are the room's records so far, as its computer sends them.
func botRoomRecords(r agentproto.Room) []agentproto.RoomRecord {
	you, kong := agentproto.RoomAuthorPerson, agentproto.RoomAuthorKong
	task := func(author, id, action string, ch agentproto.RoomTaskChange) agentproto.RoomRecord {
		ch.Task, ch.Action = id, action
		return agentproto.RoomRecord{Author: author, Kind: agentproto.RoomRecordTask, Task: &ch}
	}
	recs := []agentproto.RoomRecord{
		{Author: you, Kind: agentproto.RoomRecordOpen, Open: &agentproto.RoomOpen{ProjectID: r.ProjectID, Title: r.Title, Goal: r.Goal, Bot: r.Bot}},
		{Author: kong, Kind: agentproto.RoomRecordMember, Member: &r.Members[0]},
		{Author: kong, Kind: agentproto.RoomRecordMember, Member: &r.Members[1]},
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t1", Title: "Find the cause"}},
		{Author: "m1", Kind: agentproto.RoomRecordTaskAdd, TaskAdd: &agentproto.RoomTaskAdd{ID: "t2", Title: "Raise the proxy limit"}},
		task("m1", "t1", agentproto.RoomTaskTake, agentproto.RoomTaskChange{}),
		task("m1", "t1", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "The proxy cuts requests after 30 seconds."}),
		task("m2", "t2", agentproto.RoomTaskTake, agentproto.RoomTaskChange{}),
		task("m2", "t2", agentproto.RoomTaskAsk, agentproto.RoomTaskChange{Question: "Raise it on staging only, or on live too?"}),
	}
	if r.State == agentproto.RoomStateFinished {
		recs = append(recs,
			task(you, "t2", agentproto.RoomTaskAnswer, agentproto.RoomTaskChange{Answer: "Staging only for now."}),
			task("m2", "t2", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Raised the limit to 5 minutes on staging."}),
			agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: r.Conclusion}},
		)
	}
	if r.Brought != nil {
		recs = append(recs, agentproto.RoomRecord{Author: you, Kind: agentproto.RoomRecordBrought, Brought: r.Brought})
	}
	at := time.Now().Add(-12 * time.Minute).UnixMilli()
	for i := range recs {
		recs[i].Seq, recs[i].AtMs = int64(i+1), at+int64(i)*40_000
	}
	return recs
}

// botRoomTurn is the turn in which the bot opened the room.
func botRoomTurn() agentproto.HydrateTurn {
	ms := time.Now().Add(-13 * time.Minute).UnixMilli()
	args, _ := json.Marshal(map[string]any{"title": "Upload timeouts", "goal": "Find why large uploads time out and fix it.", "project_id": "proj-1", "with": []map[string]string{{"name": "Kai"}, {"agent": "claude", "name": "Mira"}}})
	out, _ := json.Marshal(map[string]any{"room_id": botRoomTestID, "result": "Opened room."})
	return agentproto.HydrateTurn{TurnID: "t-room", Status: "completed", Items: []agentproto.TurnItem{
		{ID: "t-room-user", Kind: "user", Status: "completed", Text: "Large uploads keep timing out. Get a couple of agents on it.", StartedAtMs: ms},
		{ID: "t-room-open", Kind: "mcp_tool", Status: "completed", ToolServer: "kong-ctrlmcp", ToolName: agentproto.CtrlMCPToolRoomOpen, Query: string(args), Output: string(out), StartedAtMs: ms + 500, CompletedAtMs: ms + 900},
		{ID: "t-room-last", Kind: "assistant", Status: "completed", Text: "Kai and Mira are on it. I'll tell you when they need you or are done.", CompletedAtMs: ms + 1000},
	}}
}

// TestBotRoomShowsOnlyAsACardInItsChat checks docs/specs/hive.md 7.6: a room
// the bot opened is a card where the bot opened it, not a room of the
// sidebar or the overview, and the card opens the room.
func TestBotRoomShowsOnlyAsACardInItsChat(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	seedPhoneBots(a, gw, testAssistant())
	room := botRoom(agentproto.RoomStateWorking)
	gw.Handle("agent.room.list", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"rooms": []agentproto.Room{room}}, nil
	})
	gw.Handle("agent.room.delta", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			After int64 `json:"after_seq"`
		}
		_ = json.Unmarshal(raw, &in)
		recs := botRoomRecords(room)
		return agentproto.RoomDelta{RoomID: botRoomTestID, AfterSeq: in.After, Records: recs[min(int(in.After), len(recs)):], Room: &room}, nil
	})
	raw, _ := json.Marshal(room)
	if !a.rooms().HandleServerEvent(localServerID, raw) {
		t.Fatal("the room was not taken")
	}
	openDesktopBotChat(a, gw, tt, "", botRoomTurn())
	for range 4 {
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
	}

	for _, want := range []string{"Upload timeouts", tx.RoomBotCardOverFmt("Kong"), tx.RoomMemberAsksFmt("Mira", "Raise the proxy limit"), tx.RoomTasksProgressFmt("1", "2"), "Kai and Mira are on it."} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q; texts=%v", want, tt.Texts())
		}
	}
	if n := countTestText(tt, "Upload timeouts"); n != 1 {
		t.Fatalf("the room's title shows %d times; a bot's room is only its card; texts=%v", n, tt.Texts())
	}
	if len((&sidebarHost{a: a}).SidebarRooms()) != 0 || len(a.roomsByMemberSession()) != 0 {
		t.Fatal("a bot's room is listed in the sidebar or the overview")
	}
	if tt.HasText(agentproto.CtrlMCPToolRoomOpen) || tt.HasText("Opened room.") {
		t.Fatalf("the tool step shows beside its card; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "bot-room-card")

	// Finished, the card says what came of it.
	room = botRoom(agentproto.RoomStateFinished)
	raw, _ = json.Marshal(room)
	a.rooms().HandleServerEvent(localServerID, raw)
	tt.Frame()
	tt.Frame()
	if !hasTextContaining(tt, "Large uploads no longer time out") || !tt.HasText(tx.RoomStateFinished()) {
		t.Fatalf("the finished card has no conclusion; texts=%v", tt.Texts())
	}
	// The conclusion is Markdown: the card shows its words, without marks.
	if hasTextContaining(tt, "`") || hasTextContaining(tt, "## ") {
		t.Fatalf("the finished card shows Markdown marks; texts=%v", tt.Texts())
	}
	snapshotBothSchemes(t, a, tt, "bot-room-card-finished")

	clickNamed(t, tt, ui.RoleButton, tx.RoomOpenRoom())
	for range 4 {
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	}
	// The room opens in place of the Bot's chat: the sidebar stays on the
	// Bots, and Back to the chat returns to it.
	wl := a.wsCtrl().EnsureLayout()
	blk := wl.BotChatBlock()
	if !wl.InBots() || blk == nil || blk.RoomID != botRoomTestID {
		t.Fatalf("Open room did not open the room on the Bots side: bots=%v %+v", wl.InBots(), blk)
	}
	if !hasTextContaining(tt, "Large uploads no longer time out") {
		t.Fatalf("the opened room has no conclusion; texts=%v", tt.Texts())
	}
	// Nothing of the way there folds away: the person's answer stands above.
	if !tt.HasText("Staging only for now.") {
		t.Fatalf("the finished room lost the answer that led up to it; texts=%v", tt.Texts())
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "bot-room-opened", tt)
	clickNamed(t, tt, ui.RoleButton, tx.RoomBackToChat())
	for range 3 {
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	}
	if blk.RoomID != "" || !wl.InBots() || !tt.HasText("Kai and Mira are on it.") {
		t.Fatalf("Back to the chat did not return to the Bot's chat: room=%q bots=%v", blk.RoomID, wl.InBots())
	}

	// Tapping the conclusion opens the room too.
	clickNamed(t, tt, ui.RoleButton, "Large uploads no longer time out on staging. The proxy read_timeout is now 5 minutes; live still needs the same change. Proxy: read_timeout went from 30 seconds to 5 minutes on staging. Uploads: a 2 GB file now goes through in about 3 minutes. Raise the same limit on live once you say so, then upload one large file there to check it.")
	tt.Frame()
	if blk.RoomID != botRoomTestID {
		t.Fatal("tapping the conclusion did not open the room")
	}
}

// TestBotRoomCardOnAPhone checks the card and the room it opens on a phone,
// where the card is as wide as the chat and the room takes the screen.
func TestBotRoomCardOnAPhone(t *testing.T) {
	s := newPhoneBotsScene(t, nil)
	room := botRoom(agentproto.RoomStateWorking)
	s.gw.Handle("agent.room.list", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"rooms": []agentproto.Room{room}}, nil
	})
	s.gw.Handle("agent.room.delta", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			After int64 `json:"after_seq"`
		}
		_ = json.Unmarshal(raw, &in)
		recs := botRoomRecords(room)
		return agentproto.RoomDelta{RoomID: botRoomTestID, AfterSeq: in.After, Records: recs[min(int(in.After), len(recs)):], Room: &room}, nil
	})
	raw, _ := json.Marshal(room)
	s.a.rooms().HandleServerEvent(localServerID, raw)
	openDesktopBotChat(s.a, s.gw, s.tt, "", botRoomTurn())
	s.settle()
	tx := s.a.tx()
	if !s.tt.HasText("Upload timeouts") || !s.tt.HasText(tx.RoomMemberAsksFmt("Mira", "Raise the proxy limit")) {
		t.Fatalf("the phone shows no room card; texts=%v", s.tt.Texts())
	}
	s.shot(t, "phone-bot-room-card")
	clickNamed(t, s.tt, ui.RoleButton, tx.RoomOpenRoom())
	s.settle()
	if !s.tt.HasText("Raise it on staging only, or on live too?") {
		t.Fatalf("the room did not open on the phone; texts=%v", s.tt.Texts())
	}
	s.shot(t, "phone-bot-room-opened")
}

// hasTextContaining reports whether any text on screen holds part.
func hasTextContaining(tt *ui.Tester, part string) bool {
	return strings.Contains(strings.Join(tt.Texts(), "\n"), part)
}

// TestBroughtInRoomOffersNothingMore checks that once a room's branch came
// into its base, Merge into main goes away until the room has more.
func TestBroughtInRoomOffersNothingMore(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	room := botRoom(agentproto.RoomStateFinished)
	room.Bot, room.BaseBranch, room.Branch = "", "main", "kong/"+botRoomTestID
	room.Tasks = slices.Clone(room.Tasks)
	room.Tasks[1].Changed = []string{"todo.py", "README.md"}
	var later []agentproto.RoomRecord // records after the work came in
	gw.Handle("agent.room.list", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"rooms": []agentproto.Room{room}}, nil
	})
	gw.Handle("agent.room.delta", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			After int64 `json:"after_seq"`
		}
		_ = json.Unmarshal(raw, &in)
		recs := botRoomRecords(room)
		for _, rec := range later {
			rec.Seq = int64(len(recs) + 1)
			recs = append(recs, rec)
		}
		return agentproto.RoomDelta{RoomID: botRoomTestID, AfterSeq: in.After, Records: recs[min(int(in.After), len(recs)):], Room: &room}, nil
	})
	brought := 0
	gw.Handle("agent.room.bring", func(context.Context, string, json.RawMessage) (any, error) {
		brought++
		return map[string]any{"commit": "24d61b2aa", "files": []string{"todo.py", "README.md"}}, nil
	})
	room.LastSeq = int64(len(botRoomRecords(room)))
	raw, _ := json.Marshal(room)
	a.rooms().HandleServerEvent(localServerID, raw)
	a.openRoom(a.rooms().Rooms()[0].Key)
	for range 4 {
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	}
	clickNamed(t, tt, ui.RoleButton, tx.RoomDetails())
	clickNamed(t, tt, ui.RoleButton, tx.RoomBringFmt("main"))
	clickNamed(t, tt, ui.RoleButton, tx.RoomBringOK())
	for range 3 {
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	}
	if brought != 1 {
		t.Fatalf("bring ran %d times", brought)
	}
	// The room records what came in and tells every client, as after a
	// restart: the app keeps nothing of its own about it.
	room.Brought = &agentproto.RoomBrought{Commit: "24d61b2aa", Files: []string{"todo.py", "README.md"}}
	room.LastSeq++
	room.BroughtSeq = room.LastSeq
	raw, _ = json.Marshal(room)
	a.rooms().HandleServerEvent(localServerID, raw)
	for range 3 {
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	}
	if !hasTextContaining(tt, "Merged into main · 2 files") {
		t.Fatalf("what came in is not shown; texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RoomBringFmt("main")); ok {
		t.Fatal("Merge into main still shows with nothing new to bring in")
	}
	// A word after it brings nothing new; work merged after it does.
	went := func(rec agentproto.RoomRecord) bool {
		later = append(later, rec)
		room.LastSeq++
		raw, _ = json.Marshal(room)
		a.rooms().HandleServerEvent(localServerID, raw)
		for range 3 {
			tt.Advance(150 * time.Millisecond)
			tt.Frame()
		}
		_, ok := tt.AccessByRole(ui.RoleButton, tx.RoomBringFmt("main"))
		return ok
	}
	if went(agentproto.RoomRecord{Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "One more thing"}}) {
		t.Fatal("a word after the merge offers it again")
	}
	room.Tasks = slices.Clone(room.Tasks)
	room.Tasks[0].Merged, room.Tasks[0].Commit, room.Tasks[0].ChangedSeq = true, "5c1d0aa", room.LastSeq+1
	if !went(agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: room.Tasks[0].ID, Commit: "5c1d0aa", Files: []string{"todo.py"}}}) {
		t.Fatal("Merge into main stays away though a member's work came since")
	}
}

// TestAHiveThatChangedNothingOffersNothingToBring: a finished hive whose
// tasks changed no file shows its last message without View changes and Merge.
func TestAHiveThatChangedNothingOffersNothingToBring(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	room := botRoom(agentproto.RoomStateFinished)
	room.Bot, room.BaseBranch, room.Branch = "", "main", "kong/"+botRoomTestID
	room.Tasks = slices.Clone(room.Tasks)
	for i := range room.Tasks {
		room.Tasks[i].Changed = nil
	}
	gw.Handle("agent.room.list", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"rooms": []agentproto.Room{room}}, nil
	})
	gw.Handle("agent.room.delta", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		return agentproto.RoomDelta{RoomID: botRoomTestID, Records: botRoomRecords(room), Room: &room}, nil
	})
	room.LastSeq = int64(len(botRoomRecords(room)))
	raw, _ := json.Marshal(room)
	a.rooms().HandleServerEvent(localServerID, raw)
	a.openRoom(a.rooms().Rooms()[0].Key)
	for range 4 {
		tt.Advance(150 * time.Millisecond)
		tt.Frame()
	}
	if !hasTextContaining(tt, "Large uploads no longer time out") {
		t.Fatalf("no last message; texts=%v", tt.Texts())
	}
	for _, name := range []string{tx.RoomViewChanges(), tx.RoomBringFmt("main")} {
		if _, ok := tt.AccessByRole(ui.RoleButton, name); ok {
			t.Fatalf("%s shows with nothing changed", name)
		}
	}
}

// TestAQuestionIsAnsweredInTheChat: a member's question is a message with its
// answers in it; a tap answers it, and so does a plain message
// (docs/specs/hive.md 7.2).
func TestAQuestionIsAnsweredInTheChat(t *testing.T) {
	a, gw, tt, tx := newBotsDesktopTestApp(t)
	room := botRoom(agentproto.RoomStateWorking)
	room.Bot = ""
	room.Tasks = slices.Clone(room.Tasks)
	room.Tasks[1].Options = []string{"Staging only", "Live too"}
	recs := botRoomRecords(room)
	recs[len(recs)-1].Task.Options = room.Tasks[1].Options
	gw.Handle("agent.room.list", func(context.Context, string, json.RawMessage) (any, error) {
		return map[string]any{"rooms": []agentproto.Room{room}}, nil
	})
	gw.Handle("agent.room.delta", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			After int64 `json:"after_seq"`
		}
		_ = json.Unmarshal(raw, &in)
		return agentproto.RoomDelta{RoomID: botRoomTestID, AfterSeq: in.After, Records: recs[min(int(in.After), len(recs)):], Room: &room}, nil
	})
	var calls []string
	gw.Handle("agent.room.task", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct{ Action, Task, Answer string }
		_ = json.Unmarshal(raw, &in)
		calls = append(calls, in.Action+" "+in.Task+" "+in.Answer)
		return map[string]any{}, nil
	})
	settle := func() {
		for range 4 {
			tt.Advance(150 * time.Millisecond)
			tt.Frame()
		}
	}
	raw, _ := json.Marshal(room)
	a.rooms().HandleServerEvent(localServerID, raw)
	a.openRoom(a.rooms().Rooms()[0].Key)
	settle()

	clickNamed(t, tt, ui.RoleButton, "Staging only")
	settle()
	if !slices.Equal(calls, []string{"answer t2 Staging only"}) {
		t.Fatalf("a tap on an answer sent %q", calls)
	}

	// The question is still open here, so a plain message answers it too.
	if box, _ := tt.AccessNamed(tx.RoomComposerLabel()); box.Placeholder != tx.RoomReplyingFmt("Mira") {
		t.Fatal("the composer does not say that a message answers Mira")
	}
	if err := tt.Click(tx.RoomComposerLabel()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("@Mira staging, and tell me when")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	settle()
	if len(calls) != 2 || calls[1] != "answer t2 staging, and tell me when" {
		t.Fatalf("a message to who asked sent %q", calls)
	}

	// Answered, on whichever device: the buttons go, the answer stands there.
	room.Tasks[1].State, room.Tasks[1].Question, room.Tasks[1].Options = agentproto.RoomTaskDoing, "", nil
	recs = append(recs, agentproto.RoomRecord{
		Seq: int64(len(recs) + 1), AtMs: time.Now().UnixMilli(), Author: agentproto.RoomAuthorPerson, Kind: agentproto.RoomRecordTask,
		Task: &agentproto.RoomTaskChange{Task: "t2", Action: agentproto.RoomTaskAnswer, Answer: "Staging only"},
	})
	room.LastSeq = int64(len(recs))
	raw, _ = json.Marshal(room)
	a.rooms().HandleServerEvent(localServerID, raw)
	settle()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Live too"); ok {
		t.Error("an answered question still offers its answers")
	}
	if box, _ := tt.AccessNamed(tx.RoomComposerLabel()); box.Placeholder != tx.RoomComposerPlaceholder() || !tt.HasText("Staging only") {
		t.Errorf("the answer is not in the chat, or a message still answers Mira; texts=%v", tt.Texts())
	}
}
