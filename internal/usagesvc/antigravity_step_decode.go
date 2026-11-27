package usagesvc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	agyErrorJSONStartRe  = regexp.MustCompile(`\{\s*"error"\s*:`)
	agyVerificationURLRe = regexp.MustCompile(`^https://accounts\.google\.com/(?:v3/)?signin/continue\?[^\s\\#]+$`)
)

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeISOUTC(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

func extractAntigravityStepError(raw []byte, now time.Time) agyParsedStepError {
	if len(raw) == 0 {
		return agyParsedStepError{}
	}
	top, err := parseProtoFields(raw)
	if err != nil {
		return agyParsedStepError{}
	}
	errMsg, err := protoNested(top, agyProtoErrorMessage)
	if err != nil || len(errMsg) == 0 {
		return agyParsedStepError{}
	}
	details, err := protoNested(errMsg, agyProtoErrorDetails)
	if err != nil || len(details) == 0 {
		return agyParsedStepError{}
	}

	var out agyParsedStepError
	if code := protoNumberAt(details, agyProtoErrorHTTPCode); code >= 100 && code <= 599 {
		out.httpStatus = int(code)
	}

	shortErr, _ := protoTextAt(details, agyProtoErrorShortError)
	formattedErr, _ := protoTextAt(details, agyProtoErrorFormattedError)
	userMsg, _ := protoTextAt(details, agyProtoErrorUserMessage)
	rawJSON, _ := protoTextAt(details, agyProtoErrorRawJSON)

	var jsonMsg string
	if rawJSON != "" {
		var envelope struct {
			Error struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Status  string `json:"status"`
				Details []struct {
					Type       string            `json:"@type"`
					Domain     string            `json:"domain"`
					Reason     string            `json:"reason"`
					RetryDelay string            `json:"retryDelay"`
					Metadata   map[string]string `json:"metadata"`
				} `json:"details"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(rawJSON), &envelope) == nil && (envelope.Error.Code > 0 || envelope.Error.Status != "" || envelope.Error.Message != "") {
			out.hasJSON = true
			if out.httpStatus == 0 && envelope.Error.Code >= 100 && envelope.Error.Code <= 599 {
				out.httpStatus = envelope.Error.Code
			}
			if st := strings.TrimSpace(envelope.Error.Status); st != "" {
				out.statusCode = st
			}
			jsonMsg = strings.TrimSpace(envelope.Error.Message)

			var resetTS, resetDelay, retryDelay string
			for _, d := range envelope.Error.Details {
				if strings.HasSuffix(d.Type, "ErrorInfo") || d.Type == "" {
					if strings.TrimSpace(d.Reason) == "QUOTA_EXHAUSTED" {
						out.quotaExhausted = true
					}
					if envelope.Error.Code == 403 && strings.TrimSpace(envelope.Error.Status) == "PERMISSION_DENIED" &&
						strings.TrimSpace(d.Domain) == "cloudcode-pa.googleapis.com" &&
						strings.TrimSpace(d.Reason) == "VALIDATION_REQUIRED" {
						out.validationRequired = true
						if u := ValidateAntigravityVerificationURL(d.Metadata["validation_url"]); u != "" {
							out.verificationURL = u
						}
					}
					if ts := strings.TrimSpace(d.Metadata["quotaResetTimeStamp"]); ts != "" && resetTS == "" {
						resetTS = ts
					}
					if dl := strings.TrimSpace(d.Metadata["quotaResetDelay"]); dl != "" && resetDelay == "" {
						resetDelay = dl
					}
				}
				if strings.HasSuffix(d.Type, "RetryInfo") || d.RetryDelay != "" {
					if dl := strings.TrimSpace(d.RetryDelay); dl != "" && retryDelay == "" {
						retryDelay = dl
					}
				}
			}
			if norm := normalizeISOUTC(resetTS); norm != "" {
				out.resetAt = norm
			} else if resetDelay != "" {
				out.resetAt = addAntigravityGoDuration(now, resetDelay)
			} else if retryDelay != "" {
				out.resetAt = addAntigravityGoDuration(now, retryDelay)
			}
		}
	}

	switch {
	case shortErr != "":
		out.message = shortErr
	case formattedErr != "":
		out.message = formattedErr
	case jsonMsg != "":
		if out.statusCode != "" && out.httpStatus > 0 {
			out.message = fmt.Sprintf("%s (code %d): %s", out.statusCode, out.httpStatus, jsonMsg)
		} else {
			out.message = jsonMsg
		}
	case userMsg != "":
		out.message = userMsg
	}

	if out.resetAt == "" && out.message != "" {
		out.resetAt = extractAntigravityResetAt(out.message, now)
	}

	if out.statusCode == "" || out.httpStatus == 0 {
		if m := agyStatusCodeErrorRe.FindStringSubmatch(out.message); len(m) >= 4 {
			if out.statusCode == "" {
				out.statusCode = strings.TrimSpace(m[1])
			}
			if out.httpStatus == 0 {
				if n, err := strconv.Atoi(m[2]); err == nil && n >= 100 && n <= 599 {
					out.httpStatus = n
				}
			}
		}
	}
	return out
}

func normalizeAntigravityErrorMessage(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	const maxRunes = 512
	if utf8.RuneCountInString(s) > maxRunes {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:maxRunes-1])) + "…"
	}
	return s
}

func isAntigravityTransientErrorMessage(msg string) bool {
	low := strings.ToLower(strings.TrimSpace(msg))
	if low == "" {
		return false
	}
	for _, tok := range []string{
		"connection reset",
		"broken pipe",
		"unexpected eof",
		"stream was interrupted",
		"timed out",
		"timeout",
		"temporarily unavailable",
		"service unavailable",
		"overloaded",
		"tls handshake",
	} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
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
	} else {
		delayRaw = extractAntigravityResetsInDelay(text)
	}
	if delayRaw == "" {
		return ""
	}
	return addAntigravityGoDuration(now, delayRaw)
}

func extractAntigravityResetsInDelay(text string) string {
	for _, m := range agyResetsInRe.FindAllStringSubmatchIndex(text, -1) {
		if len(m) < 4 {
			continue
		}
		end := m[3]
		if end < len(text) {
			next, _ := utf8.DecodeRuneInString(text[end:])
			if unicode.IsLetter(next) || unicode.IsDigit(next) || next == '_' {
				continue
			}
			if next == '.' && end+1 < len(text) && text[end+1] >= '0' && text[end+1] <= '9' {
				continue
			}
		}
		return text[m[2]:end]
	}
	return ""
}

// ValidateAntigravityVerificationURL returns raw if it is a trusted Google account verification URL.
func ValidateAntigravityVerificationURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 4096 {
		return ""
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return ""
		}
	}
	if !agyVerificationURLRe.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

func balancedAntigravityJSONObject(text string, start int) string {
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(text); i++ {
		ch := text[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return text[start : i+1]
			}
		}
	}
	return ""
}

func extractAntigravityVerificationOutcome(text string, parsedErr agyParsedStepError, reachedModel bool) *AntigravityTurnErrorOutcome {
	found := parsedErr.validationRequired
	verifiedURL := ValidateAntigravityVerificationURL(parsedErr.verificationURL)
	if !found {
		for _, loc := range agyErrorJSONStartRe.FindAllStringIndex(text, -1) {
			rawObj := balancedAntigravityJSONObject(text, loc[0])
			if rawObj == "" {
				continue
			}
			var env struct {
				Error struct {
					Code    int    `json:"code"`
					Status  string `json:"status"`
					Details []struct {
						Type     string         `json:"@type"`
						Domain   string         `json:"domain"`
						Reason   string         `json:"reason"`
						Metadata map[string]any `json:"metadata"`
					} `json:"details"`
				} `json:"error"`
			}
			if json.Unmarshal([]byte(rawObj), &env) != nil {
				continue
			}
			if env.Error.Code != 403 || env.Error.Status != "PERMISSION_DENIED" {
				continue
			}
			for _, d := range env.Error.Details {
				if d.Type == "type.googleapis.com/google.rpc.ErrorInfo" &&
					d.Domain == "cloudcode-pa.googleapis.com" &&
					d.Reason == "VALIDATION_REQUIRED" {
					found = true
					if rawURL, ok := d.Metadata["validation_url"].(string); ok {
						verifiedURL = ValidateAntigravityVerificationURL(rawURL)
					}
					break
				}
			}
			if found {
				break
			}
		}
	}
	if !found {
		return nil
	}
	return &AntigravityTurnErrorOutcome{
		Class:           "permission_error",
		Code:            "VALIDATION_REQUIRED",
		Message:         "Verify your Google account, then retry this turn.",
		Retryable:       false,
		VerificationURL: verifiedURL,
		ReachedModel:    reachedModel,
	}
}

func buildAntigravityStandardErrorOutcome(text string, apiMatch []string, parsedErr agyParsedStepError, resetAt string, reachedModel bool) *AntigravityTurnErrorOutcome {
	statusNum := parsedErr.httpStatus
	statusCode := parsedErr.statusCode
	errMessage := parsedErr.message

	if len(apiMatch) >= 4 {
		if n, err := strconv.Atoi(apiMatch[1]); err == nil && n > 0 {
			statusNum = n
		}
		if m := strings.TrimSpace(apiMatch[2]); m != "" {
			errMessage = m
		}
		if sc := strings.TrimSpace(apiMatch[3]); sc != "" {
			statusCode = sc
		}
	} else {
		probe := errMessage
		if probe == "" {
			probe = text
		}
		if m := agyStatusCodeErrorRe.FindStringSubmatch(probe); len(m) >= 4 {
			if statusCode == "" {
				statusCode = strings.TrimSpace(m[1])
			}
			if statusNum == 0 {
				if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
					statusNum = n
				}
			}
			if errMessage == "" {
				errMessage = strings.TrimSpace(m[0])
			}
		}
	}

	errMessage = normalizeAntigravityErrorMessage(errMessage)
	if errMessage == "" && statusNum == 0 && statusCode == "" {
		return &AntigravityTurnErrorOutcome{
			Class:        "provider_error",
			Message:      "Antigravity stopped this turn because of an error.",
			ReachedModel: reachedModel,
		}
	}

	rateLimited := statusNum == 429 || statusCode == "RESOURCE_EXHAUSTED"
	cls := "provider_error"
	if rateLimited {
		cls = "usage_limit"
	}
	if errMessage == "" {
		if statusCode != "" && statusNum > 0 {
			errMessage = fmt.Sprintf("Antigravity upstream API error: %s (HTTP %d).", statusCode, statusNum)
		} else if statusNum > 0 {
			errMessage = fmt.Sprintf("Antigravity upstream API error (HTTP %d).", statusNum)
		} else {
			errMessage = "Antigravity stopped this turn because of an upstream API error."
		}
	}

	// Mid-turn 401 (hourly OAuth refresh race in agy) and mid-turn 404 (transient edge error)
	// only auto-resume once the model has already answered in this turn, distinguishing them
	// from genuine sign-out or unentitled-model failures on turn start.
	transientUnauth := (statusNum == 401 || statusCode == "UNAUTHENTICATED") && reachedModel
	transientNotFound := (statusNum == 404 || statusCode == "NOT_FOUND") && reachedModel
	transientServer := statusNum >= 500 ||
		statusCode == "UNAVAILABLE" ||
		statusCode == "DEADLINE_EXCEEDED" ||
		statusCode == "INTERNAL"
	transientTransport := isAntigravityTransientErrorMessage(errMessage)

	retryable := rateLimited || transientUnauth || transientNotFound || transientServer || transientTransport
	resumePrompt := ""
	if !rateLimited && (transientUnauth || transientNotFound || transientServer || transientTransport) {
		resumePrompt = "continue"
	}

	return &AntigravityTurnErrorOutcome{
		Class:        cls,
		Code:         statusCode,
		Message:      errMessage,
		Retryable:    retryable,
		ResetAt:      resetAt,
		ReachedModel: reachedModel,
		ResumePrompt: resumePrompt,
	}
}

func addAntigravityGoDuration(now time.Time, delayRaw string) string {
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
			if !stOK || (st != agyInvokeSubagentStepType && st != agyGenericStepType) {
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

// ParseAntigravitySubagentLaunchOutput extracts async child conversation launch records from
// Antigravity 1.5+ `invoke_subagent` tool output text (`Created the following subagent(s): ...`).
func ParseAntigravitySubagentLaunchOutput(text string) []AntigravitySubagentLaunch {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lower := strings.ToLower(text)
	idx := strings.Index(lower, "created the following subagent")
	if idx < 0 {
		return nil
	}
	tail := text[idx:]
	colon := strings.IndexByte(tail, ':')
	if colon < 0 {
		return nil
	}
	tail = strings.TrimSpace(tail[colon+1:])
	start := strings.IndexAny(tail, "{[")
	if start < 0 {
		return nil
	}
	tail = tail[start:]

	type rawSubagentEntry struct {
		ConversationID string `json:"conversationId"`
		ConvIDSnake    string `json:"conversation_id"`
		LogAbsoluteURI string `json:"logAbsoluteUri"`
		LogURI         string `json:"logUri"`
		LogURISnake    string `json:"log_uri"`
		Role           string `json:"role"`
		RoleCap        string `json:"Role"`
		Prompt         string `json:"prompt"`
		PromptCap      string `json:"Prompt"`
	}
	toLaunch := func(e rawSubagentEntry) (AntigravitySubagentLaunch, bool) {
		convID := strings.TrimSpace(e.ConversationID)
		if convID == "" {
			convID = strings.TrimSpace(e.ConvIDSnake)
		}
		if !agySafeConvIDRe.MatchString(convID) {
			return AntigravitySubagentLaunch{}, false
		}
		logURI := strings.TrimSpace(e.LogAbsoluteURI)
		if logURI == "" {
			logURI = strings.TrimSpace(e.LogURI)
		}
		if logURI == "" {
			logURI = strings.TrimSpace(e.LogURISnake)
		}
		role := strings.TrimSpace(e.Role)
		if role == "" {
			role = strings.TrimSpace(e.RoleCap)
		}
		prompt := strings.TrimSpace(e.Prompt)
		if prompt == "" {
			prompt = strings.TrimSpace(e.PromptCap)
		}
		return AntigravitySubagentLaunch{
			ConversationID: convID,
			LogURI:         logURI,
			Role:           role,
			Prompt:         prompt,
		}, true
	}

	var out []AntigravitySubagentLaunch
	dec := json.NewDecoder(strings.NewReader(tail))
	if tail[0] == '[' {
		var entries []rawSubagentEntry
		if err := dec.Decode(&entries); err != nil {
			return nil
		}
		for _, e := range entries {
			if ln, ok := toLaunch(e); ok {
				out = append(out, ln)
			}
		}
		return out
	}
	var single rawSubagentEntry
	if err := dec.Decode(&single); err != nil {
		return nil
	}
	if ln, ok := toLaunch(single); ok {
		out = append(out, ln)
	}
	return out
}

func decodeAntigravityInvokePayload(raw []byte) []AntigravitySubagentLaunch {
	top, err := parseProtoFields(raw)
	if err != nil {
		return nil
	}
	toolCallID := ""
	toolName := ""
	if metaMsg, mErr := protoNested(top, agyProtoStepMetadata); mErr == nil && len(metaMsg) > 0 {
		if tcMsg, tcErr := protoNested(metaMsg, agyProtoMetaToolCall); tcErr == nil && len(tcMsg) > 0 {
			toolCallID, _ = protoTextAt(tcMsg, 1)
			toolName, _ = protoTextAt(tcMsg, 2)
		}
	}
	toolCallID = strings.TrimSpace(toolCallID)
	toolName = strings.TrimSpace(toolName)

	// 1. Legacy Antigravity 1.4.x step_type == 127 (field 143).
	if invokeMsg, iErr := protoNested(top, agyProtoInvokeSubagent); iErr == nil && len(invokeMsg) > 0 {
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
				ToolCallID:     toolCallID,
				ConversationID: convID,
				LogURI:         strings.TrimSpace(logURI),
				Role:           strings.TrimSpace(role),
				Prompt:         strings.TrimSpace(prompt),
			})
		}
		if len(out) > 0 {
			return out
		}
	}

	// 2. Antigravity 1.5.x step_type == 132 (Step_Generic, field 140).
	genericMsg, gErr := protoNested(top, agyProtoGenericStep)
	if gErr != nil || len(genericMsg) == 0 {
		return nil
	}
	var fallbackRole, fallbackPrompt string
	for _, entry := range genericMsg[agyProtoGenericInputs] {
		if !entry.isByte {
			continue
		}
		kv, kvErr := parseProtoFields(entry.bytes)
		if kvErr != nil {
			continue
		}
		k, _ := protoTextAt(kv, 1)
		v, _ := protoTextAt(kv, 2)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "role":
			if fallbackRole == "" {
				fallbackRole = strings.TrimSpace(v)
			}
		case "prompt":
			if fallbackPrompt == "" {
				fallbackPrompt = strings.TrimSpace(v)
			}
		}
	}
	resMsg, rErr := protoNested(genericMsg, agyProtoGenericResult)
	if rErr != nil || len(resMsg) == 0 {
		return nil
	}

	var out []AntigravitySubagentLaunch
	for _, anyEntry := range resMsg[agyProtoGenericResultAny] {
		if !anyEntry.isByte {
			continue
		}
		anyMsg, aErr := parseProtoFields(anyEntry.bytes)
		if aErr != nil {
			continue
		}
		typeURL, _ := protoTextAt(anyMsg, 1)
		if typeURL != agyInvokeSubagentTypeURL && !strings.HasSuffix(typeURL, ".InvokeSubagent") {
			continue
		}
		valEntries := anyMsg[2]
		if len(valEntries) == 0 || !valEntries[0].isByte {
			continue
		}
		invokeAny, iaErr := parseProtoFields(valEntries[0].bytes)
		if iaErr != nil {
			continue
		}
		specEntries := invokeAny[1]
		resEntries := invokeAny[2]
		count := len(resEntries)
		for i := 0; i < count; i++ {
			if !resEntries[i].isByte {
				continue
			}
			childRes, crErr := parseProtoFields(resEntries[i].bytes)
			if crErr != nil {
				continue
			}
			convID, _ := protoTextAt(childRes, 1)
			convID = strings.TrimSpace(convID)
			if !agySafeConvIDRe.MatchString(convID) {
				continue
			}
			logURI, _ := protoTextAt(childRes, 2)
			role := fallbackRole
			prompt := fallbackPrompt
			if i < len(specEntries) && specEntries[i].isByte {
				if specMsg, sErr := parseProtoFields(specEntries[i].bytes); sErr == nil {
					if r, err := protoTextAt(specMsg, 2); err == nil && strings.TrimSpace(r) != "" {
						role = strings.TrimSpace(r)
					}
					if p, err := protoTextAt(specMsg, 3); err == nil && strings.TrimSpace(p) != "" {
						prompt = strings.TrimSpace(p)
					}
				}
			}
			out = append(out, AntigravitySubagentLaunch{
				ToolCallID:     toolCallID,
				ConversationID: convID,
				LogURI:         strings.TrimSpace(logURI),
				Role:           role,
				Prompt:         prompt,
			})
		}
	}
	if len(out) > 0 {
		return out
	}

	// Fallback: parse result text JSON when the tool call is invoke_subagent/start_subagent.
	lowerTool := strings.ToLower(toolName)
	if lowerTool == "invoke_subagent" || lowerTool == "start_subagent" {
		if text, err := protoTextAt(resMsg, agyProtoGenericResultText); err == nil && text != "" {
			parsed := ParseAntigravitySubagentLaunchOutput(text)
			for i := range parsed {
				parsed[i].ToolCallID = toolCallID
				if parsed[i].Role == "" {
					parsed[i].Role = fallbackRole
				}
				if parsed[i].Prompt == "" {
					parsed[i].Prompt = fallbackPrompt
				}
			}
			return parsed
		}
	}
	return nil
}
