//go:build !ios && !android

// Package script works out the rules of a Workflow and runs the scripts of
// its nodes on moejs (docs/specs/workflows.md 3.6). It knows nothing of
// runs: a rule reads what it is handed, and what a script calls for is done
// by its host. A script has no network, no files, no timers, and no code
// made from a string; its clock stands still and its chance is the same
// each time, so that running it again over the calls it made before brings
// it to where it stood.
package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/eventloop"
)

// What a rule and a script may take.
const (
	// RuleBudget is how long a rule may compute.
	RuleBudget = 100 * time.Millisecond
	// ruleMemory is what a rule may keep.
	ruleMemory = 8 << 20
	// SliceBudget is how long a script may compute between two waits. It has
	// no limit on how long it waits, nor on the whole.
	SliceBudget = 2 * time.Second
	// scriptMemory is what a script may keep.
	scriptMemory = 32 << 20
	// MaxAnswer is the longest answer of a call a script is handed, and the
	// longest thing it may leave.
	MaxAnswer = 256 << 10
	// maxLog is how much of what a script printed is kept: its end.
	maxLog = 4 << 10
	// maxCached is how many compiled rules and scripts are kept.
	maxCached = 256
)

// Failure says why a rule or a script did not hold up, in words for the
// user: bad code, something it threw, a budget it went over. It says
// nothing about Kong.
type Failure struct{ Why string }

func (f *Failure) Error() string { return f.Why }

func failf(format string, args ...any) *Failure { return &Failure{Why: fmt.Sprintf(format, args...)} }

// Options configures an Engine.
type Options struct {
	// Slice is what a script may compute between two waits; zero means
	// SliceBudget.
	Slice time.Duration
	// Rule is how long a rule may compute; zero means RuleBudget.
	Rule time.Duration
}

// Engine works out rules and runs scripts. One Engine serves every run.
type Engine struct {
	slice, rule time.Duration

	mu      sync.Mutex
	rules   map[string]*moejs.Script
	scripts map[string]compiled
}

// New returns an Engine.
func New(opts Options) *Engine {
	e := &Engine{slice: opts.Slice, rule: opts.Rule, rules: map[string]*moejs.Script{}, scripts: map[string]compiled{}}
	if e.slice <= 0 {
		e.slice = SliceBudget
	}
	if e.rule <= 0 {
		e.rule = RuleBudget
	}
	return e
}

// Rule gives what an expression comes to over what it is handed. The names
// of knows are the names the expression reads. The code is an expression,
// or statements that return.
func (e *Engine) Rule(ctx context.Context, code string, knows map[string]any) (any, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, failf("The rule is empty.")
	}
	names := make([]string, 0, len(knows))
	for name := range knows {
		names = append(names, name)
	}
	sort.Strings(names)
	fn, err := e.compileRule(code, names)
	if err != nil {
		return nil, err
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: ruleMemory, DisableDynamicCode: true, Clock: stillClock(time.Time{})})
	var out []byte
	async := false
	ctx, cancel := context.WithTimeout(ctx, e.rule)
	defer cancel()
	err = rt.RunContext(ctx, func(rt *moejs.Runtime) error {
		f, err := rt.RunScript(fn)
		if err != nil {
			return err
		}
		args := make([]moejs.Value, len(names))
		for i, name := range names {
			raw, err := json.Marshal(knows[name])
			if err != nil {
				return fmt.Errorf("what the rule reads as %q cannot be handed over: %w", name, err)
			}
			if args[i], err = rt.ParseJSON(raw); err != nil {
				return err
			}
		}
		v, err := rt.CallFunction(f, moejs.Undefined(), args...)
		if err != nil {
			return err
		}
		if _, _, async = moejs.PromiseResult(v); async {
			return nil
		}
		out, err = rt.AppendJSON(nil, v)
		return err
	})
	switch {
	case err != nil:
		return nil, ruleFailure(ctx, err, e.rule)
	case async:
		return nil, failf("A rule answers at once: it cannot wait for anything.")
	case len(out) > MaxAnswer:
		return nil, failf("What the rule gave is too long to keep.")
	case len(out) == 0:
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(out, &value); err != nil {
		return nil, failf("What the rule gave cannot be kept: %v", err)
	}
	return value, nil
}

// CheckRule reads the code of a rule that reads names and says what is
// wrong with it, without working it out.
func (e *Engine) CheckRule(code string, names []string) error {
	if code = strings.TrimSpace(code); code == "" {
		return failf("The rule is empty.")
	}
	names = append([]string(nil), names...)
	sort.Strings(names)
	_, err := e.compileRule(code, names)
	return err
}

// compileRule compiles a rule as a function of names, once for each code.
func (e *Engine) compileRule(code string, names []string) (*moejs.Script, error) {
	params := strings.Join(names, ", ")
	key := params + "\n" + code
	e.mu.Lock()
	fn, ok := e.rules[key]
	e.mu.Unlock()
	if ok {
		return fn, nil
	}
	// An expression first; code that is no expression is statements.
	fn, err := moejs.CompileFunction("rule", params, "\"use strict\";\nreturn (\n"+code+"\n);", moejs.FunctionOptions{})
	if err != nil {
		var second error
		if fn, second = moejs.CompileFunction("rule", params, "\"use strict\";\n"+code, moejs.FunctionOptions{}); second != nil {
			return nil, failf("The rule cannot be read: %s", syntaxText(err))
		}
	}
	e.mu.Lock()
	if len(e.rules) >= maxCached {
		clear(e.rules)
	}
	e.rules[key] = fn
	e.mu.Unlock()
	return fn, nil
}

func ruleFailure(ctx context.Context, err error, budget time.Duration) error {
	var interrupted *moejs.InterruptedError
	switch {
	case errors.Is(err, moejs.ErrMemoryLimit):
		return failf("The rule kept more than a rule may (%d MB).", ruleMemory>>20)
	case errors.As(err, &interrupted):
		if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
			return failf("The rule computed for more than %v.", budget)
		}
		return context.Cause(ctx)
	}
	return failf("The rule failed: %s", thrownText(err))
}

// thrownText is what code threw, in one line.
func thrownText(err error) string {
	var exc *moejs.Exception
	if errors.As(err, &exc) {
		name, msg := exc.Name(), exc.Message()
		switch {
		case name != "" && msg != "":
			return name + ": " + msg
		case msg != "":
			return msg
		}
		line, _, _ := strings.Cut(exc.Error(), "\n")
		return line
	}
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

func syntaxText(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

// stillClock is a clock that stands at t.
func stillClock(t time.Time) func() time.Time { return func() time.Time { return t } }

// compiled is a script ready to load, the export that runs it, and the text of
// the module it came to.
type compiled struct {
	mod  *moejs.Module
	hook string
	src  string
}

// compile reads the code of a script: a module that exports run (or a
// default function), or the bare body of such a function.
func (e *Engine) compile(code string) (compiled, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return compiled{}, failf("The script is empty.")
	}
	e.mu.Lock()
	c, ok := e.scripts[code]
	e.mu.Unlock()
	if ok {
		return c, nil
	}
	mod, err := moejs.CompileTS("script.ts", code)
	if err == nil {
		for _, name := range []string{"run", "default"} {
			if _, herr := mod.Hook(name); herr == nil {
				c = compiled{mod: mod, hook: name, src: code}
			}
			if c.mod != nil {
				break
			}
		}
	}
	if c.mod == nil {
		// The bare body of the function.
		body := "export async function run(flow) {\n" + code + "\n}"
		wrapped, werr := moejs.CompileTS("script.ts", body)
		switch {
		case werr == nil:
			c = compiled{mod: wrapped, hook: "run", src: body}
		case err != nil && exportsSomething(code):
			return compiled{}, failf("The script cannot be read: %s", syntaxText(err))
		default:
			return compiled{}, failf("The script cannot be read: %s", syntaxText(werr))
		}
	}
	if len(c.mod.Requests()) > 0 {
		return compiled{}, failf("A script cannot import: it has what Kong hands it and nothing else.")
	}
	e.mu.Lock()
	if len(e.scripts) >= maxCached {
		clear(e.scripts)
	}
	e.scripts[code] = c
	e.mu.Unlock()
	return c, nil
}

func exportsSomething(code string) bool {
	for line := range strings.SplitSeq(code, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "export ") {
			return true
		}
	}
	return false
}

// taskTimedOut reports whether err says a script computed past its slice.
func taskTimedOut(err error) bool {
	var interrupted *moejs.InterruptedError
	if errors.As(err, &interrupted) {
		if cause, ok := interrupted.Value.(error); ok && errors.Is(cause, eventloop.ErrTaskTimeout) {
			return true
		}
	}
	return errors.Is(err, eventloop.ErrTaskTimeout)
}
