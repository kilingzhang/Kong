package agentchat

import "testing"

func backgroundRevealSession() *SessionCore {
	sv := &SessionCore{}
	sv.Items = []*RenderItem{
		{ID: "u-1", TurnID: "t-1", Kind: "user", Completed: true, Status: "completed", Text: "Prompt"},
		{ID: "toolu_1", TurnID: "t-1", Kind: "command", Completed: true, Status: "completed",
			Command: "npm run build", Output: "Command running in background with ID: b1. Output is being written to: /tmp/b1.log"},
		{ID: "a-1", TurnID: "t-1", Kind: "assistant", Completed: true, Status: "completed", Text: "Answer"},
		{ID: "toolu_2", TurnID: "t-2", Kind: "command", Completed: true, Status: "completed",
			Command: "npm test", Output: "ok"},
		{ID: "subagent:bg-agent", TurnID: "t-2", Kind: "subagent", Status: "running"},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	return sv
}

func TestBackgroundTaskRevealItemUsesServerStepID(t *testing.T) {
	sv := backgroundRevealSession()
	if got := BackgroundTaskRevealItem(sv, "toolu_1"); got == nil || got.ID != "toolu_1" {
		t.Fatalf("server ID should name its own step, got %+v", got)
	}
	if got := BackgroundTaskRevealItem(sv, "  toolu_2  "); got == nil || got.ID != "toolu_2" {
		t.Fatalf("a trimmed server ID should resolve, got %+v", got)
	}
	for _, miss := range []string{"toolu_missing", "a-1", "subagent:bg-agent", "u-1"} {
		if got := BackgroundTaskRevealItem(sv, miss); got != nil {
			t.Fatalf("server ID %q must not fall back to a guess, got %+v", miss, got)
		}
	}
	if got := BackgroundTaskRevealItem(nil, "toolu_1"); got != nil {
		t.Fatalf("nil session should reveal nothing, got %+v", got)
	}
}

func TestBackgroundTaskRevealItemFallsBackToRunningBackgroundWork(t *testing.T) {
	sv := backgroundRevealSession()
	// A finished command without the launcher line is not background work.
	if got := BackgroundTaskRevealItem(sv, ""); got == nil || got.ID != "toolu_1" {
		t.Fatalf("the newest launcher step should be revealed, got %+v", got)
	}

	running := &RenderItem{ID: "toolu_9", TurnID: "t-3", Kind: "command", Background: true, Status: "running"}
	sv.Items = append(sv.Items, running)
	sv.IndexRenderItem(running)
	if got := BackgroundTaskRevealItem(sv, ""); got != running {
		t.Fatalf("the newest running background command should win over an older launcher, got %+v", got)
	}

	foreground := &RenderItem{ID: "toolu_10", TurnID: "t-3", Kind: "command", Status: "running"}
	sv.Items = append(sv.Items, foreground)
	sv.IndexRenderItem(foreground)
	if got := BackgroundTaskRevealItem(sv, ""); got != running {
		t.Fatalf("a foreground command is not background work, got %+v", got)
	}

	empty := &SessionCore{}
	if got := BackgroundTaskRevealItem(empty, ""); got != nil {
		t.Fatalf("an empty session should reveal nothing, got %+v", got)
	}
}

func TestIsBackgroundCommandLauncher(t *testing.T) {
	cases := map[string]struct {
		item *RenderItem
		want bool
	}{
		"launcher": {
			item: &RenderItem{Kind: "command", Output: "Command Running In Background With ID: abc."},
			want: true,
		},
		"plain":      {item: &RenderItem{Kind: "command", Output: "ok"}},
		"empty":      {item: &RenderItem{Kind: "command"}},
		"other kind": {item: &RenderItem{Kind: "assistant", Text: "background with ID: abc"}},
		"nil":        {item: nil},
	}
	for name, tc := range cases {
		if got := IsBackgroundCommandLauncher(tc.item); got != tc.want {
			t.Fatalf("%s: IsBackgroundCommandLauncher = %v, want %v", name, got, tc.want)
		}
	}
}
