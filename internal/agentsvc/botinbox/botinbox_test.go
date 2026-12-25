//go:build !ios && !android

package botinbox

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestKeyKeepsAConversationTogether(t *testing.T) {
	first := agentproto.Inbound{Source: "email", From: "Amy@x.com", Subject: "Plans"}
	answer := agentproto.Inbound{Source: "email", From: "amy@x.com", Subject: "Re: 回复：  plans"}
	if Key(first) != Key(answer) {
		t.Fatalf("%q and %q", Key(first), Key(answer))
	}
	if other := (agentproto.Inbound{Source: "notification", Thread: "com.app:mum"}); AppOf(other) != "notification:com.app" || Key(other) != "notification:com.app:mum" {
		t.Fatalf("%q, %q", AppOf(other), Key(other))
	}
}

func TestParse(t *testing.T) {
	jobs := []Job{{"s1", "Rent"}}
	mail := agentproto.Inbound{Source: "email"}
	for out, want := range map[string]Decision{
		"Sure:\n```json\n{\"action\":\"ignore\",\"reason\":\"ad\"}\n```":                 {Action: Ignore, Reason: "ad"},
		`{"action":"notify","interrupt":true,"summary":"Rent  is\ndue"}`:                 {Action: Tell, Interrupt: true, Summary: "Rent is due"},
		`{"action":"existing_thread","threadId":"s1"}`:                                   {Action: Continue, JobID: "s1"},
		`{"action":"existing_thread","threadId":"someone-elses","title":"Reply to Amy"}`: {Action: Work, Title: "Reply to Amy"},
		`{"action":"delete_everything","interrupt":false,"summary":"x","threadId":"s1"}`: {Action: Tell, Summary: "x"},
	} {
		if got, ok := Parse(out, mail, jobs); !ok || got != want {
			t.Errorf("%s\n got %+v\nwant %+v", out, got, want)
		}
	}
	if _, ok := Parse("no idea", mail, jobs); ok {
		t.Error("words are no answer")
	}
	mail.JustTell = true
	if got, _ := Parse(`{"action":"new_thread"}`, mail, jobs); got.Action != Tell {
		t.Errorf("it works although it may only tell: %+v", got)
	}
}

func TestFallbackAndPrompt(t *testing.T) {
	for want, m := range map[string]agentproto.Inbound{
		Tell: {Source: "email", From: "amy@x.com", Subject: "Dinner?", Text: "Free tonight?"},
	} {
		if d := Fallback(m); d.Action != want || d.Summary != "Dinner?" {
			t.Errorf("%+v", d)
		}
	}
	for _, m := range []agentproto.Inbound{{Source: "email", From: "news@shop.com", Text: "Sale\n unsubscribe here"}, {Source: "notification", From: "Slack", Text: "hi"}} {
		if d := Fallback(m); d.Action != Ignore {
			t.Errorf("%+v is %s", m, d.Action)
		}
	}
	p := Prompt(agentproto.Inbound{Source: "notification", From: "Slack", Subject: "#design", Text: strings.Repeat("x", 9000)}, []Job{{"s1", "Icons"}}, "Likes tea", []string{"Ana is the designer"})
	for _, want := range []string{"notification another app showed", "- s1: Icons", "Likes tea", "- Ana is the designer", "From: Slack"} {
		if !strings.Contains(p, want) {
			t.Errorf("no %q", want)
		}
	}
	if strings.Contains(p, strings.Repeat("x", maxText+1)) {
		t.Error("it reads all of a long message")
	}
}
