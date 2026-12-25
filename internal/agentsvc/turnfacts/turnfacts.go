//go:build !ios && !android

// Package turnfacts reads from the steps of a turn what it did: the checks it
// ran and the files it edited. Hives and tasks go by it, and not by what an
// agent says (docs/specs/hive.md 4.6, docs/specs/tasks.md 4.2).
package turnfacts

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// Checks are the checks a turn ran, in order.
func Checks(items []agentproto.TurnItem) []agentproto.CheckRun {
	var out []agentproto.CheckRun
	for _, it := range items {
		run, ok := Ran(it)
		if !ok {
			continue
		}
		cmd, clear := CheckCommand(run.Line)
		if cmd == "" {
			continue
		}
		check := agentproto.CheckRun{Command: cmd, Passed: clear && run.Exit == 0, Unclear: !clear, AtMs: at(it)}
		if clear && !check.Passed {
			check.Output = tailRunes(strings.TrimSpace(run.Output), maxCheckOutput)
		}
		out = append(out, check)
	}
	return out
}

// Changes are the edits a turn made with its own tools, in order, as paths in
// the folder root.
func Changes(root string, items []agentproto.TurnItem) []agentproto.FileChanges {
	var out []agentproto.FileChanges
	for _, it := range items {
		if it.Kind != "file_change" {
			continue
		}
		var paths []string
		for _, ch := range it.Changes {
			paths = append(paths, ch.Path, ch.MovePath)
		}
		if files := RelativeFiles(root, paths); len(files) > 0 {
			out = append(out, agentproto.FileChanges{Files: files, AtMs: at(it)})
		}
	}
	return out
}

// Edits are the changes a turn made with its own tools, each with its time.
// Paths are as the agent wrote them.
func Edits(items []agentproto.TurnItem) []agentproto.FileEdit {
	var out []agentproto.FileEdit
	for _, it := range items {
		if it.Kind != "file_change" || it.Status == "failed" || it.Status == "declined" {
			continue
		}
		for _, ch := range it.Changes {
			for _, p := range []string{ch.Path, ch.MovePath} {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, agentproto.FileEdit{Path: p, AtMs: at(it)})
				}
			}
		}
	}
	return out
}

// LastEdit is when a turn last edited a file, or 0.
func LastEdit(items []agentproto.TurnItem) int64 {
	var last int64
	for _, it := range items {
		if it.Kind == "file_change" {
			last = max(last, at(it))
		}
	}
	return last
}

func at(it agentproto.TurnItem) int64 {
	if it.CompletedAtMs != 0 {
		return it.CompletedAtMs
	}
	return it.StartedAtMs
}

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

// CheckCommand returns the check in a command a member ran, empty when it
// ran none, as checks are compared and shown: its check commands, after the
// folder it changed into, without the shell, settings, wrappers, and other
// commands around them, so "gofmt -w . && rtk go test ./..." and
// "go test ./..." are the same check. clear is false when the command's exit
// code may hide a failing check: a check piped into another command without
// pipefail, or followed by ; or || and more commands.
func CheckCommand(raw string) (check string, clear bool) {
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

// Command is a command a turn ran, with how it ended.
type Command struct {
	Line, Output string
	Exit         int
}

// exitCodeRE finds the exit code at the head of a workspace_exec result, which
// stays when the item's text was cut in the middle.
var exitCodeRE = regexp.MustCompile(`^\s*\{\s*"exit_code"\s*:\s*(-?\d+)`)

// Ran reads a command and its exit code from a turn item: a shell
// command, or a workspace_exec call, with which a member on another computer
// runs commands on the project's computer (docs/specs/hive.md 4.9).
func Ran(it agentproto.TurnItem) (Command, bool) {
	switch {
	case it.Kind == "command" && it.ExitCode != nil:
		return Command{Line: it.Command, Output: it.Output, Exit: int(*it.ExitCode)}, true
	case it.Kind != "mcp_tool" || it.Status != "completed":
		return Command{}, false
	case it.ToolName != agentproto.CtrlMCPToolWorkspaceExec && !strings.HasSuffix(it.ToolName, "__"+agentproto.CtrlMCPToolWorkspaceExec):
		return Command{}, false
	}
	var in struct {
		Command string   `json:"command"`
		Argv    []string `json:"argv"`
	}
	if json.Unmarshal([]byte(it.Query), &in) != nil {
		return Command{}, false
	}
	run := Command{Line: strings.TrimSpace(in.Command)}
	if run.Line == "" {
		run.Line = strings.Join(in.Argv, " ")
	}
	var out kongproto.WorkspaceExecOutput
	if err := json.Unmarshal([]byte(it.Text), &out); err == nil {
		run.Exit = out.ExitCode
		run.Output = strings.TrimSpace(strings.Join([]string{out.Output, out.Stdout, out.Stderr}, "\n"))
	} else if m := exitCodeRE.FindStringSubmatch(it.Text); m != nil {
		run.Exit, _ = strconv.Atoi(m[1])
		run.Output = it.Text
	} else {
		return Command{}, false
	}
	return run, run.Line != ""
}

// driveRE is the start of a full path on Windows, where case does not count.
var driveRE = regexp.MustCompile(`^(?:[A-Za-z]:|//)`)

// RelativeFiles are paths relative to the project folder; paths outside it
// are left out. The project can be on a computer with another system.
func RelativeFiles(root string, paths []string) []string {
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
		if p = path.Clean(p); p != ".." && !strings.HasPrefix(p, "../") && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func slashed(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if p == "" || strings.HasPrefix(p, "//") {
		return p
	}
	return path.Clean(p)
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}
