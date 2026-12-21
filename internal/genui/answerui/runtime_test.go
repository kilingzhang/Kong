package answerui

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeHost struct {
	mu        sync.Mutex
	actions   []Action
	scheduled map[int]time.Duration
	repeats   map[int]bool
	logs      []string
}

func newFakeHost() *fakeHost {
	return &fakeHost{scheduled: map[int]time.Duration{}, repeats: map[int]bool{}}
}

func (h *fakeHost) Act(a Action) { h.mu.Lock(); h.actions = append(h.actions, a); h.mu.Unlock() }
func (h *fakeHost) Schedule(id int, d time.Duration, repeat bool) {
	h.mu.Lock()
	h.scheduled[id], h.repeats[id] = d, repeat
	h.mu.Unlock()
}
func (h *fakeHost) Cancel(id int) {
	h.mu.Lock()
	delete(h.scheduled, id)
	delete(h.repeats, id)
	h.mu.Unlock()
}

// fire runs a pending timer as a host does: a one-shot one is done.
func (h *fakeHost) fire(s *Session, id int) {
	h.mu.Lock()
	if !h.repeats[id] {
		delete(h.scheduled, id)
		delete(h.repeats, id)
	}
	h.mu.Unlock()
	s.Fire(id)
}

func (h *fakeHost) pending() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ids []int
	for id := range h.scheduled {
		ids = append(ids, id)
	}
	return ids
}

func (h *fakeHost) Log(level, text string) {
	h.mu.Lock()
	h.logs = append(h.logs, level+": "+text)
	h.mu.Unlock()
}

// generous budgets keep a busy test machine from tripping them.
var testBudgets = Budgets{First: 2 * time.Second, Event: time.Second}

func find(nodes []Node, typ string) *Node {
	for i := range nodes {
		if nodes[i].Type == typ {
			return &nodes[i]
		}
		if n := find(nodes[i].Children, typ); n != nil {
			return n
		}
	}
	return nil
}

func mustRender(t *testing.T, s *Session) *Render {
	t.Helper()
	snap := s.Snapshot()
	if snap.Err != nil {
		t.Fatalf("session error: %v", snap.Err)
	}
	if snap.Render == nil {
		t.Fatal("nothing rendered")
	}
	return snap.Render
}

func metric(t *testing.T, s *Session) string {
	t.Helper()
	m := find(mustRender(t, s).Nodes, "Metric")
	if m == nil {
		t.Fatal("no metric")
	}
	return m.String("value")
}

func press(t *testing.T, s *Session, typ string) {
	t.Helper()
	n := find(mustRender(t, s).Nodes, typ)
	if n == nil {
		t.Fatalf("no %s", typ)
	}
	id, ok := n.Handler("onPress")
	if !ok {
		id, ok = n.Handler("onChange")
	}
	if !ok {
		t.Fatalf("%s has no handler", typ)
	}
	s.Dispatch(id, nil)
}

func TestSessionKeepsStateAcrossEventsAndCompiles(t *testing.T) {
	s := NewSession(newFakeHost(), testBudgets)
	defer s.Close()
	s.Update(bakeSale, false)
	if got := metric(t, s); got != "10" {
		t.Fatalf("first render = %s", got)
	}
	press(t, s, "Button")
	press(t, s, "Button")
	if got := metric(t, s); got != "12" {
		t.Fatalf("after two presses = %s", got)
	}
	// The block changes, as a streaming block does: its state carries over.
	s.Update(strings.Replace(bakeSale, "Cookies sold", "Sold", 1), false)
	if got := metric(t, s); got != "12" {
		t.Fatalf("after a new compile = %s", got)
	}
	press(t, s, "Button")
	if find(mustRender(t, s).Nodes, "Badge") == nil {
		t.Fatal("state past 12 shows the badge")
	}
}

func TestSessionStreamsWithoutFlashingErrors(t *testing.T) {
	s := NewSession(newFakeHost(), testBudgets)
	defer s.Close()
	var last uint64
	for i := 1; i <= len(bakeSale); i++ {
		s.Update(bakeSale[:i], true)
		snap := s.Snapshot()
		if snap.Err != nil {
			t.Fatalf("prefix %d shows an error: %v", i, snap.Err)
		}
		if snap.Version < last {
			t.Fatal("version went back")
		}
		last = snap.Version
	}
	s.Update(bakeSale, false)
	if got := metric(t, s); got != "10" {
		t.Fatalf("finished block = %s", got)
	}
}

func TestSessionShowsTheErrorOfAFinishedBlock(t *testing.T) {
	s := NewSession(newFakeHost(), testBudgets)
	defer s.Close()
	s.Update(`<script>const x = missing.value</script><Text>{x}</Text>`, false)
	snap := s.Snapshot()
	if snap.Err == nil || !strings.Contains(snap.Err.Error(), "missing") {
		t.Fatalf("err = %v", snap.Err)
	}
	// While streaming, the last good render stays.
	s2 := NewSession(newFakeHost(), testBudgets)
	defer s2.Close()
	s2.Update(`<Text>ok</Text>`, true)
	s2.Update(`<Text>ok</Text><script>const y = missing.value</script>`, true)
	snap = s2.Snapshot()
	if snap.Err != nil || snap.Render == nil || snap.Render.Nodes[0].TextContent() != "ok" {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestSessionStopsEndlessLoops(t *testing.T) {
	s := NewSession(newFakeHost(), Budgets{First: 50 * time.Millisecond, Event: 20 * time.Millisecond})
	defer s.Close()
	start := time.Now()
	s.Update(`<script>const [n, setN] = useState(0)</script>
<Text>{n}</Text>
<Button onPress={() => { while (true) {} }}>Spin</Button>`, false)
	if got := mustRender(t, s).Nodes[0].TextContent(); got != "0" {
		t.Fatalf("text = %q", got)
	}
	press(t, s, "Button")
	snap := s.Snapshot()
	if snap.Stopped || snap.Err == nil || snap.Render == nil {
		t.Fatalf("one overrun shows an error beside the block and does not stop it: %+v", snap)
	}
	id, _ := find(snap.Render.Nodes, "Button").Handler("onPress")
	s.Dispatch(id, nil)
	snap = s.Snapshot()
	if !snap.Stopped || !errors.Is(snap.Err, ErrStopped) {
		t.Fatalf("snapshot = %+v", snap)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("stopping took %v", took)
	}
	// A stopped block does nothing more.
	s.Dispatch(0, nil)
	s.Update(`<Text>new</Text>`, false)
	if !s.Snapshot().Stopped {
		t.Fatal("a stopped block stays stopped")
	}
}

func TestSessionStopsAnEndlessFirstRender(t *testing.T) {
	s := NewSession(newFakeHost(), Budgets{First: 30 * time.Millisecond, Event: 20 * time.Millisecond})
	defer s.Close()
	start := time.Now()
	s.Update(`<script>for (;;) {}</script><Text>never</Text>`, false)
	if s.Snapshot().Err == nil {
		t.Fatal("an endless first render shows an error")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("took %v", took)
	}
}

func TestSessionBoundsMemory(t *testing.T) {
	s := NewSession(newFakeHost(), Budgets{First: 2 * time.Second, Event: 2 * time.Second, Memory: 8 << 20})
	defer s.Close()
	s.Update(`<script>const [n, setN] = useState(3)</script>
<Text>{n}</Text>
<Button onPress={() => { const a = []; for (;;) a.push("x".repeat(1000) + a.length) }}>Hog</Button>`, false)
	press(t, s, "Button")
	snap := s.Snapshot()
	if snap.Stopped || snap.Render == nil || snap.Render.Nodes[0].TextContent() != "3" {
		t.Fatalf("after one memory overrun the block starts again from its state: %+v", snap)
	}
	press(t, s, "Button")
	if !s.Snapshot().Stopped {
		t.Fatal("two overruns stop the block")
	}
}

func TestSessionHasNoWayOut(t *testing.T) {
	s := NewSession(newFakeHost(), testBudgets)
	defer s.Close()
	s.Update(`<Text>{[typeof fetch, typeof XMLHttpRequest, typeof WebSocket, typeof require, typeof process, typeof WebAssembly, typeof importScripts].join(",")}</Text>
<script>
const tryCode = (f) => { try { return String(f()) } catch (e) { return "blocked" } }
</script>
<Text>{tryCode(() => Function("return 1")())}</Text>
<Text>{tryCode(() => eval("2"))}</Text>`, false)
	nodes := mustRender(t, s).Nodes
	if got := nodes[0].TextContent(); got != strings.TrimSuffix(strings.Repeat("undefined,", 7), ",") {
		t.Fatalf("globals = %q", got)
	}
	if nodes[1].TextContent() != "blocked" || nodes[2].TextContent() != "blocked" {
		t.Fatalf("code from text ran: %q %q", nodes[1].TextContent(), nodes[2].TextContent())
	}
}

func TestSessionActsOnlyForThePerson(t *testing.T) {
	h := newFakeHost()
	s := NewSession(h, testBudgets)
	defer s.Close()
	s.Update(`<script>
kong.followUp("during render")
useEffect(() => { kong.open("https://example.com/effect") }, [])
setTimeout(() => kong.copy("from a timer"), 10)
</script>
<Button onPress={() => kong.followUp("Plan the bake sale")}>Plan</Button>`, false)
	for _, id := range h.pending() {
		h.fire(s, id)
	}
	if len(h.actions) != 0 {
		t.Fatalf("acted without the person: %+v", h.actions)
	}
	press(t, s, "Button")
	if len(h.actions) != 1 || h.actions[0] != (Action{Kind: ActionFollowUp, Text: "Plan the bake sale"}) {
		t.Fatalf("actions = %+v", h.actions)
	}
}

func TestSessionTimers(t *testing.T) {
	h := newFakeHost()
	s := NewSession(h, testBudgets)
	defer s.Close()
	s.Update(`<script>
const [ticks, setTicks] = useState(0)
const [done, setDone] = useState(false)
useEffect(() => {
  const id = setInterval(() => setTicks(t => t + 1), 1)
  return () => clearInterval(id)
}, [])
useEffect(() => { setTimeout(() => setDone(true), 0) }, [])
</script>
<Text>{ticks} {String(done)}</Text>`, false)
	if len(h.scheduled) != 2 {
		t.Fatalf("scheduled = %v", h.scheduled)
	}
	for id, d := range h.scheduled {
		if h.repeats[id] && d != minIntervalDelay || !h.repeats[id] && d != minTimerDelay {
			t.Fatalf("timer %d delay %v: delays have a floor", id, d)
		}
	}
	for _, id := range h.pending() {
		h.fire(s, id)
	}
	for _, id := range h.pending() {
		h.fire(s, id)
	}
	if got := mustRender(t, s).Nodes[0].TextContent(); got != "2 true" {
		t.Fatalf("text = %q", got)
	}
	// Many one-shot timers over time never pile up.
	s2 := NewSession(newFakeHost(), testBudgets)
	defer s2.Close()
	h2 := s2.host.(*fakeHost)
	s2.Update(`<script>const [n, setN] = useState(0)
useEffect(() => { setTimeout(() => setN(n + 1), 0) }, [n])</script><Text>{n}</Text>`, false)
	for i := 0; i < 3*maxTimers; i++ {
		for _, id := range h2.pending() {
			h2.fire(s2, id)
		}
	}
	if got := mustRender(t, s2).Nodes[0].TextContent(); got != "48" {
		t.Fatalf("one-shot chain reached %q", got)
	}
	s.Close()
	if len(h.scheduled) != 0 {
		t.Fatalf("closing leaves timers: %v", h.scheduled)
	}
}

func TestSessionControlValues(t *testing.T) {
	s := NewSession(newFakeHost(), testBudgets)
	defer s.Close()
	s.Update(`<script>const [v, setV] = useState(20)</script>
<Slider value={v} min={0} max={100} onChange={setV} />
<Text>{v * 2}</Text>`, false)
	sl := find(mustRender(t, s).Nodes, "Slider")
	id, _ := sl.Handler("onChange")
	s.Dispatch(id, 35.0)
	if got := find(mustRender(t, s).Nodes, "Text").TextContent(); got != "70" {
		t.Fatalf("text = %q", got)
	}
}
