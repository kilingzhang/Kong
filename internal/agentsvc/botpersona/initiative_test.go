package botpersona

import (
	"slices"
	"strings"
	"testing"
)

func TestCheckInTexts(t *testing.T) {
	own, asked := CheckIn(true, false), CheckIn(false, true)
	if !strings.Contains(own, "HEARTBEAT.md") || !strings.Contains(own, `"quiet"`) || strings.Contains(own, "tapped") {
		t.Fatalf("a check-in of its own:\n%s", own)
	}
	if strings.Contains(asked, "HEARTBEAT.md") || strings.Contains(asked, `"quiet"`) || !strings.Contains(asked, "always answer") {
		t.Fatalf("one the user asked for:\n%s", asked)
	}
}

func TestParseTriage(t *testing.T) {
	got, ok := ParseTriage("Sure:\n```json\n[{\"n\":1,\"action\":\"ignore\"},{\"n\":3,\"action\":\"work\",\"interrupt\":true,\"reason\":\" broken \"},{\"n\":9,\"action\":\"work\"}]\n```", 4)
	want := []Triaged{{Action: TriageIgnore}, {Action: TriageNotify}, {Action: TriageWork, Interrupt: true, Reason: "broken"}, {Action: TriageNotify}}
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("ParseTriage = %+v, %v", got, ok)
	}
	if got, ok := ParseTriage(`[{"n":1,"action":"explode","interrupt":true}]`, 1); !ok || got[0].Action != TriageNotify {
		t.Fatalf("an unknown action = %+v, %v", got, ok)
	}
	for _, out := range []string{"", "I cannot", "[]", "[1,2]", `{"n":1}`} {
		if got, ok := ParseTriage(out, 1); ok {
			t.Fatalf("ParseTriage(%q) = %+v", out, got)
		}
	}
}

func TestTriagePromptNumbersTheNews(t *testing.T) {
	p := TriagePrompt([]string{"a\nb", "c"}, strings.Repeat("x", maxTriageAbout+50), []string{"Rent is due"})
	if !strings.HasSuffix(p, "Entries:\n1. a b\n2. c") || strings.Contains(p, strings.Repeat("x", maxTriageAbout+1)) {
		t.Fatalf("prompt:\n%s", p)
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
