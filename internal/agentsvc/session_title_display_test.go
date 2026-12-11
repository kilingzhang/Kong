package agentsvc

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/citation"
)

const titleTestReferenceWire = `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`

func TestDeriveSessionTitleHidesPromptReferences(t *testing.T) {
	const wire = `<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference>`
	got := deriveSessionTitle(wire + " 再检查日志")
	if strings.Contains(got, "session_") {
		t.Fatalf("derived title leaked wire text: %q", got)
	}
	if want := "排查设备卡死 再检查日志"; got != want {
		t.Fatalf("derived title = %q, want %q", got, want)
	}

	untitled := deriveSessionTitle(`<session_reference>{"session_id":"s-1","thread_id":"t-1","agent_type":"codex","server_id":"local"}</session_reference>`)
	if untitled != "" {
		t.Fatalf("reference without a title must not become a session title, got %q", untitled)
	}
}

func TestUpstreamSessionTitleHidesPromptReferences(t *testing.T) {
	got := UpstreamSessionTitle("  排查 " + titleTestReferenceWire + " 的日志  ")
	if want := "排查 排查设备卡死 的日志"; got != want {
		t.Fatalf("UpstreamSessionTitle() = %q, want %q", got, want)
	}
	if got := UpstreamSessionTitle(`<session_reference>{"session_id":"s-1"}</session_reference>`); got != "" {
		t.Fatalf("a name made only of unusable wire text must not become a title, got %q", got)
	}
}

func TestSanitizeGeneratedSessionTitleHidesPromptReferences(t *testing.T) {
	got := SanitizeGeneratedSessionTitle("排查 " + titleTestReferenceWire + " 的日志。")
	if want := "排查 排查设备卡死 的日志"; got != want {
		t.Fatalf("SanitizeGeneratedSessionTitle() = %q, want %q", got, want)
	}
	quote := citation.Serialize(citation.Citation{
		Version: citation.Version, EnvironmentID: "env", ThreadID: "thread", MessageID: "msg",
		Text: "引用原文", Start: 0, End: 4,
	})
	if got, want := SanitizeGeneratedSessionTitle("对比 "+quote+" 的实现"), "对比 引用原文 的实现"; got != want {
		t.Fatalf("SanitizeGeneratedSessionTitle() = %q, want %q", got, want)
	}
	// A complete reference still names its session, so it stays a usable title.
	if got, want := SanitizeGeneratedSessionTitle(titleTestReferenceWire), "排查设备卡死"; got != want {
		t.Fatalf("SanitizeGeneratedSessionTitle() = %q, want %q", got, want)
	}
	if got := SanitizeGeneratedSessionTitle(`<session_reference>{"session_id":"s-1"}</session_reference>`); got != "" {
		t.Fatalf("a title made only of unusable wire text must be rejected, got %q", got)
	}
}

func TestSessionTitlePromptsHideStoredReferences(t *testing.T) {
	sess := agentproto.Session{Title: "排查 " + titleTestReferenceWire + " 的日志"}
	regenerate := (&Service{}).sessionTitlePrompt(sess, true)
	if strings.Contains(regenerate, "session_") {
		t.Fatalf("regeneration prompt leaked the stored wire text: %q", regenerate)
	}
	if !strings.Contains(regenerate, `The previous title was "排查 排查设备卡死 的日志".`) {
		t.Fatalf("regeneration prompt does not name the readable title: %q", regenerate)
	}
	if got, want := ForkPlaceholderTitle(sess.Title), "排查 排查设备卡死 的日志 (Fork)"; got != want {
		t.Fatalf("ForkPlaceholderTitle() = %q, want %q", got, want)
	}
	if got, want := ForkPlaceholderTitle(sess.Title+" (Fork)"), "排查 排查设备卡死 的日志 (Fork)"; got != want {
		t.Fatalf("ForkPlaceholderTitle() of an existing fork = %q, want %q", got, want)
	}
}

func TestDeriveSessionTitleHidesSystemEventReference(t *testing.T) {
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind: agentproto.TurnItemSourceSessionWake, Title: "唤醒 " + titleTestReferenceWire, Detail: "检查日志",
	})
	got := deriveSessionTitle(prompt)
	if strings.Contains(got, "session_") {
		t.Fatalf("system event title leaked wire text: %q", got)
	}
	if want := "唤醒 排查设备卡死"; got != want {
		t.Fatalf("derived title = %q, want %q", got, want)
	}
}
