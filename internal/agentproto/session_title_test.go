package agentproto

import "testing"

func TestTitleOfAChat(t *testing.T) {
	var s Session
	want := func(step, title string, auto, written, wants bool) {
		t.Helper()
		if s.Title != title || s.TitleAuto != auto || s.TitleWritten != written || s.WantsPlaceholderTitle() != wants {
			t.Fatalf("%s: title %q, auto %t, written %t, wants a placeholder %t", step, s.Title, s.TitleAuto, s.TitleWritten, s.WantsPlaceholderTitle())
		}
	}
	want("a new chat", "", false, false, true)
	s.SetPlaceholderTitle("Fix the login page, it")
	want("the first message", "Fix the login page, it", true, false, false)
	s.SetPlaceholderTitle("And the logout page")
	want("the second message", "Fix the login page, it", true, false, false)

	s.TitlePending = true
	s.SetTitle("Login redirect loop", true)
	want("the written title", "Login redirect loop", false, true, false)
	if s.TitlePending {
		t.Fatal("a chat with its title still waits for it")
	}
	s.SetUpstreamTitle("Login redirect loop")
	want("its echo from the agent", "Login redirect loop", false, true, false)

	s.TitleOutdated = true
	want("a rewind to the start", "Login redirect loop", false, true, true)
	s.SetPlaceholderTitle("Write the release notes")
	want("another first message", "Write the release notes", true, false, false)
	s.SetTitle("Release notes", true)
	s.SetUpstreamTitle("My release")
	want("a name given in the agent's own app", "My release", false, false, false)
}
