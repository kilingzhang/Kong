//go:build !ios && !android

package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/MoeForge/moejs/webapi"
)

// The calls a script has as kong (docs/specs/workflows.md 3.6). Each gives
// a promise. What a call may do is the host's to decide.
const (
	CallRun         = "run"
	CallFilesRead   = "files.read"
	CallFilesWrite  = "files.write"
	CallFilesList   = "files.list"
	CallFilesExists = "files.exists"
	CallFetch       = "fetch"
	CallTask        = "task"
	CallAgent       = "agent"
	CallAsk         = "ask"
	CallTell        = "tell"
	CallDevices     = "devices"
	CallWait        = "wait"
	CallNow         = "now"
)

// Calls lists the calls of kong.
var Calls = []string{
	CallRun, CallFilesRead, CallFilesWrite, CallFilesList, CallFilesExists, CallFetch, CallTask,
	CallAgent, CallAsk, CallTell, CallDevices, CallWait, CallNow,
}

// Step is one call a script made, and what came back.
type Step struct {
	// N counts the calls of a script in the order it made them, from 1.
	N    int
	Call string
	// Args is the JSON array of what the call was given.
	Args string
	// Result is the answer as JSON, Err why there was none.
	Result string
	Err    string
	// Done is the place of the step among those that came back, from 1. It
	// is 0 while the call has no answer.
	Done int
}

// Host does what a script calls for, and keeps what it did.
type Host interface {
	// Begin keeps that a call was made, before anything is done for it. A
	// *Failure it returns fails the script with that reason; any other error
	// stops the script and says nothing about it.
	Begin(ctx context.Context, s Step) error
	// Do does the call and gives its answer as JSON, or an error the script
	// can catch. again says the call was begun before and has no answer:
	// the host goes on with what it began, does it once more, or refuses,
	// as the call allows. Do returns soon after ctx is done; what it gives
	// then is dropped.
	Do(ctx context.Context, s Step, again bool) (json.RawMessage, error)
	// End keeps what came back. Steps are ended one at a time, in the order
	// the script hears of them.
	End(ctx context.Context, s Step) error
}

// Job is one run of a node's script.
type Job struct {
	Code string
	// Knows is what the script is handed as its one argument.
	Knows map[string]any
	// Seed makes the chance a script takes the same each time it runs.
	Seed string
	// Now is the time the script reads: it stands still. A script that
	// needs the time of day asks kong.now().
	Now time.Time
	// Steps are the calls the script made before.
	Steps []Step
	Host  Host
}

// Outcome is what a script left.
type Outcome struct {
	// Exit is the exit it named, "" for the one that holds.
	Exit    string
	Text    string
	Results map[string]string
	// Log is the end of what it printed.
	Log string
}

// ErrStopped says the host refused to keep a step, as it does when the
// node the script runs for was left. It says nothing about the script.
var ErrStopped = errors.New("script: stopped by its host")

var errChanged = errors.New("script: it no longer does what it did")

const changedText = "The script was changed while it ran: it no longer makes the calls it made before. Run the node again."

// Check reads the code of a script and says what is wrong with it, without
// running it.
func (e *Engine) Check(code string) error {
	_, err := e.compile(code)
	return err
}

// Run runs a script until it ends, it fails, or ctx is done. It runs the
// script from its top: the calls it made before come back with the answers
// kept in job.Steps, in the order they came, and only what is new reaches
// the host. A *Failure says why the script did not hold up; any other error
// says it was stopped.
func (e *Engine) Run(ctx context.Context, job Job) (Outcome, error) {
	c, err := e.compile(job.Code)
	if err != nil {
		return Outcome{}, err
	}
	knows, err := json.Marshal(job.Knows)
	if err != nil {
		return Outcome{}, fmt.Errorf("script: what it is handed cannot be written: %w", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	r := &runner{ctx: runCtx, host: job.Host, steps: map[int]Step{}, waiting: map[int]settler{}, replayed: make(chan struct{})}
	for _, s := range job.Steps {
		r.steps[s.N] = s
		r.made = max(r.made, s.N)
		if s.Done > 0 {
			r.done = append(r.done, s)
		}
	}
	sort.Slice(r.done, func(i, j int) bool { return r.done[i].Done < r.done[j].Done })
	if len(r.done) == 0 {
		close(r.replayed)
	}
	// Nothing of a run goes on once Run returns: the calls under way are
	// called off and waited for, so the host never hears of a script that
	// is over.
	defer r.calls.Wait()
	defer cancel()

	rt := moejs.NewRuntime(moejs.Options{
		MemoryLimit: scriptMemory, DisableDynamicCode: true, MutableIntrinsics: true, Clock: stillClock(job.Now),
	})
	loop, err := eventloop.New(rt, eventloop.Options{TaskTimeout: e.slice, OnIdle: r.idle})
	if err != nil {
		return Outcome{}, fmt.Errorf("script: %w", err)
	}
	defer loop.Terminate()
	r.loop = loop
	// Of what a browser has a script gets URL and URLSearchParams, which only
	// read a text. The prelude takes the rest away.
	web, err := webapi.Install(loop, webapi.Options{})
	if err != nil {
		return Outcome{}, fmt.Errorf("script: %w", err)
	}
	defer web.Close()
	globals := map[string]any{
		"__kongCall":  rt.Function("call", 2, r.call),
		"__kongLog":   rt.Function("log", 1, r.print),
		"__kongEnd":   rt.Function("end", 2, r.end),
		"__kongSeed":  float64(seedOf(job.Seed)),
		"__kongCalls": strings.Join(Calls, " "),
	}
	for name, v := range globals {
		if err := rt.SetGlobal(name, v); err != nil {
			return Outcome{}, fmt.Errorf("script: %w", err)
		}
	}
	start, err := rt.RunScript(prelude())
	if err != nil {
		return Outcome{}, fmt.Errorf("script: its world could not be made: %w", err)
	}
	stop := context.AfterFunc(runCtx, func() { loop.Interrupt(context.Cause(runCtx)) })
	defer stop()

	var startErr error
	loop.RunOnLoop(func(rt *moejs.Runtime) {
		if startErr = rt.Load(c.mod); startErr != nil {
			return
		}
		fn, _ := rt.Export(c.hook)
		arg, err := rt.ParseJSON(knows)
		if err != nil {
			startErr = err
			return
		}
		_, startErr = rt.CallFunction(start, moejs.Undefined(), fn, arg)
	})
	err = loop.Run(nil)
	if err == nil {
		err = startErr
	}

	var refused *Failure
	switch halted := r.halted(); {
	case errors.Is(halted, errChanged):
		return Outcome{}, &Failure{Why: changedText}
	case errors.As(halted, &refused):
		return Outcome{}, refused
	case halted != nil:
		return Outcome{}, fmt.Errorf("%w: %w", ErrStopped, halted)
	}
	if cause := context.Cause(ctx); cause != nil {
		return Outcome{}, cause
	}
	if err == nil && r.seq < r.made {
		// It came to rest having made fewer calls than it made before.
		return Outcome{}, &Failure{Why: changedText}
	}
	switch {
	case err == nil:
	case taskTimedOut(err):
		return Outcome{}, failf("The script computed for more than %v without waiting for anything.", e.slice)
	case errors.Is(err, moejs.ErrMemoryLimit):
		return Outcome{}, failf("The script kept more than a script may (%d MB).", scriptMemory>>20)
	default:
		return Outcome{}, failf("The script failed: %s", thrownText(err))
	}
	switch {
	case !r.ended:
		return Outcome{}, failf("The script ended without an answer: it waits for something that never comes.")
	case r.failure != "":
		return Outcome{}, failf("The script failed: %s", r.failure)
	}
	out, err := outcomeOf(r.out)
	out.Log = string(r.log)
	return out, err
}

type settler = func(func(*moejs.Runtime) (moejs.Value, error))

// runner is one script as it runs.
type runner struct {
	ctx  context.Context
	host Host
	loop *eventloop.Loop

	// made is the last call the script made before.
	made int

	// What follows is used on the loop alone.
	seq     int
	steps   map[int]Step    // the calls made before, by N
	done    []Step          // those with an answer, in the order the answers came
	next    int             // the next of done to hand over
	waiting map[int]settler // calls made again whose answer is not its turn yet
	ended   bool
	out     string
	failure string
	log     []byte

	// calls counts the calls under way beside the loop.
	calls sync.WaitGroup

	// replayed closes once every answer kept was handed over. Answers that
	// are new wait for it, so the script hears everything in the order it
	// heard it before.
	replayed chan struct{}
	once     sync.Once
	// ending keeps an answer and its hand-over together, so the order the
	// host keeps is the order the script hears.
	ending sync.Mutex

	mu      sync.Mutex
	stopped error
}

// halt stops the script from inside.
func (r *runner) halt(why error) {
	r.mu.Lock()
	if r.stopped == nil {
		r.stopped = why
	}
	r.mu.Unlock()
	r.loop.Interrupt(why)
}

func (r *runner) halted() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

// call is kong's one way out: a call by name with its arguments as JSON.
func (r *runner) call(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	name, raw := moejs.Arg(args, 0).String(), moejs.Arg(args, 1).String()
	r.seq++
	n := r.seq
	p, settle := r.loop.NewPromise()
	if rec, made := r.steps[n]; made {
		switch {
		case rec.Call != name || rec.Args != raw:
			r.halt(errChanged)
		case rec.Done > 0:
			r.waiting[n] = settle
			r.pump()
		default:
			r.calls.Add(1)
			go r.do(rec, settle, true)
		}
		return p, nil
	}
	if r.next < len(r.done) {
		// A new call while answers of old ones wait: the script goes
		// another way than it went.
		r.halt(errChanged)
		return p, nil
	}
	step := Step{N: n, Call: name, Args: raw}
	if err := r.host.Begin(r.ctx, step); err != nil {
		r.halt(err)
		return p, nil
	}
	r.calls.Add(1)
	go r.do(step, settle, false)
	return p, nil
}

// pump hands over the answers kept, in the order they came, as far as the
// script has made their calls again.
func (r *runner) pump() {
	for r.next < len(r.done) {
		s := r.done[r.next]
		settle, ok := r.waiting[s.N]
		if !ok {
			return
		}
		delete(r.waiting, s.N)
		r.next++
		settle(answer(s))
	}
	r.once.Do(func() { close(r.replayed) })
}

// idle is called when the script waits and nothing is on its way to it on
// the loop. A script that waits while answers kept were not asked for again
// goes another way than it went.
func (r *runner) idle() {
	if r.next < len(r.done) {
		r.halt(errChanged)
	}
}

// do does a call beside the loop and hands its answer over.
func (r *runner) do(step Step, settle settler, again bool) {
	defer r.calls.Done()
	if r.ctx.Err() != nil {
		return
	}
	res, err := r.host.Do(r.ctx, step, again)
	select {
	case <-r.replayed:
	case <-r.ctx.Done():
		return
	}
	if r.ctx.Err() != nil {
		return // stopped: what the call came to says nothing
	}
	switch {
	case err != nil:
		step.Err = err.Error()
	case len(res) > MaxAnswer:
		step.Err = fmt.Sprintf("the answer of %s is longer than %d KB", step.Call, MaxAnswer>>10)
	default:
		step.Result = string(res)
	}
	r.ending.Lock()
	defer r.ending.Unlock()
	if r.halted() != nil || r.ctx.Err() != nil {
		return
	}
	if err := r.host.End(r.ctx, step); err != nil {
		r.halt(err)
		return
	}
	settle(answer(step))
}

// answer settles the promise of a call with what came back.
func answer(s Step) func(*moejs.Runtime) (moejs.Value, error) {
	return func(rt *moejs.Runtime) (moejs.Value, error) {
		switch {
		case s.Err != "":
			return moejs.Undefined(), errors.New(s.Err)
		case s.Result == "":
			return moejs.Undefined(), nil
		}
		return rt.ParseJSON([]byte(s.Result))
	}
}

// print keeps the end of what the script printed.
func (r *runner) print(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	r.log = append(append(r.log, moejs.Arg(args, 0).String()...), '\n')
	if len(r.log) > 2*maxLog {
		r.log = append(r.log[:0], r.log[len(r.log)-maxLog:]...)
	}
	return moejs.Undefined(), nil
}

// end takes what the script came to: what it returned as JSON, or what it
// threw.
func (r *runner) end(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	if !r.ended {
		r.ended, r.out, r.failure = true, moejs.Arg(args, 0).String(), moejs.Arg(args, 1).String()
		// The script is over when its function is: calls it did not wait
		// for are called off.
		r.loop.StopNoWait()
	}
	return moejs.Undefined(), nil
}

// outcomeOf reads what a script returned. Nothing, true, a text, or a
// number hold; false does not. An object names its exit, its text, and its
// results, or is its results.
func outcomeOf(raw string) (Outcome, error) {
	if len(raw) > MaxAnswer {
		return Outcome{}, failf("What the script returned is longer than %d KB.", MaxAnswer>>10)
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return Outcome{}, failf("What the script returned cannot be kept: %v", err)
	}
	switch x := v.(type) {
	case nil:
		return Outcome{}, nil
	case bool:
		if !x {
			return Outcome{Exit: "no"}, nil
		}
		return Outcome{}, nil
	case string:
		return Outcome{Text: x}, nil
	case map[string]any:
		_, hasExit := x["exit"]
		_, hasText := x["text"]
		_, hasResults := x["results"]
		if !hasExit && !hasText && !hasResults {
			return Outcome{Results: resultsOf(x)}, nil
		}
		out := Outcome{}
		if hasExit {
			exit, ok := x["exit"].(string)
			if !ok {
				return Outcome{}, failf("The exit a script names is a text.")
			}
			out.Exit = strings.TrimSpace(exit)
		}
		if hasText {
			out.Text = textOf(x["text"])
		}
		if results, ok := x["results"].(map[string]any); ok {
			out.Results = resultsOf(results)
		}
		return out, nil
	}
	return Outcome{Text: textOf(v)}, nil
}

func resultsOf(m map[string]any) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for name, v := range m {
		out[name] = textOf(v)
	}
	return out
}

// textOf writes a value as the text a later node reads.
func textOf(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func seedOf(seed string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	return h.Sum32()
}

var preludeOnce = sync.OnceValue(func() *moejs.Script {
	s, err := moejs.CompileScript("kong.js", preludeSource)
	if err != nil {
		panic("script: the prelude does not compile: " + err.Error())
	}
	return s
})

func prelude() *moejs.Script { return preludeOnce() }

// preludeSource makes the world of a script: kong and console, a chance
// that is the same each time, and no timers. Its value is the function that
// starts the script.
const preludeSource = `"use strict";
(function () {
  const g = globalThis;
  const call = g.__kongCall, log = g.__kongLog, end = g.__kongEnd, calls = g.__kongCalls;
  let seed = g.__kongSeed >>> 0;
  for (const name of ["__kongCall", "__kongLog", "__kongEnd", "__kongSeed", "__kongCalls",
    "setTimeout", "setInterval", "setImmediate", "clearTimeout", "clearInterval", "clearImmediate",
    "fetch", "performance", "Performance", "Headers", "Request", "Response", "DOMException", "Event", "EventTarget",
    "AbortSignal", "AbortController", "ReadableStream", "ReadableStreamDefaultReader", "ReadableStreamDefaultController",
    "WritableStream", "WritableStreamDefaultWriter", "WritableStreamDefaultController", "TransformStream",
    "TransformStreamDefaultController", "ByteLengthQueuingStrategy", "CountQueuingStrategy", "TextDecoderStream", "TextEncoderStream"]) {
    try { delete g[name]; } catch (e) { g[name] = undefined; }
  }
  Math.random = function random() {
    seed = (seed + 0x6D2B79F5) >>> 0;
    let t = seed;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  Object.freeze(Math);
  const show = (a) => {
    if (typeof a === "string") return a;
    try { const s = JSON.stringify(a); return s === undefined ? String(a) : s; } catch (e) { return String(a); }
  };
  const say = (...args) => { log(args.map(show).join(" ")); };
  g.console = Object.freeze({ log: say, info: say, debug: say, warn: say, error: say });
  const kong = {};
  for (const name of calls.split(" ")) {
    const parts = name.split(".");
    let at = kong;
    for (const part of parts.slice(0, -1)) at = at[part] || (at[part] = {});
    at[parts[parts.length - 1]] = (...args) => call(name, JSON.stringify(args));
  }
  for (const key of Object.keys(kong)) if (typeof kong[key] === "object") Object.freeze(kong[key]);
  g.kong = Object.freeze(kong);
  const text = (e) => {
    try {
      if (e && typeof e === "object" && "message" in e) return (e.name ? e.name + ": " : "") + e.message;
      return String(e);
    } catch (x) { return "something that cannot be shown"; }
  };
  return function start(run, flow) {
    let p;
    try { p = Promise.resolve(run(flow)); } catch (e) { p = Promise.reject(e); }
    p.then((v) => {
      let s;
      try { s = JSON.stringify(v === undefined ? null : v); } catch (e) { end("", "what it returned cannot be kept: " + text(e)); return; }
      end(s === undefined ? "null" : s, "");
    }, (e) => { end("", text(e)); });
  };
})();
`
