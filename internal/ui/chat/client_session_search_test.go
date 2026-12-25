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

// searchGateway hands every search to the test, which answers it.
type searchGateway struct {
	gateway.Client
	asked chan searchQuestion
}

type searchQuestion struct {
	ctx      context.Context
	node     string
	query    string
	semantic bool
	answer   chan []string
}

func (*searchGateway) Connected() bool { return true }
func (*searchGateway) HostID() string  { return "entry" }
func (g *searchGateway) CallNodeRaw(ctx context.Context, node, method string, params any) (json.RawMessage, error) {
	if method != "agent.session.search" {
		return nil, errors.New("not in this test")
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	var in agentproto.SessionSearchInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	q := searchQuestion{ctx: ctx, node: node, query: in.Query, semantic: in.Semantic, answer: make(chan []string)}
	g.asked <- q
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case found := <-q.answer:
		if found == nil {
			return nil, errors.New("out of reach")
		}
		out := agentproto.SessionSearchResult{SemanticAvailable: true, SemanticUsed: q.semantic}
		for _, id := range found {
			out.Hits = append(out.Hits, agentproto.SessionSearchHit{SessionID: id, Score: 0.7})
		}
		return json.Marshal(out)
	}
}

// queuedChatHost runs what is meant for the main thread when the test says so.
type queuedChatHost struct {
	*fakeChatHost
	posted chan func()
}

func (h *queuedChatHost) PostHubUIUpdate(fn func()) { h.posted <- fn }

func TestSessionSearchShowsEachAnswerAsItComes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, rt, backend := prefs.Default(), gateway.NewRuntime(), &searchGateway{asked: make(chan searchQuestion, 16)}
		rt.Client = backend
		mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt, Prefs: &p, Host: fakeGatewayHost{}})
		host := &queuedChatHost{fakeChatHost: newFakeChatHost(), posted: make(chan func(), 64)}
		a := New(host, mgr, &rt, &p)
		a.State.Index = agentproto.IndexSnapshot{
			Revision: 1,
			Projects: []agentproto.Project{{ID: "p", Name: "Here", RootPath: "/p"}, {ID: "@box/p", Name: "There", RootPath: "/p"}},
			Sessions: []agentproto.Session{
				{ID: "near", ProjectID: "p", Title: "One", Status: "idle", UpdatedAt: 3},
				{ID: "@box/far", ProjectID: "@box/p", Title: "Two", Status: "idle", UpdatedAt: 2},
				{ID: "@box/deep", ProjectID: "@box/p", Title: "Three", Status: "idle", UpdatedAt: 1},
			},
		}

		typed := func(query string) { a.AgentSessionSearchQueryChanged(query, false) }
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
		// asks takes the questions under way, by computer.
		asks := func(query string, semantic bool) map[string]searchQuestion {
			t.Helper()
			settle()
			out := map[string]searchQuestion{}
			for len(backend.asked) > 0 {
				q := <-backend.asked
				if q.query != query || q.semantic != semantic {
					t.Fatalf("asked for %q (model %v), want %q (model %v)", q.query, q.semantic, query, semantic)
				}
				out[q.node] = q
			}
			if len(out) != 2 {
				t.Fatalf("%d computers were asked for %q, want both", len(out), query)
			}
			return out
		}
		shown := func(query string, busy bool, want ...string) {
			t.Helper()
			settle()
			var got []string
			for _, sess := range a.AgentMatchingSessions(query) {
				got = append(got, sess.ID)
			}
			if !slices.Equal(got, want) || a.AgentSessionSearchBusy() != busy {
				t.Fatalf("shown for %q: %v (busy %v), want %v (busy %v)", query, got, a.AgentSessionSearchBusy(), want, busy)
			}
		}

		typed("alpha")
		time.Sleep(sessionSearchDebounce)
		words := asks("alpha", false)
		shown("alpha", true)
		words[""].answer <- []string{"near"}
		shown("alpha", true, "near")
		time.Sleep(sessionSearchModelDelay)
		model := asks("alpha", true)
		words["box"].answer <- []string{"far"}
		shown("alpha", true, "near", "@box/far")
		model["box"].answer <- []string{"far", "deep"}
		shown("alpha", true, "near", "@box/far", "@box/deep")
		model[""].answer <- nil
		shown("alpha", false, "near", "@box/far", "@box/deep")

		// The next letter changes nothing until its answers are there.
		typed("alphab")
		shown("alphab", true, "near", "@box/far", "@box/deep")
		time.Sleep(sessionSearchDebounce)
		words = asks("alphab", false)
		shown("alphab", true, "near", "@box/far", "@box/deep")
		words[""].answer <- []string{"near"}
		words["box"].answer <- []string{"far"}
		shown("alphab", true, "near", "@box/far", "@box/deep")
		time.Sleep(sessionSearchModelDelay)
		model = asks("alphab", true)
		model[""].answer <- []string{"near"}
		shown("alphab", true, "near", "@box/far", "@box/deep")
		model["box"].answer <- nil
		shown("alphab", false, "near", "@box/far")

		// Other words: nothing of before stays, and what is under way ends.
		typed("alphabe")
		time.Sleep(sessionSearchDebounce)
		words = asks("alphabe", false)
		typed("zebra")
		shown("zebra", true)
		if words[""].ctx.Err() == nil || words["box"].ctx.Err() == nil {
			t.Fatal("a search nobody looks at any more goes on")
		}
		time.Sleep(sessionSearchDebounce)
		words = asks("zebra", false)
		words["box"].answer <- []string{"deep"}
		shown("zebra", true, "@box/deep")
		words[""].answer <- nil
		time.Sleep(sessionSearchModelDelay)
		model = asks("zebra", true)
		model[""].answer <- nil
		model["box"].answer <- []string{"deep"}
		shown("zebra", false, "@box/deep")

		// A letter typed and taken back asks nothing.
		typed("zebras")
		typed("zebra")
		time.Sleep(time.Second)
		shown("zebra", false, "@box/deep")
		if len(backend.asked) > 0 {
			t.Fatal("asked again for what is on screen")
		}

		typed("")
		shown("zebra", false)
	})
}
