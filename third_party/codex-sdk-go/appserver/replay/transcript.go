package replay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// StepKind identifies a recorded step in a Codex app-server replay transcript.
type StepKind string

const (
	StepExpectOutbound StepKind = "expect_outbound"
	StepEmitInbound    StepKind = "emit_inbound"
	StepRuntimeExit    StepKind = "runtime_exit"
)

// TranscriptStart captures the metadata header of a codex_transcript.ndjson file.
type TranscriptStart struct {
	Type     string          `json:"type"`
	Provider string          `json:"provider"`
	Protocol string          `json:"protocol"`
	Version  string          `json:"version,omitempty"`
	Scenario string          `json:"scenario"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// StepEntry represents one recorded outbound expectation, inbound frame, or process exit.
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

// FrameMethod returns the JSON-RPC "method" field if Frame carries one.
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

// FrameParams returns the JSON-RPC "params" field if present.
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

// FrameResult returns the JSON-RPC "result" field if present.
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

// FrameIDKey returns the normalized JSON string spelling of the top-level "id" member.
func (s StepEntry) FrameIDKey() (string, json.RawMessage, bool) {
	return extractFrameID(s.Frame)
}

// IsClientResponse reports whether Frame is a JSON-RPC response (id + result/error, no method).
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

// Segment represents one spawned app-server lifetime bounded by EOF or runtime_exit.
type Segment struct {
	Index int
	Steps []StepEntry
	Exit  *StepEntry
}

// Transcript holds a parsed codex_transcript.ndjson fixture.
type Transcript struct {
	Start TranscriptStart
	Steps []StepEntry
}

// Segments splits Steps into process-lifetime segments on runtime_exit boundaries.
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

// LoadTranscript reads and parses a codex_transcript.ndjson file.
func LoadTranscript(path string) (*Transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ParseTranscript(f)
}

// ParseTranscript parses NDJSON lines from r into a Transcript.
func ParseTranscript(r io.Reader) (*Transcript, error) {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 16*1024*1024)

	var tr Transcript
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var kindOnly struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &kindOnly); err != nil {
			return nil, fmt.Errorf("line %d: decode entry type: %w", lineNum, err)
		}
		if kindOnly.Type == "transcript_start" {
			if err := json.Unmarshal(line, &tr.Start); err != nil {
				return nil, fmt.Errorf("line %d: decode transcript_start: %w", lineNum, err)
			}
			continue
		}
		var step StepEntry
		if err := json.Unmarshal(line, &step); err != nil {
			return nil, fmt.Errorf("line %d: decode step: %w", lineNum, err)
		}
		switch step.Type {
		case StepExpectOutbound, StepEmitInbound, StepRuntimeExit:
			tr.Steps = append(tr.Steps, step)
		default:
			return nil, fmt.Errorf("line %d: unsupported transcript step type %q", lineNum, step.Type)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan transcript: %w", err)
	}
	return &tr, nil
}

// WriteTranscript serializes tr as newline-delimited JSON to w.
func WriteTranscript(w io.Writer, tr *Transcript) error {
	if tr == nil {
		return nil
	}
	start := tr.Start
	if start.Type == "" {
		start.Type = "transcript_start"
	}
	if start.Provider == "" {
		start.Provider = "codex"
	}
	if start.Protocol == "" {
		start.Protocol = "codex.app-server"
	}
	b, err := json.Marshal(start)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s\n", b); err != nil {
		return err
	}
	for _, st := range tr.Steps {
		line, err := json.Marshal(st)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "%s\n", line); err != nil {
			return err
		}
	}
	return nil
}

// NormalizeLegacyInboundFrame backfills fields omitted by pre-0.156 Codex app-server
// recordings so older transcripts validate cleanly under current protocol codecs.
func NormalizeLegacyInboundFrame(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || root == nil {
		return raw
	}
	normalizeLegacyThreadsInValue(root)

	method, _ := root["method"].(string)
	if params, ok := root["params"].(map[string]any); ok {
		switch {
		case method == "item/started":
			if _, ok := params["startedAtMs"]; !ok {
				params["startedAtMs"] = 0
			}
		case method == "item/completed":
			if _, ok := params["completedAtMs"]; !ok {
				params["completedAtMs"] = 0
			}
		case strings.HasSuffix(method, "/requestApproval"):
			if _, ok := params["startedAtMs"]; !ok {
				params["startedAtMs"] = 0
			}
		case method == "item/tool/requestUserInput":
			if _, ok := params["isBlocking"]; !ok {
				params["isBlocking"] = true
			}
		}
	}

	normalized, err := json.Marshal(root)
	if err != nil {
		return raw
	}
	return normalized
}

func normalizeLegacyThreadsInValue(v any) {
	switch node := v.(type) {
	case map[string]any:
		id, hasID := node["id"].(string)
		_, hasModelProvider := node["modelProvider"].(string)
		_, hasStatus := node["status"]
		_, hasCreatedAt := node["createdAt"]
		_, hasTurns := node["turns"]
		if hasID && id != "" && hasModelProvider && hasStatus && (hasCreatedAt || hasTurns) {
			if _, ok := node["sessionId"]; !ok {
				node["sessionId"] = id
			}
			if _, ok := node["projectId"]; !ok {
				node["projectId"] = nil
			}
		}
		for _, child := range node {
			normalizeLegacyThreadsInValue(child)
		}
	case []any:
		for _, child := range node {
			normalizeLegacyThreadsInValue(child)
		}
	}
}

// RedactOptions controls sensitive machine and workspace replacement in recorded transcripts.
type RedactOptions struct {
	WorkspaceDir string
	HomeDir      string
	// IsolatedHomeDir is an empty home directory the recorded process was
	// given in place of HomeDir. It reads as a home directory as well.
	IsolatedHomeDir string
	CodexHomeDir    string
	Hostname        string
	Username        string
	Scenario        string
}

// RedactTranscript returns a deep copy of tr with local filesystem paths, user/host
// identifiers, and machine installation IDs scrubbed for source check-in.
func RedactTranscript(tr *Transcript, opts RedactOptions) *Transcript {
	if tr == nil {
		return nil
	}
	pairs := redactionPairs(opts, filepath.EvalSymlinks)

	redactRaw := func(raw json.RawMessage) json.RawMessage {
		if len(raw) == 0 {
			return nil
		}
		s := replaceWithPairs(string(raw), pairs)
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return json.RawMessage(s)
		}
		scrubJSONKeys(v)
		scrubProviderConfig(v)
		v = rewriteDecodedIdentifiers(v, pairs)
		v = scrubProviderText(v)
		b, err := json.Marshal(v)
		if err != nil {
			return json.RawMessage(s)
		}
		return b
	}

	out := &Transcript{
		Start: tr.Start,
		Steps: make([]StepEntry, len(tr.Steps)),
	}
	out.Start.Metadata = redactRaw(tr.Start.Metadata)
	for i, st := range tr.Steps {
		cp := st
		if len(st.Frame) > 0 {
			cp.Frame = redactRaw(st.Frame)
		}
		out.Steps[i] = cp
	}
	return out
}

// redactionPair is one replacement. A pair with a bounded pattern rewrites old
// only as a whole word, so a short host name such as "dev" cannot rewrite
// unrelated text such as "device". A decodedOnly pair skips the serialized
// frame and runs on the decoded string values instead.
type redactionPair struct {
	old         string
	new         string
	bounded     *regexp.Regexp
	decodedOnly bool
	skipExact   string
}

// redactionPairs lists the replacements for a transcript, longest path first.
// On macOS the temporary directories are symlinks into /private, so a shorter
// spelling would otherwise match inside the resolved one and leave its prefix
// behind. resolve returns the path with symlinks removed.
func redactionPairs(opts RedactOptions, resolve func(string) (string, error)) []redactionPair {
	canonicalWorkspace := "/tmp/codex-replay-" + sanitizeRedactionName(opts.Scenario)
	if strings.TrimSpace(opts.Scenario) == "" {
		canonicalWorkspace = "<workspace>"
	}
	var pairs []redactionPair
	addPathPair := func(p, repl string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		pairs = append(pairs, redactionPair{old: p, new: repl})
		if real, err := resolve(p); err == nil && real != "" && real != p {
			pairs = append(pairs, redactionPair{old: real, new: repl})
		}
	}
	addPathPair(opts.WorkspaceDir, canonicalWorkspace)
	for _, homeDir := range []string{opts.HomeDir, opts.IsolatedHomeDir} {
		addPathPair(homeDir, "/home/replay-user")
	}
	addPathPair(opts.CodexHomeDir, "/home/replay-user/.codex")
	if h := strings.TrimSpace(opts.Hostname); h != "" {
		pairs = append(pairs, redactionPair{
			new:     "replay-host",
			bounded: regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + regexp.QuoteMeta(h) + `($|[^A-Za-z0-9_-])`),
		})
	}
	if u := strings.TrimSpace(opts.Username); u != "" && u != "replay-user" && len(u) >= 3 {
		pairs = append(pairs, redactionPair{old: "/Users/" + u, new: "/home/replay-user"})
		pairs = append(pairs, redactionPair{old: "/home/" + u, new: "/home/replay-user"})
		// Command output such as ls -l prints the account without its path.
		pairs = append(pairs, redactionPair{
			new:         "replay-user",
			bounded:     userNamePattern(u),
			decodedOnly: true,
			skipExact:   u,
		})
	}
	slices.SortStableFunc(pairs, func(a, b redactionPair) int { return len(b.old) - len(a.old) })
	return pairs
}

func replaceWithPairs(text string, pairs []redactionPair) string {
	for _, p := range pairs {
		if p.decodedOnly {
			continue
		}
		if p.bounded != nil {
			text = p.bounded.ReplaceAllString(text, "${1}"+p.new+"${2}")
			continue
		}
		text = strings.ReplaceAll(text, p.old, p.new)
	}
	return text
}

// userNamePattern matches an account name as a whole word. A path component
// is not an account name, so an account named dev leaves /dev/null alone.
func userNamePattern(username string) *regexp.Regexp {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_./-])` + regexp.QuoteMeta(username) + `($|[^A-Za-z0-9_./-])`)
}

// rewriteDecodedIdentifiers applies the whole-word pairs to the decoded frame.
// Serialized text escapes a newline as two characters, so a name that starts
// a line of command output has no word boundary in the serialized frame. A
// value that is exactly the user name is left alone: it is indistinguishable
// from a protocol token such as a role, and rewriting it would break decoding.
func rewriteDecodedIdentifiers(v any, pairs []redactionPair) any {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			node[key] = rewriteDecodedIdentifiers(child, pairs)
		}
	case []any:
		for i, child := range node {
			node[i] = rewriteDecodedIdentifiers(child, pairs)
		}
	case string:
		for _, p := range pairs {
			if p.bounded == nil {
				continue
			}
			if p.skipExact != "" && strings.TrimSpace(node) == p.skipExact {
				continue
			}
			node = p.bounded.ReplaceAllString(node, "${1}"+p.new+"${2}")
		}
		return node
	}
	return v
}

// ExposesUserName reports whether the JSON document carries username as a
// whole word in one of its string values. It applies the rule the redaction
// applies, so a value the redaction leaves alone is not reported here either.
func ExposesUserName(doc []byte, username string) bool {
	if len(doc) == 0 || strings.TrimSpace(username) == "" {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return false
	}
	pattern := userNamePattern(username)
	var exposes func(any) bool
	exposes = func(node any) bool {
		switch typed := node.(type) {
		case map[string]any:
			for _, child := range typed {
				if exposes(child) {
					return true
				}
			}
		case []any:
			for _, child := range typed {
				if exposes(child) {
					return true
				}
			}
		case string:
			return strings.TrimSpace(typed) != username && pattern.MatchString(typed)
		}
		return false
	}
	return exposes(v)
}

// scrubProviderConfig removes the model provider connection details from
// config/read results: endpoints, credentials, and the local model catalog
// path. Clients read other keys of the config, never how the recording
// machine reached its provider.
func scrubProviderConfig(v any) {
	root, ok := v.(map[string]any)
	if !ok {
		return
	}
	result, ok := root["result"].(map[string]any)
	if !ok {
		return
	}
	config, hasConfig := result["config"].(map[string]any)
	origins, hasOrigins := result["origins"].(map[string]any)
	if !hasConfig || !hasOrigins {
		return
	}
	delete(config, "model_providers")
	delete(config, "model_catalog_json")
	for key := range origins {
		if strings.HasPrefix(key, "model_providers.") || key == "model_catalog_json" {
			delete(origins, key)
		}
	}
}

// providerSettingPattern matches a provider connection setting together with
// its value, as a configuration file writes it in TOML or in JSON. A model
// that prints the configuration file produces the same settings as text.
var providerSettingPattern = regexp.MustCompile(`(?i)(\b(?:base_url|experimental_bearer_token|bearer_token|api_key|http_headers|env_http_headers|query_params)\b["']?\s*(?:=|:)\s*)(?:"[^"\n]*"|'[^'\n]*'|\{[^}\n]*\})`)

const redactedSetting = `"<redacted>"`

// scrubProviderText removes the value of every provider connection setting
// from the strings of a decoded frame. scrubProviderConfig covers the
// config/read reply only; the same settings reach a recording as command
// output when the model prints the configuration file.
func scrubProviderText(v any) any {
	switch node := v.(type) {
	case map[string]any:
		for key, child := range node {
			node[key] = scrubProviderText(child)
		}
	case []any:
		for i, child := range node {
			node[i] = scrubProviderText(child)
		}
	case string:
		if providerSettingPattern.MatchString(node) {
			return providerSettingPattern.ReplaceAllString(node, "${1}"+redactedSetting)
		}
	}
	return v
}

func scrubJSONKeys(v any) {
	switch node := v.(type) {
	case map[string]any:
		for k, val := range node {
			switch k {
			case "installationId":
				if s, ok := val.(string); ok && s != "" {
					node[k] = "00000000-0000-4000-8000-000000000000"
					continue
				}
			case "serverName":
				if s, ok := val.(string); ok && s != "" {
					node[k] = "replay-host"
					continue
				}
			}
			scrubJSONKeys(val)
		}
	case []any:
		for _, item := range node {
			scrubJSONKeys(item)
		}
	}
}

func sanitizeRedactionName(s string) string {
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
