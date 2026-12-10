//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

const segmentExitGrace = 15 * time.Second

// recording drives one session script against a live app-server and owns the
// tapped transcript.
type recording struct {
	cfg          recordConfig
	name         string
	sc           *scenario
	tap          *transcriptTap
	workspace    string
	isolatedHome string
	cleanupFns   []func()

	seg     *segment
	version string
	model   string

	// threads maps aliases to native thread ids. names and turnIDs are keyed by
	// native thread id; turnIDs is forgotten whenever the app-server restarts.
	threads map[string]string
	names   map[string]string
	turnIDs map[string][]string
	active  string
}

func newRecording(cfg recordConfig, name string, sc *scenario) (*recording, error) {
	r := &recording{
		cfg:     cfg,
		name:    name,
		sc:      sc,
		tap:     &transcriptTap{},
		threads: make(map[string]string),
		names:   make(map[string]string),
		turnIDs: make(map[string][]string),
	}
	// The recorded app-server never sees the home directory of this machine:
	// a model that looks around would copy the user's own files into the fixture.
	home, err := os.MkdirTemp("", "kong-codex-home-")
	if err != nil {
		return nil, fmt.Errorf("create home directory: %w", err)
	}
	r.isolatedHome = home
	r.cleanupFns = append(r.cleanupFns, func() { _ = os.RemoveAll(home) })
	if cfg.Cwd == "" {
		dir, err := os.MkdirTemp("", "kong-codex-record-")
		if err != nil {
			r.cleanup()
			return nil, fmt.Errorf("create workspace: %w", err)
		}
		r.workspace = dir
		r.cleanupFns = append(r.cleanupFns, func() { _ = os.RemoveAll(dir) })
		if sc != nil {
			if err := seedWorkspace(dir); err != nil {
				r.cleanup()
				return nil, err
			}
		}
		return r, nil
	}
	abs, err := filepath.Abs(cfg.Cwd)
	if err != nil {
		r.cleanup()
		return nil, fmt.Errorf("resolve -cwd: %w", err)
	}
	r.workspace = abs
	return r, nil
}

// seedWorkspace adds the project files that some prompts name explicitly, such
// as the subagent and todo-list prompts.
func seedWorkspace(dir string) error {
	files := map[string]string{
		"package.json":  "{\n  \"name\": \"codex-replay-fixture\",\n  \"private\": true\n}\n",
		"tsconfig.json": "{\n  \"compilerOptions\": {\n    \"noEmit\": true\n  }\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return fmt.Errorf("seed %s: %w", name, err)
		}
	}
	return nil
}

func (r *recording) cleanup() {
	for _, fn := range r.cleanupFns {
		fn()
	}
}

func (r *recording) promptMode() bool { return r.sc == nil }

func (r *recording) progress(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[%s] %s\n", r.name, fmt.Sprintf(format, args...))
}

func (r *recording) record(ctx context.Context) (*replay.Transcript, error) {
	var err error
	if r.promptMode() {
		err = r.recordPromptRun(ctx)
	} else {
		err = r.recordScenarioRuns(ctx)
	}
	// Always release the app-server, even when a step failed.
	if r.seg != nil {
		_ = r.seg.abort()
		r.seg = nil
	}
	if err != nil {
		return nil, err
	}
	if failed := r.tap.failedReplies(); len(failed) > 0 {
		return nil, fmt.Errorf("the SDK answered server request %q with an error because it has no handler for it", failed[0])
	}
	return r.finish()
}

// recordPromptRun sends free-form prompts on one thread.
func (r *recording) recordPromptRun(ctx context.Context) error {
	if err := r.openSegment(ctx); err != nil {
		return err
	}
	if err := r.startThread(ctx, runDef{}); err != nil {
		return err
	}
	for i, prompt := range r.cfg.Prompts {
		st := step{kind: stepTurn, label: fmt.Sprintf("prompt-%d", i+1), prompt: prompt}
		if err := r.runTurn(ctx, r.active, st, runDef{}); err != nil {
			return fmt.Errorf("prompt %d: %w", i+1, err)
		}
	}
	return r.exitSegment()
}

// recordScenarioRuns replays the scenario table. A run is one scripted session;
// a restart step splits it into several app-server segments.
func (r *recording) recordScenarioRuns(ctx context.Context) error {
	for _, run := range r.sc.runs {
		r.threads = make(map[string]string)
		r.names = make(map[string]string)
		r.turnIDs = make(map[string][]string)
		if err := r.openSegment(ctx); err != nil {
			return err
		}
		if err := r.startThread(ctx, run); err != nil {
			return err
		}
		for _, st := range run.steps {
			if err := r.runStep(ctx, run, st); err != nil {
				return err
			}
		}
		if err := r.exitSegment(); err != nil {
			return err
		}
	}
	return nil
}

func (r *recording) runStep(ctx context.Context, run runDef, st step) error {
	started := time.Now()
	err := r.execStep(ctx, run, st)
	if err != nil {
		return fmt.Errorf("step %s: %w", st.label, err)
	}
	r.progress("%s done in %s", st.label, time.Since(started).Round(time.Millisecond))
	return nil
}

func (r *recording) execStep(ctx context.Context, run runDef, st step) error {
	switch st.kind {
	case stepTurn, stepSteeredTurn, stepInterruptedTurn:
		return r.runTurn(ctx, r.threadID(st.thread), st, run)
	case stepRollback:
		return r.rollback(ctx, r.threadID(st.thread), st.numTurns)
	case stepFork:
		return r.fork(ctx, st)
	case stepThreadRead:
		return r.readThread(ctx, r.active)
	case stepResume:
		return r.resume(ctx)
	case stepRestart:
		// A fresh app-server has not loaded the thread, so the turn ids this
		// process collected no longer describe what the server holds.
		if err := r.exitSegment(); err != nil {
			return err
		}
		r.turnIDs = make(map[string][]string)
		if err := r.openSegment(ctx); err != nil {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unsupported step kind %q", st.kind)
	}
}

// finish assembles the header, refuses a recording that still identifies the
// machine or carries a credential, and applies the redaction the fixtures use.
func (r *recording) finish() (*replay.Transcript, error) {
	tr := &replay.Transcript{Start: r.startHeader(), Steps: r.tap.snapshot()}
	needles := collectLeakNeedles(r.cfg, r.workspace, r.isolatedHome)
	raw, err := marshalTranscript(tr)
	if err != nil {
		return nil, err
	}
	if needles.containsSecret(raw) {
		return nil, errors.New("the recording contains a forbidden value; refusing to write it")
	}
	if step, at, found := newHomeScope(r.cfg.CodexHome, r.workspace).reference(tr); found {
		return nil, fmt.Errorf("transcript line %d (%s) names the home directory of this machine, "+
			"so the recording could carry this user's own files; record it again", step, at)
	}
	if r.cfg.Redact {
		tr = r.redact(tr)
	}
	if r.sc != nil && r.sc.postProcess != nil {
		if err := r.sc.postProcess(tr, r); err != nil {
			return nil, err
		}
	}
	raw, err = marshalTranscript(tr)
	if err != nil {
		return nil, err
	}
	if needles.containsSecret(raw) {
		return nil, errors.New("post-processing introduced a forbidden value; refusing to write the recording")
	}
	if r.cfg.Redact && needles.containsLocal(raw) {
		return nil, fmt.Errorf("redaction left %s in the recording", needles.describeLocal(raw))
	}
	return tr, nil
}

func (r *recording) redact(tr *replay.Transcript) *replay.Transcript {
	homeDir, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	username := ""
	if curUser, err := user.Current(); err == nil {
		username = curUser.Username
	}
	return replay.RedactTranscript(tr, replay.RedactOptions{
		WorkspaceDir:    r.workspace,
		HomeDir:         homeDir,
		IsolatedHomeDir: r.isolatedHome,
		CodexHomeDir:    r.cfg.CodexHome,
		Hostname:        host,
		Username:        username,
		Scenario:        tr.Start.Scenario,
	})
}

func (r *recording) startHeader() replay.TranscriptStart {
	start := replay.TranscriptStart{
		Type:     "transcript_start",
		Provider: "codex",
		Protocol: "codex.app-server",
		Version:  r.version,
		Scenario: r.name,
	}
	if r.sc == nil {
		return start
	}
	metadata := map[string]any{
		"source":      transcriptSource,
		"description": r.sc.description,
		"model":       r.model,
	}
	if keys := r.sc.recorderThreadConfigKeys(); len(keys) > 0 {
		metadata["recorderThreadConfigKeys"] = keys
	}
	start.Metadata, _ = json.Marshal(metadata)
	return start
}

func marshalTranscript(tr *replay.Transcript) (string, error) {
	var buf strings.Builder
	if err := replay.WriteTranscript(&buf, tr); err != nil {
		return "", fmt.Errorf("serialize transcript: %w", err)
	}
	return buf.String(), nil
}

// noteVersion records the app-server version from the first source that names
// it: a thread's cliVersion, or the client part of the initialize user agent.
func (r *recording) noteVersion(cliVersion, userAgent string) {
	if r.version != "" {
		return
	}
	if cliVersion != "" {
		r.version = cliVersion
		return
	}
	if _, rest, found := strings.Cut(userAgent, "/"); found {
		r.version = strings.TrimRight(rest, " ")
		if idx := strings.IndexAny(r.version, " )("); idx >= 0 {
			r.version = r.version[:idx]
		}
	}
}

// threadConfig is the per-thread config sent with thread/start, resume, and fork.
func (r *recording) threadConfig(extra map[string]any) map[string]any {
	cfg := make(map[string]any, len(codexThreadConfig)+len(extra)+1)
	if !r.promptMode() {
		for k, v := range codexThreadConfig {
			cfg[k] = v
		}
	}
	for k, v := range extra {
		cfg[k] = v
	}
	if r.cfg.Effort != "" {
		cfg["model_reasoning_effort"] = r.cfg.Effort
	}
	return cfg
}

// configRead rereads the config before each thread-level request and each turn,
// matching the request order of the existing fixtures and of the Kong driver.
func (r *recording) configRead(ctx context.Context) error {
	if r.promptMode() {
		return nil
	}
	return r.seg.configRead(ctx)
}

func (r *recording) threadID(alias string) string {
	if alias == "" {
		return r.active
	}
	return r.threads[alias]
}

func (r *recording) defaultThreadName() string {
	return "Replay fixture: " + r.name
}

func (r *recording) startThread(ctx context.Context, run runDef) error {
	params := map[string]any{"cwd": r.workspace}
	if r.promptMode() {
		policy := promptModePolicies(r.cfg.RuntimeMode)
		params["sandbox"] = policy.sandboxMode
		params["approvalPolicy"] = policy.approval
		if cfg := r.threadConfig(nil); len(cfg) > 0 {
			params["config"] = cfg
		}
	} else {
		params["config"] = r.threadConfig(run.threadConfig)
	}
	if r.cfg.Model != "" {
		params["model"] = r.cfg.Model
	}
	var resp struct {
		Model  string `json:"model"`
		Thread struct {
			ID         string `json:"id"`
			CliVersion string `json:"cliVersion"`
		} `json:"thread"`
	}
	if err := r.seg.request(ctx, "thread/start", params, &resp); err != nil {
		return err
	}
	if resp.Thread.ID == "" {
		return errors.New("thread/start returned no thread id")
	}
	r.noteVersion(resp.Thread.CliVersion, "")
	if r.model == "" {
		r.model = firstNonEmpty(resp.Model, r.cfg.Model)
	}
	r.active = resp.Thread.ID
	r.threads["source"] = resp.Thread.ID
	if !r.promptMode() {
		r.names[resp.Thread.ID] = firstNonEmpty(run.threadName, r.defaultThreadName())
	}
	return nil
}

// readThread loads a thread's metadata into the current app-server. A fresh
// process knows nothing about a thread until the thread is read or resumed.
func (r *recording) readThread(ctx context.Context, threadID string) error {
	if !r.seg.read[threadID] {
		if err := r.seg.request(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": false}, nil); err != nil {
			return err
		}
		r.seg.read[threadID] = true
	}
	return r.configRead(ctx)
}

// ensureNamed gives a thread its fixture name before its first turn in the
// current app-server process. A fresh process has not loaded the thread, so a
// resumed thread is named again.
func (r *recording) ensureNamed(ctx context.Context, threadID string) error {
	if r.seg.named[threadID] {
		return nil
	}
	name := r.names[threadID]
	if name == "" {
		name = r.defaultThreadName()
	}
	if err := r.seg.request(ctx, "thread/name/set", map[string]any{"name": name, "threadId": threadID}, nil); err != nil {
		return err
	}
	r.seg.named[threadID] = true
	return nil
}

func textInput(text string) []map[string]any {
	return []map[string]any{{"type": "text", "text": text}}
}

func (r *recording) turnParams(threadID string, st step, run runDef) map[string]any {
	if r.promptMode() {
		policy := promptModePolicies(r.cfg.RuntimeMode)
		params := map[string]any{
			"threadId":       threadID,
			"cwd":            r.workspace,
			"approvalPolicy": policy.approval,
			"sandboxPolicy":  policy.sandbox,
			"input":          textInput(st.prompt),
		}
		if r.cfg.Model != "" {
			params["model"] = r.cfg.Model
		}
		if r.cfg.Effort != "" {
			params["effort"] = r.cfg.Effort
		}
		return params
	}
	policy := defaultTurnPolicy.merge(run.policy).merge(st.policy)
	mode := "default"
	settings := make(map[string]any, 1)
	if r.model != "" {
		settings["model"] = r.model
	}
	if run.planMode {
		mode = "plan"
	}
	params := map[string]any{
		"approvalPolicy":    policy.approval,
		"sandboxPolicy":     policy.sandbox,
		"cwd":               r.workspace,
		"summary":           "auto",
		"approvalsReviewer": "user",
		"collaborationMode": map[string]any{"mode": mode, "settings": settings},
		"input":             textInput(st.prompt),
		"threadId":          threadID,
	}
	if r.model != "" {
		params["model"] = r.model
	}
	return params
}

// runTurn starts one turn and acts at the moment its step requires.
func (r *recording) runTurn(ctx context.Context, threadID string, st step, run runDef) error {
	if threadID == "" {
		return fmt.Errorf("unknown thread %q", st.thread)
	}
	if !r.promptMode() {
		if err := r.ensureNamed(ctx, threadID); err != nil {
			return err
		}
	}
	if err := r.configRead(ctx); err != nil {
		return err
	}
	turnCtx, cancel := context.WithTimeout(ctx, r.cfg.TurnTimeout)
	defer cancel()
	s := r.seg
	if st.kind == stepSteeredTurn {
		s.holdApprovals()
	}
	var resp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := s.request(turnCtx, "turn/start", r.turnParams(threadID, st, run), &resp); err != nil {
		return err
	}
	turnID := resp.Turn.ID
	watch := s.watch(turnID)
	if err := watch.awaitStarted(turnCtx); err != nil {
		return fmt.Errorf("turn/start: %w", err)
	}

	switch st.kind {
	case stepSteeredTurn:
		if err := s.request(turnCtx, "turn/steer", map[string]any{
			"expectedTurnId": turnID,
			"input":          textInput(st.steer),
			"threadId":       threadID,
		}, nil); err != nil {
			return err
		}
		s.releaseApprovals()
	case stepInterruptedTurn:
		if st.interruptAfterCommand {
			if err := watch.awaitCommand(turnCtx); err != nil {
				return fmt.Errorf("turn never started a command: %w", err)
			}
		} else if err := sleepContext(turnCtx, time.Duration(st.interruptAfterMs)*time.Millisecond); err != nil {
			return err
		}
		if watch.isCompleted() {
			return errors.New("turn finished before it could be interrupted")
		}
		if err := s.request(turnCtx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID}, nil); err != nil {
			return err
		}
		// The mid-tool variants also release the running command, as the T3
		// recorder does. The plain interrupt scenario stops at turn/interrupt.
		if st.interruptAfterCommand {
			for _, processID := range watch.runningProcesses() {
				if err := s.request(turnCtx, "thread/backgroundTerminals/terminate", map[string]any{
					"threadId":  threadID,
					"processId": processID,
				}, nil); err != nil {
					return err
				}
			}
		}
	}

	if err := watch.awaitCompleted(turnCtx); err != nil {
		if turnCtx.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("turn did not complete within %s: %w", r.cfg.TurnTimeout, turnCtx.Err())
		}
		return fmt.Errorf("turn did not complete: %w", err)
	}
	r.turnIDs[threadID] = append(r.turnIDs[threadID], turnID)
	return nil
}

// rollback removes the newest numTurns turns of a thread. The boundary is the
// numTurns-th newest turn the server lists, which must be a turn this
// recorder started.
func (r *recording) rollback(ctx context.Context, threadID string, numTurns int) error {
	s := r.seg
	if !s.read[threadID] {
		if err := s.request(ctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": false}, nil); err != nil {
			return err
		}
		s.read[threadID] = true
	}
	var page struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := s.request(ctx, "thread/turns/list", map[string]any{
		"cursor":        nil,
		"threadId":      threadID,
		"limit":         numTurns,
		"sortDirection": "desc",
		"itemsView":     "summary",
	}, &page); err != nil {
		return err
	}
	if len(page.Data) < numTurns {
		return fmt.Errorf("thread lists %d turns, cannot roll back %d", len(page.Data), numTurns)
	}
	beforeTurnID := page.Data[numTurns-1].ID
	if known := r.turnIDs[threadID]; len(known) >= numTurns && beforeTurnID != known[len(known)-numTurns] {
		return errors.New("the newest turns of the thread are not the turns this recorder started")
	}
	if err := s.request(ctx, "thread/revert", map[string]any{"threadId": threadID, "beforeTurnId": beforeTurnID}, nil); err != nil {
		return err
	}
	if remaining := len(r.turnIDs[threadID]) - numTurns; remaining > 0 {
		r.turnIDs[threadID] = r.turnIDs[threadID][:remaining]
	} else {
		r.turnIDs[threadID] = nil
	}
	return r.configRead(ctx)
}

// fork branches a thread at its newest turn, or at an older one when the step
// asks for a prior turn.
func (r *recording) fork(ctx context.Context, st step) error {
	source := r.threadID(st.forkFrom)
	if source == "" {
		return fmt.Errorf("unknown thread %q", st.forkFrom)
	}
	if err := r.configRead(ctx); err != nil {
		return err
	}
	params := map[string]any{
		"threadId":     source,
		"excludeTurns": true,
		"cwd":          r.workspace,
		"config":       r.threadConfig(nil),
	}
	if r.model != "" {
		params["model"] = r.model
	}
	if ids := r.turnIDs[source]; len(ids) > st.priorTurns {
		params["lastTurnId"] = ids[len(ids)-1-st.priorTurns]
	}
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := r.seg.request(ctx, "thread/fork", params, &resp); err != nil {
		return err
	}
	if resp.Thread.ID == "" {
		return errors.New("thread/fork returned no thread id")
	}
	r.active = resp.Thread.ID
	if st.forkAs != "" {
		r.threads[st.forkAs] = resp.Thread.ID
	}
	r.names[resp.Thread.ID] = firstNonEmpty(st.forkName, r.defaultThreadName())
	return nil
}

// resume loads the active thread into the current app-server.
func (r *recording) resume(ctx context.Context) error {
	threadID := r.active
	params := map[string]any{
		"threadId":     threadID,
		"excludeTurns": true,
		"cwd":          r.workspace,
		"config":       r.threadConfig(nil),
	}
	if r.model != "" {
		params["model"] = r.model
	}
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := r.seg.request(ctx, "thread/resume", params, &resp); err != nil {
		return err
	}
	if resp.Thread.ID != threadID {
		return fmt.Errorf("thread/resume returned thread %q, expected %q", resp.Thread.ID, threadID)
	}
	if r.names[threadID] == "" {
		r.names[threadID] = r.defaultThreadName()
	}
	return nil
}

func (r *recording) openSegment(ctx context.Context) error {
	s, err := startSegment(ctx, r)
	if err != nil {
		return err
	}
	r.seg = s
	return nil
}

// exitSegment ends the app-server the way a client disconnect does and records
// the runtime_exit step that splits replay segments.
func (r *recording) exitSegment() error {
	s := r.seg
	r.seg = nil
	if err := s.exit(); err != nil {
		_ = s.abort()
		return err
	}
	r.tap.appendStep(replay.StepEntry{Type: replay.StepRuntimeExit, Status: "success"})
	return nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// promptModePolicy is the sandbox and approval policy that -runtime-mode
// selects for thread/start and turn/start in prompt mode.
type promptModePolicy struct {
	sandboxMode string
	sandbox     json.RawMessage
	approval    string
}

// promptModePolicies maps -runtime-mode to the wire values prompt mode sends.
func promptModePolicies(mode string) promptModePolicy {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "approval-required", "supervised":
		return promptModePolicy{
			sandboxMode: string(protocol.SandboxModeWorkspaceWrite),
			sandbox:     json.RawMessage(`{"type":"workspaceWrite"}`),
			approval:    "on-request",
		}
	case "read-only":
		return promptModePolicy{
			sandboxMode: string(protocol.SandboxModeReadOnly),
			sandbox:     json.RawMessage(`{"type":"readOnly"}`),
			approval:    "on-request",
		}
	default:
		return promptModePolicy{
			sandboxMode: string(protocol.SandboxModeDangerFullAccess),
			sandbox:     json.RawMessage(`{"type":"dangerFullAccess"}`),
			approval:    "never",
		}
	}
}
