package settings

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const workflowTranscriptReadByteCap = 512 * 1024

var (
	transcriptProjectSlugUnsafeRE = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
	transcriptAgentIDRE           = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// TranscriptCursor tracks the byte offset and file identity across incremental JSONL transcript reads.
type TranscriptCursor struct {
	Offset   int64
	FileInfo os.FileInfo
}

// TranscriptMessage holds metadata and raw JSON content inside a `.jsonl` transcript record.
type TranscriptMessage struct {
	ID         string          `json:"id,omitempty"`
	Model      string          `json:"model,omitempty"`
	Effort     string          `json:"effort,omitempty"`
	Speed      string          `json:"speed,omitempty"`
	StopReason string          `json:"stop_reason,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
}

// TranscriptEntry represents one parsed `user` or `assistant` JSONL line from a subagent/workflow transcript.
type TranscriptEntry struct {
	Type            string             `json:"type"`
	UUID            string             `json:"uuid,omitempty"`
	Timestamp       string             `json:"timestamp,omitempty"`
	IsMeta          bool               `json:"isMeta,omitempty"`
	ParentToolUseID string             `json:"parent_tool_use_id,omitempty"`
	ToolDenialKind  string             `json:"toolDenialKind,omitempty"`
	Message         *TranscriptMessage `json:"message,omitempty"`
	ToolUseResult   json.RawMessage    `json:"tool_use_result,omitempty"`
	ToolResultMeta  json.RawMessage    `json:"tool_result_meta,omitempty"`
}

// ReadSubagentLaunchToolUseID inspects transcriptPath for the parent_tool_use_id that originally launched the subagent.
func ReadSubagentLaunchToolUseID(transcriptPath string) string {
	p := strings.TrimSpace(transcriptPath)
	if p == "" {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec struct {
			ParentToolUseID string `json:"parent_tool_use_id"`
		}
		if json.Unmarshal(raw, &rec) == nil && strings.TrimSpace(rec.ParentToolUseID) != "" {
			return strings.TrimSpace(rec.ParentToolUseID)
		}
	}
	return ""
}

// AdoptSessionTaskList copies a legacy session-keyed Claude task directory (<configDir>/tasks/<from>)
// to <to> when target does not yet exist so /clear keeps the persistent task list across upgrades (#49420).
func AdoptSessionTaskList(configDir, fromSessionID, toListID string) {
	cfgDir := strings.TrimSpace(configDir)
	fromID := strings.TrimSpace(fromSessionID)
	toID := strings.TrimSpace(toListID)
	if cfgDir == "" || fromID == "" || toID == "" || fromID == toID {
		return
	}
	sanitize := func(s string) string {
		return transcriptProjectSlugUnsafeRE.ReplaceAllString(s, "-")
	}
	target := filepath.Join(cfgDir, "tasks", sanitize(toID))
	if _, err := os.Stat(target); err == nil {
		return
	}
	source := filepath.Join(cfgDir, "tasks", sanitize(fromID))
	entries, err := os.ReadDir(source)
	if err != nil {
		return
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(source, entry.Name()))
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(target, entry.Name()), data, 0o600)
	}
}

// LocateSubagentTranscriptPath finds the regular `.jsonl` transcript file for taskID under
// explicit outputFile or `<configDir>/projects/<slug>/<nativeSessionID>/subagents/agent-<taskID>.jsonl`.
func LocateSubagentTranscriptPath(procEnv []string, fallbackCfgDir, cwd, nativeSessionID, taskID, outputFile string) string {
	if out := strings.TrimSpace(outputFile); out != "" && strings.HasSuffix(strings.ToLower(out), ".jsonl") {
		if info, err := os.Stat(out); err == nil && !info.IsDir() {
			return out
		}
	}
	tid := strings.TrimSpace(taskID)
	sid := strings.TrimSpace(nativeSessionID)
	if tid == "" || sid == "" {
		return ""
	}
	cfgDir := ResolveConfigDir(fallbackCfgDir, procEnv)
	if strings.TrimSpace(cfgDir) == "" {
		return ""
	}
	fileName := "agent-" + tid + ".jsonl"
	if strings.TrimSpace(cwd) != "" {
		slug := transcriptProjectSlugUnsafeRE.ReplaceAllString(cwd, "-")
		cand := filepath.Join(cfgDir, "projects", slug, sid, "subagents", fileName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	projectsDir := filepath.Join(cfgDir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cand := filepath.Join(projectsDir, entry.Name(), sid, "subagents", fileName)
		if info, stErr := os.Stat(cand); stErr == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

// ReadSubagentTranscriptMeta scans transcriptPath for the first non-synthetic assistant model
// and last assistant text reply.
func ReadSubagentTranscriptMeta(transcriptPath string) (model, lastAssistantText string) {
	p := strings.TrimSpace(transcriptPath)
	if p == "" {
		return "", ""
	}
	f, err := os.Open(p)
	if err != nil {
		return "", ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var lastMsgID string
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec TranscriptEntry
		if json.Unmarshal(raw, &rec) != nil || rec.IsMeta || rec.Type != "assistant" || rec.Message == nil {
			continue
		}
		m := strings.TrimSpace(rec.Message.Model)
		if strings.EqualFold(m, "<synthetic>") {
			continue
		}
		if model == "" && m != "" {
			model = m
		}
		txt := extractTranscriptAssistantText(rec.Message.Content)
		if txt != "" {
			msgID := strings.TrimSpace(rec.Message.ID)
			if msgID != "" && msgID == lastMsgID && lastAssistantText != "" {
				lastAssistantText += "\n" + txt
			} else {
				lastAssistantText = txt
			}
			lastMsgID = msgID
		}
	}
	return model, lastAssistantText
}

func extractTranscriptAssistantText(rawContent json.RawMessage) string {
	trimmed := bytes.TrimSpace(rawContent)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	if trimmed[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, strings.TrimSpace(b.Text))
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

// ParseTranscriptEntries parses non-meta `user` and `assistant` JSONL records from a buffer.
func ParseTranscriptEntries(data []byte) []TranscriptEntry {
	if len(data) == 0 {
		return nil
	}
	var out []TranscriptEntry
	for _, rawLine := range bytes.Split(data, []byte{'\n'}) {
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var entry TranscriptEntry
		if json.Unmarshal(trimmed, &entry) != nil {
			continue
		}
		if entry.IsMeta || strings.TrimSpace(entry.UUID) == "" {
			continue
		}
		if entry.Type != "assistant" && entry.Type != "user" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// ReadTranscriptFileEntries reads all non-meta `user` and `assistant` entries from a regular transcript file.
func ReadTranscriptFileEntries(txPath string) []TranscriptEntry {
	p := strings.TrimSpace(txPath)
	if p == "" {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var out []TranscriptEntry
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var entry TranscriptEntry
		if json.Unmarshal(raw, &entry) != nil || entry.IsMeta || strings.TrimSpace(entry.UUID) == "" {
			continue
		}
		if entry.Type != "assistant" && entry.Type != "user" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func resolveContainedTranscriptRoot(configDir string) (string, bool) {
	cfg := strings.TrimSpace(configDir)
	if cfg == "" {
		cfg = ResolveConfigDir("", nil)
	}
	if cfg == "" {
		return "", false
	}
	root, err := filepath.EvalSymlinks(filepath.Join(cfg, "projects"))
	if err != nil || root == "" {
		return "", false
	}
	return root, true
}

// ReadContainedWorkflowTranscript incrementally reads `<transcriptDir>/agent-<agentID>.jsonl` while
// verifying via symlink resolution and Stat/Lstat checks that the file stays confined inside `<configDir>/projects`.
func ReadContainedWorkflowTranscript(
	configDir, transcriptDir, agentID string,
	cursor TranscriptCursor,
) (lines []TranscriptEntry, nextCursor TranscriptCursor, truncated bool, ok bool) {
	cleanID := strings.TrimSpace(agentID)
	cleanDir := strings.TrimSpace(transcriptDir)
	if !transcriptAgentIDRE.MatchString(cleanID) || cleanDir == "" || !filepath.IsAbs(cleanDir) {
		return nil, cursor, false, false
	}
	root, rootOK := resolveContainedTranscriptRoot(configDir)
	if !rootOK {
		return nil, cursor, false, false
	}
	target := filepath.Join(cleanDir, "agent-"+cleanID+".jsonl")
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || !strings.EqualFold(filepath.Ext(resolved), ".jsonl") {
		return nil, cursor, false, false
	}
	if resolved != root && !strings.HasPrefix(resolved, root+string(filepath.Separator)) {
		return nil, cursor, false, false
	}

	f, err := os.Open(resolved)
	if err != nil {
		return nil, cursor, false, false
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, cursor, false, false
	}
	lstat, err := os.Lstat(resolved)
	if err != nil || !os.SameFile(st, lstat) {
		return nil, cursor, false, false
	}

	var start int64
	if cursor.FileInfo != nil && os.SameFile(cursor.FileInfo, st) && cursor.Offset >= 0 && cursor.Offset <= st.Size() {
		start = cursor.Offset
	}
	remaining := st.Size() - start
	if remaining <= 0 {
		return nil, TranscriptCursor{Offset: start, FileInfo: st}, false, true
	}
	toRead := min(remaining, int64(workflowTranscriptReadByteCap))
	buf := make([]byte, int(toRead))
	n := 0
	for n < len(buf) {
		readN, rErr := f.ReadAt(buf[n:], start+int64(n))
		n += readN
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return nil, cursor, false, false
		}
	}
	slice := buf[:n]
	lastNL := bytes.LastIndexByte(slice, '\n')
	consumed := lastNL + 1
	if lastNL < 0 {
		if n == workflowTranscriptReadByteCap {
			consumed = n
		} else {
			consumed = 0
		}
	}
	var complete []byte
	if lastNL >= 0 {
		complete = slice[:lastNL+1]
	}
	return ParseTranscriptEntries(complete), TranscriptCursor{
		Offset:   start + int64(consumed),
		FileInfo: st,
	}, remaining > workflowTranscriptReadByteCap, true
}
