//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	setupCompletionSentinelPrefix = "__KONG_SETUP_DONE__"
	setupScriptLineMaxLen         = 400
	setupPartialLineMaxLen        = 4096
)

var (
	setupANSIEscapeRE = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[_P\^X][^\x1b]*(?:\x1b\\)|\x1b[ -/]*[0-~]`)
)

// SetupScriptPTY abstracts persistent PTY creation & I/O (implemented by kongd's termsvc bridge).
type SetupScriptPTY interface {
	CreateAndBind(terminalID, sessionID, cwd, title string, env map[string]string, onOutput func([]byte)) error
	Write(terminalID string, data []byte) error
	Close(terminalID string)
}

// WorktreeSetupScriptInput configures running a project's worktree setup script inside a bound PTY.
type WorktreeSetupScriptInput struct {
	SessionID      string
	ProjectRoot    string
	WorktreePath   string
	TaskFolderRoot string
	Branch         string
	BaseRef        string
	TrackedRepos   []string
	Script         agentproto.ProjectScript
	OnOutputLine   func(line string)
}

// WorktreeSetupScriptCompletion reports the final exit status of a setup script.
type WorktreeSetupScriptCompletion struct {
	ExitCode *int
	Duration time.Duration
}

// WorktreeSetupScriptRun represents a started PTY setup script execution.
type WorktreeSetupScriptRun struct {
	TerminalID string
	ScriptName string
	Command    string
	Async      bool
	Done       <-chan WorktreeSetupScriptCompletion
}

// WorktreeSetupScriptRunner executes worktree setup scripts in persistent PTYs and parses
// random sentinel lines to capture exit codes and ANSI-stripped output tail lines.
type WorktreeSetupScriptRunner struct {
	pty SetupScriptPTY
}

// NewWorktreeSetupScriptRunner constructs a runner backed by pty.
func NewWorktreeSetupScriptRunner(pty SetupScriptPTY) *WorktreeSetupScriptRunner {
	return &WorktreeSetupScriptRunner{pty: pty}
}

// FindWorktreeSetupScript returns the first ProjectScript marked RunOnWorktreeCreate, if any.
func FindWorktreeSetupScript(scripts []agentproto.ProjectScript) (agentproto.ProjectScript, bool) {
	for _, sc := range scripts {
		if sc.RunOnWorktreeCreate && strings.TrimSpace(sc.Command) != "" {
			return sc, true
		}
	}
	return agentproto.ProjectScript{}, false
}

// Start launches input.Script inside a new persistent PTY bound to input.SessionID.
func (r *WorktreeSetupScriptRunner) Start(ctx context.Context, input WorktreeSetupScriptInput) (*WorktreeSetupScriptRun, error) {
	if r == nil || r.pty == nil {
		return nil, errors.New("setup script PTY runner unavailable")
	}
	cmdText := strings.TrimSpace(input.Script.Command)
	if cmdText == "" {
		return nil, errors.New("setup script command is empty")
	}

	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	token := hex.EncodeToString(rnd[:])
	termID := "wt-setup-" + token[:8]
	sentinelRe := regexp.MustCompile(regexp.QuoteMeta(setupCompletionSentinelPrefix+"_"+token+":") + `(-?\d+)`)

	env := map[string]string{
		"KONG_PROJECT_ROOT":          input.ProjectRoot,
		"KONG_WORKTREE_PROJECT_PATH": input.WorktreePath,
		"KONG_WORKTREE_BRANCH":       input.Branch,
		"KONG_WORKTREE_BASE":         input.BaseRef,
	}
	if strings.TrimSpace(input.TaskFolderRoot) != "" {
		env["KONG_WORKTREE_ROOT"] = input.TaskFolderRoot
	} else {
		env["KONG_WORKTREE_ROOT"] = input.WorktreePath
	}
	if len(input.TrackedRepos) > 0 {
		env["KONG_WORKTREE_REPOSITORIES"] = strings.Join(input.TrackedRepos, "\n")
	}

	doneCh := make(chan WorktreeSetupScriptCompletion, 1)
	// finishedCh tells the context watchdog below that the run is over. The watchdog
	// must not wait on doneCh: a receive there would take the caller's completion.
	finishedCh := make(chan struct{})
	startedAt := time.Now()
	var (
		mu       sync.Mutex
		partial  strings.Builder
		finished bool
	)
	finishOnce := func(code *int) {
		mu.Lock()
		if finished {
			mu.Unlock()
			return
		}
		finished = true
		mu.Unlock()
		close(finishedCh)
		if detacher, ok := r.pty.(interface{ DetachOutput(string) }); ok {
			detacher.DetachOutput(termID)
		}
		doneCh <- WorktreeSetupScriptCompletion{
			ExitCode: code,
			Duration: time.Since(startedAt),
		}
		close(doneCh)
	}

	handleLine := func(rawLine string) {
		clean := StripTerminalControl(rawLine)
		trimmed := strings.TrimSpace(clean)
		if trimmed == "" {
			return
		}
		if m := sentinelRe.FindStringSubmatch(trimmed); len(m) == 2 {
			if code, err := strconv.Atoi(m[1]); err == nil {
				finishOnce(&code)
			} else {
				finishOnce(nil)
			}
			return
		}
		if strings.Contains(trimmed, setupCompletionSentinelPrefix+"_"+token) {
			// Skip shell echo of the wrapper command itself.
			return
		}
		if input.OnOutputLine != nil {
			input.OnOutputLine(clampSetupRunes(trimmed, setupScriptLineMaxLen))
		}
	}

	onOutput := func(chunk []byte) {
		if chunk == nil {
			finishOnce(nil)
			return
		}
		mu.Lock()
		if finished {
			mu.Unlock()
			return
		}
		var completed []string
		for _, b := range chunk {
			if b == '\n' || b == '\r' {
				if partial.Len() > 0 {
					completed = append(completed, partial.String())
					partial.Reset()
				}
				continue
			}
			if partial.Len() < setupPartialLineMaxLen {
				partial.WriteByte(b)
			}
		}
		mu.Unlock()
		for _, line := range completed {
			handleLine(line)
		}
	}

	title := strings.TrimSpace(input.Script.Name)
	if title == "" {
		title = "Setup Worktree"
	}
	if err := r.pty.CreateAndBind(termID, input.SessionID, input.WorktreePath, title, env, onOutput); err != nil {
		return nil, err
	}

	wrapped := buildSetupScriptShellCommand(cmdText, token)
	if err := r.pty.Write(termID, []byte(wrapped)); err != nil {
		r.pty.Close(termID)
		return nil, err
	}

	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				finishOnce(nil)
			case <-finishedCh:
			}
		}()
	}

	return &WorktreeSetupScriptRun{
		TerminalID: termID,
		ScriptName: title,
		Command:    cmdText,
		Async:      input.Script.Async,
		Done:       doneCh,
	}, nil
}

func buildSetupScriptShellCommand(cmdText, token string) string {
	marker := setupCompletionSentinelPrefix + "_" + token
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("(& {\r\n%s\r\n}); $ec = $LASTEXITCODE; if ($null -eq $ec) { $ec = 0 }; Write-Output \"%s:$ec\"\r\n", cmdText, marker)
	}
	return fmt.Sprintf("(\n%s\n); __kong_ec=$?; printf '\\n%s:%%d\\n' \"$__kong_ec\"\n", cmdText, marker)
}

// StripTerminalControl strips ANSI CSI/OSC escape sequences and ASCII control bytes.
func StripTerminalControl(text string) string {
	cleaned := setupANSIEscapeRE.ReplaceAllString(text, "")
	var b strings.Builder
	b.Grow(len(cleaned))
	for i := 0; i < len(cleaned); i++ {
		ch := cleaned[i]
		if ch < 0x20 && ch != '\t' || ch == 0x7f {
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}
