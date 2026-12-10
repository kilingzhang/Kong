//go:build !ios && !android

package codex

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestRenderTurnDiffBlockMatchesGitLayout(t *testing.T) {
	cases := []struct {
		name string
		in   agentproto.FileChangeMeta
		want string
	}{
		{
			name: "add",
			in:   agentproto.FileChangeMeta{Path: "pkg/new.txt", Kind: "add", Diff: "@@ -0,0 +1,2 @@\n+first\n+second\n"},
			want: "diff --git a/pkg/new.txt b/pkg/new.txt\nnew file mode 100644\n--- /dev/null\n+++ b/pkg/new.txt\n@@ -0,0 +1,2 @@\n+first\n+second\n",
		},
		{
			name: "update replaces per-file header",
			in:   agentproto.FileChangeMeta{Path: "x.go", Kind: "update", Diff: "--- x.go\n+++ x.go\n@@ -1 +1 @@\n-old\n+new\n"},
			want: "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new\n",
		},
		{
			name: "update with move path",
			in:   agentproto.FileChangeMeta{Path: "old/name.go", Kind: "update", MovePath: "new/name.go", Diff: "@@ -1 +1 @@\n-a\n+b\n"},
			want: "diff --git a/old/name.go b/new/name.go\n--- a/old/name.go\n+++ b/new/name.go\n@@ -1 +1 @@\n-a\n+b\n",
		},
		{
			name: "delete without content",
			in:   agentproto.FileChangeMeta{Path: "gone.md", Kind: "delete"},
			want: "diff --git a/gone.md b/gone.md\ndeleted file mode 100644\n--- a/gone.md\n+++ /dev/null\n",
		},
		{
			name: "streaming marker dropped",
			in:   agentproto.FileChangeMeta{Path: "s.txt", Kind: "update", Diff: "@@ ctx\n-a\n+b\n*** End of File\n"},
			want: "diff --git a/s.txt b/s.txt\n--- a/s.txt\n+++ b/s.txt\n@@ ctx\n-a\n+b\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentproto.RenderUnifiedDiffBlock(tc.in); got != tc.want {
				t.Fatalf("RenderUnifiedDiffBlock mismatch\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestTurnDiffStateUpsertsByPathAndResetsPerTurn(t *testing.T) {
	d := &Driver{}
	first := []agentproto.FileChangeMeta{{Path: "b.go", Kind: "update", Diff: "@@ -1 +1 @@\n-1\n+2\n"}}
	second := []agentproto.FileChangeMeta{
		{Path: "a.go", Kind: "add", Diff: "@@ -0,0 +1,1 @@\n+a\n"},
		{Path: "b.go", Kind: "update", Diff: "@@ -1 +1 @@\n-2\n+3\n"},
	}

	diff1, changed := d.turnDiffs.update("thr-1", "turn-1", first)
	if !changed || !strings.Contains(diff1, "a/b.go") || strings.Contains(diff1, "a/a.go") {
		t.Fatalf("first update should only contain b.go: %q", diff1)
	}

	if _, changed = d.turnDiffs.update("thr-1", "turn-1", first); changed {
		t.Fatal("re-recording identical changes must not publish again")
	}

	diff2, changed := d.turnDiffs.update("thr-1", "turn-1", second)
	if !changed {
		t.Fatal("recording a new path and a re-edit must publish")
	}
	if !strings.HasPrefix(diff2, "diff --git a/a.go b/a.go\n") || !strings.Contains(diff2, "+3\n") || strings.Contains(diff2, "+2\n") {
		t.Fatalf("expected path-sorted blocks with the latest b.go diff, got %q", diff2)
	}

	diff3, changed := d.turnDiffs.update("thr-1", "turn-2", first)
	if !changed || strings.Contains(diff3, "a/a.go") || !strings.Contains(diff3, "+2\n") {
		t.Fatalf("a new turn must start from an empty diff, got %q", diff3)
	}

	d.clearTurnDiff("thr-1")
	if len(d.turnDiffs.byThread) != 0 {
		t.Fatalf("clearTurnDiff must drop the thread state, got %+v", d.turnDiffs.byThread)
	}
}

func TestRecordTurnDiffChangesPublishesInStandaloneMode(t *testing.T) {
	events := make(chan agentproto.SessionEvent, 4)
	d := NewDriver(Options{})
	sess := &Session{driver: d, sessionID: "sess-1", nativeThreadID: "thr-std", onEvent: func(ev agentproto.SessionEvent) {
		events <- ev
	}}
	d.registerSession(sess)

	d.recordTurnDiffChanges("thr-std", "turn-std", []agentproto.FileChangeMeta{
		{Path: "main.go", Kind: "update", Diff: "@@ -1 +1 @@\n-old\n+new\n"},
	})
	ev := <-events
	if ev.Type != "turn_diff_updated" || ev.SessionID != "sess-1" || ev.ThreadID != "thr-std" || ev.TurnID != "turn-std" ||
		!strings.HasPrefix(ev.Text, "diff --git a/main.go b/main.go\n") {
		t.Fatalf("unexpected standalone turn_diff_updated event: %+v", ev)
	}
	if _, diff := sess.snapshotRuntimeMeta(); diff != ev.Text {
		t.Fatalf("session runtime diff not updated: %q", diff)
	}

	d.recordTurnDiffChanges("thr-std", "turn-std", []agentproto.FileChangeMeta{
		{Path: "main.go", Kind: "update", Diff: "@@ -1 +1 @@\n-old\n+new\n"},
	})
	select {
	case ev := <-events:
		t.Fatalf("identical changes must not publish again, got %+v", ev)
	default:
	}
}
