package agentproto

import (
	"slices"
	"testing"
)

func TestMentionedMembers(t *testing.T) {
	members := []RoomMember{{ID: "m1", Name: "Jade"}, {ID: "m2", Name: "Opal"}, {ID: "m3", Name: "Opal-2"}, {ID: "m4", Name: "Onyx", Left: true}}
	for text, want := range map[string][]string{
		"@Jade look at this":            {"m1"},
		"@jade, and @Opal too":          {"m1", "m2"},
		"请@Opal看看，再问问@Jade。":            {"m2", "m1"},
		"@Opal-2 has it":                {"m3"},
		"@m2 has it":                    {"m2"},
		"@Jade @Jade":                   {"m1"},
		"write to me@jade.com":          nil,
		"mail jade@Opal and @Jadestone": nil,
		"@Onyx has left":                nil,
		"no one here, only an @":        nil,
	} {
		if got := MentionedMembers(text, members); !slices.Equal(got, want) {
			t.Errorf("MentionedMembers(%q) = %v, want %v", text, got, want)
		}
	}
	if at := RoomMentions("ask @Opal", members); len(at) != 1 || at[0].Start != 4 || at[0].End != 9 {
		t.Errorf("RoomMentions places @Opal at %+v", at)
	}
}
