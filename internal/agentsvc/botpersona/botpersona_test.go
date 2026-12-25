package botpersona

import (
	"strings"
	"testing"
)

func TestParseSideReply(t *testing.T) {
	for _, c := range []struct {
		out  string
		want SideReply
		ok   bool
	}{
		{"CHAT\nalmost there, two pages left", SideReply{Text: "almost there, two pages left"}, true},
		{"**WORK**: got it, blue then", SideReply{Text: "got it, blue then", Work: true}, true},
		{"work\n好，改成蓝色", SideReply{Text: "好，改成蓝色", Work: true}, true},
		{"CHAT", SideReply{}, false},
		{"Chatting is fun", SideReply{}, false},
		{"almost there", SideReply{}, false},
		{"CHAT\n" + strings.Repeat("a", MaxSideReplyRunes+1), SideReply{}, false},
	} {
		if got, ok := ParseSideReply(c.out); got != c.want || ok != c.ok {
			t.Errorf("ParseSideReply(%.30q) = %+v, %v; want %+v, %v", c.out, got, ok, c.want, c.ok)
		}
	}
}

func TestIsYes(t *testing.T) {
	for answer, want := range map[string]bool{"YES": true, "**Yes**": true, "\"yes\".": true, "NO": false, "yesterday": false, "": false, "No, yes would be wrong": false} {
		if IsYes(answer) != want {
			t.Errorf("IsYes(%q) = %v", answer, !want)
		}
	}
	if p := CommitmentPrompt(strings.Repeat("x", 5000) + " I'll look"); len(p) > 2500 || !strings.Contains(p, "I'll look") {
		t.Errorf("the end of a long reply is what counts; the prompt has %d bytes", len(p))
	}
}

func TestCharacterNamesTheBot(t *testing.T) {
	if got := Character("Scout"); strings.Contains(got, "{name}") || strings.Contains(got, "Alma") || !strings.HasPrefix(got, "You are Scout:") {
		t.Errorf("Character = %.80q", got)
	}
}
