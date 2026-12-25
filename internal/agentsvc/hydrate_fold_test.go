package agentsvc

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func foldOne(t *testing.T, it agentproto.TurnItem) agentproto.TurnItem {
	t.Helper()
	before, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	// An answer after it, so that no thought counts as the turn's last.
	items := []agentproto.TurnItem{it, {ID: "answer", Kind: "assistant", Status: "completed", Text: "Done."}}
	got := FoldTurns([]agentproto.HydrateTurn{{TurnID: "t", Status: "completed", Items: items}})[0].Items[0]
	if after, _ := json.Marshal(items[0]); string(after) != string(before) {
		t.Fatalf("%s: the turn given was changed", it.ID)
	}
	return got
}

// A step shows its row without being opened, so the row is all that travels.
func TestFoldTurnsClosesSteps(t *testing.T) {
	long := strings.Repeat("output line\n", 1000)
	diff := "@@ -1,2 +1,3 @@\n-old\n+new\n+more\n" + strings.Repeat(" same\n", 200)
	many := make([]agentproto.FileChangeMeta, 20)
	for i := range many {
		many[i] = agentproto.FileChangeMeta{Path: fmt.Sprintf("f%d.go", i), Additions: 2, Deletions: 1, Diff: "+a"}
	}
	for _, tc := range []struct {
		name string
		it   agentproto.TurnItem
		want func(agentproto.TurnItem) bool
	}{
		{"a long output", agentproto.TurnItem{Kind: "command", Command: "go test ./...", Output: long},
			func(it agentproto.TurnItem) bool { return it.Output == "" && it.Command == "go test ./..." }},
		{"a long command", agentproto.TurnItem{Kind: "command", Command: strings.Repeat("x", 5000)},
			func(it agentproto.TurnItem) bool {
				return len(it.Command) < 300 && strings.HasPrefix(it.Command, "xxx")
			}},
		{"a search", agentproto.TurnItem{Kind: "command", Command: "rg foo", Output: strings.Repeat("a/b.go:12:foo\n", 40),
			Actions: []agentproto.CommandActionMeta{{Kind: "search", Query: "foo", Command: "rg foo"}}},
			func(it agentproto.TurnItem) bool { return it.Output == "" && it.FoundCount == 40 }},
		{"a thought with a summary", agentproto.TurnItem{Kind: "thought", ThoughtSummary: strings.Repeat("s", 500), ThoughtText: long},
			func(it agentproto.TurnItem) bool {
				return it.ThoughtText == "" && len(it.ThoughtSummary) < 200 && it.ThoughtSummary != ""
			}},
		{"a thought without one", agentproto.TurnItem{Kind: "thought", ThoughtText: long},
			func(it agentproto.TurnItem) bool { return len(it.ThoughtText) < 200 && it.ThoughtText != "" }},
		{"a file change", agentproto.TurnItem{Kind: "file_change", Changes: []agentproto.FileChangeMeta{{Path: "a.go", Diff: diff}}},
			func(it agentproto.TurnItem) bool {
				ch := it.Changes[0]
				return ch.Diff == "" && ch.Path == "a.go" && ch.Additions == 2 && ch.Deletions == 1
			}},
		{"many file changes", agentproto.TurnItem{Kind: "file_change", Changes: many},
			func(it agentproto.TurnItem) bool {
				adds := 0
				for _, ch := range it.Changes {
					adds += ch.Additions
				}
				return len(it.Changes) == closedChanges && adds == 40
			}},
		{"a tool result", agentproto.TurnItem{Kind: "mcp_tool", ToolServer: "github", ToolName: "search", Query: `{"q":"x"}`, Output: long},
			func(it agentproto.TurnItem) bool { return it.Output == "" && it.Query == `{"q":"x"}` }},
		{"a picture in a tool result", agentproto.TurnItem{Kind: "mcp_tool", ToolServer: "x", Media: []agentproto.MediaInput{{Kind: "image", URL: "data:image/png;base64," + strings.Repeat("A", 4000)}}},
			func(it agentproto.TurnItem) bool { return len(it.Media) == 1 && it.Media[0].URL == "" }},
	} {
		tc.it.ID, tc.it.Status = tc.name, "completed"
		got := foldOne(t, tc.it)
		if !tc.want(got) || !got.DetailTruncated || !got.HasDetail {
			t.Errorf("%s travelled as %.300s", tc.name, fmt.Sprintf("%+v", got))
		}
	}
}

// What shows without being opened travels whole, and so does what is short.
func TestFoldTurnsKeepsWhatShows(t *testing.T) {
	long := strings.Repeat("x", 8<<10)
	for _, it := range []agentproto.TurnItem{
		{ID: "answer", Kind: "assistant", Text: long},
		{ID: "prompt", Kind: "user", Text: long},
		{ID: "plan", Kind: "plan", Text: long},
		{ID: "short", Kind: "command", Output: "ok"},
		{ID: "running", Kind: "command", Status: "running", Output: long},
		{ID: "typed", Kind: "command", Source: "user_shell", Output: long},
		{ID: "helper", Kind: "subagent", Text: long},
		{ID: "picture", Kind: "image_view", Query: "/tmp/a.png", Text: long},
		{ID: "question", Kind: agentproto.TurnItemKindAnsweredInput, Text: long},
		{ID: "one thought", Kind: "thought", ThoughtText: "Look at the tests first."},
		{ID: "card", Kind: "mcp_tool", ToolServer: "kong", ToolName: "html_render", Output: `{"path":"/x/` + strings.Repeat("a", 600) + `.html"}`},
	} {
		if it.Status == "" {
			it.Status = "completed"
		}
		before, _ := json.Marshal(it)
		if after, _ := json.Marshal(foldOne(t, it)); string(after) != string(before) {
			t.Errorf("%s changed to %.200s", it.ID, after)
		}
	}
}

// The thought an agent is at stays open, until it writes something.
func TestFoldTurnsKeepsTheLastThoughts(t *testing.T) {
	thought := func(id string) agentproto.TurnItem {
		return agentproto.TurnItem{ID: id, Kind: "thought", Status: "completed", ThoughtText: strings.Repeat("t", 1000)}
	}
	command := agentproto.TurnItem{ID: "c", Kind: "command", Status: "completed", Command: "ls"}
	whole := func(items ...agentproto.TurnItem) string {
		var ids []string
		for _, it := range FoldTurns([]agentproto.HydrateTurn{{TurnID: "t", Status: "inProgress", Items: items}})[0].Items {
			if it.Kind == "thought" && !it.DetailTruncated {
				ids = append(ids, it.ID)
			}
		}
		return strings.Join(ids, " ")
	}
	if got := whole(thought("a"), command, thought("b"), thought("c"), command, command); got != "b c" {
		t.Errorf("open thoughts %q, want the last two", got)
	}
	reply := agentproto.TurnItem{ID: "r", Kind: "assistant", Status: "running", Text: "I will"}
	if got := whole(thought("a"), command, reply); got != "" {
		t.Errorf("open thoughts %q after the agent wrote, want none", got)
	}
}

// A row's label reads names, numbers and list lengths out of a tool's
// arguments and result, so those stay when the rest is cut.
func TestShortJSONKeepsWhatLabelsRead(t *testing.T) {
	routines := make([]map[string]any, 30)
	for i := range routines {
		routines[i] = map[string]any{"id": fmt.Sprint(i), "name": fmt.Sprintf("Routine %d", i), "prompt": strings.Repeat("p", 500)}
	}
	raw, _ := json.Marshal(map[string]any{"title": strings.Repeat("t", 900), "count": 30, "routines": routines, "state": map[string]any{"on": true, "log": []int{1, 2}}})
	wrapped, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": string(raw)}}})
	for _, in := range []string{string(raw), string(wrapped)} {
		var got struct {
			Title    string
			Count    int
			Routines []struct{ ID, Name, Prompt string }
			State    struct{ On bool }
		}
		if err := json.Unmarshal([]byte(shortJSON(in)), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Title) > 300 || got.Count != 30 || len(got.Routines) != 30 || got.Routines[7].Name != "Routine 7" || got.Routines[7].Prompt != "" || !got.State.On {
			t.Fatalf("kept %.400s", fmt.Sprintf("%+v", got))
		}
	}
	for _, in := range []string{"plain text", "[1,2]", ""} {
		if got := shortJSON(in); got != "" {
			t.Errorf("shortJSON(%q) = %q, want nothing", in, got)
		}
	}
}

// Closing closed steps changes nothing: a page can pass through it twice.
func TestFoldTurnsTwice(t *testing.T) {
	turns := []agentproto.HydrateTurn{{TurnID: "t", Status: "completed", Items: []agentproto.TurnItem{
		{ID: "c", Kind: "command", Status: "completed", Command: strings.Repeat("é", 400), Output: strings.Repeat("a.go:1:x\n", 100), Actions: []agentproto.CommandActionMeta{{Kind: "search"}}},
		{ID: "t", Kind: "thought", Status: "completed", ThoughtText: strings.Repeat("ü ", 400)},
		{ID: "f", Kind: "file_change", Status: "completed", Changes: []agentproto.FileChangeMeta{{Path: "a", Diff: "+a\n-b\n+c"}}},
		{ID: "a", Kind: "assistant", Status: "completed", Text: "Done."},
	}}}
	once := FoldTurns(turns)
	first, _ := json.Marshal(once)
	second, _ := json.Marshal(FoldTurns(once))
	if string(first) != string(second) {
		t.Fatalf("closing twice gave\n%s\nafter\n%s", second, first)
	}
}
