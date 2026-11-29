//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

// Command record-codex-replay records live Codex CLI app-server interactions into
// NDJSON transcripts (`codex_transcript.ndjson`) compatible with `appserver/replay`.
//
// Usage (manual only; never invoked during `go test`):
//
//	go run ./script/record-codex-replay -scenario simple -prompt "Reply ok" -out third_party/codex-sdk-go/appserver/testdata/replay/simple/codex_transcript.ndjson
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
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
	"github.com/dominicnunez/codex-sdk-go/appserver/transport"
)

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, "; ") }
func (m *multiStringFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type recordConfig struct {
	CodexBin        string
	Scenario        string
	OutPath         string
	Cwd             string
	Prompts         multiStringFlag
	Model           string
	Effort          string
	RuntimeMode     string
	RedactWorkspace bool
	Timeout         time.Duration
}

type transcriptTap struct {
	mu          sync.Mutex
	steps       []replay.StepEntry
	pendingReqs map[string]string
}

func (t *transcriptTap) appendStep(step replay.StepEntry) {
	t.mu.Lock()
	if t.pendingReqs == nil {
		t.pendingReqs = make(map[string]string)
	}
	step.Label = t.resolveLabelLocked(step.Type, step.Frame)
	t.steps = append(t.steps, step)
	t.mu.Unlock()
}

func (t *transcriptTap) resolveLabelLocked(kind replay.StepKind, raw []byte) string {
	var head struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
	}
	if json.Unmarshal(raw, &head) != nil {
		return ""
	}
	idKey := strings.TrimSpace(string(head.ID))
	if head.Method != "" {
		if kind == replay.StepEmitInbound && idKey != "" && idKey != "null" {
			t.pendingReqs[idKey] = head.Method
		}
		return head.Method
	}
	if kind == replay.StepExpectOutbound && idKey != "" && idKey != "null" {
		if reqMethod, ok := t.pendingReqs[idKey]; ok {
			delete(t.pendingReqs, idKey)
			return reqMethod
		}
		return "approval response"
	}
	if idKey != "" && idKey != "null" {
		return "rpc response"
	}
	return ""
}

func (t *transcriptTap) snapshot() []replay.StepEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]replay.StepEntry, len(t.steps))
	copy(out, t.steps)
	return out
}

func main() {
	if err := runMain(os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func runMain(args []string, stderr io.Writer) error {
	cfg, err := parseFlags(args, stderr)
	if err != nil {
		return err
	}
	if cfg.CodexBin == "" {
		found, err := exec.LookPath("codex")
		if err != nil {
			return fmt.Errorf("codex CLI not found in PATH: %w", err)
		}
		cfg.CodexBin = found
	}

	cleanupCwd := false
	if cfg.Cwd == "" {
		tmp, err := os.MkdirTemp("", "kong-codex-record-")
		if err != nil {
			return fmt.Errorf("create temp workspace: %w", err)
		}
		cfg.Cwd = tmp
		cleanupCwd = true
	} else {
		absCwd, err := filepath.Abs(cfg.Cwd)
		if err != nil {
			return fmt.Errorf("resolve -cwd: %w", err)
		}
		cfg.Cwd = absCwd
	}
	if cleanupCwd {
		defer func() { _ = os.RemoveAll(cfg.Cwd) }()
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()

	tr, err := recordTranscript(ctx, cfg)
	if err != nil {
		return err
	}
	if cfg.RedactWorkspace {
		homeDir, _ := os.UserHomeDir()
		host, _ := os.Hostname()
		username := ""
		if curUser, uErr := user.Current(); uErr == nil {
			username = curUser.Username
		}
		tr = replay.RedactTranscript(tr, replay.RedactOptions{
			WorkspaceDir: cfg.Cwd,
			HomeDir:      homeDir,
			Hostname:     host,
			Username:     username,
			Scenario:     cfg.Scenario,
		})
	}

	if err := os.MkdirAll(filepath.Dir(cfg.OutPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	f, err := os.Create(cfg.OutPath)
	if err != nil {
		return fmt.Errorf("create output file %s: %w", cfg.OutPath, err)
	}
	if err := replay.WriteTranscript(f, tr); err != nil {
		_ = f.Close()
		return fmt.Errorf("write transcript: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close output file: %w", err)
	}
	return nil
}

func parseFlags(args []string, stderr io.Writer) (recordConfig, error) {
	var cfg recordConfig
	fs := flag.NewFlagSet("record-codex-replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.CodexBin, "codex-bin", "", "Path to codex CLI binary (defaults to PATH lookup)")
	fs.StringVar(&cfg.Scenario, "scenario", "recorded", "Replay scenario name stored in transcript_start.scenario")
	fs.StringVar(&cfg.OutPath, "out", "", "Output codex_transcript.ndjson path (required)")
	fs.StringVar(&cfg.Cwd, "cwd", "", "Working directory passed to Codex app-server (defaults to temp dir)")
	fs.Var(&cfg.Prompts, "prompt", "Prompt to send (repeatable for multi-turn transcripts)")
	fs.StringVar(&cfg.Model, "model", "", "Optional model identifier")
	fs.StringVar(&cfg.Effort, "effort", "", "Optional reasoning effort")
	fs.StringVar(&cfg.RuntimeMode, "runtime-mode", "full-access", "Runtime mode (full-access|approval-required|supervised|read-only)")
	fs.BoolVar(&cfg.RedactWorkspace, "redact-workspace", true, "Redact workspace path, home directory, and host identifiers before writing")
	fs.DurationVar(&cfg.Timeout, "timeout", 120*time.Second, "Overall recording timeout")

	if err := fs.Parse(args); err != nil {
		return recordConfig{}, err
	}
	if strings.TrimSpace(cfg.OutPath) == "" {
		return recordConfig{}, errors.New("-out is required")
	}
	if len(cfg.Prompts) == 0 {
		cfg.Prompts = multiStringFlag{"Reply with exactly: ok"}
	}
	return cfg, nil
}

func scrubChildEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, found := strings.Cut(kv, "=")
		if !found {
			continue
		}
		switch k {
		case "KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func policiesForRuntimeMode(mode string) (protocol.SandboxMode, protocol.SandboxPolicy, protocol.AskForApproval) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "approval-required", "supervised":
		return protocol.SandboxModeWorkspaceWrite, protocol.SandboxPolicyWorkspaceWrite{}, protocol.ApprovalPolicyOnRequest
	case "read-only":
		return protocol.SandboxModeReadOnly, protocol.SandboxPolicyReadOnly{}, protocol.ApprovalPolicyOnRequest
	default:
		return protocol.SandboxModeDangerFullAccess, protocol.SandboxPolicyDangerFullAccess{}, protocol.ApprovalPolicyNever
	}
}

func recordTranscript(ctx context.Context, cfg recordConfig) (*replay.Transcript, error) {
	cmd := exec.CommandContext(ctx, cfg.CodexBin, "app-server", "--listen", "stdio://")
	cmd.Dir = cfg.Cwd
	cmd.Env = scrubChildEnv(os.Environ())
	cmd.Stderr = os.Stderr

	childStdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	childStdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	tap := &transcriptTap{}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start codex app-server: %w", err)
	}

	var pumpWG sync.WaitGroup
	pumpErrCh := make(chan error, 2)
	pumpWG.Add(2)
	go func() {
		defer pumpWG.Done()
		pumpErrCh <- pumpNDJSON(c2sR, childStdin, replay.StepExpectOutbound, tap)
		_ = childStdin.Close()
	}()
	go func() {
		defer pumpWG.Done()
		pumpErrCh <- pumpNDJSON(childStdout, s2cW, replay.StepEmitInbound, tap)
		_ = s2cW.Close()
	}()

	tr := transport.NewStdioTransport(s2cR, c2sW)
	proc, err := appserver.NewProcessFromTransport(tr, &appserver.InitializeParams{
		ClientInfo: protocol.ClientInfo{
			Name:    "kong-record-codex-replay",
			Version: "1.0.0",
		},
	})
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}

	proc.Client.SetApprovalHandlers(autoAcceptHandlers())

	runErr := driveSession(ctx, proc, cfg)

	_ = c2sW.Close()
	_ = proc.Close()
	_ = s2cR.Close()
	pumpWG.Wait()
	close(pumpErrCh)

	waitErr := cmd.Wait()
	if runErr != nil {
		return nil, runErr
	}
	if waitErr != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("codex app-server exited with error: %w", waitErr)
	}
	for pErr := range pumpErrCh {
		if pErr != nil && !errors.Is(pErr, io.ErrClosedPipe) {
			return nil, pErr
		}
	}

	return &replay.Transcript{
		Start: replay.TranscriptStart{
			Type:     "transcript_start",
			Provider: "codex",
			Protocol: "codex.app-server",
			Scenario: cfg.Scenario,
		},
		Steps: tap.snapshot(),
	}, nil
}

func driveSession(ctx context.Context, proc *appserver.Process, cfg recordConfig) error {
	if _, err := proc.Initialize(ctx); err != nil {
		return fmt.Errorf("initialize: %w", err)
	}

	turnCompletedCh := make(chan string, 16)
	unsub := proc.Client.AddTurnCompletedListener(func(n protocol.TurnCompletedNotification) {
		select {
		case turnCompletedCh <- n.Turn.ID:
		default:
		}
	})
	defer unsub()

	sandboxMode, sandboxPolicy, approvalPolicy := policiesForRuntimeMode(cfg.RuntimeMode)
	startParams := protocol.ThreadStartParams{
		ApprovalPolicy: &approvalPolicy,
		Sandbox:        &sandboxMode,
		Cwd:            protocol.Ptr(cfg.Cwd),
	}
	if strings.TrimSpace(cfg.Model) != "" {
		startParams.Model = protocol.Ptr(strings.TrimSpace(cfg.Model))
	}
	if strings.TrimSpace(cfg.Effort) != "" {
		if rawCfg, mErr := json.Marshal(map[string]any{"model_reasoning_effort": strings.TrimSpace(cfg.Effort)}); mErr == nil {
			startParams.Config = rawCfg
		}
	}

	threadResp, err := proc.Client.Thread.Start(ctx, startParams)
	if err != nil {
		return fmt.Errorf("thread/start: %w", err)
	}

	for idx, prompt := range cfg.Prompts {
		turnParams := protocol.TurnStartParams{
			ThreadID:       threadResp.Thread.ID,
			Cwd:            protocol.Ptr(cfg.Cwd),
			ApprovalPolicy: &approvalPolicy,
			SandboxPolicy:  &sandboxPolicy,
			Input:          []protocol.UserInput{&protocol.TextUserInput{Text: prompt}},
		}
		if strings.TrimSpace(cfg.Model) != "" {
			turnParams.Model = protocol.Ptr(strings.TrimSpace(cfg.Model))
		}
		if strings.TrimSpace(cfg.Effort) != "" {
			re := protocol.ReasoningEffort(strings.TrimSpace(cfg.Effort))
			turnParams.Effort = &re
		}

		turnResp, err := proc.Client.Turn.Start(ctx, turnParams)
		if err != nil {
			return fmt.Errorf("turn/start[%d]: %w", idx, err)
		}
		if err := waitTurnComplete(ctx, turnCompletedCh, turnResp.Turn.ID); err != nil {
			return fmt.Errorf("wait turn/completed[%d]: %w", idx, err)
		}
	}
	return nil
}

func waitTurnComplete(ctx context.Context, ch <-chan string, targetTurnID string) error {
	for {
		select {
		case tid := <-ch:
			if targetTurnID == "" || tid == "" || tid == targetTurnID {
				return nil
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func pumpNDJSON(r io.Reader, w io.Writer, kind replay.StepKind, tap *transcriptTap) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			cp := make([]byte, len(trimmed))
			copy(cp, trimmed)
			step := replay.StepEntry{
				Type:  kind,
				Frame: json.RawMessage(cp),
			}
			if kind == replay.StepEmitInbound {
				ts := time.Now().UnixMilli()
				step.EmittedAtMs = &ts
			}
			// Record chronologically before forwarding across pipes so causal
			// order holds between client requests, server notifications, and replies.
			tap.appendStep(step)

			if _, wErr := w.Write(append(cp, '\n')); wErr != nil {
				return wErr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			return err
		}
	}
}

func autoAcceptHandlers() protocol.ApprovalHandlers {
	return protocol.ApprovalHandlers{
		OnCommandExecutionRequestApproval: func(_ context.Context, _ protocol.CommandExecutionRequestApprovalParams) (protocol.CommandExecutionRequestApprovalResponse, error) {
			return protocol.CommandExecutionRequestApprovalResponse{
				Decision: protocol.CommandExecutionApprovalDecisionWrapper{Value: protocol.CommandExecutionApprovalDecisionAccept},
			}, nil
		},
		OnFileChangeRequestApproval: func(_ context.Context, _ protocol.FileChangeRequestApprovalParams) (protocol.FileChangeRequestApprovalResponse, error) {
			return protocol.FileChangeRequestApprovalResponse{
				Decision: protocol.FileChangeApprovalDecisionAccept,
			}, nil
		},
		OnPermissionsRequestApproval: func(_ context.Context, params protocol.PermissionsRequestApprovalParams) (protocol.PermissionsRequestApprovalResponse, error) {
			scope := protocol.PermissionGrantScopeTurn
			return protocol.PermissionsRequestApprovalResponse{
				Permissions: protocol.GrantedPermissionProfile{
					FileSystem: params.Permissions.FileSystem,
					Network:    params.Permissions.Network,
				},
				Scope: &scope,
			}, nil
		},
		OnToolRequestUserInput: func(_ context.Context, params protocol.ToolRequestUserInputParams) (protocol.ToolRequestUserInputResponse, error) {
			answers := make(map[string]protocol.ToolRequestUserInputAnswer, len(params.Questions))
			for _, q := range params.Questions {
				ans := "ok"
				if q.Options != nil && len(*q.Options) > 0 {
					ans = (*q.Options)[0].Label
				}
				answers[q.ID] = protocol.ToolRequestUserInputAnswer{Answers: []string{ans}}
			}
			return protocol.ToolRequestUserInputResponse{Answers: answers}, nil
		},
		OnMcpServerElicitationRequest: func(_ context.Context, _ protocol.McpServerElicitationRequestParams) (protocol.McpServerElicitationRequestResponse, error) {
			return protocol.McpServerElicitationRequestResponse{
				Action: protocol.McpServerElicitationActionAccept,
			}, nil
		},
		OnDynamicToolCall: func(_ context.Context, _ protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
			return protocol.DynamicToolCallResponse{
				Success:      true,
				ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{},
			}, nil
		},
	}
}
