package agentproto

import (
	"slices"
	"strconv"
	"testing"
)

func TestReactionsOnMessages(t *testing.T) {
	key := ReactionKey("t1", true, "I got  the job\n")
	if key != ReactionKey("t1", true, "I got the job") || key == ReactionKey("t1", false, "I got the job") {
		t.Fatal("a message is not known by who said what")
	}
	var all []BotReaction
	put := func(emoji string, remove, ok bool) {
		t.Helper()
		next, err := ApplyReaction(all, BotReactInput{Message: key, Emoji: emoji, Remove: remove})
		if (err == nil) != ok {
			t.Fatalf("%s, remove %v: %v", emoji, remove, err)
		}
		all = next
	}
	put("🎉", false, true)
	put("🎉", false, true)
	put("👀", false, true)
	put("nice", false, false)
	put("🔥", true, true)
	if got := ReactionsOn(all, key); !slices.Equal(got, []string{"🎉", "👀"}) {
		t.Fatalf("it carries %q", got)
	}
	put("🎉", true, true)
	put("👀", true, true)
	if len(all) != 0 {
		t.Fatalf("left over: %+v", all)
	}
	for r := range rune(maxReactionsOnMessage) {
		put(string('😀'+r), false, true)
	}
	put("👍", false, false)
	for i := range 2 * maxReactedMessages {
		all, _ = ApplyReaction(all, BotReactInput{Message: strconv.Itoa(i), Emoji: "👍"})
	}
	if len(all) != maxReactedMessages || ReactionsOn(all, key) != nil {
		t.Fatalf("%d messages are kept", len(all))
	}
}
