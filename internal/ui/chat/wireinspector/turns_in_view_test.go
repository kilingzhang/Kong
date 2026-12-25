package wireinspector

import (
	"fmt"
	"testing"
)

// The list of turns draws those in view, however many the chat has.
func TestManyTurnsDrawOnlyWhatIsInView(t *testing.T) {
	few := newWireRenderHarness(t, 520, 800, true, "", nil)
	many := newWireRenderHarness(t, 520, 800, true, "", func(st *SessionState) {
		base := st.Snapshot.Turns[1]
		for i := range 1000 {
			turn := base
			turn.Index, turn.TurnID = 10+i, fmt.Sprintf("tt-%d", i)
			st.Snapshot.Turns = append(st.Snapshot.Turns, turn)
		}
	})
	if a, b := len(few.tt.Texts()), len(many.tt.Texts()); b <= a || b > a+400 {
		t.Errorf("%d texts drawn for 1,000 more turns, %d without them", b, a)
	}
}
