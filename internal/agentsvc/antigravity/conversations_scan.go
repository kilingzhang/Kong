//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"errors"
	"kong/internal/sqlitero"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ScanAntigravityConversationSummaries discovers Antigravity conversations across Kong's ACP profiles and user ~/.gemini roots.
func ScanAntigravityConversationSummaries(stateDir, homeDir string) ([]AntigravityConversationSummary, error) {
	if strings.TrimSpace(homeDir) == "" {
		homeDir, _ = os.UserHomeDir()
	}
	var appDirs []string
	appendGlob := func(pattern string) {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return
		}
		sort.Strings(matches)
		appDirs = append(appDirs, matches...)
	}
	if strings.TrimSpace(stateDir) != "" {
		appendGlob(filepath.Join(stateDir, "providers", "antigravity", "*", "antigravity-acp"))
	}
	if strings.TrimSpace(homeDir) != "" {
		for _, name := range []string{"antigravity-cli", "antigravity", "antigravity-ide"} {
			appDirs = append(appDirs, filepath.Join(homeDir, ".gemini", name))
		}
		appDirs = append(appDirs, filepath.Join(homeDir, ".config", "antigravity"))
	}

	seenDirs := make(map[string]bool)
	byConvID := make(map[string]AntigravityConversationSummary)
	var order []string

	upsert := func(sum AntigravityConversationSummary) {
		if !agySafeConvIDRe.MatchString(sum.ConversationID) {
			return
		}
		prev, exists := byConvID[sum.ConversationID]
		if !exists {
			order = append(order, sum.ConversationID)
			byConvID[sum.ConversationID] = sum
			return
		}
		if sum.LastModifiedMs > prev.LastModifiedMs || (prev.Title == "" && sum.Title != "") {
			if sum.Title == "" {
				sum.Title = prev.Title
			}
			if sum.Preview == "" {
				sum.Preview = prev.Preview
			}
			if len(sum.WorkspacePaths) == 0 {
				sum.WorkspacePaths = prev.WorkspacePaths
			}
			if sum.AppDataDir == "" {
				sum.AppDataDir = prev.AppDataDir
			}
			byConvID[sum.ConversationID] = sum
		}
	}

	for _, rawDir := range appDirs {
		absDir, err := filepath.Abs(rawDir)
		if err != nil {
			absDir = filepath.Clean(rawDir)
		}
		canonDir := absDir
		if real, rErr := filepath.EvalSymlinks(absDir); rErr == nil {
			canonDir = real
		}
		if seenDirs[canonDir] {
			continue
		}
		seenDirs[canonDir] = true

		sumDB := filepath.Join(canonDir, "conversation_summaries.db")
		if summaries, sErr := readConversationSummariesDB(sumDB, canonDir); sErr == nil {
			for _, s := range summaries {
				upsert(s)
			}
		}
		// Also inspect conversations/*.meta produced by `agy acp` in case conversation_summaries.db hasn't indexed them yet.
		metaGlob := filepath.Join(canonDir, "conversations", "*.meta")
		if metaFiles, mErr := filepath.Glob(metaGlob); mErr == nil {
			for _, mf := range metaFiles {
				if sum, ok := readConversationMetaSummary(mf, canonDir); ok {
					upsert(sum)
				}
			}
		}
	}

	out := make([]AntigravityConversationSummary, 0, len(order))
	for _, id := range order {
		out = append(out, byConvID[id])
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].LastModifiedMs > out[j].LastModifiedMs
	})
	return out, nil
}

func readConversationSummariesDB(dbPath, defaultAppDir string) ([]AntigravityConversationSummary, error) {
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	tbl, ok := db.Table("conversation_summaries")
	if !ok {
		return nil, nil
	}
	idCol, hasID := tbl.ColIndex["conversation_id"]
	if !hasID {
		return nil, nil
	}
	titleCol := colOrNeg1(tbl.ColIndex, "title")
	previewCol := colOrNeg1(tbl.ColIndex, "preview")
	stepCountCol := colOrNeg1(tbl.ColIndex, "step_count")
	lastModCol := colOrNeg1(tbl.ColIndex, "last_modified_time")
	wsCol := colOrNeg1(tbl.ColIndex, "workspace_uris")
	parentCol := colOrNeg1(tbl.ColIndex, "parent_conversation_id")
	agentCol := colOrNeg1(tbl.ColIndex, "agent_name")
	appDirCol := colOrNeg1(tbl.ColIndex, "app_data_dir")

	maxCol := idCol
	for _, c := range []int{titleCol, previewCol, stepCountCol, lastModCol, wsCol, parentCol, agentCol, appDirCol} {
		if c > maxCol {
			maxCol = c
		}
	}

	var out []AntigravityConversationSummary
	err = db.ScanTableCols(tbl.RootPage, maxCol, tbl.RowidAliasCol, func(_ int64, cols []sqlitero.Value) error {
		convID := textAtCol(cols, idCol)
		if !agySafeConvIDRe.MatchString(convID) {
			return nil
		}
		stepCount := int64(0)
		if stepCountCol >= 0 && stepCountCol < len(cols) {
			stepCount, _ = cols[stepCountCol].Int64()
		}
		lastModMs := parseSQLiteTimeMs(cols, lastModCol)
		wsPaths := parseWorkspaceURIs(textAtCol(cols, wsCol))
		appDir := strings.TrimSpace(textAtCol(cols, appDirCol))
		if appDir == "" {
			appDir = defaultAppDir
		}
		out = append(out, AntigravityConversationSummary{
			ConversationID:       convID,
			Title:                strings.TrimSpace(textAtCol(cols, titleCol)),
			Preview:              strings.TrimSpace(textAtCol(cols, previewCol)),
			StepCount:            stepCount,
			CreatedAtMs:          lastModMs,
			LastModifiedMs:       lastModMs,
			WorkspacePaths:       wsPaths,
			ParentConversationID: strings.TrimSpace(textAtCol(cols, parentCol)),
			AgentName:            strings.TrimSpace(textAtCol(cols, agentCol)),
			AppDataDir:           appDir,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func readConversationMetaSummary(metaPath, appDir string) (AntigravityConversationSummary, bool) {
	base := filepath.Base(metaPath)
	convID := strings.TrimSuffix(base, ".meta")
	if !agySafeConvIDRe.MatchString(convID) {
		return AntigravityConversationSummary{}, false
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return AntigravityConversationSummary{}, false
	}
	var doc struct {
		Cwd       string `json:"cwd"`
		Title     string `json:"title"`
		Name      string `json:"name"`
		CreatedAt string `json:"createdAt"`
		UpdatedAt string `json:"updatedAt"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return AntigravityConversationSummary{}, false
	}
	st, _ := os.Stat(metaPath)
	var modMs int64
	if st != nil {
		modMs = st.ModTime().UnixMilli()
	}
	if ts := parseAnyTimestampMs(doc.UpdatedAt); ts > 0 {
		modMs = ts
	}
	createdMs := modMs
	if ts := parseAnyTimestampMs(doc.CreatedAt); ts > 0 {
		createdMs = ts
	}
	var ws []string
	if cleanCwd := strings.TrimSpace(doc.Cwd); cleanCwd != "" {
		ws = []string{filepath.Clean(cleanCwd)}
	}
	title := strings.TrimSpace(doc.Title)
	if title == "" {
		title = strings.TrimSpace(doc.Name)
	}
	return AntigravityConversationSummary{
		ConversationID: convID,
		Title:          title,
		CreatedAtMs:    createdMs,
		LastModifiedMs: modMs,
		WorkspacePaths: ws,
		AppDataDir:     appDir,
	}, true
}

func colOrNeg1(m map[string]int, name string) int {
	if idx, ok := m[name]; ok {
		return idx
	}
	return -1
}

func textAtCol(cols []sqlitero.Value, idx int) string {
	if idx < 0 || idx >= len(cols) || cols[idx].IsNull() {
		return ""
	}
	s, _ := cols[idx].Text()
	return s
}

func parseSQLiteTimeMs(cols []sqlitero.Value, idx int) int64 {
	if idx < 0 || idx >= len(cols) || cols[idx].IsNull() {
		return 0
	}
	if n, ok := cols[idx].Int64(); ok && n > 0 {
		if n < 1_000_000_000_000 {
			return n * 1000
		}
		return n
	}
	raw, _ := cols[idx].Text()
	return parseAnyTimestampMs(raw)
}

func parseAnyTimestampMs(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		if n < 1_000_000_000_000 {
			return n * 1000
		}
		return n
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func parseWorkspaceURIs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var items []string
	if strings.HasPrefix(raw, "[") {
		_ = json.Unmarshal([]byte(raw), &items)
	}
	if len(items) == 0 {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == '\n' || r == '\r' || r == ';'
		}) {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				items = append(items, trimmed)
			}
		}
	}
	seen := make(map[string]bool, len(items))
	var out []string
	for _, item := range items {
		p := uriOrPathToFilePath(item)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func uriOrPathToFilePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		p, err := url.PathUnescape(u.Path)
		if err != nil {
			p = u.Path
		}
		if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		if p == "" {
			return ""
		}
		return filepath.Clean(p)
	}
	if strings.Contains(raw, "://") {
		return ""
	}
	return filepath.Clean(raw)
}

type antigravitySummaryRunState struct {
	Found        bool
	StepCount    int64
	Status       string
	NotFullyIdle bool
	Killed       bool
}

var errAntigravitySummaryFound = errors.New("antigravity summary found")

func lookupAntigravityConversationSummaryRunState(dbPath string) antigravitySummaryRunState {
	cleanPath := strings.TrimSpace(dbPath)
	if cleanPath == "" {
		return antigravitySummaryRunState{}
	}
	convDir := filepath.Dir(cleanPath)
	if filepath.Base(convDir) != "conversations" {
		return antigravitySummaryRunState{}
	}
	base := filepath.Base(cleanPath)
	if !strings.HasSuffix(base, ".db") {
		return antigravitySummaryRunState{}
	}
	convID := strings.TrimSuffix(base, ".db")
	if !isSafeAntigravityThreadID(convID) {
		return antigravitySummaryRunState{}
	}

	sumDB := filepath.Join(filepath.Dir(convDir), "conversation_summaries.db")
	db, err := sqlitero.Open(sumDB)
	if err != nil {
		return antigravitySummaryRunState{}
	}
	defer db.Close()

	tbl, ok := db.Table("conversation_summaries")
	if !ok {
		return antigravitySummaryRunState{}
	}
	idCol, hasID := tbl.ColIndex["conversation_id"]
	if !hasID {
		return antigravitySummaryRunState{}
	}
	stepCountCol := colOrNeg1(tbl.ColIndex, "step_count")
	statusCol := colOrNeg1(tbl.ColIndex, "status")
	notFullyIdleCol := colOrNeg1(tbl.ColIndex, "not_fully_idle")
	killedCol := colOrNeg1(tbl.ColIndex, "killed")

	fullMax := idCol
	for _, c := range []int{stepCountCol, statusCol, notFullyIdleCol, killedCol} {
		if c > fullMax {
			fullMax = c
		}
	}

	var out antigravitySummaryRunState
	err = db.ScanTableFiltered(
		tbl.RootPage,
		idCol,
		fullMax,
		tbl.RowidAliasCol,
		func(_ int64, prefix []sqlitero.Value, _ []int) bool {
			return textAtCol(prefix, idCol) == convID
		},
		func(_ int64, cols []sqlitero.Value) error {
			stepCount := int64(0)
			if stepCountCol >= 0 && stepCountCol < len(cols) {
				stepCount, _ = cols[stepCountCol].Int64()
			}
			out = antigravitySummaryRunState{
				Found:        true,
				StepCount:    stepCount,
				Status:       strings.TrimSpace(textAtCol(cols, statusCol)),
				NotFullyIdle: boolAtCol(cols, notFullyIdleCol),
				Killed:       boolAtCol(cols, killedCol),
			}
			return errAntigravitySummaryFound
		},
	)
	if err != nil && !errors.Is(err, errAntigravitySummaryFound) {
		return antigravitySummaryRunState{}
	}
	return out
}

func boolAtCol(cols []sqlitero.Value, idx int) bool {
	if idx < 0 || idx >= len(cols) || cols[idx].IsNull() {
		return false
	}
	if n, ok := cols[idx].Int64(); ok {
		return n != 0
	}
	s := strings.TrimSpace(textAtCol(cols, idx))
	return strings.EqualFold(s, "true") || s == "1"
}

func antigravityToolStepStatusString(stepStatus int64) string {
	switch stepStatus {
	case 3:
		return "completed"
	case 4:
		return "failed"
	default:
		return "interrupted"
	}
}

// InspectAntigravityToolStepStatus checks whether toolCallID in dbPath (added after afterStepIdx)
// has transitioned to a terminal step status, or (when allowSummaryIdle is true) whether the
// conversation summary DB already reports the conversation killed or fully idle.
func InspectAntigravityToolStepStatus(dbPath string, afterStepIdx int64, toolCallID string, allowSummaryIdle bool) (string, bool) {
	wantID := strings.TrimSpace(toolCallID)
	if strings.TrimSpace(dbPath) == "" || wantID == "" {
		return "", false
	}
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		if allowSummaryIdle {
			if sum := lookupAntigravityConversationSummaryRunState(dbPath); sum.Found && sum.Killed {
				return "interrupted", true
			}
		}
		return "", false
	}
	defer db.Close()

	tbl, ok := db.Table("steps")
	if !ok {
		return "", false
	}
	idxCol, hasIdx := tbl.ColIndex["idx"]
	statusCol, hasStatus := tbl.ColIndex["status"]
	metaCol, hasMeta := tbl.ColIndex["metadata"]
	if !hasIdx || !hasStatus || !hasMeta {
		return "", false
	}

	prefixMax := max(idxCol, statusCol)
	fullMax := max(prefixMax, metaCol)
	maxSeenIdx := int64(-1)
	matched := false
	matchedStatus := int64(0)

	_ = db.ScanTableFiltered(
		tbl.RootPage,
		prefixMax,
		fullMax,
		tbl.RowidAliasCol,
		func(rowID int64, prefix []sqlitero.Value, serialSizes []int) bool {
			idx, valid := antigravityStepIdxFromCols(prefix, idxCol, tbl.RowidAliasCol, rowID)
			if !valid || idx <= afterStepIdx {
				return false
			}
			if idx > maxSeenIdx {
				maxSeenIdx = idx
			}
			if metaCol >= len(serialSizes) || serialSizes[metaCol] <= 0 || serialSizes[metaCol] > agyMaxInvokeStepBytes {
				return false
			}
			return true
		},
		func(_ int64, cols []sqlitero.Value) error {
			if statusCol >= len(cols) || metaCol >= len(cols) {
				return nil
			}
			metaRaw, okMeta := cols[metaCol].Blob()
			if !okMeta || len(metaRaw) == 0 {
				return nil
			}
			if extractAntigravityToolCallIDFromMeta(metaRaw) != wantID {
				return nil
			}
			if st, ok := cols[statusCol].Int64(); ok {
				matched = true
				matchedStatus = st
			}
			return nil
		},
	)
	if matched && !isAntigravityActiveStepStatus(matchedStatus) {
		return antigravityToolStepStatusString(matchedStatus), true
	}
	if allowSummaryIdle {
		if sum := lookupAntigravityConversationSummaryRunState(dbPath); sum.Found && (maxSeenIdx < 0 || sum.StepCount >= maxSeenIdx+1) {
			if sum.Killed {
				return "interrupted", true
			}
			if strings.EqualFold(sum.Status, "CASCADE_RUN_STATUS_IDLE") && !sum.NotFullyIdle {
				return "completed", true
			}
		}
	}
	return "", false
}
