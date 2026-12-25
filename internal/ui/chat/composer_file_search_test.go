package chat

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
)

// fileSearchGateway hands every search for files to the test, which answers it.
type fileSearchGateway struct {
	gateway.Client
	asked chan fileQuestion
}

type fileQuestion struct {
	ctx    context.Context
	query  string
	answer chan []string // nil for a failure
}

func (*fileSearchGateway) Connected() bool { return true }
func (*fileSearchGateway) HostID() string  { return "entry" }
func (g *fileSearchGateway) CallNodeRaw(ctx context.Context, _, method string, params any) (json.RawMessage, error) {
	if method != "agent.files.search" {
		return nil, errors.New("not in this test")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var in struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	q := fileQuestion{ctx: ctx, query: in.Query, answer: make(chan []string)}
	g.asked <- q
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case found := <-q.answer:
		if found == nil {
			return nil, errors.New("out of reach")
		}
		var out struct {
			Hits []agentproto.FuzzyFileHit `json:"hits"`
		}
		for _, path := range found {
			out.Hits = append(out.Hits, agentproto.FuzzyFileHit{Path: path})
		}
		return json.Marshal(out)
	}
}

func TestFilesOfferedMatchTheLettersTyped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, rt, backend := prefs.Default(), gateway.NewRuntime(), &fileSearchGateway{asked: make(chan fileQuestion, 16)}
		rt.Client, rt.Nodes = backend, map[string]*gateway.MeshNodeState{"box": {Connected: true}}
		mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: runningGatewayHost{}})
		host := &queuedChatHost{fakeChatHost: newFakeChatHost(), posted: make(chan func(), 64)}
		host.runtimeReady = true
		a := New(host, mgr, &rt, &p)

		settle := func() {
			synctest.Wait()
			for {
				select {
				case fn := <-host.posted:
					fn()
					synctest.Wait()
				default:
					return
				}
			}
		}
		project := "@box/p"
		typed := func(query string, pause time.Duration) {
			a.agentSearchFilesAsync("pane", project, query)
			time.Sleep(pause)
			settle()
		}
		asked := func(query string) fileQuestion {
			t.Helper()
			settle()
			select {
			case q := <-backend.asked:
				if q.query == query {
					return q
				}
				t.Fatalf("looked for %q, want %q", q.query, query)
			default:
				t.Fatalf("nothing was looked for, want %q", query)
			}
			return fileQuestion{}
		}
		shown := func(loading bool, want ...string) {
			t.Helper()
			settle()
			st := a.State.EnsurePaneView("pane").TriggerUI
			var got []string
			for _, hit := range st.fileHits {
				got = append(got, hit.Path)
			}
			if !slices.Equal(got, want) || st.files.loading != loading {
				t.Fatalf("offered %q (loading %v), want %q (loading %v)", got, st.files.loading, want, loading)
			}
		}

		typed("", 0)
		asked("").answer <- []string{"main.go", "docs/map.md", "go.mod"}
		shown(false, "main.go", "docs/map.md", "go.mod")

		// What does not hold the letters goes at once, before anybody is asked.
		typed("ma", 0)
		shown(true, "main.go", "docs/map.md")
		time.Sleep(fileSearchDebounce)
		first := asked("ma")

		// The answer for the letters before counts until there is a newer one,
		// and the search between the two ends.
		typed("mai", fileSearchDebounce)
		between := asked("mai")
		typed("main", fileSearchDebounce)
		newest := asked("main")
		if between.ctx.Err() == nil || first.ctx.Err() != nil {
			t.Fatal("the searches for the first and the newest letters should go on, and only those")
		}
		first.answer <- []string{"main.go", "docs/map.md", "cmd/main_test.go"}
		shown(true, "main.go", "cmd/main_test.go")
		newest.answer <- []string{"cmd/main_test.go", "main.go", "web/main.css"}
		shown(false, "cmd/main_test.go", "main.go", "web/main.css")

		// Going back shows what is known of those letters.
		typed("ma", 0)
		shown(true, "main.go", "docs/map.md", "cmd/main_test.go")
		time.Sleep(fileSearchDebounce)
		again := asked("ma")
		typed("mx", fileSearchDebounce)
		if again.ctx.Err() == nil {
			t.Fatal("the search for other letters went on")
		}
		shown(true)
		asked("mx").answer <- nil
		shown(false)

		// Nothing of one project is offered in another.
		typed("ma", 0)
		project = "@box/other"
		typed("ma", 0)
		shown(true)
		a.State.EnsurePaneView("pane").TriggerUI.files.stop()
		time.Sleep(fileSearchDebounce)
		settle()
		if len(backend.asked) != 0 {
			t.Fatalf("looked for %q after the popup was closed", (<-backend.asked).query)
		}
		shown(false)
	})
}

func TestLettersAreFoundNearTheEndOfAPath(t *testing.T) {
	for _, tt := range []struct {
		path, query string
		at          []int
		found       bool
	}{
		{"cmd/main.go", "MAIN", []int{4, 5, 6, 7}, true},
		{"main/main.go", "main", []int{5, 6, 7, 8}, true},
		{"a/bcd.go", "abd", []int{0, 2, 4}, true},
		{"Übung.md", "üb", []int{0, 1}, true},
		{"main.go", "", []int{}, true},
		{"main.go", "gom", nil, false},
	} {
		at, found := lettersIn(tt.path, []rune(tt.query))
		if hits := filesWithLetters([]agentproto.FuzzyFileHit{{Path: tt.path}}, tt.query); len(hits) == 1 {
			at, found = hits[0].Indices, true
		}
		if found != tt.found || !slices.Equal(at, tt.at) {
			t.Errorf("%q in %q at %v (%v), want %v (%v)", tt.query, tt.path, at, found, tt.at, tt.found)
		}
	}
}
