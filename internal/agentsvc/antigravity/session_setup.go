//go:build !ios && !android

package antigravity

import (
	"context"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (d *Driver) maybeStageImportedAntigravityDB(acpDir string, sess agentproto.Session) {
	threadID := sess.ActiveNativeThreadID()
	if acpDir == "" || !isSafeAntigravityThreadID(threadID) {
		return
	}
	dstDB := filepath.Join(acpDir, "conversations", threadID+".db")
	if _, err := os.Stat(dstDB); err == nil {
		return
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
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
	_ = agentsvc.WriteAtomicSecretFile(dst, raw)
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

func (d *Driver) antigravityKnownSlashCommands() []string {
	d.agy.rt.mu.Lock()
	advertised := append([]string(nil), d.agy.rt.slashCommands...)
	d.agy.rt.mu.Unlock()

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
		b.WriteString(agentproto.AntigravitySlashNeutralizer)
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

func normalizeAntigravityHistoryTurns(turns []agentproto.HydrateTurn) {
	for ti := range turns {
		for ii := range turns[ti].Items {
			item := &turns[ti].Items[ii]
			if item.Kind == "assistant" {
				item.Text = stripAntigravityControlComments(item.Text)
			}
			promoteAntigravityImageRead(item)
		}
	}
}

// promoteAntigravityImageRead turns a successful read of a raster image into an
// image view of that file. Antigravity's read_file sends the model the picture but
// sends the client only "Showing binary file of type image/png", so the read card
// would show that placeholder instead of the image.
func promoteAntigravityImageRead(item *agentproto.TurnItem) {
	if item.Kind != "command" || item.Status == "failed" || len(item.Actions) != 1 {
		return
	}
	act := item.Actions[0]
	if act.Kind != "read" || !agentproto.IsImageAttachmentExt(act.Path) {
		return
	}
	item.Kind = "image_view"
	item.Query = act.Path
	item.Command = ""
	item.Actions = nil
	item.Output = ""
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
	if agentsvc.IsNativeSlashCommandPrompt(prompt) {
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
		if curState.sandboxMode == agentproto.RuntimeModeReadOnly {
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

func (d *Driver) resolveAntigravityModelDisplayName(modelID string) string {
	want := strings.TrimSpace(modelID)
	if want == "" {
		return ""
	}
	d.agy.rt.mu.Lock()
	cached := append([]agentproto.ModelOption(nil), d.agy.rt.cachedModels...)
	d.agy.rt.mu.Unlock()
	for _, m := range cached {
		if m.ID == want || m.Model == want {
			return strings.TrimSpace(m.DisplayName)
		}
	}
	return ""
}

func (d *Driver) resolveAntigravitySessionMCPServers(ctx context.Context, client *agyACPClient, sess agentproto.Session, proj agentproto.Project, mcpEndpoint, mcpToken string) []map[string]any {
	cfg := agentproto.AntigravitySessionMCPConfig{MCPOverHTTP: true}
	if d.agy.rt.mcpProvider != nil {
		cfg = d.agy.rt.mcpProvider(ctx, sess, proj)
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		tok := strings.TrimSpace(mcpToken)
		cfg.MCPOverHTTP = true
		cfg.HTTPServers = append(slices.Clone(cfg.HTTPServers), agentproto.AntigravityMCPServer{
			Type: "http",
			Name: agyKongMCPServerName,
			URL:  ep,
			Headers: []agentproto.AntigravityMCPKeyValue{
				{Name: "Authorization", Value: "Bearer " + tok},
			},
		})
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			cfg.StdioServers = append(slices.Clone(cfg.StdioServers), agentproto.AntigravityMCPServer{
				Type:    "stdio",
				Name:    agyKongMCPServerName,
				Command: exe,
				Args:    []string{"__internal", "mcp-bridge", "--endpoint", ep, "--token-env", "KONG_MCP_TOKEN"},
				Env: []agentproto.AntigravityMCPKeyValue{
					{Name: "KONG_MCP_TOKEN", Value: tok},
				},
			})
		}
	}
	servers := selectAntigravitySessionMCPServers(client.initRes, cfg, client.isV2Wire)
	for _, srv := range d.projectMCPServers(sess.ID) {
		if srv.Type == "http" && !client.initRes.AgentCapabilities.MCPCapabilities.HTTP {
			continue
		}
		if wire, ok := serializeAntigravityMCPServer(srv, client.isV2Wire); ok {
			servers = append(servers, wire)
		}
	}
	return servers
}

// projectMCPServers are the tool servers of the session's project, when that is
// on another computer. agy does not find their file in the folder it works in.
func (d *Driver) projectMCPServers(sessionID string) []agentproto.AntigravityMCPServer {
	if d.svc == nil {
		return nil
	}
	pairs := func(from map[string]string) (out []agentproto.AntigravityMCPKeyValue) {
		for _, name := range slices.Sorted(maps.Keys(from)) {
			out = append(out, agentproto.AntigravityMCPKeyValue{Name: name, Value: from[name]})
		}
		return out
	}
	var out []agentproto.AntigravityMCPServer
	for _, one := range d.svc.BorrowedProjectOf(sessionID, agentproto.EngineAntigravity).Servers() {
		srv := agentproto.AntigravityMCPServer{Type: "stdio", Name: one.Name, Command: one.Command, Args: one.Args, Env: pairs(one.Env)}
		if one.URL != "" {
			srv = agentproto.AntigravityMCPServer{Type: "http", Name: one.Name, URL: one.URL, Headers: pairs(one.Headers)}
		}
		if one.Name != agyKongMCPServerName {
			out = append(out, srv)
		}
	}
	return out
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
	switch agentproto.NormalizeRuntimeMode(runtimeMode) {
	case agentproto.RuntimeModeFullAccess:
		for _, cand := range []string{"yolo", "auto", "auto_edit", "accept-edits"} {
			if m := find(cand); m != "" {
				return m
			}
		}
	case agentproto.RuntimeModeAuto:
		// Never silently downgrade Auto to default/Supervised (#40906).
		return "auto"
	case agentproto.RuntimeModeWorkspaceWrite:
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

func (d *Driver) antigravitySupportsManualCompact() bool {
	if d == nil {
		return false
	}
	d.agy.rt.mu.Lock()
	defer d.agy.rt.mu.Unlock()
	for _, cmd := range d.agy.rt.slashCommands {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(cmd), "/"), "compact") {
			return true
		}
	}
	return false
}

func (d *Driver) antigravitySupportsNonDestructiveSteer() bool {
	if d == nil {
		return false
	}
	d.agy.rt.mu.Lock()
	var ver string
	if d.agy.rt.client != nil {
		ver = d.agy.rt.client.runtimeVersion
	} else if d.agy.rt.restrictedClient != nil {
		ver = d.agy.rt.restrictedClient.runtimeVersion
	}
	d.agy.rt.mu.Unlock()
	return ver != "" && antigravitySupportsSkipPermissions(ver)
}

func (d *Driver) recordAntigravitySupportedModesLocked(availModes []string) bool {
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
	next := []string{agentproto.RuntimeModeFullAccess, agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeReadOnly}
	if hasAuto {
		next = []string{agentproto.RuntimeModeFullAccess, agentproto.RuntimeModeAuto, agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeReadOnly}
	}
	if d.agy.rt.supportedRuntimeModes == nil {
		d.agy.rt.supportedRuntimeModes = make(map[string][]string)
	}
	method := agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method)
	if slices.Equal(d.agy.rt.supportedRuntimeModes[method], next) {
		return false
	}
	d.agy.rt.supportedRuntimeModes[method] = next
	return true
}

// mergeAntigravityModelCatalog preserves each model's cached thinking options across restarts
// and prevents resumed/live session overrides from overwriting catalog defaults (#41699, #42931).
func mergeAntigravityModelCatalog(existing, discovered []agentproto.ModelOption, cfgOpts []agyConfigOption, authoritative bool) []agentproto.ModelOption {
	if len(discovered) == 0 {
		return agentproto.CloneModelOptions(existing)
	}
	prevByID := make(map[string]agentproto.ModelOption, len(existing))
	for _, m := range existing {
		prevByID[m.ID] = m
	}
	var curMod, defEff string
	var curEfforts []string
	if len(cfgOpts) > 0 {
		curMod = currentModelFromConfigOptions(cfgOpts)
		defEff, curEfforts = parseThoughtEffortsFromConfigOptions(cfgOpts)
	}
	out := make([]agentproto.ModelOption, 0, len(discovered))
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

func (d *Driver) updateAntigravityCatalogFromSession(cfgOpts []agyConfigOption, availModes []string, runtimeVer string, startedFresh bool) {
	discovered := parseModelsFromConfigOptions(cfgOpts)
	d.agy.rt.mu.Lock()
	modesChanged := d.recordAntigravitySupportedModesLocked(availModes)
	modelsChanged := false
	if len(discovered) > 0 {
		merged := mergeAntigravityModelCatalog(d.agy.rt.cachedModels, discovered, cfgOpts, startedFresh)
		if !antigravityModelsEqual(d.agy.rt.cachedModels, merged) {
			d.agy.rt.cachedModels = merged
			modelsChanged = true
		}
	}
	if modesChanged || modelsChanged {
		d.saveAntigravityModelsCacheLocked(runtimeVer)
	}
	d.agy.rt.mu.Unlock()
}

func antigravityModelsEqual(a, b []agentproto.ModelOption) bool {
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
	client              *agyACPClient
	sess                agentproto.Session
	proj                agentproto.Project
	wantModel           string
	wantEffort          string
	wantRuntimeMode     string
	wantSkipPermissions bool
	mcpEndpoint         string
	mcpToken            string
	toolsSig            string
	requireOriginal     bool
}

func (d *Driver) beginAntigravitySessionLoad(threadID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	d.agy.rt.mu.Lock()
	if d.agy.rt.loadingSessions == nil {
		d.agy.rt.loadingSessions = make(map[string]int)
	}
	d.agy.rt.loadingSessions[threadID]++
	d.agy.rt.mu.Unlock()
}
