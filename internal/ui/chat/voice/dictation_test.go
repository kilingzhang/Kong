package voice

import (
	"testing"
	"time"
)

func TestResolveTranscriptCommitCursorAndSpacing(t *testing.T) {
	// 1. Mid-sentence insertion in English draft adds boundary spaces automatically.
	res := ResolveTranscriptCommit(
		DraftSnapshot{BlockID: "b1", OwnerKey: "b1:s1", Text: "Please review this carefully", SelStart: 13, SelEnd: 13},
		"b1:s1",
		"Please review this carefully",
		"file now",
		"en-US",
	)
	if res.Kind != CommitOK || res.Text != "Please review file now this carefully" {
		t.Fatalf("unexpected English cursor insertion: %+v", res)
	}

	// 2. CJK -> CJK insertion adds NO stray spaces.
	res = ResolveTranscriptCommit(
		DraftSnapshot{BlockID: "b1", OwnerKey: "b1:s1", Text: "请帮我看代码", SelStart: 3, SelEnd: 3},
		"b1:s1",
		"请帮我看代码",
		"一下这个",
		"zh-Hans-CN",
	)
	if res.Kind != CommitOK || res.Text != "请帮我一下这个看代码" {
		t.Fatalf("unexpected CJK cursor insertion: %+v", res)
	}

	// 3. External paste before cursor during recording adjusts insertion offset cleanly!
	res = ResolveTranscriptCommit(
		DraftSnapshot{BlockID: "b1", OwnerKey: "b1:s1", Text: "Check  then fix", SelStart: 6, SelEnd: 6},
		"b1:s1",
		"Check [foo.go]  then fix",
		"this",
		"en-US",
	)
	if res.Kind != CommitOK || res.Text != "Check [foo.go] this then fix" {
		t.Fatalf("expected mapped cursor after external paste, got %+v", res)
	}

	// 4. Switching session before finish detects owner mismatch (never mutates wrong thread).
	res = ResolveTranscriptCommit(
		DraftSnapshot{BlockID: "b1", OwnerKey: "b1:s1", Text: "old", SelStart: 3, SelEnd: 3},
		"b1:s2",
		"new session draft",
		"hello",
		"en-US",
	)
	if res.Kind != CommitStale {
		t.Fatalf("expected stale commit when session changed, got %+v", res)
	}

	// 5. Blank transcript returns CommitEmpty without mutating draft.
	res = ResolveTranscriptCommit(
		DraftSnapshot{BlockID: "b1", OwnerKey: "b1:s1", Text: "Hello", SelStart: 5, SelEnd: 5},
		"b1:s1",
		"Hello",
		"   \n ",
		"en-US",
	)
	if res.Kind != CommitEmpty {
		t.Fatalf("expected empty commit on whitespace transcript, got %+v", res)
	}
}

func TestFormatRecordingClockAndSpeakableText(t *testing.T) {
	if txt, urg := FormatRecordingClock(2*time.Minute + 15*time.Second); txt != "02:15" || urg != 0 {
		t.Fatalf("unexpected normal clock: %q urg=%d", txt, urg)
	}
	if txt, urg := FormatRecordingClock(4*time.Minute + 40*time.Second); txt != "-0:20" || urg != 1 {
		t.Fatalf("unexpected warning clock: %q urg=%d", txt, urg)
	}
	if txt, urg := FormatRecordingClock(4*time.Minute + 53*time.Second); txt != "-0:07" || urg != 2 {
		t.Fatalf("unexpected critical clock: %q urg=%d", txt, urg)
	}
	if !HasSpeakableText("Hello **world** `code`") {
		t.Fatal("expected prose with markdown to remain speakable")
	}
	if HasSpeakableText("<assistant_citations>[a](b)</assistant_citations>") {
		t.Fatal("expected citation-only content to be non-speakable")
	}
}

func TestControllerConstruction(t *testing.T) {
	c := New(&fakeHost{stateDir: t.TempDir()})
	if c == nil || c.DictationPhase("b1") != PhaseIdle {
		t.Fatalf("expected idle initial phase")
	}
}
