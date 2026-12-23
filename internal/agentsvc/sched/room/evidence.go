//go:build !ios && !android

package room

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

// Evidence over word (docs/specs/hive.md 4.6, 12): which checks passed, what
// a task changed, and its steps come from what Kong observes in member turns,
// not from what the member says.

// maxCheckOutput is how much of a failing check's output Kong keeps.
const maxCheckOutput = 1500

// checkPatterns are the commands that count as checks: tests, builds,
// linters, and the project's scripts.
var checkPatterns = regexp.MustCompile(`^(?:` + strings.Join([]string{
	`go\s+(?:test|vet|build)\b`,
	`go\s+tool\s+\S+\s+(?:test|vet|build|lint)\b`,
	`(?:gotestsum|golangci-lint|staticcheck)\b`,
	`(?:npm|pnpm|yarn|bun)\s+(?:run\s+)?(?:test|lint|build|check|typecheck|tsc)[\w:-]*`,
	`(?:npx|bunx|pnpm\s+exec|yarn\s+exec)\s+(?:jest|vitest|eslint|tsc|playwright|mocha|biome|prettier\s+--check)\b`,
	`(?:jest|vitest|eslint|tsc|mocha|playwright|biome)\b`,
	`(?:python3?\s+-m\s+)?(?:pytest|unittest|mypy|ruff|flake8|pylint|tox|nox|black\s+--check)\b`,
	`(?:uv|poetry)\s+run\s+(?:pytest|mypy|ruff)\b`,
	`cargo\s+(?:test|build|check|clippy|nextest|fmt\s+--check)\b`,
	`swift\s+(?:test|build)\b`,
	`xcodebuild\b`,
	`(?:make|gmake|just|ninja)\b`,
	`(?:\./)?(?:script|scripts|bin|tools)/\S+`,
	`(?:gradle|\./gradlew|mvn|\./mvnw)\b`,
	`dotnet\s+(?:test|build)\b`,
	`(?:ctest|cmake\s+--build)\b`,
	`deno\s+(?:test|lint|check)\b`,
	`(?:bundle\s+exec\s+)?(?:rspec|rake|rubocop)\b`,
	`(?:vendor/bin/)?phpunit\b`,
	`(?:shellcheck|hadolint)\b`,
}, "|") + `)`)

var (
	shellWrapRE = regexp.MustCompile(`^(?:\S*/)?(?:ba|z|da|fi|k)?sh\s+(?:-[a-zA-Z]+\s+)*-[a-zA-Z]*c\s+(.+)$`)
	envPrefixRE = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)+`)
	// wrapperRE is a command that runs the rest of the line: an output
	// filter such as rtk, or env, time, nice, and timeout.
	wrapperRE = regexp.MustCompile(`^(?:(?:rtk|time|nice|command|exec|noglob)\s+|g?timeout\s+(?:-\S+\s+)*\S+\s+|env\s+(?:-\S+\s+)*)`)
)

// checkCommand returns the check in a command a member ran, empty when it
// ran none, as checks are compared and shown: its check commands, after the
// folder it changed into, without the shell, settings, wrappers, and other
// commands around them, so "gofmt -w . && rtk go test ./..." and
// "go test ./..." are the same check. clear is false when the command's exit
// code may hide a failing check: a check piped into another command without
// pipefail, or followed by ; or || and more commands.
func checkCommand(raw string) (check string, clear bool) {
	cmd := strings.TrimSpace(raw)
	if m := shellWrapRE.FindStringSubmatch(cmd); m != nil {
		cmd = strings.TrimSpace(m[1])
		if len(cmd) >= 2 && (cmd[0] == '\'' || cmd[0] == '"') && cmd[len(cmd)-1] == cmd[0] {
			cmd = cmd[1 : len(cmd)-1]
		}
	}
	pipefail := strings.Contains(cmd, "pipefail")
	segs := splitChain(cmd)
	var checks []string
	dir := ""
	clear = true
	for i, seg := range segs {
		part := seg.text
		for {
			next := strings.TrimSpace(wrapperRE.ReplaceAllString(envPrefixRE.ReplaceAllString(part, ""), ""))
			if next == part {
				break
			}
			part = next
		}
		if strings.HasPrefix(part, "cd ") {
			dir = part
			continue
		}
		if !checkPatterns.MatchString(part) {
			continue
		}
		last := i == len(segs)-1
		if !last && (seg.op == ";" || seg.op == "||" || seg.op == "|" && !pipefail) {
			clear = false
		}
		if dir != "" {
			part = dir + " && " + part
			dir = ""
		}
		checks = append(checks, part)
	}
	return agentproto.TruncateRunes(strings.Join(checks, " && "), 300), clear
}

// chainSegment is one command of a command line and the operator after it.
type chainSegment struct {
	text string
	op   string
}

// splitChain splits a command line at &&, ||, ;, |, and new lines outside
// quotes, leaving out empty commands.
func splitChain(cmd string) []chainSegment {
	var out []chainSegment
	var quote rune
	start := 0
	rs := []rune(cmd)
	cut := func(end, next int, op string) {
		if text := strings.TrimSpace(string(rs[start:end])); text != "" {
			out = append(out, chainSegment{text: text, op: op})
		} else if len(out) > 0 && op != "" {
			out[len(out)-1].op = op
		}
		start = next
	}
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ';' || r == '\n':
			cut(i, i+1, ";")
		case (r == '&' || r == '|') && i+1 < len(rs) && rs[i+1] == r:
			cut(i, i+2, string([]rune{r, r}))
			i++
		case r == '|' && (i == 0 || rs[i-1] != '>'):
			cut(i, i+1, "|")
		}
	}
	cut(len(rs), len(rs), "")
	return out
}

// holdLocked notes that member holds task from now on (empty: none).
func (m *Module) holdLocked(lr *liveRoom, member, task string) {
	lr.held[member] = append(lr.held[member], heldFrom{atMs: m.now().UnixMilli(), task: task})
}

// holdNextLocked has member hold, once a task left it, the task it still
// holds that it held last, or none.
func (m *Module) holdNextLocked(lr *liveRoom, member string) {
	holds := func(id string) bool {
		t, ok := lr.state.task(id)
		return ok && t.Holder == member && t.State != agentproto.RoomTaskOpen && t.State != agentproto.RoomTaskDone
	}
	h := lr.held[member]
	for i := len(h) - 1; i >= 0; i-- {
		if holds(h[i].task) {
			m.holdLocked(lr, member, h[i].task)
			return
		}
	}
	for _, t := range lr.state.tasks {
		if holds(t.ID) {
			m.holdLocked(lr, member, t.ID)
			return
		}
	}
	m.holdLocked(lr, member, "")
}

// holdReview is what the reviewer holds during the final review: the whole.
const holdReview = "(review)"

// taskAt is the task member held at atMs, or the one it holds now when the
// time is unknown. Only a task it still holds or finished counts, and the
// review while the member is still the reviewer.
func taskAt(lr *liveRoom, member string, atMs int64) string {
	id := ""
	for _, h := range lr.held[member] {
		if atMs == 0 || h.atMs <= atMs {
			id = h.task
		}
	}
	switch {
	case id == "":
		return ""
	case id == holdReview:
		if lr.state.reviewer == member {
			return id
		}
		return ""
	}
	if t, ok := lr.state.task(id); ok && t.Holder == member && t.State != agentproto.RoomTaskOpen {
		return id
	}
	return ""
}

// heldNow is what a room loaded from its records has each member hold, from
// the start: the reviewer the review, everybody else a task under way.
func heldNow(s *State) map[string][]heldFrom {
	held := map[string][]heldFrom{}
	for _, t := range s.tasks {
		if t.Holder != "" && t.State != agentproto.RoomTaskOpen && t.State != agentproto.RoomTaskDone {
			held[t.Holder] = []heldFrom{{task: t.ID}}
		}
	}
	if s.reviewer != "" {
		held[s.reviewer] = []heldFrom{{task: holdReview}}
	}
	return held
}

// startTurnLocked forgets which tasks a member held before the turn
// starting now, except the last one.
func startTurnLocked(lr *liveRoom, member string) {
	if h := lr.held[member]; len(h) > 1 {
		lr.held[member] = []heldFrom{h[len(h)-1]}
	}
}

// commandRun is a command a turn ran, with how it ended.
type commandRun struct {
	command, output string
	exit            int
}

// exitCodeRE finds the exit code at the head of a workspace_exec result, which
// stays when the item's text was cut in the middle.
var exitCodeRE = regexp.MustCompile(`^\s*\{\s*"exit_code"\s*:\s*(-?\d+)`)

// ranCommand reads a command and its exit code from a turn item: a shell
// command, or a workspace_exec call, with which a member on another computer
// runs commands on the project's computer (docs/specs/hive.md 4.9).
func ranCommand(it agentproto.TurnItem) (commandRun, bool) {
	switch {
	case it.Kind == "command" && it.ExitCode != nil:
		return commandRun{command: it.Command, output: it.Output, exit: int(*it.ExitCode)}, true
	case it.Kind != "mcp_tool" || it.Status != "completed":
		return commandRun{}, false
	case it.ToolName != agentproto.CtrlMCPToolWorkspaceExec && !strings.HasSuffix(it.ToolName, "__"+agentproto.CtrlMCPToolWorkspaceExec):
		return commandRun{}, false
	}
	var in struct {
		Command string   `json:"command"`
		Argv    []string `json:"argv"`
	}
	if json.Unmarshal([]byte(it.Query), &in) != nil {
		return commandRun{}, false
	}
	run := commandRun{command: strings.TrimSpace(in.Command)}
	if run.command == "" {
		run.command = strings.Join(in.Argv, " ")
	}
	var out kongproto.WorkspaceExecOutput
	if err := json.Unmarshal([]byte(it.Text), &out); err == nil {
		run.exit = out.ExitCode
		run.output = strings.TrimSpace(strings.Join([]string{out.Output, out.Stdout, out.Stderr}, "\n"))
	} else if m := exitCodeRE.FindStringSubmatch(it.Text); m != nil {
		run.exit, _ = strconv.Atoi(m[1])
		run.output = it.Text
	} else {
		return commandRun{}, false
	}
	return run, run.command != ""
}

// turnEnd is what a room goes by of a settled turn. root is the folder the
// member worked in, on the computer of the project.
func turnEnd(root string, outcome agentsvc.TurnOutcome) agentproto.RoomTurnEnd {
	end := agentproto.RoomTurnEnd{
		Status: outcome.Status,
		Reply:  strings.TrimSpace(firstNonEmpty(outcome.AssistantItemText, outcome.AssistantText)),
		Error:  strings.TrimSpace(outcome.ErrorText),
	}
	if outcome.IsRateLimited {
		end.Error = agentproto.RoomWhyNoQuota.Text(firstNonEmpty(end.Error, "its usage limit is reached"))
	}
	for _, it := range outcome.TurnItems {
		at := it.CompletedAtMs
		if at == 0 {
			at = it.StartedAtMs
		}
		if it.Kind == "file_change" {
			var paths []string
			for _, ch := range it.Changes {
				paths = append(paths, ch.Path, ch.MovePath)
			}
			if files := relativeFiles(root, paths); len(files) > 0 {
				end.Changes = append(end.Changes, agentproto.RoomChanges{Files: files, AtMs: at})
			}
			continue
		}
		run, ok := ranCommand(it)
		if !ok {
			continue
		}
		cmd, clear := checkCommand(run.command)
		if cmd == "" {
			continue
		}
		check := agentproto.RoomRun{Command: cmd, Passed: clear && run.exit == 0, Unclear: !clear, AtMs: at}
		if clear && !check.Passed {
			check.Output = tailRunes(strings.TrimSpace(run.output), maxCheckOutput)
		}
		end.Checks = append(end.Checks, check)
	}
	return end
}

// evidenceLocked records what a member's settled turn did on its tasks: the
// checks it ran, and in a shared folder the files it changed. Two failures
// in a row of the same check bring in another member, once per task.
func (m *Module) evidenceLocked(lr *liveRoom, member string, end agentproto.RoomTurnEnd) effects {
	var recs []agentproto.RoomRecord
	touched := map[string]bool{}
	for _, run := range end.Checks {
		task := taskAt(lr, member, run.AtMs)
		if task == "" {
			continue
		}
		c := agentproto.RoomCheck{Task: task, Member: member, Command: run.Command, Passed: run.Passed, Output: run.Output, AtMs: run.AtMs}
		if task == holdReview {
			c.Task = ""
		} else {
			touched[task] = true
		}
		runs := outdatedChecks(append(lr.state.checksOn(c.Task), checksIn(recs, c.Task)...), c, run.Unclear)
		if !run.Unclear {
			runs = append(runs, c)
		}
		for _, r := range runs {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordCheck, Check: &r})
		}
	}
	if lr.state.open.Files == agentproto.RoomFilesShared {
		tasks, files := changedFiles(lr, member, end.Changes)
		for _, task := range tasks {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: task, Action: agentproto.RoomTaskChanged, Files: files[task]}})
		}
	}
	if len(recs) == 0 || m.commitLocked(lr, recs...) != nil {
		return effects{}
	}
	var fx effects
	var tasks []string
	for id := range touched {
		tasks = append(tasks, id)
	}
	slices.Sort(tasks)
	for _, id := range tasks {
		fx.add(m.secondLookLocked(lr, id))
	}
	return fx
}

// changedFiles are the files a turn's own edits changed, per task the member
// held when it made each edit, in the order the tasks first come up. The
// outcome's TouchedFiles cover the whole session, so an earlier task's files
// would come along.
func changedFiles(lr *liveRoom, member string, changes []agentproto.RoomChanges) ([]string, map[string][]string) {
	var order []string
	byTask := map[string][]string{}
	for _, ch := range changes {
		task := taskAt(lr, member, ch.AtMs)
		if task == "" || task == holdReview {
			continue
		}
		if _, seen := byTask[task]; !seen {
			order = append(order, task)
		}
		byTask[task] = mergePaths(byTask[task], ch.Files)
	}
	return order, byTask
}

// driveRE is the start of a full path on Windows, where case does not count.
var driveRE = regexp.MustCompile(`^(?:[A-Za-z]:|//)`)

// relativeFiles are paths relative to the project folder; paths outside it
// are left out. The project can be on a computer with another system.
func relativeFiles(root string, paths []string) []string {
	root = strings.TrimSuffix(slashed(root), "/")
	var out []string
	for _, p := range paths {
		if p = slashed(p); p == "" {
			continue
		}
		if drive := driveRE.MatchString(p); drive || path.IsAbs(p) {
			if root == "" || len(p) <= len(root) || p[len(root)] != '/' {
				continue
			}
			if at := p[:len(root)]; at != root && !(drive && strings.EqualFold(at, root)) {
				continue
			}
			p = p[len(root)+1:]
		}
		if clean, err := cleanPaths([]string{p}); err == nil {
			out = append(out, clean...)
		}
	}
	return mergePaths(nil, out)
}

func slashed(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if p == "" || strings.HasPrefix(p, "//") {
		return p
	}
	return path.Clean(p)
}

// secondLookLocked asks another member, on another engine where there is
// one, to look at a task with fresh eyes once the same check has failed on
// it twice in a row (docs/specs/hive.md 4.6).
func (m *Module) secondLookLocked(lr *liveRoom, taskID string) effects {
	t, ok := lr.state.task(taskID)
	if !ok || lr.helped[taskID] {
		return effects{}
	}
	cmd, output := failedTwice(t.Checks)
	if cmd == "" {
		return effects{}
	}
	holder, ok := lr.state.member(t.Holder)
	if !ok {
		return effects{}
	}
	helper := ""
	for _, pass := range []int{0, 1, 2, 3} {
		for _, mem := range lr.state.members {
			if mem.ID == holder.ID || !lr.state.canWork(mem.ID) || m.awayLocked(mem) {
				continue
			}
			otherEngine := mem.Agent != holder.Agent
			free := !lr.queued[mem.ID] && len(lr.state.holds(mem.ID)) == 0
			// Another engine and free first; then another engine; then free; then anybody.
			if (pass == 0 && otherEngine && free) || (pass == 1 && otherEngine) || (pass == 2 && free) || pass == 3 {
				helper = mem.ID
				break
			}
		}
		if helper != "" {
			break
		}
	}
	if helper == "" {
		return effects{}
	}
	lr.helped[taskID] = true
	h, _ := lr.state.member(helper)
	_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{
		Task: taskID, Action: agentproto.RoomTaskNote, Note: fmt.Sprintf("%s failed twice in a row; Kong asked %s to take a fresh look", cmd, h.Name),
	}})
	why := fmt.Sprintf("%s has failed `%s` twice in a row on task %s %q. Look at the approach with fresh eyes, and tell %s what you see with room_say to %s; do not take the task over. The last failing output:\n%s",
		holder.Name, cmd, t.ID, t.Title, holder.Name, holder.Name, output)
	w, _ := m.wakeLocked(lr, helper, why, agentproto.KongWake(agentproto.RoomWakeFreshLook, holder.Name))
	return w
}

// failedTwice returns a check whose last two runs on a task both failed,
// and its last output.
func failedTwice(checks []agentproto.RoomCheck) (string, string) {
	runs := map[string][]agentproto.RoomCheck{}
	var order []string
	for _, c := range checks {
		if _, seen := runs[c.Command]; !seen {
			order = append(order, c.Command)
		}
		runs[c.Command] = append(runs[c.Command], c)
	}
	for _, cmd := range order {
		r := runs[cmd]
		if n := len(r); n >= 2 && failed(r[n-1]) && failed(r[n-2]) {
			return cmd, r[n-1].Output
		}
	}
	return "", ""
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}

var checklistRE = regexp.MustCompile(`^\s*[-*]\s*\[([ xX~>-])\]\s*(.+?)\s*$`)

// parseChecklist turns a member's own plan or to-do list into steps.
func parseChecklist(text string) []agentproto.RoomStep {
	var steps []agentproto.RoomStep
	for _, line := range strings.Split(text, "\n") {
		m := checklistRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		state := agentproto.RoomStepPending
		switch m[1] {
		case "x", "X":
			state = agentproto.RoomStepDone
		case "-", "~", ">":
			state = agentproto.RoomStepDoing
		}
		steps = append(steps, agentproto.RoomStep{Text: agentproto.TruncateRunes(m[2], 200), State: state})
	}
	return steps
}

// OnStepObserved makes a member's own plan or to-do list, while it holds a
// task, that task's steps (docs/specs/hive.md 4.2). Nothing else a step
// shows changes the room; checks are read when the turn settles.
func (m *Module) OnStepObserved(_ context.Context, s *agentproto.Session, step agentsvc.StepEvent) error {
	if s == nil || step.Kind != agentsvc.StepKindPlan {
		return nil
	}
	steps := parseChecklist(step.Output)
	if len(steps) == 0 {
		return nil
	}
	if hive := roomElsewhere(s); hive != "" {
		m.reportSteps(hive, s, steps)
		return nil
	}
	m.noteSteps(s.ID, "", steps)
	return nil
}

// noteSteps has the task a member holds go by the member's own plan. from is
// the computer the member's chat is on, "" for this one.
func (m *Module) noteSteps(sessionID, from string, steps []agentproto.RoomStep) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		return
	}
	task := taskAt(lr, member, 0)
	t, ok := lr.state.task(task)
	if !ok || t.State != agentproto.RoomTaskDoing || slices.Equal(t.Steps, steps) {
		return
	}
	now := ""
	for _, st := range steps {
		if st.State == agentproto.RoomStepDoing {
			now = st.Text
			break
		}
	}
	_ = m.commitLocked(lr, agentproto.RoomRecord{Author: member, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{
		Task: task, Action: agentproto.RoomTaskStep, Steps: steps, Step: now,
	}})
}
