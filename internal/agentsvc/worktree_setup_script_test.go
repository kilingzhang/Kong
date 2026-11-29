//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"sync"
	"testing"
	"time"
)

type fakeSetupPTY struct {
	mu       sync.Mutex
	created  bool
	bound    bool
	closed   bool
	written  string
	onOutput func([]byte)
}

func (f *fakeSetupPTY) CreateAndBind(id, sessionID, cwd, title string, env map[string]string, onOutput func([]byte)) error {
	f.mu.Lock()
	f.created = true
	f.bound = sessionID != ""
	f.onOutput = onOutput
	f.mu.Unlock()
	return nil
}

func (f *fakeSetupPTY) Write(id string, data []byte) error {
	f.mu.Lock()
	f.written += string(data)
	cb := f.onOutput
	f.mu.Unlock()
	if cb != nil {
		// Simulate ANSI-colored script output followed by the sentinel line.
		go func() {
			cb([]byte("\x1b[32mInstalling deps...\x1b[0m\r\nstep 2\r\nstep 3\r\nstep 4\r\nstep 5\r\n"))
			time.Sleep(10 * time.Millisecond)
			// Extract sentinel token from written command.
			token := extractTestSentinelToken(string(data))
			cb([]byte(setupCompletionSentinelPrefix + "_" + token + ":0\r\n"))
		}()
	}
	return nil
}

func (f *fakeSetupPTY) Close(id string) {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func extractTestSentinelToken(cmd string) string {
	idx := 0
	for i := 0; i+len(setupCompletionSentinelPrefix)+1 < len(cmd); i++ {
		if cmd[i:i+len(setupCompletionSentinelPrefix)] == setupCompletionSentinelPrefix && cmd[i+len(setupCompletionSentinelPrefix)] == '_' {
			idx = i + len(setupCompletionSentinelPrefix) + 1
			break
		}
	}
	if idx == 0 {
		return ""
	}
	end := idx
	for end < len(cmd) && cmd[end] != ':' {
		end++
	}
	return cmd[idx:end]
}

func TestSetupScriptSentinelCaptureAndTail(t *testing.T) {
	pty := &fakeSetupPTY{}
	runner := NewWorktreeSetupScriptRunner(pty)

	var tailLines []string
	var tailMu sync.Mutex
	res, err := runner.Start(context.Background(), WorktreeSetupScriptInput{
		SessionID:    "sess-1",
		ProjectRoot:  "/tmp/proj",
		WorktreePath: "/tmp/wt/proj/branch",
		Branch:       "feat/demo",
		BaseRef:      "main",
		Script: agentproto.ProjectScript{
			ID:                  "scr-1",
			Name:                "Setup Worktree",
			Command:             "npm install",
			RunOnWorktreeCreate: true,
			Async:               false,
		},
		OnOutputLine: func(line string) {
			tailMu.Lock()
			tailLines = append(tailLines, line)
			tailMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("runner.Start: %v", err)
	}
	if res.TerminalID == "" || !pty.created || !pty.bound {
		t.Fatalf("expected PTY created and bound to session, got res=%+v", res)
	}
	comp := <-res.Done
	if comp.ExitCode == nil || *comp.ExitCode != 0 {
		t.Fatalf("expected exit code 0, got %+v", comp)
	}

	tailMu.Lock()
	defer tailMu.Unlock()
	if len(tailLines) == 0 || tailLines[0] != "Installing deps..." {
		t.Fatalf("expected ANSI-stripped output line 'Installing deps...', got %v", tailLines)
	}
	for _, l := range tailLines {
		if len(l) >= len(setupCompletionSentinelPrefix) && l[:len(setupCompletionSentinelPrefix)] == setupCompletionSentinelPrefix {
			t.Fatalf("sentinel line must not leak into tail output: %q", l)
		}
	}
}

func TestStripTerminalControlKittyAPC(t *testing.T) {
	raw := "\x1b_Ga=d,d=A,q=2\x1b\\\x1b[32m[setup] ok\x1b[0m\x1bP+q544e\x1b\\"
	got := StripTerminalControl(raw)
	if got != "[setup] ok" {
		t.Fatalf("StripTerminalControl(%q) = %q, want %q", raw, got, "[setup] ok")
	}
}
