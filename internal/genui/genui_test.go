package genui

import (
	"strings"
	"testing"
)

func TestSplitAnswerPlainText(t *testing.T) {
	segments, trimmed := SplitAnswer("Just an answer.")
	if trimmed || len(segments) != 1 || segments[0].Ref != nil || segments[0].Text != "Just an answer." {
		t.Fatalf("SplitAnswer = %+v, trimmed %v", segments, trimmed)
	}
}

func TestSplitAnswerReference(t *testing.T) {
	text := "Before.\n" + EntityStart + EntityKindVisualize + EntitySep +
		`{"path":"/tmp/chart.html","mode":"wide","title":"Revenue"}` + EntityEnd + "\nAfter."
	segments, trimmed := SplitAnswer(text)
	if trimmed {
		t.Fatal("a complete reference was trimmed")
	}
	if len(segments) != 3 {
		t.Fatalf("got %d segments: %+v", len(segments), segments)
	}
	if segments[0].Text != "Before.\n" || segments[2].Text != "\nAfter." {
		t.Fatalf("text runs = %q, %q", segments[0].Text, segments[2].Text)
	}
	ref := segments[1].Ref
	if ref == nil || ref.Path != "/tmp/chart.html" || ref.Title != "Revenue" {
		t.Fatalf("ref = %+v", ref)
	}
}

func TestSplitAnswerDropsMalformedReference(t *testing.T) {
	for _, marker := range []string{
		EntityStart + EntityKindVisualize + EntitySep + `not json` + EntityEnd,
		EntityStart + EntityKindVisualize + EntitySep + `{"path":""}` + EntityEnd,
	} {
		segments, _ := SplitAnswer("a" + marker + "b")
		if HasReferences(segments) {
			t.Errorf("%q became a reference: %+v", marker, segments)
		}
	}
}

func TestSplitAnswerAcceptsCodexMode(t *testing.T) {
	// Codex writes a mode; every card opens full screen, so it is read and
	// ignored rather than rejected.
	text := EntityStart + EntityKindVisualize + EntitySep + `{"path":"/tmp/a.html","mode":"huge"}` + EntityEnd
	segments, _ := SplitAnswer(text)
	if len(segments) != 1 || segments[0].Ref == nil || segments[0].Ref.Path != "/tmp/a.html" {
		t.Fatalf("segments = %+v", segments)
	}
}

func TestSplitAnswerKeepsOtherEntities(t *testing.T) {
	text := "See " + EntityStart + "cite" + EntitySep + "turn0view0" + EntityEnd + "."
	segments, _ := SplitAnswer(text)
	if HasReferences(segments) || len(segments) != 1 || segments[0].Text != text {
		t.Fatalf("a citation entity was not kept as text: %+v", segments)
	}
}

func TestSplitAnswerDropsUnterminatedReference(t *testing.T) {
	text := "Partial " + EntityStart + EntityKindVisualize + EntitySep + `{"path":"/tmp/a.ht`
	segments, trimmed := SplitAnswer(text)
	if !trimmed {
		t.Fatal("an unterminated reference was not reported")
	}
	if HasReferences(segments) {
		t.Fatalf("an unterminated reference became a card: %+v", segments)
	}
	if got := strings.TrimSpace(segments[0].Text); got != "Partial" {
		t.Fatalf("text = %q", got)
	}
}

func TestSplitAnswerKeepsStrayEntityStart(t *testing.T) {
	text := "The character " + EntityStart + " alone."
	segments, trimmed := SplitAnswer(text)
	if trimmed || HasReferences(segments) || len(segments) != 1 || segments[0].Text != text {
		t.Fatalf("a stray entity start was not kept: %+v, trimmed %v", segments, trimmed)
	}
}

func TestSplitAnswerMultipleReferences(t *testing.T) {
	ref := func(p string) string {
		return EntityStart + EntityKindVisualize + EntitySep + `{"path":"` + p + `"}` + EntityEnd
	}
	segments, _ := SplitAnswer(ref("/a.html") + ref("/b.html"))
	var paths []string
	for _, seg := range segments {
		if seg.Ref != nil {
			paths = append(paths, seg.Ref.Path)
		}
	}
	if len(paths) != 2 || paths[0] != "/a.html" || paths[1] != "/b.html" {
		t.Fatalf("paths = %v", paths)
	}
}

func TestDefaultTitle(t *testing.T) {
	cases := map[string]string{
		"/tmp/revenue_by_region.html": "Revenue By Region",
		"/tmp/status-report.html":     "Status Report",
		"/tmp/.html":                  "Visualization",
	}
	for path, want := range cases {
		if got := DefaultTitle(Ref{Path: path}); got != want {
			t.Errorf("DefaultTitle(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestStripReferences(t *testing.T) {
	ref := EntityStart + EntityKindVisualize + EntitySep + `{"path":"/a.html"}` + EntityEnd
	if got := strings.TrimSpace(StripReferences("x " + ref + " y")); got != "x  y" && got != "x y" {
		t.Fatalf("StripReferences = %q", got)
	}
}
