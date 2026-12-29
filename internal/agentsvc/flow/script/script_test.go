//go:build !ios && !android

package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var knows = map[string]any{
	"round":    3,
	"wanted":   "Sign in with a passkey",
	"files":    []any{"auth/refresh.go", "auth/login_view.go", "README.md"},
	"findings": []any{},
	"nodes":    map[string]any{"plan": map[string]any{"text": "Two items.", "exit": "ok"}},
}

// A rule is an expression, or statements that return, over what the run
// knows. It gives yes or no, a name, or a list.
func TestARuleReadsWhatTheRunKnows(t *testing.T) {
	e := New(Options{})
	for _, c := range []struct {
		code string
		want any
	}{
		{`files.some(f => f.endsWith(".go")) && findings.length === 0 && round < 5`, true},
		{`files.every(f => f.endsWith(".md"))`, false},
		{`round >= 3 ? "plan" : "build"`, "plan"},
		{`files.filter(f => f.startsWith("auth/"))`, []any{"auth/refresh.go", "auth/login_view.go"}},
		{"const docs = files.filter(f => f.endsWith(\".md\"));\nreturn docs.length;", float64(1)},
		{`nodes.plan.text`, "Two items."},
		{`undefined`, nil},
	} {
		got, err := e.Rule(context.Background(), c.code, knows)
		if err != nil {
			t.Fatalf("%s: %v", c.code, err)
		}
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s gave %v, want %v", c.code, got, c.want)
		}
	}
}

// A rule that misbehaves fails with why, and takes nothing with it.
func TestARuleThatMisbehavesFailsWithWhy(t *testing.T) {
	e := New(Options{Rule: 30 * time.Millisecond})
	for _, c := range []struct{ name, code, why string }{
		{"bad code", `files.some(`, "cannot be read"},
		{"empty", `  `, "empty"},
		{"throws", `nodes.build.text`, "The rule failed: TypeError"},
		{"never ends", `(() => { for (;;) {} })()`, "computed for more than"},
		{"waits", `Promise.resolve(true)`, "cannot wait"},
		{"code from a string", `eval("1 + 1")`, "The rule failed: EvalError"},
		{"a function from a string", `new Function("return 1")()`, "The rule failed: EvalError"},
		{"reaches for kong", `kong.run("ls")`, "The rule failed: ReferenceError"},
		{"reaches for the network", `fetch("https://example.com")`, "The rule failed: ReferenceError"},
		{"reaches for a timer", `setTimeout(() => 1, 1)`, "The rule failed: ReferenceError"},
	} {
		start := time.Now()
		_, err := e.Rule(context.Background(), c.code, knows)
		var f *Failure
		if !errors.As(err, &f) || !strings.Contains(f.Why, c.why) {
			t.Errorf("%s: got %v, want a failure with %q", c.name, err, c.why)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s took %v", c.name, took)
		}
	}
	// A rule that is stopped from outside is no failure of the rule.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Rule(ctx, `true`, knows); err == nil || errors.As(err, new(*Failure)) {
		t.Errorf("a stopped rule gave %v", err)
	}
}

// memHost keeps the steps of a script as a run would, and answers calls with
// what the test says.
type memHost struct {
	mu     sync.Mutex
	steps  map[int]Step
	order  int
	fresh  []string // the calls that were really done, in the order they began
	again  []string // the calls that were taken up again
	do     func(ctx context.Context, s Step, again bool) (json.RawMessage, error)
	refuse error
}

func newHost(do func(ctx context.Context, s Step, again bool) (json.RawMessage, error)) *memHost {
	return &memHost{steps: map[int]Step{}, do: do}
}

func (h *memHost) Begin(_ context.Context, s Step) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.refuse != nil {
		return h.refuse
	}
	h.steps[s.N] = s
	return nil
}

func (h *memHost) Do(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
	h.mu.Lock()
	if again {
		h.again = append(h.again, s.Call+s.Args)
	} else {
		h.fresh = append(h.fresh, s.Call+s.Args)
	}
	h.mu.Unlock()
	return h.do(ctx, s, again)
}

func (h *memHost) End(_ context.Context, s Step) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.refuse != nil {
		return h.refuse
	}
	h.order++
	s.Done = h.order
	h.steps[s.N] = s
	return nil
}

func (h *memHost) journal() []Step {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Step, 0, len(h.steps))
	for _, s := range h.steps {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N < out[j].N })
	return out
}

func (h *memHost) did() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.fresh...)
}

func echo(_ context.Context, s Step, _ bool) (json.RawMessage, error) {
	return json.RawMessage(fmt.Sprintf(`{"call":%q,"args":%s}`, s.Call, s.Args)), nil
}

func job(code string, h *memHost) Job {
	return Job{Code: code, Knows: knows, Seed: "run-1/v3", Now: time.UnixMilli(1798243200000), Steps: h.journal(), Host: h}
}

// A script is the body of a function, or a module that exports run. It
// calls kong, and what it returns is what its node leaves.
func TestAScriptCallsKongAndLeavesWhatItReturns(t *testing.T) {
	e := New(Options{})
	h := newHost(func(_ context.Context, s Step, _ bool) (json.RawMessage, error) {
		switch s.Call {
		case CallRun:
			return json.RawMessage(`{"ok":true,"output":"v1.4.2\n"}`), nil
		case CallFilesRead:
			return json.RawMessage(`"1.4.1"`), nil
		}
		return nil, errors.New("this call is not granted to the node")
	})
	out, err := e.Run(context.Background(), job(`
		const tag = await kong.run("git describe --tags");
		const kept = await kong.files.read("VERSION");
		console.log("tag", tag.output.trim(), { kept });
		let told = "";
		try { await kong.tell("hello"); } catch (e) { told = e.message; }
		return { text: "Next is " + tag.output.trim(), results: { version: tag.output.trim(), kept, told, round: flow.round } };
	`, h))
	if err != nil {
		t.Fatal(err)
	}
	if out.Exit != "" || out.Text != "Next is v1.4.2" || out.Results["version"] != "v1.4.2" || out.Results["kept"] != "1.4.1" ||
		out.Results["told"] != "this call is not granted to the node" || out.Results["round"] != "3" {
		t.Fatalf("the script left %+v", out)
	}
	if out.Log != "tag v1.4.2 {\"kept\":\"1.4.1\"}\n" {
		t.Fatalf("it printed %q", out.Log)
	}
	steps := h.journal()
	if len(steps) != 3 || steps[0].Call != CallRun || steps[0].Args != `["git describe --tags"]` || steps[1].Call != CallFilesRead ||
		steps[2].Call != CallTell || steps[2].Err == "" || steps[0].Done != 1 || steps[2].Done != 3 {
		t.Fatalf("the steps are %+v", steps)
	}

	// The same as a module, with types.
	h = newHost(echo)
	out, err = e.Run(context.Background(), job(`
		type Flow = { wanted: string; round: number };
		export async function run(flow: Flow) {
			const devices: { args: unknown[] } = await kong.devices();
			return flow.wanted.length > 5 && devices.args.length === 0;
		}
	`, h))
	if err != nil || out.Exit != "" {
		t.Fatalf("the module left %+v, %v", out, err)
	}
	for code, want := range map[string]Outcome{
		`return false`:  {Exit: "no"},
		`return "done"`: {Text: "done"},
		`return 42`:     {Text: "42"},
		`return { exit: "retry", text: "not yet" }`:   {Exit: "retry", Text: "not yet"},
		`return { version: "2", list: [1, 2] }`:       {Results: map[string]string{"version": "2", "list": "[1,2]"}},
		`export default (flow) => flow.round > 2`:     {},
		`export default async (flow) => flow.round<2`: {Exit: "no"},
		``: {},
	} {
		if code == "" {
			continue
		}
		got, err := e.Run(context.Background(), job(code, newHost(echo)))
		if err != nil || got.Exit != want.Exit || got.Text != want.Text || fmt.Sprint(got.Results) != fmt.Sprint(want.Results) {
			t.Errorf("%s left %+v (%v), want %+v", code, got, err, want)
		}
	}
}

// loopScript goes round until a check holds, with two judges side by side
// in every round.
const loopScript = `
	await kong.agent({ say: "plan: " + flow.wanted });
	let round = 0;
	for (;;) {
		round++;
		await kong.agent({ say: "build", round });
		const check = await kong.run("go test ./...", { round });
		if (!check.ok) continue;
		const [review, look] = await Promise.all([
			kong.agent({ say: "review", round }),
			kong.agent({ say: "look", device: "iphone", round }),
		]);
		if (review.findings.length === 0 && look.ok) break;
	}
	await kong.ask("Is this what you wanted?");
	return { rounds: round, chance: Math.random(), at: Date.now() };
`

func loopWorld(_ context.Context, s Step, _ bool) (json.RawMessage, error) {
	switch {
	case s.Call == CallRun && strings.Contains(s.Args, `"round":1`):
		return json.RawMessage(`{"ok":false}`), nil
	case strings.Contains(s.Args, `"say":"review"`) && strings.Contains(s.Args, `"round":2`):
		return json.RawMessage(`{"ok":true,"findings":["spins forever offline"]}`), nil
	case strings.Contains(s.Args, `"say":"look"`):
		time.Sleep(3 * time.Millisecond) // the reviewer answers first
	}
	return json.RawMessage(`{"ok":true,"findings":[]}`), nil
}

// A script that is cut off runs again from its top over the steps kept:
// every call is done once, the script hears the answers in the order it
// heard them, and what it leaves is the same, its chance and its clock
// included (docs/specs/workflows.md 8.3).
func TestAScriptCutOffGoesOnWhereItStood(t *testing.T) {
	e := New(Options{})
	whole := newHost(loopWorld)
	want, err := e.Run(context.Background(), job(loopScript, whole))
	if err != nil {
		t.Fatal(err)
	}
	if want.Results["rounds"] != "3" || want.Results["at"] != "1798243200000" {
		t.Fatalf("the script left %+v", want)
	}

	h := newHost(nil)
	runs := 0
	for {
		runs++
		if runs > 40 {
			t.Fatal("the script never came to its end")
		}
		ctx, cancel := context.WithCancel(context.Background())
		fresh := 0
		var mu sync.Mutex
		h.do = func(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
			mu.Lock()
			fresh++
			die := fresh > 2
			mu.Unlock()
			if die {
				cancel() // Kong dies with the call under way
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return loopWorld(ctx, s, again)
		}
		got, err := e.Run(ctx, job(loopScript, h))
		cancel()
		if err != nil {
			if errors.As(err, new(*Failure)) {
				t.Fatalf("run %d failed: %v", runs, err)
			}
			continue
		}
		if fmt.Sprint(got.Results) != fmt.Sprint(want.Results) {
			t.Fatalf("after %d runs it left %v, the whole run left %v", runs, got.Results, want.Results)
		}
		break
	}
	if runs < 4 {
		t.Fatalf("it was cut off only %d times", runs-1)
	}
	// No call was made anew twice; those that were under way when Kong died
	// were taken up again. Together they are the calls of the whole run.
	seen := map[string]int{}
	for _, c := range h.did() {
		if seen[c]++; seen[c] > 1 {
			t.Fatalf("%s was made anew twice", c)
		}
	}
	for _, c := range h.again {
		seen[c]++
	}
	if all := whole.did(); len(seen) != len(all) {
		t.Fatalf("%d calls reached the host, the whole run made %d:\n%v\n%v\n%v", len(seen), len(all), h.did(), h.again, all)
	}
	if len(h.again) == 0 {
		t.Fatal("no call was taken up again")
	}
	a, b := h.journal(), whole.journal()
	for i := range b {
		if a[i].Call != b[i].Call || a[i].Args != b[i].Args || a[i].Result != b[i].Result {
			t.Fatalf("step %d is %+v, the whole run had %+v", i+1, a[i], b[i])
		}
	}

	// Running it once more over all its steps does nothing new.
	before := len(h.did())
	h.do = func(context.Context, Step, bool) (json.RawMessage, error) {
		t.Error("a finished script called its host")
		return nil, errors.New("no")
	}
	got, err := e.Run(context.Background(), job(loopScript, h))
	if err != nil || fmt.Sprint(got.Results) != fmt.Sprint(want.Results) || len(h.did()) != before {
		t.Fatalf("run again it left %v, %v", got.Results, err)
	}
}

// Answers that came in another order than their calls were made come back
// in the order they came: what the script did next depended on it.
func TestAScriptHearsAnswersInTheOrderTheyCame(t *testing.T) {
	const code = `
		const first = await Promise.race([
			kong.agent({ say: "mac" }).then(() => "mac"),
			kong.agent({ say: "windows" }).then(() => "windows"),
		]);
		const next = await kong.run("report " + first);
		return { first, next: next.args[0] };
	`
	e := New(Options{})
	h := newHost(func(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
		if strings.Contains(s.Args, "mac") {
			time.Sleep(30 * time.Millisecond)
		}
		return echo(ctx, s, again)
	})
	out, err := e.Run(context.Background(), job(code, h))
	if err != nil || out.Results["first"] != "windows" || out.Results["next"] != "report windows" {
		t.Fatalf("it left %+v, %v", out, err)
	}
	// The script ended without waiting for the Mac: that call has no
	// answer. Again over the steps kept, the Mac is taken up again and
	// answers at once, and the script still hears windows first.
	if steps := h.journal(); len(steps) != 3 || steps[0].Done != 0 || steps[1].Done != 1 || steps[2].Done != 2 {
		t.Fatalf("the steps are %+v", steps)
	}
	h.do = func(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
		if !again {
			t.Error("a call was made anew")
		}
		return echo(ctx, s, again)
	}
	out, err = e.Run(context.Background(), job(code, h))
	if err != nil || out.Results["first"] != "windows" || out.Results["next"] != "report windows" {
		t.Fatalf("again it left %+v, %v", out, err)
	}
}

// A call that had no answer when the script was cut off is taken up again.
// Whatever it answers now, and however fast, the script hears it after the
// answers it heard before.
func TestAnAnswerThatIsNewWaitsForThoseKept(t *testing.T) {
	const code = `
		const slow = kong.agent({ say: "mac" }).then(() => "mac");
		let spun = 0;
		for (let i = 0; i < 1600000; i++) spun += i % 7;
		const first = await Promise.race([slow, kong.agent({ say: "windows" }).then(() => "windows")]);
		const next = await kong.run("report " + first);
		return { first, next: next.args[0], spun };
	`
	e := New(Options{})
	h := newHost(func(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
		if strings.Contains(s.Args, "mac") {
			<-ctx.Done() // the Mac never answers while the script runs
			return nil, ctx.Err()
		}
		return echo(ctx, s, again)
	})
	out, err := e.Run(context.Background(), job(code, h))
	if err != nil || out.Results["first"] != "windows" {
		t.Fatalf("it left %+v, %v", out, err)
	}
	if steps := h.journal(); len(steps) != 3 || steps[0].Done != 0 || steps[1].Done != 1 || steps[2].Done != 2 {
		t.Fatalf("the steps are %+v", steps)
	}
	// Again, the Mac answers at once, long before the script asks for
	// windows again. A script that is over before the Mac was asked proves
	// nothing, so it is run until the Mac was.
	steps := h.journal()
	for try := 1; ; try++ {
		var answered atomic.Bool
		h.do = func(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
			if !again || !strings.Contains(s.Args, "mac") {
				t.Errorf("%s%s reached the host (again %v)", s.Call, s.Args, again)
			}
			answered.Store(true)
			return echo(ctx, s, again)
		}
		j := job(code, h)
		j.Steps = steps
		out, err = e.Run(context.Background(), j)
		if err != nil || out.Results["first"] != "windows" || out.Results["next"] != "report windows" {
			t.Fatalf("again it left %+v, %v", out, err)
		}
		if answered.Load() {
			return
		}
		if try == 20 {
			t.Fatal("the call without an answer was never taken up again")
		}
	}
}

// A script that was changed while it ran makes other calls than those kept.
// It fails and says so; nothing kept is handed to a call it was not for.
func TestAScriptThatWasChangedSaysSo(t *testing.T) {
	e := New(Options{})
	h := newHost(echo)
	if _, err := e.Run(context.Background(), job(`await kong.run("a"); await kong.run("b"); return 1;`, h)); err != nil {
		t.Fatal(err)
	}
	for name, code := range map[string]string{
		"another call":    `await kong.run("a"); await kong.run("c"); return 1;`,
		"a call left out": `await kong.run("b"); return 1;`,
		"none of them":    `await new Promise(() => {});`,
		"fewer":           `await kong.run("a"); await new Promise(() => {});`,
	} {
		before := len(h.did())
		_, err := e.Run(context.Background(), job(code, h))
		var f *Failure
		if !errors.As(err, &f) || f.Why != changedText {
			t.Errorf("%s: got %v", name, err)
		}
		if len(h.did()) != before {
			t.Errorf("%s: the changed script reached its host", name)
		}
	}
	// One that makes the same calls and then more goes on.
	if out, err := e.Run(context.Background(), job(`await kong.run("a"); await kong.run("b"); const c = await kong.run("c"); return c.args[0];`, h)); err != nil || out.Text != "c" {
		t.Fatalf("it left %+v, %v", out, err)
	}
}

// A script that misbehaves fails with why. It has no timers, no network, no
// code from a string, and no imports.
func TestAScriptThatMisbehavesFailsWithWhy(t *testing.T) {
	e := New(Options{Slice: 50 * time.Millisecond})
	for _, c := range []struct{ name, code, why string }{
		{"bad code", `const = 3;`, "cannot be read"},
		{"bad module", "export async function run( {", "cannot be read"},
		{"empty", ``, "empty"},
		{"throws", `throw new Error("the tag is missing")`, "The script failed: Error: the tag is missing"},
		{"throws a text", `throw "plain"`, "The script failed: plain"},
		{"a call fails and nobody catches", `await kong.tell("x")`, "The script failed: Error: not granted"},
		{"never ends at its start", `for (;;) {}`, "computed for more than"},
		{"never ends after a wait", `await kong.now(); for (;;) {}`, "computed for more than"},
		{"waits for nothing", `await new Promise(() => {})`, "waits for something that never comes"},
		{"returns what cannot be kept", `const a = {}; a.a = a; return a;`, "cannot be kept"},
		{"imports", "import fs from \"fs\";\nexport async function run() { return fs.readFileSync(\"x\"); }", "cannot import"},
		{"imports late", `const m = await import("fs"); return 1;`, "The script failed"},
		{"code from a string", `return eval("1")`, "EvalError"},
		{"a timer", `setTimeout(() => {}, 10)`, "ReferenceError"},
		{"the network", `await fetch("https://example.com")`, "ReferenceError"},
		{"a wrong exit", `return { exit: 3 }`, "exit a script names is a text"},
	} {
		h := newHost(func(_ context.Context, s Step, _ bool) (json.RawMessage, error) {
			if s.Call == CallNow {
				return json.RawMessage(`1`), nil
			}
			return nil, errors.New("not granted")
		})
		start := time.Now()
		_, err := e.Run(context.Background(), job(c.code, h))
		var f *Failure
		if !errors.As(err, &f) || !strings.Contains(f.Why, c.why) {
			t.Errorf("%s: got %v, want a failure with %q", c.name, err, c.why)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s took %v", c.name, took)
		}
	}
	if err := e.Check(`const = 3;`); err == nil {
		t.Error("bad code passed the check")
	}
	if err := e.Check(`return await kong.now()`); err != nil {
		t.Errorf("good code did not pass the check: %v", err)
	}
}

// What a rule or a script keeps has a limit of its own, whatever time it has.
func TestKeepingTooMuchFailsWithWhy(t *testing.T) {
	e := New(Options{Rule: time.Minute, Slice: time.Minute})
	_, err := e.Rule(context.Background(), `(() => { const a = []; for (;;) a.push(new Array(1000).fill("x")); })()`, knows)
	var f *Failure
	if !errors.As(err, &f) || !strings.Contains(f.Why, "The rule kept more than") {
		t.Errorf("the rule: %v", err)
	}
	h := newHost(func(context.Context, Step, bool) (json.RawMessage, error) { return json.RawMessage(`1`), nil })
	_, err = e.Run(context.Background(), job(`const a = []; for (;;) { a.push(new Array(1000).fill("x")); if (a.length % 2000 === 0) await kong.now(); }`, h))
	if !errors.As(err, &f) || !strings.Contains(f.Why, "The script kept more than") {
		t.Errorf("the script: %v", err)
	}
}

// The clock of a script stands still and its chance is the same each time,
// so that running it again gives the same.
func TestAScriptReadsTheSameClockAndChanceEachTime(t *testing.T) {
	e := New(Options{})
	const code = `return { now: Date.now(), year: new Date().getUTCFullYear(), a: Math.random(), b: Math.random() }`
	one, err := e.Run(context.Background(), job(code, newHost(echo)))
	if err != nil {
		t.Fatal(err)
	}
	two, _ := e.Run(context.Background(), job(code, newHost(echo)))
	if fmt.Sprint(one.Results) != fmt.Sprint(two.Results) || one.Results["a"] == one.Results["b"] || one.Results["now"] != "1798243200000" {
		t.Fatalf("%v and then %v", one.Results, two.Results)
	}
	other := job(code, newHost(echo))
	other.Seed = "run-2/v1"
	three, _ := e.Run(context.Background(), other)
	if three.Results["a"] == one.Results["a"] {
		t.Fatalf("another node has the same chance: %v", three.Results)
	}
}

// A host that will not keep a step stops the script, and so does the end of
// its context. Neither is a failure of the script.
func TestAScriptIsStoppedFromOutside(t *testing.T) {
	e := New(Options{})
	h := newHost(echo)
	h.refuse = errors.New("the node was left")
	_, err := e.Run(context.Background(), job(`await kong.run("a"); return 1;`, h))
	if !errors.Is(err, ErrStopped) || errors.As(err, new(*Failure)) || len(h.did()) != 0 {
		t.Fatalf("a refused step gave %v, did %v", err, h.did())
	}

	// A call that never comes back does not keep a stopped script.
	ctx, cancel := context.WithCancel(context.Background())
	entered := make(chan struct{})
	h = newHost(func(ctx context.Context, _ Step, _ bool) (json.RawMessage, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	ended := make(chan error, 1)
	go func() {
		_, err := e.Run(ctx, job(`await kong.agent({ say: "build" }); return 1;`, h))
		ended <- err
	}()
	<-entered
	cancel()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a stopped script gave %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stopped script did not end")
	}
	if steps := h.journal(); len(steps) != 1 || steps[0].Done != 0 || steps[0].Err != "" {
		t.Fatalf("the call that was under way is kept as %+v", steps)
	}
}

// A script waits as long as it has to: only what it computes has a budget.
func TestAScriptMayWaitLongerThanItMayCompute(t *testing.T) {
	e := New(Options{Slice: 40 * time.Millisecond})
	h := newHost(func(ctx context.Context, s Step, again bool) (json.RawMessage, error) {
		time.Sleep(150 * time.Millisecond)
		return echo(ctx, s, again)
	})
	out, err := e.Run(context.Background(), job(`const a = await kong.agent({ say: "build" }); return a.call;`, h))
	if err != nil || out.Text != CallAgent {
		t.Fatalf("it left %+v, %v", out, err)
	}
}

// A name there is none of is told from the code: a script that comes to it and
// catches that would blame something else. A script has URL, and nothing more of
// what a browser has.
func TestTheNamesAScriptReadsAreThere(t *testing.T) {
	e := New(Options{})
	handed := []string{"before", "fields", "files", "wanted"}
	for _, c := range []struct{ name, code, why string }{
		{"what there is", `const { hostname: at } = new URL(flow.fields.webhook);
const { files, wanted: said = "" } = flow;
class Row { size = files.length; get text() { return said; } }
rows: for (const [i, f] of files.entries()) { if (i > 3) break rows; }
const send = async ({ body, ...more }) => { try { return await kong.fetch(at, { body, ...more }); } catch (error) { console.log(error.message); } };
await kong.files.read(flow.before ?? "a");
if (typeof process !== "undefined") return { exit: "no" };
return { text: new Row().text + [..."ab"].map((x) => x).join(""), results: { flow, at } };`, ""},
		{"a module", `export async function run(flow: { files: string[] }) { return flow.files.length }`, ""},
		{"a browser's", `const t = await fetch(flow.fields.webhook)`, "There is no fetch in a script"},
		{"node's", `const { execSync } = require("child_process")`, "There is no require in a script"},
		{"caught", `try { Buffer.from("x") } catch { return { exit: "no", text: "The address is wrong." } }`, "There is no Buffer in a script"},
		{"not declared", `total = 3; return total`, "There is no total in a script"},
		{"of flow", `return { text: flow.text || "" }`, "flow has no text. It has before, fields, files, wanted."},
		{"of flow, asked softly", `return flow?.result`, "flow has no result"},
		{"of flow, taken apart", `const { files, output } = flow; return output`, "flow has no output"},
		{"of flow in a module", `export default async function ({ diff }) { return diff }`, "flow has no diff"},
		{"of kong", `await kong.http.post("x")`, "kong has no http. It has run, files, fetch, "},
		{"of kong.files", `await kong.files.delete("x")`, "kong.files has no delete. It has read, write, list, exists."},
		{"an answer read twice", `const r = await kong.fetch("https://a.b"); return (await r.json()).name`, "JSON.parse(answer.text)"},
	} {
		err := e.CheckNames(c.code, handed)
		if c.why == "" && err != nil || c.why != "" && (err == nil || !strings.Contains(err.Error(), c.why)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.why)
		}
	}
	out, err := e.Run(context.Background(), job(`const u = new URL("/b?c=d e", "https://a.example/x");
let bad = ""; try { new URL("nowhere") } catch (e) { bad = e.name }
return [u.href, new URLSearchParams({ q: "a&b" }).toString(), bad, typeof fetch, typeof performance, typeof Response, typeof setTimeout].join(" ")`, newHost(nil)))
	if want := "https://a.example/b?c=d%20e q=a%26b TypeError undefined undefined undefined undefined"; err != nil || out.Text != want {
		t.Fatalf("%q, %v, want %q", out.Text, err, want)
	}
	bare, _ := e.Rule(context.Background(), `files.concat(Object.getOwnPropertyNames(globalThis))`, map[string]any{"files": []any{}})
	for _, name := range world() {
		if list, _ := bare.([]any); !slices.Contains(list, any(name)) && !slices.Contains([]string{"kong", "console", "URL", "URLSearchParams", "arguments"}, name) {
			t.Errorf("a script finds %s", name)
		}
	}
}
