//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

func (s *Service) handleAntigravityPermissionRequest(ctx context.Context, req agyPermissionRequest) (any, error) {
	cancelResp := map[string]any{
		"outcome": map[string]any{"outcome": "cancelled"},
	}

	sess, proj, ok := s.store.FindSessionByThreadID(req.SessionID)
	if !ok {
		return cancelResp, nil
	}

	s.agy.rt.mu.Lock()
	ts := s.agy.rt.activeTurns[req.SessionID]
	mem := s.agy.rt.sessionApprovals[sess.ID]
	s.agy.rt.mu.Unlock()
	if ts == nil {
		ts = s.ensureAntigravityOutOfTurnState(req.SessionID)
	}
	if ts != nil {
		ts.touchActivity()
		ts.signalOutOfTurn()
		defer func() {
			ts.touchActivity()
			ts.signalOutOfTurn()
		}()
	}

	turnID := s.activeTurn(sess.ID)
	if turnID == "" && ts != nil {
		turnID = ts.turnID
	}

	// 1. Questions disguised as interaction_* permission calls -> render as Ask Card!
	if strings.HasPrefix(req.ToolCall.ToolCallID, "interaction_") && len(req.Options) > 0 {
		opts := make([]PendingQuestionOption, 0, len(req.Options))
		labelToOptionID := make(map[string]string, len(req.Options))
		for _, o := range req.Options {
			if strings.TrimSpace(o.OptionID) == "" {
				continue
			}
			lbl := firstNonEmptyString(o.Name, o.OptionID)
			opts = append(opts, PendingQuestionOption{
				Label: lbl,
			})
			labelToOptionID[lbl] = o.OptionID
		}
		if len(opts) > 0 {
			qText := firstNonEmptyString(req.ToolCall.Title, "Choose an option.")
			pReq := PendingRequest{
				Kind:      PendingRequestUserInput,
				SessionID: sess.ID,
				ThreadID:  req.SessionID,
				TurnID:    turnID,
				ItemID:    req.ToolCall.ToolCallID,
				Questions: []PendingQuestion{{
					ID:       req.ToolCall.ToolCallID,
					Header:   "Question",
					Question: qText,
					Options:  opts,
				}},
			}
			return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
				switch strings.TrimSpace(decision.Action) {
				case "decline", "cancel":
					return cancelResp, "cancelled", nil
				case "", "accept", "answer", "answered":
					ansList := decision.Answers[req.ToolCall.ToolCallID]
					if len(ansList) == 0 {
						for _, v := range decision.Answers {
							if len(v) > 0 {
								ansList = v
								break
							}
						}
					}
					if len(ansList) == 0 {
						return nil, "", errors.New("please choose an option")
					}
					picked := strings.TrimSpace(ansList[0])
					for _, o := range req.Options {
						if o.OptionID == picked {
							return map[string]any{
								"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID},
							}, "answered", nil
						}
					}
					if id, found := labelToOptionID[picked]; found {
						return map[string]any{
							"outcome": map[string]any{"outcome": "selected", "optionId": id},
						}, "answered", nil
					}
					return nil, "", errors.New("selected option does not match available choices")
				default:
					return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
				}
			})
		}
	}

	// 2. Scheduler approval gate & dynamic SandboxMode policy evaluation.
	allowOnceID := firstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_once"),
		pickAntigravityPermissionOption(req.Options, "allow_always"),
	)
	allowAlwaysID := firstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_always"),
		allowOnceID,
	)
	sessionScopeWarning := ""
	for _, o := range req.Options {
		if o.Kind == "allow_always" && strings.TrimSpace(o.OptionID) != "" {
			sessionScopeWarning = extractAntigravitySecurityWarning(o)
			break
		}
	}
	rejectID := pickAntigravityPermissionOption(req.Options, "reject_once")

	kind := strings.TrimSpace(req.ToolCall.Kind)
	diffs, _ := extractAntigravityDiffContent(req.ToolCall.Content, firstLocationPath(req.ToolCall.Locations), proj.RootPath)
	isEdit := kind == "edit" || kind == "delete" || kind == "move" || len(diffs) > 0

	if !allSchedulersNil(&sess) {
		if hc := s.HookChain(); hc != nil {
			aReq := ApprovalRequest{
				TurnID:   turnID,
				ItemID:   req.ToolCall.ToolCallID,
				Kind:     PendingRequestCommandExecution,
				ToolName: firstNonEmptyString(req.ToolCall.Title, kind),
			}
			if isEdit {
				aReq.Kind = PendingRequestFileChange
				for _, d := range diffs {
					aReq.Changes = append(aReq.Changes, FileChangeMeta{Path: d.Path, Kind: d.Kind})
				}
				if len(aReq.Changes) == 0 {
					for _, loc := range req.ToolCall.Locations {
						if p := strings.TrimSpace(loc.Path); p != "" {
							aReq.Changes = append(aReq.Changes, FileChangeMeta{Path: p, Kind: kind})
						}
					}
				}
			}
			sessCopy := cloneSession(sess)
			if dec, dErr := hc.RunOnApprovalRequest(ctx, &sessCopy, aReq); dErr == nil {
				if dec.Action == ApprovalDeny {
					if rejectID != "" {
						return map[string]any{
							"outcome": map[string]any{"outcome": "selected", "optionId": rejectID},
						}, nil
					}
					return cancelResp, nil
				}
				if dec.Action == ApprovalAllow && allowOnceID != "" {
					return map[string]any{
						"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
					}, nil
				}
			}
		}
	}

	if isAntigravityKongControlMCPRequest(req.ToolCall.Title, req.ToolCall.RawInput) && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}

	runtimeMode := NormalizeRuntimeMode(sess.RuntimeMode)

	if runtimeMode == RuntimeModeFullAccess && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}
	if runtimeMode != RuntimeModeAuto {
		if (kind == "read" || kind == "search") && allowOnceID != "" {
			allSafe := len(req.ToolCall.Locations) > 0
			for _, loc := range req.ToolCall.Locations {
				if !isPathWithinWorkspaceSafe(loc.Path, proj.RootPath) {
					allSafe = false
					break
				}
			}
			if allSafe {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
				}, nil
			}
		}

		if isEdit && allowOnceID != "" {
			if mem.allowEdits {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
				}, nil
			}
			if runtimeMode == RuntimeModeWorkspaceWrite && antigravityMutationStaysInWorkspace(req.ToolCall, proj.RootPath) {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
				}, nil
			}
		}

		if !isEdit && mem.allowCommands && allowOnceID != "" {
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
			}, nil
		}
	}

	// Build PendingRequest for user approval.
	var pReq PendingRequest
	if isEdit {
		changes := diffs
		if len(changes) == 0 {
			for _, loc := range req.ToolCall.Locations {
				changes = append(changes, FileChangeSummary{
					Path: relativizePathIfUnder(loc.Path, proj.RootPath),
					Kind: "update",
				})
			}
			if len(changes) == 0 {
				if rawPaths, unknown := antigravityChangedPathsOfToolCall(req.ToolCall); !unknown {
					for _, rp := range rawPaths {
						changes = append(changes, FileChangeSummary{
							Path: relativizePathIfUnder(rp, proj.RootPath),
							Kind: "update",
						})
					}
				}
			}
		}
		pReq = PendingRequest{
			Kind:                PendingRequestFileChange,
			SessionID:           sess.ID,
			ThreadID:            req.SessionID,
			TurnID:              turnID,
			ItemID:              req.ToolCall.ToolCallID,
			Reason:              req.ToolCall.Title,
			Changes:             changes,
			AllowSessionScope:   allowAlwaysID != "",
			SessionScopeWarning: sessionScopeWarning,
		}
	} else {
		var inCmd struct {
			Command          string `json:"command"`
			CommandLine      string `json:"CommandLine"`
			CommandLineSnake string `json:"command_line"`
			CommandLineCamel string `json:"commandLine"`
			Cwd              string `json:"cwd"`
			CwdCap           string `json:"Cwd"`
			WorkingDirectory string `json:"WorkingDirectory"`
		}
		if len(req.ToolCall.RawInput) > 0 {
			_ = json.Unmarshal(req.ToolCall.RawInput, &inCmd)
		}
		cmd := firstNonEmptyString(inCmd.CommandLine, inCmd.CommandLineSnake, inCmd.CommandLineCamel, inCmd.Command, req.ToolCall.Title)
		cwd := firstNonEmptyString(inCmd.CwdCap, inCmd.WorkingDirectory, inCmd.Cwd, proj.RootPath)
		pReq = PendingRequest{
			Kind:                PendingRequestCommandExecution,
			SessionID:           sess.ID,
			ThreadID:            req.SessionID,
			TurnID:              turnID,
			ItemID:              req.ToolCall.ToolCallID,
			Reason:              req.ToolCall.Title,
			Command:             UnwrapShellCommand(cmd),
			Cwd:                 cwd,
			AllowSessionScope:   allowAlwaysID != "",
			SessionScopeWarning: sessionScopeWarning,
		}
	}

	return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
		action := strings.TrimSpace(decision.Action)
		grantSession := action == "acceptForSession" || (action == "accept" && strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session"))
		switch action {
		case "accept", "acceptForSession":
			chosen := allowOnceID
			outcome := "accepted"
			if grantSession && allowAlwaysID != "" {
				chosen = allowAlwaysID
				outcome = "acceptedForSession"
				s.agy.rt.mu.Lock()
				if s.agy.rt.sessionApprovals == nil {
					s.agy.rt.sessionApprovals = make(map[string]agySessionApprovalMemory)
				}
				cur := s.agy.rt.sessionApprovals[sess.ID]
				if isEdit {
					cur.allowEdits = true
				} else {
					cur.allowCommands = true
				}
				s.agy.rt.sessionApprovals[sess.ID] = cur
				s.agy.rt.mu.Unlock()
			}
			if chosen == "" {
				return nil, "", errors.New("no allow option offered by Antigravity")
			}
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": chosen},
			}, outcome, nil
		case "decline":
			if rejectID != "" {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": rejectID},
				}, "declined", nil
			}
			return cancelResp, "declined", nil
		case "cancel":
			return cancelResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("unsupported approval action %q", action)
		}
	})
}

func firstLocationPath(locs []struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}) string {
	if len(locs) > 0 {
		return locs[0].Path
	}
	return ""
}

type agyParsedFormField struct {
	id          string
	kind        string // "text", "number", "integer", "boolean", "choice", "multiChoice"
	title       string
	description string
	required    bool
	options     []PendingQuestionOption
	optionVals  map[string]string // label -> raw value
	validValues map[string]bool
	companionID string
}

func parseAntigravityElicitationQuestions(rawSchema json.RawMessage, fallbackMessage string) ([]PendingQuestion, func(map[string][]string) (map[string]any, error), bool) {
	if len(rawSchema) == 0 {
		return nil, nil, false
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if json.Unmarshal(rawSchema, &schema) != nil || len(schema.Properties) == 0 {
		return nil, nil, false
	}
	reqSet := make(map[string]bool, len(schema.Required))
	for _, r := range schema.Required {
		reqSet[r] = true
	}

	rawOrder := orderedObjectKeysFromRaw(rawSchema, "properties")
	keys := make([]string, 0, len(schema.Properties))
	seenKey := make(map[string]bool, len(schema.Properties))
	for _, k := range rawOrder {
		if _, ok := schema.Properties[k]; ok && !seenKey[k] {
			seenKey[k] = true
			keys = append(keys, k)
		}
	}
	if len(keys) < len(schema.Properties) {
		rest := make([]string, 0, len(schema.Properties)-len(keys))
		for k := range schema.Properties {
			if !seenKey[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		keys = append(keys, rest...)
	}

	byID := make(map[string]*agyParsedFormField, len(keys))
	ordered := make([]*agyParsedFormField, 0, len(keys))

	for _, id := range keys {
		var prop struct {
			Type        string          `json:"type"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			Enum        []string        `json:"enum"`
			OneOf       json.RawMessage `json:"oneOf"`
			Items       *struct {
				Type  string          `json:"type"`
				Enum  []string        `json:"enum"`
				AnyOf json.RawMessage `json:"anyOf"`
			} `json:"items"`
		}
		if json.Unmarshal(schema.Properties[id], &prop) != nil {
			return nil, nil, false
		}
		pf := &agyParsedFormField{
			id:          id,
			title:       strings.TrimSpace(prop.Title),
			description: strings.TrimSpace(prop.Description),
			required:    reqSet[id],
			optionVals:  make(map[string]string),
			validValues: make(map[string]bool),
		}
		switch prop.Type {
		case "string":
			opts, vals := parseSchemaChoiceOptions(prop.Enum, prop.OneOf)
			if len(opts) > 0 {
				pf.kind = "choice"
				pf.options = opts
				for i, o := range opts {
					pf.optionVals[o.Label] = vals[i]
					pf.validValues[vals[i]] = true
				}
			} else {
				pf.kind = "text"
			}
		case "array":
			if prop.Items == nil {
				return nil, nil, false
			}
			opts, vals := parseSchemaChoiceOptions(prop.Items.Enum, prop.Items.AnyOf)
			if len(opts) == 0 {
				return nil, nil, false
			}
			pf.kind = "multiChoice"
			pf.options = opts
			for i, o := range opts {
				pf.optionVals[o.Label] = vals[i]
				pf.validValues[vals[i]] = true
			}
		case "boolean":
			pf.kind = "boolean"
			pf.options = []PendingQuestionOption{
				{Label: "Yes", Description: "true"},
				{Label: "No", Description: "false"},
			}
			pf.optionVals["Yes"] = "true"
			pf.optionVals["No"] = "false"
			pf.validValues["true"] = true
			pf.validValues["false"] = true
		case "number", "integer":
			pf.kind = prop.Type
		default:
			return nil, nil, false
		}
		byID[id] = pf
		ordered = append(ordered, pf)
	}

	// Fold Antigravity's companion `write_in_<N>` (for `select_<N>`), `<id>__other`,
	// or `<id>_other` into IsOther (#43233).
	folded := make(map[string]bool)
	for _, pf := range ordered {
		if pf.kind != "choice" && pf.kind != "multiChoice" {
			continue
		}
		var candIDs []string
		if strings.HasPrefix(pf.id, "select_") {
			candIDs = append(candIDs, "write_in_"+strings.TrimPrefix(pf.id, "select_"))
		}
		candIDs = append(candIDs, pf.id+"__other", pf.id+"_other")
		for _, cid := range candIDs {
			if comp, exists := byID[cid]; exists && comp.kind == "text" && !comp.required {
				pf.companionID = cid
				folded[cid] = true
				break
			}
		}
	}

	var activeFields []*agyParsedFormField
	for _, pf := range ordered {
		if folded[pf.id] {
			continue
		}
		activeFields = append(activeFields, pf)
	}
	sortIndexedAntigravityFormFields(activeFields)

	questions := make([]PendingQuestion, 0, len(activeFields))
	for _, pf := range activeFields {
		header := pf.title
		if header == "" || (pf.description == "" && pf.title != "") {
			header = fmt.Sprintf("Question %d", len(questions)+1)
		}
		companionQuestion := ""
		if pf.companionID != "" {
			if comp := byID[pf.companionID]; comp != nil {
				for _, prefix := range []string{"Optional free-form answer to:", "Optional custom answer to:"} {
					if strings.HasPrefix(comp.description, prefix) {
						companionQuestion = strings.TrimSpace(strings.TrimPrefix(comp.description, prefix))
						break
					}
				}
			}
		}
		qText := firstNonEmptyString(pf.description, pf.title, companionQuestion, fallbackMessage, header)
		questions = append(questions, PendingQuestion{
			ID:            pf.id,
			Header:        header,
			Question:      qText,
			IsOther:       pf.companionID != "" || pf.kind == "text" || pf.kind == "number" || pf.kind == "integer",
			IsMultiSelect: pf.kind == "multiChoice",
			Optional:      !pf.required && pf.kind != "multiChoice",
			Options:       pf.options,
		})
	}
	if len(questions) == 0 {
		return nil, nil, false
	}

	buildContent := func(answers map[string][]string) (map[string]any, error) {
		content := make(map[string]any)
		for _, pf := range activeFields {
			rawAns := answers[pf.id]
			switch pf.kind {
			case "text":
				val := ""
				if len(rawAns) > 0 {
					val = rawAns[0]
				}
				if pf.required && strings.TrimSpace(val) == "" {
					return nil, fmt.Errorf("answer required for %s", firstNonEmptyString(pf.title, pf.id))
				}
				if val != "" || pf.required {
					content[pf.id] = val
				}
			case "number", "integer":
				if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
					if pf.required {
						return nil, fmt.Errorf("numeric answer required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				numStr := strings.TrimSpace(rawAns[0])
				if pf.kind == "integer" {
					iv, err := strconv.ParseInt(numStr, 10, 64)
					if err != nil {
						return nil, fmt.Errorf("integer required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					content[pf.id] = iv
				} else {
					fv, err := strconv.ParseFloat(numStr, 64)
					if err != nil {
						return nil, fmt.Errorf("number required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					content[pf.id] = fv
				}
			case "boolean":
				if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
					if pf.required {
						return nil, fmt.Errorf("selection required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				mapped := pf.optionVals[rawAns[0]]
				if mapped == "" {
					mapped = strings.ToLower(strings.TrimSpace(rawAns[0]))
				}
				content[pf.id] = (mapped == "true")
			case "choice":
				var chosen string
				var custom []string
				for _, a := range rawAns {
					if strings.TrimSpace(a) == "" {
						continue
					}
					if v, ok := pf.optionVals[a]; ok {
						if chosen == "" {
							chosen = v
						} else if pf.companionID != "" {
							custom = append(custom, a)
						}
					} else if pf.validValues[a] {
						if chosen == "" {
							chosen = a
						} else if pf.companionID != "" {
							custom = append(custom, a)
						}
					} else if pf.companionID != "" {
						custom = append(custom, a)
					} else if chosen == "" {
						return nil, fmt.Errorf("invalid choice for %s", firstNonEmptyString(pf.title, pf.id))
					}
				}
				if chosen == "" && len(custom) == 0 {
					if pf.required {
						return nil, fmt.Errorf("selection required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				if chosen != "" {
					content[pf.id] = chosen
				}
				if len(custom) > 0 && pf.companionID != "" {
					content[pf.companionID] = strings.Join(custom, ", ")
				}
			case "multiChoice":
				var selected []string
				var custom []string
				for _, a := range rawAns {
					if v, ok := pf.optionVals[a]; ok {
						if !slices.Contains(selected, v) {
							selected = append(selected, v)
						}
					} else if pf.validValues[a] {
						if !slices.Contains(selected, a) {
							selected = append(selected, a)
						}
					} else if pf.companionID != "" && strings.TrimSpace(a) != "" {
						custom = append(custom, a)
					}
				}
				if len(selected) > 0 || (pf.required && len(custom) == 0) {
					content[pf.id] = selected
				}
				if len(custom) > 0 && pf.companionID != "" {
					content[pf.companionID] = strings.Join(custom, ", ")
				}
			}
		}
		return content, nil
	}

	return questions, buildContent, true
}

func sortIndexedAntigravityFormFields(fields []*agyParsedFormField) {
	if len(fields) < 2 {
		return
	}
	parseIndexed := func(id string) (prefix string, idx int, ok bool) {
		i := len(id)
		for i > 0 && id[i-1] >= '0' && id[i-1] <= '9' {
			i--
		}
		if i == 0 || i == len(id) {
			return "", 0, false
		}
		n, err := strconv.Atoi(id[i:])
		if err != nil {
			return "", 0, false
		}
		return id[:i], n, true
	}
	basePrefix, _, ok := parseIndexed(fields[0].id)
	if !ok {
		return
	}
	type indexedField struct {
		pf  *agyParsedFormField
		idx int
	}
	items := make([]indexedField, len(fields))
	for i, pf := range fields {
		pfx, idx, ok := parseIndexed(pf.id)
		if !ok || pfx != basePrefix {
			return
		}
		items[i] = indexedField{pf: pf, idx: idx}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].idx < items[j].idx
	})
	for i, it := range items {
		fields[i] = it.pf
	}
}

func parseSchemaChoiceOptions(enumVals []string, titledRaw json.RawMessage) ([]PendingQuestionOption, []string) {
	if len(titledRaw) > 0 {
		var entries []struct {
			Const       string `json:"const"`
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if json.Unmarshal(titledRaw, &entries) == nil && len(entries) > 0 {
			var opts []PendingQuestionOption
			var vals []string
			for _, e := range entries {
				if e.Const == "" {
					continue
				}
				lbl := firstNonEmptyString(e.Title, e.Const)
				opts = append(opts, PendingQuestionOption{
					Label:       lbl,
					Description: strings.TrimSpace(e.Description),
				})
				vals = append(vals, e.Const)
			}
			if len(opts) > 0 {
				return opts, vals
			}
		}
	}
	if len(enumVals) > 0 {
		opts := make([]PendingQuestionOption, 0, len(enumVals))
		vals := make([]string, 0, len(enumVals))
		for _, v := range enumVals {
			if strings.TrimSpace(v) == "" {
				continue
			}
			opts = append(opts, PendingQuestionOption{Label: v})
			vals = append(vals, v)
		}
		return opts, vals
	}
	return nil, nil
}

func (s *Service) handleAntigravityElicitationRequest(ctx context.Context, req agyElicitationRequest) (any, error) {
	cancelResp := map[string]any{"action": "cancel"}
	declineResp := map[string]any{"action": "decline"}

	sessID := ""
	threadID := strings.TrimSpace(req.SessionID)
	turnID := ""

	if threadID != "" {
		if sess, _, ok := s.store.FindSessionByThreadID(threadID); ok {
			sessID = sess.ID
			turnID = s.activeTurn(sess.ID)
		}
	}
	if sessID == "" {
		// Only fall back when exactly one Antigravity turn is active so omitted sessionId
		// never routes an elicitation prompt to an arbitrary wrong session.
		s.agy.rt.mu.Lock()
		if len(s.agy.rt.activeTurns) == 1 {
			for tid, ts := range s.agy.rt.activeTurns {
				sessID = ts.sessionID
				threadID = tid
				turnID = ts.turnID
				break
			}
		}
		s.agy.rt.mu.Unlock()
	}
	if sessID == "" {
		return declineResp, nil
	}
	s.agy.rt.mu.Lock()
	elicitTurn := s.agy.rt.activeTurns[threadID]
	s.agy.rt.mu.Unlock()
	if elicitTurn == nil && threadID != "" {
		elicitTurn = s.ensureAntigravityOutOfTurnState(threadID)
	}
	if elicitTurn != nil {
		if turnID == "" {
			turnID = elicitTurn.turnID
		}
		elicitTurn.touchActivity()
		elicitTurn.signalOutOfTurn()
		defer func() {
			elicitTurn.touchActivity()
			elicitTurn.signalOutOfTurn()
		}()
	}

	if strings.EqualFold(strings.TrimSpace(req.Mode), "url") || strings.TrimSpace(req.URL) != "" {
		pReq := PendingRequest{
			Kind:            PendingRequestMcpElicitation,
			SessionID:       sessID,
			ThreadID:        threadID,
			TurnID:          turnID,
			Reason:          req.Message,
			ServerName:      "Antigravity",
			ElicitationMode: "url",
			ElicitationURL:  strings.TrimSpace(req.URL),
		}
		return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
			switch strings.TrimSpace(decision.Action) {
			case "accept":
				return map[string]any{"action": "accept"}, "accepted", nil
			case "decline":
				return declineResp, "declined", nil
			case "cancel":
				return cancelResp, "cancelled", nil
			default:
				return nil, "", fmt.Errorf("unsupported elicitation action %q", decision.Action)
			}
		})
	}

	questions, buildContent, ok := parseAntigravityElicitationQuestions(req.RequestedSchema, req.Message)
	if !ok {
		return declineResp, nil
	}
	itemID := firstNonEmptyString(req.ElicitationID, newID("ask"))
	pReq := PendingRequest{
		Kind:      PendingRequestUserInput,
		SessionID: sessID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    itemID,
		Reason:    req.Message,
		Questions: questions,
	}
	return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "", "accept", "answer", "answered":
			content, err := buildContent(decision.Answers)
			if err != nil {
				return nil, "", err
			}
			return map[string]any{
				"action":  "accept",
				"content": content,
			}, "answered", nil
		case "decline":
			return declineResp, "declined", nil
		case "cancel":
			return cancelResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
		}
	})
}
