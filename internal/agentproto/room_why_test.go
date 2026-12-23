package agentproto

import (
	"slices"
	"testing"
)

func TestRoomWhyReadsBack(t *testing.T) {
	for w := RoomWhyNobodyCould; int(w) < len(roomWhys); w++ {
		args := []string{"Oak", "the model is busy: try later"}[:len(roomWhys[w])-1]
		got, back := ParseRoomWhy(w.Text(args...))
		if got != w || !slices.Equal(back, args) {
			t.Errorf("%q reads back as %d %q, not %d %q", w.Text(args...), got, back, w, args)
		}
	}
}

func TestRoomWhyLeavesOtherWordsAlone(t *testing.T) {
	for _, text := range []string{"", "the tests need a database", "you stopped ", "its session is gone too"} {
		if w, _ := ParseRoomWhy(text); w != RoomWhyOther {
			t.Errorf("%q reads as Kong's reason %d", text, w)
		}
	}
}
