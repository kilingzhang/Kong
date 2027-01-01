package main

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
)

// words is where the text that holds part stands in the pane.
func (rt *roomUITest) words(part string) ui.Rect {
	rt.t.Helper()
	for _, info := range rt.tt.AccessAll() {
		if info.Bounds.X > 290 && info.Role == ui.RoleText && strings.Contains(info.Name, part) {
			return info.Bounds
		}
	}
	rt.t.Fatalf("%q is not on screen", part)
	return ui.Rect{}
}

// drag selects from one place in the pane to another.
func (rt *roomUITest) drag(x, y, toX, toY float32) {
	rt.tt.Press(ui.Point{X: x, Y: y}, 0)
	rt.tt.MoveTo(ui.Point{X: (x + toX) / 2, Y: (y + toY) / 2})
	rt.tt.MoveTo(ui.Point{X: toX, Y: toY})
	rt.tt.Release(ui.Point{X: toX, Y: toY})
	rt.tt.Frame()
	rt.tt.Frame()
}

// copied is what the copy shortcut puts on the clipboard.
func (rt *roomUITest) copied() string {
	rt.tt.SetClipboard("")
	rt.tt.Command("copy")
	return rt.tt.Clipboard()
}

// bar presses a button of the bar at the selected text.
func (rt *roomUITest) bar(name string) {
	rt.t.Helper()
	cite, ok := rt.tt.AccessByRole(ui.RoleButton, rt.a.tx().AgentCiteSelection())
	if !ok {
		rt.t.Fatal("no bar at the selected text")
	}
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == name && info.Bounds.Y == cite.Bounds.Y {
			rt.tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
			rt.settle()
			return
		}
	}
	rt.t.Fatalf("no %q in the bar", name)
}

// The words of a hive can be selected and copied as in any chat, across
// messages too, and without what only stands beside them.
func TestTheWordsOfAHiveCanBeCopied(t *testing.T) {
	rt := newRoomUITest(t, 1240, 860)
	rt.put(rt.workingRoom())
	rt.a.openRoom(roomUITestID)
	rt.settle()

	one := rt.words("Got it, plain text.")
	rt.drag(one.X+1, one.Y+one.H/2, one.X+one.W-1, one.Y+one.H/2)
	if got := rt.copied(); got != "Got it, plain text. Sums are next." {
		t.Fatalf("copied %q", got)
	}
	rt.snapshot("select-one")
	rt.tt.SetClipboard("")
	rt.bar(rt.a.tx().ChatSelectionCopy())
	if got := rt.tt.Clipboard(); got != "Got it, plain text. Sums are next." {
		t.Fatalf("the bar copied %q", got)
	}

	rt.tt.RightClickAt(ui.Point{X: one.X + 20, Y: one.Y + one.H/2})
	if menu := rt.tt.Menu(); len(menu) == 0 || menu[0] != "Copy" {
		t.Errorf("a right click on selected text offers %q", menu)
	}
	rt.tt.CloseMenu()

	from := rt.words("Looks good so far.")
	rt.drag(from.X+1, from.Y+from.H/2, one.X+one.W-1, one.Y+one.H/2)
	got := rt.copied()
	if !strings.HasPrefix(got, "Looks good so far. Keep the report plain text.") || !strings.HasSuffix(got, "Got it, plain text. Sums are next.") {
		t.Fatalf("copied across two messages %q", got)
	}
	if strings.Contains(got, "Lyra") || strings.Contains(got, ":") {
		t.Fatalf("copied the name or the time as well: %q", got)
	}
	rt.snapshot("select-two")
}

// A quote lands in the hive's own message box, after what is written there,
// and calls nobody.
func TestAQuoteGoesIntoTheHivesMessage(t *testing.T) {
	rt := newRoomUITest(t, 1240, 860)
	r, recs := rt.workingRoom()
	recs = append(recs, agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "Please check the sums with @Lyra first."}})
	rt.put(r, recs)
	rt.a.openRoom(roomUITestID)
	rt.settle()
	box := rt.composer()
	rt.tt.ClickAt(ui.Point{X: box.X + 20, Y: box.Y + box.H/2})
	rt.tt.Type("About this:")
	rt.settle()

	at := rt.words("Please check the sums")
	rt.drag(at.X+1, at.Y+at.H/2, at.X+at.W-1, at.Y+at.H/2)
	rt.bar(rt.a.tx().AgentCiteSelection())
	if got, want := rt.composed(), "About this:\n\n> Please check the sums with Lyra first.\n\n"; got != want {
		t.Fatalf("the message is %q, want %q", got, want)
	}
	if rt.a.chatCtrl().Selecting(rt.a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID) {
		t.Fatal("the text stayed selected after it was quoted")
	}
	rt.tt.Type("Is that done?")
	rt.settle()
	if got := rt.composed(); !strings.HasSuffix(got, "first.\n\nIs that done?") {
		t.Fatalf("typing went on at another place: %q", got)
	}
	rt.snapshot("select-quoted")
}

// What comes in leaves the selected text where it is.
func TestSelectedWordsStayWhileAHiveGoesOn(t *testing.T) {
	rt := newRoomUITest(t, 1240, 860)
	r, recs := rt.longRoom()
	recs = append(recs, agentproto.RoomRecord{Author: "m1", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "The words to keep."}})
	rt.put(r, recs)
	rt.a.openRoom(roomUITestID)
	rt.settle()
	at := rt.words("The words to keep.")
	rt.drag(at.X+1, at.Y+at.H/2, at.X+at.W-1, at.Y+at.H/2)
	for range 3 {
		recs = append(recs, agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: strings.Repeat("More came in. ", 30)}})
	}
	rt.put(r, recs)
	rt.settle()
	rt.tt.Advance(time.Second)
	rt.tt.Frame()
	if now := rt.words("The words to keep."); now.Y < at.Y-1 || now.Y > at.Y+1 {
		t.Fatalf("the selected text went from %v to %v", at.Y, now.Y)
	}
	if got := rt.copied(); got != "The words to keep." {
		t.Fatalf("copied %q", got)
	}
}

// What the panel beside the conversation says can be copied too.
func TestTheHivesDetailsCanBeCopied(t *testing.T) {
	rt := newRoomUITest(t, 1240, 860)
	rt.put(rt.workingRoom())
	rt.a.openRoom(roomUITestID)
	rt.settle()
	rt.click(ui.RoleButton, rt.a.tx().RoomDetails())
	rt.settle()
	var at ui.Rect
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleText && info.Bounds.X > 930 && strings.HasPrefix(info.Name, "Build a small ledger CLI") {
			at = info.Bounds
		}
	}
	rt.drag(at.X+1, at.Y+5, at.X+at.W-1, at.Y+at.H-5)
	if got := rt.copied(); !strings.HasPrefix(got, "Build a small ledger CLI") || !strings.HasSuffix(got, "Add tests.") {
		t.Fatalf("copied %q", got)
	}
	rt.snapshot("select-details")
}

// A long message with all kinds of text in it is copied as it reads.
func TestALongMessageIsCopiedAsItReads(t *testing.T) {
	rt := newRoomUITest(t, 1240, 860)
	r, recs := rt.workingRoom()
	recs = append(recs, agentproto.RoomRecord{Author: "m2", Kind: agentproto.RoomRecordSay, Say: &agentproto.RoomSay{Text: "First the plan.\n\n- one point\n- another point\n\n```go\nfunc sum() int {\n\treturn 1\n}\n```\n\nThat is all."}})
	rt.put(r, recs)
	rt.a.openRoom(roomUITestID)
	rt.tt.SetDark(true)
	rt.settle()
	from, to := rt.words("First the plan."), rt.words("That is all.")
	rt.drag(from.X+1, from.Y+from.H/2, to.X+to.W-1, to.Y+to.H/2)
	got := rt.copied()
	for _, part := range []string{"First the plan.", "one point\n", "another point\n", "func sum() int {\n\treturn 1\n}", "That is all."} {
		if !strings.Contains(got, part) {
			t.Errorf("%q is missing from what was copied: %q", part, got)
		}
	}
	rt.snapshot("select-long-dark")
}

// A long press on a phone offers to copy the whole message.
func TestAPhoneCopiesAMessageOfAHive(t *testing.T) {
	rt := newRoomUITest(t, 390, 844)
	rt.tt.SetInsets(47, 0, 34, 0)
	rt.put(rt.workingRoom())
	rt.a.openRoom(roomUITestID)
	rt.settle()
	var at ui.Rect
	for _, info := range rt.tt.AccessAll() {
		if info.Role == ui.RoleText && strings.HasPrefix(info.Name, "Got it, plain text.") {
			at = info.Bounds
		}
	}
	// A right click opens what a long press does.
	rt.tt.RightClickAt(ui.Point{X: at.X + 20, Y: at.Y + at.H/2})
	rt.settle()
	rt.snapshot("select-phone")
	rt.click(ui.RoleButton, rt.a.tx().AgentCopyMessage())
	if got := rt.tt.Clipboard(); got != "Got it, plain text. Sums are next." {
		t.Fatalf("copied %q", got)
	}
}
