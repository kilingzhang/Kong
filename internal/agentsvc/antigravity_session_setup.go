//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (s *Service) maybeStageImportedAntigravityDB(acpDir string, sess Session) {
	threadID := sess.ActiveNativeThreadID()
	if acpDir == "" || !isSafeAntigravityThreadID(threadID) {
		return
	}
	dstDB := filepath.Join(acpDir, "conversations", threadID+".db")
	if _, err := os.Stat(dstDB); err == nil {
		return
	}
	hist := s.loadLocalHistory(localHistoryNamespaceAntigravity, sess.ID)
	srcDir := strings.TrimSpace(hist.ExternalAppDataDir)
	if srcDir == "" {
		return
	}
	srcDB := filepath.Join(srcDir, "conversations", threadID+".db")
	if _, err := os.Stat(srcDB); err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstDB), 0700)
	copyFileAtomic600(srcDB, dstDB)
	if _, err := os.Stat(srcDB + "-wal"); err == nil {
		copyFileAtomic600(srcDB+"-wal", dstDB+"-wal")
	}
	srcMeta := filepath.Join(srcDir, "conversations", threadID+".meta")
	dstMeta := filepath.Join(acpDir, "conversations", threadID+".meta")
	if _, err := os.Stat(srcMeta); err == nil {
		copyFileAtomic600(srcMeta, dstMeta)
	}
}

func copyFileAtomic600(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, 128*1024*1024))
	if err != nil {
		return
	}
	_ = writeAtomicSecretFile(dst, raw)
}

func isNativeSlashCommandPrompt(prompt string) bool {
	return strings.HasPrefix(strings.TrimLeft(prompt, " \t\r\n"), "/")
}

var (
	// defaultAntigravitySlashCommands lists high-impact Antigravity built-in slash
	// commands that must never trigger accidentally from Kong-injected context
	// (handoff bundles, portable history, diffs, or scheduler instructions) even
	// before available_commands_update arrives.
	defaultAntigravitySlashCommands = []string{
		"goal", "compact", "schedule", "browser", "plan",
		"grill-me", "teamwork", "learn", "boost", "swarm",
	}

	// kongReservedAntigravitySlashCommands lists cross-engine commands owned by
	// Kong itself. Mentioning them mid-sentence in a normal (non-slash) user
	// prompt must not hijack the turn into Antigravity's native command loops
	// (e.g., Antigravity's hidden /goal loop that emits <!-- GOAL_COMPLETE -->).
	kongReservedAntigravitySlashCommands = []string{
		"goal", "swarm", "compact",
	}
)

func (s *Service) antigravityKnownSlashCommands() []string {
	s.agy.rt.mu.Lock()
	advertised := append([]string(nil), s.agy.rt.slashCommands...)
	s.agy.rt.mu.Unlock()

	seen := make(map[string]struct{}, len(defaultAntigravitySlashCommands)+len(advertised))
	out := make([]string, 0, len(defaultAntigravitySlashCommands)+len(advertised))
	add := func(raw string) {
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, cmd := range defaultAntigravitySlashCommands {
		add(cmd)
	}
	for _, cmd := range advertised {
		add(cmd)
	}
	return out
}

func isAntigravitySlashPrecedingIdentOrPathByte(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '.' || b == '-' || b == '/' || b == ':'
}

func isAntigravitySlashCmdChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '-'
}

// neutralizeAntigravitySlashCommands inserts a zero-width space between '/' and
// any standalone matching command name so Antigravity's ACP prompt scanner does
// not hydrate accidental slash-command items out of handoff bundles, diffs,
// instructions, or normal prose. File paths, URLs, and hyphenated/dotted path
// segments (such as /scratch/goal-render or /goal.go) are left untouched.
func neutralizeAntigravitySlashCommands(text string, commands []string) string {
	if len(commands) == 0 || !strings.Contains(text, "/") {
		return text
	}
	cmdSet := make(map[string]struct{}, len(commands))
	for _, raw := range commands {
		name := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
		if name != "" {
			cmdSet[name] = struct{}{}
		}
	}
	if len(cmdSet) == 0 {
		return text
	}

	var b strings.Builder
	lastCopied := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '/' {
			continue
		}
		if i > 0 && isAntigravitySlashPrecedingIdentOrPathByte(text[i-1]) {
			continue
		}
		end := i + 1
		for end < len(text) && isAntigravitySlashCmdChar(text[end]) {
			end++
		}
		if end == i+1 {
			continue
		}
		if end < len(text) && (text[end] == '/' || text[end] == '.') {
			continue
		}
		tok := strings.ToLower(text[i+1 : end])
		if _, ok := cmdSet[tok]; !ok {
			continue
		}
		if lastCopied == 0 && b.Len() == 0 {
			b.Grow(len(text) + 16)
		}
		b.WriteString(text[lastCopied : i+1])
		b.WriteString(antigravitySlashNeutralizer)
		lastCopied = i + 1
	}
	if b.Len() == 0 {
		return text
	}
	b.WriteString(text[lastCopied:])
	return b.String()
}

func isAntigravityControlCommentPayload(inner string) bool {
	upper := strings.ToUpper(strings.TrimSpace(inner))
	return upper == "GOAL_COMPLETE" || upper == "GOAL_CANCELLED"
}

func parseMarkdownFenceOpen(line string) (byte, int) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0
	}
	ch := line[i]
	count := 0
	for i < len(line) && line[i] == ch {
		count++
		i++
	}
	if count < 3 {
		return 0, 0
	}
	if ch == '`' && strings.IndexByte(line[i:], '`') >= 0 {
		return 0, 0
	}
	return ch, count
}

func isMarkdownFenceClose(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	count := 0
	for i < len(line) && line[i] == fenceChar {
		count++
		i++
	}
	if count < fenceLen {
		return false
	}
	return strings.Trim(line[i:], " \t") == ""
}

// stripAntigravityControlComments removes Antigravity native /goal HTML control
// markers (<!-- GOAL_COMPLETE --> and <!-- GOAL_CANCELLED -->) outside fenced
// code blocks and inline code spans so they never leak into assistant messages,
// clipboard copies, or persisted session history.
func stripAntigravityControlComments(text string) string {
	if !strings.Contains(text, "<!--") {
		return text
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	changed := false

	var fenceChar byte
	fenceLen := 0
	inCodeTicks := 0

	for _, rawLine := range lines {
		line := strings.TrimSuffix(rawLine, "\r")
		if fenceLen > 0 {
			out = append(out, rawLine)
			if isMarkdownFenceClose(line, fenceChar, fenceLen) {
				fenceLen = 0
				fenceChar = 0
			}
			continue
		}
		if fc, fl := parseMarkdownFenceOpen(line); fl > 0 {
			fenceChar, fenceLen = fc, fl
			inCodeTicks = 0
			out = append(out, rawLine)
			continue
		}
		if strings.TrimSpace(line) == "" {
			inCodeTicks = 0
			out = append(out, rawLine)
			continue
		}

		cleaned, lineChanged := stripAntigravityControlCommentsInLine(line, &inCodeTicks)
		if !lineChanged {
			out = append(out, rawLine)
			continue
		}
		changed = true
		if strings.TrimSpace(cleaned) == "" {
			// Drop lines that contained only control comment markers.
			continue
		}
		cleaned = strings.TrimRight(cleaned, " \t")
		if strings.HasSuffix(rawLine, "\r") {
			cleaned += "\r"
		}
		out = append(out, cleaned)
	}
	if !changed {
		return text
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func stripAntigravityControlCommentsInLine(line string, inCodeTicks *int) (string, bool) {
	if !strings.Contains(line, "<!--") {
		// Advance inline code tick state even when no comment appears on this line.
		for i := 0; i < len(line); {
			if line[i] == '`' {
				run := 0
				for i+run < len(line) && line[i+run] == '`' {
					run++
				}
				if *inCodeTicks == 0 {
					*inCodeTicks = run
				} else if run == *inCodeTicks {
					*inCodeTicks = 0
				}
				i += run
				continue
			}
			i++
		}
		return line, false
	}

	var b strings.Builder
	lastCopied := 0
	changed := false

	for i := 0; i < len(line); {
		if line[i] == '`' {
			run := 0
			for i+run < len(line) && line[i+run] == '`' {
				run++
			}
			if *inCodeTicks == 0 {
				*inCodeTicks = run
			} else if run == *inCodeTicks {
				*inCodeTicks = 0
			}
			i += run
			continue
		}
		if *inCodeTicks == 0 && strings.HasPrefix(line[i:], "<!--") {
			endRel := strings.Index(line[i+4:], "-->")
			if endRel >= 0 && isAntigravityControlCommentPayload(line[i+4:i+4+endRel]) {
				if !changed {
					b.Grow(len(line))
					changed = true
				}
				b.WriteString(line[lastCopied:i])
				i = i + 4 + endRel + 3
				lastCopied = i
				continue
			}
		}
		i++
	}
	if !changed {
		return line, false
	}
	b.WriteString(line[lastCopied:])
	return b.String(), true
}

func sanitizeAntigravityTurnsControlComments(turns []HydrateTurn) {
	for ti := range turns {
		for ii := range turns[ti].Items {
			if turns[ti].Items[ii].Kind == "assistant" {
				turns[ti].Items[ii].Text = stripAntigravityControlComments(turns[ti].Items[ii].Text)
			}
		}
	}
}

func singleLineInstructionValue(v string) string {
	return strings.Join(strings.Fields(v), " ")
}

// buildAntigravityRuntimeInstructions mirrors T3 Code runtimeInstructions.ts:
// emitted as a separate trailing text block on first turn, model/effort changes, or after compaction.
func buildAntigravityRuntimeInstructions(modelSlug, modelName, reasoningEffort string) string {
	model := singleLineInstructionValue(modelSlug)
	name := singleLineInstructionValue(modelName)
	effort := singleLineInstructionValue(reasoningEffort)
	modelLabel := model
	if name != "" && name != model {
		if model != "" {
			modelLabel = fmt.Sprintf("%s (model slug: %s)", name, model)
		} else {
			modelLabel = name
		}
	}
	modelInfo := ""
	if modelLabel != "" && !strings.EqualFold(model, "auto") && !strings.EqualFold(model, "default") {
		modelInfo = ", as " + modelLabel
	}
	effortInfo := ""
	if effort != "" {
		effortInfo = " with " + effort + " reasoning effort"
	}
	return fmt.Sprintf(
		"<runtime_info>In case you're asked: you are running in Kong through the Antigravity harness%s%s. No need to mention this otherwise. You can embed images, video, and audio using Markdown image syntax with absolute file paths (wrap paths containing spaces in <...>). Link every other file you cite or produce by its absolute path, as in [http.ts:42](/abs/path/http.ts:42), so the user can open it in Kong.</runtime_info>",
		modelInfo,
		effortInfo,
	)
}

// wrapAntigravityPromptWithInstructions mirrors T3 Code t3AcpPromptWithInstructions:
// skips native `/` slash commands, deduplicates base mode/profile state unless compacted,
// places per-turn scheduler/orchestration instructions inside `<kong_instructions>` (and any
// cross-agent `<kong_handoff_bundle>` outside `<user_request>`), and keeps `<user_request>` clean.
func wrapAntigravityPromptWithInstructions(
	prompt string,
	curState agyPromptInstructionState,
	prevState *agyPromptInstructionState,
	compacted bool,
	creationFallbackText string,
	turnInstructions ...string,
) (string, bool) {
	if isNativeSlashCommandPrompt(prompt) {
		return prompt, false
	}
	baseChanged := compacted || prevState == nil || *prevState != curState
	var extraSections []string
	for _, raw := range turnInstructions {
		if trimmed := strings.TrimSpace(raw); trimmed != "" && !slices.Contains(extraSections, trimmed) {
			extraSections = append(extraSections, trimmed)
		}
	}
	if !baseChanged && len(extraSections) == 0 {
		return prompt, false
	}
	var sections []string
	if baseChanged {
		if curState.sandboxMode == RuntimeModeReadOnly {
			sections = append(sections, "## Kong interaction mode: Read-only\n\nInvestigate with read-only actions and do not edit files or run destructive commands. Resolve discoverable facts before asking questions. Treat this mode as active until Kong supplies a different interaction-mode instruction.")
		} else {
			sections = append(sections, "## Kong interaction mode: Default\n\nPrefer making reasonable assumptions and carrying out the user's request. Ask a concise question only when a missing user decision would materially change the result. Treat this mode as active until Kong supplies a different interaction-mode instruction.")
		}
		if curState.creationFallback {
			if trimmed := strings.TrimSpace(creationFallbackText); trimmed != "" {
				sections = append(sections, trimmed)
			}
		}
		if ap := strings.TrimSpace(curState.appendPrompt); ap != "" {
			sections = append(sections, ap)
		}
	}
	sections = append(sections, extraSections...)
	wrapped := "<kong_instructions>\n" + strings.Join(sections, "\n\n") + "\n</kong_instructions>\n\n<user_request>\n" + prompt + "\n</user_request>"
	return wrapped, baseChanged
}

func (s *Service) resolveAntigravityModelDisplayName(modelID string) string {
	want := strings.TrimSpace(modelID)
	if want == "" {
		return ""
	}
	s.agy.rt.mu.Lock()
	cached := append([]ModelOption(nil), s.agy.rt.cachedModels...)
	s.agy.rt.mu.Unlock()
	for _, m := range cached {
		if m.ID == want || m.Model == want {
			return strings.TrimSpace(m.DisplayName)
		}
	}
	return ""
}

func (s *Service) resolveAntigravitySessionMCPServers(ctx context.Context, client *agyACPClient, sess Session, proj Project, mcpEndpoint, mcpToken string) []map[string]any {
	cfg := AntigravitySessionMCPConfig{MCPOverHTTP: true}
	if s.agy.rt.mcpProvider != nil {
		cfg = s.agy.rt.mcpProvider(ctx, sess, proj)
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		tok := strings.TrimSpace(mcpToken)
		cfg.MCPOverHTTP = true
		cfg.HTTPServers = append(slices.Clone(cfg.HTTPServers), AntigravityMCPServer{
			Type: "http",
			Name: "kong-ctrlmcp",
			URL:  ep,
			Headers: []AntigravityMCPKeyValue{
				{Name: "Authorization", Value: "Bearer " + tok},
			},
		})
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			cfg.StdioServers = append(slices.Clone(cfg.StdioServers), AntigravityMCPServer{
				Type:    "stdio",
				Name:    "kong-ctrlmcp",
				Command: exe,
				Args:    []string{"__internal", "mcp-bridge", "--endpoint", ep, "--token-env", "KONG_MCP_TOKEN"},
				Env: []AntigravityMCPKeyValue{
					{Name: "KONG_MCP_TOKEN", Value: tok},
				},
			})
		}
	}
	return selectAntigravitySessionMCPServers(client.initRes, cfg, client.isV2Wire)
}

func modeConfigFromOptions(opts []agyConfigOption) (optID, current string, available []string) {
	for _, opt := range opts {
		cat := strings.ToLower(strings.TrimSpace(opt.Category))
		id := strings.ToLower(strings.TrimSpace(opt.ID))
		if cat != "mode" && id != "mode" {
			continue
		}
		optID = opt.ID
		current = strings.TrimSpace(opt.CurrentValue)
		for _, ch := range opt.choices() {
			if v := strings.TrimSpace(ch.Value); v != "" {
				available = append(available, v)
			}
		}
		return optID, current, available
	}
	return "", "", nil
}

func resolveAntigravityTargetMode(runtimeMode string, available []string) string {
	if len(available) == 0 {
		return ""
	}
	find := func(id string) string {
		for _, v := range available {
			trimmed := strings.TrimSpace(v)
			if strings.EqualFold(trimmed, id) {
				return trimmed
			}
		}
		return ""
	}
	switch NormalizeRuntimeMode(runtimeMode) {
	case RuntimeModeFullAccess:
		for _, cand := range []string{"yolo", "auto", "auto_edit", "accept-edits"} {
			if m := find(cand); m != "" {
				return m
			}
		}
	case RuntimeModeAuto:
		for _, cand := range []string{"auto", "default"} {
			if m := find(cand); m != "" {
				return m
			}
		}
	case RuntimeModeWorkspaceWrite:
		for _, cand := range []string{"auto_edit", "accept-edits", "default"} {
			if m := find(cand); m != "" {
				return m
			}
		}
	default:
		if m := find("default"); m != "" {
			return m
		}
	}
	return ""
}

func (s *Service) antigravitySupportsManualCompact() bool {
	if s == nil {
		return false
	}
	s.agy.rt.mu.Lock()
	defer s.agy.rt.mu.Unlock()
	for _, cmd := range s.agy.rt.slashCommands {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(cmd), "/"), "compact") {
			return true
		}
	}
	return false
}

func (s *Service) antigravitySupportsNonDestructiveSteer() bool {
	if s == nil {
		return false
	}
	s.agy.rt.mu.Lock()
	var ver string
	if s.agy.rt.client != nil {
		ver = s.agy.rt.client.runtimeVersion
	} else if s.agy.rt.restrictedClient != nil {
		ver = s.agy.rt.restrictedClient.runtimeVersion
	}
	s.agy.rt.mu.Unlock()
	return ver != "" && antigravitySupportsSkipPermissions(ver)
}

func (s *Service) recordAntigravitySupportedModesLocked(availModes []string) bool {
	if len(availModes) == 0 {
		return false
	}
	hasAuto := false
	for _, m := range availModes {
		if strings.EqualFold(strings.TrimSpace(m), "auto") {
			hasAuto = true
			break
		}
	}
	next := []string{RuntimeModeFullAccess, RuntimeModeWorkspaceWrite, RuntimeModeReadOnly}
	if hasAuto {
		next = []string{RuntimeModeFullAccess, RuntimeModeAuto, RuntimeModeWorkspaceWrite, RuntimeModeReadOnly}
	}
	if s.agy.rt.supportedRuntimeModes == nil {
		s.agy.rt.supportedRuntimeModes = make(map[string][]string)
	}
	method := NormalizeAntigravityAuthMethod(s.agy.auth.persisted.Method)
	if slices.Equal(s.agy.rt.supportedRuntimeModes[method], next) {
		return false
	}
	s.agy.rt.supportedRuntimeModes[method] = next
	return true
}

// mergeAntigravityModelCatalog preserves each model's cached thinking options across restarts
// and prevents resumed/live session overrides from overwriting catalog defaults (#41699, #42931).
func mergeAntigravityModelCatalog(existing, discovered []ModelOption, cfgOpts []agyConfigOption, authoritative bool) []ModelOption {
	if len(discovered) == 0 {
		return cloneModelOptions(existing)
	}
	prevByID := make(map[string]ModelOption, len(existing))
	for _, m := range existing {
		prevByID[m.ID] = m
	}
	var curMod, defEff string
	var curEfforts []string
	if len(cfgOpts) > 0 {
		curMod = currentModelFromConfigOptions(cfgOpts)
		defEff, curEfforts = parseThoughtEffortsFromConfigOptions(cfgOpts)
	}
	out := make([]ModelOption, 0, len(discovered))
	for _, m := range discovered {
		cp := m
		cp.SupportedEfforts = append([]string(nil), m.SupportedEfforts...)
		cp.InputModalities = append([]string(nil), m.InputModalities...)
		cp.Aliases = append([]string(nil), m.Aliases...)
		prev, hasPrev := prevByID[m.ID]
		if curMod != "" && m.ID == curMod {
			if len(curEfforts) > 0 {
				cp.SupportedEfforts = append([]string(nil), curEfforts...)
				if authoritative || !hasPrev || prev.DefaultReasoningEffort == "" || !slices.Contains(curEfforts, prev.DefaultReasoningEffort) {
					cp.DefaultReasoningEffort = defEff
				} else {
					cp.DefaultReasoningEffort = prev.DefaultReasoningEffort
				}
			} else if !authoritative && hasPrev && prev.DefaultReasoningEffort != "" {
				cp.DefaultReasoningEffort = prev.DefaultReasoningEffort
				cp.SupportedEfforts = append([]string(nil), prev.SupportedEfforts...)
			}
		} else if len(cp.SupportedEfforts) == 0 && hasPrev {
			cp.DefaultReasoningEffort = prev.DefaultReasoningEffort
			cp.SupportedEfforts = append([]string(nil), prev.SupportedEfforts...)
		}
		if len(cp.SupportedEfforts) == 0 && len(existing) == 0 && len(curEfforts) == 0 {
			// Leave unobserved model efforts unset so later probes fill them cleanly.
		}
		out = append(out, cp)
	}
	return out
}

func (s *Service) updateAntigravityCatalogFromSession(cfgOpts []agyConfigOption, availModes []string, runtimeVer string, startedFresh bool) {
	discovered := parseModelsFromConfigOptions(cfgOpts)
	s.agy.rt.mu.Lock()
	modesChanged := s.recordAntigravitySupportedModesLocked(availModes)
	modelsChanged := false
	if len(discovered) > 0 {
		merged := mergeAntigravityModelCatalog(s.agy.rt.cachedModels, discovered, cfgOpts, startedFresh)
		if !antigravityModelsEqual(s.agy.rt.cachedModels, merged) {
			s.agy.rt.cachedModels = merged
			modelsChanged = true
		}
	}
	if modesChanged || modelsChanged {
		s.saveAntigravityModelsCacheLocked(runtimeVer)
	}
	s.agy.rt.mu.Unlock()
}

func antigravityModelsEqual(a, b []ModelOption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].DisplayName != b[i].DisplayName ||
			a[i].DefaultReasoningEffort != b[i].DefaultReasoningEffort ||
			a[i].IsDefault != b[i].IsDefault ||
			!slices.Equal(a[i].SupportedEfforts, b[i].SupportedEfforts) {
			return false
		}
	}
	return true
}

type antigravitySessionSetupParams struct {
	client          *agyACPClient
	sess            Session
	proj            Project
	wantModel       string
	wantEffort      string
	wantRuntimeMode string
	mcpEndpoint     string
	mcpToken        string
	toolsSig        string
	requireOriginal bool
}

func (s *Service) ensureAntigravitySession(ctx context.Context, p antigravitySessionSetupParams) (threadID, resolvedModel, resolvedEffort string, err error) {
	client, sess, proj := p.client, p.sess, p.proj
	wantModel, wantEffort, wantRuntimeMode := p.wantModel, p.wantEffort, p.wantRuntimeMode
	mcpEndpoint, mcpToken, toolsSig, requireOriginal := p.mcpEndpoint, p.mcpToken, p.toolsSig, p.requireOriginal
	meta := buildAntigravitySessionMeta(client.initRes, client.runtimeVersion, sess, s.stateDir, proj.RootPath)
	threadID = sess.NativeThreadIDForEngine(EngineAntigravity)
	if requireOriginal && threadID == "" {
		return "", "", "", errors.New("original Antigravity session is unavailable")
	}

	var additionalDirs []string
	if mediaDir := s.antigravitySessionMediaDir(sess.ID); mediaDir != "" {
		if mkErr := os.MkdirAll(mediaDir, 0700); mkErr == nil {
			additionalDirs = []string{mediaDir}
		}
	}
	mcpServers := s.resolveAntigravitySessionMCPServers(ctx, client, sess, proj, mcpEndpoint, mcpToken)

	s.agy.rt.mu.Lock()
	loadedMeta, alreadyLoaded := s.agy.rt.loadedSessions[threadID]
	s.agy.rt.mu.Unlock()

	loadedOnTarget := alreadyLoaded && (loadedMeta.client == nil || loadedMeta.client == client)
	if threadID != "" && alreadyLoaded && loadedMeta.client != nil && loadedMeta.client != client {
		// Runtime mode switched between skip-permissions and restricted ACP processes:
		// release the thread on the previous process before resuming on the new one.
		closeCtx, closeCancel := context.WithTimeout(ctx, 2*time.Second)
		_ = loadedMeta.client.SessionClose(closeCtx, threadID)
		closeCancel()
	}

	var cfgOpts []agyConfigOption
	var modesCurrent string
	var modesAvail []string
	extractModes := func(res agySessionResult) {
		if res.Modes != nil {
			modesCurrent = strings.TrimSpace(res.Modes.CurrentModeID)
			modesAvail = modesAvail[:0]
			for _, m := range res.Modes.AvailableModes {
				if id := strings.TrimSpace(m.ID); id != "" {
					modesAvail = append(modesAvail, id)
				}
			}
		}
	}
	reusedLoaded := false
	startedFresh := threadID == ""
	if threadID == "" {
		res, nErr := client.SessionNew(ctx, proj.RootPath, additionalDirs, mcpServers, meta)
		if nErr != nil {
			return "", "", "", nErr
		}
		threadID = strings.TrimSpace(res.SessionID)
		if threadID == "" {
			return "", "", "", errors.New("antigravity session/new returned empty sessionId")
		}
		cfgOpts = res.ConfigOptions
		extractModes(res)
	} else if !loadedOnTarget || !s.isSharedMCPAttached(sess.ID, threadID, mcpEndpoint, mcpToken, toolsSig) {
		s.maybeStageImportedAntigravityDB(client.spec.ACPDir, sess)
		s.bindAntigravityResourceMarker(sess.ID, threadID)
		s.beginAntigravitySessionLoad(threadID)
		res, rErr := client.SessionResume(ctx, threadID, proj.RootPath, additionalDirs, mcpServers, meta)
		s.endAntigravitySessionLoad(threadID, client)
		if rErr != nil {
			if requireOriginal {
				return "", "", "", rErr
			}
			// If external/stale thread cannot be resumed, start a fresh native thread and carry local history digest.
			freshRes, fErr := client.SessionNew(ctx, proj.RootPath, additionalDirs, mcpServers, meta)
			if fErr != nil {
				return "", "", "", rErr
			}
			threadID = strings.TrimSpace(freshRes.SessionID)
			cfgOpts = freshRes.ConfigOptions
			extractModes(freshRes)
		} else {
			if requireOriginal && strings.TrimSpace(res.SessionID) != threadID {
				return "", "", "", errors.New("Antigravity resumed a different native session")
			}
			if strings.TrimSpace(res.SessionID) != "" {
				threadID = strings.TrimSpace(res.SessionID)
			}
			cfgOpts = res.ConfigOptions
			extractModes(res)
		}
	} else {
		reusedLoaded = true
		cfgOpts = loadedMeta.configOptions
		modesCurrent = loadedMeta.currentMode
		modesAvail = append([]string(nil), loadedMeta.availableModes...)
	}
	s.bindAntigravityResourceMarker(sess.ID, threadID)

	_, _, cfgAvail := modeConfigFromOptions(cfgOpts)
	observedModes := cfgAvail
	if len(observedModes) == 0 {
		observedModes = modesAvail
	}
	s.updateAntigravityCatalogFromSession(cfgOpts, observedModes, client.runtimeVersion, startedFresh && !reusedLoaded)

	curModel := currentModelFromConfigOptions(cfgOpts)
	if curModel == "" {
		curModel = loadedMeta.currentModel
	}
	targetModel := strings.TrimSpace(wantModel)
	if targetModel != "" && targetModel != curModel {
		// Match T3 Code AcpSessionRuntime.setModel & legacyAntigravityFamily:
		// prefer `session/set_config_option` (`configId: "model"`). For 1.3-style suffixed IDs
		// (e.g. `gemini-3.8-flash-high` when 1.4 lists `gemini-3.8-flash`), send the legacy ID
		// via `session/set_config_option` and normalize the resolved model back to the listed family.
		modelOptID := firstNonEmptyString(modelOptionIDFromConfigOptions(cfgOpts), "model")
		legacyFamily := ""
		if !modelListedInConfigOptions(cfgOpts, targetModel) {
			legacyFamily = legacyAntigravityFamily(cfgOpts, targetModel)
		}
		if setRes, cErr := client.SessionSetConfigOption(ctx, threadID, modelOptID, targetModel); cErr == nil {
			if len(setRes.ConfigOptions) > 0 {
				cfgOpts = setRes.ConfigOptions
			}
			if legacyFamily != "" {
				curModel = firstNonEmptyString(currentModelFromConfigOptions(cfgOpts), legacyFamily)
			} else {
				curModel = targetModel
			}
		} else if legacyFamily == "" {
			if setRes2, mErr := client.SessionSetModel(ctx, threadID, targetModel); mErr == nil {
				curModel = targetModel
				if len(setRes2.ConfigOptions) > 0 {
					cfgOpts = setRes2.ConfigOptions
				}
			}
		}
	}
	resolvedModel = firstNonEmptyString(curModel, targetModel)

	curDefEffort, supportedEfforts := parseThoughtEffortsFromConfigOptions(cfgOpts)
	thoughtOptID := thoughtOptionIDFromConfigOptions(cfgOpts)
	targetEffort := strings.TrimSpace(wantEffort)
	if targetEffort != "" && thoughtOptID != "" && (len(supportedEfforts) == 0 || slices.Contains(supportedEfforts, targetEffort)) {
		if targetEffort != curDefEffort && targetEffort != loadedMeta.currentEffort {
			if setEffRes, eErr := client.SessionSetConfigOption(ctx, threadID, thoughtOptID, targetEffort); eErr == nil {
				curDefEffort = targetEffort
				if len(setEffRes.ConfigOptions) > 0 {
					cfgOpts = setEffRes.ConfigOptions
				}
			}
		} else {
			curDefEffort = targetEffort
		}
	}
	resolvedEffort = firstNonEmptyString(curDefEffort, targetEffort)

	// Sync native Antigravity session permission mode (yolo / auto_edit / default) to match Kong's RuntimeMode.
	modeOptID, cfgCurMode, cfgAvailModes := modeConfigFromOptions(cfgOpts)
	availModes := cfgAvailModes
	if len(availModes) == 0 {
		availModes = modesAvail
	}
	curMode := firstNonEmptyString(cfgCurMode, modesCurrent)
	targetMode := resolveAntigravityTargetMode(wantRuntimeMode, availModes)
	if targetMode != "" && !strings.EqualFold(targetMode, curMode) {
		if modeOptID != "" {
			if setModeRes, mErr := client.SessionSetConfigOption(ctx, threadID, modeOptID, targetMode); mErr == nil {
				curMode = targetMode
				if len(setModeRes.ConfigOptions) > 0 {
					cfgOpts = setModeRes.ConfigOptions
				}
			} else if len(modesAvail) > 0 {
				if mErr2 := client.SessionSetMode(ctx, threadID, targetMode); mErr2 == nil {
					curMode = targetMode
				}
			}
		} else if len(modesAvail) > 0 {
			if mErr := client.SessionSetMode(ctx, threadID, targetMode); mErr == nil {
				curMode = targetMode
			}
		}
	}

	s.agy.rt.mu.Lock()
	if s.agy.rt.loadedSessions == nil {
		s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	nextMeta := agyLoadedSessionMeta{
		client:           client,
		configOptions:    cfgOpts,
		currentModel:     resolvedModel,
		currentEffort:    resolvedEffort,
		currentMode:      curMode,
		availableModes:   availModes,
		hasMcp:           len(mcpServers) > 0,
		lastKnownStepIdx: -1,
	}
	if reusedLoaded || alreadyLoaded {
		if existing, ok := s.agy.rt.loadedSessions[threadID]; ok {
			if reusedLoaded {
				nextMeta.hasMcp = existing.hasMcp
			}
			nextMeta.deliveredInstState = existing.deliveredInstState
			nextMeta.deliveredRuntimeInfo = existing.deliveredRuntimeInfo
			nextMeta.compactionSeq = existing.compactionSeq
			nextMeta.deliveredCompactionSeq = existing.deliveredCompactionSeq
			nextMeta.completedCompactions = existing.completedCompactions
			nextMeta.recentSettledToolIDs = existing.recentSettledToolIDs
			nextMeta.suppressOutOfTurnUntil = existing.suppressOutOfTurnUntil
			nextMeta.pendingWakeupSessionID = existing.pendingWakeupSessionID
			nextMeta.pendingWakeupUntil = existing.pendingWakeupUntil
			nextMeta.pendingWakeupMaxUntil = existing.pendingWakeupMaxUntil
			nextMeta.pendingWakeupDBPath = existing.pendingWakeupDBPath
			nextMeta.pendingWakeupStepIdx = existing.pendingWakeupStepIdx
			nextMeta.pendingWakeupWatching = existing.pendingWakeupWatching
			nextMeta.pendingWakeupWatchSeq = existing.pendingWakeupWatchSeq
			nextMeta.lastKnownStepIdx = existing.lastKnownStepIdx
		}
	}
	s.agy.rt.loadedSessions[threadID] = nextMeta
	s.agy.rt.mu.Unlock()

	return threadID, resolvedModel, resolvedEffort, nil
}

func (s *Service) beginAntigravitySessionLoad(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	s.agy.rt.mu.Lock()
	if s.agy.rt.loadingSessions == nil {
		s.agy.rt.loadingSessions = make(map[string]int)
	}
	s.agy.rt.loadingSessions[threadID]++
	s.agy.rt.mu.Unlock()
}
