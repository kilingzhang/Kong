package chat

import (
	"errors"
	"slices"
	"testing"

	"kong/internal/agentproto"
)

// stepsHost keeps the errors a chat showed.
type stepsHost struct {
	*historyTestHost
	toasts []error
}

func (h *stepsHost) QueueErrorToast(err error) { h.toasts = append(h.toasts, err) }

// closedSteps is a chat whose turn "t" holds steps that arrived closed.
func closedSteps(t *testing.T, ids ...string) (a *Controller, host *stepsHost, backend *historyTestGateway, sv *SessionView) {
	t.Helper()
	a, inner, backend := newHistoryTestController(t)
	host = &stepsHost{historyTestHost: inner}
	a.Host = host
	host.runtimeReady = false
	a.State.Index.Sessions = []agentproto.Session{{ID: "s", Status: "idle"}}
	var items []agentproto.TurnItem
	for _, id := range ids {
		items = append(items, agentproto.TurnItem{ID: id, Kind: "command", Status: "completed", Command: "go test", HasDetail: true, DetailTruncated: true})
	}
	a.ApplyAgentHydrateResultWithOptions(agentproto.HydrateResult{
		Session: a.State.Index.Sessions[0],
		Turns:   []agentproto.HydrateTurn{{TurnID: "t", Status: "completed", Items: items}},
	}, false, false)
	sv = a.State.EnsureSessionView("s")
	return a, host, backend, sv
}

// stepReplies answers every request for steps with their output, except for
// those in tooLarge asked for with others. A server that takes one at a time
// answers with the first.
func stepReplies(asked *[][]string, oneAtATime bool, tooLarge ...string) func(string, any, any) error {
	return func(_ string, params, out any) error {
		in := params.(map[string]any)
		first := in["item_id"].(string)
		ids, _ := in["item_ids"].([]string)
		*asked = append(*asked, slices.Concat([]string{first}, ids[min(1, len(ids)):]))
		whole := func(id string) agentproto.TurnItem {
			return agentproto.TurnItem{ID: id, Kind: "command", Status: "completed", Command: "go test ./...", Output: "output of " + id}
		}
		res := out.(*agentproto.ItemDetailResult)
		if len(ids) == 0 || oneAtATime {
			res.ItemID, res.Item = first, whole(first)
			return nil
		}
		for _, id := range ids {
			if !slices.Contains(tooLarge, id) {
				res.Items = append(res.Items, whole(id))
			}
		}
		return nil
	}
}

func paneShowing(steps []*AgentRenderItem) *PaneView {
	pv := &PaneView{}
	pv.ScrollAnchor.closedSteps = steps
	return pv
}

func outputs(sv *SessionView) (loaded []string) {
	for _, it := range sv.Items {
		if it.Output == "output of "+it.ID && !it.DetailMeta.DetailTruncated && !it.DetailMeta.DetailLoading {
			loaded = append(loaded, it.ID)
		}
	}
	return loaded
}

func TestStepsOnScreenLoadTogether(t *testing.T) {
	a, host, backend, sv := closedSteps(t, "a", "b", "c", "d")
	var asked [][]string
	backend.call = stepReplies(&asked, false, "c")
	pv := paneShowing(sv.Items[:3])
	a.loadStepsOnScreen("s", sv, pv)
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if got := outputs(sv); !slices.Equal(got, []string{"a", "b"}) || len(asked) != 1 {
		t.Fatalf("loaded %v with %v, want a and b with one request", got, asked)
	}
	c := sv.LookupRenderItem("t", "c")
	if !c.DetailMeta.DetailTruncated || c.DetailMeta.DetailError || loadsAhead(c) {
		t.Fatalf("the step left out is %+v, want closed and waiting for someone to open it", c.DetailMeta)
	}
	pv.ScrollAnchor.closedSteps = sv.Items[:3]
	a.loadStepsOnScreen("s", sv, pv)
	if len(asked) != 1 {
		t.Fatalf("it asked again: %v", asked)
	}
	a.AgentPullItemDetail("s", "t", "c")
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if got := outputs(sv); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("loaded %v once c was opened", got)
	}
}

func TestStepsLoadOneAtATimeFromAnOlderServer(t *testing.T) {
	a, host, backend, sv := closedSteps(t, "a", "b")
	var asked [][]string
	backend.call = stepReplies(&asked, true)
	a.loadStepsOnScreen("s", sv, paneShowing(sv.Items))
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if got := outputs(sv); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("loaded %v from a server that gives one step", got)
	}
	a.AgentPullItemDetail("s", "t", "b")
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if got := outputs(sv); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("loaded %v once b was opened", got)
	}
}

// Whoever wants all of a step gets it once, also when it is on its way with
// others already and left out of their reply.
func TestWholeStepReachesWhoWaitsForIt(t *testing.T) {
	a, host, backend, sv := closedSteps(t, "a", "b")
	var asked [][]string
	backend.call = stepReplies(&asked, false, "b")
	a.loadStepsOnScreen("s", sv, paneShowing(sv.Items))
	var got []string
	for _, id := range []string{"a", "b"} {
		a.withWholeStep("s", sv.LookupRenderItem("t", id), func(step *AgentRenderItem) { got = append(got, step.Output) })
	}
	awaitHistoryUIUpdate(t, host.historyTestHost)
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if !slices.Equal(got, []string{"output of a", "output of b"}) || len(asked) != 2 {
		t.Fatalf("got %q with requests %v", got, asked)
	}
	a.withWholeStep("s", sv.LookupRenderItem("t", "a"), func(step *AgentRenderItem) { got = append(got, step.Output) })
	if len(got) != 3 || len(asked) != 2 {
		t.Fatalf("a loaded step was asked for again: %v", asked)
	}
}

func TestAFailedStepSaysSoOnlyToWhoAsked(t *testing.T) {
	a, host, backend, sv := closedSteps(t, "a", "b")
	backend.call = func(string, any, any) error { return errors.New("the road is down") }
	a.loadStepsOnScreen("s", sv, paneShowing(sv.Items))
	awaitHistoryUIUpdate(t, host.historyTestHost)
	b := sv.LookupRenderItem("t", "b")
	if len(host.toasts) != 0 || b.DetailMeta.DetailError || b.DetailMeta.DetailLoading {
		t.Fatalf("a load ahead that failed shows %v and leaves %+v", host.toasts, b.DetailMeta)
	}
	a.withWholeStep("s", b, func(*AgentRenderItem) { t.Error("used a step that never came") })
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if len(host.toasts) != 1 || !b.DetailMeta.DetailError {
		t.Fatalf("a load someone waits for failed with %d notices, error %v", len(host.toasts), b.DetailMeta.DetailError)
	}
}

// Older history that starts to load meanwhile changes nothing about a step. A
// refresh that replaces every step does.
func TestStepsArriveWhileOlderHistoryLoads(t *testing.T) {
	a, host, backend, sv := closedSteps(t, "a")
	var asked [][]string
	reply := stepReplies(&asked, false)
	backend.call = func(method string, params, out any) error {
		sv.OlderPull.OlderPullSeq++ // older history started loading
		return reply(method, params, out)
	}
	a.AgentPullItemDetail("s", "t", "a")
	awaitHistoryUIUpdate(t, host.historyTestHost)
	if got := outputs(sv); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("loaded %v beside older history", got)
	}

	a, host, backend, sv = closedSteps(t, "a")
	backend.call = func(method string, params, out any) error {
		sv.OlderPull.Refreshes++
		return reply(method, params, out)
	}
	a.AgentPullItemDetail("s", "t", "a")
	awaitHistoryUIUpdate(t, host.historyTestHost)
	step := sv.LookupRenderItem("t", "a")
	if len(outputs(sv)) != 0 || step.DetailMeta.DetailLoading || step.DetailMeta.DetailError || !step.DetailMeta.DetailTruncated {
		t.Fatalf("a step from before a refresh is %+v", step.DetailMeta)
	}
}
