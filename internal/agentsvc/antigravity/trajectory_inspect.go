//go:build !ios && !android

package antigravity

import (
	"fmt"
	"kong/internal/protowire"
	"kong/internal/sqlitero"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	agyPlannerResponseStepType = 15
	agyErrorStepType           = 17
	agySystemMessageStepType   = 101
	agyInvokeSubagentStepType  = 127
	agyGenericStepType         = 132
	agyMaxErrorPayloadBytes    = 64 * 1024
	agyMaxInvokeStepBytes      = 1024 * 1024

	agyProtoStepMetadata        = 5
	agyProtoMetaToolCall        = 4
	agyProtoPlannerResponse     = 20
	agyProtoPlannerToolCalls    = 7
	agyProtoErrorMessage        = 24
	agyProtoErrorDetails        = 3
	agyProtoErrorUserMessage    = 1
	agyProtoErrorShortError     = 2
	agyProtoErrorRawJSON        = 5
	agyProtoErrorHTTPCode       = 7
	agyProtoErrorFormattedError = 9
	agyProtoGenericStep         = 140
	agyProtoGenericInputs       = 1
	agyProtoGenericResult       = 2
	agyProtoGenericResultText   = 1
	agyProtoGenericResultAny    = 6
	agyProtoInvokeSubagent      = 143
	agyProtoInvokeSpecs         = 9
	agyProtoInvokeResults       = 10
	agyInvokeSubagentTypeURL    = "type.googleapis.com/exa.cortex.core.tools.InvokeSubagent"
)

var (
	agyAPIErrorRe           = regexp.MustCompile(`(?s)Error (\d{3}), Message: (.+?), Status: ([A-Z_]+)`)
	agyStatusCodeErrorRe    = regexp.MustCompile(`([A-Z][A-Z0-9_]+)\s*\(code\s+(\d{3})\):\s*(.+)`)
	agyQuotaExhaustedRe     = regexp.MustCompile(`\breason:QUOTA_EXHAUSTED\b`)
	agyInvalidThinkingSigRe = regexp.MustCompile(`\bmessages\.\d+\.content\.\d+(?:\.thinking\.signature: Field required|: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block)`)
	agyResetTimestampRe     = regexp.MustCompile(`\bquotaResetTimeStamp:([^\s\]]+)`)
	agyResetDelayRe         = regexp.MustCompile(`\bquotaResetDelay:((?:\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|h|m|s))+)`)
	agyRetryDelayRe         = regexp.MustCompile(`\bretryDelay:((?:\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|h|m|s))+)`)
	agyResetsInRe           = regexp.MustCompile(`\bResets in ((?:\d+(?:\.\d+)?(?:ns|us|µs|μs|ms|h|m|s))+)`)
	agyGoDurationPartRe     = regexp.MustCompile(`(\d+(?:\.\d+)?)(ns|us|µs|μs|ms|h|m|s)`)
	agyRetriesRemainingRe   = regexp.MustCompile(`(?i)\bRetries remaining:\s*[1-9]\d*\b`)
	agySafeConvIDRe         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// AntigravityTurnErrorOutcome describes a quota or provider error recorded in an Antigravity trajectory DB.
type AntigravityTurnErrorOutcome struct {
	Class           string
	Code            string
	Message         string
	Retryable       bool
	ResetAt         string
	VerificationURL string
	ReachedModel    bool
	ThreadBroken    bool
	ResumePrompt    string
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
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return -1, nil
		}
		return -1, err
	}
	defer db.Close()

	tbl, ok := db.Table("steps")
	if !ok {
		return -1, nil
	}
	idxCol, ok := tbl.ColIndex["idx"]
	if !ok {
		return -1, nil
	}
	maxIdx := int64(-1)
	err = db.ScanTableCols(tbl.RootPage, idxCol, tbl.RowidAliasCol, func(rowID int64, cols []sqlitero.Value) error {
		var idx int64
		var valid bool
		if idxCol < len(cols) && !cols[idxCol].IsNull() {
			idx, valid = cols[idxCol].Int64()
		} else if idxCol == tbl.RowidAliasCol {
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
	top, err := protowire.Parse(raw)
	if err != nil {
		return false
	}
	plannerMsg, err := protowire.Nested(top, agyProtoPlannerResponse)
	if err != nil || len(plannerMsg) == 0 {
		return false
	}
	return len(plannerMsg[agyProtoPlannerToolCalls]) > 0
}

func isAntigravityInternalRetryErrorPayload(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	parsed := extractAntigravityStepError(raw, time.Time{})
	probe := parsed.message
	if probe == "" {
		probe = sanitizePrintableText(raw)
	}
	return agyRetriesRemainingRe.MatchString(probe)
}

// AntigravityConversationState summarizes foreground execution state observed in an Antigravity trajectory DB.
type AntigravityConversationState struct {
	Known               bool
	Busy                bool
	WaitingApproval     bool
	Failed              bool
	Killed              bool
	HasCompletedPlanner bool
	MaxStepIdx          int64
}

// InspectAntigravityConversationState inspects steps added after afterStepIdx in an Antigravity
// trajectory DB to determine whether the conversation is actively running, blocked waiting for
func antigravityStepIdxFromCols(cols []sqlitero.Value, idxCol, rowidAliasCol int, rowID int64) (int64, bool) {
	if idxCol < len(cols) && !cols[idxCol].IsNull() {
		return cols[idxCol].Int64()
	}
	if idxCol == rowidAliasCol {
		return rowID, true
	}
	return 0, false
}

func extractAntigravityToolCallIDFromMeta(metaRaw []byte) string {
	metaFields, mErr := protowire.Parse(metaRaw)
	if mErr != nil {
		return ""
	}
	tcMsg, tcErr := protowire.Nested(metaFields, agyProtoMetaToolCall)
	if tcErr != nil || len(tcMsg) == 0 {
		return ""
	}
	toolCallID, _ := protowire.TextAt(tcMsg, 1)
	return strings.TrimSpace(toolCallID)
}

// InspectAntigravityConversationState inspects steps added after afterStepIdx in dbPath to classify
// whether the Antigravity conversation is actively running/waiting on tool output, blocked on an
// approval (status 9), failed on an error step, or settled idle. Earlier detached background steps
// (idx < latest completed PLANNER_RESPONSE) do not mark the foreground run busy.
func InspectAntigravityConversationState(dbPath string, afterStepIdx int64) AntigravityConversationState {
	if strings.TrimSpace(dbPath) == "" {
		return AntigravityConversationState{MaxStepIdx: -1}
	}
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		return applyAntigravitySummaryRunState(dbPath, afterStepIdx, AntigravityConversationState{MaxStepIdx: -1})
	}
	defer db.Close()

	tbl, ok := db.Table("steps")
	if !ok {
		return applyAntigravitySummaryRunState(dbPath, afterStepIdx, AntigravityConversationState{MaxStepIdx: -1})
	}
	idxCol, hasIdx := tbl.ColIndex["idx"]
	typeCol, hasType := tbl.ColIndex["step_type"]
	statusCol, hasStatus := tbl.ColIndex["status"]
	payloadCol, hasPayload := tbl.ColIndex["step_payload"]
	if !hasIdx || !hasType || !hasStatus {
		return AntigravityConversationState{MaxStepIdx: -1}
	}

	prefixMax := max(idxCol, max(typeCol, statusCol))
	fullMax := prefixMax
	if hasPayload {
		fullMax = max(prefixMax, payloadCol)
	}

	sawAnyAfter := false
	anyActivePlanner := false
	maxPlannerIdx := int64(-1)
	maxPlannerCompleted := false
	maxPlannerHasTools := false
	maxSystemIdx := int64(-1)
	maxActiveStepIdx := int64(-1)
	maxWaitingStepIdx := int64(-1)
	maxErrorIdx := int64(-1)
	maxErrorRetrying := false
	maxSeenIdx := int64(-1)

	err = db.ScanTableFiltered(
		tbl.RootPage,
		prefixMax,
		fullMax,
		tbl.RowidAliasCol,
		func(rowID int64, prefix []sqlitero.Value, serialSizes []int) bool {
			idx, valid := antigravityStepIdxFromCols(prefix, idxCol, tbl.RowidAliasCol, rowID)
			if !valid || idx <= afterStepIdx {
				return false
			}
			if typeCol >= len(prefix) || statusCol >= len(prefix) {
				return false
			}
			st, stOK := prefix[typeCol].Int64()
			status, statusOK := prefix[statusCol].Int64()
			if !stOK || !statusOK {
				return false
			}
			sawAnyAfter = true
			if idx > maxSeenIdx {
				maxSeenIdx = idx
			}
			if isAntigravityActiveStepStatus(status) && idx > maxActiveStepIdx {
				maxActiveStepIdx = idx
			}
			if status == 9 && idx > maxWaitingStepIdx {
				maxWaitingStepIdx = idx
			}
			switch st {
			case agySystemMessageStepType:
				if idx > maxSystemIdx {
					maxSystemIdx = idx
				}
				return false
			case agyErrorStepType:
				if idx >= maxErrorIdx {
					maxErrorIdx = idx
					maxErrorRetrying = false
					if hasPayload && payloadCol < len(serialSizes) && serialSizes[payloadCol] <= agyMaxErrorPayloadBytes {
						return true
					}
				}
				return false
			case agyPlannerResponseStepType:
				if isAntigravityActiveStepStatus(status) {
					anyActivePlanner = true
				}
				if idx >= maxPlannerIdx {
					maxPlannerIdx = idx
					maxPlannerCompleted = !isAntigravityActiveStepStatus(status)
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
		func(rowID int64, cols []sqlitero.Value) error {
			var idx int64
			if idxCol < len(cols) && !cols[idxCol].IsNull() {
				idx, _ = cols[idxCol].Int64()
			} else if idxCol == tbl.RowidAliasCol {
				idx = rowID
			}
			if typeCol >= len(cols) || !hasPayload || payloadCol >= len(cols) {
				return nil
			}
			st, stOK := cols[typeCol].Int64()
			if !stOK {
				return nil
			}
			raw, ok := cols[payloadCol].Blob()
			if !ok {
				return nil
			}
			switch st {
			case agyPlannerResponseStepType:
				if idx >= maxPlannerIdx {
					maxPlannerHasTools = antigravityPlannerPayloadHasToolCalls(raw)
				}
			case agyErrorStepType:
				if idx >= maxErrorIdx {
					maxErrorRetrying = isAntigravityInternalRetryErrorPayload(raw)
				}
			}
			return nil
		},
	)
	if err != nil || !sawAnyAfter {
		return applyAntigravitySummaryRunState(dbPath, afterStepIdx, AntigravityConversationState{MaxStepIdx: -1})
	}
	res := AntigravityConversationState{
		Known:      true,
		MaxStepIdx: maxSeenIdx,
	}
	if maxErrorIdx > maxPlannerIdx && maxErrorIdx >= maxActiveStepIdx {
		if maxErrorRetrying {
			res.Busy = true
			return applyAntigravitySummaryRunState(dbPath, afterStepIdx, res)
		}
		res.Failed = true
		return res
	}
	if maxWaitingStepIdx > maxPlannerIdx {
		res.WaitingApproval = true
	}
	if anyActivePlanner || maxPlannerIdx < 0 || maxSystemIdx > maxPlannerIdx || maxActiveStepIdx > maxPlannerIdx || maxPlannerHasTools {
		res.Busy = true
	}
	res.HasCompletedPlanner = maxPlannerIdx >= 0 && maxPlannerCompleted && !maxPlannerHasTools
	return applyAntigravitySummaryRunState(dbPath, afterStepIdx, res)
}

func applyAntigravitySummaryRunState(dbPath string, afterStepIdx int64, res AntigravityConversationState) AntigravityConversationState {
	if res.Known && !res.Busy {
		return res
	}
	if !res.Known && afterStepIdx >= 0 {
		return res
	}
	sum := lookupAntigravityConversationSummaryRunState(dbPath)
	if !sum.Found {
		return res
	}
	if !res.Known {
		if sum.Killed {
			return AntigravityConversationState{
				Known:      true,
				Killed:     true,
				MaxStepIdx: sum.StepCount - 1,
			}
		}
		return res
	}
	// Only trust summary IDLE/killed once summary step_count covers the latest trajectory step
	// so a newly started turn is never misclassified by a stale pre-turn summary row.
	if res.MaxStepIdx >= 0 && sum.StepCount < res.MaxStepIdx+1 {
		return res
	}
	if sum.Killed {
		res.Busy = false
		res.WaitingApproval = false
		res.Failed = false
		res.Killed = true
		return res
	}
	if strings.EqualFold(sum.Status, "CASCADE_RUN_STATUS_IDLE") && !sum.NotFullyIdle {
		res.Busy = false
		res.WaitingApproval = false
	}
	return res
}

// InspectAntigravityConversationBusy inspects steps added after afterStepIdx in an Antigravity
// trajectory DB to determine whether the conversation is still actively generating or waiting to
// respond to completed tool results / wakeup system messages. Earlier detached background steps
// (idx < latest completed PLANNER_RESPONSE) do not mark the foreground run busy.
// Returns (busy, known); known is false when dbPath is missing, unreadable, or has no steps > afterStepIdx.
func InspectAntigravityConversationBusy(dbPath string, afterStepIdx int64) (bool, bool) {
	st := InspectAntigravityConversationState(dbPath, afterStepIdx)
	return st.Busy, st.Known
}

// InspectAntigravitySilentTurnFinished reports whether steps after afterStepIdx in dbPath already
// ended in a completed final PLANNER_RESPONSE with no tool calls and no trailing error (#44294).
func InspectAntigravitySilentTurnFinished(dbPath string, afterStepIdx int64) bool {
	st := InspectAntigravityConversationState(dbPath, afterStepIdx)
	return st.Known && !st.Busy && !st.Failed && !st.Killed && !st.WaitingApproval && st.HasCompletedPlanner
}

// InspectAntigravityBackgroundTaskLogs scans steps after afterStepIdx in dbPath and returns a map
// of toolCallID -> local background task log path for steps that have a task_details log URI.
func InspectAntigravityBackgroundTaskLogs(dbPath string, afterStepIdx int64) (map[string]string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, nil
	}
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer db.Close()

	tbl, ok := db.Table("steps")
	if !ok {
		return nil, nil
	}
	idxCol, hasIdx := tbl.ColIndex["idx"]
	metaCol, hasMeta := tbl.ColIndex["metadata"]
	taskCol, hasTask := tbl.ColIndex["task_details"]
	if !hasIdx || !hasMeta || !hasTask {
		return nil, nil
	}

	fullMax := max(idxCol, max(metaCol, taskCol))
	var out map[string]string

	err = db.ScanTableFiltered(
		tbl.RootPage,
		idxCol,
		fullMax,
		tbl.RowidAliasCol,
		func(rowID int64, prefix []sqlitero.Value, serialSizes []int) bool {
			idx, valid := antigravityStepIdxFromCols(prefix, idxCol, tbl.RowidAliasCol, rowID)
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
		func(_ int64, cols []sqlitero.Value) error {
			if metaCol >= len(cols) || taskCol >= len(cols) {
				return nil
			}
			metaRaw, okMeta := cols[metaCol].Blob()
			taskRaw, okTask := cols[taskCol].Blob()
			if !okMeta || !okTask || len(metaRaw) == 0 || len(taskRaw) == 0 {
				return nil
			}
			toolCallID := extractAntigravityToolCallIDFromMeta(metaRaw)
			if toolCallID == "" {
				return nil
			}
			taskFields, tErr := protowire.Parse(taskRaw)
			if tErr != nil {
				return nil
			}
			logURI, _ := protowire.TextAt(taskFields, 2)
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

// InspectAntigravityRunningBackgroundTools scans steps after afterStepIdx in dbPath and returns
// the set of toolCallIDs that currently have an active step status alongside task_details metadata.
func InspectAntigravityRunningBackgroundTools(dbPath string, afterStepIdx int64) map[string]bool {
	if strings.TrimSpace(dbPath) == "" {
		return nil
	}
	db, err := sqlitero.Open(dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	tbl, ok := db.Table("steps")
	if !ok {
		return nil
	}
	idxCol, hasIdx := tbl.ColIndex["idx"]
	statusCol, hasStatus := tbl.ColIndex["status"]
	metaCol, hasMeta := tbl.ColIndex["metadata"]
	taskCol, hasTask := tbl.ColIndex["task_details"]
	if !hasIdx || !hasStatus || !hasMeta || !hasTask {
		return nil
	}

	prefixMax := max(idxCol, statusCol)
	fullMax := max(prefixMax, max(metaCol, taskCol))
	var out map[string]bool
	maxSeenIdx := int64(-1)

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
			if statusCol >= len(prefix) {
				return false
			}
			status, statusOK := prefix[statusCol].Int64()
			if !statusOK || !isAntigravityActiveStepStatus(status) {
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
		func(_ int64, cols []sqlitero.Value) error {
			if metaCol >= len(cols) || taskCol >= len(cols) {
				return nil
			}
			metaRaw, okMeta := cols[metaCol].Blob()
			taskRaw, okTask := cols[taskCol].Blob()
			if !okMeta || !okTask || len(metaRaw) == 0 || len(taskRaw) == 0 {
				return nil
			}
			toolCallID := extractAntigravityToolCallIDFromMeta(metaRaw)
			if toolCallID == "" {
				return nil
			}
			if out == nil {
				out = make(map[string]bool, 2)
			}
			out[toolCallID] = true
			return nil
		},
	)
	if len(out) > 0 {
		if sum := lookupAntigravityConversationSummaryRunState(dbPath); sum.Found && (maxSeenIdx < 0 || sum.StepCount >= maxSeenIdx+1) {
			if sum.Killed || (strings.EqualFold(sum.Status, "CASCADE_RUN_STATUS_IDLE") && !sum.NotFullyIdle) {
				return nil
			}
		}
	}
	return out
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
	reachedModel := false

	if strings.TrimSpace(dbPath) != "" {
		if db, err := sqlitero.Open(dbPath); err == nil {
			defer db.Close()
			if tbl, ok := db.Table("steps"); ok {
				idxCol, hasIdx := tbl.ColIndex["idx"]
				typeCol, hasType := tbl.ColIndex["step_type"]
				payloadCol, hasPayload := tbl.ColIndex["step_payload"]
				if hasIdx && hasType && hasPayload {
					prefixMax := max(idxCol, typeCol)
					fullMax := max(prefixMax, payloadCol)
					maxSeenIdx := afterStepIdx
					_ = db.ScanTableFiltered(
						tbl.RootPage,
						prefixMax,
						fullMax,
						tbl.RowidAliasCol,
						func(rowID int64, prefix []sqlitero.Value, serialSizes []int) bool {
							var idx int64
							var valid bool
							if idxCol < len(prefix) && !prefix[idxCol].IsNull() {
								idx, valid = prefix[idxCol].Int64()
							} else if idxCol == tbl.RowidAliasCol {
								idx, valid = rowID, true
							}
							if !valid || idx <= afterStepIdx {
								return false
							}
							if typeCol >= len(prefix) {
								return false
							}
							st, stOK := prefix[typeCol].Int64()
							if !stOK {
								return false
							}
							if st == agyPlannerResponseStepType {
								reachedModel = true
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
						func(rowID int64, cols []sqlitero.Value) error {
							var idx int64
							if idxCol < len(cols) && !cols[idxCol].IsNull() {
								idx, _ = cols[idxCol].Int64()
							} else if idxCol == tbl.RowidAliasCol {
								idx = rowID
							}
							if idx < maxSeenIdx {
								return nil
							}
							maxSeenIdx = idx
							lastStepType = agyErrorStepType
							if payloadCol < len(cols) {
								if b, ok := cols[payloadCol].Blob(); ok {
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
	var parsedErr agyParsedStepError
	if hasErrStep && len(lastPayload) > 0 {
		text = sanitizePrintableText(lastPayload)
		parsedErr = extractAntigravityStepError(lastPayload, now)
	}
	apiMatch := agyAPIErrorRe.FindStringSubmatch(text)

	// When protobuf field 24.3.5 carries a structured Google API JSON error, trust its
	// typed details for quota classification and reset timestamps instead of scanning
	// diagnostic/debug blobs (prevents false positives on 400 INVALID_ARGUMENT).
	quotaExhausted := false
	resetAt := ""
	if parsedErr.hasJSON {
		quotaExhausted = parsedErr.quotaExhausted
		resetAt = parsedErr.resetAt
		if resetAt == "" {
			resetAt = extractAntigravityResetAt(parsedErr.message, now)
		}
	} else {
		quotaExhausted = agyQuotaExhaustedRe.MatchString(text)
		resetAt = extractAntigravityResetAt(text, now)
	}

	if agyInvalidThinkingSigRe.MatchString(text) {
		return &AntigravityTurnErrorOutcome{
			Class:        "provider_error",
			Code:         "INVALID_THINKING_SIGNATURE",
			Message:      "Antigravity's saved conversation can no longer be sent to the model. The next message starts a fresh Antigravity session with this thread's context.",
			Retryable:    true,
			ReachedModel: reachedModel,
			ThreadBroken: true,
		}
	}
	if verOutcome := extractAntigravityVerificationOutcome(text, parsedErr, reachedModel); verOutcome != nil {
		return verOutcome
	}

	if stopReason == "refusal" || quotaExhausted {
		code := "QUOTA_EXHAUSTED"
		if len(apiMatch) >= 4 && apiMatch[3] != "" {
			code = apiMatch[3]
		} else if parsedErr.statusCode != "" {
			code = parsedErr.statusCode
		}
		msg := "You have reached your Antigravity quota for this period."
		if resetAt != "" {
			msg = fmt.Sprintf("You have reached your Antigravity quota for this period (resets at %s).", resetAt)
		}
		return &AntigravityTurnErrorOutcome{
			Class:        "usage_limit",
			Code:         code,
			Message:      msg,
			Retryable:    true,
			ResetAt:      resetAt,
			ReachedModel: reachedModel,
		}
	}

	return buildAntigravityStandardErrorOutcome(text, apiMatch, parsedErr, resetAt, reachedModel)
}

type agyParsedStepError struct {
	httpStatus         int
	statusCode         string
	message            string
	hasJSON            bool
	quotaExhausted     bool
	resetAt            string
	validationRequired bool
	verificationURL    string
}
