package toolcards

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestComputeLineWindowAndCommandHelpers(t *testing.T) {
	w := ComputeLineWindow(10, 5, 2, 1)
	if w.HeadEnd != 5 || w.TailStart != 8 || w.HiddenCount != 3 {
		t.Fatalf("unexpected window: %+v", w)
	}
	small := ComputeLineWindow(8, 5, 2, 1)
	if small.HeadEnd != 8 || small.HiddenCount != 0 {
		t.Fatalf("unexpected non-overflow window: %+v", small)
	}
	if !CommandClamped("a\nb") || CommandClamped("echo hi") {
		t.Fatal("unexpected CommandClamped result")
	}
	if got := CollectListEntries(" a.go \n\n b.go\n"); len(got) != 2 || got[0] != "a.go" || got[1] != "b.go" {
		t.Fatalf("unexpected CollectListEntries: %v", got)
	}
	if got := agentproto.SearchMatchCount("a.go:10:foo\nplain line\n22:bar"); got != 2 {
		t.Fatalf("expected 2 matches, got %d", got)
	}
	if kind, act := ClassifyCommandCard(&Item{Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: "a.go"}}}); kind != "read" || act == nil {
		t.Fatalf("expected read classification, got %q %+v", kind, act)
	}
}

func TestParseReadLinesAndPlanHelpers(t *testing.T) {
	lines, useGutter := ParseReadLines([]string{"10: package main", "11: import \"fmt\"", "12: func main() {}"})
	if !useGutter || len(lines) != 3 || !lines[0].HasNum || lines[0].LineNum != 10 || lines[0].Code != "package main" {
		t.Fatalf("unexpected ParseReadLines result: useGutter=%v lines=%+v", useGutter, lines)
	}

	plan := "# Rollout Plan\n\n## Summary\n\n1. Step one"
	if title := ProposedPlanTitle(plan); title != "Rollout Plan" {
		t.Fatalf("expected Rollout Plan, got %q", title)
	}
	if stripped := StripDisplayedPlanMarkdown(plan); stripped != "1. Step one" {
		t.Fatalf("expected stripped body '1. Step one', got %q", stripped)
	}
	done, total, cur := ChecklistSummary("- [x] One\n- [-] Two\n- [ ] Three")
	if done != 1 || total != 3 || cur != "Two" {
		t.Fatalf("unexpected checklist summary: done=%d total=%d cur=%q", done, total, cur)
	}
	if !IsSuppressedGoalTimelineEvent(&Item{Kind: "scheduler_event", SchedulerEvent: &agentproto.SchedulerEventMeta{EventKind: "goal_set"}}) {
		t.Fatal("expected goal_set event to be suppressed")
	}
}

func TestWebSearchAndMarkdownHelpers(t *testing.T) {
	for _, src := range []string{"## Heading\nbody", "**bold token**", "`code token`"} {
		if !LooksLikeMarkdown(src) {
			t.Fatalf("expected Markdown detection for %q", src)
		}
	}
	if LooksLikeMarkdown("plain output line") {
		t.Fatal("plain output line must not look like Markdown")
	}
	md := FormatWebSearchMarkdown([]string{"Example — https://example.com", "  ## Details ... > Quote"})
	if !strings.Contains(md, "**Example** — <https://example.com>") || !strings.Contains(md, "## Details") {
		t.Fatalf("unexpected web search markdown: %q", md)
	}
}

func TestDecodeAndInvalidateThumbCache(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"></svg>`)
	entry := DecodeThumbBytes(".svg", svg, int64(len(svg)), sha256.Sum256(svg))
	if !entry.Loaded || !entry.OK || entry.Src == nil || !entry.HasHash {
		t.Fatalf("expected decoded svg entry, got %+v", entry)
	}

	ctrl := NewController(nil)
	eLocal := &ThumbEntry{Loaded: true, OK: true, CheckedAt: time.Now()}
	eRemote := &ThumbEntry{Loaded: true, OK: true, RemotePath: "/repo/a.png", CheckedAt: time.Now()}
	ctrl.SeedThumb([]string{"/local/a.png"}, eLocal)
	ctrl.SeedThumb([]string{"@gpu-1//repo/a.png"}, eRemote)

	ctrl.InvalidateThumbFreshnessForPaths("gpu-1", []agentproto.FileChangeMeta{{Path: "a.png"}})
	if !eRemote.CheckedAt.IsZero() {
		t.Fatal("expected remote entry CheckedAt cleared")
	}
	if eLocal.CheckedAt.IsZero() {
		t.Fatal("expected local entry CheckedAt preserved when invalidating gpu-1")
	}
	ctrl.InvalidateThumbFreshnessForServer(kit.LocalServerID)
	if !eLocal.CheckedAt.IsZero() {
		t.Fatal("expected local entry CheckedAt cleared on server invalidation")
	}
}
