package replay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// StepKind identifies one recorded step in an acp_transcript.ndjson fixture.
type StepKind string

const (
	StepExpectOutbound StepKind = "expect_outbound"
	StepEmitInbound    StepKind = "emit_inbound"
	StepRuntimeExit    StepKind = "runtime_exit"
)

// TranscriptStart stores metadata on the first line of an acp_transcript.ndjson file.
type TranscriptStart struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider"`
	Protocol string          `json:"protocol"`
	Backend  string          `json:"backend,omitempty"`
	Version  string          `json:"version,omitempty"`
	Scenario string          `json:"scenario"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// StepEntry represents one recorded outbound request/response, inbound frame, or runtime exit.
type StepEntry struct {
	Type        StepKind        `json:"type"`
	Label       string          `json:"label,omitempty"`
	Frame       json.RawMessage `json:"frame,omitempty"`
	EmittedAtMs *int64          `json:"emittedAtMs,omitempty"`
	DelayMs     *int            `json:"delayMs,omitempty"`
	Code        *int            `json:"code,omitempty"`
	Signal      *string         `json:"signal,omitempty"`
	Status      string          `json:"status,omitempty"`
}

// FrameMethod returns the JSON-RPC "method" member if present in Frame.
func (s StepEntry) FrameMethod() string {
	if len(s.Frame) == 0 {
		return ""
	}
	var head struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(s.Frame, &head) == nil {
		return head.Method
	}
	return ""
}

// FrameParams returns the JSON-RPC "params" payload if present.
func (s StepEntry) FrameParams() json.RawMessage {
	if len(s.Frame) == 0 {
		return nil
	}
	var head struct {
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(s.Frame, &head) == nil {
		return head.Params
	}
	return nil
}

// FrameResult returns the JSON-RPC "result" payload if present.
func (s StepEntry) FrameResult() json.RawMessage {
	if len(s.Frame) == 0 {
		return nil
	}
	var head struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(s.Frame, &head) == nil {
		return head.Result
	}
	return nil
}

// FrameIDKey returns the canonical JSON spelling of top-level "id" when non-null.
func (s StepEntry) FrameIDKey() (string, json.RawMessage, bool) {
	return extractFrameID(s.Frame)
}

// IsClientResponse reports whether Frame is a JSON-RPC response (has id + result/error, no method).
func (s StepEntry) IsClientResponse() bool {
	if len(s.Frame) == 0 {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(s.Frame, &obj) != nil {
		return false
	}
	if _, hasMethod := obj["method"]; hasMethod {
		return false
	}
	_, hasID := obj["id"]
	_, hasResult := obj["result"]
	_, hasErr := obj["error"]
	return hasID && (hasResult || hasErr)
}

func extractFrameID(raw json.RawMessage) (string, json.RawMessage, bool) {
	if len(raw) == 0 {
		return "", nil, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return "", nil, false
	}
	idRaw, ok := obj["id"]
	if !ok {
		return "", nil, false
	}
	trimmed := bytes.TrimSpace(idRaw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil, false
	}
	return string(trimmed), trimmed, true
}

// Segment represents one ACP child process lifetime within a Transcript.
type Segment struct {
	Index int
	Steps []StepEntry
	Exit  *StepEntry
}

// Transcript holds a parsed acp_transcript.ndjson fixture.
type Transcript struct {
	Start TranscriptStart
	Steps []StepEntry
}

// Segments splits Steps on runtime_exit boundaries into independent process lifetimes.
func (t *Transcript) Segments() []Segment {
	if t == nil || len(t.Steps) == 0 {
		return nil
	}
	var out []Segment
	var cur []StepEntry
	flush := func(exitStep *StepEntry) {
		if len(cur) == 0 && exitStep == nil {
			return
		}
		out = append(out, Segment{
			Index: len(out),
			Steps: cur,
			Exit:  exitStep,
		})
		cur = nil
	}
	for _, st := range t.Steps {
		if st.Type == StepRuntimeExit {
			cp := st
			flush(&cp)
			continue
		}
		cur = append(cur, st)
	}
	if len(cur) > 0 {
		flush(nil)
	}
	return out
}

// LoadTranscript reads an acp_transcript.ndjson file from path.
func LoadTranscript(path string) (*Transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ParseTranscript(f)
}

// ParseTranscript decodes NDJSON transcript entries from r.
func ParseTranscript(r io.Reader) (*Transcript, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	tr := &Transcript{}
	lineNo := 0
	for sc.Scan() {
		lineNo++
		trimmed := bytes.TrimSpace(sc.Bytes())
		if len(trimmed) == 0 {
			continue
		}
		var head struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(trimmed, &head); err != nil {
			return nil, fmt.Errorf("line %d: decode entry header: %w", lineNo, err)
		}
		switch head.Type {
		case "transcript_start":
			var start TranscriptStart
			if err := json.Unmarshal(trimmed, &start); err != nil {
				return nil, fmt.Errorf("line %d: decode transcript_start: %w", lineNo, err)
			}
			tr.Start = start
		case string(StepExpectOutbound), string(StepEmitInbound), string(StepRuntimeExit):
			var st StepEntry
			if err := json.Unmarshal(trimmed, &st); err != nil {
				return nil, fmt.Errorf("line %d: decode step: %w", lineNo, err)
			}
			tr.Steps = append(tr.Steps, st)
		default:
			return nil, fmt.Errorf("line %d: unknown entry type %q", lineNo, head.Type)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if tr.Start.Type != "transcript_start" {
		return nil, fmt.Errorf("missing transcript_start header")
	}
	return tr, nil
}

// WriteTranscript encodes tr as NDJSON to w.
func WriteTranscript(w io.Writer, tr *Transcript) error {
	if tr == nil {
		return fmt.Errorf("transcript is nil")
	}
	start := tr.Start
	if start.Type == "" {
		start.Type = "transcript_start"
	}
	if start.Provider == "" {
		start.Provider = "acp"
	}
	if start.Protocol == "" {
		start.Protocol = "acp.stdio.jsonrpc-2.0"
	}
	if err := writeJSONLine(w, start); err != nil {
		return err
	}
	for _, st := range tr.Steps {
		if err := writeJSONLine(w, st); err != nil {
			return err
		}
	}
	return nil
}

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// RedactOptions configures deterministic replacement of workspace paths, home directories,
// host/user identifiers, and auth tokens before committing recorded fixtures.
type RedactOptions struct {
	WorkspaceDir string
	HomeDir      string
	Hostname     string
	Username     string
	BearerToken  string
	Scenario     string
}

// RedactTranscript returns a deep copy of tr with host-specific identifiers replaced.
func RedactTranscript(tr *Transcript, opts RedactOptions) *Transcript {
	if tr == nil {
		return nil
	}
	scenario := strings.TrimSpace(opts.Scenario)
	if scenario == "" {
		scenario = strings.TrimSpace(tr.Start.Scenario)
	}
	if scenario == "" {
		scenario = "recorded"
	}
	canonWorkspace := "/tmp/acp-replay-" + sanitizeScenarioSlug(scenario)

	var reps []string
	addRep := func(oldVal, newVal string) {
		if oldVal != "" && oldVal != newVal {
			reps = append(reps, oldVal, newVal)
		}
	}
	if ws := strings.TrimSpace(opts.WorkspaceDir); ws != "" {
		clean := filepath.Clean(ws)
		addRep(clean, canonWorkspace)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
			addRep(resolved, canonWorkspace)
		}
	}
	if home := strings.TrimSpace(opts.HomeDir); home != "" {
		addRep(filepath.Clean(home), "/Users/tester")
	}
	if tok := strings.TrimSpace(opts.BearerToken); tok != "" {
		addRep(tok, "REDACT_TOKEN")
	}
	if host := strings.TrimSpace(opts.Hostname); host != "" {
		addRep(host, "replay-host")
	}
	if user := strings.TrimSpace(opts.Username); user != "" && len(user) >= 3 {
		addRep("/Users/"+user, "/Users/tester")
		addRep("/home/"+user, "/home/tester")
	}
	replacer := strings.NewReplacer(reps...)

	out := &Transcript{
		Start: tr.Start,
		Steps: make([]StepEntry, len(tr.Steps)),
	}
	for i, st := range tr.Steps {
		cp := st
		if len(st.Frame) > 0 && len(reps) > 0 {
			cp.Frame = json.RawMessage(redactJSONText(string(st.Frame), replacer))
		}
		out.Steps[i] = cp
	}
	return out
}

func redactJSONText(raw string, r *strings.Replacer) string {
	var parsed any
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		return raw
	}
	scrubbed := redactJSONValue(parsed, r)
	b, err := json.Marshal(scrubbed)
	if err != nil {
		return raw
	}
	return string(b)
}

func redactJSONValue(v any, r *strings.Replacer) any {
	switch x := v.(type) {
	case string:
		return r.Replace(x)
	case []any:
		for i, item := range x {
			x[i] = redactJSONValue(item, r)
		}
		return x
	case map[string]any:
		for k, item := range x {
			x[k] = redactJSONValue(item, r)
		}
		return x
	default:
		return v
	}
}

func sanitizeScenarioSlug(s string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, s)
}
