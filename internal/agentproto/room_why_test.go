package agentproto

import (
	"slices"
	"testing"
)

func TestRoomWhyReadsBack(t *testing.T) {
	for w := RoomWhyOther + 1; int(w) < len(roomWhys); w++ {
		args := []string{"Oak", "the model is busy: try later"}[:len(roomWhys[w])-1]
		got, back := ParseRoomWhy(w.Text(args...))
		if got != w || !slices.Equal(back, args) {
			t.Errorf("%q reads back as %d %q, not %d %q", w.Text(args...), got, back, w, args)
		}
	}
}

// A reason inside another one stays that one's argument.
func TestRoomWhyKeepsAReasonInsideAnother(t *testing.T) {
	inner := RoomWhyCannotGoOn.Text("Oak", RoomWhySessionGone.Text())
	if w, args := ParseRoomWhy(RoomWhyTaskWaits.Text("Sign in", inner)); w != RoomWhyTaskWaits || !slices.Equal(args, []string{"Sign in", inner}) {
		t.Errorf("a task that waits reads as %d %q", w, args)
	}
}

func TestRoomWhyLeavesOtherWordsAlone(t *testing.T) {
	for _, text := range []string{"", "the tests need a database", "you stopped ", "its session is gone too"} {
		if w, _ := ParseRoomWhy(text); w != RoomWhyOther {
			t.Errorf("%q reads as Kong's reason %d", text, w)
		}
	}
}
