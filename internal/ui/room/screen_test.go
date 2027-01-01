package room

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	schedroom "kong/internal/agentsvc/sched/room"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

var testNow = time.Date(2026, 12, 31, 10, 30, 0, 0, time.UTC)

type fakeRooms struct {
	rooms map[string][]agentproto.RoomRecord
	queue []func()
	calls []string
	fails error
}

func (h *fakeRooms) NormalizeServerID(id string) string {
	if id == "" {
		return "local"
	}
	return id
}
func (h *fakeRooms) QualifyServerEntityID(sid, raw string) string   { return raw }
func (h *fakeRooms) SplitServerEntityID(id string) (string, string) { return "local", id }
func (h *fakeRooms) ServerIDForDevice(string) string                { return "local" }
func (h *fakeRooms) HasControlBackendFor(string) bool               { return true }
func (h *fakeRooms) ServerIDs() []string                            { return []string{"local"} }
func (h *fakeRooms) RunAgentRPC(fn func())                          { fn() }
func (h *fakeRooms) PostUIUpdate(fn func())                         { h.queue = append(h.queue, fn) }
func (h *fakeRooms) InvalidateAllWindows()                          {}
func (h *fakeRooms) CallServerNode(_ context.Context, _, method string, params, out any) error {
	put := func(v any) error { b, _ := json.Marshal(v); return json.Unmarshal(b, out) }
	view := func(id string) agentproto.Room {
		st, err := schedroom.Replay(id, h.rooms[id])
		if err != nil {
			fmt.Println(err)
		}
		return st.View()
	}
	switch method {
	case "agent.room.list":
		var list []agentproto.Room
		for id := range h.rooms {
			list = append(list, view(id))
		}
		return put(map[string]any{"rooms": list})
	case "agent.room.delta":
		in := params.(map[string]any)
		id := in["room_id"].(string)
		var recs []agentproto.RoomRecord
		for _, r := range h.rooms[id] {
			if r.Seq > in["after_seq"].(int64) {
				recs = append(recs, r)
			}
		}
		r := view(id)
		return put(agentproto.RoomDelta{Room: &r, Records: recs})
	}
	in := params.(map[string]any)
	call := strings.TrimPrefix(method, "agent.room.")
	for _, k := range []string{"action", "to", "task", "member", "text", "answer"} {
		if v, _ := in[k].(string); v != "" {
			call += " " + k + "=" + v
		}
	}
	h.calls = append(h.calls, call)
	return h.fails
}

// run does what waits for the main thread.
func (h *fakeRooms) run() {
	for len(h.queue) > 0 {
		fn := h.queue[0]
		h.queue = h.queue[1:]
		fn()
	}
}

type fakeHost struct {
	loads []string // the computers whose agents were asked for
	rooms *agentchat.RoomsController
	busy  map[string]bool
	still bool
	away  bool
	log   []string
}

func (h *fakeHost) Rooms() *agentchat.RoomsController { return h.rooms }
func (h *fakeHost) FindSession(id string) (agentproto.Session, bool) {
	s := agentproto.Session{ID: id, Title: "A chat", UpdatedAt: testNow.UnixMilli()}
	if h.busy[id] {
		at := testNow.Add(-7 * time.Minute).UnixMilli()
		s.Status = "running"
		s.TurnStartedAt = &at
	}
	return s, id != ""
}
func (h *fakeHost) FindProject(id string) (agentproto.Project, bool) {
	return agentproto.Project{ID: id, Name: "Ledger"}, id != ""
}
func (h *fakeHost) UserPicture() kit.UserPicture { return kit.UserPicture{} }
func (h *fakeHost) ServerLabel(id string) string {
	return map[string]string{"local": "Studio", "mini": "Mini", "pc": "Windows PC"}[id]
}
func (h *fakeHost) Computers(tx locales.Messages, _ string) []Computer {
	return []Computer{{ServerID: "local", Label: "Studio", Ref: "Studio"}, {ServerID: "mini", Label: "Mini", Ref: "Mini", Why: "File access is off", CanSetUp: true}, {ServerID: "pc", Label: "Windows PC", Ref: "pc", Why: "Update Kong there"}}
}
func (h *fakeHost) SetUpFileAccess(locales.Messages, string, func(string))  {}
func (h *fakeHost) RenderMarkdown(o MarkdownOpts) ui.Element                { return ui.Text(live.Of(o.Source)) }
func (h *fakeHost) AttachSelection(_ Args, _ ui.Element)                    {}
func (h *fakeHost) RenderSelectionBar(_ Args, _ ui.Element, _ func(string)) {}
func (h *fakeHost) Selecting(string) bool                                   { return false }
func (h *fakeHost) OpenSession(id string)                                   { h.log = append(h.log, "open "+id) }
func (h *fakeHost) OpenRoom(string)                                         {}
func (h *fakeHost) ShowRoomIn(_, _ string)                                  {}
func (h *fakeHost) LeaveRoom(string)                                        {}
func (h *fakeHost) SettleRoom(_, _ string)                                  {}
func (h *fakeHost) MarkRead(string)                                         {}
func (h *fakeHost) NewChat(_, _ string)                                     {}
func (h *fakeHost) ShowDiff(_, _ string, _ agentproto.RoomDiff)             {}
func (h *fakeHost) QueueToast(kind, title, detail string) {
	h.log = append(h.log, kind+" "+title+" "+detail)
}
func (h *fakeHost) FormatError(err error) string { return err.Error() }
func (h *fakeHost) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(1, t, p)
}
func (h *fakeHost) DarkPalette() kit.Palette { return kit.Colors(true) }
func (h *fakeHost) Motion() int {
	if h.still {
		return int(kit.MotionOff)
	}
	return 0
}
func (h *fakeHost) Material() int { return 1 }

func (h *fakeHost) AttachMenu(_ kit.Palette, _ ui.Element, _, _ string, _ func() []kit.ActionSheetItem) {
}
func (h *fakeHost) AttachContextMenu(_ kit.Palette, _ ui.Element, _, _ string, _ func() []kit.ActionSheetItem) {
}
func (h *fakeHost) LoadAgents(serverID string) {
	h.loads = append(h.loads, serverID)
}
func (h *fakeHost) RenderAgentFields(_ kit.Palette, o kit.ModelRuntimeFieldsOpts) {
	ui.Text("Model of " + o.ServerID)
}
func (h *fakeHost) DefaultEngine(string) string { return "codex" }
func (h *fakeHost) Installed(_, eng string) (bool, bool) {
	return eng == "codex" || eng == "claude" || eng == "antigravity", true
}
func (h *fakeHost) SignedOut(_, eng string) bool                { return eng == "antigravity" }
func (h *fakeHost) HasModel(_, _, _ string) (bool, bool)        { return true, true }
func (h *fakeHost) RenderGoal(_, _ string)                      {}
func (h *fakeHost) RunGoalCommand(_, _, _ string) bool          { return false }
func (h *fakeHost) RenderChatTasks(_ Args, _ string, _ float32) {}

func roomRecords(kind string) []agentproto.RoomRecord {
	person, kong := agentproto.RoomAuthorPerson, agentproto.RoomAuthorKong
	mode := agentproto.RoomModeSplit
	open := &agentproto.RoomOpen{ProjectID: "proj", Title: "Ledger import", Goal: "Import the bank ledger and print a report.\n\nKeep the old files working.", Mode: mode, Files: agentproto.RoomFilesOwn, BaseBranch: "main", Branch: "kong/hive-ledger"}
	if kind == "bot" || kind == "botdone" {
		open.Bot = "bot-1"
	}
	recs := []agentproto.RoomRecord{{Author: person, Kind: agentproto.RoomRecordOpen, Open: open}}
	add := func(r agentproto.RoomRecord) { recs = append(recs, r) }
	for i, m := range []agentproto.RoomMember{{ID: "m1", Name: "Jade", Agent: "codex", SessionID: "s1", Model: "gpt-6"}, {ID: "m2", Name: "Lyra", Agent: "claude", SessionID: "s2"}, {ID: "m3", Name: "Orin", Agent: "antigravity", SessionID: "s3", Computer: "mini", ComputerName: "Mini"}} {
		_ = i
		mm := m
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordMember, Member: &mm})
	}
	add(say(person, "Import the bank ledger and print a report.\n\nKeep the old files working.", ""))
	recs[len(recs)-1].Say.Opening = true
	if kind == "fresh" {
		return stamp(recs)
	}
	add(say("m1", "I split this in four. Lyra parses the rows, Orin sums the totals, and I write the report once both are done.", ""))
	add(addTask("m1", "t1", "Parse the rows of the bank's file"))
	recs[len(recs)-1].TaskAdd.Details = "Read every row, also the ones with a comma in the name."
	add(addTask("m1", "t2", "Sum the totals by month"))
	add(addTask("m1", "t3", "Print the report"))
	recs[len(recs)-1].TaskAdd.Needs = []string{"t1", "t2"}
	add(addTask("m1", "t4", "Write the tests"))
	add(task("m2", "t1", agentproto.RoomTaskTake, agentproto.RoomTaskChange{Member: "m2"}))
	add(task("m3", "t2", agentproto.RoomTaskTake, agentproto.RoomTaskChange{Member: "m3"}))
	add(task("m2", "t1", agentproto.RoomTaskStep, agentproto.RoomTaskChange{Step: "Looking at the columns"}))
	add(say("m2", "The file has two kinds of dates. I take both.", "m3"))
	recs[len(recs)-1].Say.Files = []agentproto.RoomFile{{Name: "sample.csv", Path: "/tmp/sample.csv", Size: 2048}}
	add(say(person, "Good. Please round to cents.", ""))
	add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordCheck, Check: &agentproto.RoomCheck{Task: "t1", Member: "m2", Command: "go test ./internal/ledger", Passed: true, AtMs: 5}})
	add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordCheck, Check: &agentproto.RoomCheck{Task: "t1", Member: "m2", Command: "golint ./...", Passed: false, Output: "one problem", AtMs: 6}})
	add(task("m2", "t1", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Every row comes in, 1,204 of them.\n\nThe two kinds of dates both work."}))
	if kind == "conflict" {
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordConflict, Conflict: &agentproto.RoomConflict{Task: "t1", Files: []string{"go.mod"}}})
		return stamp(recs)
	}
	add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t1", Commit: "abcdef123456", Files: []string{"internal/ledger/rows.go", "internal/ledger/rows_test.go"}}})
	switch kind {
	case "asking":
		add(task("m3", "t2", agentproto.RoomTaskAsk, agentproto.RoomTaskChange{Question: "Should a month without payments show as zero?", Options: []string{"Yes, show zero", "No, leave it out"}}))
	case "paused":
		add(agentproto.RoomRecord{Author: person, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: person}})
	case "done", "ended", "botdone":
		add(task("m3", "t2", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "Totals by month are there."}))
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t2", Commit: "bbcdef123456", Files: []string{"internal/ledger/totals.go"}}})
		add(task("m1", "t3", agentproto.RoomTaskTake, agentproto.RoomTaskChange{Member: "m1"}))
		add(task("m1", "t3", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "The report prints."}))
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t3"}})
		add(task("m2", "t4", agentproto.RoomTaskTake, agentproto.RoomTaskChange{Member: "m2"}))
		add(task("m2", "t4", agentproto.RoomTaskFinish, agentproto.RoomTaskChange{Result: "All tests pass."}))
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordMerged, Merged: &agentproto.RoomMerged{Task: "t4"}})
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: "m1", Tasks: []string{"t1", "t2", "t3", "t4"}}})
		add(finished("m1", "The ledger comes in and the report prints. All 1,204 rows are there, and the old files still open."))
		if kind == "ended" {
			add(agentproto.RoomRecord{Author: person, Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Ended: true}})
		}
	case "left":
		add(task(kong, "t2", agentproto.RoomTaskDrop, agentproto.RoomTaskChange{Reason: "Orin left"}))
		add(agentproto.RoomRecord{Author: person, Kind: agentproto.RoomRecordMemberLeft, MemberLeft: &agentproto.RoomMemberLeft{Member: "m3"}})
	case "trouble":
		add(task(kong, "t2", agentproto.RoomTaskDrop, agentproto.RoomTaskChange{Reason: "Orin cannot go on"}))
		add(agentproto.RoomRecord{Author: kong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m3", Why: "The computer is not in reach"}})
	case "long":
		for i := range 60 {
			add(say([]string{"m1", "m2", "m3"}[i%3], fmt.Sprintf("Message %d says something about the work, and why it is done that way.", i), ""))
		}
		add(say("m2", strings.Repeat("A long message goes on and on about the columns of the file. ", 60), ""))
	}
	return stamp(recs)
}

func stamp(recs []agentproto.RoomRecord) []agentproto.RoomRecord {
	for i := range recs {
		recs[i].Seq, recs[i].AtMs = int64(i+1), testNow.Add(time.Duration(i-len(recs))*30*time.Second).UnixMilli()
	}
	return recs
}

// screen is a hive on a screen, with the computer it lives on.
type screen struct {
	*ui.Tester
	t     *testing.T
	ctrl  *Controller
	host  *fakeHost
	rooms *fakeRooms
	now   time.Time
}

// open shows what view draws over the rooms of kinds.
func open(t *testing.T, w, h float32, view func(ctrl *Controller, th *ui.Theme, p kit.Palette), kinds ...string) *screen {
	t.Helper()
	x := &screen{t: t, rooms: &fakeRooms{rooms: map[string][]agentproto.RoomRecord{}}, now: testNow}
	for _, k := range kinds {
		x.rooms.rooms["room-"+k] = roomRecords(k)
	}
	x.host = &fakeHost{rooms: agentchat.NewRoomsController(x.rooms), busy: map[string]bool{"s1": true, "s3": true}}
	x.ctrl = New(x.host)
	x.ctrl.now = func() time.Time { return x.now }
	x.Tester = ui.NewTester(func() {
		kit.InLook(nil, func() {
			th := kit.Theme()
			view(x.ctrl, th, kit.Colors(th.Dark))
		})
	}, w, h)
	t.Cleanup(x.Tester.Close)
	x.host.rooms.Rev() // the app asks for the rooms of a computer as it connects
	x.settle()
	return x
}

// openPane shows the pane of a room of kind.
func openPane(t *testing.T, kind string) *screen {
	t.Helper()
	return open(t, 900, 640, func(ctrl *Controller, th *ui.Theme, p kit.Palette) {
		ctrl.Render(Args{Theme: th, Palette: p, Tx: tx, BlockID: "b1", RoomKey: "room-" + kind, PaneW: live.Just(float32(900))})
	}, kind)
}

// settle lets every call come back and every motion end.
func (x *screen) settle() {
	for range 5 {
		x.Frame()
		x.rooms.run()
	}
	x.pass(2 * time.Second)
}

// pass lets d go by.
func (x *screen) pass(d time.Duration) {
	x.now = x.now.Add(d)
	x.Advance(d)
}

// comes adds rec to the room of kind, as its computer tells.
func (x *screen) comes(kind string, rec agentproto.RoomRecord) {
	x.t.Helper()
	id := "room-" + kind
	recs := x.rooms.rooms[id]
	rec.Seq, rec.AtMs = int64(len(recs)+1), x.now.UnixMilli()
	x.rooms.rooms[id] = append(recs, rec)
	st, err := schedroom.Replay(id, x.rooms.rooms[id])
	if err != nil {
		x.t.Fatal(err)
	}
	raw, _ := json.Marshal(st.View())
	x.host.rooms.HandleServerEvent("local", raw)
	x.Frame()
	x.rooms.run()
	x.Frame()
}

func (x *screen) click(s string) {
	x.t.Helper()
	if err := x.Click(s); err != nil {
		x.t.Fatalf("%v; on screen: %q", err, x.Texts())
	}
	x.Frame()
}

func (x *screen) shows(texts ...string) {
	x.t.Helper()
	for _, s := range texts {
		if !x.HasText(s) {
			x.t.Errorf("%q does not show; on screen: %q", s, x.Texts())
		}
	}
}

func (x *screen) hides(texts ...string) {
	x.t.Helper()
	for _, s := range texts {
		if x.HasText(s) {
			x.t.Errorf("%q still shows", s)
		}
	}
}
