//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

func TestRecordCodexReplayOffline(t *testing.T) {
	if os.Getenv(fakeCodexChildEnv) == "1" {
		runFakeCodexChild()
		return
	}

	// The recorder refuses an inherited PATH or TMPDIR under the home
	// directory, and both depend on the shell that runs the tests.
	t.Setenv("PATH", testPath)
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("KONG_SERVER_SOCK", "/tmp/leaked.sock")
	t.Setenv("KONG_SERVER", "127.0.0.1:9999")
	t.Setenv("KONG_STATE_DIR", "/tmp/leaked-state")

	t.Run("prompt mode is recorded and redacted", testPromptModeRecording)
	t.Run("scenario mode mirrors the fixture request sequence", testScenarioModeRecording)
	t.Run("a forbidden value stops the recording", testForbiddenValueRefusal)
	t.Run("leak needles match escaped and partially redacted values", testLeakNeedles)
	t.Run("the recorded app-server inherits a fixed environment", testChildEnvironment)
	t.Run("an inherited variable under the home directory is refused", testInheritedEnvRefusal)
	t.Run("a recording that read the home directory is refused", testHomeScopeReference)
	t.Run("the daily Codex home is refused", testDailyCodexHomeRefusal)
	t.Run("scenario names resolve in table order", testResolveScenarioNames)
	t.Run("scenario table is valid", func(t *testing.T) {
		if err := validateScenarioTable(); err != nil {
			t.Fatalf("validateScenarioTable: %v", err)
		}
	})
	t.Run("the injected model reroute reaches the SDK", testModelRerouteInjection)
	t.Run("prompts match the checked-in fixtures", testScenarioPromptsMatchFixtures)
}

// testPath is a PATH with no directory under the home directory.
const testPath = "/usr/bin:/bin"

// testModelRerouteInjection replays the injected notification the way the SDK
// sees it. protocol.Notification marshals an empty jsonrpc member, and the
// transport silently drops such a notification, so a correct-looking frame
// can go unnoticed without this check.
func testModelRerouteInjection(t *testing.T) {
	tr := loadTranscript(t, filepath.Join("..", "..", "third_party", "codex-sdk-go",
		"appserver", "testdata", "replay", "multi_turn", "codex_transcript.ndjson"))
	tr.Start.Scenario = "codex_model_reroute"
	if err := injectModelReroute(tr, &recording{model: "fixture-source-model"}); err != nil {
		t.Fatalf("injectModelReroute: %v", err)
	}

	at := slices.IndexFunc(tr.Steps, func(st replay.StepEntry) bool {
		return st.Type == replay.StepEmitInbound && st.FrameMethod() == "model/rerouted"
	})
	if at < 1 || tr.Steps[at-1].FrameMethod() != "turn/started" {
		t.Fatalf("expected the reroute right after the first turn/started, got index %d", at)
	}
	var frame map[string]json.RawMessage
	if err := json.Unmarshal(tr.Steps[at].Frame, &frame); err != nil {
		t.Fatalf("decode injected frame: %v", err)
	}
	if _, hasVersion := frame["jsonrpc"]; hasVersion {
		t.Fatalf("the injected frame carries a jsonrpc member: %s", tr.Steps[at].Frame)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	summary, err := replay.ReplayTranscript(ctx, tr)
	if err != nil {
		t.Fatalf("ReplayTranscript: %v", err)
	}
	if err := replay.VerifyScenario("codex_model_reroute", summary); err != nil {
		t.Fatalf("VerifyScenario: %v", err)
	}
	if len(summary.ModelReroutes) != 1 || summary.ModelReroutes[0].FromModel != "fixture-source-model" ||
		summary.ModelReroutes[0].ToModel != rerouteTargetModel {
		t.Fatalf("unexpected reroutes: %+v", summary.ModelReroutes)
	}
}

func testPromptModeRecording(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "secret-project-workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "out", "codex_transcript.ndjson")

	err := runMain(append(fakeRecorderArgs(t),
		"-scenario", "offline_approval_check",
		"-codex-home", isolatedCodexHome(t),
		"-cwd", workspace,
		"-runtime-mode", "approval-required",
		"-prompt", "Run echo hi",
		"-out", outPath,
		"-timeout", "20s",
	), io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("runMain: %v", err)
	}

	rawText := readTranscriptText(t, outPath)
	if strings.Contains(rawText, workspace) {
		t.Fatalf("expected workspace path %q to be redacted, got:\n%s", workspace, rawText)
	}
	if !strings.Contains(rawText, "/tmp/codex-replay-offline_approval_check") {
		t.Fatalf("expected canonical redacted workspace marker in transcript, got:\n%s", rawText)
	}

	tr := loadTranscript(t, outPath)
	if methods := outboundLabels(tr); !slices.Equal(methods, []string{
		"initialize", "initialized", "config/read", "thread/start", "turn/start",
		"item/commandExecution/requestApproval",
	}) {
		t.Fatalf("unexpected prompt mode request sequence: %v", methods)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sum, err := replay.ReplayTranscript(ctx, tr)
	if err != nil {
		t.Fatalf("ReplayTranscript: %v", err)
	}
	if sum.ApprovalsHandled != 1 {
		t.Fatalf("expected 1 approval handled during replay, got %d", sum.ApprovalsHandled)
	}
	if len(sum.CompletedTurns) != 1 {
		t.Fatalf("expected 1 completed turn during replay, got %d", len(sum.CompletedTurns))
	}
}

func testScenarioModeRecording(t *testing.T) {
	outDir := t.TempDir()
	err := runMain(append(fakeRecorderArgs(t),
		"-scenario", "simple",
		"-codex-home", isolatedCodexHome(t),
		"-out-dir", outDir,
		"-timeout", "20s",
	), io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("runMain: %v", err)
	}

	tr := loadTranscript(t, filepath.Join(outDir, "simple", "codex_transcript.ndjson"))
	if methods := outboundLabels(tr); !slices.Equal(methods, []string{
		"initialize", "initialized", "config/read", "thread/start",
		"thread/name/set", "config/read", "turn/start",
	}) {
		t.Fatalf("unexpected scenario mode request sequence: %v", methods)
	}
	if last := tr.Steps[len(tr.Steps)-1]; last.Type != replay.StepRuntimeExit || last.Status != "success" {
		t.Fatalf("expected a successful runtime_exit step, got %+v", last)
	}
	if tr.Start.Version != "0.174.0" || tr.Start.Scenario != "simple" {
		t.Fatalf("unexpected header: %+v", tr.Start)
	}
	var metadata struct {
		Source      string `json:"source"`
		Description string `json:"description"`
		Model       string `json:"model"`
	}
	if err := json.Unmarshal(tr.Start.Metadata, &metadata); err != nil {
		t.Fatalf("decode header metadata: %v", err)
	}
	if metadata.Source != transcriptSource || metadata.Description == "" || metadata.Model != "fake-model" {
		t.Fatalf("unexpected header metadata: %+v", metadata)
	}
	for i, st := range tr.Steps {
		if strings.Contains(string(st.Frame), `"threadId":""`) {
			t.Fatalf("step %d carries an empty thread id: %s", i, st.Frame)
		}
	}

	var turnStart struct {
		ThreadID          string          `json:"threadId"`
		ApprovalPolicy    string          `json:"approvalPolicy"`
		ApprovalsReviewer string          `json:"approvalsReviewer"`
		Summary           string          `json:"summary"`
		Cwd               string          `json:"cwd"`
		Model             string          `json:"model"`
		SandboxPolicy     json.RawMessage `json:"sandboxPolicy"`
		CollaborationMode struct {
			Mode     string `json:"mode"`
			Settings struct {
				Model string `json:"model"`
			} `json:"settings"`
		} `json:"collaborationMode"`
		Input []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	var nameSet struct {
		ThreadID string `json:"threadId"`
		Name     string `json:"name"`
	}
	sawTurnStart, sawNameSet := false, false
	for _, st := range tr.Steps {
		if st.Type != replay.StepExpectOutbound {
			continue
		}
		switch st.FrameMethod() {
		case "turn/start":
			if err := json.Unmarshal(st.FrameParams(), &turnStart); err != nil {
				t.Fatalf("decode turn/start params: %v", err)
			}
			sawTurnStart = true
		case "thread/name/set":
			if err := json.Unmarshal(st.FrameParams(), &nameSet); err != nil {
				t.Fatalf("decode thread/name/set params: %v", err)
			}
			sawNameSet = true
		}
	}
	if !sawTurnStart {
		t.Fatal("no turn/start request was recorded")
	}
	if turnStart.ThreadID != fakeThreadID || turnStart.Model != "fake-model" || turnStart.Cwd != "/tmp/codex-replay-simple" {
		t.Fatalf("unexpected turn/start params: %+v", turnStart)
	}
	if turnStart.ApprovalPolicy != "never" || turnStart.ApprovalsReviewer != "user" || turnStart.Summary != "auto" {
		t.Fatalf("expected the default turn policy, got %+v", turnStart)
	}
	if string(turnStart.SandboxPolicy) != `{"type":"dangerFullAccess"}` {
		t.Fatalf("unexpected sandbox policy: %s", turnStart.SandboxPolicy)
	}
	if turnStart.CollaborationMode.Mode != "default" || turnStart.CollaborationMode.Settings.Model != "fake-model" {
		t.Fatalf("unexpected collaboration mode: %+v", turnStart.CollaborationMode)
	}
	if len(turnStart.Input) != 1 || turnStart.Input[0].Type != "text" || turnStart.Input[0].Text != promptSimple {
		t.Fatalf("expected the simple scenario prompt, got %+v", turnStart.Input)
	}
	if !sawNameSet || nameSet.ThreadID != fakeThreadID || nameSet.Name != "Replay fixture: simple" {
		t.Fatalf("unexpected thread/name/set params: %+v (seen=%v)", nameSet, sawNameSet)
	}
}

func testForbiddenValueRefusal(t *testing.T) {
	t.Setenv(fakeCodexLeakEnv, "leak-marker-7f3a")
	t.Setenv(forbiddenValuesEnv, "another-forbidden-value\nleak-marker-7f3a")
	outDir := t.TempDir()

	err := runMain(append(fakeRecorderArgs(t),
		"-scenario", "simple",
		"-codex-home", isolatedCodexHome(t),
		"-out-dir", outDir,
		"-timeout", "20s",
	), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "forbidden value") {
		t.Fatalf("expected the recording to be refused, got %v", err)
	}
	_, statErr := os.Stat(filepath.Join(outDir, "simple", "codex_transcript.ndjson"))
	if !os.IsNotExist(statErr) {
		t.Fatalf("expected no transcript to be written, stat error: %v", statErr)
	}
}

func testLeakNeedles(t *testing.T) {
	escaped := leakNeedles{secrets: []string{"a<b>c&d"}}
	if !escaped.containsSecret(`{"text":"a\u003cb\u003ec\u0026d"}`) {
		t.Fatal("a value is still a leak after json.Marshal escapes <, >, and &")
	}
	if escaped.containsSecret(`{"text":"a\u003cb\u003ec"}`) {
		t.Fatal("a part of a value is not the value")
	}
	if escaped.containsLocal(`{"text":"anything"}`) {
		t.Fatal("no local value was configured")
	}

	if got := symlinkOnlyPrefix("/tmp/record", "/private/tmp/record"); got != "/private/" {
		t.Fatalf("expected /private/ as the symlink-only prefix, got %q", got)
	}
	for _, pair := range [][2]string{
		{"/tmp/record", "/tmp/record"},
		{"/tmp/record", "/private/tmp/other"},
		{"/long/path", "/short"},
	} {
		if got := symlinkOnlyPrefix(pair[0], pair[1]); got != "" {
			t.Fatalf("symlinkOnlyPrefix(%q, %q) = %q, want empty", pair[0], pair[1], got)
		}
	}

	workspace := t.TempDir()
	needles := collectLeakNeedles(recordConfig{}, workspace)
	if !needles.containsLocal("cwd = " + workspace) {
		t.Fatalf("expected the workspace %s to be a leak", workspace)
	}
	if needles.describeLocal("cwd = "+workspace) == "the host name" {
		t.Fatal("expected the description to name a local path")
	}
	if !needles.containsLocal("host = " + hostName(t)) {
		t.Fatal("expected the host name to be a leak")
	}
	if needles.containsLocal(`{"cwd":"/tmp/codex-replay-simple","home":"/home/replay-user"}`) {
		t.Fatal("a redacted transcript must pass the leak check")
	}

	account := leakNeedles{username: "dev"}
	const listing = `{"params":{"item":{"aggregatedOutput":"total 0\ndrwxr-xr-x 4 dev staff"}}}`
	if !account.containsLocal(listing) {
		t.Fatal("expected the bare user name in command output to be a leak")
	}
	if got := account.describeLocal(listing); got != "the user name" {
		t.Fatalf("expected the description to name the user name, got %q", got)
	}
	for _, clean := range []string{
		`{"params":{"role":"dev"}}`,
		`{"params":{"aggregatedOutput":"cat /dev/null"}}`,
		`{"params":{"developer_instructions":"new developer instructions"}}`,
	} {
		if account.containsLocal(clean) {
			t.Fatalf("expected %s to pass the leak check", clean)
		}
	}
}

func hostName(t *testing.T) string {
	t.Helper()
	host, err := os.Hostname()
	if err != nil || host == "" {
		t.Skipf("no host name available: %v", err)
	}
	return host
}

// A login shell exports variables that name the home directory, so the
// recorded app-server inherits a fixed set and gets an empty home.
func testChildEnvironment(t *testing.T) {
	t.Setenv("TMPDIR", "/tmp/record/tmp")
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	t.Setenv("GOPATH", "/tmp/daily/go")
	t.Setenv("KONG_SERVER_SOCK", "/tmp/leaked.sock")
	t.Setenv("CODEX_HOME", "/tmp/daily/codex-home")
	t.Setenv("HOME", "/tmp/daily/home")
	t.Setenv("FIXTURE_PROVIDER_API_KEY", "fixture-only-value")

	env := childEnv("/tmp/record/codex-home", "/tmp/record/home", nil)
	want := []string{
		"PATH=" + testPath, "TMPDIR=/tmp/record/tmp", "LANG=C",
		"CODEX_HOME=/tmp/record/codex-home", "HOME=/tmp/record/home",
	}
	if !slices.Equal(env, want) {
		t.Fatalf("child environment = %q, want %q", env, want)
	}

	env = childEnv("/tmp/record/codex-home", "/tmp/record/home",
		multiStringFlag{"FIXTURE_PROVIDER_API_KEY", "PATH", "HOME"})
	want = []string{
		"PATH=" + testPath, "TMPDIR=/tmp/record/tmp", "LANG=C",
		"FIXTURE_PROVIDER_API_KEY=fixture-only-value",
		"CODEX_HOME=/tmp/record/codex-home", "HOME=/tmp/record/home",
	}
	if !slices.Equal(env, want) {
		t.Fatalf("child environment with -keep-env = %q, want %q", env, want)
	}
}

// Redaction hides a path, but which prints a PATH entry again, so a variable
// that names the home directory is refused before anything is recorded.
func testInheritedEnvRefusal(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory available: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "out", "codex_transcript.ndjson")
	err = runMain(append(fakeRecorderArgs(t),
		"-scenario", "simple",
		"-codex-home", isolatedCodexHome(t),
		"-keep-env", "HOME",
		"-out", outPath,
		"-timeout", "20s",
	), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "-keep-env HOME") {
		t.Fatalf("expected -keep-env HOME to be refused, got %v", err)
	}

	scope := newHomeScope("/tmp/record/codex-home")
	if err := checkInheritedEnv(nil, scope); err != nil {
		t.Fatalf("a PATH and TMPDIR outside the home directory should be accepted: %v", err)
	}
	path, tmpDir := os.Getenv("PATH"), os.Getenv("TMPDIR")
	for _, c := range []struct{ name, value, clean string }{
		{"PATH", home + "/bin:" + testPath, path},
		{"TMPDIR", home + "/tmp", tmpDir},
	} {
		t.Setenv(c.name, c.value)
		err := checkInheritedEnv(nil, scope)
		t.Setenv(c.name, c.clean)
		if err == nil || !strings.Contains(err.Error(), c.name) {
			t.Fatalf("%s under the home directory: %v, want a refusal that names it", c.name, err)
		}
	}
}

// Redaction hides a home path, but not the file contents a model read there,
// so the raw recording is what has to stay clean.
func testHomeScopeReference(t *testing.T) {
	const home = "/Users/record-user"
	scope := homeScope{
		homes:   []string{home},
		allowed: []string{home + "/.codex", home + "/rec"},
	}
	allowed := &replay.Transcript{Steps: []replay.StepEntry{
		{Frame: json.RawMessage(`{"result":{"codexHome":"` + home + `/.codex","config":{"args":["` + home + `/.codex/fixture.py"]}}}`)},
		{Frame: json.RawMessage(`{"id":7,"result":{"config":{"model_catalog_json":"` + home + `/.codex/models.json"},"origins":{}}}}`)},
		{Frame: json.RawMessage(`{"params":{"cwd":"` + home + `/rec/src","out":"/Users/neighbor/a /Users/guest/b"}}`)},
	}}
	if step, at, found := scope.reference(allowed); found {
		t.Fatalf("expected the allowed directories to pass, got line %d (%s)", step, at)
	}

	for name, frame := range map[string]string{
		"another directory":                `{"params":{"item":[{"aggregatedOutput":"README.md\n` + home + `/Kong/AGENTS.md\n"}]}}`,
		"a longer name":                    `{"params":{"path":"` + home + `/.codex-backup/config.toml"}}`,
		"a field beside the configuration": `{"id":7,"result":{"cwd":"` + home + `/other","config":{},"origins":{}}}`,
		"the directory only":               `{"params":{"home":"` + home + `"}}`,
	} {
		read := &replay.Transcript{Steps: []replay.StepEntry{{Frame: json.RawMessage(frame)}}}
		step, at, found := scope.reference(read)
		if !found || step != 2 {
			t.Fatalf("%s: reference = line %d (%s, found %v), want line 2", name, step, at, found)
		}
	}
}

func testDailyCodexHomeRefusal(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	if _, err := resolveCodexHome(""); err == nil {
		t.Fatal("expected a missing Codex home to be refused")
	}
	if _, err := resolveCodexHome(dailyCodexHome()); err == nil {
		t.Fatalf("expected the daily Codex home %s to be refused", dailyCodexHome())
	}
	t.Setenv("CODEX_HOME", dailyCodexHome())
	if _, err := resolveCodexHome(""); err == nil {
		t.Fatal("expected the daily Codex home named by CODEX_HOME to be refused")
	}

	isolated := isolatedCodexHome(t)
	t.Setenv("CODEX_HOME", isolated)
	home, err := resolveCodexHome("")
	if err != nil {
		t.Fatalf("an isolated home named by CODEX_HOME should be accepted: %v", err)
	}
	if home != isolated {
		t.Fatalf("expected %s, got %s", isolated, home)
	}
}

func testResolveScenarioNames(t *testing.T) {
	names, err := resolveScenarioNames(nil)
	if err != nil || !slices.Equal(names, []string{"simple"}) {
		t.Fatalf("expected simple by default, got %v, %v", names, err)
	}
	names, err = resolveScenarioNames([]string{"multi_turn,simple", "multi_turn"})
	if err != nil || !slices.Equal(names, []string{"multi_turn", "simple"}) {
		t.Fatalf("expected the requested order without duplicates, got %v, %v", names, err)
	}
	names, err = resolveScenarioNames([]string{"all"})
	var table []string
	for _, sc := range scenarioTable() {
		table = append(table, sc.name)
	}
	if err != nil || !slices.Equal(names, table) {
		t.Fatalf("expected all in table order, got %v, %v", names, err)
	}
}

// testScenarioPromptsMatchFixtures checks the scenario table against the
// transcripts it replaces, so a prompt copied with a typo fails here instead
// of producing a fixture that records something else.
func testScenarioPromptsMatchFixtures(t *testing.T) {
	for _, sc := range scenarioTable() {
		t.Run(sc.name, func(t *testing.T) {
			var want []string
			for _, run := range sc.runs {
				for _, st := range run.steps {
					switch st.kind {
					case stepTurn, stepSteeredTurn, stepInterruptedTurn:
						want = append(want, st.prompt)
					}
					if st.steer != "" {
						want = append(want, st.steer)
					}
				}
			}
			tr, err := replay.LoadTranscript(filepath.Join("..", "..", "third_party", "codex-sdk-go",
				"appserver", "testdata", "replay", sc.name, "codex_transcript.ndjson"))
			if err != nil {
				t.Fatalf("LoadTranscript: %v", err)
			}
			var got []string
			for _, st := range tr.Steps {
				if st.Type != replay.StepExpectOutbound {
					continue
				}
				if st.FrameMethod() != "turn/start" && st.FrameMethod() != "turn/steer" {
					continue
				}
				var params struct {
					Input []struct {
						Text string `json:"text"`
					} `json:"input"`
				}
				if err := json.Unmarshal(st.FrameParams(), &params); err != nil {
					t.Fatalf("decode %s params: %v", st.FrameMethod(), err)
				}
				for _, input := range params.Input {
					got = append(got, input.Text)
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("prompts differ from the checked-in fixture.\n fixture: %q\n table:   %q", got, want)
			}
		})
	}
}

func readTranscriptText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read output transcript: %v", err)
	}
	return string(raw)
}

func loadTranscript(t *testing.T, path string) *replay.Transcript {
	t.Helper()
	tr, err := replay.LoadTranscript(path)
	if err != nil {
		t.Fatalf("LoadTranscript(%s): %v", path, err)
	}
	return tr
}

// outboundLabels lists the labels of a transcript's outbound steps in order.
// A request is labeled with its method and a response with the method it
// answers.
func outboundLabels(tr *replay.Transcript) []string {
	var labels []string
	for _, st := range tr.Steps {
		if st.Type == replay.StepExpectOutbound {
			labels = append(labels, st.Label)
		}
	}
	return labels
}
