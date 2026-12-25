//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"
)

// Every batch of streamed text is encoded, sent and drawn with a whole window
// on each device, so a fast reply must not send one per word; its first words
// must not wait for that.
func TestStreamedTextGoesOutAFewTimesASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		text := map[string]*strings.Builder{"a": {}, "b": {}}
		first := map[string]time.Duration{}
		sent := map[string]int{}
		b := NewDeltaBatcher(func(ev agentproto.SessionEvent) {
			if sent[ev.ItemID]++; sent[ev.ItemID] == 1 {
				first[ev.ItemID] = time.Since(start)
			}
			text[ev.ItemID].WriteString(ev.Delta)
		})
		add := func(session, item, word string) {
			b.Add(agentproto.SessionEvent{SessionID: session, TurnID: "t", ItemID: item, Type: "agent_delta", Delta: word})
		}
		want := map[string]string{}
		for i := range 200 { // two seconds, a word each 10 ms
			word := fmt.Sprintf("w%d ", i)
			add("s1", "a", word)
			want["a"] += word
			if i >= 103 { // another chat starts while the first one streams
				add("s2", "b", word)
				want["b"] += word
			}
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
		}
		b.Close()

		if first["a"] > 20*time.Millisecond {
			t.Errorf("the first words took %v", first["a"])
		}
		if late := first["b"] - 1030*time.Millisecond; late > 20*time.Millisecond {
			t.Errorf("the first words of the second chat took %v", late)
		}
		if sent["a"] > 24 {
			t.Errorf("two seconds of text went out in %d events", sent["a"])
		}
		for item := range want {
			if text[item].String() != want[item] {
				t.Errorf("%s: the text changed on the way: %q", item, text[item])
			}
		}
	})
}
