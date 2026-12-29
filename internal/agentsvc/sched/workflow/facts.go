//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// maxFactOutput bounds what a record keeps of a command's output: its end,
// where a failure shows.
const maxFactOutput = 2000

// A command that must not be run twice without asking leaves word before it
// runs, so that a restart knows it was under way.
const (
	onceRunning = "running"
	onceCut     = "cut"
)

// job is a command that runs for a visit.
type job struct{ cancel context.CancelFunc }

func jobKey(visit string, cond int) string { return visit + "/" + strconv.Itoa(cond) }

func jobVisit(key string) string {
	visit, _, _ := strings.Cut(key, "/")
	return visit
}

// outcome is what looking at a condition came to.
type outcome struct {
	ok, pending bool
	// text says why, for the user and for the node that is sent back.
	text string
	// value is what a rule gave when it is more than yes or no, and what
	// something that happened brought.
	value any
	// call is the call from outside that was taken.
	call    string
	untilMs int64
	// input is what a rule was handed, as JSON, when it is small enough to
	// be kept.
	input string
}

// maxRuleInput bounds what a record keeps of what a rule was handed. A rule
// that was handed more is decided as any other, and cannot be tried on later.
const maxRuleInput = 64 << 10

func factOf(v agentproto.FlowVisit, cond int) (agentproto.FlowFact, bool) {
	for _, f := range v.Facts {
		if f.Cond == cond {
			return f, true
		}
	}
	return agentproto.FlowFact{}, false
}

// judge looks at one condition of a visit and records what it came to. A
// command runs beside the engine and reports when it ends; everything else
// is looked at on the spot. It reports whether the run changed.
func (m *Module) judge(ctx context.Context, st *flow.State, r *run, t flow.Todo) bool {
	v, ok := st.Visit(t.Visit)
	if !ok {
		return false
	}
	stored, known := factOf(v, t.Cond)
	if t.Condition.Kind == agentproto.FlowFactCommand {
		return m.command(ctx, st, r, t, v, stored, known)
	}
	out := m.look(ctx, st, v, t.Cond, t.Condition)
	f, problem := settle(t, out)
	if problem != "" {
		if v.Wait != nil {
			return false
		}
		return m.step(ctx, st, waitRec(v.ID, agentproto.FlowWaitStuck, problem, 0))
	}
	if !f.Pending {
		return m.step(ctx, st, factRec(f))
	}
	if known && stored.Pending && stored.Output == f.Output && v.Wait != nil && v.Wait.UntilMs == out.untilMs {
		return false // as it stood: it is looked at again later
	}
	return m.step(ctx, st, factRec(f), waitRec(v.ID, agentproto.FlowWaitFact, orText(out.text, t.Condition.Words), out.untilMs))
}

// settle makes the fact of a todo from what looking at its condition came
// to. A Branch gets the way it takes, an Each its list. problem says that a
// rule gave something its node cannot use.
func settle(t flow.Todo, out outcome) (f agentproto.FlowFact, problem string) {
	f = agentproto.FlowFact{Visit: t.Visit, Cond: t.Cond, OK: out.ok, Pending: out.pending, Output: cutTail(out.text, maxFactOutput), Input: out.input, Call: out.call}
	if heard, ok := out.value.(string); ok && t.Condition.Kind == agentproto.FlowFactEvent {
		f.Value = heard
	}
	if t.Kind != flow.TodoRule || out.pending {
		return f, ""
	}
	name := orText(t.Node.Name, "the node")
	switch t.Node.Kind {
	case agentproto.FlowNodeBranch:
		exits := t.Node.Exits
		if len(exits) == 0 {
			return f, agentproto.FlowWhyNoWays.Text(name)
		}
		if t.Condition.Kind != agentproto.FlowFactRule {
			// A fact picks between the first way and the last.
			f.Value, f.OK = exits[len(exits)-1].ID, true
			if out.ok {
				f.Value = exits[0].ID
			}
			return f, ""
		}
		if !out.ok && out.value == nil {
			return f, agentproto.FlowWhyRuleErr.Text(name, out.text)
		}
		want := strings.TrimSpace(fmt.Sprint(out.value))
		if b, isBool := out.value.(bool); isBool {
			want = exits[len(exits)-1].ID
			if b {
				want = exits[0].ID
			}
		}
		for _, e := range exits {
			if strings.EqualFold(e.ID, want) || strings.EqualFold(e.Name, want) {
				f.Value, f.OK = e.ID, true
				return f, ""
			}
		}
		return f, agentproto.FlowWhyRuleWay.Text(name, strconv.Quote(cut(want, 80)))
	case agentproto.FlowNodeEach:
		list, ok := out.value.([]any)
		if !ok {
			if out.value == nil && !out.ok {
				return f, agentproto.FlowWhyRuleErr.Text(name, out.text)
			}
			return f, agentproto.FlowWhyRuleList.Text(name)
		}
		items := make([]string, 0, len(list))
		for _, it := range list {
			items = append(items, strings.TrimSpace(fmt.Sprint(it)))
		}
		raw, _ := json.Marshal(items)
		f.Value, f.OK = string(raw), true
	}
	return f, ""
}

// look judges a condition that needs no command.
func (m *Module) look(ctx context.Context, st *flow.State, v agentproto.FlowVisit, cond int, c agentproto.FlowCondition) outcome {
	switch c.Kind {
	case agentproto.FlowFactItems:
		if m.world == nil {
			return outcome{ok: true, text: agentproto.FlowWhyNoItems.Text()}
		}
		owner := m.ownerOf(st.Start().Owner)
		open, total, err := m.world.Items(ctx, st.View())
		switch {
		case err != nil:
			return m.unread(err, owner.Device, orText(owner.Title, owner.ID))
		}
		if total == 0 {
			// No task has boxes for it: the plan of the run lists them.
			open, total = st.ItemsLeft(nil)
		}
		switch {
		case total == 0:
			return outcome{ok: true, text: agentproto.FlowWhyNoItems.Text()}
		case len(open) == 0:
			return outcome{ok: true, text: agentproto.FlowWhyItemsDone.Text(strconv.Itoa(total))}
		}
		return outcome{text: agentproto.FlowWhyItemsOpen.Text(strconv.Itoa(len(open)), strconv.Itoa(total), "- "+strings.Join(open, "\n- "))}
	case agentproto.FlowFactRequest:
		if m.world == nil {
			return outcome{text: "This Kong cannot look at pull or merge requests."}
		}
		ok, pending, text, err := m.world.Request(ctx, st.View(), c.Request)
		if err != nil {
			return m.unread(err, "", orText(st.Start().Branch, st.Start().Name))
		}
		return outcome{ok: ok, pending: !ok && pending, text: text}
	case agentproto.FlowFactFiles:
		return m.files(ctx, st, c)
	case agentproto.FlowFactTime:
		due := dueAt(c, v)
		if !m.now().Before(due) {
			return outcome{ok: true}
		}
		return outcome{pending: true, untilMs: due.UnixMilli(), text: "Until " + due.Format(time.RFC3339)}
	case agentproto.FlowFactEvent:
		return m.listen(ctx, st, v, cond, c)
	case agentproto.FlowFactRule:
		m.mu.Lock()
		rules := m.rules
		m.mu.Unlock()
		if rules == nil {
			return outcome{text: "This Kong works out no rules."}
		}
		knows := m.knows(ctx, st, v)
		input := ""
		if raw, err := json.Marshal(knows); err == nil && len(raw) <= maxRuleInput {
			input = string(raw)
		}
		value, err := rules.Rule(ctx, c.Rule, knows)
		if err != nil {
			return outcome{text: err.Error(), input: input}
		}
		return outcome{ok: truthy(value), value: value, input: input}
	}
	return outcome{text: fmt.Sprintf("Kong does not know a condition of the kind %q.", c.Kind)}
}

// unread is a fact that cannot be looked at now. That says nothing against the
// work: the node waits, and Kong looks again.
func (m *Module) unread(err error, device, what string) outcome {
	if errors.Is(err, agentsvc.ErrPeerOffline) && device != "" && m.link != nil {
		return outcome{pending: true, text: agentproto.FlowWhyComputer.Text(m.link.Name(device))}
	}
	return outcome{pending: true, text: agentproto.FlowWhyUnread.Text(what, err.Error())}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case []any:
		return len(x) > 0
	}
	return true
}

// knows is what a rule can read: what earlier nodes left and what the run
// knows (docs/specs/workflows.md 3.4).
func (m *Module) knows(ctx context.Context, st *flow.State, v agentproto.FlowVisit) map[string]any {
	start := st.Start()
	results := map[string]any{}
	for _, n := range st.Drawing().Nodes {
		text, _ := st.Result(n.ID, "")
		entry := map[string]any{"text": text}
		if last, ok := st.Visit(st.NodeState(n.ID).Visit); ok {
			for name, value := range last.Results {
				entry[name] = value
			}
			entry["exit"] = last.Exit
		}
		results[n.ID] = entry
	}
	findings := make([]any, 0, len(v.Given))
	for _, f := range v.Given {
		findings = append(findings, map[string]any{"text": f.Text, "where": f.Where, "node": f.Node, "by_user": f.ByUser})
	}
	files, changes := []any{}, []any{}
	if changed, err := m.changed(ctx, st); err == nil {
		for _, c := range changed {
			files = append(files, c.Path)
			changes = append(changes, map[string]any{"path": c.Path, "added": c.Added, "removed": c.Removed, "new": c.New})
		}
	}
	return map[string]any{
		"round": v.Round, "wanted": start.Wanted, "item": start.Owner.Item, "files": files, "changes": changes, "findings": findings, "nodes": results,
	}
}

// changed lists the files the run changed since it began.
func (m *Module) changed(ctx context.Context, st *flow.State) ([]Change, error) {
	start := st.Start()
	if m.folders == nil || start.Folder == "" {
		return nil, fmt.Errorf("the run has no folder Kong can look into")
	}
	return m.folders.Changed(ctx, start.Folder, start.Since)
}

// files judges a condition on files of the run's folder: one exists, one
// was changed, or none was touched.
func (m *Module) files(ctx context.Context, st *flow.State, c agentproto.FlowCondition) outcome {
	folder := st.Start().Folder
	if folder == "" {
		return outcome{text: "The run has no folder."}
	}
	if len(c.Files) == 0 {
		return outcome{text: "The condition names no files."}
	}
	if c.How == agentproto.FlowFilesExist {
		var missing []string
		for _, pattern := range c.Files {
			if !exists(folder, pattern) {
				missing = append(missing, pattern)
			}
		}
		if len(missing) > 0 {
			return outcome{text: agentproto.FlowWhyMissing.Text(strings.Join(missing, ", "))}
		}
		return outcome{ok: true}
	}
	changed, err := m.changed(ctx, st)
	if err != nil {
		return outcome{text: "What changed could not be told: " + err.Error()}
	}
	var hit []string
	for _, file := range changed {
		for _, pattern := range c.Files {
			if matchPath(pattern, file.Path) {
				hit = append(hit, file.Path)
				break
			}
		}
	}
	if c.How == agentproto.FlowFilesUntouched {
		if len(hit) > 0 {
			return outcome{text: agentproto.FlowWhyTouched.Text(strings.Join(first(hit, 20), ", "))}
		}
		return outcome{ok: true}
	}
	if len(hit) == 0 {
		return outcome{text: agentproto.FlowWhyNoneChanged.Text(strings.Join(c.Files, ", "))}
	}
	return outcome{ok: true, text: "Changed: " + strings.Join(first(hit, 20), ", ")}
}

func first(list []string, n int) []string {
	if len(list) > n {
		return list[:n]
	}
	return list
}

// exists reports whether a pattern names a file of a folder.
func exists(folder, pattern string) bool {
	if !strings.ContainsAny(pattern, "*?[") {
		_, err := os.Stat(filepath.Join(folder, filepath.FromSlash(pattern)))
		return err == nil
	}
	found := false
	_ = filepath.WalkDir(folder, func(p string, d os.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, relErr := filepath.Rel(folder, p)
		if relErr == nil && rel != "." && matchPath(pattern, filepath.ToSlash(rel)) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// matchPath matches a slash path against a pattern whose parts are matched
// as path.Match does, where ** stands for any number of folders. A pattern
// without a slash matches the file's name in any folder.
func matchPath(pattern, p string) bool {
	pattern = strings.Trim(pattern, "/")
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(p))
		return ok
	}
	return matchParts(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchParts(pattern, parts []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			if len(pattern) == 1 {
				return true
			}
			for i := 0; i <= len(parts); i++ {
				if matchParts(pattern[1:], parts[i:]) {
					return true
				}
			}
			return false
		}
		if len(parts) == 0 {
			return false
		}
		if ok, _ := path.Match(pattern[0], parts[0]); !ok {
			return false
		}
		pattern, parts = pattern[1:], parts[1:]
	}
	return len(parts) == 0
}

// command runs the command of a condition beside the engine. One that must
// not run twice without asking leaves word first; found after a restart,
// that word has Kong ask the user (docs/specs/workflows.md 8.3).
func (m *Module) command(ctx context.Context, st *flow.State, r *run, t flow.Todo, v agentproto.FlowVisit, stored agentproto.FlowFact, known bool) bool {
	key := jobKey(t.Visit, t.Cond)
	m.mu.Lock()
	_, running := r.jobs[key]
	m.mu.Unlock()
	if running {
		return false
	}
	c := t.Condition
	folder := st.Start().Folder
	switch {
	case m.shell == nil:
		return m.finish(ctx, st, t, outcome{text: "This Kong runs no commands."})
	case folder == "":
		return m.finish(ctx, st, t, outcome{text: "The run has no folder to run the command in."})
	}
	if err := m.there(ctx, st); err != nil {
		return m.folderGone(ctx, st, err)
	}
	wrote := false
	if c.Once {
		switch {
		case known && stored.Pending && stored.Value == onceRunning:
			return m.step(ctx, st,
				factRec(agentproto.FlowFact{Visit: t.Visit, Cond: t.Cond, Pending: true, Value: onceCut}),
				waitRec(t.Visit, agentproto.FlowWaitFirst, agentproto.FlowWhyRunAgain.Text(c.Command), 0))
		case known && stored.Pending && stored.Value == onceCut && v.Wait != nil:
			return false // the user is asked
		}
		if !m.step(ctx, st, factRec(agentproto.FlowFact{Visit: t.Visit, Cond: t.Cond, Pending: true, Value: onceRunning})) {
			return false
		}
		wrote = true
		if cur, err := m.flows.State(st.ID()); err != nil || cur.LastSeq() != st.LastSeq()+1 {
			return true // the run changed meanwhile: it is asked again
		}
	}
	m.mu.Lock()
	base := m.ctx
	jobCtx, cancel := context.WithCancel(base)
	j := &job{cancel: cancel}
	r.jobs[key] = j
	m.mu.Unlock()
	id := st.ID()
	go func() {
		res := m.runIn(jobCtx, folder, c.Command)
		stopped := jobCtx.Err() != nil || res.Stopped
		cancel()
		// The command counts as running until what it came to is recorded:
		// in between, the run would ask for it again.
		release := func() {
			m.mu.Lock()
			if r.jobs[key] == j {
				delete(r.jobs, key)
			}
			m.mu.Unlock()
		}
		if stopped {
			release()
			return // Kong stopped it: that says nothing about the work
		}
		text := res.Output
		if res.Err != "" {
			text = strings.TrimSpace(text + "\n" + res.Err)
		}
		f, _ := settle(t, outcome{ok: res.OK, text: text})
		f.DurationMs = res.DurationMs
		_, _, _ = m.write(base, id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
			if cv, ok := cur.Visit(t.Visit); !ok || cv.LeftMs != 0 || cur.Phase() != agentproto.FlowRunning {
				return nil, nil
			}
			return []agentproto.FlowRecord{factRec(f)}, nil
		})
		release()
		m.Look(base, id)
	}()
	return wrote
}

// finish records what a condition came to without running anything.
func (m *Module) finish(ctx context.Context, st *flow.State, t flow.Todo, out outcome) bool {
	f, _ := settle(t, out)
	return m.step(ctx, st, factRec(f))
}

// cutTail keeps the end of a text, at most n bytes, from a line's start
// where there is one.
func cutTail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && s[0]&0xC0 == 0x80 {
		s = s[1:]
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)/4 {
		s = s[i+1:]
	}
	return "…" + s
}
