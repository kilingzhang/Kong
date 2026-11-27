package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type agentSlashCmdID string

const (
	agentSlashCompact      agentSlashCmdID = "compact"
	agentSlashNew          agentSlashCmdID = "new"
	agentSlashModel        agentSlashCmdID = "model"
	agentSlashEffort       agentSlashCmdID = "effort"
	agentSlashSandbox      agentSlashCmdID = "sandbox"
	agentSlashFast         agentSlashCmdID = "fast"
	agentSlashClear        agentSlashCmdID = "clear"
	agentSlashReview       agentSlashCmdID = "review"
	agentSlashFork         agentSlashCmdID = "fork"
	agentSlashBtw          agentSlashCmdID = "btw"
	agentSlashRollback     agentSlashCmdID = "rollback"
	agentSlashGoal         agentSlashCmdID = "goal"
	agentSlashOrchestrator agentSlashCmdID = "orchestrator"
	agentSlashOrc          agentSlashCmdID = "orc"
	agentSlashSwarm        agentSlashCmdID = "swarm"
)

type agentComposerTrigger struct {
	kind  string // "", "@", "$", "/"
	start int    // rune index in draft
	end   int    // rune index of caret
	query string
}

type agentComposerPopupItem struct {
	key           string
	kind          string
	title         string
	subtitle      string
	extBadge      string
	indices       []int
	fileHit       agentsvc.FuzzyFileHit
	skill         agentsvc.SkillMeta
	slashID       agentSlashCmdID
	providerSlash string
}

type agentComposerSmartLocal struct {
	initialized     bool
	dismissKind     string
	dismissStart    int
	dismissQuery    string
	steerVisible    bool
	steerAppearedAt time.Time
	// skillCardHovered is the pointer over the skill preview card in the last
	// frame, which keeps it open while the pointer moves from the token onto it.
	skillCardHovered bool
}

type agentContextPopoverLocal struct {
	openedAt          time.Time
	initialized       bool
	hoveredIdx        int
	weights           [4]float32
	lifts             [4]float32
	pillY             float32
	pillAlpha         float32
	pillColor         ui.Color
	animFrac          float32
	animUsed          float64
	animSegs          [4][2]float32
	sweepStartedAt    time.Time
	sweepDur          float64
	sweepFromFrac     float32
	sweepFromUsed     float64
	sweepFromSegs     [4][2]float32
	lastTargetUsed    int64
	lastTargetFrac    float32
	lastTick          time.Time
	donutHandle       ui.Handle
	rowHandles        [4]ui.Handle
	rowsColHandle     ui.Handle
	selectedModel     string
	lastSessionID     string
	modelFilterScroll ui.ScrollState
}

func (s *agentComposerSmartLocal) isDismissed(trig agentComposerTrigger) bool {
	return trig.kind != "" &&
		s.dismissKind == trig.kind &&
		s.dismissStart == trig.start &&
		s.dismissQuery == trig.query
}

func (s *agentComposerSmartLocal) dismiss(trig agentComposerTrigger) {
	s.dismissKind = trig.kind
	s.dismissStart = trig.start
	s.dismissQuery = trig.query
}

func (s *agentComposerSmartLocal) clearDismiss() {
	s.dismissKind = ""
	s.dismissStart = 0
	s.dismissQuery = ""
}

// detectCodexComposerTrigger inspects the token immediately before the caret
// using rune offsets so CJK and Unicode text align with MyGo TextSelection/ReplaceText.
func detectAgentComposerTrigger(draft string, selStart, selEnd int) agentComposerTrigger {
	if selStart != selEnd || selStart <= 0 {
		return agentComposerTrigger{}
	}
	runes := []rune(draft)
	if selStart > len(runes) {
		return agentComposerTrigger{}
	}
	start := selStart - 1
	for start >= 0 && !unicode.IsSpace(runes[start]) {
		start--
	}
	start++
	if start >= selStart {
		return agentComposerTrigger{}
	}

	sigil := runes[start]
	query := string(runes[start+1 : selStart])
	switch sigil {
	case '@', '$':
		if start > 0 && !unicode.IsSpace(runes[start-1]) {
			return agentComposerTrigger{}
		}
		return agentComposerTrigger{kind: string(sigil), start: start, end: selStart, query: query}
	case '/':
		if strings.TrimSpace(string(runes[:start])) != "" {
			return agentComposerTrigger{}
		}
		return agentComposerTrigger{kind: "/", start: start, end: selStart, query: query}
	default:
		return agentComposerTrigger{}
	}
}

func agentComposerFileIcon(path string) iconRef {
	if agentIsAudioPath(path) {
		return agentAudioWaveIcon
	}
	if agentIsImagePath(path) {
		return fileImageIcon
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".rs", ".py", ".rb", ".swift", ".c", ".cc", ".cpp", ".h", ".java", ".kt", ".json", ".yaml", ".yml", ".toml", ".sh", ".zsh", ".sql", ".css", ".html":
		return fileCodeIcon
	default:
		return fileDocIcon
	}
}

func (a *app) agentCycleSandboxMode(tx locales.Messages, serverID, engine, cwd, current string) string {
	opts, disabled := a.sandboxModesAndLimitsFor(tx, serverID, engine, cwd, current)
	eff := agentsvc.NormalizeRuntimeMode(current)
	curIdx := -1
	for i, opt := range opts {
		if opt.Value == eff {
			curIdx = i
			break
		}
	}
	for step := 1; step <= len(opts); step++ {
		cand := opts[(curIdx+step+len(opts))%len(opts)].Value
		if _, restricted := disabled[cand]; !restricted {
			return cand
		}
	}
	return eff
}

func (a *app) agentCycleReasoningEffortForEngine(tx locales.Messages, serverID, engine, effModel, currentEffort string) string {
	opts := a.effortSelectOptionsForEngine(tx, serverID, engine, effModel)
	if len(opts) == 0 {
		return currentEffort
	}
	cur := strings.TrimSpace(currentEffort)
	if cur == "" {
		cur = a.defaultEffortForEngineModel(serverID, engine, effModel)
	}
	for i, opt := range opts {
		if opt.Value == cur {
			return opts[(i+1)%len(opts)].Value
		}
	}
	return opts[0].Value
}

func agentPrepareSubmitText(pv *agentPaneView, text string) string {
	if pv == nil {
		return text
	}
	if strings.TrimSpace(text) != "" || len(pv.media) > 0 || len(pv.attachments) > 0 || len(pv.selectedSkills) == 0 {
		return text
	}
	parts := make([]string, 0, len(pv.selectedSkills))
	for _, sk := range pv.selectedSkills {
		name := strings.TrimSpace(sk.Name)
		if name != "" {
			parts = append(parts, "$"+name)
		}
	}
	return strings.Join(parts, " ")
}

func (a *app) syncAgentComposerTrigger(
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, hasProj bool,
	effModel, shownEffort string, tx locales.Messages, local *agentComposerSmartLocal, in ui.Element,
) (agentComposerTrigger, []agentComposerPopupItem) {
	selStart, selEnd := in.TextSelection()
	trig := detectAgentComposerTrigger(pv.draft, selStart, selEnd)
	if trig.kind == "" {
		local.clearDismiss()
		if pv.triggerUI.composerTriggerKind != "" || pv.triggerUI.composerTriggerQuery != "" || pv.triggerUI.composerTriggerIdx != 0 || pv.triggerUI.composerTriggerShown != "" {
			pv.triggerUI.composerTriggerKind = ""
			pv.triggerUI.composerTriggerQuery = ""
			pv.triggerUI.composerTriggerStart = 0
			pv.triggerUI.composerTriggerEnd = 0
			pv.triggerUI.composerTriggerIdx = 0
			pv.triggerUI.composerTriggerShown = ""
		}
		return agentComposerTrigger{}, nil
	}
	if local.isDismissed(trig) {
		pv.triggerUI.composerTriggerKind = ""
		return agentComposerTrigger{}, nil
	}
	local.clearDismiss()

	changed := pv.triggerUI.composerTriggerKind != trig.kind || pv.triggerUI.composerTriggerQuery != trig.query
	pv.triggerUI.composerTriggerKind = trig.kind
	pv.triggerUI.composerTriggerStart = trig.start
	pv.triggerUI.composerTriggerEnd = trig.end
	pv.triggerUI.composerTriggerQuery = trig.query
	if changed {
		pv.triggerUI.composerTriggerIdx = 0
		pv.triggerUI.composerTriggerShown = ""
		if trig.kind == "@" && hasProj && proj.ID != "" {
			a.agentSearchFilesAsync(blk.ID, proj.ID, trig.query)
		}
	}

	items := a.buildAgentComposerPopupItems(blk, pv, proj, hasProj, effModel, shownEffort, tx, trig)
	if trig.kind == "/" && len(items) == 0 {
		// Unrecognized /command word leaves normal message submission unobstructed.
		pv.triggerUI.composerTriggerKind = ""
		pv.triggerUI.composerTriggerIdx = 0
		return agentComposerTrigger{}, nil
	}
	if len(items) == 0 {
		pv.triggerUI.composerTriggerIdx = 0
	} else {
		if pv.triggerUI.composerTriggerIdx < 0 {
			pv.triggerUI.composerTriggerIdx = 0
		} else if pv.triggerUI.composerTriggerIdx >= len(items) {
			pv.triggerUI.composerTriggerIdx = len(items) - 1
		}
	}
	return trig, items
}

func (a *app) buildAgentComposerPopupItems(
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, hasProj bool,
	effModel, shownEffort string, tx locales.Messages, trig agentComposerTrigger,
) []agentComposerPopupItem {
	q := strings.ToLower(strings.TrimSpace(trig.query))
	switch trig.kind {
	case "@":
		if !hasProj || proj.ID == "" {
			return nil
		}
		items := make([]agentComposerPopupItem, 0, len(pv.triggerUI.fileHits))
		for _, hit := range pv.triggerUI.fileHits {
			sub := ""
			if dir := filepath.Dir(hit.Path); dir != "." && dir != "" && dir != hit.Path {
				sub = hit.FileName
			}
			items = append(items, agentComposerPopupItem{
				key:      "file-" + hit.Path,
				kind:     "@",
				title:    hit.Path,
				subtitle: sub,
				indices:  hit.Indices,
				fileHit:  hit,
			})
		}
		return items
	case "$":
		if !hasProj || proj.ID == "" {
			return nil
		}
		skills := a.agentEnsureSkillsLoadedForEngine(proj.ID, a.effectivePaneEngine(blk, pv), false)
		type rankedSkillItem struct {
			tier int
			item agentComposerPopupItem
		}
		ranked := make([]rankedSkillItem, 0, len(skills))
		for _, sk := range skills {
			if !sk.Enabled {
				continue
			}
			extID := agentSkillExtensionID(sk)
			baseName := agentSkillBaseName(sk, extID)
			lowerName := strings.ToLower(strings.TrimSpace(sk.Name))
			lowerBase := strings.ToLower(baseName)
			namespaced := ""
			if extID != "" && lowerBase != "" {
				namespaced = extID + ":" + lowerBase
			}
			shortDesc := strings.TrimSpace(sk.ShortDescription)
			fullDesc := strings.TrimSpace(sk.Description)
			desc := shortDesc
			if desc == "" {
				desc = fullDesc
			}

			tier := 0
			if q != "" {
				isPrimaryExt := extID != "" && (lowerBase == extID || lowerBase == "using-"+extID || lowerBase == "artifacts")
				switch {
				case lowerName == q || lowerBase == q || (namespaced != "" && namespaced == q):
					tier = 0
				case extID != "" && (extID == q || q == extID+":"):
					if isPrimaryExt {
						tier = 0
					} else {
						tier = 1
					}
				case strings.HasPrefix(lowerName, q) || strings.HasPrefix(lowerBase, q) || (namespaced != "" && strings.HasPrefix(namespaced, q)):
					tier = 1
				case extID != "" && strings.HasPrefix(extID, q):
					if isPrimaryExt {
						tier = 1
					} else {
						tier = 2
					}
				case strings.Contains(lowerName, q) || (namespaced != "" && strings.Contains(namespaced, q)) || (extID != "" && strings.Contains(extID, q)):
					tier = 2
				case strings.Contains(strings.ToLower(shortDesc), q) || strings.Contains(strings.ToLower(fullDesc), q):
					tier = 3
				default:
					continue
				}
			}
			ranked = append(ranked, rankedSkillItem{
				tier: tier,
				item: agentComposerPopupItem{
					key:      "skill-" + sk.Name + "-" + sk.Path,
					kind:     "$",
					title:    sk.Name,
					subtitle: desc,
					extBadge: extID,
					skill:    sk,
				},
			})
		}
		if q != "" {
			sort.SliceStable(ranked, func(i, j int) bool {
				return ranked[i].tier < ranked[j].tier
			})
		}
		items := make([]agentComposerPopupItem, len(ranked))
		for i, r := range ranked {
			items[i] = r.item
		}
		return items
	case "/":
		slashSID := a.blockWorkspaceServerID(blk)
		if slashSID == localServerID && hasProj && proj.ID != "" {
			slashSID, _ = splitServerEntityID(proj.ID)
		}
		effEngine := a.effectivePaneEngine(blk, pv)
		effortDesc := tx.AgentSlashEffortDesc()
		if shownEffort == "" {
			shownEffort = a.defaultEffortForEngineModel(slashSID, effEngine, effModel)
		}
		if lbl := agentEffortLabel(tx, shownEffort); lbl != "" {
			effortDesc += " · " + lbl
		}
		btwDesc := tx.AgentSlashBtwDesc()
		btwSubtitle := firstNonEmptyString(a.agentSideChatDisabledReason(tx, blk), btwDesc)
		fastDesc := tx.AgentSlashFastDesc()
		if !a.modelSupportsFastForEngine(slashSID, effEngine, effModel) {
			fastDesc = tx.AgentFastModeUnsupported()
		}
		type slashDef struct {
			id            agentSlashCmdID
			providerSlash string
			desc          string
			searchDesc    string
		}
		defs := make([]slashDef, 0, 20)
		addBuiltIn := func(id agentSlashCmdID, desc, searchDesc string) {
			defs = append(defs, slashDef{id: id, desc: desc, searchDesc: searchDesc})
		}
		hasSession := blk != nil && strings.TrimSpace(blk.SessionID) != ""
		if hasSession && a.agentSupportsManualCompactionForServer(slashSID, effEngine) {
			addBuiltIn(agentSlashCompact, tx.AgentSlashCompactDesc(), tx.AgentSlashCompactDesc())
		}
		addBuiltIn(agentSlashNew, tx.AgentSlashNewDesc(), tx.AgentSlashNewDesc())
		addBuiltIn(agentSlashModel, tx.AgentSlashModelDesc(), tx.AgentSlashModelDesc())
		addBuiltIn(agentSlashEffort, effortDesc, effortDesc)
		addBuiltIn(agentSlashSandbox, tx.AgentSlashSandboxDesc(), tx.AgentSlashSandboxDesc())
		if effEngine != agentsvc.EngineAntigravity {
			addBuiltIn(agentSlashFast, fastDesc, fastDesc)
		}
		addBuiltIn(agentSlashClear, tx.AgentSlashClearDesc(), tx.AgentSlashClearDesc())
		if hasSession && agentSupportsNativeReview(effEngine) {
			addBuiltIn(agentSlashReview, tx.AgentSlashReviewDesc(), tx.AgentSlashReviewDesc())
		}
		if hasSession {
			addBuiltIn(agentSlashFork, tx.AgentSlashForkDesc(), tx.AgentSlashForkDesc())
		}
		addBuiltIn(agentSlashBtw, btwSubtitle, btwDesc)
		if hasSession {
			addBuiltIn(agentSlashRollback, tx.AgentSlashRollbackDesc(), tx.AgentSlashRollbackDesc())
		}
		isRootPane := true
		if isDraftSideChatBlock(blk) {
			isRootPane = false
		} else if hasSession {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && (sess.IsSideChat() || sess.IsSubagent()) {
				isRootPane = false
			}
		}
		if isRootPane {
			addBuiltIn(agentSlashGoal, tx.AgentSlashGoalDesc(), tx.AgentSlashGoalDesc())
			addBuiltIn(agentSlashOrchestrator, tx.AgentSlashOrchestratorDesc(), tx.AgentSlashOrchestratorDesc()+" orc")
			addBuiltIn(agentSlashSwarm, tx.AgentSlashSwarmDesc(), tx.AgentSlashSwarmDesc())
		}

		if effEngine == agentsvc.EngineAntigravity || effEngine == agentsvc.EngineClaude {
			reserved := map[string]bool{
				"compact": true, "clear": true, "new": true, "model": true, "effort": true,
				"sandbox": true, "fast": true, "review": true, "fork": true, "btw": true,
				"rollback": true, "goal": true, "orchestrator": true, "orc": true, "swarm": true,
			}
			var rawCmds []string
			var cmdDesc string
			if effEngine == agentsvc.EngineClaude {
				detailByCmd := make(map[string]agentsvc.ClaudeSlashCommand)
				if clSt, ok := a.claudeStatusForServer(slashSID); ok {
					for _, d := range clSt.SlashCommandDetails {
						n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d.Name), "/"))
						if n != "" {
							detailByCmd[n] = d
						}
					}
				}
				rawCmds = a.claudeSlashCommandsForServer(slashSID)
				cmdDesc = tx.ClaudeSlashProviderCommandDesc()
				for _, rawCmd := range rawCmds {
					cmdName := strings.TrimPrefix(strings.TrimSpace(rawCmd), "/")
					lowerCmd := strings.ToLower(cmdName)
					if cmdName == "" || reserved[lowerCmd] {
						continue
					}
					reserved[lowerCmd] = true
					dDesc := cmdDesc
					if det, ok := detailByCmd[lowerCmd]; ok {
						parts := make([]string, 0, 2)
						if h := strings.TrimSpace(det.ArgumentHint); h != "" {
							parts = append(parts, h)
						}
						if ds := strings.TrimSpace(det.Description); ds != "" {
							parts = append(parts, ds)
						}
						if len(parts) > 0 {
							dDesc = strings.Join(parts, " — ")
						}
					}
					defs = append(defs, slashDef{
						providerSlash: cmdName,
						desc:          dDesc,
						searchDesc:    dDesc,
					})
				}
			} else {
				rawCmds = a.antigravitySlashCommandsForServer(slashSID)
				cmdDesc = tx.AgySlashProviderCommandDesc()
				for _, rawCmd := range rawCmds {
					cmdName := strings.TrimPrefix(strings.TrimSpace(rawCmd), "/")
					lowerCmd := strings.ToLower(cmdName)
					if cmdName == "" || reserved[lowerCmd] {
						continue
					}
					reserved[lowerCmd] = true
					defs = append(defs, slashDef{
						providerSlash: cmdName,
						desc:          cmdDesc,
						searchDesc:    cmdDesc,
					})
				}
			}
		}
		if blk != nil && blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok && sess.IsHiddenChild() {
				kept := defs[:0]
				for _, def := range defs {
					if def.id == agentSlashBtw || def.id == agentSlashFork {
						continue
					}
					kept = append(kept, def)
				}
				defs = kept
			}
		}
		makePopupItem := func(def slashDef) agentComposerPopupItem {
			if def.providerSlash != "" {
				return agentComposerPopupItem{
					key:           "provider-slash-" + def.providerSlash,
					kind:          "/",
					title:         "/" + def.providerSlash,
					subtitle:      def.desc,
					providerSlash: def.providerSlash,
				}
			}
			return agentComposerPopupItem{
				key:      "slash-" + string(def.id),
				kind:     "/",
				title:    "/" + string(def.id),
				subtitle: def.desc,
				slashID:  def.id,
			}
		}
		if q == "" {
			items := make([]agentComposerPopupItem, 0, len(defs))
			for _, def := range defs {
				items = append(items, makePopupItem(def))
			}
			return items
		}
		var prefixMatches, idMatches, descMatches []agentComposerPopupItem
		for _, def := range defs {
			idStr := string(def.id)
			if def.providerSlash != "" {
				idStr = strings.ToLower(def.providerSlash)
			}
			item := makePopupItem(def)
			switch {
			case strings.HasPrefix(idStr, q):
				prefixMatches = append(prefixMatches, item)
			case strings.Contains(idStr, q):
				idMatches = append(idMatches, item)
			case strings.Contains(strings.ToLower(def.searchDesc), q):
				descMatches = append(descMatches, item)
			}
		}
		items := make([]agentComposerPopupItem, 0, len(prefixMatches)+len(idMatches)+len(descMatches))
		items = append(items, prefixMatches...)
		items = append(items, idMatches...)
		items = append(items, descMatches...)
		return items
	default:
		return nil
	}
}

func (a *app) acceptAgentComposerPopupItem(
	c *ui.Context, blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, effModel, shownEffort, effSandbox string,
	trig agentComposerTrigger, item agentComposerPopupItem, fromKey bool,
) {
	switch item.kind {
	case "@":
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{
			Start: trig.start,
			End:   trig.end,
			Text:  "@" + item.fileHit.Path + " ",
		}
		mentionPath := item.fileHit.Path
		if !filepath.IsAbs(mentionPath) && item.fileHit.Root != "" {
			mentionPath = filepath.Join(item.fileHit.Root, mentionPath)
		}
		dup := false
		for _, m := range pv.mentions {
			if m.Name == item.fileHit.Path && m.Path == mentionPath {
				dup = true
				break
			}
		}
		if !dup {
			pv.mentions = append(pv.mentions, agentsvc.MentionInput{
				Name: item.fileHit.Path,
				Path: mentionPath,
			})
		}
	case "$":
		pv.triggerUI.pendingTextReplace = &agentPendingReplace{
			Start: trig.start,
			End:   trig.end,
			Text:  "",
		}
		dup := false
		for _, sk := range pv.selectedSkills {
			if sk.Name == item.skill.Name && sk.Path == item.skill.Path {
				dup = true
				break
			}
		}
		if !dup {
			pv.selectedSkills = append(pv.selectedSkills, agentsvc.SkillInput{
				Name: item.skill.Name,
				Path: item.skill.Path,
			})
		}
	case "/":
		slashSID := a.blockWorkspaceServerID(blk)
		if slashSID == localServerID && proj.ID != "" {
			slashSID, _ = splitServerEntityID(proj.ID)
		}
		effEngine := a.effectivePaneEngine(blk, pv)
		if item.providerSlash != "" {
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/" + item.providerSlash + " ",
			}
			pv.compFocus.composerHandle.Focus(c)
			break
		}
		switch item.slashID {
		case agentSlashGoal:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/goal ",
			}
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashOrchestrator, agentSlashOrc:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/orchestrator ",
			}
			pv.pickerUI.modelPickerOpen = true
			pv.pickerUI.modelListOpen = true
			pv.pickerUI.modelPickerScope = composerScopeOrchestration
			pv.pickerUI.modelPickerOpenedAt = c.Now()
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashSwarm:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/swarm ",
			}
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashCompact:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk.SessionID != "" && a.agentSupportsManualCompactionForServer(slashSID, effEngine) {
				a.agentCompactSession(blk.SessionID)
			}
		case agentSlashNew:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			a.agentCreateSession(proj.ID, blk.ID)
		case agentSlashModel:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.pickerUI.modelPickerOpen = true
			pv.pickerUI.modelPickerOpenedAt = c.Now()
		case agentSlashEffort:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.pickerUI.effortOverride = a.agentCycleReasoningEffortForEngine(a.tx(c), slashSID, effEngine, effModel, shownEffort)
			a.agentRememberComposerSelection(blk, pv)
		case agentSlashSandbox:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.pickerUI.sandboxOverride = a.agentCycleSandboxMode(a.tx(c), slashSID, effEngine, proj.RootPath, effSandbox)
			a.agentRememberComposerSelection(blk, pv)
		case agentSlashFast:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if a.modelSupportsFastForEngine(slashSID, effEngine, effModel) {
				a.agentSetPaneFastMode(pv, !a.agentPaneFastMode(pv))
			}
		case agentSlashClear:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.clearDraftAll()
			pv.composerSelProject = ""
			a.clearPersistedComposerDraftForPane(blk, pv)
		case agentSlashReview:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" && agentSupportsNativeReview(effEngine) {
				a.agentOpenReviewPopover(pv, c.Now())
			}
		case agentSlashFork:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" {
				a.agentForkSession(blk.SessionID, "")
			}
		case agentSlashBtw:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: trig.start, End: trig.end, Text: "/btw "}
			pv.compFocus.composerHandle.Focus(c)
		case agentSlashRollback:
			pv.triggerUI.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" {
				// Route /rollback through the same confirmation dialog as the turn Revert button.
				if sv := a.agent.sessions[blk.SessionID]; sv != nil {
					var lastUser *agentRenderItem
					for i := len(sv.items) - 1; i >= 0; i-- {
						if sv.items[i] != nil && sv.items[i].Kind == "user" {
							lastUser = sv.items[i]
							break
						}
					}
					if lastUser != nil {
						a.agentOpenRollbackConfirm(blk.ID, sv, lastUser)
						if a.agent.mediaModals.rollbackConfirm.open {
							break
						}
					}
				}
				a.agentRollbackSession(blk.SessionID, 1)
			}
		}
	}

	pv.triggerUI.composerTriggerKind = ""
	pv.triggerUI.composerTriggerQuery = ""
	pv.triggerUI.composerTriggerStart = 0
	pv.triggerUI.composerTriggerEnd = 0
	pv.triggerUI.composerTriggerIdx = 0
	pv.triggerUI.composerTriggerShown = ""
	if !fromKey && item.slashID != agentSlashModel && item.slashID != agentSlashReview {
		pv.compFocus.composerHandle.Focus(c)
	}
}

type agentUnifiedComposerArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	proj          agentsvc.Project
	effModel      string
	shownEffort   string
	effSandbox    string
	sideChatWidth float32
	hasProj       bool
	running       bool
	isDraft       bool
	onSubmit      func(string)
	onInterrupt   func()
}

type agentBottomContextStripArgs struct {
	t             *ui.Theme
	p             uiPalette
	tones         agentTones
	tx            locales.Messages
	blk           *UIBlock
	pv            *agentPaneView
	sv            *agentSessionView
	proj          agentsvc.Project
	effModel      string
	shownEffort   string
	effSandbox    string
	sideChatWidth float32
	hasProj       bool
}

type agentComposerTriggerPopupArgs struct {
	t           *ui.Theme
	p           uiPalette
	tones       agentTones
	tx          locales.Messages
	blk         *UIBlock
	pv          *agentPaneView
	proj        agentsvc.Project
	effModel    string
	shownEffort string
	effSandbox  string
	local       *agentComposerSmartLocal
	trig        agentComposerTrigger
	items       []agentComposerPopupItem
}

func (a *app) renderAgentComposerTriggerPopup(c *ui.Context, card ui.Element, args agentComposerTriggerPopupArgs) {
	t, p, tones, tx := args.t, args.p, args.tones, args.tx
	blk, pv, proj := args.blk, args.pv, args.proj
	effModel, shownEffort, effSandbox := args.effModel, args.shownEffort, args.effSandbox
	local, trig, items := args.local, args.trig, args.items
	if trig.kind == "" {
		return
	}
	surf := a.agentSurfaces(t, p)
	popoverBg := surf.PopoverBg
	popoverBg.A = 255
	popupOpen := true
	ui.PopoverBase(c, card, &popupOpen, func(panel ui.Element) {
		// 0ms open/close — keyboard-driven 100+/day action stays instant with zero motion.
		panel.Column().
			Width(440).MaxWidthPercent(94).
			Padding(6, 0).Gap(2).Radius(12).
			Background(popoverBg).
			Shadow(0, 6, 22, 0, ui.RGBA(0, 0, 0, 0.22)).
			Margin(0, 0, 6, 0).AttachEdgeMargin(8).
			AttachTo(card, ui.AnchorTopStart, ui.AnchorBottomStart)
		applyHD2DCrystalRim(panel, t.Dark, c.Preferences().HighContrast, p, 12, 0.24)

		header := tx.AgentMentionHeader()
		emptyMsg := tx.AgentMentionEmpty()
		switch trig.kind {
		case "$":
			header = tx.AgentSkillHeader()
			emptyMsg = tx.AgentSkillEmpty()
		case "/":
			header = tx.AgentSlashHeader()
			emptyMsg = ""
		}

		ui.Row(c.Key("composer-trigger-hdr-"+blk.ID)).FillWidth().Padding(3, 12, 4, 12).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Text(c, header).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
			if usesTouchControls(c) {
				closeBtn := ui.ButtonBase(c.Key("composer-trigger-close-"+blk.ID)).
					Size(38, 38).Radius(8).Center().Shrink(0).
					KeepFocus().Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
				if closeBtn.Pressed() {
					closeBtn.Background(p.Pressed)
				}
				applyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
				closeBtn.Children(func() { closeIcon.standardView(c, tones.Secondary) })
				closeBtn.OnClick(func() {
					a.touchHapticLight(c)
					local.dismiss(trig)
					pv.triggerUI.composerTriggerKind = ""
					pv.triggerUI.composerTriggerIdx = 0
					pv.triggerUI.composerTriggerShown = ""
				})
			}
		})

		if len(items) == 0 {
			if trig.kind == "@" && pv.triggerUI.fileSearchLoading {
				ui.Row(c.Key("composer-trigger-loading-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
					ui.Text(c, tx.AgentMentionHeader()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
				return
			}
			if trig.kind == "$" && proj.ID != "" && a.agentIsSkillsLoading(proj.ID, a.effectivePaneEngine(blk, pv)) {
				ui.Row(c.Key("composer-trigger-skill-loading-"+blk.ID)).FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 12, t.Dark, p, a.agentMotionDisabled(c))
					ui.Text(c, tx.AgentSkillHeader()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
				return
			}
			if emptyMsg != "" {
				ui.Row(c.Key("composer-trigger-empty-"+blk.ID)).FillWidth().Padding(8, 12).Children(func() {
					ui.Text(c, emptyMsg).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
			}
			return
		}

		vp := a.viewport
		if vp.WindowW == 0 {
			vp = a.updateViewportProfile(c)
		}
		touch := a.useTouchUI(c)
		maxScrollH := float32(220)
		availAboveKB := vp.WindowH - vp.SafeTop - vp.SafeBottom - pv.composerH - 64
		if availAboveKB > 0 {
			maxScrollH = min(float32(240), max(float32(110), availAboveKB))
		}
		ui.Scroll(c.Key("composer-trigger-scroll-"+blk.ID)).FillWidth().MaxHeight(maxScrollH).Padding(0, 5).Children(func() {
			ui.Column(c).FillWidth().Gap(1).MinWidth(0).Children(func() {
				for idx, item := range items {
					i := idx
					it := item
					selected := i == pv.triggerUI.composerTriggerIdx
					minRowH := float32(30)
					if touch {
						minRowH = 44
					}
					row := ui.ButtonBase(c.Key("composer-trigger-row-"+it.key+"-"+strconv.Itoa(i))).
						FillWidth().MinHeight(minRowH).Padding(5, 10).Radius(8).Gap(8).
						AlignItems(ui.Center).MinWidth(0).
						Label(it.title).AccessSelected(selected)
					if row.Pressed() {
						row.Background(p.Pressed)
					} else if selected {
						row.Background(surf.RowSelected)
						primary, _, tertiary := pixelAccents(t.Dark, p)
						row.Draw(func(pt *ui.Painter, r ui.Rect) {
							drawHD2DGlow(pt, r.X+4, r.Y+r.H*0.5, 16, tertiary.Mix(primary, 0.4), mapBoolFloat(t.Dark, 0.24, 0.14))
							pt.Fill(ui.Rect{X: r.X + 1, Y: r.Y + 6, W: 2, H: max(4, r.H-12)}, primary, 0)
						})
					} else if touchHover(c, row) {
						row.Background(surf.RowHover)
					}
					applyTouchPressScale(c, row, 0.98, a.agentMotionDisabled(c))
					if selected {
						shownKey := trig.kind + ":" + strconv.Itoa(i) + ":" + it.key
						if pv.triggerUI.composerTriggerShown != shownKey {
							pv.triggerUI.composerTriggerShown = shownKey
							row.ScrollIntoView()
						}
					}
					row.Children(func() {
						switch it.kind {
						case "@":
							iconCol := tones.Secondary
							if selected {
								iconCol = p.Accent
							}
							agentComposerFileIcon(it.fileHit.Path).standardView(c, iconCol).Shrink(0)
							renderAgentHighlightedFilePath(c, p, tones, it.title, it.indices)
						case "$":
							ui.Box(c).Padding(1, 5).Radius(5).Shrink(0).
								Background(p.Accent.Alpha(0.12)).Children(func() {
								ui.Text(c, "$").FontSize(11).FontWeight(600).TextColor(p.Accent).SingleLine()
							})
							ui.Text(c, it.title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
							if it.extBadge != "" && !strings.HasPrefix(strings.ToLower(it.title), it.extBadge+":") {
								ui.Box(c).Padding(1, 5).Radius(4).Shrink(0).
									Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.24)).Children(func() {
									ui.Text(c, it.extBadge).FontSize(10).FontWeight(500).TextColor(p.Accent).SingleLine()
								})
							}
							if it.subtitle != "" {
								ui.Text(c, it.subtitle).FontSize(11.5).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
						case "/":
							ui.Text(c, it.title).FontSize(12.5).FontWeight(600).TextColor(p.Accent).SingleLine().Shrink(0)
							if it.subtitle != "" {
								ui.Text(c, it.subtitle).FontSize(11.5).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
						}
					})
					row.OnClick(func() {
						a.touchHapticSelection(c)
						a.acceptAgentComposerPopupItem(c, blk, pv, proj, effModel, shownEffort, effSandbox, trig, it, false)
					})
				}
			})
		})
	})

	if !popupOpen {
		local.dismiss(trig)
		pv.triggerUI.composerTriggerKind = ""
		pv.triggerUI.composerTriggerIdx = 0
		pv.triggerUI.composerTriggerShown = ""
	}
}
