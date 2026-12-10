//go:build !ios && !android

// Command record-codex-replay records live Codex CLI app-server traffic into
// NDJSON transcripts (`codex_transcript.ndjson`) compatible with `appserver/replay`.
//
// Scenario mode mirrors the T3 recorder: a scenario is a table of scripted steps
// (turns, steering, interrupts, rollbacks, forks, and app-server restarts) sent
// through the SDK client while a tap records every frame in causal order.
// A name that is not in the scenario table runs in prompt mode, which sends
// free-form prompts on one thread.
//
// Usage (manual only; `go test` never runs it against a live CLI):
//
//	go run ./script/record-codex-replay -list
//	go run ./script/record-codex-replay -scenario simple -out-dir /tmp/fixtures -codex-home /tmp/codex-home
//	go run ./script/record-codex-replay -scenario all -out-dir /tmp/fixtures -keep-going
//	go run ./script/record-codex-replay -scenario scratch -prompt "Reply ok" -out scratch.ndjson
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
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

// forbiddenValuesEnv carries newline-separated values that must never reach a
// transcript, such as provider tokens. The recorder reads it once, and the
// app-server environment never contains it.
const forbiddenValuesEnv = "KONG_RECORD_FORBIDDEN_VALUES"

// transcriptSource identifies this recorder in the transcript header.
const transcriptSource = "record-codex-replay"

type multiStringFlag []string

func (m *multiStringFlag) String() string { return strings.Join(*m, "; ") }
func (m *multiStringFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

type recordConfig struct {
	CodexBin    string
	Scenarios   multiStringFlag
	OutPath     string
	OutDir      string
	Cwd         string
	CodexHome   string
	Prompts     multiStringFlag
	Model       string
	Effort      string
	RuntimeMode string
	KeepEnv     multiStringFlag
	Redact      bool
	Verify      bool
	KeepGoing   bool
	List        bool
	Timeout     time.Duration
	TurnTimeout time.Duration
	Forbidden   []string
}

func main() {
	if err := runMain(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func runMain(args []string, stdout, stderr io.Writer) error {
	cfg, err := parseFlags(args, stderr)
	if err != nil {
		return err
	}
	if cfg.List {
		for _, sc := range scenarioTable() {
			fmt.Fprintln(stdout, sc.name)
		}
		return nil
	}
	names, err := resolveScenarioNames(cfg.Scenarios)
	if err != nil {
		return err
	}
	if cfg.OutPath != "" && len(names) != 1 {
		return errors.New("-out accepts exactly one scenario; use -out-dir for several")
	}
	if cfg.CodexBin == "" {
		found, err := exec.LookPath("codex")
		if err != nil {
			return fmt.Errorf("codex CLI not found in PATH: %w", err)
		}
		cfg.CodexBin = found
	}
	codexHome, err := resolveCodexHome(cfg.CodexHome)
	if err != nil {
		return err
	}
	cfg.CodexHome = codexHome
	cfg.Forbidden = forbiddenValues()
	for _, name := range cfg.KeepEnv {
		switch name {
		case "HOME", "CODEX_HOME":
			return fmt.Errorf("-keep-env %s: the recorder sets it for every recording", name)
		}
		// A credential the app-server is given must not come back as output.
		if credentialName.MatchString(name) {
			if value := os.Getenv(name); value != "" {
				cfg.Forbidden = append(cfg.Forbidden, value)
			}
		}
	}
	if err := checkInheritedEnv(cfg.KeepEnv, newHomeScope(codexHome)); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()

	var failed []string
	for _, name := range names {
		if err := recordAndWrite(ctx, cfg, name, stderr); err != nil {
			if !cfg.KeepGoing || len(names) == 1 {
				return fmt.Errorf("%s: %w", name, err)
			}
			fmt.Fprintf(stderr, "FAIL %s: %v\n", name, err)
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed scenarios: %s", strings.Join(failed, ", "))
	}
	return nil
}

func parseFlags(args []string, stderr io.Writer) (recordConfig, error) {
	var cfg recordConfig
	fs := flag.NewFlagSet("record-codex-replay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.CodexBin, "codex-bin", "", "Path to codex CLI binary (defaults to PATH lookup)")
	fs.Var(&cfg.Scenarios, "scenario", "Scenario name, comma-separated names, or all (repeatable). Any other name runs in prompt mode")
	fs.StringVar(&cfg.OutPath, "out", "", "Output codex_transcript.ndjson path (exactly one scenario)")
	fs.StringVar(&cfg.OutDir, "out-dir", "", "Directory that receives <scenario>/codex_transcript.ndjson per scenario")
	fs.StringVar(&cfg.Cwd, "cwd", "", "Workspace passed to Codex (defaults to a fresh temporary directory per recording)")
	fs.StringVar(&cfg.CodexHome, "codex-home", "", "Isolated CODEX_HOME for the recorded app-server (defaults to $CODEX_HOME)")
	fs.Var(&cfg.Prompts, "prompt", "Prompt to send in prompt mode (repeatable for sequential turns)")
	fs.StringVar(&cfg.Model, "model", "", "Model for thread/start and turn/start (defaults to the app-server's configured model)")
	fs.StringVar(&cfg.Effort, "effort", "", "Optional reasoning effort written to the thread config")
	fs.StringVar(&cfg.RuntimeMode, "runtime-mode", "full-access", "Prompt mode policy (full-access|approval-required|supervised|read-only)")
	fs.Var(&cfg.KeepEnv, "keep-env", "Environment variable the recorded app-server inherits in addition to PATH, TMPDIR, and the locale (repeatable). The value of one that carries a credential is refused in every recording")
	fs.BoolVar(&cfg.Redact, "redact-workspace", true, "Redact local paths, host identifiers, and forbidden values before writing")
	fs.BoolVar(&cfg.Verify, "verify", true, "Replay each recording offline and check its scenario invariants before reporting success")
	fs.BoolVar(&cfg.KeepGoing, "keep-going", false, "Continue with the remaining scenarios when one fails")
	fs.BoolVar(&cfg.List, "list", false, "Print scenario names and exit")
	fs.DurationVar(&cfg.Timeout, "timeout", 30*time.Minute, "Overall recording timeout")
	fs.DurationVar(&cfg.TurnTimeout, "turn-timeout", 3*time.Minute, "Per-turn timeout")

	if err := fs.Parse(args); err != nil {
		return recordConfig{}, err
	}
	if cfg.OutPath == "" && cfg.OutDir == "" {
		return recordConfig{}, errors.New("-out or -out-dir is required")
	}
	if len(cfg.Prompts) == 0 {
		cfg.Prompts = multiStringFlag{"Reply with exactly: ok"}
	}
	return cfg, nil
}

// dailyCodexHome is the directory the Codex CLI uses when nothing overrides it.
func dailyCodexHome() string {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(userHome, ".codex")
}

// resolveCodexHome refuses the daily Codex home, however it was named:
// recording against it would write sessions into the user's real history and
// copy their MCP servers, skills, and provider credentials into the fixture.
func resolveCodexHome(flagValue string) (string, error) {
	home := strings.TrimSpace(flagValue)
	if home == "" {
		home = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if home == "" {
		return "", errors.New("refusing to record against the default Codex home; pass -codex-home with an isolated directory")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf("resolve Codex home: %w", err)
	}
	if samePath(abs, dailyCodexHome()) {
		return "", fmt.Errorf("refusing to record against the daily Codex home %s; pass -codex-home with an isolated directory", abs)
	}
	return abs, nil
}

// samePath reports whether two paths name the same directory, following
// symlinks when the path exists.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	realA, errA := filepath.EvalSymlinks(a)
	realB, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && realA == realB
}

func forbiddenValues() []string {
	var values []string
	for _, v := range strings.Split(os.Getenv(forbiddenValuesEnv), "\n") {
		if v = strings.TrimSpace(v); v != "" {
			values = append(values, v)
		}
	}
	return values
}

// resolveScenarioNames expands the requested names in table order so "all"
// records deterministically. Unknown names select prompt mode.
func resolveScenarioNames(values []string) ([]string, error) {
	if len(values) == 0 {
		return []string{"simple"}, nil
	}
	var requested []string
	seen := make(map[string]bool)
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			requested = append(requested, name)
		}
	}
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			if name := strings.TrimSpace(part); name != "" {
				add(name)
			}
		}
	}
	if seen["all"] {
		requested = requested[:0]
		for _, sc := range scenarioTable() {
			add(sc.name)
		}
	}
	return requested, nil
}

func recordAndWrite(ctx context.Context, cfg recordConfig, name string, stderr io.Writer) error {
	outPath := cfg.OutPath
	if outPath == "" {
		outPath = filepath.Join(cfg.OutDir, name, "codex_transcript.ndjson")
	}
	rec, err := newRecording(cfg, name, findScenario(name))
	if err != nil {
		return err
	}
	defer rec.cleanup()

	tr, err := rec.record(ctx)
	if err != nil {
		return err
	}
	if err := writeTranscript(outPath, tr); err != nil {
		return err
	}
	if cfg.Verify {
		if err := verifyTranscript(tr, rec.sc); err != nil {
			return fmt.Errorf("wrote %s, but it failed verification: %w", outPath, err)
		}
	}
	fmt.Fprintf(stderr, "ok %s -> %s (%d steps)\n", name, outPath, len(tr.Steps))
	return nil
}

func writeTranscript(outPath string, tr *replay.Transcript) error {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		return fmt.Errorf("create output file %s: %w", outPath, err)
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

// verifyTranscript replays a finished recording offline through the SDK. Any
// frame the SDK cannot decode, and any scenario behavior the model did not
// reproduce, fails here instead of in the repository test suite.
func verifyTranscript(tr *replay.Transcript, sc *scenario) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	summary, err := replay.ReplayTranscript(ctx, tr)
	if err != nil {
		return fmt.Errorf("offline replay: %w", err)
	}
	if sc != nil {
		if err := replay.VerifyScenario(sc.name, summary); err != nil {
			return fmt.Errorf("scenario invariant: %w", err)
		}
	}
	return nil
}

// transcriptTap records every frame in causal order: a frame is appended before
// it is forwarded, so client requests, server notifications, and replies keep
// the order the two processes observed.
type transcriptTap struct {
	mu           sync.Mutex
	steps        []replay.StepEntry
	clientReqs   map[string]string // request id -> method, awaiting a server reply
	serverReqs   map[string]string // request id -> method, awaiting our reply
	errorReplies []string          // server requests that the SDK answered with an error
}

func (t *transcriptTap) appendStep(step replay.StepEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.clientReqs == nil {
		t.clientReqs = make(map[string]string)
		t.serverReqs = make(map[string]string)
	}
	step.Label = t.resolveLabelLocked(step)
	t.steps = append(t.steps, step)
}

func (t *transcriptTap) snapshot() []replay.StepEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]replay.StepEntry(nil), t.steps...)
}

func (t *transcriptTap) failedReplies() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.errorReplies...)
}

// resolveLabelLocked names each frame after its JSON-RPC method. Replies take
// the method of the request they answer, as the T3 transcripts do.
func (t *transcriptTap) resolveLabelLocked(step replay.StepEntry) string {
	var head struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
	}
	if json.Unmarshal(step.Frame, &head) != nil {
		return ""
	}
	idKey := strings.TrimSpace(string(head.ID))
	hasID := idKey != "" && idKey != "null"
	if head.Method != "" {
		if hasID {
			if step.Type == replay.StepEmitInbound {
				t.serverReqs[idKey] = head.Method
			} else {
				t.clientReqs[idKey] = head.Method
			}
		}
		return head.Method
	}
	if !hasID {
		return ""
	}
	if step.Type == replay.StepEmitInbound {
		if method, ok := t.clientReqs[idKey]; ok {
			delete(t.clientReqs, idKey)
			return method
		}
		return "rpc response"
	}
	method, ok := t.serverReqs[idKey]
	if !ok {
		return "approval response"
	}
	delete(t.serverReqs, idKey)
	if isJSONRPCError(step.Frame) {
		t.errorReplies = append(t.errorReplies, method)
	}
	return method
}

func isJSONRPCError(frame json.RawMessage) bool {
	var reply struct {
		Error json.RawMessage `json:"error"`
	}
	return json.Unmarshal(frame, &reply) == nil && len(reply.Error) > 0 && string(reply.Error) != "null"
}

func pumpNDJSON(r io.Reader, w io.Writer, kind replay.StepKind, tap *transcriptTap) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			frame := make([]byte, len(trimmed))
			copy(frame, trimmed)
			tap.appendStep(replay.StepEntry{Type: kind, Frame: frame})
			if _, wErr := w.Write(append(frame, '\n')); wErr != nil {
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

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.limit {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-t.limit:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// inheritedEnvNames lists the environment variables the recorded app-server
// inherits from the recorder. A login shell exports dozens of variables that
// name the home directory, such as GOPATH, NVM_DIR, or OLDPWD, and a model that
// prints its environment would copy them into the recording. Everything else
// stays with the recorder unless -keep-env names it.
var inheritedEnvNames = []string{"PATH", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE"}

// childEnv builds the environment of the recorded app-server: the inherited
// variables that are set, the variables -keep-env names, the isolated Codex
// home, and an empty home directory in place of the user's own, so nothing
// under that one is there to be read.
func childEnv(codexHome, home string, keep multiStringFlag) []string {
	out := make([]string, 0, len(inheritedEnvNames)+len(keep)+2)
	seen := make(map[string]bool, len(inheritedEnvNames)+len(keep))
	for _, name := range slices.Concat(inheritedEnvNames, []string(keep)) {
		switch name {
		case "HOME", "CODEX_HOME":
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if value := os.Getenv(name); value != "" {
			out = append(out, name+"="+value)
		}
	}
	return append(out, "CODEX_HOME="+codexHome, "HOME="+home)
}

// checkInheritedEnv refuses an inherited variable that names the home
// directory before anything is recorded. Redaction hides a path, but a tool
// prints it again at any time, such as which printing an entry of PATH.
func checkInheritedEnv(keep multiStringFlag, scope homeScope) error {
	for _, name := range slices.Concat(inheritedEnvNames, []string(keep)) {
		if value := os.Getenv(name); value != "" && scope.namesHome(value) {
			return fmt.Errorf("%s names the home directory of this machine; start the recorder with it set outside that directory", name)
		}
	}
	return nil
}

// credentialName matches the names of environment variables that carry a
// credential, such as OPENAI_API_KEY or ANTHROPIC_AUTH_TOKEN. The value of
// one that -keep-env passes is refused in every recording, because a model
// that prints its environment would copy it.
var credentialName = regexp.MustCompile(`(?i)(KEY|TOKEN|SECRET|PASSW|CREDENTIAL|COOKIE|AUTH)`)

// homeScope is the home directory of the recording machine and the
// directories under it that a recording is allowed to name.
type homeScope struct {
	homes   []string
	allowed []string
}

func newHomeScope(allowedUnderHome ...string) homeScope {
	home, _ := os.UserHomeDir()
	var scope homeScope
	scope.homes = pathSpellings(home)
	for _, dir := range allowedUnderHome {
		for _, spelling := range pathSpellings(dir) {
			if strings.HasPrefix(spelling, home+string(filepath.Separator)) {
				scope.allowed = append(scope.allowed, spelling)
			}
		}
	}
	return scope
}

// pathSpellings lists a directory and, when it is a symlink, where it leads.
func pathSpellings(dir string) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	out := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		out = append(out, real)
	}
	return out
}

// reference reports the first place a recording names the home directory of
// this machine outside the allowed directories. Redaction hides such a path,
// but not the file contents the model read there, so the recording is refused.
// It returns the transcript line number and the field that carries the path.
func (s homeScope) reference(tr *replay.Transcript) (int, string, bool) {
	fields := []json.RawMessage{tr.Start.Metadata}
	for _, st := range tr.Steps {
		fields = append(fields, st.Frame)
	}
	for i, field := range fields {
		if len(field) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(field))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) != nil {
			continue
		}
		if result, ok := v.(map[string]any)["result"].(map[string]any); ok {
			// The app-server's own configuration names local files by design,
			// such as a model catalog. Redaction removes the provider part of
			// it, and no model read is behind it.
			_, hasConfig := result["config"].(map[string]any)
			_, hasOrigins := result["origins"].(map[string]any)
			if hasConfig && hasOrigins {
				delete(result, "config")
				delete(result, "origins")
			}
		}
		if at, found := namesHomeOutside(v, "", s); found {
			// The header is the first line of the transcript file.
			return i + 1, at, true
		}
	}
	return 0, "", false
}

func namesHomeOutside(node any, at string, s homeScope) (string, bool) {
	switch typed := node.(type) {
	case map[string]any:
		for key, child := range typed {
			if found, hit := namesHomeOutside(child, at+"."+key, s); hit {
				return found, true
			}
		}
	case []any:
		for _, child := range typed {
			if found, hit := namesHomeOutside(child, at, s); hit {
				return found, true
			}
		}
	case string:
		if s.namesHome(typed) {
			return strings.TrimPrefix(at, "."), true
		}
	}
	return "", false
}

// namesHome reports whether text contains the home directory as a whole path,
// or a path under it other than an allowed one.
func (s homeScope) namesHome(text string) bool {
	for _, home := range s.homes {
		forNext := 0
		for {
			at := strings.Index(text[forNext:], home)
			if at < 0 {
				break
			}
			at += forNext
			rest := text[at+len(home):]
			if rest != "" && rest[0] != filepath.Separator {
				forNext = at + len(home)
				continue
			}
			if !s.allowedAt(text[at:]) {
				return true
			}
			forNext = at + len(home)
		}
	}
	return false
}

// allowedAt reports whether the path that starts at the home directory is an
// allowed directory or something inside one.
func (s homeScope) allowedAt(path string) bool {
	for _, dir := range s.allowed {
		if strings.HasPrefix(path, dir) {
			rest := path[len(dir):]
			if rest == "" || rest[0] == filepath.Separator {
				return true
			}
		}
	}
	return false
}

// leakNeedles lists values that must not survive into a written recording.
// Secrets are refused in every mode. Local paths and user names are expected
// in the raw traffic and must be gone once redaction has run.
type leakNeedles struct {
	secrets  []string
	locals   []string
	pattern  *regexp.Regexp
	username string
}

func collectLeakNeedles(cfg recordConfig, workspace string, localDirs ...string) leakNeedles {
	homeDir, _ := os.UserHomeDir()
	username := ""
	if curUser, err := user.Current(); err == nil {
		username = curUser.Username
	}
	var needles leakNeedles
	addPath := func(p string) {
		if p = strings.TrimSpace(p); p == "" {
			return
		}
		needles.locals = append(needles.locals, p)
		real, err := filepath.EvalSymlinks(p)
		if err != nil || real == p {
			return
		}
		needles.locals = append(needles.locals, real)
		// When only the tail of a symlinked path is rewritten, the prefix that
		// exists only in the resolved path stays behind.
		if extra := symlinkOnlyPrefix(p, real); extra != "" {
			needles.locals = append(needles.locals, extra)
		}
	}
	addPath(workspace)
	addPath(homeDir)
	addPath(cfg.CodexHome)
	for _, dir := range localDirs {
		addPath(dir)
	}
	for _, v := range cfg.Forbidden {
		if v != "" {
			needles.secrets = append(needles.secrets, v)
		}
	}
	if len(username) >= 3 && username != "replay-user" {
		needles.locals = append(needles.locals, "/Users/"+username, "/home/"+username)
		needles.username = username
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		// An escaped newline is two characters in the serialized frame, so it
		// has to count as a word boundary for a host name that starts a line.
		needles.pattern = regexp.MustCompile(`(^|[^A-Za-z0-9_-]|\\[nrt])` + regexp.QuoteMeta(host) + `($|[^A-Za-z0-9_-])`)
	}
	return needles
}

// symlinkOnlyPrefix returns the leading part of resolved that path lacks,
// such as "/private/" when /tmp/x resolves to /private/tmp/x. It reports ""
// when resolved does not end with path.
func symlinkOnlyPrefix(path, resolved string) string {
	if len(resolved) <= len(path) || !strings.HasSuffix(resolved, path) {
		return ""
	}
	return strings.TrimSuffix(resolved[:len(resolved)-len(path)], "/") + "/"
}

// searchableText returns text with the HTML escapes json.Marshal adds, so a
// value that contains one of those characters is still found by substring.
func searchableText(text string) string {
	text = strings.ReplaceAll(text, `\u003c`, "<")
	text = strings.ReplaceAll(text, `\u003e`, ">")
	return strings.ReplaceAll(text, `\u0026`, "&")
}

// containsSecret reports whether serialized transcript text carries a value
// from KONG_RECORD_FORBIDDEN_VALUES.
func (n leakNeedles) containsSecret(text string) bool {
	text = searchableText(text)
	for _, v := range n.secrets {
		if strings.Contains(text, v) {
			return true
		}
	}
	return false
}

// containsLocal reports whether serialized transcript text still exposes a
// local path, a user name, or the host name.
func (n leakNeedles) containsLocal(text string) bool {
	text = searchableText(text)
	for _, v := range n.locals {
		if v != "" && strings.Contains(text, v) {
			return true
		}
	}
	if n.containsUserName(text) {
		return true
	}
	return n.pattern != nil && n.pattern.MatchString(text)
}

// describeLocal names the kind of value that leaked, never the value itself.
func (n leakNeedles) describeLocal(text string) string {
	text = searchableText(text)
	for _, v := range n.locals {
		if v != "" && strings.Contains(text, v) {
			return fmt.Sprintf("a local path or user name of %d characters", len(v))
		}
	}
	if n.containsUserName(text) {
		return "the user name"
	}
	return "the host name"
}

// containsUserName reports whether the serialized frames still carry the bare
// account name, which command output such as ls -l prints without its path.
func (n leakNeedles) containsUserName(text string) bool {
	if n.username == "" {
		return false
	}
	for line := range strings.SplitSeq(text, "\n") {
		if replay.ExposesUserName([]byte(line), n.username) {
			return true
		}
	}
	return false
}

func initializeParams(promptMode bool) *appserver.InitializeParams {
	if promptMode {
		return &appserver.InitializeParams{
			ClientInfo: protocol.ClientInfo{Name: "kong-record-codex-replay", Version: "1.0.0"},
		}
	}
	// Same handshake as the Kong driver, so recorded sessions match production traffic.
	return &appserver.InitializeParams{
		ClientInfo: protocol.ClientInfo{Name: "kong", Title: protocol.Ptr("Kong"), Version: transcriptSource},
		Capabilities: &protocol.InitializeCapabilities{
			ExperimentalAPI:           true,
			OptOutNotificationMethods: []string{protocol.NotifyTurnDiffUpdated},
		},
	}
}
