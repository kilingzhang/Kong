package chat

import (
	"testing"

	"kong/internal/agentproto"
)

func TestAgentPromptTitleText(t *testing.T) {
	ctrl, _ := newTestChatController(newFakeChatHost())
	ctrl.State.StatCaches.SkillsByProject["proj-1"] = []agentproto.SkillMeta{
		{Name: "slides", Path: "/repo/.agents/skills/slides/SKILL.md", Enabled: true},
	}
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{name: "strips a known skill token", in: "plan the deck $slides now", want: "plan the deck now"},
		{name: "collapses the spaces a token leaves", in: "plan  $slides  the deck", want: "plan the deck"},
		{name: "keeps an unknown dollar word", in: "costs $100", want: "costs $100"},
		{name: "keeps a skill-less prompt", in: "plan the deck", want: "plan the deck"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ctrl.agentPromptTitleText(nil, nil, tc.in, "proj-1", ""); got != tc.want {
				t.Fatalf("agentPromptTitleText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
	if got := ctrl.agentPromptTitleText(nil, nil, "$slides", "proj-1", ""); got != "" {
		t.Fatalf("a prompt that is only a skill token gave %q", got)
	}
}
