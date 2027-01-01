package main

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// TestAHiveRowEndsLikeAnyChatRow: in the sidebar a hive's row says how long it
// has been at work, that it is, and on which computer in the same places as
// the row of any chat (docs/specs/hive.md 7.3).
func TestAHiveRowEndsLikeAnyChatRow(t *testing.T) {
	d := newDeviceTrio(t)
	now := time.Now()
	running := func(id, title string, since time.Duration) agentproto.Session {
		sess, at := sentSession(id, "proj-site", title, ""), now.Add(-since).UnixMilli()
		sess.Status, sess.TurnStartedAt = "running", &at
		return sess
	}
	home := sentSession("sess-hive", "proj-site", "Ledger CLI", "")
	member := func(sess agentproto.Session) agentproto.Session {
		sess.Lineage.Kind, sess.Lineage.SpawnedBySessionID = agentproto.LineageKindRoomMember, "sess-hive"
		return sess
	}
	index := func(rev uint64, sessions ...agentproto.Session) {
		d.a.gwMgr().RecordServerAgentIndex(devicesLaptopNodeID, agentproto.IndexSnapshot{
			Revision: rev, Projects: []agentproto.Project{{ID: "proj-site", Name: "Site", RootPath: "/Users/someone/Site"}},
			Sessions: append([]agentproto.Session{running("sess-solo", "A chat of its own", 7*time.Minute+5*time.Second), home}, sessions...),
		})
	}
	index(2, member(running("sess-lyra", "Lyra", 4*time.Minute+5*time.Second)), member(running("sess-orin", "Orin", 2*time.Minute+5*time.Second)))
	room := agentproto.Room{
		ID: roomUITestID, ProjectID: "proj-site", Title: "Ledger CLI", Lead: "m1", Home: "sess-hive", Mode: agentproto.RoomModeSplit, Files: agentproto.RoomFilesShared,
		Goal: "Build a ledger", State: agentproto.RoomStateWorking, ChangedMs: now.UnixMilli(), OpenedAtMs: now.UnixMilli(),
		Members: []agentproto.RoomMember{
			{ID: "m1", Name: "Jade", SessionID: "sess-hive", Agent: "codex"},
			{ID: "m2", Name: "Lyra", SessionID: "sess-lyra", Agent: "codex"},
			{ID: "m3", Name: "Orin", SessionID: "sess-orin", Agent: "codex"},
		},
		Tasks: []agentproto.RoomTask{
			{ID: "t1", Title: "Parse the CSV", State: agentproto.RoomTaskDoing, Holder: "m2"},
			{ID: "t2", Title: "Write tests", State: agentproto.RoomTaskDoing, Holder: "m3"},
		},
	}
	put := func() {
		raw, _ := json.Marshal(room)
		d.a.rooms().HandleServerEvent(devicesLaptopNodeID, raw)
		for range 4 {
			d.tt.Advance(200 * time.Millisecond)
			d.tt.Frame()
		}
	}
	shot := func(name string) {
		dir := os.Getenv("KONG_RENDER_DIR")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, "sidebar-"+name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, d.tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	// ends is where text ends, and how far under the top of its row it stands.
	ends := func(title, text string) (right, top float32) {
		t.Helper()
		row, ok := d.tt.AccessByRole(ui.RoleButton, title)
		at, found := d.tt.Find(text)
		if !ok || !found {
			t.Fatalf("no row %q with %q; texts=%v", title, text, d.tt.Texts())
		}
		return at.X + at.W, at.Y - row.Bounds.Y
	}
	// same checks that the hive's time stands where a chat's does.
	same := func(view string) (right, top float32) {
		t.Helper()
		right, top = ends("A chat of its own", "7m")
		// The hive has been at work as long as the member longest at it.
		if r, y := ends("Ledger CLI", "4m"); r != right || max(y-top, top-y) > .5 {
			t.Errorf("%s: the hive's time ends at %v, %v under the top of its row; a chat's at %v, %v", view, r, y, right, top)
		}
		return right, top
	}
	put()
	// Whoever is at work is under Working, which starts closed.
	if err := d.tt.Click("Working"); err != nil {
		t.Fatal(err)
	}
	put()
	shot("working")
	_, top := same("two lines")
	d.tt.SetDark(true)
	d.tt.Frame()
	shot("working-dark")
	d.tt.SetDark(false)

	// The same in the list of one-line rows.
	rows := func(as string) {
		if err := d.tt.Click(as); err != nil {
			t.Fatal(err)
		}
		put()
	}
	rows(d.a.msg().SidebarRowsCompact())
	shot("compact")
	same("one line")
	rows(d.a.msg().SidebarRowsComfortable())

	// What waits on the person stands beside the computer, as a chat's does.
	room.Tasks[1].State, room.Tasks[1].Question = agentproto.RoomTaskAsking, "Round to cents?"
	put()
	shot("waiting")
	if _, ok := d.tt.Find("4m"); !ok {
		t.Error("a hive that asks stops saying how long it has been at work")
	}

	// At rest it says how long ago it changed.
	room.State, room.Conclusion, room.Tasks = agentproto.RoomStateFinished, "The ledger reads the CSV.", nil
	room.ChangedMs = now.Add(-9 * time.Minute).UnixMilli()
	home.UpdatedAt, home.CreatedAt = room.ChangedMs, room.ChangedMs
	index(3, member(sentSession("sess-lyra", "proj-site", "Lyra", "")), member(sentSession("sess-orin", "proj-site", "Orin", "")))
	put()
	shot("finished")
	if _, y := ends("Ledger CLI", "9m"); y != top {
		t.Errorf("the age of a hive at rest stands %v under the top of its row, want %v", y, top)
	}

	// A pinned one shows its pin, which takes it off again, and on the phone
	// the row has the arrow of any row.
	pinned := now.UnixMilli()
	home.PinnedAt = &pinned
	index(4)
	put()
	shot("pinned")
	pin, ok := d.tt.AccessByRole(ui.RoleButton, d.a.msg().AgentUnpinSession())
	if row, _ := d.tt.AccessByRole(ui.RoleButton, "Ledger CLI"); !ok || pin.Bounds.Y < row.Bounds.Y || pin.Bounds.Y+pin.Bounds.H > row.Bounds.Y+row.Bounds.H {
		t.Errorf("a pinned hive shows no pin in its row: %+v", pin.Bounds)
	}
	home.PinnedAt = nil
	index(5, member(running("sess-lyra", "Lyra", 4*time.Minute+5*time.Second)))
	d.tt.SetSize(390, 844)
	put()
	if err := d.tt.Click(d.a.msg().NavBack()); err != nil {
		t.Fatal(err)
	}
	showAllPhoneSessions(d.a)
	put()
	shot("phone")
	same("phone")
}
