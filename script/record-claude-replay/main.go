//go:build !ios && !android

// Command record-claude-replay records live Claude Code CLI stream-json transcripts into
// T3-Code-compatible `claude_transcript.ndjson` fixtures for offline deterministic replay tests.
//
// Usage (manual only; never invoked during `go test`):
//
//	go run ./script/record-claude-replay -scenario simple -out third_party/claude-sdk-go/claude/testdata/replay/simple/claude_transcript.ndjson
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
)

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, "; ") }
func (m *multiStringFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type recordConfig struct {
	Scenario       string
	ExecutablePath string
	Model          string
	PermissionMode string
	Cwd            string
	OutPath        string
	Prompts        []string
	Timeout        time.Duration
}

type recordedEntry struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider,omitempty"`
	Protocol string          `json:"protocol,omitempty"`
	Version  string          `json:"version,omitempty"`
	Scenario string          `json:"scenario,omitempty"`
	Metadata map[string]any  `json:"metadata,omitempty"`
	Label    string          `json:"label,omitempty"`
	Frame    json.RawMessage `json:"frame,omitempty"`
	Status   string          `json:"status,omitempty"`
}

func defaultScenarioPrompts(scenario string) []string {
	switch strings.TrimSpace(scenario) {
	case "simple":
		return []string{"Respond with exactly: simple fixture complete"}
	case "multi_turn":
		return []string{
			"Respond with exactly: multi turn first response",
			"Respond with exactly: multi turn second response",
		}
	case "claude_auto_mode":
		return []string{"Use the Write tool once to create auto-mode-fixture.txt containing exactly: auto mode fixture. Then reply exactly: auto mode fixture written."}
	case "tool_call_read_only":
		return []string{"Read README.md and summarize its title in one sentence. Do not modify any files."}
	default:
		return nil
	}
}

func main() {
	var cfg recordConfig
	var prompts multiStringFlag
	flag.StringVar(&cfg.Scenario, "scenario", "simple", "Replay scenario name")
	flag.StringVar(&cfg.ExecutablePath, "claude", "", "Path to claude CLI binary (defaults to PATH lookup)")
	flag.StringVar(&cfg.Model, "model", "claude-sonnet-4-6", "Model passed to claude CLI")
	flag.StringVar(&cfg.PermissionMode, "permission-mode", "bypassPermissions", "Claude CLI permission mode (bypassPermissions|auto|acceptEdits|plan|default)")
	flag.StringVar(&cfg.Cwd, "cwd", "", "Working directory (defaults to an isolated temp dir)")
	flag.StringVar(&cfg.OutPath, "out", "", "Output claude_transcript.ndjson path (defaults to stdout)")
	flag.DurationVar(&cfg.Timeout, "timeout", 3*time.Minute, "Overall recording timeout")
	flag.Var(&prompts, "prompt", "Prompt to send (repeatable; overrides scenario default prompts)")
	flag.Parse()

	cfg.Prompts = prompts
	if len(cfg.Prompts) == 0 {
		cfg.Prompts = defaultScenarioPrompts(cfg.Scenario)
	}
	if len(cfg.Prompts) == 0 {
		fmt.Fprintln(os.Stderr, "error: specify at least one -prompt or a built-in -scenario (simple|multi_turn|claude_auto_mode|tool_call_read_only)")
		os.Exit(2)
	}

	exe := strings.TrimSpace(cfg.ExecutablePath)
	if exe == "" {
		found, err := exec.LookPath("claude")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: claude CLI not found in PATH: %v\n", err)
			os.Exit(1)
		}
		exe = found
	}
	cfg.ExecutablePath = exe

	var cleanup func()
	if strings.TrimSpace(cfg.Cwd) == "" {
		tmp, err := os.MkdirTemp("", "kong-claude-record-"+sanitizeName(cfg.Scenario)+"-")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: create temp workspace: %v\n", err)
			os.Exit(1)
		}
		cfg.Cwd = tmp
		cleanup = func() { _ = os.RemoveAll(tmp) }
	}
	if cleanup != nil {
		defer cleanup()
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()

	entries, err := recordSession(ctx, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: recording failed: %v\n", err)
		os.Exit(1)
	}

	if err := writeTranscript(cfg.OutPath, entries); err != nil {
		fmt.Fprintf(os.Stderr, "error: write transcript: %v\n", err)
		os.Exit(1)
	}
	if cfg.OutPath != "" {
		fmt.Fprintf(os.Stderr, "recorded %d entries to %s\n", len(entries), cfg.OutPath)
	}
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "custom"
	}
	return b.String()
}

type recorderProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
}

func startRecorderCLI(ctx context.Context, cfg recordConfig, sessionID string) (*recorderProc, error) {
	args := []string{
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--permission-prompt-tool", "stdio",
		"--include-partial-messages",
		"--permission-mode", cfg.PermissionMode,
		"--model", cfg.Model,
		"--session-id", sessionID,
		"--settings", `{"showThinkingSummaries":true}`,
	}
	if cfg.PermissionMode == "bypassPermissions" {
		args = append(args, "--dangerously-skip-permissions")
	}

	cmd := exec.CommandContext(ctx, cfg.ExecutablePath, args...)
	cmd.Dir = cfg.Cwd
	cmd.Env = filteredRecorderEnv(os.Environ())

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start claude CLI: %w", err)
	}
	return &recorderProc{cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

func makePathRedactor(cwd, scenario string) func([]byte) json.RawMessage {
	canonicalCwd := "/tmp/claude-replay-" + sanitizeName(scenario)
	realCwd := ""
	if cwd != "" {
		if real, err := filepath.EvalSymlinks(cwd); err == nil && real != "" && real != cwd {
			realCwd = real
		}
	}
	return func(raw []byte) json.RawMessage {
		s := string(raw)
		if cwd != "" {
			s = strings.ReplaceAll(s, cwd, canonicalCwd)
		}
		if realCwd != "" {
			s = strings.ReplaceAll(s, realCwd, canonicalCwd)
		}
		return json.RawMessage(s)
	}
}

func recordSession(ctx context.Context, cfg recordConfig) ([]recordedEntry, error) {
	sessionID := protocol.GenerateUUIDv4()
	proc, err := startRecorderCLI(ctx, cfg, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = proc.stdin.Close()
		_ = proc.cmd.Wait()
	}()

	var stderrBuf bytes.Buffer
	go func() { _, _ = io.Copy(&stderrBuf, proc.stderr) }()

	redact := makePathRedactor(cfg.Cwd, cfg.Scenario)
	stdin := proc.stdin
	stdout := proc.stdout

	var (
		mu         sync.Mutex
		entries    []recordedEntry
		initDoneCh = make(chan string, 1)
		resultCh   = make(chan struct{}, 16)
		readDoneCh = make(chan error, 1)
	)

	appendEntry := func(e recordedEntry) {
		mu.Lock()
		entries = append(entries, e)
		mu.Unlock()
	}

	appendEntry(recordedEntry{
		Type:     "transcript_start",
		Provider: "claudeAgent",
		Protocol: "claude-agent-sdk.query",
		Version:  "kong-recorder-1",
		Scenario: cfg.Scenario,
		Metadata: map[string]any{
			"prompts":         cfg.Prompts,
			"model":           cfg.Model,
			"nativeSessionId": sessionID,
			"queryMode":       "streaming",
			"permissionMode":  cfg.PermissionMode,
			"generatedBy":     "kong:record-claude-replay",
		},
	})

	openFrame, _ := json.Marshal(map[string]any{
		"type": "query.open",
		"options": map[string]any{
			"model":          cfg.Model,
			"permissionMode": cfg.PermissionMode,
			"sessionId":      sessionID,
			"settings":       map[string]any{"showThinkingSummaries": true},
		},
	})
	appendEntry(recordedEntry{
		Type:  "expect_outbound",
		Label: "query.open",
		Frame: openFrame,
	})

	writeLine := func(v any) error {
		b, mErr := json.Marshal(v)
		if mErr != nil {
			return mErr
		}
		_, wErr := stdin.Write(append(b, '\n'))
		return wErr
	}

	go func() {
		reader := bufio.NewReaderSize(stdout, 64*1024)
		for {
			line, rErr := reader.ReadBytes('\n')
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				handleRecordedStdoutLine(trimmed, redact, appendEntry, writeLine, initDoneCh, resultCh)
			}
			if rErr != nil {
				if errors.Is(rErr, io.EOF) {
					readDoneCh <- nil
				} else {
					readDoneCh <- rErr
				}
				return
			}
		}
	}()

	if err := writeLine(map[string]any{
		"type":       "control_request",
		"request_id": "rec-init-1",
		"request":    map[string]any{"subtype": protocol.ControlSubtypeInitialize},
	}); err != nil {
		return nil, fmt.Errorf("send initialize: %w", err)
	}

	select {
	case sid := <-initDoneCh:
		if sid != "" {
			sessionID = sid
		}
	case err := <-readDoneCh:
		return nil, fmt.Errorf("cli exited before initialize (%v): %s", err, strings.TrimSpace(stderrBuf.String()))
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	for idx, prompt := range cfg.Prompts {
		promptUUID := protocol.GenerateUUIDv4()
		userMsg := map[string]any{
			"type":               "user",
			"uuid":               promptUUID,
			"parent_tool_use_id": nil,
			"message": map[string]any{
				"role":    "user",
				"content": prompt,
			},
		}
		if sessionID != "" {
			userMsg["session_id"] = sessionID
		}
		offerFrame, _ := json.Marshal(map[string]any{
			"type":    "prompt.offer",
			"message": userMsg,
		})
		appendEntry(recordedEntry{
			Type:  "expect_outbound",
			Label: fmt.Sprintf("prompt.offer:%d", idx+1),
			Frame: redact(offerFrame),
		})
		if err := writeLine(userMsg); err != nil {
			return nil, fmt.Errorf("write prompt #%d: %w", idx+1, err)
		}
		select {
		case <-resultCh:
		case err := <-readDoneCh:
			return nil, fmt.Errorf("cli exited during prompt #%d (%v): %s", idx+1, err, strings.TrimSpace(stderrBuf.String()))
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	_ = stdin.Close()
	select {
	case <-readDoneCh:
	case <-time.After(3 * time.Second):
	}

	appendEntry(recordedEntry{
		Type:   "runtime_exit",
		Status: "success",
	})
	mu.Lock()
	out := append([]recordedEntry(nil), entries...)
	mu.Unlock()
	return out, nil
}

func handleRecordedStdoutLine(
	trimmed []byte,
	redact func([]byte) json.RawMessage,
	appendEntry func(recordedEntry),
	writeLine func(any) error,
	initDoneCh chan<- string,
	resultCh chan<- struct{},
) {
	var head struct {
		Type      string          `json:"type"`
		RequestID string          `json:"request_id"`
		Request   json.RawMessage `json:"request"`
		Response  struct {
			RequestID string          `json:"request_id"`
			Response  json.RawMessage `json:"response"`
		} `json:"response"`
	}
	if json.Unmarshal(trimmed, &head) != nil {
		return
	}
	switch head.Type {
	case "control_response":
		if head.Response.RequestID == "rec-init-1" {
			var body struct {
				SessionID string `json:"session_id"`
			}
			_ = json.Unmarshal(head.Response.Response, &body)
			select {
			case initDoneCh <- strings.TrimSpace(body.SessionID):
			default:
			}
		}
	case "control_request":
		var req struct {
			Subtype        string          `json:"subtype"`
			ToolName       string          `json:"tool_name"`
			Input          json.RawMessage `json:"input"`
			ToolUseID      string          `json:"tool_use_id"`
			DecisionReason string          `json:"decision_reason"`
			Title          string          `json:"title"`
			Description    string          `json:"description"`
			BlockedPath    string          `json:"blocked_path"`
		}
		if json.Unmarshal(head.Request, &req) == nil && req.Subtype == protocol.ControlSubtypeCanUseTool {
			permReq, _ := json.Marshal(map[string]any{
				"type":     "permission.request",
				"toolName": req.ToolName,
				"input":    req.Input,
				"options": map[string]any{
					"toolUseID":      req.ToolUseID,
					"decisionReason": req.DecisionReason,
					"title":          req.Title,
					"description":    req.Description,
					"blockedPath":    req.BlockedPath,
				},
			})
			appendEntry(recordedEntry{
				Type:  "emit_inbound",
				Label: "permission.request:" + req.ToolName,
				Frame: redact(permReq),
			})
			allowResp := map[string]any{
				"behavior":     "allow",
				"updatedInput": req.Input,
				"toolUseID":    req.ToolUseID,
			}
			permOut, _ := json.Marshal(map[string]any{
				"type":   "permission.response",
				"result": allowResp,
			})
			appendEntry(recordedEntry{
				Type:  "expect_outbound",
				Label: "permission.response:" + req.ToolName,
				Frame: redact(permOut),
			})
			_ = writeLine(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"request_id": head.RequestID,
					"subtype":    "success",
					"response":   allowResp,
				},
			})
		}
	default:
		appendEntry(recordedEntry{
			Type:  "emit_inbound",
			Label: head.Type,
			Frame: redact(trimmed),
		})
		if head.Type == "result" {
			select {
			case resultCh <- struct{}{}:
			default:
			}
		}
	}
}

func filteredRecorderEnv(base []string) []string {
	strip := map[string]bool{
		"KONG_SERVER_SOCK":          true,
		"KONG_SERVER":               true,
		"KONG_STATE_DIR":            true,
		"CLAUDECODE":                true,
		"CLAUDE_CODE_SESSION_ID":    true,
		"CLAUDE_CODE_MODEL_CATALOG": true,
	}
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strip[k] {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func writeTranscript(outPath string, entries []recordedEntry) error {
	var buf bytes.Buffer
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if strings.TrimSpace(outPath) == "" {
		_, err := os.Stdout.Write(buf.Bytes())
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, buf.Bytes(), 0o644)
}
