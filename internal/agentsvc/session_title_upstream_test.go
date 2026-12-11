//go:build !ios && !android

package agentsvc_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

const upstreamTitleReferenceWire = `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`

func TestUpstreamThreadNameIsStoredWithoutPromptReferences(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))

	proj, _, err := svc.AddProject("TitleTest", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Original", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID("th-title")
	}); err != nil {
		t.Fatal(err)
	}

	svc.HandleUpstreamThreadNameUpdated("th-title", "排查 "+upstreamTitleReferenceWire+" 的日志")
	stored, _, ok := svc.FindSession(sess.ID)
	if !ok {
		t.Fatal("session not found after the upstream rename")
	}
	if strings.Contains(stored.Title, "session_") {
		t.Fatalf("stored title leaked the upstream wire text: %q", stored.Title)
	}
	want := "排查 排查设备卡死 的日志"
	if stored.Title != want {
		t.Fatalf("stored title = %q, want %q", stored.Title, want)
	}

	// A complete reference still names its session, so it remains a usable name.
	svc.HandleUpstreamThreadNameUpdated("th-title", upstreamTitleReferenceWire)
	if stored, _, _ := svc.FindSession(sess.ID); stored.Title != "排查设备卡死" {
		t.Fatalf("stored title = %q, want the referenced session name", stored.Title)
	}

	svc.HandleUpstreamThreadNameUpdated("th-title", `<session_reference>{"session_id":"s-1"}</session_reference>`)
	if stored, _, _ := svc.FindSession(sess.ID); stored.Title != "排查设备卡死" {
		t.Fatalf("a name made only of unusable wire text must be ignored, stored title = %q", stored.Title)
	}
}

func TestSessionProposalDerivedTitleHidesPromptReferences(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proposal, err := svc.CreateSessionProposal("", agentproto.SessionProposalMeta{
		Prompt: "排查 " + upstreamTitleReferenceWire + " 的日志\n第二行",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(proposal.Title, "session_") {
		t.Fatalf("derived proposal title leaked wire text: %q", proposal.Title)
	}
	if want := "排查 排查设备卡死 的日志"; proposal.Title != want {
		t.Fatalf("derived proposal title = %q, want %q", proposal.Title, want)
	}

	// The 60-rune cap must not cut a multi-byte character in half.
	long, err := svc.CreateSessionProposal("", agentproto.SessionProposalMeta{
		Prompt: strings.Repeat("中文标题", 30),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(long.Title) || utf8.RuneCountInString(long.Title) != 60 {
		t.Fatalf("derived proposal title is not a valid 60-rune prefix: %q", long.Title)
	}
}
