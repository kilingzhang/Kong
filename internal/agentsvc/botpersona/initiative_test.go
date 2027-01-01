package botpersona

import (
	"strings"
	"testing"
)

func TestCheckInTexts(t *testing.T) {
	own, asked := CheckIn(true, false), CheckIn(false, true)
	if !strings.Contains(own, "HEARTBEAT.md") || !strings.Contains(own, "End it with say") || strings.Contains(own, "pat") {
		t.Fatalf("a check-in of its own:\n%s", own)
	}
	if strings.Contains(asked, "HEARTBEAT.md") || strings.Contains(asked, "End it with say") || !strings.Contains(asked, "always answer") {
		t.Fatalf("one the user asked for:\n%s", asked)
	}
}

// What a Bot is told on its own turns, and what it and its helpers are told
// they have, says what the turn is for and names what there is. It spells
// out no tool call: every ability works without these words.
func TestTextsNameNoToolCalls(t *testing.T) {
	texts := map[string]string{
		"check-in": CheckIn(true, false), "pat": CheckIn(true, true), "news": News, "follow-up": Followup,
		"abilities": Abilities(), "helper abilities": HelperAbilities(), "guidance": Guidance,
		"job for the user": Job("Scout", "", "user", false), "job for the bot": Job("Scout", "", "me", false), "job for nobody": Job("Scout", "/tmp/talk.md", "none", true),
	}
	tools := []string{"session_list", "session_read", "session_send", "session_start", "bot_report", "bot_progress", "kong_api", "personal_apps", "glance", "recall", "bot_memory", "say(", "work("}
	for name, text := range texts {
		for _, tool := range tools {
			if strings.Contains(text, tool) {
				t.Errorf("%s names %q:\n%s", name, tool, text)
			}
		}
	}
	if !strings.Contains(Abilities(), OneRule) || !strings.Contains(HelperAbilities(), OneRule) {
		t.Fatal("the one thing a bot asks about first is gone")
	}
	for answer, want := range map[string]string{"user": "texted to the user exactly as you write it", "me": "goes to Scout, not to the user", "none": "only what you decide"} {
		if got := Job("Scout", "", answer, false); !strings.Contains(got, want) {
			t.Errorf("a helper that answers %q is told:\n%s", answer, got)
		}
	}
	// What the bot began itself stops where the user's own work begins.
	if own := Job("Scout", "", "none", true); strings.Contains(own, "merged into the main branch") || !strings.Contains(own, "never push, merge, release, or install") {
		t.Errorf("a helper of the bot's own work is told:\n%s", own)
	}
}

func TestIsQuietReply(t *testing.T) {
	for text, want := range map[string]bool{
		"": true, " \n": true, "(no output)": true, `"(No output)".`: true, "HEARTBEAT_OK": true, "nothing to report": true, "（no output）": true,
		"There was no output from the build.": false, "Your train is in an hour.": false,
	} {
		if IsQuietReply(text) != want {
			t.Errorf("IsQuietReply(%q) = %v", text, !want)
		}
	}
}
