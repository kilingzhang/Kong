//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type agyPermissionPolicyInput struct {
	sess                agentproto.Session
	proj                agentproto.Project
	req                 agyPermissionRequest
	mem                 agySessionApprovalMemory
	turnID              string
	allowOnceID         string
	allowAlwaysID       string
	rejectID            string
	sessionScopeWarning string
	isEdit              bool
	kind                string
	diffs               []agentproto.FileChangeSummary
	cancelResp          map[string]any
}

func (d *Driver) handleAntigravityPermissionRequest(ctx context.Context, req agyPermissionRequest) (any, error) {
	cancelResp := map[string]any{
		"outcome": map[string]any{"outcome": "cancelled"},
	}

	sess, proj, ok := d.svc.Store().FindSessionByThreadID(req.SessionID)
	if !ok {
		return cancelResp, nil
	}

	d.agy.rt.mu.Lock()
	ts := d.agy.rt.activeTurns[req.SessionID]
	mem := d.agy.rt.sessionApprovals[sess.ID]
	d.agy.rt.mu.Unlock()
	if ts == nil {
		ts = d.ensureAntigravityOutOfTurnState(req.SessionID)
	}
	if ts != nil {
		ts.touchActivity()
		ts.signalOutOfTurn()
		defer func() {
			ts.touchActivity()
			ts.signalOutOfTurn()
		}()
	}

	turnID := d.svc.ActiveTurnForSession(sess.ID)
	if turnID == "" && ts != nil {
		turnID = ts.turnID
	}

	// 1. Questions disguised as interaction_* permission calls -> render as Ask Card!
	if strings.HasPrefix(req.ToolCall.ToolCallID, "interaction_") && len(req.Options) > 0 {
		if resp, err, handled := d.handleAntigravityInteractionPermission(ctx, sess, req, turnID, cancelResp); handled {
			return resp, err
		}
	}

	// 2. Scheduler approval gate & dynamic SandboxMode policy evaluation.
	allowOnceID := agentsvc.FirstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_once"),
		pickAntigravityPermissionOption(req.Options, "allow_always"),
	)
	allowAlwaysID := agentsvc.FirstNonEmptyString(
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

	in := agyPermissionPolicyInput{
		sess:                sess,
		proj:                proj,
		req:                 req,
		mem:                 mem,
		turnID:              turnID,
		allowOnceID:         allowOnceID,
		allowAlwaysID:       allowAlwaysID,
		rejectID:            rejectID,
		sessionScopeWarning: sessionScopeWarning,
		isEdit:              isEdit,
		kind:                kind,
		diffs:               diffs,
		cancelResp:          cancelResp,
	}
	if resp, err, handled := d.evaluateAntigravityPermissionPolicy(ctx, in); handled {
		return resp, err
	}
	return d.awaitAntigravityApprovalDecision(ctx, in)
}

func (d *Driver) handleAntigravityInteractionPermission(ctx context.Context, sess agentproto.Session, req agyPermissionRequest, turnID string, cancelResp map[string]any) (any, error, bool) {
	opts := make([]agentproto.PendingQuestionOption, 0, len(req.Options))
	labelToOptionID := make(map[string]string, len(req.Options))
	for _, o := range req.Options {
		if strings.TrimSpace(o.OptionID) == "" {
			continue
		}
		lbl := agentsvc.FirstNonEmptyString(o.Name, o.OptionID)
		opts = append(opts, agentproto.PendingQuestionOption{
			Label: lbl,
		})
		labelToOptionID[lbl] = o.OptionID
	}
	if len(opts) == 0 {
		return nil, nil, false
	}
	qText := agentsvc.FirstNonEmptyString(req.ToolCall.Title, "Choose an option.")
	pReq := agentproto.PendingRequest{
		Kind:      agentproto.PendingRequestUserInput,
		SessionID: sess.ID,
		ThreadID:  req.SessionID,
		TurnID:    turnID,
		ItemID:    req.ToolCall.ToolCallID,
		Questions: []agentproto.PendingQuestion{{
			ID:       req.ToolCall.ToolCallID,
			Header:   "Question",
			Question: qText,
			IsOther:  true,
			Options:  opts,
		}},
	}
	resp, err := d.svc.WaitPendingRequest(ctx, pReq, cancelResp, func(decision agentproto.RequestDecision) (any, string, error) {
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
			// Typed custom answer outside listed options: avoid auto-selecting a fixed action button,
			// cancel cleanly and forward user answers in `_meta.answers`.
			ansCopy := make(map[string][]string, len(decision.Answers))
			for k, v := range decision.Answers {
				ansCopy[k] = append([]string(nil), v...)
			}
			return map[string]any{
				"outcome": map[string]any{"outcome": "cancelled"},
				"_meta":   map[string]any{"answers": ansCopy},
			}, "answered", nil
		default:
			return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
		}
	})
	return resp, err, true
}

func (d *Driver) evaluateAntigravityPermissionPolicy(ctx context.Context, in agyPermissionPolicyInput) (any, error, bool) {
	selectedOutcome := func(optID string) any {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": optID},
		}
	}

	if !agentsvc.AllSchedulersNil(&in.sess) {
		if hc := d.svc.HookChain(); hc != nil {
			aReq := agentsvc.ApprovalRequest{
				TurnID:   in.turnID,
				ItemID:   in.req.ToolCall.ToolCallID,
				Kind:     agentproto.PendingRequestCommandExecution,
				ToolName: agentsvc.FirstNonEmptyString(in.req.ToolCall.Title, in.kind),
			}
			if in.isEdit {
				aReq.Kind = agentproto.PendingRequestFileChange
				for _, d := range in.diffs {
					aReq.Changes = append(aReq.Changes, agentproto.FileChangeMeta{Path: d.Path, Kind: d.Kind})
				}
				if len(aReq.Changes) == 0 {
					for _, loc := range in.req.ToolCall.Locations {
						if p := strings.TrimSpace(loc.Path); p != "" {
							aReq.Changes = append(aReq.Changes, agentproto.FileChangeMeta{Path: p, Kind: in.kind})
						}
					}
				}
			}
			sessCopy := agentproto.CloneSession(in.sess)
			if dec, dErr := hc.RunOnApprovalRequest(ctx, &sessCopy, aReq); dErr == nil {
				if dec.Action == agentsvc.ApprovalDeny {
					if in.rejectID != "" {
						return selectedOutcome(in.rejectID), nil, true
					}
					return in.cancelResp, nil, true
				}
				if dec.Action == agentsvc.ApprovalAllow && in.allowOnceID != "" {
					return selectedOutcome(in.allowOnceID), nil, true
				}
			}
		}
	}

	if isAntigravityKongControlMCPRequest(in.req.ToolCall.Title, in.req.ToolCall.RawInput) && in.allowOnceID != "" {
		return selectedOutcome(in.allowOnceID), nil, true
	}

	runtimeMode := agentproto.NormalizeRuntimeMode(in.sess.RuntimeMode)
	if runtimeMode == agentproto.RuntimeModeFullAccess && in.allowOnceID != "" {
		return selectedOutcome(in.allowOnceID), nil, true
	}
	if runtimeMode != agentproto.RuntimeModeAuto {
		if (in.kind == "read" || in.kind == "search") && in.allowOnceID != "" {
			allSafe := len(in.req.ToolCall.Locations) > 0
			for _, loc := range in.req.ToolCall.Locations {
				if !isPathWithinWorkspaceSafe(loc.Path, in.proj.RootPath) {
					allSafe = false
					break
				}
			}
			if allSafe {
				return selectedOutcome(in.allowOnceID), nil, true
			}
		}

		if in.isEdit && in.allowOnceID != "" {
			if in.mem.allowEdits {
				return selectedOutcome(in.allowOnceID), nil, true
			}
			if runtimeMode == agentproto.RuntimeModeWorkspaceWrite && antigravityMutationStaysInWorkspace(in.req.ToolCall, in.proj.RootPath) {
				return selectedOutcome(in.allowOnceID), nil, true
			}
		}

		if !in.isEdit && in.mem.allowCommands && in.allowOnceID != "" {
			return selectedOutcome(in.allowOnceID), nil, true
		}
	}
	return nil, nil, false
}

func (d *Driver) awaitAntigravityApprovalDecision(ctx context.Context, in agyPermissionPolicyInput) (any, error) {
	// Build PendingRequest for user approval.
	var pReq agentproto.PendingRequest
	if in.isEdit {
		changes := in.diffs
		if len(changes) == 0 {
			for _, loc := range in.req.ToolCall.Locations {
				changes = append(changes, agentproto.FileChangeSummary{
					Path: relativizePathIfUnder(loc.Path, in.proj.RootPath),
					Kind: "update",
				})
			}
			if len(changes) == 0 {
				if rawPaths, unknown := antigravityChangedPathsOfToolCall(in.req.ToolCall); !unknown {
					for _, rp := range rawPaths {
						changes = append(changes, agentproto.FileChangeSummary{
							Path: relativizePathIfUnder(rp, in.proj.RootPath),
							Kind: "update",
						})
					}
				}
			}
		}
		pReq = agentproto.PendingRequest{
			Kind:                agentproto.PendingRequestFileChange,
			SessionID:           in.sess.ID,
			ThreadID:            in.req.SessionID,
			TurnID:              in.turnID,
			ItemID:              in.req.ToolCall.ToolCallID,
			Reason:              in.req.ToolCall.Title,
			Changes:             changes,
			AllowSessionScope:   in.allowAlwaysID != "",
			SessionScopeWarning: in.sessionScopeWarning,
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
		if len(in.req.ToolCall.RawInput) > 0 {
			_ = json.Unmarshal(in.req.ToolCall.RawInput, &inCmd)
		}
		cmd := agentsvc.FirstNonEmptyString(inCmd.CommandLine, inCmd.CommandLineSnake, inCmd.CommandLineCamel, inCmd.Command, in.req.ToolCall.Title)
		cwd := agentsvc.FirstNonEmptyString(inCmd.CwdCap, inCmd.WorkingDirectory, inCmd.Cwd, in.proj.RootPath)
		pReq = agentproto.PendingRequest{
			Kind:                agentproto.PendingRequestCommandExecution,
			SessionID:           in.sess.ID,
			ThreadID:            in.req.SessionID,
			TurnID:              in.turnID,
			ItemID:              in.req.ToolCall.ToolCallID,
			Reason:              in.req.ToolCall.Title,
			Command:             agentproto.UnwrapShellCommand(cmd),
			Cwd:                 cwd,
			AllowSessionScope:   in.allowAlwaysID != "",
			SessionScopeWarning: in.sessionScopeWarning,
		}
	}

	return d.svc.WaitPendingRequest(ctx, pReq, in.cancelResp, func(decision agentproto.RequestDecision) (any, string, error) {
		action := strings.TrimSpace(decision.Action)
		grantSession := action == "acceptForSession" || (action == "accept" && strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session"))
		switch action {
		case "accept", "acceptForSession":
			chosen := in.allowOnceID
			outcome := "accepted"
			if grantSession && in.allowAlwaysID != "" {
				chosen = in.allowAlwaysID
				outcome = "acceptedForSession"
				d.agy.rt.mu.Lock()
				if d.agy.rt.sessionApprovals == nil {
					d.agy.rt.sessionApprovals = make(map[string]agySessionApprovalMemory)
				}
				cur := d.agy.rt.sessionApprovals[in.sess.ID]
				if in.isEdit {
					cur.allowEdits = true
				} else {
					cur.allowCommands = true
				}
				d.agy.rt.sessionApprovals[in.sess.ID] = cur
				d.agy.rt.mu.Unlock()
			}
			if chosen == "" {
				return nil, "", errors.New("no allow option offered by Antigravity")
			}
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": chosen},
			}, outcome, nil
		case "decline":
			if in.rejectID != "" {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": in.rejectID},
				}, "declined", nil
			}
			return in.cancelResp, "declined", nil
		case "cancel":
			return in.cancelResp, "cancelled", nil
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
	options     []agentproto.PendingQuestionOption
	optionVals  map[string]string // label -> raw value
	validValues map[string]bool
	companionID string
}

func parseAntigravityElicitationQuestions(rawSchema json.RawMessage, fallbackMessage string) ([]agentproto.PendingQuestion, func(map[string][]string) (map[string]any, error), bool) {
	activeFields, byID, ok := parseAntigravityElicitationFormFields(rawSchema)
	if !ok {
		return nil, nil, false
	}
	questions := buildAntigravityElicitationQuestions(activeFields, byID, fallbackMessage)
	if len(questions) == 0 {
		return nil, nil, false
	}

	buildContent := func(answers map[string][]string) (map[string]any, error) {
		content := make(map[string]any)
		for _, pf := range activeFields {
			if err := applyAntigravityElicitationAnswer(pf, answers[pf.id], content); err != nil {
				return nil, err
			}
		}
		return content, nil
	}

	return questions, buildContent, true
}

func parseAntigravityElicitationFormFields(rawSchema json.RawMessage) ([]*agyParsedFormField, map[string]*agyParsedFormField, bool) {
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

	rawOrder := agentsvc.OrderedObjectKeysFromRaw(rawSchema, "properties")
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
		pf, ok := parseAntigravitySingleFormField(id, schema.Properties[id], reqSet[id])
		if !ok {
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
		if !folded[pf.id] {
			activeFields = append(activeFields, pf)
		}
	}
	sortIndexedAntigravityFormFields(activeFields)
	return activeFields, byID, true
}

func parseAntigravitySingleFormField(id string, rawProp json.RawMessage, required bool) (*agyParsedFormField, bool) {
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
	if json.Unmarshal(rawProp, &prop) != nil {
		return nil, false
	}
	pf := &agyParsedFormField{
		id:          id,
		title:       strings.TrimSpace(prop.Title),
		description: strings.TrimSpace(prop.Description),
		required:    required,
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
			return nil, false
		}
		opts, vals := parseSchemaChoiceOptions(prop.Items.Enum, prop.Items.AnyOf)
		if len(opts) == 0 {
			return nil, false
		}
		pf.kind = "multiChoice"
		pf.options = opts
		for i, o := range opts {
			pf.optionVals[o.Label] = vals[i]
			pf.validValues[vals[i]] = true
		}
	case "boolean":
		pf.kind = "boolean"
		pf.options = []agentproto.PendingQuestionOption{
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
		return nil, false
	}
	return pf, true
}

func buildAntigravityElicitationQuestions(activeFields []*agyParsedFormField, byID map[string]*agyParsedFormField, fallbackMessage string) []agentproto.PendingQuestion {
	questions := make([]agentproto.PendingQuestion, 0, len(activeFields))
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
		qText := agentsvc.FirstNonEmptyString(pf.description, pf.title, companionQuestion, fallbackMessage, header)
		choicesOnly := pf.kind == "boolean"
		questions = append(questions, agentproto.PendingQuestion{
			ID:            pf.id,
			Header:        header,
			Question:      qText,
			IsOther:       !choicesOnly,
			ChoicesOnly:   choicesOnly,
			IsMultiSelect: pf.kind == "multiChoice",
			Optional:      !pf.required && pf.kind != "multiChoice",
			Options:       pf.options,
		})
	}
	return questions
}

func applyAntigravityElicitationAnswer(pf *agyParsedFormField, rawAns []string, content map[string]any) error {
	switch pf.kind {
	case "text":
		val := ""
		if len(rawAns) > 0 {
			val = rawAns[0]
		}
		if pf.required && strings.TrimSpace(val) == "" {
			return fmt.Errorf("answer required for %s", agentsvc.FirstNonEmptyString(pf.title, pf.id))
		}
		if val != "" || pf.required {
			content[pf.id] = val
		}
	case "number", "integer":
		if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
			if pf.required {
				return fmt.Errorf("numeric answer required for %s", agentsvc.FirstNonEmptyString(pf.title, pf.id))
			}
			return nil
		}
		numStr := strings.TrimSpace(rawAns[0])
		if pf.kind == "integer" {
			iv, err := strconv.ParseInt(numStr, 10, 64)
			if err != nil {
				return fmt.Errorf("integer required for %s", agentsvc.FirstNonEmptyString(pf.title, pf.id))
			}
			content[pf.id] = iv
		} else {
			fv, err := strconv.ParseFloat(numStr, 64)
			if err != nil {
				return fmt.Errorf("number required for %s", agentsvc.FirstNonEmptyString(pf.title, pf.id))
			}
			content[pf.id] = fv
		}
	case "boolean":
		if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
			if pf.required {
				return fmt.Errorf("selection required for %s", agentsvc.FirstNonEmptyString(pf.title, pf.id))
			}
			return nil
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
			trimmed := strings.TrimSpace(a)
			if trimmed == "" {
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
				chosen = trimmed
			}
		}
		if chosen == "" && len(custom) == 0 {
			if pf.required {
				return fmt.Errorf("selection required for %s", agentsvc.FirstNonEmptyString(pf.title, pf.id))
			}
			return nil
		}
		if chosen != "" {
			content[pf.id] = chosen
		}
		if len(custom) > 0 && pf.companionID != "" {
			content[pf.companionID] = strings.Join(custom, "\n")
		}
	case "multiChoice":
		var selected []string
		var custom []string
		for _, a := range rawAns {
			trimmed := strings.TrimSpace(a)
			if trimmed == "" && !pf.validValues[a] {
				continue
			}
			if v, ok := pf.optionVals[a]; ok {
				if !slices.Contains(selected, v) {
					selected = append(selected, v)
				}
			} else if pf.validValues[a] {
				if !slices.Contains(selected, a) {
					selected = append(selected, a)
				}
			} else if pf.companionID != "" && trimmed != "" {
				custom = append(custom, a)
			} else if trimmed != "" && !slices.Contains(selected, trimmed) {
				selected = append(selected, trimmed)
			}
		}
		if len(selected) > 0 || (pf.required && len(custom) == 0) {
			content[pf.id] = selected
		}
		if len(custom) > 0 && pf.companionID != "" {
			content[pf.companionID] = strings.Join(custom, "\n")
		}
	}
	return nil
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

func parseSchemaChoiceOptions(enumVals []string, titledRaw json.RawMessage) ([]agentproto.PendingQuestionOption, []string) {
	if len(titledRaw) > 0 {
		var entries []struct {
			Const       string `json:"const"`
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if json.Unmarshal(titledRaw, &entries) == nil && len(entries) > 0 {
			var opts []agentproto.PendingQuestionOption
			var vals []string
			for _, e := range entries {
				if e.Const == "" {
					continue
				}
				lbl := agentsvc.FirstNonEmptyString(e.Title, e.Const)
				opts = append(opts, agentproto.PendingQuestionOption{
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
		opts := make([]agentproto.PendingQuestionOption, 0, len(enumVals))
		vals := make([]string, 0, len(enumVals))
		for _, v := range enumVals {
			if strings.TrimSpace(v) == "" {
				continue
			}
			opts = append(opts, agentproto.PendingQuestionOption{Label: v})
			vals = append(vals, v)
		}
		return opts, vals
	}
	return nil, nil
}

func (d *Driver) handleAntigravityElicitationRequest(ctx context.Context, req agyElicitationRequest) (any, error) {
	cancelResp := map[string]any{"action": "cancel"}
	declineResp := map[string]any{"action": "decline"}

	sessID := ""
	threadID := strings.TrimSpace(req.SessionID)
	turnID := ""

	if threadID != "" {
		if sess, _, ok := d.svc.Store().FindSessionByThreadID(threadID); ok {
			sessID = sess.ID
			turnID = d.svc.ActiveTurnForSession(sess.ID)
		}
	}
	if sessID == "" {
		// Only fall back when exactly one Antigravity turn is active so omitted sessionId
		// never routes an elicitation prompt to an arbitrary wrong session.
		d.agy.rt.mu.Lock()
		if len(d.agy.rt.activeTurns) == 1 {
			for tid, ts := range d.agy.rt.activeTurns {
				sessID = ts.sessionID
				threadID = tid
				turnID = ts.turnID
				break
			}
		}
		d.agy.rt.mu.Unlock()
	}
	if sessID == "" {
		return declineResp, nil
	}
	d.agy.rt.mu.Lock()
	elicitTurn := d.agy.rt.activeTurns[threadID]
	d.agy.rt.mu.Unlock()
	if elicitTurn == nil && threadID != "" {
		elicitTurn = d.ensureAntigravityOutOfTurnState(threadID)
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
		pReq := agentproto.PendingRequest{
			Kind:            agentproto.PendingRequestMcpElicitation,
			SessionID:       sessID,
			ThreadID:        threadID,
			TurnID:          turnID,
			Reason:          req.Message,
			ServerName:      "Antigravity",
			ElicitationMode: "url",
			ElicitationURL:  strings.TrimSpace(req.URL),
		}
		return d.svc.WaitPendingRequest(ctx, pReq, cancelResp, func(decision agentproto.RequestDecision) (any, string, error) {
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
	itemID := agentsvc.FirstNonEmptyString(req.ElicitationID, agentsvc.NewEntityID("ask"))
	pReq := agentproto.PendingRequest{
		Kind:      agentproto.PendingRequestUserInput,
		SessionID: sessID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    itemID,
		Reason:    req.Message,
		Questions: questions,
	}
	return d.svc.WaitPendingRequest(ctx, pReq, cancelResp, func(decision agentproto.RequestDecision) (any, string, error) {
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
