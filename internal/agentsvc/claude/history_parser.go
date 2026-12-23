//go:build !ios && !android

package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/pathfmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func extractClaudeTranscriptContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if p.Text != "" && (p.Type == "" || p.Type == "text") {
					lines = append(lines, p.Text)
				}
			}
			return strings.Join(lines, "\n")
		}
	}
	return string(trimmed)
}

// claudeResumeAt returns the message a Claude conversation must end at to hold
// exactly the kept turns, or "" when the saved conversation cannot prove it.
// total is how many turns the chat had before the cut.
//
// The last kept turn is found by its own message IDs. A turn without them (from
// an older Kong, or inherited from another conversation) may be placed by its
// number only when the saved conversation has as many turns as the chat: a
// shorter one would put the cut on a removed answer.
func claudeResumeAt(configDir, nativeSessionID string, kept []agentproto.HydrateTurn, total int) string {
	if len(kept) == 0 || strings.TrimSpace(nativeSessionID) == "" {
		return ""
	}
	st := parseClaudeTranscript(configDir, nativeSessionID)
	anchor := kept[len(kept)-1].Anchor
	if anchor != nil {
		for i, own := range st.turnUUIDs {
			if own[anchor.End] || own[anchor.Start] {
				return claudeTurnHead(st.turns, st.turnHeadUUID, i)
			}
		}
		if anchor.ThreadID == nativeSessionID {
			return ""
		}
	}
	if len(st.turns) != total {
		return ""
	}
	return claudeTurnHead(st.turns, st.turnHeadUUID, len(kept)-1)
}

func isClaudeCompactionTurn(turn agentproto.HydrateTurn) bool {
	hasCompaction := false
	for _, it := range turn.Items {
		switch it.Kind {
		case "compaction":
			hasCompaction = true
		case "user":
			cmd := strings.TrimSpace(it.Text)
			lower := strings.ToLower(cmd)
			if cmd != "" && lower != "/compact" && !strings.HasPrefix(lower, "/compact ") {
				return false
			}
		case "assistant", "command", "file_change", "mcp_tool", "web_search":
			return false
		}
	}
	return hasCompaction
}

// claudeTurnHead returns the message the turn at idx ends with. A compaction turn
// has none of its own and ends where the turn before it did (#47208).
func claudeTurnHead(turns []agentproto.HydrateTurn, heads []string, idx int) string {
	for i := idx; i >= 0 && i < len(heads); i-- {
		if id := strings.TrimSpace(heads[i]); id != "" {
			return id
		}
		if !isClaudeCompactionTurn(turns[i]) {
			return ""
		}
	}
	return ""
}

// TranscriptHasUnseenMessages inspects the tail of a Claude `.jsonl` transcript (2 MiB,
// widening to 32 MiB if anchor is not in the last 2 MiB) to detect messages appended outside
// Kong (e.g. via `claude --resume` in a terminal), matching T3 Code #38528.
// Ignores trailing incomplete lines (without `\n`) and trailing aborted/interrupted user messages.
func TranscriptHasUnseenMessages(configDir, nativeSessionID string, emittedUUIDs map[string]struct{}) bool {
	if len(emittedUUIDs) == 0 {
		return false
	}
	filePath := locateClaudeTranscriptFile(configDir, nativeSessionID)
	if filePath == "" {
		return false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return false
	}

	checkWindow := func(windowBytes int64) (anchored bool, unseen bool) {
		size := info.Size()
		start := int64(0)
		if size > windowBytes {
			start = size - windowBytes
		}
		if _, sErr := f.Seek(start, io.SeekStart); sErr != nil {
			return false, false
		}
		r := bufio.NewReaderSize(f, 64*1024)
		if start > 0 {
			// Skip partial first line when seeking mid-file.
			_, _ = r.ReadBytes('\n')
		}
		var rows []transcriptUUIDEntry
		for {
			line, rErr := r.ReadBytes('\n')
			// Drop trailing incomplete line still being flushed by another process.
			if rErr == io.EOF && len(line) > 0 && line[len(line)-1] != '\n' {
				break
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				var rec claudeTranscriptLine
				if json.Unmarshal(trimmed, &rec) == nil {
					if (rec.Type == "user" || rec.Type == "assistant") && !isHiddenClaudeTranscriptRecord(rec) && rec.UUID != "" {
						if rec.Type == "assistant" && rec.Message != nil && isClaudeSyntheticModel(rec.Message.Model) {
							// skip synthetic error frames
						} else {
							kind := rec.Type
							if rec.Type == "user" && rec.Message != nil {
								txt := extractClaudeTranscriptContent(rec.Message.Content)
								if isClaudeInterruptedToolUseText(txt) {
									kind = "interrupted_tool_use"
								} else if isClaudeInterruptedUserText(txt) {
									kind = "interrupted_user"
								}
							}
							rows = append(rows, transcriptUUIDEntry{uuid: rec.UUID, kind: kind})
						}
					}
				}
			}
			if rErr != nil {
				break
			}
		}
		rows = unwindTrailingClaudeAborts(rows)
		lastAnchorIdx := -1
		for i, row := range rows {
			if _, known := emittedUUIDs[row.uuid]; known {
				lastAnchorIdx = i
			}
		}
		if lastAnchorIdx < 0 {
			return false, false
		}
		return true, lastAnchorIdx < len(rows)-1
	}

	anchored, unseen := checkWindow(claudeTailInitialReadBytes)
	if anchored {
		return unseen
	}
	if info.Size() > claudeTailInitialReadBytes {
		anchored, unseen = checkWindow(claudeTailExpandedReadBytes)
		if anchored {
			return unseen
		}
	}
	return false
}

const (
	claudeHeaderFullScanLimit = 2 * 1024 * 1024
	claudeHeaderHeadMinBytes  = 64 * 1024
	claudeHeaderHeadMaxBytes  = 2 * 1024 * 1024
	claudeHeaderTailScanBytes = 512 * 1024
	claudeTranscriptCacheCap  = 4096
)

type claudeTranscriptCacheEntry struct {
	size            int64
	modTimeUnixNano int64
	ok              bool
	summary         ExternalClaudeThreadSummary
}

var claudeTranscriptCache struct {
	mu      sync.RWMutex
	entries map[string]claudeTranscriptCacheEntry
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func inspectClaudeTranscriptCached(filePath, fileSessionID string, size, modTimeUnixNano int64) (ExternalClaudeThreadSummary, bool) {
	claudeTranscriptCache.mu.RLock()
	entry, hit := claudeTranscriptCache.entries[filePath]
	claudeTranscriptCache.mu.RUnlock()
	if hit && entry.size == size && entry.modTimeUnixNano == modTimeUnixNano {
		return entry.summary, entry.ok
	}
	summary, ok := inspectClaudeTranscriptHeader(filePath, fileSessionID, time.Unix(0, modTimeUnixNano).UnixMilli())
	claudeTranscriptCache.mu.Lock()
	if claudeTranscriptCache.entries == nil {
		claudeTranscriptCache.entries = make(map[string]claudeTranscriptCacheEntry)
	} else if len(claudeTranscriptCache.entries) >= claudeTranscriptCacheCap {
		clear(claudeTranscriptCache.entries)
	}
	claudeTranscriptCache.entries[filePath] = claudeTranscriptCacheEntry{
		size:            size,
		modTimeUnixNano: modTimeUnixNano,
		ok:              ok,
		summary:         summary,
	}
	claudeTranscriptCache.mu.Unlock()
	return summary, ok
}

// ListExternalClaudeTranscripts scans `<configDir>/projects/*/*.jsonl` for Claude Code sessions
// whose working directory (or linked git worktree main checkout root) matches targetCwd.
func ListExternalClaudeTranscripts(configDir, targetCwd string) []ExternalClaudeThreadSummary {
	if strings.TrimSpace(configDir) == "" {
		return nil
	}
	cleanTarget := ""
	targetMainRoot := ""
	if strings.TrimSpace(targetCwd) != "" {
		cleanTarget = filepath.Clean(targetCwd)
		if resolved, err := filepath.EvalSymlinks(cleanTarget); err == nil {
			cleanTarget = resolved
		}
		targetMainRoot = pathfmt.MainCheckoutRoot(cleanTarget)
	}
	projectsDir := filepath.Join(configDir, "projects")
	projEntries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	type resolvedCwdEntry struct {
		clean    string
		mainRoot string
	}
	cwdCache := make(map[string]resolvedCwdEntry)
	resolveCwd := func(raw string) (string, string) {
		if cached, ok := cwdCache[raw]; ok {
			return cached.clean, cached.mainRoot
		}
		c := filepath.Clean(raw)
		if resolved, rErr := filepath.EvalSymlinks(c); rErr == nil {
			c = resolved
		}
		cMain := pathfmt.MainCheckoutRoot(c)
		cwdCache[raw] = resolvedCwdEntry{clean: c, mainRoot: cMain}
		return c, cMain
	}
	var out []ExternalClaudeThreadSummary
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		pDir := filepath.Join(projectsDir, pe.Name())
		files, err := os.ReadDir(pDir)
		if err != nil {
			continue
		}
		for _, fe := range files {
			if fe.IsDir() || !strings.HasSuffix(fe.Name(), ".jsonl") {
				continue
			}
			sid := strings.TrimSuffix(fe.Name(), ".jsonl")
			full := filepath.Join(pDir, fe.Name())
			info, stErr := fe.Info()
			if stErr != nil || info.Size() == 0 {
				continue
			}
			summary, ok := inspectClaudeTranscriptCached(full, sid, info.Size(), info.ModTime().UnixNano())
			if !ok {
				continue
			}
			if cleanTarget != "" {
				c, cMain := resolveCwd(summary.Cwd)
				matches := agentsvc.EqualCleanPaths(c, cleanTarget) ||
					(targetMainRoot != "" && cMain != "" && agentsvc.EqualCleanPaths(targetMainRoot, cMain))
				if !matches {
					continue
				}
			}
			out = append(out, summary)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAtMs > out[j].UpdatedAtMs
	})
	return out
}

// inspectClaudeTranscriptHeader scans the transcript using a byte-level O(1)-memory JSON
// scanner that skips arbitrarily large strings (e.g. multi-MB base64 images) without heap
// allocation, scanning head+tail on multi-MB transcripts so EOF `customTitle`, `aiTitle`,
// `model`, and `sessionId` are captured without reading gigabytes of middle tool output.
func inspectClaudeTranscriptHeader(filePath, fileSessionID string, modTimeMs int64) (ExternalClaudeThreadSummary, bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return ExternalClaudeThreadSummary{}, false
	}
	defer f.Close()

	var fileSize int64
	if info, stErr := f.Stat(); stErr == nil {
		fileSize = info.Size()
	}

	var (
		sessionID      string
		cwd            string
		customTitle    string
		aiTitle        string
		firstTitle     string
		model          string
		hasRealMsg     bool
		hasNonBareUser bool
		hasRealAssist  bool
	)

	applyRec := func(rec projectedHeaderLine) {
		if sessionID == "" && claudeUUIDRE.MatchString(rec.sessionID) {
			sessionID = rec.sessionID
		}
		if cwd == "" && rec.cwd != "" {
			cwd = rec.cwd
		}
		if rec.customTitle != "" {
			customTitle = rec.customTitle
		}
		if rec.aiTitle != "" {
			aiTitle = rec.aiTitle
		}
		if rec.model != "" && !isClaudeSyntheticModel(rec.model) {
			model = rec.model
		}
		if rec.hidden {
			return
		}
		switch rec.typ {
		case "user":
			cleaned, isBare := cleanClaudeTranscriptUserTextWithKind(rec.userText)
			if cleaned != "" && !isClaudeInterruptedUserText(cleaned) {
				if !isBare {
					hasNonBareUser = true
					hasRealMsg = true
					if firstTitle == "" {
						firstTitle = agentsvc.DeriveSessionTitle(cleaned)
					}
				}
			} else if rec.hasMedia {
				hasNonBareUser = true
				hasRealMsg = true
			}
		case "assistant":
			if !isClaudeSyntheticModel(rec.model) {
				hasRealAssist = true
				hasRealMsg = true
			}
		}
	}

	cr := &countingReader{r: f}
	r := bufio.NewReaderSize(cr, 64*1024)
	stoppedEarly := false
	for {
		rec, ok, eof := readProjectedClaudeHeaderLine(r)
		if ok {
			applyRec(rec)
		}
		if eof {
			break
		}
		if fileSize > claudeHeaderFullScanLimit {
			pos := cr.n - int64(r.Buffered())
			if fileSize-pos > claudeHeaderTailScanBytes &&
				((cwd != "" && hasRealMsg && firstTitle != "" && model != "" && pos >= claudeHeaderHeadMinBytes) ||
					(cwd != "" && hasRealMsg && pos >= claudeHeaderHeadMaxBytes) ||
					pos >= claudeHeaderHeadMaxBytes*2) {
				stoppedEarly = true
				break
			}
		}
	}
	if stoppedEarly {
		if _, sErr := f.Seek(fileSize-claudeHeaderTailScanBytes, io.SeekStart); sErr == nil {
			tr := bufio.NewReaderSize(f, 64*1024)
			_, _ = tr.ReadBytes('\n')
			for {
				rec, ok, eof := readProjectedClaudeHeaderLine(tr)
				if ok {
					applyRec(rec)
				}
				if eof {
					break
				}
			}
		}
	}
	// Reject empty, bare-command-only, or `<synthetic>`-only transcripts.
	if !hasRealMsg || (!hasNonBareUser && !hasRealAssist) {
		return ExternalClaudeThreadSummary{}, false
	}
	effSID := sessionID
	if effSID == "" {
		effSID = fileSessionID
	}
	title := agentsvc.FirstNonEmptyString(customTitle, aiTitle, firstTitle)
	return ExternalClaudeThreadSummary{
		SessionID:   effSID,
		Cwd:         cwd,
		Title:       title,
		Model:       model,
		UpdatedAtMs: modTimeMs,
		FilePath:    filePath,
	}, true
}

type projectedHeaderLine struct {
	typ         string
	sessionID   string
	cwd         string
	customTitle string
	aiTitle     string
	model       string
	userText    string
	hasMedia    bool
	hidden      bool
}

// Byte-level O(1)-memory JSON line projector: skips huge base64 strings directly from *bufio.Reader
// without allocating them on the Go heap (unlike encoding/json.Decoder.Token which allocates strings).
type jsonLineScanner struct {
	r   *bufio.Reader
	eof bool
	eol bool
}

func (s *jsonLineScanner) readByte() (byte, bool) {
	if s.eol || s.eof {
		return 0, false
	}
	b, err := s.r.ReadByte()
	if err != nil {
		s.eof = true
		s.eol = true
		return 0, false
	}
	if b == '\n' {
		s.eol = true
		return 0, false
	}
	return b, true
}

func (s *jsonLineScanner) unreadByte() {
	if !s.eol && !s.eof {
		_ = s.r.UnreadByte()
	}
}

func (s *jsonLineScanner) drainLine() {
	for !s.eol && !s.eof {
		_, _ = s.readByte()
	}
}

func (s *jsonLineScanner) skipWS() (byte, bool) {
	for {
		b, ok := s.readByte()
		if !ok {
			return 0, false
		}
		if b == ' ' || b == '\t' || b == '\r' {
			continue
		}
		return b, true
	}
}

// readString reads a JSON string up to maxBytes (dropping excess bytes in O(1) memory).
// Expects the opening '"' to have already been consumed.
func (s *jsonLineScanner) readString(maxBytes int) (string, bool) {
	var buf []byte
	if maxBytes > 0 {
		buf = make([]byte, 0, min(maxBytes, 256))
	}
	truncated := false
	for {
		b, ok := s.readByte()
		if !ok {
			return "", false
		}
		if b == '"' {
			if maxBytes <= 0 {
				return "", true
			}
			if !truncated {
				// Use json.Unmarshal on the quoted slice for exact UTF-8 / \uXXXX handling.
				quoted := make([]byte, 0, len(buf)+2)
				quoted = append(quoted, '"')
				quoted = append(quoted, buf...)
				quoted = append(quoted, '"')
				var out string
				if json.Unmarshal(quoted, &out) == nil {
					return out, true
				}
			}
			return string(buf), true
		}
		if b == '\\' {
			esc, ok := s.readByte()
			if !ok {
				return "", false
			}
			if maxBytes > 0 && !truncated {
				if len(buf)+2 <= maxBytes {
					buf = append(buf, '\\', esc)
				} else {
					truncated = true
				}
			}
			continue
		}
		if maxBytes > 0 && !truncated {
			if len(buf) < maxBytes {
				buf = append(buf, b)
			} else {
				truncated = true
			}
		}
	}
}

// skipValue skips any JSON value in O(1) memory without heap allocation.
func (s *jsonLineScanner) skipValue(first byte) bool {
	switch first {
	case '"':
		_, ok := s.readString(0)
		return ok
	case '{', '[':
		depth := 1
		for depth > 0 {
			b, ok := s.readByte()
			if !ok {
				return false
			}
			switch b {
			case '"':
				if _, sok := s.readString(0); !sok {
					return false
				}
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		return true
	default:
		// number, true, false, null
		for {
			b, ok := s.readByte()
			if !ok {
				return true
			}
			if b == ',' || b == '}' || b == ']' || b == ' ' || b == '\t' || b == '\r' {
				s.unreadByte()
				return true
			}
		}
	}
}

func (s *jsonLineScanner) readBool(first byte) (bool, bool) {
	if first == 't' {
		for _, want := range []byte("rue") {
			b, ok := s.readByte()
			if !ok || b != want {
				return false, false
			}
		}
		return true, true
	}
	if first == 'f' {
		for _, want := range []byte("alse") {
			b, ok := s.readByte()
			if !ok || b != want {
				return false, false
			}
		}
		return false, true
	}
	return false, s.skipValue(first)
}

func readProjectedClaudeHeaderLine(r *bufio.Reader) (projectedHeaderLine, bool, bool) {
	// Skip leading whitespace / blank lines.
	for {
		b, err := r.ReadByte()
		if err != nil {
			return projectedHeaderLine{}, false, true
		}
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			continue
		}
		if b != '{' {
			for {
				c, lErr := r.ReadByte()
				if lErr != nil {
					return projectedHeaderLine{}, false, true
				}
				if c == '\n' {
					break
				}
			}
			return projectedHeaderLine{}, false, false
		}
		break
	}

	sc := &jsonLineScanner{r: r}
	var out projectedHeaderLine
	const maxFieldBytes = 4096

	for {
		b, ok := sc.skipWS()
		if !ok || b == '}' {
			break
		}
		if b == ',' {
			continue
		}
		if b != '"' {
			sc.drainLine()
			break
		}
		key, kok := sc.readString(128)
		if !kok {
			sc.drainLine()
			break
		}
		colon, cok := sc.skipWS()
		if !cok || colon != ':' {
			sc.drainLine()
			break
		}
		valStart, vok := sc.skipWS()
		if !vok {
			sc.drainLine()
			break
		}
		switch key {
		case "type":
			if valStart == '"' {
				if v, sok := sc.readString(64); sok {
					out.typ = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "sessionId":
			if valStart == '"' {
				if v, sok := sc.readString(128); sok {
					out.sessionID = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "cwd":
			if valStart == '"' {
				if v, sok := sc.readString(maxFieldBytes); sok {
					out.cwd = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "customTitle":
			if valStart == '"' {
				if v, sok := sc.readString(maxFieldBytes); sok {
					out.customTitle = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "aiTitle":
			if valStart == '"' {
				if v, sok := sc.readString(maxFieldBytes); sok {
					out.aiTitle = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "isMeta", "isSidechain", "isCompactSummary":
			if bv, bok := sc.readBool(valStart); bok && bv {
				out.hidden = true
			}
		case "message":
			if valStart == '{' {
				scanProjectedMessageObject(sc, &out)
			} else {
				sc.skipValue(valStart)
			}
		default:
			if !sc.skipValue(valStart) {
				sc.drainLine()
				return out, out.typ != "" || out.cwd != "" || out.customTitle != "" || out.aiTitle != "", sc.eof
			}
		}
	}
	sc.drainLine()
	return out, out.typ != "" || out.cwd != "" || out.customTitle != "" || out.aiTitle != "", sc.eof
}

func scanProjectedMessageObject(sc *jsonLineScanner, out *projectedHeaderLine) {
	for {
		b, ok := sc.skipWS()
		if !ok || b == '}' {
			return
		}
		if b == ',' {
			continue
		}
		if b != '"' {
			return
		}
		key, kok := sc.readString(64)
		if !kok {
			return
		}
		colon, cok := sc.skipWS()
		if !cok || colon != ':' {
			return
		}
		valStart, vok := sc.skipWS()
		if !vok {
			return
		}
		switch key {
		case "model":
			if valStart == '"' {
				if v, sok := sc.readString(256); sok {
					out.model = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "content":
			if valStart == '"' {
				if v, sok := sc.readString(4096); sok {
					out.userText = v
				}
			} else if valStart == '[' {
				scanProjectedMessageContentArray(sc, out)
			} else {
				sc.skipValue(valStart)
			}
		default:
			if !sc.skipValue(valStart) {
				return
			}
		}
	}
}

func scanProjectedMessageContentArray(sc *jsonLineScanner, out *projectedHeaderLine) {
	var texts []string
	for {
		b, ok := sc.skipWS()
		if !ok || b == ']' {
			break
		}
		if b == ',' {
			continue
		}
		if b != '{' {
			if !sc.skipValue(b) {
				break
			}
			continue
		}
		var bType, bText string
		for {
			kb, kok := sc.skipWS()
			if !kok || kb == '}' {
				break
			}
			if kb == ',' {
				continue
			}
			if kb != '"' {
				break
			}
			key, keok := sc.readString(64)
			if !keok {
				break
			}
			colon, cok := sc.skipWS()
			if !cok || colon != ':' {
				break
			}
			valStart, vok := sc.skipWS()
			if !vok {
				break
			}
			switch key {
			case "type":
				if valStart == '"' {
					if v, sok := sc.readString(64); sok {
						bType = v
					}
				} else {
					sc.skipValue(valStart)
				}
			case "text":
				if valStart == '"' {
					if v, sok := sc.readString(4096); sok {
						bText = v
					}
				} else {
					sc.skipValue(valStart)
				}
			default:
				// Skip `source.data` base64 payloads directly in O(1) memory!
				if !sc.skipValue(valStart) {
					return
				}
			}
		}
		if bType == "text" && strings.TrimSpace(bText) != "" {
			texts = append(texts, bText)
		} else if bType == "image" || bType == "document" {
			out.hasMedia = true
		}
	}
	if len(texts) > 0 {
		out.userText = strings.Join(texts, "\n")
	}
}

var _ = strconv.Itoa
