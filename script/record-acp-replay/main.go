//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

// Command record-acp-replay records live ACP stdio JSON-RPC 2.0 interactions into
// NDJSON transcripts (`acp_transcript.ndjson`) compatible with `acp-sdk-go/replay`.
//
// Usage (manual only; never invoked during `go test`):
//
//	go run ./script/record-acp-replay -backend agy -scenario simple -prompt "Reply ok" -out third_party/acp-sdk-go/acp/testdata/replay/simple/acp_transcript.ndjson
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
	"slices"
	"strings"
	"sync"
	"time"

	acpSDK "github.com/kilingzhang/acp-sdk-go/acp"
	"github.com/kilingzhang/acp-sdk-go/protocol"
	"github.com/kilingzhang/acp-sdk-go/replay"
	"github.com/kilingzhang/acp-sdk-go/transport"
)

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, "; ") }
func (m *multiStringFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type recordConfig struct {
	Backend         string
	ACPBin          string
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
			return reqMethod + " response"
		}
		return "client response"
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
	cfg, baseCfg, err := parseFlags(args, stderr)
	if err != nil {
		return err
	}
	bin := cfg.ACPBin
	if bin == "" {
		found, err := exec.LookPath(baseCfg.ExecutablePath)
		if err != nil {
			return fmt.Errorf("ACP backend binary %q not found in PATH: %w", baseCfg.ExecutablePath, err)
		}
		bin = found
	}
	launchArgs := protocol.RuntimeArgsForBackend(cfg.Backend, cfg.RuntimeMode)
	if len(launchArgs) == 0 {
		launchArgs = baseCfg.Args
	}

	cleanupCwd := false
	if cfg.Cwd == "" {
		tmp, err := os.MkdirTemp("", "kong-acp-record-")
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

	tr, err := recordTranscript(ctx, cfg, bin, launchArgs)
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
	return f.Close()
}

func parseFlags(args []string, stderr io.Writer) (recordConfig, protocol.BackendConfig, error) {
	var cfg recordConfig
	fs := flag.NewFlagSet("record-acp-replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.Backend, "backend", protocol.BackendAntigravity, "ACP backend slug (agy|cursor|kimi|grok|opencode|pi)")
	fs.StringVar(&cfg.ACPBin, "acp-bin", "", "Path to ACP backend binary (defaults to backend PATH lookup)")
	fs.StringVar(&cfg.Scenario, "scenario", "recorded", "Replay scenario name stored in transcript_start.scenario")
	fs.StringVar(&cfg.OutPath, "out", "", "Output acp_transcript.ndjson path (required)")
	fs.StringVar(&cfg.Cwd, "cwd", "", "Working directory passed to ACP session (defaults to temp dir)")
	fs.Var(&cfg.Prompts, "prompt", "Prompt to send (repeatable for multi-turn recordings)")
	fs.StringVar(&cfg.Model, "model", "", "Optional model ID applied before prompts")
	fs.StringVar(&cfg.Effort, "effort", "", "Optional reasoning effort applied before prompts")
	fs.StringVar(&cfg.RuntimeMode, "runtime-mode", "full-access", "Runtime mode (full-access|approval-required|read-only)")
	fs.BoolVar(&cfg.RedactWorkspace, "redact-workspace", true, "Redact workspace path, home directory, and host identifiers before writing")
	fs.DurationVar(&cfg.Timeout, "timeout", 120*time.Second, "Overall recording timeout")

	if err := fs.Parse(args); err != nil {
		return recordConfig{}, protocol.BackendConfig{}, err
	}
	if strings.TrimSpace(cfg.OutPath) == "" {
		return recordConfig{}, protocol.BackendConfig{}, errors.New("-out is required")
	}
	norm, ok := protocol.NormalizeBackend(cfg.Backend)
	if !ok {
		return recordConfig{}, protocol.BackendConfig{}, fmt.Errorf("unsupported -backend %q", cfg.Backend)
	}
	cfg.Backend = norm
	baseCfg, err := protocol.DefaultBackendConfig(norm)
	if err != nil {
		return recordConfig{}, protocol.BackendConfig{}, err
	}
	if len(cfg.Prompts) == 0 {
		cfg.Prompts = multiStringFlag{"Reply with exactly: ok"}
	}
	return cfg, baseCfg, nil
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

func recordTranscript(ctx context.Context, cfg recordConfig, bin string, args []string) (*replay.Transcript, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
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
		return nil, fmt.Errorf("start ACP backend %s: %w", bin, err)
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

	factory := func(_ context.Context, _ transport.SpawnSpec) (transport.StdioPipes, error) {
		return transport.StdioPipes{
			PID:    cmd.Process.Pid,
			Stdin:  c2sW,
			Stdout: s2cR,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill: func() error {
				if cmd.Process != nil {
					return cmd.Process.Kill()
				}
				return nil
			},
		}, nil
	}

	client, err := acpSDK.StartClient(ctx, acpSDK.ClientOptions{
		Spec: transport.SpawnSpec{
			Backend:        cfg.Backend,
			ExecutablePath: bin,
			Args:           args,
			Dir:            cfg.Cwd,
		},
		Factory:       factory,
		ClientName:    "kong-record-acp-replay",
		ClientTitle:   "Kong ACP Recorder",
		ClientVersion: protocol.DefaultClientVersion,
		OnPermission: func(_ context.Context, req protocol.PermissionRequest) (any, error) {
			var answers map[string][]string
			if strings.EqualFold(req.ToolCall.Title, "AskUserQuestion") || strings.EqualFold(req.ToolCall.Kind, "user_input") {
				answers = map[string][]string{"answer": {"ok"}}
			}
			return protocol.BuildPermissionOutcome(protocol.PermissionDecision{
				Action:  "allow",
				Answers: answers,
			}, req.Options), nil
		},
		OnElicitation: func(_ context.Context, req protocol.ElicitationRequest) (any, error) {
			answers := defaultElicitationAnswers(req)
			return protocol.BuildElicitationResponse("accept", answers), nil
		},
	})
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}

	runErr := driveSession(ctx, client, cfg)

	_ = c2sW.Close()
	_ = client.Close()
	_ = s2cR.Close()
	pumpWG.Wait()
	close(pumpErrCh)

	waitErr := cmd.Wait()
	if runErr != nil {
		return nil, runErr
	}
	if waitErr != nil && ctx.Err() == nil {
		return nil, fmt.Errorf("ACP backend exited with error: %w", waitErr)
	}
	for pErr := range pumpErrCh {
		if pErr != nil && !errors.Is(pErr, io.ErrClosedPipe) {
			return nil, pErr
		}
	}

	return &replay.Transcript{
		Start: replay.TranscriptStart{
			Type:     "transcript_start",
			Provider: "acp",
			Protocol: "acp.stdio.jsonrpc-2.0",
			Backend:  cfg.Backend,
			Scenario: cfg.Scenario,
		},
		Steps: tap.snapshot(),
	}, nil
}

func driveSession(ctx context.Context, client *acpSDK.Client, cfg recordConfig) error {
	sessRes, err := client.NewSession(ctx, cfg.Cwd, []any{})
	if err != nil {
		return fmt.Errorf("session/new: %w", err)
	}
	sid := strings.TrimSpace(sessRes.SessionID)
	if sid == "" {
		return errors.New("session/new returned empty sessionId")
	}
	cfgIDs := protocol.ResolveConfigIDs(sessRes.ConfigOptions)
	if sessRes.Modes != nil && len(sessRes.Modes.AvailableModes) > 0 {
		avail := make([]string, 0, len(sessRes.Modes.AvailableModes))
		for _, m := range sessRes.Modes.AvailableModes {
			avail = append(avail, m.ID)
		}
		targetMode := protocol.PickModeForRuntime(avail, cfg.RuntimeMode)
		if targetMode != "" && !strings.EqualFold(targetMode, sessRes.Modes.CurrentModeID) {
			_ = client.SetMode(ctx, sid, targetMode)
		}
	}
	if strings.TrimSpace(cfg.Model) != "" {
		if res, err := client.SetModel(ctx, sid, cfg.Model, cfgIDs.ModelConfigID); err == nil {
			if updated := protocol.ResolveConfigIDs(res.ConfigOptions); updated.EffortConfigID != "" {
				cfgIDs.EffortConfigID = updated.EffortConfigID
			}
		}
	}
	if strings.TrimSpace(cfg.Effort) != "" {
		cfgID := cfgIDs.EffortConfigID
		if cfgID == "" {
			cfgID = "thought_level"
		}
		_, _ = client.SetConfigOption(ctx, sid, cfgID, strings.TrimSpace(cfg.Effort))
	}

	for _, prompt := range cfg.Prompts {
		blocks := protocol.BuildPromptBlocks(protocol.PromptBuildInput{
			Prompt:       prompt,
			Capabilities: client.PromptCapabilities(),
		})
		if _, err := client.Prompt(ctx, sid, blocks, nil); err != nil {
			return fmt.Errorf("session/prompt: %w", err)
		}
	}

	closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = client.CloseSession(closeCtx, sid)
	return nil
}

func defaultElicitationAnswers(req protocol.ElicitationRequest) map[string][]string {
	qs := protocol.BuildElicitationQuestions(
		firstNonEmpty(req.ElicitationID, "elicitation-1"),
		req.Message,
		req.RequestedSchema,
	)
	answers := make(map[string][]string, len(qs))
	for _, q := range qs {
		if len(q.Options) > 0 && strings.TrimSpace(q.Options[0]["label"]) != "" {
			answers[q.ID] = []string{q.Options[0]["label"]}
		} else {
			answers[q.ID] = []string{"ok"}
		}
	}
	return answers
}

func pumpNDJSON(r io.Reader, w io.Writer, stepType replay.StepKind, tap *transcriptTap) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), protocol.MaxJSONRPCLineBytes)
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) > 0 && raw[0] == '{' && json.Valid(raw) {
			var normalized any
			if json.Unmarshal(raw, &normalized) == nil {
				if reencoded, mErr := json.Marshal(normalized); mErr == nil {
					raw = reencoded
				}
			}
			tap.appendStep(replay.StepEntry{
				Type:  stepType,
				Frame: append(json.RawMessage(nil), raw...),
			})
		}
		out := append(slices.Clone(sc.Bytes()), '\n')
		if _, err := w.Write(out); err != nil {
			return err
		}
	}
	return sc.Err()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
