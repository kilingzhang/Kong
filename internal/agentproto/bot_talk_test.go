package agentproto

import "testing"

func TestRepeatsReply(t *testing.T) {
	for _, c := range []struct {
		name, earlier, later string
		want                 bool
	}{
		{"the same", "There are 66 days left until March 1.", "There are 66 days left until March 1!", true},
		{"restated", "The build passed, all 212 tests are green now", "ok the build passed, all 212 tests are green", true},
		{"in Chinese", "明天下午三点以后你都有空，可以约那个时候", "明天下午三点以后你都有空，可以约", true},
		{"news in it", "The build passed.", "The build passed. The deploy failed though: the disk on the server is full, so I cleared the cache and started it again.", false},
		{"a new number", "Still on it, 3 of 5 files are done", "Still on it, 4 of 5 files are done", false},
		{"another thing", "The build passed, all green.", "Your flight moved to 18:40, gate B7.", false},
		{"too short to tell", "ok", "ok", false},
	} {
		if got := RepeatsReply(c.earlier, c.later); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestIsReactionEmoji(t *testing.T) {
	for _, s := range []string{"🎉", "❤️", "👍🏽", "🫡", "👩‍💻", "🇯🇵", "💯"} {
		if !IsReactionEmoji(s) {
			t.Errorf("%q is refused", s)
		}
	}
	for _, s := range []string{"", "ok", "🎉 yes", "+1", "🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉🎉"} {
		if IsReactionEmoji(s) {
			t.Errorf("%q is taken", s)
		}
	}
}
