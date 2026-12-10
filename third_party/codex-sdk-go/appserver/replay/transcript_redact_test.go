package replay

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func redactedFrame(t *testing.T, text string) json.RawMessage {
	t.Helper()
	frame, err := json.Marshal(map[string]any{
		"method": "test/frame",
		"params": map[string]any{"text": text},
	})
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	return frame
}

func TestRedactTranscriptReplacesIsolatedCodexHome(t *testing.T) {
	tr := &Transcript{Steps: []StepEntry{{
		Type:  StepEmitInbound,
		Frame: redactedFrame(t, "home=/private/tmp/record/codex-home path=/private/tmp/record/codex-home/sessions/rollout.jsonl"),
	}}}

	out := RedactTranscript(tr, RedactOptions{
		CodexHomeDir: "/private/tmp/record/codex-home",
		Scenario:     "simple",
	})

	text := string(out.Steps[0].Frame)
	if strings.Contains(text, "/private/tmp/record") {
		t.Fatalf("expected isolated codex home to be redacted, got %s", text)
	}
	if !strings.Contains(text, "/home/replay-user/.codex/sessions/rollout.jsonl") {
		t.Fatalf("expected canonical codex home in frame, got %s", text)
	}
}

func TestRedactTranscriptReplacesHostnameOnlyAsAWholeWord(t *testing.T) {
	tr := &Transcript{Steps: []StepEntry{{
		Type:  StepEmitInbound,
		Frame: redactedFrame(t, "host dev and dev.local but device and xdev stay"),
	}}}

	out := RedactTranscript(tr, RedactOptions{Hostname: "dev", Scenario: "simple"})

	text := string(out.Steps[0].Frame)
	if !strings.Contains(text, "host replay-host and replay-host.local but device and xdev stay") {
		t.Fatalf("unexpected hostname redaction result: %s", text)
	}
}

func TestRedactTranscriptRewritesHostnameInsideQuotedJSONValues(t *testing.T) {
	tr := &Transcript{Steps: []StepEntry{{
		Type:  StepEmitInbound,
		Frame: redactedFrame(t, "connected to dev.local:8080 from dev"),
	}}}

	out := RedactTranscript(tr, RedactOptions{Hostname: "dev", Scenario: "simple"})

	text := string(out.Steps[0].Frame)
	if !strings.Contains(text, "connected to replay-host.local:8080 from replay-host") {
		t.Fatalf("unexpected hostname redaction result: %s", text)
	}
}

func TestRedactTranscriptReplacesBareUserNameInCommandOutput(t *testing.T) {
	output := "total 0\ndrwxr-xr-x  4 dev  staff  128 .\nowner=dev\n/Users/dev and /home/dev\n" +
		"developer, /dev/null, dev_mode and dev.js stay"
	tr := &Transcript{Steps: []StepEntry{{
		Type:  StepEmitInbound,
		Frame: redactedFrame(t, output),
	}}}

	out := RedactTranscript(tr, RedactOptions{Username: "dev", Scenario: "simple"})

	text := string(out.Steps[0].Frame)
	for _, want := range []string{
		"drwxr-xr-x  4 replay-user  staff  128 .",
		"owner=replay-user",
		"/home/replay-user and /home/replay-user",
		"developer, /dev/null, dev_mode and dev.js stay",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in the redacted frame, got %s", want, text)
		}
	}
	if ExposesUserName(out.Steps[0].Frame, "dev") {
		t.Fatalf("the redacted frame still exposes the user name: %s", text)
	}
}

func TestRedactTranscriptLeavesAValueThatOnlyEqualsTheUserName(t *testing.T) {
	frame := mustMarshal(t, map[string]any{
		"method": "test/frame",
		"params": map[string]any{"role": "dev", "owner": " dev ", "path": "/dev/null"},
	})
	tr := &Transcript{Steps: []StepEntry{{Type: StepEmitInbound, Frame: frame}}}

	out := RedactTranscript(tr, RedactOptions{Username: "dev", Scenario: "simple"})

	text := string(out.Steps[0].Frame)
	for _, want := range []string{`"role":"dev"`, `"owner":" dev "`, `"/dev/null"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q to stay, got %s", want, text)
		}
	}
	if ExposesUserName(frame, "dev") {
		t.Fatal("a value that only equals the user name is indistinguishable from a protocol token")
	}
	if !ExposesUserName(redactedFrame(t, "owner dev and staff"), "dev") {
		t.Fatal("expected the bare user name inside command output to be reported")
	}
	if ExposesUserName(redactedFrame(t, "developer /dev/null dev_mode"), "dev") {
		t.Fatal("expected path components and longer words to be left alone")
	}
}

// /tmp is a symlink to /private/tmp on macOS. Both spellings must collapse to
// the canonical path; replacing the shorter one first left "/private" behind.
func TestRedactionPairsReplaceResolvedPathBeforeItsSymlinkSpelling(t *testing.T) {
	resolve := func(p string) (string, error) {
		if p == "/tmp/record/codex-home" {
			return "/private/tmp/record/codex-home", nil
		}
		return p, nil
	}
	pairs := redactionPairs(RedactOptions{CodexHomeDir: "/tmp/record/codex-home", Scenario: "simple"}, resolve)

	for _, spelling := range []string{"/tmp/record/codex-home", "/private/tmp/record/codex-home"} {
		got := replaceWithPairs(spelling+"/sessions/rollout.jsonl", pairs)
		if got != "/home/replay-user/.codex/sessions/rollout.jsonl" {
			t.Fatalf("redacted %s as %s", spelling, got)
		}
	}
}

func TestRedactionPairsIgnoreUnresolvablePaths(t *testing.T) {
	pairs := redactionPairs(RedactOptions{CodexHomeDir: "/tmp/record/codex-home"}, func(string) (string, error) {
		return "", errors.New("not found")
	})

	if got := replaceWithPairs("path=/tmp/record/codex-home/config.toml", pairs); got != "path=/home/replay-user/.codex/config.toml" {
		t.Fatalf("expected the given spelling to be redacted, got %s", got)
	}
}

// A recorded process that was given an empty home directory prints that
// directory wherever it expands ~. It is a home directory to the reader.
func TestRedactionPairsReplaceTheIsolatedHomeDirectory(t *testing.T) {
	pairs := redactionPairs(RedactOptions{IsolatedHomeDir: "/tmp/record/home"}, func(string) (string, error) {
		return "", errors.New("not found")
	})

	if got := replaceWithPairs("HOME=/tmp/record/home", pairs); got != "HOME=/home/replay-user" {
		t.Fatalf("expected the isolated home to be redacted, got %s", got)
	}
}

func TestRedactTranscriptRemovesProviderConnectionDetails(t *testing.T) {
	result := map[string]any{
		"config": map[string]any{
			"approval_policy":    "never",
			"model_provider":     "magpie",
			"model_providers":    map[string]any{"magpie": map[string]any{"base_url": "http://127.0.0.1:3425/v1", "experimental_bearer_token": "fixture-only-value"}},
			"model_catalog_json": "/home/replay-user/.codex/models.json",
			"mcp_servers":        map[string]any{},
		},
		"origins": map[string]any{
			"approval_policy":                 map[string]any{"type": "user"},
			"model_providers.magpie.base_url": map[string]any{"type": "user"},
		},
	}
	frame := mustMarshal(t, map[string]any{"id": 7, "result": result})
	unrelated := mustMarshal(t, map[string]any{
		"method": "custom/notice",
		"params": map[string]any{"config": map[string]any{"model_providers": "kept"}},
	})
	tr := &Transcript{Steps: []StepEntry{
		{Type: StepEmitInbound, Label: "config/read", Frame: frame},
		{Type: StepEmitInbound, Frame: unrelated},
	}}

	out := RedactTranscript(tr, RedactOptions{Scenario: "simple"})

	text := string(out.Steps[0].Frame)
	for _, forbidden := range []string{"127.0.0.1", "fixture-only-value", "model_providers", "models.json"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("config/read result still carries %q: %s", forbidden, text)
		}
	}
	var resp struct {
		Result struct {
			Config  map[string]any `json:"config"`
			Origins map[string]any `json:"origins"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Steps[0].Frame, &resp); err != nil {
		t.Fatalf("decode redacted config/read: %v", err)
	}
	if resp.Result.Config["model_provider"] != "magpie" || resp.Result.Config["approval_policy"] != "never" {
		t.Fatalf("expected unrelated config keys to survive, got %v", resp.Result.Config)
	}
	if len(resp.Result.Origins) != 1 {
		t.Fatalf("expected only the approval_policy origin to survive, got %v", resp.Result.Origins)
	}
	if !strings.Contains(string(out.Steps[1].Frame), "kept") {
		t.Fatalf("a frame that is not a config/read response must not be scrubbed: %s", out.Steps[1].Frame)
	}
}

// A model that prints the configuration file puts the same provider settings
// into command output as text, in the file's syntax.
func TestRedactTranscriptRemovesProviderSettingsFromText(t *testing.T) {
	output := "[model_providers.magpie]\nname = \"magpie\"\nbase_url = \"http://127.0.0.1:3425/v1\"\n" +
		"wire_api = \"responses\"\nexperimental_bearer_token = \"fixture-only-value\"\n" +
		"http_headers = { \"x-openai-actor-authorization\" = \"magpie\" }\n" +
		"34:base_url = 'http://127.0.0.1:3425/v1'\n" +
		"{\"base_url\": \"http://127.0.0.1:3425/v1\", \"name\": \"magpie\"}\n" +
		"Set base_url to the endpoint of the provider."
	frame := mustMarshal(t, map[string]any{
		"params": map[string]any{"item": map[string]any{"aggregatedOutput": output}},
	})
	tr := &Transcript{Steps: []StepEntry{{Type: StepEmitInbound, Frame: frame}}}

	out := RedactTranscript(tr, RedactOptions{Scenario: "simple"})

	var got struct {
		Params struct {
			Item struct {
				AggregatedOutput string `json:"aggregatedOutput"`
			} `json:"item"`
		} `json:"params"`
	}
	if err := json.Unmarshal(out.Steps[0].Frame, &got); err != nil {
		t.Fatalf("decode redacted frame: %v", err)
	}
	for _, forbidden := range []string{"127.0.0.1", "fixture-only-value", "x-openai-actor-authorization"} {
		if strings.Contains(got.Params.Item.AggregatedOutput, forbidden) {
			t.Fatalf("command output still carries %q: %s", forbidden, got.Params.Item.AggregatedOutput)
		}
	}
	for _, kept := range []string{
		`name = "magpie"`, `wire_api = "responses"`, `base_url = "<redacted>"`,
		`experimental_bearer_token = "<redacted>"`, `http_headers = "<redacted>"`,
		`34:base_url = "<redacted>"`, `{"base_url": "<redacted>", "name": "magpie"}`,
		"Set base_url to the endpoint of the provider.",
	} {
		if !strings.Contains(got.Params.Item.AggregatedOutput, kept) {
			t.Fatalf("expected %q to survive in %s", kept, got.Params.Item.AggregatedOutput)
		}
	}
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func TestVerifyScenarioRejectsReplayWithoutTheScenarioBehavior(t *testing.T) {
	if err := VerifyScenario("unknown_scenario", &ReplaySummary{
		Segments:       []SegmentSummary{{}},
		CompletedTurns: []protocol.TurnCompletedNotification{{}},
	}); err != nil {
		t.Fatalf("a scenario without invariants should pass, got %v", err)
	}
	if err := VerifyScenario("simple", &ReplaySummary{Segments: []SegmentSummary{{}}}); err == nil {
		t.Fatal("expected a replay without a completed turn to fail")
	}
	if err := VerifyScenario("simple", &ReplaySummary{
		Segments:       []SegmentSummary{{}},
		CompletedTurns: []protocol.TurnCompletedNotification{{}},
	}); err == nil {
		t.Fatal("expected a simple replay without an agentMessage item to fail")
	}
	if err := VerifyScenario("simple", nil); err == nil {
		t.Fatal("expected a nil summary to fail")
	}
}
