package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
)

// The leader of a hive (docs/specs/hive.md 3, 7.2): the chat the person is in.

// TestAStuckLeadersWordsGoToItsStandIn: while the lead cannot go on, the
// composer says who hears the person instead, and why, and sends it there. The
// person can still name the lead.
func TestAStuckLeadersWordsGoToItsStandIn(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	r.Tasks = slices.Clone(r.Tasks[:3])
	why := agentproto.RoomWhyNoQuota.Text("usage limit reached, resets at 18:00")
	r.Members[0].Trouble, r.Members[0].Stuck, r.StandIn = why, why, "m2"
	recs = append(recs[:14:14], agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTrouble, Trouble: &agentproto.RoomTrouble{Member: "m1", Why: why}})
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	if !rt.hints(tx.RoomToStandInFmt("Lyra", tx.RoomLeadNoQuotaFmt("Jade"))) {
		t.Fatalf("the composer does not say that Lyra hears the message, and why; texts=%v", rt.tt.Texts())
	}
	rt.see(tx.RoomActivityTroubleFmt(tx.RoomWhyNoQuota()))
	rt.snapshot("lead-stuck-light")
	rt.tt.SetDark(true)
	rt.settle()
	rt.snapshot("lead-stuck-dark")
	rt.tt.SetDark(false)

	rt.typeAt()
	rt.snapshot("lead-stuck-card-light")
	rt.click(ui.RoleButton, "Jade")
	rt.settle()
	if got := rt.composed(); got != "@Jade " {
		t.Fatalf("the @ card does not name the lead: %q", got)
	}

	// Once the person said something the lead is tried again, yet somebody else
	// hears the person until it works.
	r.Members[0].Trouble = ""
	rt.put(r, recs)
	rt.settle()
	rt.snapshot("lead-stuck-before")
	rt.click(ui.RoleButton, tx.RoomDetails())
	rt.settle()
	rt.snapshot("lead-stuck-members-light")
	if !rt.lineOf("Jade", tx.RoomActivityTroubleFmt("")) {
		t.Fatalf("the list does not say that Jade is stuck; texts=%v", rt.tt.Texts())
	}
}

// lineOf reports whether some text on screen has both name's agent line and
// words.
func (rt *roomUITest) lineOf(name, words string) bool {
	info, ok := rt.tt.AccessByRole(ui.RoleButton, name)
	return ok && info.Bounds.H > 0 && slices.ContainsFunc(rt.tt.Texts(), func(s string) bool { return strings.Contains(s, words) })
}

// TestTheLeadersPageSaysWhyItStays: a click on a member opens its page. The
// lead's says that it is the chat itself, and ends the hive in place of taking
// it out; a helper's takes it out.
func TestTheLeadersPageSaysWhyItStays(t *testing.T) {
	rt := newRoomUITest(t, 1100, 760)
	r, recs := rt.workingRoom()
	rt.put(r, recs)
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	rt.click(ui.RoleButton, tx.RoomDetails())
	rt.settle()
	rt.see(tx.RoomLeadTagHere())
	rt.snapshot("lead-members-light")
	rt.click(ui.RoleButton, "Jade")
	rt.settle()
	rt.see(tx.RoomLeadNote(), tx.RoomMessageFmt("Jade"), tx.RoomOpenFullChat())
	if _, ok := rt.tt.AccessByRole(ui.RoleButton, tx.RoomRemoveMember()); ok {
		t.Fatal("the lead's page offers to take it out")
	}
	rt.snapshot("lead-page-light")
	rt.click(ui.RoleButton, tx.RoomEnd())
	rt.settle()
	rt.see(tx.RoomEndTitle())
	rt.click(ui.RoleButton, tx.RoomCancel())
	rt.settle()

	rt.toMembers()
	rt.click(ui.RoleButton, "Lyra")
	rt.settle()
	rt.see(tx.RoomMessageFmt("Lyra"), tx.RoomRemoveMember())
	if rt.tt.HasText(tx.RoomLeadNote()) {
		t.Fatal("Lyra's page says that it is this chat")
	}

	// A hive that ended has nothing left to end.
	r.State = agentproto.RoomStateEnded
	rt.put(r, recs)
	rt.toMembers()
	rt.click(ui.RoleButton, "Jade")
	rt.settle()
	if rt.tt.HasText(tx.RoomLeadNote()) {
		t.Fatal("the page offers to end a hive that ended")
	}
}

// toMembers goes from a member's page back to the details.
func (rt *roomUITest) toMembers() {
	rt.t.Helper()
	for _, info := range rt.tt.AccessAll() {
		// The bar's own way to the details is on the other side of the panel.
		if info.Role == ui.RoleButton && info.Name == rt.a.tx().RoomDetails() && info.Bounds.X > 700 && info.Bounds.W < 40 {
			rt.tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
			rt.settle()
			return
		}
	}
	rt.t.Fatal("no way back from the member's page")
}

// lastHelper shows a hive of the chat and one helper with nothing to do, whose
// finished work is in the hive's branch alone, and takes down what is asked of
// its computer.
func lastHelper(t *testing.T) (*devicePair, *heldRooms, *servedHive, *[]string) {
	d, rooms, h := hiveOnScreen(t, agentproto.Session{ID: "bot-work-1", ProjectID: deviceTestProj, Title: "Upload timeouts", Status: "idle", UserSelection: agentproto.NewUserSelectionProfile("codex", "", "", "")})
	h.room.Home = "bot-work-1"
	asked := &[]string{}
	d.gw.Handle("agent.room.members", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct{ Action, Member string }
		_ = json.Unmarshal(raw, &in)
		*asked = append(*asked, in.Action+" "+in.Member)
		return map[string]any{}, nil
	})
	h.room.Files, h.room.BaseBranch, h.room.Branch = agentproto.RoomFilesOwn, "main", "kong/"+h.room.ID
	h.room.Tasks = []agentproto.RoomTask{{
		ID: "t1", Title: "Raise the proxy limit", State: agentproto.RoomTaskDone, Holder: "m2", Merged: true, Commit: "4f2a9c1e77", ChangedSeq: 1,
		Changed: []string{"proxy.go", "proxy_test.go"},
	}}
	d.serve(h)
	return d, rooms, h, asked
}

// serve has the hive's computer tell of h as it is now.
func (d *devicePair) serve(h *servedHive) {
	raw, _ := json.Marshal(h.room)
	d.a.rooms().HandleServerEvent(localServerID, raw)
	d.settle()
}

// inChat reports whether the pane shows the hive's own chat again.
func (d *devicePair) inChat(h *servedHive) bool {
	ws := d.a.wsCtrl().EnsureLayout()
	blk := ws.Blocks[ws.ActiveWindow().FocusedBlockID]
	return blk != nil && blk.RoomID == "" && blk.SessionID == h.room.Home
}

// TestTheLastHelperTakesTheHiveWithIt: with nobody left beside it the chat is
// an ordinary chat again. Kong asks first only when finished work is not merged
// yet, and offers to merge it.
func TestTheLastHelperTakesTheHiveWithIt(t *testing.T) {
	t.Run("nothing to merge", func(t *testing.T) {
		d, rooms, h, asked := lastHelper(t)
		h.room.Brought, h.room.BroughtSeq = &agentproto.RoomBrought{Commit: "9e1", Files: []string{"proxy.go"}}, 2
		d.serve(h)
		tx := d.a.tx()
		d.press(ui.RoleButton, tx.RoomTasksTitle())
		d.press(ui.RoleButton, tx.RoomStartLeaveFmt("Mira"))
		rooms.answer()
		d.settle()
		if !slices.Equal(*asked, []string{"remove m2"}) || !d.inChat(h) {
			t.Fatalf("Mira goes at once, and the chat is back; asked %v, texts=%v", *asked, d.tt.Texts())
		}
	})

	t.Run("not now", func(t *testing.T) {
		d, rooms, h, asked := lastHelper(t)
		tx := d.a.tx()
		d.press(ui.RoleButton, tx.RoomTasksTitle())
		d.press(ui.RoleButton, tx.RoomStartLeaveFmt("Mira"))
		if len(*asked) != 0 || !d.tt.HasText(tx.RoomRemoveLastTitleFmt("Mira")) || !d.tt.HasText(tx.RoomRemoveLastUnmergedFmt(2, "main")) {
			t.Fatalf("nothing asks about the two files; asked %v, texts=%v", *asked, d.tt.Texts())
		}
		d.snapshot("hive-last-helper")
		d.press(ui.RoleButton, tx.RoomRemoveUnmerged())
		rooms.answer()
		d.settle()
		if !slices.Equal(*asked, []string{"remove m2"}) || !d.inChat(h) {
			t.Fatalf("the chat is not back; asked %v", *asked)
		}
	})

	t.Run("merge", func(t *testing.T) {
		d, rooms, h, asked := lastHelper(t)
		tx := d.a.tx()
		var answer agentchat.RoomBringResult
		var refused error
		d.gw.Handle("agent.room.bring", func(context.Context, string, json.RawMessage) (any, error) {
			*asked = append(*asked, "bring")
			return answer, refused
		})
		d.press(ui.RoleButton, tx.RoomTasksTitle())
		d.press(ui.RoleButton, tx.RoomStartLeaveFmt("Mira"))
		if _, ok := d.tt.AccessByRole(ui.RoleButton, tx.RoomRemoveMergeFmt("main")); !ok {
			t.Fatalf("nothing offers to merge into main; texts=%v", d.tt.Texts())
		}
		merge := func() {
			t.Helper()
			d.press(ui.RoleButton, tx.RoomRemoveMerge())
			for range 3 {
				rooms.answer()
				d.settle()
			}
		}
		// The answers stay side by side beside a branch with a long name.
		h.room.BaseBranch = "feature/one-place-for-every-upload-limit"
		d.serve(h)
		no, _ := d.tt.AccessByRole(ui.RoleButton, tx.RoomCancel())
		yes, ok := d.tt.AccessByRole(ui.RoleButton, tx.RoomRemoveMerge())
		if !ok || no.Bounds.Y != yes.Bounds.Y || yes.Bounds.X+yes.Bounds.W > 1100-no.Bounds.X {
			t.Fatalf("the answers do not fit: %+v to %+v", no.Bounds, yes.Bounds)
		}
		// What does not go in keeps Mira where it is.
		answer.Conflicts = []string{"proxy.go"}
		merge()
		if !slices.Equal(*asked, []string{"bring"}) || !d.tt.HasText(tx.RoomBringConflictFmt("proxy.go")) {
			t.Fatalf("a conflict does not show; asked %v, texts=%v", *asked, d.tt.Texts())
		}
		d.snapshot("hive-last-helper-conflict")
		answer.Conflicts, refused = nil, errors.New("a turn runs there")
		merge()
		if !slices.Equal(*asked, []string{"bring", "bring"}) || !d.tt.HasText(tx.RoomRemoveLastTitleFmt("Mira")) {
			t.Fatalf("a refused merge takes Mira out; asked %v", *asked)
		}
		refused, answer.Commit = nil, "9e1"
		merge()
		if !slices.Equal(*asked, []string{"bring", "bring", "bring", "remove m2"}) || !d.inChat(h) {
			t.Fatalf("merged, Mira goes and the chat is back; asked %v, texts=%v", *asked, d.tt.Texts())
		}
	})
}

// TestAPhoneAsksAboutTheLastHelper: the three answers stand under each other,
// each wide enough for a finger.
func TestAPhoneAsksAboutTheLastHelper(t *testing.T) {
	rt := newRoomUITest(t, 390, 844)
	desktop := false
	rt.a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	rt.tt.SetInsets(47, 0, 34, 0)
	r, recs := rt.workingRoom()
	r.Members = slices.Clone(r.Members[:2])
	r.Tasks = slices.Clone(r.Tasks[:1])
	rt.put(r, recs[:14])
	rt.a.openRoom(r.ID)
	rt.settle()
	tx := rt.a.tx()
	rt.click(ui.RoleButton, "Ledger CLI")
	rt.settle()
	rt.click(ui.RoleButton, tx.RoomStartLeaveFmt("Lyra"))
	rt.tt.Advance(time.Second)
	rt.settle()
	var last ui.Rect
	for _, name := range []string{tx.RoomRemoveMergeFmt("main"), tx.RoomRemoveUnmerged(), tx.RoomCancel()} {
		b, ok := rt.tt.AccessByRole(ui.RoleButton, name)
		if !ok || b.Bounds.W < 300 || b.Bounds.H < 34 || b.Bounds.Y <= last.Y {
			t.Fatalf("%q stands at %+v, under %+v", name, b.Bounds, last)
		}
		last = b.Bounds
	}
	rt.snapshot("phone-last-helper-light")
	rt.click(ui.RoleButton, tx.RoomCancel())
	rt.settle()
	rt.click(ui.RoleButton, "Jade")
	rt.settle()
	rt.see(tx.RoomLeadNote(), tx.RoomEnd())
	rt.snapshot("phone-lead-page-light")
}
