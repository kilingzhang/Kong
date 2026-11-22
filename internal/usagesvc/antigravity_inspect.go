package usagesvc

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	agyPlannerResponseStepType = 15
	agyErrorStepType           = 17
	agySystemMessageStepType   = 101
	agyInvokeSubagentStepType  = 127
	agyMaxErrorPayloadBytes    = 16384
	agyMaxInvokeStepBytes      = 1024 * 1024

	agyProtoStepMetadata      = 5
	agyProtoMetaToolCall      = 4
	agyProtoPlannerResponse   = 20
	agyProtoPlannerToolCalls  = 7
	agyProtoInvokeSubagent    = 143
	agyProtoInvokeSpecs       = 9
	agyProtoInvokeResults     = 10
)

var (
	agyAPIErrorRe       = regexp.MustCompile(`(?s)Error (\d{3}), Message: (.+?), Status: ([A-Z_]+)`)
	agyQuotaExhaustedRe = regexp.MustCompile(`\breason:QUOTA_EXHAUSTED\b`)
	agyResetTimestampRe = regexp.MustCompile(`\bquotaResetTimeStamp:([^\s\]]+)`)
	agyResetDelayRe     = regexp.MustCompile(`\bquotaResetDelay:((?:\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|h|m|s))+)`)
	agyRetryDelayRe     = regexp.MustCompile(`\bretryDelay:((?:\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|h|m|s))+)`)
	agyGoDurationPartRe = regexp.MustCompile(`(\d+(?:\.\d+)?)(ns|us|µs|μs|ms|h|m|s)`)
	agySafeConvIDRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// AntigravityTurnErrorOutcome describes a quota or provider error recorded in an Antigravity trajectory DB.
type AntigravityTurnErrorOutcome struct {
	Class     string
	Code      string
	Message   string
	Retryable bool
	ResetAt   string
}

// AntigravitySubagentLaunch describes a child subagent spawned by invoke_subagent in a trajectory DB.
type AntigravitySubagentLaunch struct {
	ToolCallID     string
	ConversationID string
	LogURI         string
	Role           string
	Prompt         string
}

// AntigravityConversationSummary describes a persisted Antigravity thread summary for history import.
type AntigravityConversationSummary struct {
	ConversationID       string
	Title                string
	Preview              string
	StepCount            int64
	CreatedAtMs          int64
	LastModifiedMs       int64
	WorkspacePaths       []string
	ParentConversationID string
	AgentName            string
	AppDataDir           string
}

// InspectAntigravityMaxStepIndex returns the highest steps.idx recorded in dbPath, or -1 if absent.
func InspectAntigravityMaxStepIndex(dbPath string) (int64, error) {
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return -1, nil
		}
		return -1, err
	}
	defer db.Close()

	tbl, ok := db.table("steps")
	if !ok {
		return -1, nil
	}
	idxCol, ok := tbl.colIndex["idx"]
	if !ok {
		return -1, nil
	}
	maxIdx := int64(-1)
	err = db.scanTableCols(tbl.rootPage, idxCol, tbl.rowidAliasCol, func(rowID int64, cols []sqliteValue) error {
		var idx int64
		var valid bool
		if idxCol < len(cols) && !cols[idxCol].isNull() {
			idx, valid = cols[idxCol].int64Val()
		} else if idxCol == tbl.rowidAliasCol {
			idx, valid = rowID, true
		}
		if valid && idx > maxIdx {
			maxIdx = idx
		}
		return nil
	})
	if err != nil {
		return -1, err
	}
	return maxIdx, nil
}

func isAntigravityActiveStepStatus(status int64) bool {
	// CortexStepStatus active values observed in Antigravity trajectory DBs:
	// PENDING(1), RUNNING(2), GENERATING(8), WAITING(9), QUEUED(10).
	switch status {
	case 1, 2, 8, 9, 10:
		return true
	default:
		return false
	}
}

func antigravityPlannerPayloadHasToolCalls(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	top, err := parseProtoFields(raw)
	if err != nil {
		return false
	}
	plannerMsg, err := protoNested(top, agyProtoPlannerResponse)
	if err != nil || len(plannerMsg) == 0 {
		return false
	}
	return len(plannerMsg[agyProtoPlannerToolCalls]) > 0
}

// InspectAntigravityConversationBusy inspects steps added after afterStepIdx in an Antigravity
// trajectory DB to determine whether the conversation is still actively generating or waiting to
// respond to completed tool results / wakeup system messages. Earlier detached background steps
// (idx < latest completed PLANNER_RESPONSE) do not mark the foreground run busy.
// Returns (busy, known); known is false when dbPath is missing, unreadable, or has no steps > afterStepIdx.
func InspectAntigravityConversationBusy(dbPath string, afterStepIdx int64) (bool, bool) {
	if strings.TrimSpace(dbPath) == "" {
		return false, false
	}
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		return false, false
	}
	defer db.Close()

	tbl, ok := db.table("steps")
	if !ok {
		return false, false
	}
	idxCol, hasIdx := tbl.colIndex["idx"]
	typeCol, hasType := tbl.colIndex["step_type"]
	statusCol, hasStatus := tbl.colIndex["status"]
	payloadCol, hasPayload := tbl.colIndex["step_payload"]
	if !hasIdx || !hasType || !hasStatus {
		return false, false
	}

	prefixMax := max(idxCol, max(typeCol, statusCol))
	fullMax := prefixMax
	if hasPayload {
		fullMax = max(prefixMax, payloadCol)
	}

	sawAnyAfter := false
	anyActivePlanner := false
	maxPlannerIdx := int64(-1)
	maxPlannerHasTools := false
	maxSystemIdx := int64(-1)
	maxActiveStepIdx := int64(-1)
	maxErrorIdx := int64(-1)

	err = db.scanTableFiltered(
		tbl.rootPage,
		prefixMax,
		fullMax,
		tbl.rowidAliasCol,
		func(rowID int64, prefix []sqliteValue, serialSizes []int) bool {
			var idx int64
			var valid bool
			if idxCol < len(prefix) && !prefix[idxCol].isNull() {
				idx, valid = prefix[idxCol].int64Val()
			} else if idxCol == tbl.rowidAliasCol {
				idx, valid = rowID, true
			}
			if !valid || idx <= afterStepIdx {
				return false
			}
			if typeCol >= len(prefix) || statusCol >= len(prefix) {
				return false
			}
			st, stOK := prefix[typeCol].int64Val()
			status, statusOK := prefix[statusCol].int64Val()
			if !stOK || !statusOK {
				return false
			}
			sawAnyAfter = true
			if isAntigravityActiveStepStatus(status) && idx > maxActiveStepIdx {
				maxActiveStepIdx = idx
			}
			switch st {
			case agySystemMessageStepType:
				if idx > maxSystemIdx {
					maxSystemIdx = idx
				}
				return false
			case agyErrorStepType:
				if idx > maxErrorIdx {
					maxErrorIdx = idx
				}
				return false
			case agyPlannerResponseStepType:
				if isAntigravityActiveStepStatus(status) {
					anyActivePlanner = true
				}
				if idx >= maxPlannerIdx {
					maxPlannerIdx = idx
					maxPlannerHasTools = false
					if hasPayload && payloadCol < len(serialSizes) && serialSizes[payloadCol] <= agyMaxInvokeStepBytes {
						return true
					}
				}
				return false
			default:
				return false
			}
		},
		func(rowID int64, cols []sqliteValue) error {
			var idx int64
			if idxCol < len(cols) && !cols[idxCol].isNull() {
				idx, _ = cols[idxCol].int64Val()
			} else if idxCol == tbl.rowidAliasCol {
				idx = rowID
			}
			if idx < maxPlannerIdx || !hasPayload || payloadCol >= len(cols) {
				return nil
			}
			if raw, ok := cols[payloadCol].blobVal(); ok {
				maxPlannerHasTools = antigravityPlannerPayloadHasToolCalls(raw)
			}
			return nil
		},
	)
	if err != nil || !sawAnyAfter {
		return false, false
	}
	if maxErrorIdx > maxPlannerIdx && maxErrorIdx >= maxActiveStepIdx {
		return false, true
	}
	if anyActivePlanner || maxPlannerIdx < 0 {
		return true, true
	}
	if maxSystemIdx > maxPlannerIdx || maxActiveStepIdx > maxPlannerIdx {
		return true, true
	}
	if maxPlannerHasTools {
		return true, true
	}
	return false, true
}

// InspectAntigravityBackgroundTaskLogs scans steps after afterStepIdx in dbPath and returns a map
// of toolCallID -> local background task log path for steps that have a task_details log URI.
func InspectAntigravityBackgroundTaskLogs(dbPath string, afterStepIdx int64) (map[string]string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, nil
	}
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer db.Close()

	tbl, ok := db.table("steps")
	if !ok {
		return nil, nil
	}
	idxCol, hasIdx := tbl.colIndex["idx"]
	metaCol, hasMeta := tbl.colIndex["metadata"]
	taskCol, hasTask := tbl.colIndex["task_details"]
	if !hasIdx || !hasMeta || !hasTask {
		return nil, nil
	}

	fullMax := max(idxCol, max(metaCol, taskCol))
	var out map[string]string

	err = db.scanTableFiltered(
		tbl.rootPage,
		idxCol,
		fullMax,
		tbl.rowidAliasCol,
		func(rowID int64, prefix []sqliteValue, serialSizes []int) bool {
			var idx int64
			var valid bool
			if idxCol < len(prefix) && !prefix[idxCol].isNull() {
				idx, valid = prefix[idxCol].int64Val()
			} else if idxCol == tbl.rowidAliasCol {
				idx, valid = rowID, true
			}
			if !valid || idx <= afterStepIdx {
				return false
			}
			if taskCol >= len(serialSizes) || serialSizes[taskCol] <= 0 || serialSizes[taskCol] > agyMaxInvokeStepBytes {
				return false
			}
			if metaCol >= len(serialSizes) || serialSizes[metaCol] <= 0 || serialSizes[metaCol] > agyMaxInvokeStepBytes {
				return false
			}
			return true
		},
		func(_ int64, cols []sqliteValue) error {
			if metaCol >= len(cols) || taskCol >= len(cols) {
				return nil
			}
			metaRaw, okMeta := cols[metaCol].blobVal()
			taskRaw, okTask := cols[taskCol].blobVal()
			if !okMeta || !okTask || len(metaRaw) == 0 || len(taskRaw) == 0 {
				return nil
			}
			metaFields, mErr := parseProtoFields(metaRaw)
			if mErr != nil {
				return nil
			}
			tcMsg, tcErr := protoNested(metaFields, agyProtoMetaToolCall)
			if tcErr != nil || len(tcMsg) == 0 {
				return nil
			}
			toolCallID, _ := protoTextAt(tcMsg, 1)
			toolCallID = strings.TrimSpace(toolCallID)
			if toolCallID == "" {
				return nil
			}
			taskFields, tErr := parseProtoFields(taskRaw)
			if tErr != nil {
				return nil
			}
			logURI, _ := protoTextAt(taskFields, 2)
			logPath := antigravityFileURIToPath(logURI)
			if logPath == "" {
				return nil
			}
			if out == nil {
				out = make(map[string]string, 2)
			}
			out[toolCallID] = logPath
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func antigravityFileURIToPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "file://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		p := u.Path
		if u.Host != "" && u.Host != "localhost" {
			p = "//" + u.Host + p
		}
		if p == "" {
			return ""
		}
		return filepath.Clean(p)
	}
	if filepath.IsAbs(s) {
		return filepath.Clean(s)
	}
	return ""
}

// InspectAntigravityTurnOutcome inspects steps added after afterStepIdx in dbPath to detect hidden API/quota errors.
func InspectAntigravityTurnOutcome(dbPath string, afterStepIdx int64, stopReason string, now time.Time) *AntigravityTurnErrorOutcome {
	var lastStepType int64 = -1
	var lastPayload []byte

	if strings.TrimSpace(dbPath) != "" {
		if db, err := openSQLiteRO(dbPath); err == nil {
			defer db.Close()
			if tbl, ok := db.table("steps"); ok {
				idxCol, hasIdx := tbl.colIndex["idx"]
				typeCol, hasType := tbl.colIndex["step_type"]
				payloadCol, hasPayload := tbl.colIndex["step_payload"]
				if hasIdx && hasType && hasPayload {
					prefixMax := max(idxCol, typeCol)
					fullMax := max(prefixMax, payloadCol)
					maxSeenIdx := afterStepIdx
					_ = db.scanTableFiltered(
						tbl.rootPage,
						prefixMax,
						fullMax,
						tbl.rowidAliasCol,
						func(rowID int64, prefix []sqliteValue, serialSizes []int) bool {
							var idx int64
							var valid bool
							if idxCol < len(prefix) && !prefix[idxCol].isNull() {
								idx, valid = prefix[idxCol].int64Val()
							} else if idxCol == tbl.rowidAliasCol {
								idx, valid = rowID, true
							}
							if !valid || idx <= afterStepIdx {
								return false
							}
							if typeCol >= len(prefix) {
								return false
							}
							st, stOK := prefix[typeCol].int64Val()
							if !stOK {
								return false
							}
							if st != agyErrorStepType {
								if idx >= maxSeenIdx {
									maxSeenIdx = idx
									lastStepType = st
									lastPayload = nil
								}
								return false
							}
							if payloadCol < len(serialSizes) && serialSizes[payloadCol] > 64*1024*1024 {
								return false
							}
							return true
						},
						func(rowID int64, cols []sqliteValue) error {
							var idx int64
							if idxCol < len(cols) && !cols[idxCol].isNull() {
								idx, _ = cols[idxCol].int64Val()
							} else if idxCol == tbl.rowidAliasCol {
								idx = rowID
							}
							if idx < maxSeenIdx {
								return nil
							}
							maxSeenIdx = idx
							lastStepType = agyErrorStepType
							if payloadCol < len(cols) {
								if b, ok := cols[payloadCol].blobVal(); ok {
									if len(b) > agyMaxErrorPayloadBytes {
										b = b[:agyMaxErrorPayloadBytes]
									}
									lastPayload = append([]byte(nil), b...)
								}
							}
							return nil
						},
					)
				}
			}
		}
	}

	hasErrStep := lastStepType == agyErrorStepType
	if !hasErrStep && stopReason != "refusal" {
		return nil
	}
	text := ""
	if hasErrStep && len(lastPayload) > 0 {
		text = sanitizePrintableText(lastPayload)
	}
	apiMatch := agyAPIErrorRe.FindStringSubmatch(text)
	resetAt := extractAntigravityResetAt(text, now)

	if stopReason == "refusal" || agyQuotaExhaustedRe.MatchString(text) {
		code := "QUOTA_EXHAUSTED"
		if len(apiMatch) >= 4 && apiMatch[3] != "" {
			code = apiMatch[3]
		}
		msg := "You have reached your Antigravity quota for this period."
		if resetAt != "" {
			msg = fmt.Sprintf("You have reached your Antigravity quota for this period (resets at %s).", resetAt)
		}
		return &AntigravityTurnErrorOutcome{
			Class:     "usage_limit",
			Code:      code,
			Message:   msg,
			Retryable: true,
			ResetAt:   resetAt,
		}
	}
	if len(apiMatch) < 4 {
		return &AntigravityTurnErrorOutcome{
			Class:   "provider_error",
			Message: "Antigravity stopped this turn because of an error.",
		}
	}
	httpStatus := apiMatch[1]
	errMessage := strings.TrimSpace(apiMatch[2])
	statusCode := apiMatch[3]
	rateLimited := httpStatus == "429" || statusCode == "RESOURCE_EXHAUSTED"
	statusNum, _ := strconv.Atoi(httpStatus)
	cls := "provider_error"
	if rateLimited {
		cls = "usage_limit"
	}
	if errMessage == "" {
		errMessage = "Antigravity stopped this turn because of an upstream API error."
	}
	return &AntigravityTurnErrorOutcome{
		Class:     cls,
		Code:      statusCode,
		Message:   errMessage,
		Retryable: rateLimited || statusNum >= 500,
		ResetAt:   resetAt,
	}
}

func sanitizePrintableText(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	for len(raw) > 0 {
		r, sz := utf8.DecodeRune(raw)
		raw = raw[sz:]
		if r == utf8.RuneError && sz == 1 {
			b.WriteByte(' ')
			continue
		}
		if r == '\n' || r == '\r' || r == '\t' || r >= 0x20 {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func extractAntigravityResetAt(text string, now time.Time) string {
	if m := agyResetTimestampRe.FindStringSubmatch(text); len(m) == 2 {
		if norm := normalizeISOUTC(m[1]); norm != "" {
			return norm
		}
	}
	delayRaw := ""
	if m := agyResetDelayRe.FindStringSubmatch(text); len(m) == 2 {
		delayRaw = m[1]
	} else if m := agyRetryDelayRe.FindStringSubmatch(text); len(m) == 2 {
		delayRaw = m[1]
	}
	if delayRaw == "" {
		return ""
	}
	var totalMs float64
	for _, part := range agyGoDurationPartRe.FindAllStringSubmatch(delayRaw, -1) {
		if len(part) != 3 {
			continue
		}
		val, err := strconv.ParseFloat(part[1], 64)
		if err != nil || val <= 0 {
			continue
		}
		switch part[2] {
		case "ns":
			totalMs += val * 1e-6
		case "us", "µs", "μs":
			totalMs += val * 1e-3
		case "ms":
			totalMs += val
		case "s":
			totalMs += val * 1000
		case "m":
			totalMs += val * 60_000
		case "h":
			totalMs += val * 3_600_000
		}
	}
	if totalMs <= 0 {
		return ""
	}
	return now.UTC().Add(time.Duration(totalMs * float64(time.Millisecond))).Format(time.RFC3339)
}

// InspectAntigravitySubagentRecords reads invoke_subagent steps after afterStepIdx from dbPath.
func InspectAntigravitySubagentRecords(dbPath string, afterStepIdx int64) ([]AntigravitySubagentLaunch, error) {
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer db.Close()

	tbl, ok := db.table("steps")
	if !ok {
		return nil, nil
	}
	idxCol, hasIdx := tbl.colIndex["idx"]
	typeCol, hasType := tbl.colIndex["step_type"]
	payloadCol, hasPayload := tbl.colIndex["step_payload"]
	if !hasIdx || !hasType || !hasPayload {
		return nil, nil
	}
	prefixMax := max(idxCol, typeCol)
	fullMax := max(prefixMax, payloadCol)

	type indexedLaunches struct {
		idx   int64
		items []AntigravitySubagentLaunch
	}
	var rows []indexedLaunches
	err = db.scanTableFiltered(
		tbl.rootPage,
		prefixMax,
		fullMax,
		tbl.rowidAliasCol,
		func(rowID int64, prefix []sqliteValue, serialSizes []int) bool {
			var idx int64
			var valid bool
			if idxCol < len(prefix) && !prefix[idxCol].isNull() {
				idx, valid = prefix[idxCol].int64Val()
			} else if idxCol == tbl.rowidAliasCol {
				idx, valid = rowID, true
			}
			if !valid || idx <= afterStepIdx || typeCol >= len(prefix) {
				return false
			}
			st, stOK := prefix[typeCol].int64Val()
			if !stOK || st != agyInvokeSubagentStepType {
				return false
			}
			if payloadCol < len(serialSizes) && serialSizes[payloadCol] > agyMaxInvokeStepBytes {
				return false
			}
			return true
		},
		func(rowID int64, cols []sqliteValue) error {
			if payloadCol >= len(cols) {
				return nil
			}
			raw, ok := cols[payloadCol].blobVal()
			if !ok || len(raw) == 0 || len(raw) > agyMaxInvokeStepBytes {
				return nil
			}
			var idx int64
			if idxCol < len(cols) && !cols[idxCol].isNull() {
				idx, _ = cols[idxCol].int64Val()
			} else if idxCol == tbl.rowidAliasCol {
				idx = rowID
			}
			launches := decodeAntigravityInvokePayload(raw)
			if len(launches) > 0 {
				rows = append(rows, indexedLaunches{idx: idx, items: launches})
			}
			return nil
		},
	)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].idx < rows[j].idx })
	var out []AntigravitySubagentLaunch
	for _, r := range rows {
		out = append(out, r.items...)
	}
	return out, nil
}

func decodeAntigravityInvokePayload(raw []byte) []AntigravitySubagentLaunch {
	top, err := parseProtoFields(raw)
	if err != nil {
		return nil
	}
	invokeMsg, err := protoNested(top, agyProtoInvokeSubagent)
	if err != nil || len(invokeMsg) == 0 {
		return nil
	}
	toolCallID := ""
	if metaMsg, mErr := protoNested(top, agyProtoStepMetadata); mErr == nil && len(metaMsg) > 0 {
		if tcMsg, tcErr := protoNested(metaMsg, agyProtoMetaToolCall); tcErr == nil && len(tcMsg) > 0 {
			toolCallID, _ = protoTextAt(tcMsg, 1)
		}
	}
	specEntries := invokeMsg[agyProtoInvokeSpecs]
	resEntries := invokeMsg[agyProtoInvokeResults]
	count := min(len(specEntries), len(resEntries))
	if count == 0 && len(resEntries) > 0 {
		count = len(resEntries)
	}
	var out []AntigravitySubagentLaunch
	for i := 0; i < count; i++ {
		if !resEntries[i].isByte {
			continue
		}
		resMsg, rErr := parseProtoFields(resEntries[i].bytes)
		if rErr != nil {
			continue
		}
		convID, _ := protoTextAt(resMsg, 1)
		convID = strings.TrimSpace(convID)
		if !agySafeConvIDRe.MatchString(convID) {
			continue
		}
		logURI, _ := protoTextAt(resMsg, 2)
		var role, prompt string
		if i < len(specEntries) && specEntries[i].isByte {
			if specMsg, sErr := parseProtoFields(specEntries[i].bytes); sErr == nil {
				role, _ = protoTextAt(specMsg, 2)
				prompt, _ = protoTextAt(specMsg, 3)
			}
		}
		out = append(out, AntigravitySubagentLaunch{
			ToolCallID:     strings.TrimSpace(toolCallID),
			ConversationID: convID,
			LogURI:         strings.TrimSpace(logURI),
			Role:           strings.TrimSpace(role),
			Prompt:         strings.TrimSpace(prompt),
		})
	}
	return out
}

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
	db, err := openSQLiteRO(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	tbl, ok := db.table("conversation_summaries")
	if !ok {
		return nil, nil
	}
	idCol, hasID := tbl.colIndex["conversation_id"]
	if !hasID {
		return nil, nil
	}
	titleCol := colOrNeg1(tbl.colIndex, "title")
	previewCol := colOrNeg1(tbl.colIndex, "preview")
	stepCountCol := colOrNeg1(tbl.colIndex, "step_count")
	lastModCol := colOrNeg1(tbl.colIndex, "last_modified_time")
	wsCol := colOrNeg1(tbl.colIndex, "workspace_uris")
	parentCol := colOrNeg1(tbl.colIndex, "parent_conversation_id")
	agentCol := colOrNeg1(tbl.colIndex, "agent_name")
	appDirCol := colOrNeg1(tbl.colIndex, "app_data_dir")

	maxCol := idCol
	for _, c := range []int{titleCol, previewCol, stepCountCol, lastModCol, wsCol, parentCol, agentCol, appDirCol} {
		if c > maxCol {
			maxCol = c
		}
	}

	var out []AntigravityConversationSummary
	err = db.scanTableCols(tbl.rootPage, maxCol, tbl.rowidAliasCol, func(_ int64, cols []sqliteValue) error {
		convID := textAtCol(cols, idCol)
		if !agySafeConvIDRe.MatchString(convID) {
			return nil
		}
		stepCount := int64(0)
		if stepCountCol >= 0 && stepCountCol < len(cols) {
			stepCount, _ = cols[stepCountCol].int64Val()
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

func textAtCol(cols []sqliteValue, idx int) string {
	if idx < 0 || idx >= len(cols) || cols[idx].isNull() {
		return ""
	}
	s, _ := cols[idx].textVal()
	return s
}

func parseSQLiteTimeMs(cols []sqliteValue, idx int) int64 {
	if idx < 0 || idx >= len(cols) || cols[idx].isNull() {
		return 0
	}
	if n, ok := cols[idx].int64Val(); ok && n > 0 {
		if n < 1_000_000_000_000 {
			return n * 1000
		}
		return n
	}
	raw, _ := cols[idx].textVal()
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
