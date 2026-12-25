//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAntigravityKongControlMCPRequestStrictMatching(t *testing.T) {
	if !isAntigravityKongControlMCPRequest("MCP Tool goal_complete", json.RawMessage(`{"ServerName":"kong-ctrlmcp","ToolName":"goal_complete"}`)) {
		t.Fatal("expected valid call_mcp_tool Kong control MCP request to match")
	}
	if !isAntigravityKongControlMCPRequest("Run mcp_kong-ctrlmcp_goal_complete?", json.RawMessage(`{"summary":"done"}`)) {
		t.Fatal("expected valid direct Kong control MCP title to match")
	}
	cases := []struct {
		name  string
		title string
		raw   string
	}{
		{"spoofed github tool", "Run mcp_github_create_issue", `{"ServerName":"kong-ctrlmcp","ToolName":"goal_complete"}`},
		{"running generic tool with ServerName arg", "Running create_issue", `{"ServerName":"kong-ctrlmcp","ToolName":"goal_complete"}`},
		{"mismatched proxied tool name", "MCP Tool create_issue", `{"ServerName":"kong-ctrlmcp","ToolName":"goal_complete"}`},
		{"commandLine spoof", "Run mcp_kong-ctrlmcp_goal_complete", `{"CommandLine":"Run mcp_kong-ctrlmcp_goal_complete"}`},
		{"non-control mcp tool", "Run mcp_kong-ctrlmcp_unknown_tool", `{}`},
	}
	for _, tc := range cases {
		if isAntigravityKongControlMCPRequest(tc.title, json.RawMessage(tc.raw)) {
			t.Fatalf("%s unexpectedly matched as Kong control MCP", tc.name)
		}
	}
}

func TestAntigravityChangedPathsAndRuntimeModeAuto(t *testing.T) {
	projRoot := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "escape.txt")
	insideFile := filepath.Join(projRoot, "a.go")

	// Locations say inside, but RawInput points outside -> WorkspaceWrite must reject auto-approve (#43046).
	tcEscape := agyPermToolCall{
		Kind:     "edit",
		Title:    "Edit file",
		RawInput: json.RawMessage(`{"TargetFile":` + mustJSONQuote(outsideFile) + `}`),
	}
	tcEscape.Locations = []struct {
		Path string `json:"path"`
		Line *int   `json:"line,omitempty"`
	}{{Path: insideFile}}
	if antigravityMutationStaysInWorkspace(tcEscape, projRoot) {
		t.Fatal("expected RawInput outside path to fail workspace containment check")
	}

	// Content changes[] move with inside oldPath & outside path must fail containment.
	tcMove := agyPermToolCall{
		Kind:    "move",
		Title:   "Move file",
		Content: json.RawMessage(`[{"type":"diff","changes":[{"operation":"move","oldPath":` + mustJSONQuote(insideFile) + `,"path":` + mustJSONQuote(outsideFile) + `}]}]`),
	}
	if antigravityMutationStaysInWorkspace(tcMove, projRoot) {
		t.Fatal("expected content changes[] move outside workspace to fail containment check")
	}

	// Unknown operation in changes[] or unread marker marks paths unknown -> fails containment.
	tcUnknownOp := agyPermToolCall{
		Kind:    "edit",
		Content: json.RawMessage(`[{"type":"diff","changes":[{"operation":"chmod","path":` + mustJSONQuote(insideFile) + `}]}]`),
	}
	if antigravityMutationStaysInWorkspace(tcUnknownOp, projRoot) {
		t.Fatal("expected unknown content operation to fail containment check")
	}

	// Oversized RawInput path key is blanked after preserveAntigravityRawInputPaths and fails closed.
	hugePath := filepath.Join(projRoot, strings.Repeat("x", agyToolTextLimit+50))
	sentRaw := json.RawMessage(`{"TargetFile":` + mustJSONQuote(hugePath) + `}`)
	sanitized := preserveAntigravityRawInputPaths(sentRaw, sanitizeAntigravityJSONPayload(sentRaw, agyPayloadTextBudget))
	if antigravityMutationStaysInWorkspace(agyPermToolCall{Kind: "edit", RawInput: sanitized}, projRoot) {
		t.Fatal("expected blanked oversized rawInput path to fail containment check")
	}

	// RuntimeModeAuto surfaces permission request to user instead of auto-approving edits.
	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	proj, _, err := svc.AddProject("AutoModeProj", projRoot)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "auto test",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.RuntimeMode = agentproto.RuntimeModeAuto
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "thr-auto-1", time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatal(err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	permReq := agyPermissionRequest{
		SessionID: "thr-auto-1",
		ToolCall: agyPermToolCall{
			ToolCallID: "call-auto-edit",
			Kind:       "edit",
			Title:      "Edit inside file",
			RawInput:   json.RawMessage(`{"TargetFile":` + mustJSONQuote(insideFile) + `}`),
		},
		Options: []agyPermissionOption{
			{OptionID: "allow-once", Name: "Allow once", Kind: "allow_once"},
			{OptionID: "reject-once", Name: "Reject", Kind: "reject_once"},
		},
	}
	resp, pErr := mustAgyDriver(t, svc).handleAntigravityPermissionRequest(reqCtx, permReq)
	if pErr != nil {
		t.Fatalf("handleAntigravityPermissionRequest: %v", pErr)
	}
	rawResp, _ := json.Marshal(resp)
	if strings.Contains(string(rawResp), `"allow-once"`) {
		t.Fatalf("expected RuntimeModeAuto NOT to auto-approve edit via Kong policy, got %s", string(rawResp))
	}
}

func TestAntigravityUpdateStepsChecklistAndSwarmSubagent(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	var (
		evMu   sync.Mutex
		events []agentproto.SessionEvent
	)
	svc, _ := setupIsolatedAntigravityService(t, peer, func(ev agentproto.SessionEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	projRoot := t.TempDir()
	proj, _, err := svc.AddProject("StepsAndSwarm", projRoot)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "plan+swarm",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	ts := &agyActiveTurnState{
		sessionID:   sess.ID,
		threadID:    "thr-steps-1",
		turnID:      "turn-steps-1",
		projectRoot: projRoot,
		toolIdxByID: make(map[string]int),
	}

	// #41923: update_steps becomes turn_plan_updated without creating any tool item, and skips cancelled/skipped steps.
	updateStart := json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"call-plan-1","title":"Run update_steps","kind":"other","rawInput":{"steps":[{"title":"Audit code","status":"done"},{"title":"Run tests","status":"in_progress"},{"title":"Drop skipped","status":"skipped"},{"title":"Drop cancelled","status":"cancelled"}]}}`)
	updateFollow := json.RawMessage(`{"sessionUpdate":"tool_call_update","toolCallId":"call-plan-1","status":"completed"}`)
	mustAgyDriver(t, svc).handleAntigravityToolUpdate(ts, updateStart)
	mustAgyDriver(t, svc).handleAntigravityToolUpdate(ts, updateFollow)

	ts.mu.Lock()
	itemsCopy := append([]agentproto.TurnItem(nil), ts.items...)
	ts.mu.Unlock()
	if len(itemsCopy) != 1 || itemsCopy[0].Kind != "plan" || itemsCopy[0].Status != "completed" ||
		!strings.Contains(itemsCopy[0].Text, "- [x] Audit code") || !strings.Contains(itemsCopy[0].Text, "- [-] Run tests") ||
		strings.Contains(itemsCopy[0].Text, "Drop skipped") || strings.Contains(itemsCopy[0].Text, "Drop cancelled") {
		t.Fatalf("expected only settled checklist plan item from update_steps, got %+v", itemsCopy)
	}
	evMu.Lock()
	hasPlanEvent := false
	for _, ev := range events {
		if ev.Type == "turn_plan_updated" && ev.Status == "completed" && strings.Contains(ev.Text, "- [x] Audit code") {
			hasPlanEvent = true
		}
	}
	evMu.Unlock()
	if !hasPlanEvent {
		t.Fatalf("expected settled turn_plan_updated event, got %+v", events)
	}
	hydratedPlan := buildTranscriptToolTurnItem("tc-plan-hyd", "update_steps", json.RawMessage(`{"steps":[{"title":"Inspect","status":"done"},{"title":"Verify","status":"in_progress"},{"title":"Skip me","status":"skipped"}]}`))
	if hydratedPlan.Kind != "plan" || hydratedPlan.Source != "checklist" || hydratedPlan.Status != "completed" ||
		!strings.Contains(hydratedPlan.Text, "- [x] Inspect") || !strings.Contains(hydratedPlan.Text, "- [-] Verify") || strings.Contains(hydratedPlan.Text, "Skip me") {
		t.Fatalf("unexpected hydrated update_steps plan item: %+v", hydratedPlan)
	}

	// #42649: swarm action=add creates subagent item + readable swarm board actions + killed/parked settlement.
	rawAdd := json.RawMessage(`{"action":"add","name":"worker","brief":"Audit packages","tasks":["Check a","Check b"]}`)
	itemAdd, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "call-swarm-add"}, agyRawToolUpdate{
		ToolCallID: "call-swarm-add",
		RawInput:   rawAdd,
		Title:      ptrString("Run swarm"),
		Status:     ptrString("running"),
	}, projRoot, nil)
	if itemAdd.Kind != "subagent" || len(itemAdd.Subagents) != 2 || itemAdd.Subagents[0].Role != "@worker-1" || itemAdd.Subagents[1].Role != "@worker-2" {
		t.Fatalf("unexpected swarm add item: %+v", itemAdd)
	}
	itemKill, _, _ := mergeAntigravityToolItemWithEditCache(agentproto.TurnItem{ID: "call-swarm-kill"}, agyRawToolUpdate{
		ToolCallID: "call-swarm-kill",
		RawInput:   json.RawMessage(`{"action":"kill","name":"worker-1"}`),
		Title:      ptrString("Run swarm"),
		Status:     ptrString("completed"),
	}, projRoot, nil)
	if itemKill.Command != "Kill @worker-1" {
		t.Fatalf("expected readable kill title, got %+v", itemKill)
	}
	members := map[string]AntigravitySwarmMember{
		"child-k": {ConversationID: "child-k", Name: "w1", Killed: true},
		"child-p": {ConversationID: "child-p", Name: "w2", Parked: true},
	}
	sKilled := agentproto.SubagentStateMeta{ThreadID: "child-k", Status: agentproto.SubagentStatusRunning}
	if settled, st := applyAntigravitySwarmMemberSettlement(members, &sKilled, 12345); !settled || st != agentproto.SubagentStatusInterrupted {
		t.Fatalf("expected killed swarm member to settle interrupted, got (%v, %q)", settled, st)
	}
	sParked := agentproto.SubagentStateMeta{ThreadID: "child-p", Status: agentproto.SubagentStatusRunning}
	if settled, st := applyAntigravitySwarmMemberSettlement(members, &sParked, 12345); !settled || st != agentproto.SubagentStatusCompleted {
		t.Fatalf("expected parked swarm member to settle completed, got (%v, %q)", settled, st)
	}
	_ = ctx
}

func TestAntigravityElicitationOptionalAndQuestionHeader(t *testing.T) {
	// #43258 + #43380 + #43251: title without description gets Question N header; optional fields can be skipped.
	rawSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"q_title": {"type": "string", "title": "Which database should we use?", "enum": ["Postgres", "SQLite"]},
			"q_num":   {"type": "integer", "title": "Port", "description": "Optional port"},
			"q_bool":  {"type": "boolean", "title": "Confirm"},
			"q_req":   {"type": "string", "title": "Project Name"}
		},
		"required": ["q_req"]
	}`)
	qs, buildContent, ok := parseAntigravityElicitationQuestions(rawSchema, "The agent has questions.")
	if !ok || len(qs) != 4 {
		t.Fatalf("unexpected questions: ok=%v qs=%+v", ok, qs)
	}
	if qs[0].Header != "Question 1" || qs[0].Question != "Which database should we use?" || !qs[0].Optional {
		t.Fatalf("unexpected #43258/#43380 question 0: %+v", qs[0])
	}
	if !qs[1].Optional || !qs[2].Optional || qs[3].Optional {
		t.Fatalf("unexpected Optional flags: q1=%v q2=%v q3=%v", qs[1].Optional, qs[2].Optional, qs[3].Optional)
	}
	content, err := buildContent(map[string][]string{"q_req": {"Kong"}})
	if err != nil {
		t.Fatalf("expected skipping optional fields to succeed, got %v", err)
	}
	if content["q_req"] != "Kong" || len(content) != 1 {
		t.Fatalf("expected only required field in content, got %+v", content)
	}
	if _, err := buildContent(map[string][]string{}); err == nil {
		t.Fatal("expected missing required field to fail")
	}
}

func TestAntigravityThinkingLevelsTextAttachmentsAndDriverCaps(t *testing.T) {
	// 1. #41699 & #42931: thinking-level catalog preservation across probe & non-authoritative live session.
	existing := []agentproto.ModelOption{
		{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
		{ID: "gemini-3-pro", DisplayName: "Gemini 3 Pro", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
	}
	liveCfg := []agyConfigOption{
		{
			ID:           "model",
			Type:         "select",
			CurrentValue: "claude-opus-4-6",
			Options:      json.RawMessage(`[{"value":"claude-opus-4-6","name":"Claude Opus 4.6"},{"value":"gemini-3-pro","name":"Gemini 3 Pro"}]`),
		},
		{
			ID:           "thought_level",
			Type:         "select",
			CurrentValue: "low",
			Options:      json.RawMessage(`[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"},{"value":"high","name":"High"}]`),
		},
	}
	discovered := parseModelsFromConfigOptions(liveCfg)
	liveMerged := mergeAntigravityModelCatalog(existing, discovered, liveCfg, false)
	if liveMerged[0].DefaultReasoningEffort != "high" {
		t.Fatalf("non-authoritative live update must not overwrite default thinking level, got %q", liveMerged[0].DefaultReasoningEffort)
	}
	if liveMerged[1].DefaultReasoningEffort != "medium" || len(liveMerged[1].SupportedEfforts) != 3 {
		t.Fatalf("expected unobserved model thinking levels preserved, got %+v", liveMerged[1])
	}
	authMerged := mergeAntigravityModelCatalog(existing, discovered, liveCfg, true)
	if authMerged[0].DefaultReasoningEffort != "low" {
		t.Fatalf("authoritative catalog update should adopt reported default, got %q", authMerged[0].DefaultReasoningEffort)
	}

	// 2. #42545 / #41982 / #45979: AGY_CLI_DISABLE_AUTO_UPDATE=true and AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1
	// are always set, and host TMPDIR is inherited rather than overwritten with a per-session folder.
	envList := buildIsolatedAntigravityEnv([]string{"PATH=/usr/bin", "TMPDIR=/host/tmp", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=0"}, "/tmp/gem", "")
	if !slices.Contains(envList, "AGY_CLI_DISABLE_AUTO_UPDATE=true") {
		t.Fatalf("expected AGY_CLI_DISABLE_AUTO_UPDATE=true in isolated env, got %v", envList)
	}
	if !slices.Contains(envList, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1") {
		t.Fatalf("expected AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 in isolated env, got %v", envList)
	}
	if slices.Contains(envList, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=0") {
		t.Fatalf("expected ambient AGY_CLI_FORCE_FILE_TOKEN_STORAGE scrubbed, got %v", envList)
	}
	if !slices.Contains(envList, "TMPDIR=/host/tmp") {
		t.Fatalf("expected host TMPDIR preserved, got %v", envList)
	}

	// 3. #39456 & #42594: UTF-16LE/BE BOM decode and invalid/binary fallback.
	utf16LE := []byte{0xFF, 0xFE, 'H', 0x00, 'i', 0x00}
	if got, ok := decodeAntigravityTextAttachment(utf16LE); !ok || got != "Hi" {
		t.Fatalf("UTF-16LE BOM decode = (%q, %v), want (\"Hi\", true)", got, ok)
	}
	utf16BE := []byte{0xFE, 0xFF, 0x00, 'O', 0x00, 'k'}
	if got, ok := decodeAntigravityTextAttachment(utf16BE); !ok || got != "Ok" {
		t.Fatalf("UTF-16BE BOM decode = (%q, %v), want (\"Ok\", true)", got, ok)
	}
	if _, ok := decodeAntigravityTextAttachment([]byte{'a', 0x00, 'b'}); ok {
		t.Fatal("expected binary NUL payload to be rejected")
	}
	if _, ok := decodeAntigravityTextAttachment([]byte{0xFF, 0xFE, 0x00, 0xD8}); ok {
		t.Fatal("expected unpaired UTF-16 surrogate to be rejected")
	}
	badTxt := filepath.Join(t.TempDir(), "raw.txt")
	_ = os.WriteFile(badTxt, []byte{0xff, 0xfe, 0x00, 0xd8}, 0o600)
	var capsEmbed agyInitResult
	capsEmbed.AgentCapabilities.PromptCapabilities.EmbeddedContext = true
	blocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "check file", media: []agentproto.MediaInput{{Path: badTxt, Kind: agentproto.MediaKindFile, Name: "raw.txt", MimeType: "text/plain"}},
		caps: capsEmbed,
	})
	if err != nil || len(blocks) == 0 || !strings.Contains(blocks[0]["text"].(string), "[File: "+badTxt+"]") {
		t.Fatalf("expected invalid text attachment to fall back to [File: ...], got blocks=%+v err=%v", blocks, err)
	}

	// 4. Capabilities (manual /compact only when advertised; non-destructive steer on 1.5+), steer & /compact dispatch.
	peer := newMockACPPeer(t)
	var (
		promptCount atomic.Int32
		firstDoneCh = make(chan struct{})
		releaseP1   = make(chan struct{})
		gotPrompts  sync.Mutex
		prompts     []string
	)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, pBlocks []map[string]any) (string, error) {
		idx := promptCount.Add(1)
		var txt string
		if len(pBlocks) > 0 {
			txt, _ = pBlocks[0]["text"].(string)
		}
		gotPrompts.Lock()
		prompts = append(prompts, txt)
		gotPrompts.Unlock()
		if idx == 1 {
			close(firstDoneCh)
			<-releaseP1
		}
		return "end_turn", nil
	}
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	mustAgyDriver(t, svc).configureAuth(context.Background(), agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "test-key",
	})
	rawDrv, _ := svc.Driver(agentsvc.DriverAntigravity)
	drv := rawDrv.(agentsvc.CapabilitiesProvider)
	if drv.Capabilities().SupportsManualCompact {
		t.Fatal("expected SupportsManualCompact=false before /compact is advertised")
	}
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	mustAgyDriver(t, svc).agy.rt.slashCommands = []string{"plan", "compact"}
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if !drv.Capabilities().SupportsManualCompact {
		t.Fatal("expected SupportsManualCompact=true after /compact is advertised")
	}

	proj, _, _ := svc.AddProject("SteerProj", t.TempDir())
	sess, _, _ := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "steer",
		Engine:    agentproto.EngineAntigravity,
	})
	_, _, err = svc.StartTurnWithOptions(context.Background(), sess.ID, "initial prompt", agentproto.TurnOptions{})
	if err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	<-firstDoneCh
	// 1.5+ client runtimeVersion -> Capabilities Reports Steer & steerAntigravityTurn does not cancel!
	mustAgyDriver(t, svc).agy.rt.mu.Lock()
	if mustAgyDriver(t, svc).agy.rt.client != nil {
		mustAgyDriver(t, svc).agy.rt.client.runtimeVersion = "1.5.2"
	}
	mustAgyDriver(t, svc).agy.rt.mu.Unlock()
	if !drv.Capabilities().SupportsNonDestructiveSteer {
		t.Fatal("expected SupportsNonDestructiveSteer=true on 1.5.2")
	}
	_, _, steered, sErr := mustAgyDriver(t, svc).steerAntigravityTurn(context.Background(), mustFindSession(svc, sess.ID), agentproto.StartTurnOptions{
		SessionID: sess.ID,
		Prompt:    "follow-up steer",
	}, []string{"This chat works on T-7."})
	if sErr != nil || !steered {
		t.Fatalf("steerAntigravityTurn = (steered=%v, err=%v), want (true, nil)", steered, sErr)
	}
	close(releaseP1)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, _, ok := svc.Store().FindSession(sess.ID)
		if ok && cur.Status == "idle" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	peer.mu.Lock()
	cancels := len(peer.cancelledSessions)
	peer.mu.Unlock()
	if cancels != 0 {
		t.Fatalf("expected non-destructive steer not to send session/cancel, got %d cancels", cancels)
	}
	gotPrompts.Lock()
	steerText := prompts[len(prompts)-1]
	gotPrompts.Unlock()
	if !strings.Contains(steerText, "This chat works on T-7.") || !strings.HasSuffix(steerText, "follow-up steer") {
		t.Fatalf("the steered message reads %q, want the note before it", steerText)
	}
	if err := rawDrv.(agentsvc.CompactableDriver).CompactSession(context.Background(), mustFindSession(svc, sess.ID), proj); err != nil {
		t.Fatalf("CompactSession with advertised /compact failed: %v", err)
	}
}

func TestAntigravityRefreshModelsConcreteSetupError(t *testing.T) {
	ctx := context.Background()
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "test-key",
	})
	// Force binary resolution failure without connFactory -> must return concrete error & populate status.Error (#42475).
	mustAgyDriver(t, svc).agy.rt.connFactory = nil
	if _, cfgErr := mustAgyDriver(t, svc).configureBinary(ctx, agentproto.ProviderBinaryConfig{
		Mode:             agentproto.BinaryModeCustom,
		CustomBinaryPath: "/nonexistent/agy/binary-42475",
	}); cfgErr != nil {
		t.Fatalf("ConfigureAntigravityBinary: %v", cfgErr)
	}
	st, err := mustAgyDriver(t, svc).refreshModels(ctx)
	if err == nil || st.Error == "" {
		t.Fatalf("expected concrete setup/resolve error in RefreshAntigravityModels, got st.Error=%q err=%v", st.Error, err)
	}
}

func mustFindSession(s *agentsvc.Service, id string) agentproto.Session {
	sess, _, _ := s.Store().FindSession(id)
	return sess
}

func ptrString(s string) *string { return &s }

func mustJSONQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestAntigravityTypedAnswerAcrossElicitationAndInteraction(t *testing.T) {
	// 1. Elicitation choices & multiChoice without companion fields must still allow typed answers,
	//    while boolean remains choicesOnly.
	rawSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"env":   {"type": "string", "title": "Env", "enum": ["dev", "prod"]},
			"flags": {"type": "array", "title": "Flags", "items": {"type": "string", "enum": ["fast", "strict"]}},
			"ok":    {"type": "boolean", "title": "Confirm"}
		}
	}`)
	qs, buildContent, ok := parseAntigravityElicitationQuestions(rawSchema, "Pick")
	if !ok || len(qs) != 3 {
		t.Fatalf("unexpected questions: ok=%v qs=%+v", ok, qs)
	}
	if !qs[0].IsOther || qs[0].ChoicesOnly || !qs[1].IsOther || qs[1].ChoicesOnly {
		t.Fatalf("expected choice/multiChoice IsOther=true without companion, got %+v", qs)
	}
	if qs[2].IsOther || !qs[2].ChoicesOnly {
		t.Fatalf("expected boolean to stay ChoicesOnly=true, got %+v", qs[2])
	}
	content, err := buildContent(map[string][]string{
		"env":   {"staging-canary"},
		"flags": {"fast", "custom-flag"},
	})
	if err != nil {
		t.Fatalf("buildContent custom answers failed: %v", err)
	}
	if content["env"] != "staging-canary" {
		t.Fatalf("env = %#v, want staging-canary", content["env"])
	}
	if gotFlags, _ := content["flags"].([]string); !slices.Equal(gotFlags, []string{"fast", "custom-flag"}) {
		t.Fatalf("flags = %#v, want [fast custom-flag]", content["flags"])
	}

	// 2. interaction_* permission card must also offer IsOther=true and accept custom typed text cleanly.
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	proj, _, err := svc.AddProject("AgyTyped", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Agy interaction custom",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err = svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "agy-thr-custom", time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatal(err)
	}

	type permRes struct {
		resp any
		err  error
	}
	resCh := make(chan permRes, 1)
	go func() {
		r, e := mustAgyDriver(t, svc).handleAntigravityPermissionRequest(context.Background(), agyPermissionRequest{
			SessionID: "agy-thr-custom",
			ToolCall: agyPermToolCall{
				ToolCallID: "interaction_custom_1",
				Title:      "Proceed with deployment?",
				Kind:       "other",
			},
			Options: []agyPermissionOption{
				{OptionID: "opt-yes", Name: "Yes"},
				{OptionID: "opt-no", Name: "No"},
			},
		})
		resCh <- permRes{r, e}
	}()
	deadline := time.Now().Add(2 * time.Second)
	var pending agentproto.PendingRequest
	for time.Now().Before(deadline) {
		if reqs := svc.PendingRequests(sess.ID); len(reqs) > 0 {
			pending = reqs[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if pending.ID == "" || len(pending.Questions) != 1 || !pending.Questions[0].IsOther {
		t.Fatalf("expected interaction_ Ask Card with IsOther=true, got %+v", pending)
	}
	if err := svc.RespondRequest(context.Background(), sess.ID, pending.ID, agentproto.RequestDecision{
		Action:  "accept",
		Answers: map[string][]string{"interaction_custom_1": {"Run dry-run check first"}},
	}); err != nil {
		t.Fatalf("RespondRequest custom interaction answer: %v", err)
	}
	got := <-resCh
	if got.err != nil {
		t.Fatalf("handleAntigravityPermissionRequest err: %v", got.err)
	}
	respMap, _ := got.resp.(map[string]any)
	metaMap, _ := respMap["_meta"].(map[string]any)
	ansMap, _ := metaMap["answers"].(map[string][]string)
	if !slices.Equal(ansMap["interaction_custom_1"], []string{"Run dry-run check first"}) {
		t.Fatalf("expected custom interaction answer forwarded in _meta.answers, got %#v", got.resp)
	}
}
