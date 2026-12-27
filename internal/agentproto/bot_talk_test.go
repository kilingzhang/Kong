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

// Work nobody asked for runs at medium unless the bot says otherwise, and
// never above the effort picked for the bot's agent.
func TestOwnWorkEffort(t *testing.T) {
	for _, tc := range []struct{ own, agent, want string }{
		{"", "xhigh", "medium"},
		{"", "persistent", "medium"},
		{"", "high", "medium"},
		{"", "medium", "medium"},
		{"", "low", "low"},
		{"", "minimal", "minimal"},
		{"", "", "medium"},
		{"low", "high", "low"},
		{"high", "medium", "medium"},
		{"high", "xhigh", "high"},
		{BotOwnEffortAgent, "persistent", "persistent"},
		{BotOwnEffortAgent, "", ""},
		{" Medium ", " HIGH ", "medium"},
	} {
		if got := (Bot{OwnEffort: tc.own}).OwnWorkEffort(tc.agent); got != tc.want {
			t.Errorf("own effort %q, agent %q: got %q, want %q", tc.own, tc.agent, got, tc.want)
		}
	}
}

// An effort a model does not have becomes the next it has, upward first, and
// never past the one picked for the bot.
func TestFitEffort(t *testing.T) {
	noMedium := []string{"low", "high", "max", "ultra", "persistent"}
	for _, tc := range []struct {
		supported   []string
		want, limit string
		got         string
	}{
		{nil, "medium", "persistent", "medium"},
		{[]string{"low", "medium", "high"}, "medium", "high", "medium"},
		{noMedium, "medium", "persistent", "high"},
		{noMedium, "medium", "max", "high"},
		{noMedium, "medium", "low", "low"},
		{[]string{"minimal", "low", "xhigh"}, "medium", "xhigh", "low"},
		{[]string{"max", "ultra"}, "medium", "ultra", "ultra"},
		{noMedium, "", "persistent", ""},
	} {
		if got := FitEffort(tc.supported, tc.want, tc.limit); got != tc.got {
			t.Errorf("FitEffort(%v, %q, %q) = %q, want %q", tc.supported, tc.want, tc.limit, got, tc.got)
		}
	}
}
