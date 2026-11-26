package main

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/workbench"
	"kong/locales"
)

type agentSlashCmdID string

const (
	agentSlashCompact  agentSlashCmdID = "compact"
	agentSlashNew      agentSlashCmdID = "new"
	agentSlashModel    agentSlashCmdID = "model"
	agentSlashEffort   agentSlashCmdID = "effort"
	agentSlashSandbox  agentSlashCmdID = "sandbox"
	agentSlashFast     agentSlashCmdID = "fast"
	agentSlashClear    agentSlashCmdID = "clear"
	agentSlashReview   agentSlashCmdID = "review"
	agentSlashFork     agentSlashCmdID = "fork"
	agentSlashBtw      agentSlashCmdID = "btw"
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
	openedAt       time.Time
	initialized    bool
	hoveredIdx     int
	weights        [4]float32
	lifts          [4]float32
	pillY          float32
	pillAlpha      float32
	pillColor      ui.Color
	animFrac       float32
	animUsed       float64
	animSegs       [4][2]float32
	sweepStartedAt time.Time
	sweepDur       float64
	sweepFromFrac  float32
	sweepFromUsed  float64
	sweepFromSegs  [4][2]float32
	lastTargetUsed int64
	lastTargetFrac float32
	lastTick       time.Time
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

func agentCycleSandboxMode(current string) string {
	switch agentsvc.NormalizeRuntimeMode(current) {
	case agentsvc.RuntimeModeFullAccess:
		return agentsvc.RuntimeModeWorkspaceWrite
	case agentsvc.RuntimeModeWorkspaceWrite:
		return agentsvc.RuntimeModeReadOnly
	default:
		return agentsvc.RuntimeModeFullAccess
	}
}

func (a *app) agentCycleReasoningEffort(tx locales.Messages, effModel, currentEffort string) string {
	return a.agentCycleReasoningEffortForEngine(tx, localServerID, agentsvc.EngineCodex, effModel, currentEffort)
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
		if pv.composerTriggerKind != "" || pv.composerTriggerQuery != "" || pv.composerTriggerIdx != 0 || pv.composerTriggerShown != "" {
			pv.composerTriggerKind = ""
			pv.composerTriggerQuery = ""
			pv.composerTriggerStart = 0
			pv.composerTriggerEnd = 0
			pv.composerTriggerIdx = 0
			pv.composerTriggerShown = ""
		}
		return agentComposerTrigger{}, nil
	}
	if local.isDismissed(trig) {
		pv.composerTriggerKind = ""
		return agentComposerTrigger{}, nil
	}
	local.clearDismiss()

	changed := pv.composerTriggerKind != trig.kind || pv.composerTriggerQuery != trig.query
	pv.composerTriggerKind = trig.kind
	pv.composerTriggerStart = trig.start
	pv.composerTriggerEnd = trig.end
	pv.composerTriggerQuery = trig.query
	if changed {
		pv.composerTriggerIdx = 0
		pv.composerTriggerShown = ""
		if trig.kind == "@" && hasProj && proj.ID != "" {
			a.agentSearchFilesAsync(blk.ID, proj.ID, trig.query)
		}
	}

	items := a.buildAgentComposerPopupItems(blk, pv, proj, hasProj, effModel, shownEffort, tx, trig)
	if trig.kind == "/" && len(items) == 0 {
		// Unrecognized /command word leaves normal message submission unobstructed.
		pv.composerTriggerKind = ""
		pv.composerTriggerIdx = 0
		return agentComposerTrigger{}, nil
	}
	if len(items) == 0 {
		pv.composerTriggerIdx = 0
	} else {
		if pv.composerTriggerIdx < 0 {
			pv.composerTriggerIdx = 0
		} else if pv.composerTriggerIdx >= len(items) {
			pv.composerTriggerIdx = len(items) - 1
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
		items := make([]agentComposerPopupItem, 0, len(pv.fileHits))
		for _, hit := range pv.fileHits {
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
		if hasSession && agentSupportsManualCompaction(effEngine) {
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
		pv.pendingTextReplace = &agentPendingReplace{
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
		pv.pendingTextReplace = &agentPendingReplace{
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
			pv.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/" + item.providerSlash + " ",
			}
			pv.composerHandle.Focus(c)
			break
		}
		switch item.slashID {
		case agentSlashGoal:
			pv.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/goal ",
			}
			pv.composerHandle.Focus(c)
		case agentSlashOrchestrator, agentSlashOrc:
			pv.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/orchestrator ",
			}
			pv.modelPickerOpen = true
			pv.modelListOpen = true
			pv.modelPickerScope = composerScopeOrchestration
			pv.modelPickerOpenedAt = c.Now()
			pv.composerHandle.Focus(c)
		case agentSlashSwarm:
			pv.pendingTextReplace = &agentPendingReplace{
				Start: trig.start,
				End:   trig.end,
				Text:  "/swarm ",
			}
			pv.composerHandle.Focus(c)
		case agentSlashCompact:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk.SessionID != "" && agentSupportsManualCompaction(effEngine) {
				a.agentCompactSession(blk.SessionID)
			}
		case agentSlashNew:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			a.agentCreateSession(proj.ID, blk.ID)
		case agentSlashModel:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.modelPickerOpen = true
			pv.modelPickerOpenedAt = c.Now()
		case agentSlashEffort:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.effortOverride = a.agentCycleReasoningEffortForEngine(a.tx(c), slashSID, effEngine, effModel, shownEffort)
			a.agentRememberComposerSelection(blk, pv)
		case agentSlashSandbox:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.sandboxOverride = agentCycleSandboxMode(effSandbox)
			a.agentRememberComposerSelection(blk, pv)
		case agentSlashFast:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if a.modelSupportsFastForEngine(slashSID, effEngine, effModel) {
				a.agentSetPaneFastMode(pv, !a.agentPaneFastMode(pv))
			}
		case agentSlashClear:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			pv.clearDraftAll()
			pv.composerSelProject = ""
			a.clearPersistedComposerDraftForPane(blk, pv)
		case agentSlashReview:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" && agentSupportsNativeReview(effEngine) {
				a.agentOpenReviewPopover(pv, c.Now())
			}
		case agentSlashFork:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
			if blk != nil && blk.SessionID != "" {
				a.agentForkSession(blk.SessionID, "")
			}
		case agentSlashBtw:
			pv.pendingTextReplace = &agentPendingReplace{Start: trig.start, End: trig.end, Text: "/btw "}
			pv.composerHandle.Focus(c)
		case agentSlashRollback:
			pv.pendingTextReplace = &agentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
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
						if a.agent.rollbackConfirm.open {
							break
						}
					}
				}
				a.agentRollbackSession(blk.SessionID, 1)
			}
		}
	}

	pv.composerTriggerKind = ""
	pv.composerTriggerQuery = ""
	pv.composerTriggerStart = 0
	pv.composerTriggerEnd = 0
	pv.composerTriggerIdx = 0
	pv.composerTriggerShown = ""
	if !fromKey && item.slashID != agentSlashModel && item.slashID != agentSlashReview {
		pv.composerHandle.Focus(c)
	}
}

func (a *app) renderAgentComposerTriggerPopup(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, proj agentsvc.Project, effModel, shownEffort, effSandbox string,
	card ui.Element, local *agentComposerSmartLocal, trig agentComposerTrigger, items []agentComposerPopupItem,
) {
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
					pv.composerTriggerKind = ""
					pv.composerTriggerIdx = 0
					pv.composerTriggerShown = ""
				})
			}
		})

		if len(items) == 0 {
			if trig.kind == "@" && pv.fileSearchLoading {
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
					selected := i == pv.composerTriggerIdx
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
						if pv.composerTriggerShown != shownKey {
							pv.composerTriggerShown = shownKey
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
		pv.composerTriggerKind = ""
		pv.composerTriggerIdx = 0
		pv.composerTriggerShown = ""
	}
}

func renderAgentHighlightedFilePath(c *ui.Context, p uiPalette, tones agentTones, path string, indices []int) {
	if len(indices) == 0 {
		ui.Text(c, path).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		return
	}
	runes := []rune(path)
	if len(runes) == 0 {
		return
	}
	sorted := append([]int(nil), indices...)
	sort.Ints(sorted)
	hitPos := make(map[int]bool, len(sorted))
	for _, idx := range sorted {
		if idx >= 0 && idx < len(runes) {
			hitPos[idx] = true
		}
	}
	spans := make([]ui.Span, 0, 8)
	curStart := 0
	curHit := hitPos[0]
	for i := 1; i <= len(runes); i++ {
		if i < len(runes) && hitPos[i] == curHit {
			continue
		}
		seg := string(runes[curStart:i])
		if curHit {
			spans = append(spans, ui.Span{Text: seg, Size: 12.5, Weight: 600, Color: p.Accent})
		} else {
			spans = append(spans, ui.Span{Text: seg, Size: 12.5, Weight: 400, Color: tones.Secondary})
		}
		curStart = i
		if i < len(runes) {
			curHit = hitPos[i]
		}
	}
	ui.RichText(c, spans...).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
}

func agentFormatAudioClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func (a *app) agentScheduleAudioPlaybackRefresh(c *ui.Context, disableMotion bool) {
	if a == nil || c == nil || !a.agentHasActiveAudioPlayback() {
		return
	}
	interval := 75 * time.Millisecond
	if disableMotion {
		interval = 250 * time.Millisecond
	}
	c.After(interval)
}

func agentImageDetailShortLabel(tx locales.Messages, detail string) string {
	switch detail {
	case agentsvc.ImageDetailLow:
		return tx.AgentImageDetailLow()
	case agentsvc.ImageDetailHigh:
		return tx.AgentImageDetailHigh()
	case agentsvc.ImageDetailOriginal:
		return tx.AgentImageDetailOriginal()
	default:
		return tx.AgentImageDetailAuto()
	}
}

func agentMediaItemSource(m agentsvc.MediaInput) string {
	return firstNonEmpty(strings.TrimSpace(m.Path), strings.TrimSpace(m.URL))
}

func agentMediaIsHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func agentMediaDisplayName(tx locales.Messages, m agentsvc.MediaInput) string {
	switch m.Kind {
	case agentsvc.MediaKindLocalImage, agentsvc.MediaKindImage:
		if m.Path != "" {
			base := filepath.Base(m.Path)
			if strings.HasPrefix(base, "paste-") || strings.HasPrefix(base, "pasted-") {
				return tx.AgentPastedImageLabel()
			}
			return firstNonEmpty(strings.TrimSpace(m.Name), base)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:") {
			return firstNonEmpty(strings.TrimSpace(m.Name), tx.AgentPastedImageLabel())
		}
		if name := agentMediaURLDisplayName(m.URL); name != "" && name != "media" {
			return name
		}
		return firstNonEmpty(strings.TrimSpace(m.Name), tx.AgentRemoteImageLabel())

	case agentsvc.MediaKindLocalAudio, agentsvc.MediaKindAudio:
		if m.Path != "" {
			base := filepath.Base(m.Path)
			if strings.HasPrefix(base, "voice-") {
				return tx.AgentVoiceNoteLabel()
			}
			if strings.HasPrefix(base, "pasted-") {
				return tx.AgentPastedAudioLabel()
			}
			return firstNonEmpty(strings.TrimSpace(m.Name), base)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:") {
			return firstNonEmpty(strings.TrimSpace(m.Name), tx.AgentPastedAudioLabel())
		}
		if name := agentMediaURLDisplayName(m.URL); name != "" && name != "media" {
			return name
		}
		return firstNonEmpty(strings.TrimSpace(m.Name), tx.AgentRemoteAudioLabel())

	default:
		src := agentMediaItemSource(m)
		return firstNonEmpty(strings.TrimSpace(m.Name), filepath.Base(src), src)
	}
}

type agentUserMessageLocation struct {
	blockID     string
	projectRoot string
	serverID    string
}

func (a *app) agentMessageLocation(blockID, projectRoot string) agentUserMessageLocation {
	return agentUserMessageLocation{blockID, projectRoot, a.blockWorkspaceServerIDByID(blockID)}
}

func (a *app) agentOpenMediaSource(location agentUserMessageLocation, m agentsvc.MediaInput) {
	if m.Path != "" {
		a.openFilePreviewFromBlock(location.blockID, location.projectRoot, filePreviewTarget{Path: m.Path, ServerID: location.serverID})
		return
	}
	if agentMediaIsHTTPURL(m.URL) {
		a.agentOpenExternalURL(m.URL)
	}
}

func (a *app) agentMediaDuration(m agentsvc.MediaInput) time.Duration {
	if m.DurationMs > 0 {
		return time.Duration(m.DurationMs) * time.Millisecond
	}
	if m.Path != "" {
		if meta := a.agentProbeAudioMeta(m.Path); meta.Duration > 0 {
			return meta.Duration
		}
	}
	return 0
}

func (a *app) agentAttachTransferData(blkID string, d transfer.Data) (attached bool, textURLs []string, urlSet map[string]bool) {
	hasFiles := false
	if files, err := d.Files(); err == nil && len(files) > 0 {
		hasFiles = true
		a.agentAttachFiles(blkID, files...)
		attached = true
	}
	if urls, err := d.URLs(); err == nil && len(urls) > 0 {
		filtered := urls
		if hasFiles {
			filtered = make([]string, 0, len(urls))
			for _, raw := range urls {
				if parsed, perr := url.Parse(strings.TrimSpace(raw)); perr == nil && strings.EqualFold(parsed.Scheme, "file") {
					continue
				}
				filtered = append(filtered, raw)
			}
		}
		if len(filtered) > 0 {
			n, leftover := a.agentAttachDroppedURLs(blkID, filtered)
			if n > 0 {
				attached = true
				urlSet = make(map[string]bool, len(filtered))
				for _, u := range filtered {
					urlSet[strings.TrimSpace(u)] = true
				}
				for _, u := range leftover {
					delete(urlSet, strings.TrimSpace(u))
				}
			}
			textURLs = leftover
		}
	}
	return attached, textURLs, urlSet
}

func (a *app) handleAgentComposerPaste(c *ui.Context, blk *UIBlock) func(text string) bool {
	return func(text string) bool {
		d := c.Services().ReadClipboardData(transfer.PNG, transfer.FileList, transfer.URIList, transfer.Text)
		if attached, textURLs, urlSet := a.agentAttachTransferData(blk.ID, d); attached {
			if len(textURLs) > 0 {
				return false
			}
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				return true
			}
			if len(urlSet) > 0 {
				allAttachedURLs := true
				for _, field := range strings.Fields(trimmed) {
					if !urlSet[field] {
						allAttachedURLs = false
						break
					}
				}
				if allAttachedURLs {
					return true
				}
			}
			return false
		}
		if pngBytes, err := d.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
			ownerKey := a.agentVoiceOwnerKey(blk.ID)
			if savedPath, err := a.agentSavePastedImage(ownerKey, pngBytes); err == nil && savedPath != "" {
				a.agentAttachFiles(blk.ID, savedPath)
				return true
			}
		}
		rawText := text
		if strings.TrimSpace(rawText) == "" {
			if tb, err := d.Read(transfer.Text); err == nil && len(tb) > 0 {
				rawText = string(tb)
			}
		}
		trimmedText := strings.TrimSpace(rawText)
		if len(trimmedText) >= 11 && (strings.EqualFold(trimmedText[:11], "data:image/") || strings.EqualFold(trimmedText[:11], "data:audio/")) {
			if a.agentAttachDataURI(blk.ID, trimmedText) {
				return true
			}
		}
		return false
	}
}

func (a *app) handleAgentComposerDrop(c *ui.Context, blkID string, card ui.Element) bool {
	if files := card.DroppedFiles(); len(files) > 0 {
		a.agentAttachFiles(blkID, files...)
	}
	dropOpts := transfer.DropOptions{
		Formats:    []transfer.Format{transfer.URIList, transfer.FileList},
		Operations: transfer.Copy,
	}
	if drop, ok := ui.DropData(card, dropOpts); ok {
		_, _, _ = a.agentAttachTransferData(blkID, drop.Data)
	}
	fileOver := card.FileDragOver()
	_, dataOver := ui.DataDragOver(card, dropOpts)
	return fileOver || dataOver
}

func renderAgentComposerDropOverlay(c *ui.Context, p uiPalette, surf agentSurfaceSpec, tx locales.Messages, session bool) {
	// Absolute overlays keep the composer height invariant during drag-over.
	ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(15).
		Background(p.Accent.Alpha(0.05)).IgnoreInput(true)
	ui.Row(c).Absolute().Right(12).Top(10).ZIndex(4).
		Padding(3, 9).Radius(99).Gap(5).AlignItems(ui.Center).
		Background(surf.PopoverBg).Border(1, p.Accent.Alpha(0.55)).
		IgnoreInput(true).Children(func() {
		hint := tx.AgentDropFilesHint()
		if session {
			hint = tx.AgentDropSessionHint()
			ui.Image(c, citationQuoteSVG).Size(14, 14).Shrink(0).TextColor(p.Accent)
		} else {
			agentPaperclipIcon.standardView(c, p.Accent).Shrink(0)
		}
		ui.Text(c, hint).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
	})
}

func (a *app) renderAgentComposerChips(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec,
	tx locales.Messages, blk *UIBlock, pv *agentPaneView, projectRoot string,
) {
	media, _ := agentNormalizeMediaAndAttachments(pv.media, pv.attachments)
	if len(pv.selectedSkills) == 0 && len(media) == 0 {
		return
	}
	ui.Row(c.Key("composer-attachments-" + blk.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		for idx, sk := range pv.selectedSkills {
			i := idx
			skillName := sk.Name
			ui.Row(c.Key("composer-skill-"+blk.ID+"-"+skillName+"-"+strconv.Itoa(i))).
				Height(26).Padding(0, 4, 0, 8).Radius(7).Gap(5).AlignItems(ui.Center).
				Background(p.Accent.Alpha(0.11)).Border(0.5, p.Accent.Alpha(0.32)).Children(func() {
				ui.Text(c, "$"+skillName).FontSize(11.5).FontWeight(500).TextColor(p.Accent).
					MaxWidth(160).SingleLine().Ellipsis("…")
				rm := ui.ButtonBase(c.Key("composer-skill-rm-"+blk.ID+"-"+strconv.Itoa(i))).
					Size(16, 16).Radius(4).Center().
					Label(tx.AgentRemoveChip() + " $" + skillName).Tooltip(tx.AgentRemoveChip())
				if rm.Pressed() {
					rm.Background(p.Pressed)
				} else if rm.Hovered() {
					rm.Background(surf.RowHover)
				}
				rm.Children(func() {
					closeIcon.standardView(c, p.Accent)
				})
				rm.OnClick(func() {
					if i >= 0 && i < len(pv.selectedSkills) {
						pv.selectedSkills = append(pv.selectedSkills[:i], pv.selectedSkills[i+1:]...)
					}
				})
			})
		}

		for idx, item := range media {
			i := idx
			m := item
			src := agentMediaItemSource(m)
			displayName := agentMediaDisplayName(tx, m)
			canOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL)

			renderRemove := func() {
				rm := ui.ButtonBase(c.Key("chip-rm-"+blk.ID+"-"+strconv.Itoa(i))).
					Size(18, 18).Radius(4).Center().Shrink(0).
					Label(tx.AgentRemoveAttachment() + " " + displayName).Tooltip(tx.AgentRemoveAttachment())
				if rm.Pressed() {
					rm.Background(p.Pressed)
				} else if rm.Hovered() {
					rm.Background(surf.RowHover)
				}
				rm.Children(func() {
					closeIcon.standardView(c, tones.Tertiary)
				})
				rm.OnClick(func() {
					a.agentRemoveMedia(blk.ID, i)
				})
			}

			switch m.Kind {
			case agentsvc.MediaKindLocalImage, agentsvc.MediaKindImage:
				thumb := a.agentLoadImageThumbForBlock(blk.ID, src)
				imageOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL) || (thumb != nil && thumb.ok && thumb.src != nil)
				touchChip := a.useTouchUI(c)
				chipH := float32(34)
				thumbSize := float32(24)
				editBtnSize := float32(20)
				if touchChip {
					chipH = 42
					thumbSize = 28
					editBtnSize = 30
				}
				ui.Row(c.Key("composer-att-"+blk.ID+"-"+strconv.Itoa(i))).
					Height(chipH).Padding(0, 5, 0, 4).Radius(8).Gap(6).AlignItems(ui.Center).
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
					openBtn := ui.ButtonBase(c.Key("chip-open-"+blk.ID+"-"+strconv.Itoa(i))).
						Height(chipH-8).Padding(0, 4, 0, 0).Radius(6).Gap(6).AlignItems(ui.Center).
						Grow(1).MinWidth(0).Label(displayName).Disabled(!imageOpen)
					if imageOpen {
						openBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
						if openBtn.Pressed() {
							openBtn.Background(p.Pressed)
						} else if openBtn.Hovered() {
							openBtn.Background(surf.RowHover)
						}
						openBtn.OnClick(func() {
							a.agentPreviewComposerMedia(blk.ID, projectRoot, i, m, displayName)
						})
					}
					openBtn.Children(func() {
						if thumb != nil && thumb.src != nil {
							ui.Image(c, thumb.src).Size(thumbSize, thumbSize).Radius(5).Fit(ui.Cover).Shrink(0)
						} else {
							ui.Box(c).Size(thumbSize, thumbSize).Radius(5).Center().Shrink(0).
								Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
								agentVisionIcon.standardView(c, tones.Secondary)
							})
						}
						ui.Text(c, displayName).FontSize(11.5).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
					})

					if imageOpen {
						editBtn := ui.ButtonBase(c.Key("chip-edit-"+blk.ID+"-"+strconv.Itoa(i))).
							Size(editBtnSize, editBtnSize).Radius(6).Center().Shrink(0).
							Label(tx.AgentImageEdit() + " " + displayName).Tooltip(tx.AgentImageEdit())
						if editBtn.Pressed() {
							editBtn.Background(p.Pressed)
						} else if editBtn.Hovered() {
							editBtn.Background(surf.RowHover)
						}
						editBtn.Children(func() {
							wsEditIcon.standardView(c, tones.Secondary)
						})
						editBtn.OnClick(func() {
							a.openImageEditorForComposer(blk.ID, i, m, displayName)
						})
					}

					renderRemove()
				})

			case agentsvc.MediaKindLocalAudio, agentsvc.MediaKindAudio:
				sid := a.blockWorkspaceServerIDByID(blk.ID)
				resolvedSrc := a.agentResolvedAudioSource(sid, src)
				loadingRemote := a.agentRemoteAudioLoading(sid, src)
				active, playing, pos, dur, _ := a.agentAudioPlaybackState(resolvedSrc)
				if dur <= 0 {
					dur = a.agentMediaDuration(m)
				}
				canPlay := src != "" && !loadingRemote
				audioChipH := float32(30)
				playBtnSz := float32(20)
				if a.useTouchUI(c) {
					audioChipH = 40
					playBtnSz = 28
				}
				ui.Row(c.Key("composer-att-"+blk.ID+"-"+strconv.Itoa(i))).
					Height(audioChipH).Padding(0, 5, 0, 5).Radius(8).Gap(6).AlignItems(ui.Center).
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
					playIcon := agentPlayIcon
					playLbl := tx.AgentAudioPlay()
					if loadingRemote {
						playIcon = statusWorkingIcon
						playLbl = tx.FilePreviewLoading()
					} else if playing {
						playIcon = agentPauseIcon
						playLbl = tx.AgentAudioStop()
					}
					playBtn := ui.ButtonBase(c.Key("chip-play-"+blk.ID+"-"+strconv.Itoa(i))).
						Size(playBtnSz, playBtnSz).Radius(playBtnSz / 2).Center().Shrink(0).
						Background(p.Accent.Alpha(0.14)).Label(playLbl).Tooltip(playLbl).Disabled(!canPlay)
					if canPlay {
						if playBtn.Pressed() {
							playBtn.Background(p.Accent.Alpha(0.28))
						} else if playBtn.Hovered() {
							playBtn.Background(p.Accent.Alpha(0.22))
						}
						playBtn.OnClick(func() {
							a.agentToggleAudioPlaybackForServer(sid, src)
						})
					}
					playBtn.Children(func() {
						playIcon.standardView(c, p.Accent)
					})

					agentAudioWaveIcon.standardView(c, tones.Secondary).Shrink(0)

					audioOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL) ||
						strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:audio/")
					lblBtn := ui.ButtonBase(c.Key("chip-open-"+blk.ID+"-"+strconv.Itoa(i))).
						Height(22).Padding(0, 3).Radius(4).AlignItems(ui.Center).
						Grow(1).MinWidth(0).Label(displayName).Disabled(!audioOpen)
					if audioOpen {
						lblBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
						if lblBtn.Hovered() {
							lblBtn.Background(surf.RowHover)
						}
						lblBtn.OnClick(func() {
							a.agentPreviewMedia(blk.ID, projectRoot, m, displayName)
						})
					}
					lblBtn.Children(func() {
						ui.Text(c, displayName).FontSize(11.5).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
					})

					if dur > 0 || active {
						shownClock := agentFormatAudioClock(dur)
						if active && dur > 0 {
							shownClock = agentFormatAudioClock(pos) + "/" + agentFormatAudioClock(dur)
						}
						ui.Text(c, shownClock).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
					}

					renderRemove()
				})

			default:
				ui.Row(c.Key("composer-att-"+blk.ID+"-"+strconv.Itoa(i))).
					Height(28).Padding(0, 5, 0, 6).Radius(8).Gap(5).AlignItems(ui.Center).
					Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
					openBtn := ui.ButtonBase(c.Key("chip-open-"+blk.ID+"-"+strconv.Itoa(i))).
						Height(22).Padding(0, 3).Radius(5).Gap(5).AlignItems(ui.Center).
						Grow(1).MinWidth(0).Label(displayName).Disabled(!canOpen)
					if canOpen {
						openBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
						if openBtn.Pressed() {
							openBtn.Background(p.Pressed)
						} else if openBtn.Hovered() {
							openBtn.Background(surf.RowHover)
						}
						openBtn.OnClick(func() {
							a.agentPreviewMedia(blk.ID, projectRoot, m, displayName)
						})
					}
					openBtn.Children(func() {
						agentPaperclipIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, displayName).FontSize(11.5).TextColor(p.Text).MaxWidth(160).SingleLine().Ellipsis("…")
					})

					renderRemove()
				})
			}
		}
	})
}

func (a *app) renderAgentComposerVoiceAndModalityNotices(
	c *ui.Context, p uiPalette, surf agentSurfaceSpec,
	tx locales.Messages, blk *UIBlock, pv *agentPaneView, effModel string,
) {
	a.renderAgentComposerDictationError(c, p, surf, tx, blk)
	if pv.micDenied || pv.micDeniedMsg != "" {
		msg := pv.micDeniedMsg
		if pv.micDenied {
			if msg != "" {
				msg = tx.AgentVoiceMicDenied() + " — " + msg
			} else {
				msg = tx.AgentVoiceMicDenied()
			}
		}
		ui.Row(c.Key("voice-denied-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).
			Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Children(func() {
			agentMicIcon.standardView(c, p.WarningOnContainer).Shrink(0)
			ui.Text(c, msg).FontSize(11.5).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()

			bannerBtnH := float32(22)
			bannerBtnR := float32(6)
			if a.useTouchUI(c) {
				bannerBtnH = 32
				bannerBtnR = bannerBtnH / 2
			}
			settingsBtn := ui.ButtonBase(c.Key("voice-open-settings-"+blk.ID)).
				Height(bannerBtnH).Padding(0, 10).Radius(bannerBtnR).Center().Shrink(0).
				Background(p.Warning.Alpha(0.18)).Border(0.5, p.Warning.Alpha(0.35)).
				Label(tx.AgentVoiceOpenSettings()).Tooltip(tx.AgentVoiceOpenSettings())
			if settingsBtn.Pressed() {
				settingsBtn.Background(p.Warning.Alpha(0.28))
			} else if touchHover(c, settingsBtn) {
				settingsBtn.Background(p.Warning.Alpha(0.24))
			}
			applyTouchPressScale(c, settingsBtn, 0.95, a.agentMotionDisabled(c))
			settingsBtn.Children(func() {
				ui.Text(c, tx.AgentVoiceOpenSettings()).FontSize(11).FontWeight(500).TextColor(p.WarningOnContainer).SingleLine()
			})
			settingsBtn.OnClick(func() {
				a.agentOpenMicSettings()
			})

			dismissSize := float32(20)
			if a.useTouchUI(c) {
				dismissSize = 30
			}
			dismissBtn := ui.ButtonBase(c.Key("voice-denied-dismiss-"+blk.ID)).
				Size(dismissSize, dismissSize).Radius(dismissSize / 2).Center().Shrink(0).
				Label(tx.AgentRemoveChip()).Tooltip(tx.AgentRemoveChip())
			if dismissBtn.Pressed() {
				dismissBtn.Background(p.Pressed)
			} else if touchHover(c, dismissBtn) {
				dismissBtn.Background(surf.RowHover)
			}
			applyTouchPressScale(c, dismissBtn, 0.92, a.agentMotionDisabled(c))
			dismissBtn.Children(func() {
				closeIcon.standardView(c, p.WarningOnContainer)
			})
			dismissBtn.OnClick(func() {
				pv.micDenied = false
				pv.micDeniedMsg = ""
			})
		})
	}

	modEngine := a.effectivePaneEngine(blk, pv)
	modSID := a.blockWorkspaceServerID(blk)
	if modSID == localServerID {
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			modSID, _ = splitServerEntityID(proj.ID)
		}
	}
	if unsup := a.agentDraftUnsupportedModalityForEngine(modSID, modEngine, pv, effModel); unsup != "" {
		modWord := tx.AgentModalityImageWord()
		warnIcon := agentVisionIcon
		if unsup == "audio" {
			modWord = tx.AgentModalityAudioWord()
			warnIcon = agentAudioWaveIcon
		}
		modelLabel := a.agentModelDisplayLabelForEngine(tx, modSID, modEngine, effModel)
		ui.Row(c.Key("modality-warn-"+blk.ID)).FillWidth().Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).
			Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.32)).Children(func() {
			warnIcon.standardView(c, p.WarningOnContainer).Shrink(0)
			ui.Text(c, tx.AgentModalityMismatch(modelLabel, modWord)).FontSize(11.5).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()

			if best, ok := a.agentFindBestModelWithModalityForEngine(modSID, modEngine, effModel, unsup); ok {
				modBtnH := float32(22)
				modBtnR := float32(6)
				if a.useTouchUI(c) {
					modBtnH = 32
					modBtnR = modBtnH / 2
				}
				switchBtn := ui.ButtonBase(c.Key("modality-switch-"+blk.ID)).
					Height(modBtnH).Padding(0, 10).Radius(modBtnR).Center().Shrink(0).
					Background(p.Warning.Alpha(0.18)).Border(0.5, p.Warning.Alpha(0.35)).
					Label(tx.AgentModalitySwitchModel()).Tooltip(tx.AgentModalitySwitchModel())
				if switchBtn.Pressed() {
					switchBtn.Background(p.Warning.Alpha(0.28))
				} else if touchHover(c, switchBtn) {
					switchBtn.Background(p.Warning.Alpha(0.24))
				}
				applyTouchPressScale(c, switchBtn, 0.95, a.agentMotionDisabled(c))
				switchBtn.Children(func() {
					ui.Text(c, tx.AgentModalitySwitchModel()).FontSize(11).FontWeight(500).TextColor(p.WarningOnContainer).SingleLine()
				})
				switchBtn.OnClick(func() {
					a.agentApplyModelOverrideForEngine(tx, modSID, modEngine, pv, best.Model)
					a.agentRememberComposerSelection(blk, pv)
					a.agentSyncSessionSelectionIfEligible(blk, pv)
				})
			}
		})
	}
}

func (a *app) renderAgentVoiceRecordingBar(
	c *ui.Context, p uiPalette, surf agentSurfaceSpec, tones agentTones,
	tx locales.Messages, blk *UIBlock, barHeight float32, disableMotion bool,
) {
	if disableMotion {
		c.After(250 * time.Millisecond)
	} else {
		c.After(agentVoiceSampleInterval)
	}
	dark := c.Theme().Dark
	primary, _, tertiary := pixelAccents(dark, p)
	elapsed := a.agentVoiceElapsed(blk.ID, c.Now())
	levels := a.agentVoiceLevels(blk.ID)

	ui.Box(c.Key("voice-dot-"+blk.ID)).Size(8, 8).Center().Shrink(0).Children(func() {
		renderPixelStateDot(c, 8, p.Danger, p.Danger.Mix(ui.Hex("#ffffff"), 0.35), true, disableMotion)
	})

	ui.Text(c, agentFormatAudioClock(elapsed)).FontSize(12).FontWeight(500).
		FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)

	waveTip := tx.AgentVoiceRecording()
	waveBox := ui.Box(c.Key("voice-wave-" + blk.ID)).Grow(1).MinWidth(24).Height(20).
		Label(waveTip).Tooltip(waveTip)
	waveBox.Draw(func(pt *ui.Painter, r ui.Rect) {
		const barCount = 18
		if r.W <= 2 || r.H <= 2 {
			return
		}
		gap := float32(2)
		barW := (r.W - float32(barCount-1)*gap) / float32(barCount)
		if barW > 3.5 {
			barW = 3.5
		}
		if barW < 1.5 {
			barW = 1.5
		}
		totalW := float32(barCount)*barW + float32(barCount-1)*gap
		startX := r.X + max(0, (r.W-totalW)*0.5)
		midY := r.Y + r.H*0.5
		staticHeights := [18]float32{0.28, 0.45, 0.36, 0.62, 0.50, 0.72, 0.40, 0.58, 0.48, 0.68, 0.38, 0.55, 0.44, 0.64, 0.42, 0.52, 0.34, 0.26}
		offset := len(levels) - barCount
		for i := range barCount {
			amp := levels[offset+i]
			if disableMotion {
				amp = staticHeights[i%len(staticHeights)]
			}
			if amp < 0.08 {
				amp = 0.08
			}
			if amp > 1 {
				amp = 1
			}
			steps := max(1, int(math.Round(float64((3+amp*(r.H-4))/2))))
			bh := float32(steps * 2)
			bx := float32(math.Round(float64(startX + float32(i)*(barW+gap))))
			if bx+barW > r.X+r.W {
				break
			}
			by := float32(math.Round(float64(midY - bh*0.5)))
			if !disableMotion && amp > 0.45 {
				drawHD2DGlow(pt, bx+barW*0.5, midY, max(float32(8), bh*0.72), primary.Mix(p.Danger, 0.55), mapBoolFloat(dark, 0.28, 0.16))
			}
			col := p.Danger.Mix(primary, 0.32).Alpha(0.84)
			pt.Fill(ui.Rect{X: bx, Y: by, W: barW, H: bh}, col, 0)
			if amp > 0.35 && bh >= 6 {
				capCol := tertiary.Mix(ui.Hex("#ffffff"), 0.32)
				pt.Fill(ui.Rect{X: bx, Y: by, W: barW, H: 2}, capCol, 0)
				pt.Fill(ui.Rect{X: bx, Y: by + bh - 2, W: barW, H: 2}, capCol, 0)
			}
		}
	})

	recBtnH := float32(26)
	recBtnR := float32(7)
	recPadX := float32(10)
	if usesTouchControls(c) {
		if barHeight <= 0 {
			barHeight = 40
		}
		recBtnH = max(26, min(barHeight-4, float32(32)))
		recBtnR = recBtnH / 2
		recPadX = 12
	}

	cancelBtn := ui.ButtonBase(c.Key("voice-cancel-"+blk.ID)).
		Height(recBtnH).Padding(0, recPadX).Radius(recBtnR).Center().Shrink(0).KeepFocus().
		Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).
		Label(tx.AgentVoiceCancel()).Tooltip(tx.AgentVoiceCancel())
	if cancelBtn.Pressed() {
		cancelBtn.Background(p.Pressed)
	} else if touchHover(c, cancelBtn) {
		cancelBtn.Background(surf.RowHover)
	}
	applyTouchPressScale(c, cancelBtn, 0.95, disableMotion)
	cancelBtn.Children(func() {
		ui.Text(c, tx.AgentVoiceCancel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
	})
	cancelBtn.OnClick(func() {
		a.touchHapticLight(c)
		a.agentCancelVoiceRecord(blk.ID)
	})

	doneBtn := ui.ButtonBase(c.Key("voice-done-"+blk.ID)).
		Height(recBtnH).Padding(0, recPadX).Radius(recBtnR).Center().Shrink(0).KeepFocus().
		Background(p.Accent).Label(tx.AgentVoiceDone()).Tooltip(tx.AgentVoiceDone())
	if doneBtn.Pressed() {
		doneBtn.Background(p.Accent.Alpha(0.85))
	} else if touchHover(c, doneBtn) {
		doneBtn.Background(p.Accent.Alpha(0.92))
	}
	applyTouchPressScale(c, doneBtn, 0.95, disableMotion)
	doneBtn.Children(func() {
		ui.Text(c, tx.AgentVoiceDone()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
	})
	doneBtn.OnClick(func() {
		a.touchHapticMedium(c)
		a.agentFinishVoiceRecord(blk.ID)
	})
}

func agentMentionChipDisplay(projectRoot string, m agentsvc.MentionInput) (label, tooltip string, target filePreviewTarget, canOpen bool) {
	name := strings.TrimSpace(m.Name)
	rawPath := strings.TrimSpace(m.Path)
	if name == "" && rawPath != "" {
		if idx := strings.Index(rawPath, "://"); idx > 0 {
			rest := strings.Trim(rawPath[idx+3:], "/")
			if slash := strings.LastIndexByte(rest, '/'); slash >= 0 && slash+1 < len(rest) {
				name = rest[slash+1:]
			} else if rest != "" {
				name = rest
			} else {
				name = rawPath
			}
		} else {
			name = filepath.Base(rawPath)
		}
	}
	if name == "" {
		return "", "", filePreviewTarget{}, false
	}
	label = "@" + strings.TrimPrefix(name, "@")
	tooltip = rawPath
	if rawPath != "" && !strings.Contains(rawPath, "://") {
		if tgt, ok := parseFilePreviewTarget(rawPath, projectRoot); ok {
			target = tgt
			canOpen = true
		}
		if rel := agentRelPath(projectRoot, rawPath); rel != "" {
			tooltip = rel
		}
	}
	return label, tooltip, target, canOpen
}

func (a *app) renderAgentUserBubbleBox(c *ui.Context, tones agentTones, p uiPalette, tx locales.Messages, sv *agentSessionView, blockID, projectRoot string, item *agentRenderItem, paneW float32) {
	dark := c.Theme().Dark
	bubbleBg := tones.UserBubbleBg
	bubbleBorder := p.Text.Alpha(0.08)
	shadowCol := ui.RGBA(0, 0, 0, 0.045)
	if dark {
		bubbleBorder = p.Text.Alpha(0.11)
		shadowCol = ui.RGBA(0, 0, 0, 0.16)
	} else if a.material == 0 {
		bubbleBg = ui.RGBA(255, 255, 255, 0.78)
	} else if p.SurfaceRaised.A > 0 {
		bubbleBg = p.SurfaceRaised
	}
	bubble := ui.Box(c.Key("user-msg-"+agentItemKey(item))).MaxWidthPercent(80).MaxWidth(a.agentUserBubbleMaxWidth(paneW)).
		MinWidth(0).Shrink(1).Padding(10, 16).Radius(16).
		Background(bubbleBg).Border(0.75, bubbleBorder).
		Shadow(0, 1, 3, 0, shadowCol)
	a.renderAgentUserMessageBody(c, bubble, tones, p, tx, sv, a.agentMessageLocation(blockID, projectRoot), item, false)
}

func (a *app) renderAgentUserMessageBody(c *ui.Context, body ui.Element, tones agentTones, p uiPalette, tx locales.Messages, sv *agentSessionView, location agentUserMessageLocation, item *agentRenderItem, sidebarPreview bool) {
	itemKey := agentItemKey(item)
	media, _ := agentNormalizeMediaAndAttachments(item.Media, item.Attachments)
	media = agentUserMediaWithoutMentionFiles(media, item.Mentions)
	trimmedText := strings.TrimSpace(item.Text)
	hideText := trimmedText == "" || (len(media) > 0 && trimmedText == agentOptimisticMediaLabel("", item.Media, item.Attachments))

	var imageItems []agentsvc.MediaInput
	var audioItems []agentsvc.MediaInput
	var fileItems []agentsvc.MediaInput
	for _, m := range media {
		switch m.Kind {
		case agentsvc.MediaKindLocalImage, agentsvc.MediaKindImage:
			imageItems = append(imageItems, m)
		case agentsvc.MediaKindLocalAudio, agentsvc.MediaKindAudio:
			audioItems = append(audioItems, m)
		default:
			fileItems = append(fileItems, m)
		}
	}

	var measureEl *ui.Element
	var recordOverflow func(float32)
	body.Children(func() {
		ui.Column(c).MinWidth(0).Gap(7).Children(func() {
			if item.Phase == "steer" || len(item.Skills) > 0 || len(item.Mentions) > 0 {
				ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
					if item.Phase == "steer" {
						ui.Box(c).Padding(2, 7).Radius(99).Background(p.Accent.Alpha(0.12)).Children(func() {
							ui.Text(c, tx.AgentSteeredBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
						})
					}
					for idx, sk := range item.Skills {
						ui.Box(c.Key("user-skill-"+itemKey+"-"+strconv.Itoa(idx))).
							Padding(2, 7).Radius(99).
							Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.28)).Children(func() {
							ui.Text(c, "$"+sk.Name).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
						})
					}
					for idx, mn := range item.Mentions {
						lbl, tip, tgt, canOpen := agentMentionChipDisplay(location.projectRoot, mn)
						if lbl == "" {
							continue
						}
						if canOpen {
							mBtn := ui.ButtonBase(c.Key("user-mention-"+itemKey+"-"+strconv.Itoa(idx))).
								Padding(2, 7).Radius(99).Center().
								Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(lbl)
							keepAgentPreviewControlInView(mBtn, sidebarPreview)
							if tip != "" {
								mBtn.Tooltip(tip)
							}
							if mBtn.Hovered() {
								mBtn.Background(p.Hover)
							}
							mBtn.Children(func() {
								ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
							})
							mBtn.OnClick(func() {
								tgt.ServerID = location.serverID
								a.openFilePreviewFromBlock(location.blockID, location.projectRoot, tgt)
								c.Services().Invalidate()
							})
						} else {
							chip := ui.Box(c.Key("user-mention-"+itemKey+"-"+strconv.Itoa(idx))).
								Padding(2, 7).Radius(99).
								Background(tones.CardBg).Border(0.5, tones.CardBorder)
							if tip != "" {
								chip.Tooltip(tip)
							}
							chip.Children(func() {
								ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
							})
						}
					}
				})
			}

			if len(imageItems) > 0 {
				ui.Row(c.Key("user-img-gallery-" + itemKey)).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					single := len(imageItems) == 1
					for idx, imgItem := range imageItems {
						m := imgItem
						src := agentMediaItemSource(m)
						label := agentMediaDisplayName(tx, m)
						thumb := a.agentLoadImageThumbForServer(location.serverID, src)
						hasThumb := thumb != nil && thumb.ok && thumb.src != nil
						canOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL) || hasThumb

						tileW, tileH := float32(116), float32(88)
						if single {
							tileW, tileH = 200, 140
							if thumb != nil && thumb.w > 0 && thumb.h > 0 {
								tw := float32(thumb.w)
								th := float32(thumb.h)
								scale := min(float32(220)/tw, float32(168)/th)
								if scale > 1 {
									scale = 1
								}
								tileW = max(96, tw*scale)
								tileH = max(72, th*scale)
							}
						}
						if sidebarPreview {
							tileW, tileH = 44, agentSidebarPreviewControlHeight
						}

						tile := ui.ButtonBase(c.Key("user-att-img-"+itemKey+"-"+strconv.Itoa(idx))).
							Size(tileW, tileH).MaxWidthPercent(100).MinWidth(0).Radius(10).Clip().Center().
							Background(tones.CardBg).Border(0.5, tones.CardBorder).
							Label(label).Disabled(!canOpen)
						keepAgentPreviewControlInView(tile, sidebarPreview)
						if canOpen {
							tile.Tooltip(tx.AgentPreviewFileTooltip(label))
							if tile.Pressed() {
								tile.Opacity(0.88)
							}
							tile.OnClick(func() {
								a.agentPreviewMediaAt(location, m, label)
							})
						}
						tile.Children(func() {
							if thumb != nil && thumb.src != nil {
								ui.Image(c, thumb.src).Fill().Fit(ui.Cover)
							} else if sidebarPreview {
								agentVisionIcon.standardView(c, tones.Secondary)
							} else {
								ui.Column(c).Fill().Center().Padding(8).Gap(4).Children(func() {
									agentVisionIcon.standardView(c, tones.Secondary)
									ui.Text(c, label).FontSize(10.5).TextColor(tones.Secondary).MaxWidth(tileW - 14).SingleLine().Ellipsis("…")
								})
							}
							if hasThumb && !sidebarPreview {
								if hint := a.agentProgress(tile, "img-open-hint-"+itemKey+"-"+strconv.Itoa(idx), tile.Hovered(), c); hint > 0.01 {
									ui.Box(c).Absolute().Right(6).Top(6).Size(22, 22).Radius(11).Center().
										Background(ui.RGBA(0, 0, 0, 0.42)).Opacity(hint).Children(func() {
										zoomIcon.standardView(c, ui.RGBA(255, 255, 255, 0.92))
									})
								}
							}
							if !sidebarPreview && m.Detail != "" && m.Detail != agentsvc.ImageDetailAuto {
								detailTxt := agentImageDetailShortLabel(tx, m.Detail)
								ui.Box(c).Absolute().Right(5).Bottom(5).Padding(1, 5).Radius(4).
									Background(p.SurfaceRaised.Alpha(0.90)).Border(0.5, p.Border).Children(func() {
									ui.Text(c, detailTxt).FontSize(9.5).FontWeight(500).TextColor(p.Text).SingleLine()
								})
							}
						})
					}
				})
			}

			if len(audioItems) > 0 {
				ui.Column(c.Key("user-audio-list-" + itemKey)).Gap(6).MinWidth(0).Children(func() {
					waveProfile := [12]float32{0.35, 0.72, 0.50, 0.94, 0.62, 0.85, 0.42, 0.90, 0.58, 0.78, 0.48, 0.36}
					for idx, audItem := range audioItems {
						m := audItem
						src := agentMediaItemSource(m)
						resolvedSrc := a.agentResolvedAudioSource(location.serverID, src)
						loadingRemote := a.agentRemoteAudioLoading(location.serverID, src)
						label := agentMediaDisplayName(tx, m)
						active, playing, pos, dur, _ := a.agentAudioPlaybackState(resolvedSrc)
						if dur <= 0 {
							dur = a.agentMediaDuration(m)
						}
						if dur <= 0 && resolvedSrc != "" && resolvedSrc != src {
							if meta := a.agentProbeAudioMeta(resolvedSrc); meta.Duration > 0 {
								dur = meta.Duration
							}
						}
						canPlay := src != "" && !loadingRemote
						canOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL) ||
							strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:audio/")

						player := ui.Row(c.Key("user-audio-pill-"+itemKey+"-"+strconv.Itoa(idx))).
							Width(260).MaxWidthPercent(100).Padding(7, 10).Radius(10).Gap(8).AlignItems(ui.Center).
							Background(tones.CardBg).Border(0.5, tones.CardBorder)
						playSize := float32(26)
						if sidebarPreview {
							player.Height(agentSidebarPreviewControlHeight).Padding(0, 6).Radius(6).Gap(5)
							playSize = 20
						}
						player.Children(func() {
							playIcon := agentPlayIcon
							playLbl := tx.AgentAudioPlay()
							if loadingRemote {
								playIcon = statusWorkingIcon
								playLbl = tx.FilePreviewLoading()
							} else if playing {
								playIcon = agentPauseIcon
								playLbl = tx.AgentAudioStop()
							}
							playBtn := ui.ButtonBase(c.Key("user-audio-play-"+itemKey+"-"+strconv.Itoa(idx))).
								Size(playSize, playSize).Radius(playSize / 2).Center().Shrink(0).
								Background(p.Accent).Label(playLbl).Tooltip(playLbl).Disabled(!canPlay)
							keepAgentPreviewControlInView(playBtn, sidebarPreview)
							if canPlay {
								if playBtn.Pressed() {
									playBtn.Background(p.Accent.Alpha(0.84))
								} else if playBtn.Hovered() {
									playBtn.Background(p.Accent.Alpha(0.92))
								}
								playBtn.OnClick(func() {
									a.agentToggleAudioPlaybackForServer(location.serverID, src)
								})
							}
							playBtn.Children(func() {
								playIcon.standardView(c, p.AccentOnSolid)
							})

							ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
									nameBtn := ui.ButtonBase(c.Key("user-audio-name-" + itemKey + "-" + strconv.Itoa(idx))).
										Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Start).Radius(4).
										Label(label).Disabled(!canOpen)
									keepAgentPreviewControlInView(nameBtn, sidebarPreview)
									if canOpen {
										nameBtn.Tooltip(tx.AgentPreviewFileTooltip(label))
										if nameBtn.Hovered() {
											nameBtn.Background(p.Hover)
										}
										nameBtn.OnClick(func() {
											a.agentPreviewMediaAt(location, m, label)
										})
									}
									nameBtn.Children(func() {
										ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
									})

									clockText := ""
									if active && dur > 0 {
										clockText = agentFormatAudioClock(pos) + " / " + agentFormatAudioClock(dur)
									} else if dur > 0 {
										clockText = agentFormatAudioClock(dur)
									} else if active {
										clockText = agentFormatAudioClock(pos)
									}
									if clockText != "" {
										ui.Text(c, clockText).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().Shrink(0)
									}
								})

								if sidebarPreview {
									return
								}
								var frac float32
								if active && dur > 0 {
									frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
								}
								waveBtn := ui.ButtonBase(c.Key("user-audio-wave-" + itemKey + "-" + strconv.Itoa(idx))).
									FillWidth().Height(12).Radius(3).Label(label).
									Tooltip(tx.AgentPreviewFileTooltip(label)).Disabled(!canOpen)
								keepAgentPreviewControlInView(waveBtn, sidebarPreview)
								if canOpen {
									waveBtn.OnClick(func() {
										a.agentPreviewMediaAt(location, m, label)
									})
								}
								waveBtn.Children(func() {
									ui.Box(c).Fill().Draw(func(pt *ui.Painter, r ui.Rect) {
										n := len(waveProfile)
										gap := float32(2.5)
										barW := (r.W - float32(n-1)*gap) / float32(n)
										if barW > 3.5 {
											barW = 3.5
										}
										if barW < 1.5 {
											barW = 1.5
										}
										midY := r.Y + r.H*0.5
										for b := range n {
											bx := r.X + float32(b)*(barW+gap)
											if bx+barW > r.X+r.W {
												break
											}
											bh := max(float32(3), waveProfile[b]*r.H)
											col := tones.CardBorder
											if active && float32(b)/float32(n) <= frac {
												col = p.Accent
											} else if !active {
												col = tones.Secondary.Alpha(0.38)
											}
											pt.Fill(ui.Rect{X: bx, Y: midY - bh*0.5, W: barW, H: bh}, col, barW*0.5)
										}
									})
								})
							})
						})
					}
				})
			}

			if len(fileItems) > 0 {
				ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					for idx, fItem := range fileItems {
						m := fItem
						src := agentMediaItemSource(m)
						displayName := agentMediaDisplayName(tx, m)
						canOpen := m.Path != "" || agentMediaIsHTTPURL(m.URL)
						chipBtn := ui.ButtonBase(c.Key("user-att-chip-"+itemKey+"-"+strconv.Itoa(idx))).
							Height(24).MaxWidthPercent(100).MinWidth(0).Padding(0, 8).Radius(6).Gap(5).AlignItems(ui.Center).
							Background(tones.CardBg).Border(0.5, tones.CardBorder).
							Label(displayName).Disabled(!canOpen)
						keepAgentPreviewControlInView(chipBtn, sidebarPreview)
						if canOpen {
							chipBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
							if chipBtn.Pressed() {
								chipBtn.Background(p.Pressed)
							} else if chipBtn.Hovered() {
								chipBtn.Background(p.Hover)
							}
							chipBtn.OnClick(func() {
								a.agentOpenMediaSource(location, m)
							})
						}
						chipBtn.Children(func() {
							agentComposerFileIcon(src).standardView(c, tones.Secondary).Shrink(0)
							ui.Text(c, displayName).FontSize(11).TextColor(tones.Secondary).MaxWidth(170).MinWidth(0).SingleLine().Ellipsis("…")
						})
					}
				})
			}

			if !hideText {
				if fb, ok := parseKongExtensionEventMessage(trimmedText); ok {
					badge, heading, summary := formatExtensionFeedbackBubble(fb, tx)
					fontSize := a.contentFontSize()
					lineHeight := a.proseLineHeight()
					if sidebarPreview {
						previewText := heading
						if summary != "" {
							previewText = heading + " · " + strings.Join(strings.Fields(summary), " ")
						}
						ui.Text(c, previewText).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text).SingleLine().Ellipsis("…")
						return
					}
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Padding(2, 6).Radius(5).Background(p.Accent.Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, badge).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
						})
						ui.Text(c, heading).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					})
					if summary != "" {
						ui.Text(c, summary).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text)
					}
					return
				}
				displayText := a.userBubbleDisplayText(item)
				if refs := collectAgentPromptReferences(displayText); len(refs) > 0 {
					a.renderAgentUserCitationBody(c, p, tones, tx, location.blockID, itemKey, displayText, refs, item, sidebarPreview)
					a.renderUserTranslationSubtext(c, tones, tx, item, sidebarPreview)
					return
				}
				fontSize := a.contentFontSize()
				lineHeight := a.proseLineHeight()
				if sv == nil {
					text := displayText
					if sidebarPreview {
						text = strings.Join(strings.Fields(text), " ")
					}
					prose := ui.Text(c, text).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text)
					if sidebarPreview {
						prose.SingleLine().Ellipsis("…")
					}
					a.renderUserTranslationSubtext(c, tones, tx, item, sidebarPreview)
					return
				}
				maxLines := agentUserBubbleMaxLines(fontSize, lineHeight)
				clampH := float32(maxLines) * fontSize * lineHeight
				expanded := sv.expandedUserMsgs[itemKey] || (item.ID != "" && sv.expandedUserMsgs[item.ID])
				candidate := agentUserMessageMeasureCandidate(displayText)
				measured := sv.userMsgMeasured[itemKey] || (item.ID != "" && sv.userMsgMeasured[item.ID])
				overflow := sv.userMsgOverflow[itemKey] || (item.ID != "" && sv.userMsgOverflow[item.ID])
				clamp := candidate && !expanded && (!measured || overflow)

				record := func(fullH float32) {
					over := fullH > clampH+0.5
					if sv.userMsgMeasured == nil {
						sv.userMsgMeasured = make(map[string]bool)
					}
					if sv.userMsgOverflow == nil {
						sv.userMsgOverflow = make(map[string]bool)
					}
					if !sv.userMsgMeasured[itemKey] || sv.userMsgOverflow[itemKey] != over {
						sv.userMsgMeasured[itemKey] = true
						sv.userMsgOverflow[itemKey] = over
						c.AnimationFrame()
					}
				}
				toggle := func(exp bool) {
					if sv.expandedUserMsgs == nil {
						sv.expandedUserMsgs = make(map[string]bool)
					}
					next := !exp
					sv.expandedUserMsgs[itemKey] = next
					if item.ID != "" && item.ID != itemKey {
						delete(sv.expandedUserMsgs, item.ID)
					}
				}

				recordOverflow = record
				if !clamp {
					full := ui.Text(c, displayText).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text)
					if candidate && !expanded {
						measureEl = &full
					}
					if expanded && measured && overflow {
						a.renderAgentUserMessageToggle(c, tones, p, tx, sv, item, true)
					}
				} else {
					// Invisible full copy, laid out at the same width, tells whether
					// MaxLines actually cuts anything. A resize re-measures it.
					hidden := ui.Text(c, displayText).FontSize(fontSize).LineHeight(lineHeight).
						Absolute().Left(0).Right(0).Top(0).Opacity(0).IgnoreInput(true).AccessHidden(true)
					measureEl = &hidden

					expandBtn := ui.ButtonBase(c.Key("user-msg-expand-" + itemKey)).FillWidth().MinWidth(0).
						Padding(0).Label(tx.AgentMessageShowMore())
					expandBtn.Children(func() {
						clamped := ui.Box(c.Key("user-msg-clamp-" + itemKey)).FillWidth().MinWidth(0)
						clamped.Children(func() {
							ui.Text(c, displayText).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text).
								MaxLines(maxLines).Ellipsis("​")
						})
					})
					expandBtn.OnClick(func() { toggle(false) })
					if measured && overflow {
						a.renderAgentUserMessageToggle(c, tones, p, tx, sv, item, false)
					}
				}
				a.renderUserTranslationSubtext(c, tones, tx, item, sidebarPreview)
			}
		})
	})
	if recordOverflow != nil && measureEl != nil {
		// Read LayoutBounds during build so offscreen turns (whose Draw callback
		// is clipped out and never runs) still record their overflow measurement
		// and become eligible for offscreen virtualization on the next frame.
		if h := measureEl.LayoutBounds().H; h > 0 {
			recordOverflow(h)
		}
		el := measureEl
		body.Draw(func(_ *ui.Painter, _ ui.Rect) {
			if h := el.LayoutBounds().H; h > 0 {
				recordOverflow(h)
			}
		})
	}
}

// agentUserMediaWithoutMentionFiles keeps a file referenced by @ visible only
// through its mention chip, rather than also rendering the derived file chip.
func agentUserMediaWithoutMentionFiles(media []agentsvc.MediaInput, mentions []agentsvc.MentionInput) []agentsvc.MediaInput {
	if len(media) == 0 || len(mentions) == 0 {
		return media
	}
	var out []agentsvc.MediaInput
	for i, m := range media {
		if m.Kind == agentsvc.MediaKindFile && agentMediaMatchesMention(m, mentions) {
			if out == nil {
				out = make([]agentsvc.MediaInput, i, len(media))
				copy(out, media[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, m)
		}
	}
	if out == nil {
		return media
	}
	return out
}

func agentMediaMatchesMention(media agentsvc.MediaInput, mentions []agentsvc.MentionInput) bool {
	mediaPath := strings.TrimSpace(media.Path)
	mediaName := strings.TrimSpace(media.Name)
	for _, mention := range mentions {
		mentionPath := strings.TrimSpace(mention.Path)
		if mediaPath != "" && mentionPath != "" {
			if mediaPath == mentionPath {
				return true
			}
			if !strings.Contains(mediaPath, "://") && !strings.Contains(mentionPath, "://") &&
				filepath.Clean(mediaPath) == filepath.Clean(mentionPath) {
				return true
			}
			continue
		}
		mentionName := strings.TrimSpace(mention.Name)
		if mediaName != "" && mediaName == mentionName {
			return true
		}
	}
	return false
}

// codexUserMessageMeasureCandidate reports whether a user message is long
// enough to measure for the 9em clamp. Short messages skip the extra layout;
// the threshold is low enough that narrow panes still get measured.
func agentUserMessageMeasureCandidate(text string) bool {
	if strings.Count(text, "\n") >= 2 {
		return true
	}
	return len([]rune(text)) > 80
}

func agentUserBubbleMaxLines(fontSize, lineHeight float32) int {
	if fontSize <= 0 || lineHeight <= 1 {
		return 5
	}
	return max(3, min(8, int((9*fontSize)/(fontSize*lineHeight))))
}

func (a *app) renderAgentUserMessageToggle(c *ui.Context, tones agentTones, p uiPalette, tx locales.Messages, sv *agentSessionView, item *agentRenderItem, expanded bool) {
	itemKey := agentItemKey(item)
	label := tx.AgentMessageShowMore()
	if expanded {
		label = tx.AgentMessageShowLess()
	}
	btnH := float32(20)
	if a.useTouchUI(c) {
		btnH = 38
	}
	btn := ui.ButtonBase(c.Key("user-msg-toggle-"+itemKey)).Height(btnH).Padding(0, 6).Radius(7).
		Gap(4).AlignItems(ui.Center).Justify(ui.Start).Label(label)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if touchHover(c, btn) {
		btn.Background(p.Hover)
	}
	applyTouchPressScale(c, btn, 0.96, a.agentMotionDisabled(c))
	btn.Children(func() {
		color := tones.Secondary
		if touchHover(c, btn) || btn.Pressed() {
			color = p.Text
		}
		ui.Text(c, label).FontSize(12).FontWeight(500).TextColor(color).SingleLine()
		rot := float32(90)
		if expanded {
			rot = -90
		}
		renderAgentDisclosureChevron(c, 12, 1, rot, color)
	})
	btn.OnClick(func() {
		a.touchHapticSelection(c)
		if sv == nil {
			return
		}
		if sv.expandedUserMsgs == nil {
			sv.expandedUserMsgs = make(map[string]bool)
		}
		sv.expandedUserMsgs[itemKey] = !expanded
		if item.ID != "" && item.ID != itemKey {
			delete(sv.expandedUserMsgs, item.ID)
		}
	})
}

func (a *app) renderAgentRunningActionCluster(
	c *ui.Context, p uiPalette, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, local *agentComposerSmartLocal,
	actionSize float32, hasContent, disableMotion bool, fireWithMode func(string, bool), onInterrupt func(),
) {
	showSendToQueue := hasContent && !pv.creatingSession
	defaultSteer := a.defaultFollowUpSteer()
	sendDraftWithMode := func(steerNow bool) {
		if pv.transBusy {
			return
		}
		text := pv.draft
		fireWithMode(text, steerNow)
	}
	primaryLabel := tx.AgentQueueButton()
	primaryTooltip := tx.AgentQueueTooltip()
	primaryIcon := agentQueueIcon
	if defaultSteer {
		primaryLabel = tx.AgentSteerButton()
		primaryTooltip = tx.AgentSteerTooltip()
		primaryIcon = agentSteerIcon
	}
	now := c.Now()
	if !local.initialized {
		local.initialized = true
		local.steerVisible = showSendToQueue
		local.steerAppearedAt = time.Time{}
	} else if showSendToQueue && !local.steerVisible {
		local.steerVisible = true
		local.steerAppearedAt = now
	} else if !showSendToQueue {
		local.steerVisible = false
		local.steerAppearedAt = time.Time{}
	}

	scale := float32(1)
	alpha := float32(1)
	if showSendToQueue && !disableMotion && !c.Instant() && !local.steerAppearedAt.IsZero() {
		raw := now.Sub(local.steerAppearedAt).Seconds() / 0.14
		if raw >= 0 && raw < 1 {
			u := pixelEaseOut(float32(raw))
			alpha = 0.72 + 0.28*u
			scale = 0.94 + 0.06*u
			c.AnimationFrame()
		}
	}
	sendPressedScale := float32(0)
	stopPressedScale := float32(0)
	if !disableMotion {
		sendPressedScale = scale * 0.94
		stopPressedScale = 0.96
	}
	if actionSize <= 0 {
		actionSize = workspaceControlSize(c, 30)
	}
	if a.useTouchUI(c) {
		clusterGap := float32(10)
		pillPadX := float32(13)
		if a.viewport.IsShort() && a.viewport.KeyboardOpen {
			clusterGap = 8
			pillPadX = 11
		}
		ui.Row(c.Key("composer-running-actions-" + blk.ID)).Gap(clusterGap).AlignItems(ui.Center).Shrink(0).Children(func() {
			stopBtn := ui.ButtonBase(c.Key("composer-stop-"+blk.ID)).
				Size(actionSize, actionSize).Radius(actionSize / 2).Center().Shrink(0).
				Label(tx.AgentStop()).Tooltip(tx.AgentStop())
			stopVisual := min(actionSize, float32(36))
			if stopBtn.Pressed() && stopPressedScale > 0 {
				stopBtn.Scale(stopPressedScale, stopPressedScale)
			}
			stopBtn.Children(func() {
				stopCircle := ui.Box(c).Size(stopVisual, stopVisual).Radius(stopVisual / 2).Center().
					Background(p.DangerContainer).Border(0.75, p.Danger.Alpha(0.32))
				if stopBtn.Pressed() {
					stopCircle.Background(p.Danger.Alpha(0.24))
				} else if stopBtn.Hovered() {
					stopCircle.Background(p.Danger.Alpha(0.18))
				}
				stopCircle.Children(func() {
					agentStopIcon.standardView(c, p.DangerOnContainer)
				})
			})
			stopBtn.OnClick(func() {
				a.touchHapticWarning(c)
				if onInterrupt != nil {
					onInterrupt()
				}
			})

			if showSendToQueue {
				// On touch, place the primary Queue/Steer pill at the far-right thumb slot
				// (where Send lives when idle) and label it explicitly so users know the
				// default follow-up behavior; long-pressing opens a single-shot Queue/Steer chooser.
				queueBtn := ui.ButtonBase(c.Key("composer-queue-send-"+blk.ID)).
					Height(actionSize).MinWidth(actionSize).Padding(0, pillPadX).Radius(actionSize / 2).
					Gap(5).Center().Shrink(0).
					Background(p.Accent).InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.28)).
					Opacity(alpha).
					Label(primaryLabel).Tooltip(primaryTooltip)
				if queueBtn.Pressed() {
					queueBtn.Background(p.Accent.Alpha(0.85))
					if sendPressedScale > 0 {
						queueBtn.Scale(sendPressedScale, sendPressedScale)
					}
				} else if touchHover(c, queueBtn) {
					queueBtn.Background(p.Accent.Alpha(0.92))
				} else if scale != 1 {
					queueBtn.Scale(scale, scale)
				}
				queueBtn.Children(func() {
					primaryIcon.standardView(c, p.AccentOnSolid).Shrink(0)
					ui.Text(c, primaryLabel).FontSize(13).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				})
				queueBtn.OnClick(func() {
					a.touchHapticMedium(c)
					sendDraftWithMode(defaultSteer)
				})
				a.attachAdaptiveContextMenuLazy(c, p, queueBtn, "composer-followup-mode-"+blk.ID, tx.AgentFollowUpMenuTitle(), func() []phoneActionSheetItem {
					queueItem := phoneActionSheetItem{
						label:    tx.AgentQueueButton(),
						subtitle: tx.AgentFollowUpQueueShortDesc(),
						icon:     &agentQueueIcon,
						checked:  !defaultSteer,
						run: func() {
							sendDraftWithMode(false)
						},
					}
					steerItem := phoneActionSheetItem{
						label:    tx.AgentFollowUpSteerNowAction(),
						subtitle: tx.AgentFollowUpSteerShortDesc(),
						icon:     &agentSteerIcon,
						checked:  defaultSteer,
						run: func() {
							sendDraftWithMode(true)
						},
					}
					if defaultSteer {
						return []phoneActionSheetItem{steerItem, queueItem}
					}
					return []phoneActionSheetItem{queueItem, steerItem}
				})
			}
		})
		return
	}
	actions := workbench.ComposerActions{
		ShowSend: showSendToQueue,
		Running:  true,
		OnSend: func() {
			sendDraftWithMode(defaultSteer)
		},
		OnStop: onInterrupt,
		Style: workbench.ComposerActionStyle{
			Size:   actionSize,
			Radius: actionSize / 2,

			SendBackground: p.Accent,
			SendPressed:    p.Accent.Alpha(0.85),
			SendHover:      p.Accent.Alpha(0.92),
			SendForeground: p.AccentOnSolid,
			SendInset:      true,
			SendLabel:      primaryLabel,
			SendTooltip:    primaryTooltip + agentComposerSubmitHint(c),
			SendIcon:       func(c *ui.Context, col ui.Color) { primaryIcon.standardView(c, col) },

			StopBackground: p.DangerContainer,
			StopBorder:     p.Danger,
			StopPressed:    p.Danger.Alpha(0.25),
			StopHover:      p.Danger.Alpha(0.18),
			StopForeground: p.DangerOnContainer,
			StopLabel:      tx.AgentStop(),
			StopTooltip:    tx.AgentStop() + " (Esc)",
			StopIcon:       func(c *ui.Context, col ui.Color) { agentStopIcon.standardView(c, col) },
		},
		SendScale:        scale,
		SendPressedScale: sendPressedScale,
		StopScale:        1,
		StopPressedScale: stopPressedScale,
		SendAlpha:        alpha,
	}
	actions.Render(c)
}

func formatAgentTokenCount(n int64) string {
	if n >= 1_000_000 {
		v := float64(n) / 1_000_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fM", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "M"
	}
	if n >= 1_000 {
		v := float64(n) / 1_000
		if v >= 100 || math.Abs(v-math.Round(v)) < 0.05 {
			return fmt.Sprintf("%.0fK", math.Round(v))
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "K"
	}
	return strconv.FormatInt(n, 10)
}

func buildAgentClockwiseCirclePath(cx, cy, r float32) *ui.Path {
	const k = 0.5522847498
	path := &ui.Path{}
	path.MoveTo(cx, cy-r)
	path.CubeTo(cx+r*k, cy-r, cx+r, cy-r*k, cx+r, cy)
	path.CubeTo(cx+r, cy+r*k, cx+r*k, cy+r, cx, cy+r)
	path.CubeTo(cx-r*k, cy+r, cx-r, cy+r*k, cx-r, cy)
	path.CubeTo(cx-r, cy-r*k, cx-r*k, cy-r, cx, cy-r)
	return path.Close()
}

func agentContextUsedTokens(tu *agentsvc.TokenUsageSnapshot) int64 {
	if tu == nil {
		return 0
	}
	if tu.LastTurnTotalTokens > 0 {
		return tu.LastTurnTotalTokens
	}
	if sum := tu.LastInputTokens + tu.LastOutputTokens; sum > 0 {
		return sum
	}
	return 0
}

type agentContextCategory struct {
	id    string
	label string
	val   int64
	color ui.Color
	glyph int
}

type agentContextArcSeg struct {
	start  float32
	end    float32
	active bool
}

func agentContextHasBreakdown(tu *agentsvc.TokenUsageSnapshot) bool {
	if tu == nil {
		return false
	}
	return tu.LastInputTokens > 0 || tu.LastCachedInputTokens > 0 || tu.LastOutputTokens > 0 || tu.LastReasoningOutputTokens > 0
}

func agentContextCategories(dark bool, p uiPalette, tx locales.Messages, tu *agentsvc.TokenUsageSnapshot, used int64) [4]agentContextCategory {
	def := uiColors(dark)
	pickCol := func(c, fallback ui.Color) ui.Color {
		if c.A > 0 {
			return c
		}
		return fallback
	}
	var cached, uncached, output, reasoning int64
	if agentContextHasBreakdown(tu) {
		rawIn := max(tu.LastInputTokens, 0)
		cached = min(max(tu.LastCachedInputTokens, 0), rawIn)
		uncached = max(rawIn-cached, 0)
		rawOut := max(tu.LastOutputTokens, 0)
		reasoning = min(max(tu.LastReasoningOutputTokens, 0), rawOut)
		output = max(rawOut-reasoning, 0)
		if accounted := cached + uncached + output + reasoning; used > accounted {
			uncached += used - accounted
		}
	}
	return [4]agentContextCategory{
		{id: "cached", label: tx.AgentContextCached(), val: cached, color: pickCol(p.Info, def.Info), glyph: 0},
		{id: "uncached", label: tx.AgentContextUncached(), val: uncached, color: pickCol(p.Accent, def.Accent), glyph: 1},
		{id: "output", label: tx.AgentContextOutput(), val: output, color: pickCol(p.Success, def.Success), glyph: 2},
		{id: "reasoning", label: tx.AgentContextReasoning(), val: reasoning, color: pickCol(p.PixelSecondary, def.PixelSecondary), glyph: 3},
	}
}

func computeAgentContextSegments(cats [4]agentContextCategory, used int64, occFrac float32) [4]agentContextArcSeg {
	var segs [4]agentContextArcSeg
	if used <= 0 || occFrac <= 0 {
		return segs
	}
	totalSpan := occFrac * 2 * math.Pi
	if totalSpan > 2*math.Pi {
		totalSpan = 2 * math.Pi
	}
	nActive := 0
	for i := range cats {
		if cats[i].val > 0 {
			nActive++
		}
	}
	if nActive == 0 {
		return segs
	}
	gaps := nActive - 1
	if occFrac >= 0.995 && nActive > 1 {
		gaps = nActive
	}
	gap := float32(0.032)
	if float32(gaps)*gap > totalSpan*0.35 {
		gap = totalSpan * 0.35 / float32(max(1, gaps))
	}
	avail := totalSpan - float32(gaps)*gap
	if avail <= 0 {
		return segs
	}
	minW := min(float32(0.075), avail/float32(nActive)*0.65)
	var widths [4]float32
	remAvail := avail
	remTokens := int64(0)
	for i := range cats {
		if cats[i].val > 0 {
			widths[i] = minW
			remAvail -= minW
			remTokens += cats[i].val
		}
	}
	if remAvail > 0 && remTokens > 0 {
		for i := range cats {
			if cats[i].val > 0 {
				widths[i] += remAvail * float32(float64(cats[i].val)/float64(remTokens))
			}
		}
	}
	cursor := float32(0)
	for i := range cats {
		if cats[i].val <= 0 {
			continue
		}
		segs[i] = agentContextArcSeg{
			start:  cursor,
			end:    cursor + widths[i],
			active: widths[i] > 0.002,
		}
		cursor += widths[i] + gap
	}
	return segs
}

func agentFormatWindowShare(val, limit int64) string {
	if val <= 0 || limit <= 0 {
		return "0%"
	}
	pct := int(math.Round(float64(val) / float64(limit) * 100))
	if pct == 0 {
		return "<1%"
	}
	if pct > 100 {
		pct = 100
	}
	return strconv.Itoa(pct) + "%"
}

func formatAgentCacheHitRate(cached, input int64) (string, bool) {
	if input <= 0 {
		return "", false
	}
	c := min(max(cached, 0), input)
	if c == 0 {
		return "0%", true
	}
	if c >= input {
		return "100%", true
	}
	pct := float64(c) / float64(input) * 100
	if pct < 1.0 {
		return "<1%", true
	}
	if pct >= 99.0 {
		v := min(pct, 99.9)
		return fmt.Sprintf("%.1f%%", v), true
	}
	return strconv.Itoa(int(math.Round(pct))) + "%", true
}

func agentContextCacheHitDisplay(tu *agentsvc.TokenUsageSnapshot) (text string, isCurrent bool, ok bool) {
	if tu == nil {
		return "—", false, false
	}
	if tu.LastInputTokens > 0 {
		s, has := formatAgentCacheHitRate(tu.LastCachedInputTokens, tu.LastInputTokens)
		if has {
			return s, true, true
		}
	}
	if tu.InputTokens > 0 {
		s, has := formatAgentCacheHitRate(tu.CachedInputTokens, tu.InputTokens)
		if has {
			return s, false, true
		}
	}
	return "—", false, false
}

func formatAgentTokensPerSec(tps float64) (string, bool) {
	if tps <= 0 || math.IsNaN(tps) || math.IsInf(tps, 0) {
		return "", false
	}
	if tps >= 100 {
		return strconv.Itoa(int(math.Round(tps))), true
	}
	return fmt.Sprintf("%.1f", tps), true
}

func buildAgentAnnularSectorPath(cx, cy, rIn, rOut, a0, a1 float32) *ui.Path {
	span := a1 - a0
	if span <= 0.001 {
		return &ui.Path{}
	}
	steps := max(4, int(math.Ceil(float64(span)/0.09)))
	path := &ui.Path{}
	for i := 0; i <= steps; i++ {
		ang := float64(a0 + span*float32(i)/float32(steps))
		x := cx + rOut*float32(math.Sin(ang))
		y := cy - rOut*float32(math.Cos(ang))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	for i := steps; i >= 0; i-- {
		ang := float64(a0 + span*float32(i)/float32(steps))
		x := cx + rIn*float32(math.Sin(ang))
		y := cy - rIn*float32(math.Cos(ang))
		path.LineTo(x, y)
	}
	return path.Close()
}

func agentHitTestDonutSegment(px, py, size, rIn, rOut float32, segs [4]agentContextArcSeg) int {
	dx := px - size*0.5
	dy := py - size*0.5
	dist := float32(math.Hypot(float64(dx), float64(dy)))
	if dist < rIn-4.5 || dist > rOut+5.5 {
		return -1
	}
	ang := float32(math.Atan2(float64(dx), float64(-dy)))
	if ang < 0 {
		ang += 2 * math.Pi
	}
	for i, s := range segs {
		if s.active && ang >= s.start && ang <= s.end {
			return i
		}
	}
	bestIdx := -1
	bestDist := float32(0.035)
	for i, s := range segs {
		if !s.active {
			continue
		}
		var edgeDist float32
		if ang < s.start {
			edgeDist = s.start - ang
		} else if ang > s.end {
			edgeDist = ang - s.end
		}
		if edgeDist < bestDist {
			bestDist = edgeDist
			bestIdx = i
		}
	}
	return bestIdx
}

func agentSegsFromAnim(animSegs [4][2]float32) [4]agentContextArcSeg {
	var out [4]agentContextArcSeg
	for i, p := range animSegs {
		out[i] = agentContextArcSeg{
			start:  p[0],
			end:    p[1],
			active: p[1]-p[0] > 0.004,
		}
	}
	return out
}

func agentSegmentRadii(rIn, rOut, lift, w float32, hasHover bool) (float32, float32) {
	segIn := rIn - 0.8*lift
	segOut := rOut + 2.6*lift
	if hasHover && lift < 0.05 {
		dim := min(max((1.0-w)/0.70, 0), 1)
		segOut -= 0.55 * dim
	}
	return segIn, segOut
}

func drawAgentStippledDonut(
	pt *ui.Painter, r ui.Rect, dark bool, p uiPalette, tones agentTones,
	cats [4]agentContextCategory, animSegs [4][2]float32, weights, lifts [4]float32,
	hoveredIdx int, sweepProgress float32, fallbackFrac float32, fallbackCol ui.Color,
) {
	cx := r.X + r.W*0.5
	cy := r.Y + r.H*0.5
	const rIn = float32(37.0)
	const rOut = float32(58.5)

	// Recessed 360-degree annular well with crisp inner and outer guide rims.
	wellFill := ui.RGBA(0, 0, 0, 0.28)
	innerRim := ui.RGBA(255, 255, 255, 0.09)
	outerRim := ui.RGBA(255, 255, 255, 0.13)
	if !dark {
		wellFill = tones.Rail.Alpha(0.24)
		innerRim = p.Text.Alpha(0.11)
		outerRim = p.Text.Alpha(0.13)
	}
	pt.FillPath(buildAgentAnnularSectorPath(cx, cy, rIn, rOut, 0, 2*math.Pi), wellFill)
	pt.StrokePath((&ui.Path{}).Circle(cx, cy, rIn), 0.85, innerRim)
	pt.StrokePath((&ui.Path{}).Circle(cx, cy, rOut), 0.85, outerRim)

	segs := agentSegsFromAnim(animSegs)
	var maxActiveEnd float32
	for _, s := range segs {
		if s.active && s.end > maxActiveEnd {
			maxActiveEnd = s.end
		}
	}
	// When a provider reports total occupancy without category breakdown, render a single
	// neutral occupancy arc so the donut reflects usage without mislabeling it as uncached.
	useFallbackArc := maxActiveEnd <= 0.004 && fallbackFrac > 0.002
	var fallbackEnd float32
	if useFallbackArc {
		fallbackEnd = min(fallbackFrac, 1.0) * 2 * math.Pi
		maxActiveEnd = fallbackEnd
		fillAlpha := float32(0.085)
		if !dark {
			fillAlpha = 0.125
		}
		pt.FillPath(buildAgentAnnularSectorPath(cx, cy, rIn, rOut, 0, fallbackEnd), fallbackCol.Alpha(fillAlpha))
	}

	// Wedge ambient tint bed and subtle outward glow behind the lifted active slice.
	for i, s := range segs {
		if !s.active {
			continue
		}
		w := weights[i]
		lift := lifts[i]
		segIn, segOut := agentSegmentRadii(rIn, rOut, lift, w, hoveredIdx >= 0)
		fillAlpha := float32(0.085)
		if !dark {
			fillAlpha = 0.125
		}
		if lift > 0.02 {
			fillAlpha += 0.085 * lift
			haloPath := buildAgentAnnularSectorPath(cx, cy, max(segIn-1.0, rIn-2.0), segOut+1.4, s.start, s.end)
			pt.StrokePath(haloPath, 3.0, cats[i].color.Alpha(0.18*lift))
		}
		pt.FillPath(buildAgentAnnularSectorPath(cx, cy, segIn, segOut, s.start, s.end), cats[i].color.Alpha(min(fillAlpha*w, 0.30)))
	}

	// Fine pixel-matrix lattice inside active wedges plus structured architectural free-arc micro-dots.
	const pitch = float32(2.45)
	const halfCells = 25
	baseDotMin, baseDotSpan := float32(0.36), float32(0.58)
	freeAlpha := float32(0.24)
	if !dark {
		baseDotMin, baseDotSpan = 0.54, 0.44
		freeAlpha = 0.22
	}
	sweepingWave := sweepProgress > 0.02 && sweepProgress < 0.99 && maxActiveEnd > 0.05
	for iy := -halfCells; iy <= halfCells; iy++ {
		dy := float32(iy) * pitch
		py := cy + dy
		for ix := -halfCells; ix <= halfCells; ix++ {
			dx := float32(ix) * pitch
			dist := float32(math.Hypot(float64(dx), float64(dy)))
			if dist < rIn+0.5 || dist > rOut+3.2 {
				continue
			}
			ang := float32(math.Atan2(float64(dx), float64(-dy)))
			if ang < 0 {
				ang += 2 * math.Pi
			}
			h := uint32(ix*73856093) ^ uint32(iy*19349663) ^ 0x9e3779b9
			jitter := float32(h&255) / 255.0

			hitIdx := -1
			var hitIn, hitOut float32
			for i, s := range segs {
				if !s.active || ang < s.start+0.008 || ang > s.end-0.008 {
					continue
				}
				segIn, segOut := agentSegmentRadii(rIn, rOut, lifts[i], weights[i], hoveredIdx >= 0)
				if dist >= segIn+1.4 && dist <= segOut-1.4 {
					hitIdx = i
					hitIn = segIn
					hitOut = segOut
					break
				}
			}
			px := cx + dx
			if hitIdx >= 0 {
				lift := lifts[hitIdx]
				threshold := uint32(10)
				if hoveredIdx == hitIdx || lift > 0.35 {
					threshold = 12
				}
				if (h % 12) >= threshold {
					continue
				}
				uRad := float32(0.5)
				if span := hitOut - hitIn; span > 1 {
					uRad = min(max((dist-hitIn)/span, 0), 1)
				}
				rimBoost := float32(1.0) + 0.30*(1.0-float32(math.Sin(float64(uRad)*math.Pi)))
				frontierBoost := float32(0)
				if sweepingWave && ang <= maxActiveEnd && (maxActiveEnd-ang) < 0.28 {
					frontierBoost = (1.0 - (maxActiveEnd-ang)/0.28) * 0.42
				}
				w := weights[hitIdx]
				alpha := (baseDotMin + baseDotSpan*jitter) * rimBoost * (1.0 + frontierBoost) * min(max(w, 0.24), 1.38)
				sz := float32(1.32) + 0.46*jitter + 0.22*lift + 0.24*frontierBoost
				pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, cats[hitIdx].color.Alpha(min(alpha, 1.0)), 0.45)
			} else if useFallbackArc && ang >= 0.008 && ang <= fallbackEnd-0.008 && dist >= rIn+1.4 && dist <= rOut-1.4 {
				if (h % 12) >= 10 {
					continue
				}
				uRad := min(max((dist-rIn)/(rOut-rIn), 0), 1)
				rimBoost := float32(1.0) + 0.30*(1.0-float32(math.Sin(float64(uRad)*math.Pi)))
				alpha := (baseDotMin + baseDotSpan*jitter) * rimBoost
				sz := float32(1.32) + 0.46*jitter
				pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, fallbackCol.Alpha(min(alpha, 1.0)), 0.45)
			} else if dist >= rIn+1.6 && dist <= rOut-1.6 && ang > maxActiveEnd+0.022 {
				if (h % 7) < 2 {
					sz := float32(1.05)
					pt.Fill(ui.Rect{X: px - sz*0.5, Y: py - sz*0.5, W: sz, H: sz}, tones.Tertiary.Alpha(freeAlpha*(0.62+0.38*jitter)), 0.4)
				}
			}
		}
	}

	if useFallbackArc {
		strokeAlpha := float32(0.58)
		if !dark {
			strokeAlpha = 0.66
		}
		pt.StrokePath(buildAgentAnnularSectorPath(cx, cy, rIn, rOut, 0, fallbackEnd), 0.95, fallbackCol.Alpha(strokeAlpha))
	}

	// Crisp perimeter contours on top of the pixel lattice; lifted slice steps forward in width and opacity.
	for i, s := range segs {
		if !s.active {
			continue
		}
		w := weights[i]
		lift := lifts[i]
		segIn, segOut := agentSegmentRadii(rIn, rOut, lift, w, hoveredIdx >= 0)
		strokeW := float32(0.95) + 0.60*lift
		alpha := float32(0.58)
		if !dark {
			alpha = 0.66
		}
		if lift > 0.02 || hoveredIdx == i {
			alpha = alpha + (0.98-alpha)*max(lift, 0.3)
		} else if hoveredIdx >= 0 {
			alpha *= max(w, 0.26)
		}
		pt.StrokePath(buildAgentAnnularSectorPath(cx, cy, segIn, segOut, s.start, s.end), strokeW, cats[i].color.Alpha(min(alpha, 0.98)))
	}
}

func drawAgentContextCategoryGlyph(pt *ui.Painter, r ui.Rect, glyph int, col ui.Color) {
	switch glyph {
	case 0: // Cached: 2x2 pixel memory chip blocks
		pt.Fill(ui.Rect{X: r.X + 1.0, Y: r.Y + 1.0, W: 3.1, H: 3.1}, col, 0.65)
		pt.Fill(ui.Rect{X: r.X + 4.9, Y: r.Y + 1.0, W: 3.1, H: 3.1}, col.Alpha(0.65), 0.65)
		pt.Fill(ui.Rect{X: r.X + 1.0, Y: r.Y + 4.9, W: 3.1, H: 3.1}, col.Alpha(0.65), 0.65)
		pt.Fill(ui.Rect{X: r.X + 4.9, Y: r.Y + 4.9, W: 3.1, H: 3.1}, col, 0.65)
	case 1: // Uncached: forward chevron arrow
		pt.Fill(ui.Rect{X: r.X + 1.2, Y: r.Y + 1.2, W: 2.0, H: 2.0}, col.Alpha(0.86), 0.45)
		pt.Fill(ui.Rect{X: r.X + 3.4, Y: r.Y + 2.5, W: 2.0, H: 2.0}, col, 0.45)
		pt.Fill(ui.Rect{X: r.X + 5.6, Y: r.Y + 3.5, W: 2.0, H: 2.0}, col, 0.45)
		pt.Fill(ui.Rect{X: r.X + 3.4, Y: r.Y + 4.5, W: 2.0, H: 2.0}, col, 0.45)
		pt.Fill(ui.Rect{X: r.X + 1.2, Y: r.Y + 5.8, W: 2.0, H: 2.0}, col.Alpha(0.86), 0.45)
	case 2: // Output: ascending 3-bar pixel equalizer
		pt.Fill(ui.Rect{X: r.X + 0.9, Y: r.Y + 4.7, W: 1.9, H: 3.3}, col.Alpha(0.72), 0.5)
		pt.Fill(ui.Rect{X: r.X + 3.5, Y: r.Y + 2.9, W: 1.9, H: 5.1}, col.Alpha(0.88), 0.5)
		pt.Fill(ui.Rect{X: r.X + 6.1, Y: r.Y + 1.0, W: 1.9, H: 7.0}, col, 0.5)
	default: // Reasoning: 3-point diamond sparkle constellation
		pt.Fill(ui.Rect{X: r.X + 3.5, Y: r.Y + 0.9, W: 2.0, H: 2.0}, col, 0.55)
		pt.Fill(ui.Rect{X: r.X + 1.0, Y: r.Y + 3.6, W: 2.0, H: 2.0}, col.Alpha(0.78), 0.55)
		pt.Fill(ui.Rect{X: r.X + 6.0, Y: r.Y + 3.6, W: 2.0, H: 2.0}, col.Alpha(0.78), 0.55)
		pt.Fill(ui.Rect{X: r.X + 3.5, Y: r.Y + 6.2, W: 2.0, H: 2.0}, col, 0.55)
	}
}

func (a *app) renderAgentContextRingControl(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sv *agentSessionView, disableMotion bool,
) {
	if sv == nil || sv.tokenUsage == nil || (sv.tokenUsage.TotalTokens <= 0 && agentContextUsedTokens(sv.tokenUsage) <= 0) {
		if pv != nil && pv.contextPopoverOpen {
			pv.contextPopoverOpen = false
		}
		return
	}

	tu := sv.tokenUsage
	used := agentContextUsedTokens(tu)
	var limit int64
	if tu.ModelContextWindow != nil && *tu.ModelContextWindow > 0 {
		limit = *tu.ModelContextWindow
	}

	frac := float32(0)
	if used > 0 {
		frac = 0.35
	}
	pct := 0
	ringCol := p.Accent
	tooltip := tx.AgentContextTokensOnly(formatAgentTokenCount(used))
	if limit > 0 {
		rawFrac := float64(used) / float64(limit)
		if rawFrac < 0 {
			rawFrac = 0
		} else if rawFrac > 1 {
			rawFrac = 1
		}
		frac = float32(rawFrac)
		pct = min(max(int(math.Round(rawFrac*100)), 0), 100)
		switch {
		case pct >= 90:
			ringCol = p.Danger
		case pct >= 75:
			ringCol = p.Warning
		default:
			ringCol = p.Accent
		}
		tooltip = tx.AgentContextUsedPct(pct)
	}

	surf := a.agentSurfaces(t, p)
	cardBg := surf.PopoverBg
	cardBorder := surf.PopoverBorder
	if t.Dark {
		if p.Canvas == ui.Hex("#191919") {
			cardBg = ui.Hex("#1c1d22")
		} else {
			cardBg = ui.Hex("#171a24")
		}
		cardBorder = ui.RGBA(255, 255, 255, 0.13)
	} else {
		cardBg = p.Canvas.Mix(ui.Hex("#ffffff"), 0.92)
		cardBorder = p.Text.Alpha(0.11)
	}
	cardBg.A = 255

	ctxBtn := ui.ButtonBase(c.Key("composer-context-"+blk.ID)).
		Height(a.composerMetaControlHeight(c)).MinWidth(workspaceControlSize(c, 0)).Padding(0, 7).Radius(6).Gap(5).AlignItems(ui.Center).Shrink(0).
		Label(tx.AgentContextTitle() + " " + tooltip).Tooltip(tooltip).
		AccessSelected(pv.contextPopoverOpen)

	loc := ui.Local(ctxBtn, "ctx-popover-anim", func() agentContextPopoverLocal {
		return agentContextPopoverLocal{hoveredIdx: -1, weights: [4]float32{1, 1, 1, 1}}
	})
	if loc.lastSessionID != blk.SessionID {
		loc.lastSessionID = blk.SessionID
		loc.selectedModel = ""
	}
	if !pv.contextPopoverOpen {
		loc.openedAt = time.Time{}
		loc.initialized = false
		loc.hoveredIdx = -1
		loc.weights = [4]float32{1, 1, 1, 1}
		loc.lifts = [4]float32{}
		loc.pillAlpha = 0
		loc.sweepStartedAt = time.Time{}
		loc.lastTick = time.Time{}
	}

	effEngine := a.effectivePaneEngine(blk, pv)

	if ctxBtn.Pressed() {
		ctxBtn.Background(p.Pressed)
		if !disableMotion {
			ctxBtn.Scale(0.96, 0.96)
		}
	} else if pv.contextPopoverOpen {
		ctxBtn.Background(surf.RowSelected)
	} else if ctxBtn.Hovered() {
		ctxBtn.Background(surf.RowHover)
	}

	ctxBtn.Children(func() {
		ringBox := ui.Box(c).Size(14, 14).Center().Shrink(0)
		if pct >= 75 {
			ringBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				drawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.68, ringCol, mapBoolFloat(t.Dark, 0.32, 0.22))
			})
		}
		ringBox.Children(func() {
			renderPixelProgressRing(c, "composer-ctx-ring-"+blk.ID, 14, frac*100, ringCol, disableMotion)
		})
		if limit > 0 {
			pctCol := tones.Secondary
			if pct >= 75 {
				pctCol = ringCol
			}
			ui.Text(c, strconv.Itoa(pct)+"%").FontSize(11.5).FontFeatures("tnum").TextColor(pctCol).SingleLine()
		}
	})
	ctxBtn.OnClick(func() {
		a.touchHapticSelection(c)
		pv.contextPopoverOpen = !pv.contextPopoverOpen
		if pv.contextPopoverOpen && !disableMotion && !c.Instant() {
			loc.openedAt = c.Now()
		} else {
			loc.openedAt = time.Time{}
		}
		if pv.contextPopoverOpen && supportsWireInspector(effEngine) && blk.SessionID != "" {
			a.fetchCodexWireTrace(blk.SessionID, false)
		}
	})

	phonePopoverOrSheet(c, "context-ring-sheet-"+blk.ID, ctxBtn, &pv.contextPopoverOpen, tx.AgentContextTitle(),
		cardBg, cardBorder, func() { pv.composerFocused = false }, func(panel ui.Element, sheet bool) {
			c.OnWindowShortcut(0, ui.KeyEscape, func() {
				pv.contextPopoverOpen = false
			})
			now := c.Now()
			snapNow := disableMotion || c.Instant()

			if !sheet {
				shadowCol := ui.RGBA(0, 0, 0, 0.16)
				if t.Dark {
					shadowCol = ui.RGBA(0, 0, 0, 0.34)
				}

				panel.Column().
					Width(404).MaxWidthPercent(94).
					Margin(0, 0, 6, 0).Radius(16).Clip().
					Background(cardBg).Border(1, cardBorder).
					Shadow(0, 12, 34, 0, shadowCol).AttachEdgeMargin(10).
					AttachTo(ctxBtn, ui.AnchorTopEnd, ui.AnchorBottomEnd).
					Label(tx.AgentContextTitle())

				// Subtle instrument surface depth gradient and 1px top specular bevel rim.
				panel.Draw(func(pt *ui.Painter, r ui.Rect) {
					if t.Dark {
						pt.FillGradient(r, ui.LinearGradient{
							Angle: 180,
							Stops: []ui.GradientStop{
								{Color: ui.RGBA(255, 255, 255, 0.04), At: 0},
								{Color: ui.RGBA(0, 0, 0, 0.05), At: 1},
							},
						}, 16)
						pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.16), 0.45)
					} else {
						pt.FillGradient(r, ui.LinearGradient{
							Angle: 180,
							Stops: []ui.GradientStop{
								{Color: ui.RGBA(255, 255, 255, 0.42), At: 0},
								{Color: ui.RGBA(0, 0, 0, 0.02), At: 1},
							},
						}, 16)
						pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.90), 0.45)
					}
				})
			}

			hasBreakdown := agentContextHasBreakdown(tu)
			cats := agentContextCategories(t.Dark, p, tx, tu, used)
			targetSegs := computeAgentContextSegments(cats, used, frac)

			if !loc.initialized {
				loc.initialized = true
				loc.hoveredIdx = -1
				loc.weights = [4]float32{1, 1, 1, 1}
				loc.lifts = [4]float32{}
				loc.pillY = 0
				loc.pillAlpha = 0
				loc.lastTargetUsed = used
				loc.lastTargetFrac = frac
				loc.lastTick = now
				if snapNow {
					loc.animFrac = frac
					loc.animUsed = float64(used)
					for i := range targetSegs {
						loc.animSegs[i] = [2]float32{targetSegs[i].start, targetSegs[i].end}
					}
					loc.sweepStartedAt = time.Time{}
				} else {
					loc.sweepFromFrac = 0
					loc.sweepFromUsed = 0
					loc.sweepFromSegs = [4][2]float32{}
					loc.animFrac = 0
					loc.animUsed = 0
					loc.animSegs = [4][2]float32{}
					loc.sweepStartedAt = now
					loc.sweepDur = 0.26
				}
			} else if used != loc.lastTargetUsed || math.Abs(float64(frac-loc.lastTargetFrac)) > 0.002 {
				loc.lastTargetUsed = used
				loc.lastTargetFrac = frac
				if snapNow {
					loc.animFrac = frac
					loc.animUsed = float64(used)
					for i := range targetSegs {
						loc.animSegs[i] = [2]float32{targetSegs[i].start, targetSegs[i].end}
					}
					loc.sweepStartedAt = time.Time{}
				} else {
					loc.sweepFromFrac = loc.animFrac
					loc.sweepFromUsed = loc.animUsed
					loc.sweepFromSegs = loc.animSegs
					loc.sweepStartedAt = now
					loc.sweepDur = 0.24
				}
			}

			needAnimFrame := false
			sweepProgress := float32(1)
			if snapNow || loc.sweepStartedAt.IsZero() {
				loc.animFrac = frac
				loc.animUsed = float64(used)
				for i := range targetSegs {
					loc.animSegs[i] = [2]float32{targetSegs[i].start, targetSegs[i].end}
				}
				loc.sweepStartedAt = time.Time{}
			} else {
				dur := loc.sweepDur
				if dur <= 0 {
					dur = 0.26
				}
				raw := now.Sub(loc.sweepStartedAt).Seconds() / dur
				if raw < 0 {
					raw = 0
				}
				if raw >= 0.9999 {
					loc.animFrac = frac
					loc.animUsed = float64(used)
					for i := range targetSegs {
						loc.animSegs[i] = [2]float32{targetSegs[i].start, targetSegs[i].end}
					}
					loc.sweepStartedAt = time.Time{}
				} else {
					inv := 1.0 - raw
					u := float32(1.0 - inv*inv*inv*inv)
					sweepProgress = u
					loc.animFrac = loc.sweepFromFrac + (frac-loc.sweepFromFrac)*u
					loc.animUsed = loc.sweepFromUsed + (float64(used)-loc.sweepFromUsed)*float64(u)
					for i := range targetSegs {
						loc.animSegs[i][0] = loc.sweepFromSegs[i][0] + (targetSegs[i].start-loc.sweepFromSegs[i][0])*u
						loc.animSegs[i][1] = loc.sweepFromSegs[i][1] + (targetSegs[i].end-loc.sweepFromSegs[i][1])*u
					}
					needAnimFrame = true
				}
			}

			// Resolve hover from committed bounds BEFORE building right-column inspector so text & donut spotlight update together on frame 1.
			px, py, pOver := panel.PointerPosition()
			_ = panel.Hovered()
			panelRect := panel.LayoutBounds()
			detectedHover := -1
			if (hasBreakdown || used == 0) && pOver && panelRect.W > 0 {
				wx := panelRect.X + px
				wy := panelRect.Y + py
				for i := range cats {
					if rr := loc.rowHandles[i].Bounds(c); rr.W > 0 && wx >= rr.X && wx < rr.X+rr.W && wy >= rr.Y && wy < rr.Y+rr.H {
						detectedHover = i
						break
					}
				}
				if detectedHover < 0 {
					if dr := loc.donutHandle.Bounds(c); dr.W > 0 && wx >= dr.X && wx < dr.X+dr.W && wy >= dr.Y && wy < dr.Y+dr.H {
						detectedHover = agentHitTestDonutSegment(wx-dr.X, wy-dr.Y, dr.W, 37.0, 58.5, agentSegsFromAnim(loc.animSegs))
					}
				}
			}

			dt := float64(0)
			if !loc.lastTick.IsZero() {
				dt = now.Sub(loc.lastTick).Seconds()
				if dt < 0 {
					dt = 0
				}
			}
			loc.lastTick = now
			prevHover := loc.hoveredIdx
			loc.hoveredIdx = detectedHover

			hoverAlpha := float32(1)
			liftAlpha := float32(1)
			pillGlideAlpha := float32(1)
			if !snapNow && dt < 0.35 {
				if dt == 0 {
					hoverAlpha = 0
					liftAlpha = 0
					pillGlideAlpha = 0
				} else {
					hoverAlpha = float32(1 - math.Exp(-dt/0.036))
					liftAlpha = float32(1 - math.Exp(-dt/0.034))
					pillGlideAlpha = float32(1 - math.Exp(-dt/0.030))
				}
			}
			for i := range cats {
				targetW := float32(1.0)
				targetLift := float32(0.0)
				if detectedHover >= 0 {
					if detectedHover == i {
						targetW = 1.35
						targetLift = 1.0
					} else {
						targetW = 0.28
					}
				}
				if snapNow || dt >= 0.35 {
					loc.weights[i] = targetW
					loc.lifts[i] = targetLift
				} else {
					if hoverAlpha > 0 {
						loc.weights[i] += (targetW - loc.weights[i]) * hoverAlpha
					}
					if math.Abs(float64(targetW-loc.weights[i])) < 0.008 {
						loc.weights[i] = targetW
					} else {
						needAnimFrame = true
					}
					if liftAlpha > 0 {
						loc.lifts[i] += (targetLift - loc.lifts[i]) * liftAlpha
					}
					if math.Abs(float64(targetLift-loc.lifts[i])) < 0.008 {
						loc.lifts[i] = targetLift
					} else {
						needAnimFrame = true
					}
				}
			}

			// Update shared gliding legend row pill position, color, and opacity.
			targetPillAlpha := float32(0)
			if detectedHover >= 0 {
				targetPillAlpha = 1
				targetCol := cats[detectedHover].color
				targetPillY := float32(detectedHover) * 29
				rowsBounds := loc.rowsColHandle.Bounds(c)
				rowBounds := loc.rowHandles[detectedHover].Bounds(c)
				if rowsBounds.W > 0 && rowBounds.W > 0 {
					targetPillY = rowBounds.Y - rowsBounds.Y
				}
				if loc.pillAlpha < 0.02 || snapNow || dt >= 0.35 {
					loc.pillY = targetPillY
					loc.pillColor = targetCol
				} else if pillGlideAlpha > 0 {
					loc.pillY += (targetPillY - loc.pillY) * pillGlideAlpha
					loc.pillColor = loc.pillColor.Mix(targetCol, pillGlideAlpha)
				}
				if !snapNow && dt < 0.35 {
					if math.Abs(float64(targetPillY-loc.pillY)) < 0.25 {
						loc.pillY = targetPillY
						loc.pillColor = targetCol
					} else {
						needAnimFrame = true
					}
				}
			}
			if snapNow || dt >= 0.35 {
				loc.pillAlpha = targetPillAlpha
			} else {
				if pillGlideAlpha > 0 {
					loc.pillAlpha += (targetPillAlpha - loc.pillAlpha) * pillGlideAlpha
				}
				if math.Abs(float64(targetPillAlpha-loc.pillAlpha)) < 0.01 {
					loc.pillAlpha = targetPillAlpha
				} else {
					needAnimFrame = true
				}
			}

			if !snapNow && detectedHover != prevHover {
				for i := range cats {
					targetW := float32(1.0)
					targetLift := float32(0.0)
					if detectedHover >= 0 {
						if detectedHover == i {
							targetW = 1.35
							targetLift = 1.0
						} else {
							targetW = 0.28
						}
					}
					if math.Abs(float64(targetW-loc.weights[i])) >= 0.008 || math.Abs(float64(targetLift-loc.lifts[i])) >= 0.008 {
						needAnimFrame = true
						break
					}
				}
				if math.Abs(float64(targetPillAlpha-loc.pillAlpha)) >= 0.01 {
					needAnimFrame = true
				}
			}
			if needAnimFrame {
				c.AnimationFrame()
			}

			// Two-column main body
			bodyPadTop, bodyPadX, bodyPadBot := float32(16), float32(16), float32(10)
			if sheet {
				bodyPadTop, bodyPadX, bodyPadBot = 4, 2, 6
			}
			ui.Row(c).FillWidth().Padding(bodyPadTop, bodyPadX, bodyPadBot, bodyPadX).Gap(14).AlignItems(ui.Center).Children(func() {
				// Left column: 132x132 stippled donut with synchronized tabular hero readout.
				donutBox := ui.Box(c.Key("composer-ctx-donut-"+blk.ID)).Bind(&loc.donutHandle).Size(132, 132).Shrink(0)
				_, _, _ = donutBox.PointerPosition()
				donutBox.Draw(func(pt *ui.Painter, r ui.Rect) {
					drawAgentStippledDonut(pt, r, t.Dark, p, tones, cats, loc.animSegs, loc.weights, loc.lifts, detectedHover, sweepProgress, loc.animFrac, ringCol)
				})
				donutBox.Center().Children(func() {
					dispUsed := int64(math.Round(loc.animUsed))
					centerPct := min(max(int(math.Round(float64(loc.animFrac)*100)), 0), 100)
					heroCenter := formatAgentTokenCount(dispUsed)
					if limit > 0 {
						heroCenter = strconv.Itoa(centerPct) + "%"
					}
					ui.Column(c).AlignItems(ui.Center).Gap(1).Children(func() {
						ui.Text(c, heroCenter).FontSize(22).FontWeight(700).FontFeatures("tnum").TextColor(p.Text).SingleLine()
						ui.Text(c, tx.AgentContextUsedShort()).FontSize(10.5).TextColor(tones.Tertiary).SingleLine()
					})
				})

				// Right column: title, rolling hero usage, live inspector, and 4 interactive category rows.
				ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
					ui.Text(c, tx.AgentContextTitle()).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine()

					dispUsed := int64(math.Round(loc.animUsed))
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, formatAgentTokenCount(dispUsed)).FontSize(21).FontWeight(700).FontFeatures("tnum").TextColor(p.Text).SingleLine()
						limitText := tx.AgentContextTokensUnit()
						if limit > 0 {
							limitText = tx.AgentContextOfLimit(formatAgentTokenCount(limit))
						}
						ui.Text(c, limitText).FontSize(11.5).FontFeatures("tnum").TextColor(tones.Secondary).MinWidth(0).SingleLine()
					})

					if limit > 0 {
						// loc.animFrac already sweeps smoothly on open; snap bar to track it 1:1 with zero trailing lag.
						renderHD2DDitherProgressBar(c, "ctx-popover-dither-"+blk.ID, 6, loc.animFrac, t.Dark, p, ringCol, true)
					}

					// Fixed-height single-line inspector sub-header prevents hover layout jump.
					ui.Row(c).FillWidth().Height(16).AlignItems(ui.Center).Gap(6).Children(func() {
						if detectedHover >= 0 && detectedHover < len(cats) {
							hCat := cats[detectedHover]
							ui.Text(c, hCat.label).FontSize(11).FontWeight(600).TextColor(hCat.color).SingleLine()
							detail := formatAgentTokenCount(hCat.val)
							if limit > 0 {
								detail = tx.AgentContextSliceShare(formatAgentTokenCount(hCat.val), agentFormatWindowShare(hCat.val, limit))
							}
							ui.Text(c, detail).FontSize(11).FontFeatures("tnum").TextColor(tones.Secondary).MinWidth(0).SingleLine()
						} else if limit > 0 {
							free := max(limit-used, 0)
							ui.Text(c, tx.AgentContextFreeTokens(formatAgentTokenCount(free))).FontSize(11).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
						}
					})

					rowsCol := ui.Column(c.Key("composer-ctx-rows-" + blk.ID)).Bind(&loc.rowsColHandle).FillWidth().Gap(3)
					rowsCol.Draw(func(pt *ui.Painter, r ui.Rect) {
						if loc.pillAlpha <= 0.01 {
							return
						}
						pillRect := ui.Rect{X: r.X, Y: r.Y + loc.pillY, W: r.W, H: 26}
						pt.Fill(pillRect, loc.pillColor.Alpha(0.115*loc.pillAlpha), 7)
						pt.Stroke(pillRect, loc.pillColor.Alpha(0.34*loc.pillAlpha), 0.75, 7)
					})
					rowsCol.Children(func() {
						for i, cat := range cats {
							w := loc.weights[i]
							row := ui.Row(c.Key("composer-ctx-row-"+cat.id+"-"+blk.ID)).
								Bind(&loc.rowHandles[i]).
								FillWidth().Height(26).Padding(0, 7).Radius(7).Gap(7).
								AlignItems(ui.Center)
							_, _, _ = row.PointerPosition()
							_ = row.Hovered()

							rowFocused := detectedHover == i || w > 1.03
							labelCol := tones.Secondary
							valCol := p.Text
							glyphCol := cat.color
							badgeFillAlpha := float32(0.12)
							badgeBorderAlpha := float32(0.28)
							if rowFocused {
								tFocus := min(max((w-1.0)/0.35, 0), 1)
								if snapNow {
									tFocus = 1
								}
								labelCol = p.Text
								badgeFillAlpha += 0.10 * tFocus
								badgeBorderAlpha += 0.22 * tFocus
							} else if detectedHover >= 0 || w < 0.97 {
								tDim := min(max((1.0-w)/0.72, 0), 1)
								labelCol = tones.Secondary.Mix(tones.Tertiary, tDim*0.75)
								valCol = p.Text.Alpha(1.0 - 0.52*tDim)
								glyphCol = cat.color.Alpha(1.0 - 0.58*tDim)
								badgeFillAlpha *= 1.0 - 0.45*tDim
								badgeBorderAlpha *= 1.0 - 0.45*tDim
							}

							row.Children(func() {
								ui.Box(c).Size(15, 15).Radius(4).
									Background(cat.color.Alpha(badgeFillAlpha)).
									Border(0.5, cat.color.Alpha(badgeBorderAlpha)).
									Center().Shrink(0).
									Children(func() {
										ui.Box(c).Size(9, 9).Draw(func(pt *ui.Painter, r ui.Rect) {
											drawAgentContextCategoryGlyph(pt, r, cat.glyph, glyphCol)
										})
									})
								ui.Text(c, cat.label).FontSize(11.5).FontWeight(500).TextColor(labelCol).Grow(1).MinWidth(0).SingleLine()
								valText := formatAgentTokenCount(cat.val)
								if used > 0 && !hasBreakdown {
									valText = "—"
									valCol = tones.Tertiary
								}
								ui.Text(c, valText).FontSize(11.5).FontFeatures("tnum").TextColor(valCol).SingleLine()
							})
						}
					})
				})
			})

			// Two-up recessed telemetry strip: Cache hit rate and tokens/s throughput.
			cacheText, cacheLive, hasCache := agentContextCacheHitDisplay(tu)
			tpsRate, hasTPS := formatAgentTokensPerSec(tu.TokensPerSecond)
			tpsText := "—"
			if hasTPS {
				tpsText = tx.AgentContextTokensPerSec(tpsRate)
			}
			pillBg := ui.RGBA(0, 0, 0, 0.22)
			pillBorder := ui.RGBA(255, 255, 255, 0.08)
			if !t.Dark {
				pillBg = tones.CardBg
				pillBorder = tones.CardBorder
			}
			stripPadX, stripPadBot := float32(16), float32(12)
			if sheet {
				stripPadX, stripPadBot = 2, 6
			}
			ui.Row(c).FillWidth().Padding(0, stripPadX, stripPadBot, stripPadX).Gap(8).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 10).Radius(8).Gap(6).
					AlignItems(ui.Center).Background(pillBg).Border(0.5, pillBorder).
					Children(func() {
						dotCol := p.Info
						valCol := p.Text
						if !hasCache {
							dotCol = tones.Tertiary
							valCol = tones.Tertiary
						} else if !cacheLive {
							dotCol = p.Info.Alpha(0.55)
							valCol = tones.Secondary
						}
						ui.Box(c).Size(6, 6).Radius(2).Background(dotCol).Shrink(0)
						ui.Text(c, tx.AgentContextCacheHitRate()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).Grow(1).MinWidth(0).SingleLine()
						ui.Text(c, cacheText).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(valCol).Shrink(0).SingleLine()
					})

				ui.Row(c).Grow(1).MinWidth(0).Height(28).Padding(0, 10).Radius(8).Gap(6).
					AlignItems(ui.Center).Background(pillBg).Border(0.5, pillBorder).
					Children(func() {
						dotCol := p.Success
						valCol := p.Text
						if !hasTPS {
							dotCol = tones.Tertiary
							valCol = tones.Tertiary
						}
						ui.Box(c).Size(6, 6).Radius(2).Background(dotCol).Shrink(0)
						ui.Text(c, tx.AgentContextSpeedLabel()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).Grow(1).MinWidth(0).SingleLine()
						ui.Text(c, tpsText).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(valCol).Shrink(0).SingleLine()
					})
			})

			// Footer bar separated by 1px hairline
			ui.Box(c).FillWidth().Height(1).Background(tones.CardBorder)
			if supportsWireInspector(effEngine) && blk.SessionID != "" {
				if sv.wireInspectorUI == nil || (!sv.wireInspectorUI.loadedOnce && !sv.wireInspectorUI.loading) {
					a.fetchCodexWireTrace(blk.SessionID, false)
				}
			}
			a.renderAgentContextFooter(c, t, p, tones, surf, tx, blk, pv, sv, loc, tu, used, cardBg, effEngine, sheet, disableMotion)
		})
}

func formatAgentContextCachePct(rate float64) string {
	pct := rate * 100.0
	if pct >= 99.95 {
		return "100%"
	}
	if pct > 0 && pct < 0.1 {
		return "<0.1%"
	}
	return fmt.Sprintf("%.1f%%", pct)
}

func (a *app) renderAgentContextFooter(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	blk *UIBlock, pv *agentPaneView, sv *agentSessionView, loc *agentContextPopoverLocal,
	tu *agentsvc.TokenUsageSnapshot, used int64, cardBg ui.Color,
	effEngine string, sheet bool, disableMotion bool,
) {
	footerBg := ui.RGBA(0, 0, 0, 0.16)
	if !t.Dark {
		footerBg = tones.CardBg
	}
	compacting := sv.isCompacting()

	var snap agentsvc.CodexWireTraceSnapshot
	var modelStats []agentsvc.CodexWireModelStats
	if supportsWireInspector(effEngine) && sv != nil && sv.wireInspectorUI != nil {
		snap = sv.wireInspectorUI.snapshot
		modelStats = snap.ModelStats
	}

	renderCompactAction := func(fullWidth bool) {
		if !agentSupportsManualCompaction(effEngine) {
			return
		}
		compactLabel := tx.AgentCompactAction()
		if compacting {
			compactLabel = tx.AgentCompactingAction()
		}
		compactBtnH := float32(28)
		compactBtnR := float32(8)
		if sheet || usesTouchControls(c) {
			compactBtnH = 38
			compactBtnR = 10
		}
		compactBtn := ui.ButtonBase(c.Key("composer-compact-btn-"+blk.ID)).
			Height(compactBtnH).Padding(0, 12).Radius(compactBtnR).Center().
			Label(compactLabel).Disabled(compacting)
		if fullWidth {
			compactBtn.FillWidth()
		} else {
			compactBtn.Shrink(0)
		}
		if compacting {
			compactBtn.Background(tones.CardBg).Border(0.5, tones.CardBorder)
		} else if compactBtn.Pressed() {
			compactBtn.Background(p.Accent.Alpha(0.22)).Border(0.5, p.Accent.Alpha(0.45))
			if !disableMotion {
				compactBtn.Scale(0.96, 0.96)
			}
		} else if compactBtn.Hovered() {
			compactBtn.Background(p.Accent.Alpha(0.16)).Border(0.5, p.Accent.Alpha(0.38))
		} else {
			compactBtn.Background(p.Accent.Alpha(0.11)).Border(0.5, p.Accent.Alpha(0.28))
		}
		compactBtn.Children(func() {
			fg := p.Accent
			if compacting {
				fg = tones.Tertiary
			}
			ui.Text(c, compactLabel).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
		})
		compactBtn.OnClick(func() {
			pv.contextPopoverOpen = false
			a.agentCompactSession(blk.SessionID)
		})
	}

	// Preserve exact compact footer when no per-model usage/cost rollup is available.
	if len(modelStats) == 0 {
		footerRow := ui.Row(c).FillWidth().Background(footerBg).Padding(10, 16).Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween)
		if sheet {
			footerRow.Radius(10).Padding(10, 12)
		}
		footerRow.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if compacting {
					ui.Text(c, tx.AgentCompactingAction()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				} else if tu.TotalTokens > 0 {
					ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.AgentContextSessionTotal()).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(tu.TotalTokens))).FontSize(11).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
					})
					if tu.InputTokens > 0 || tu.CachedInputTokens > 0 || tu.OutputTokens > 0 {
						ui.Text(c, tx.AgentContextSessionBreakdown(
							formatAgentTokenCount(tu.InputTokens),
							formatAgentTokenCount(tu.CachedInputTokens),
							formatAgentTokenCount(tu.OutputTokens),
						)).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
					}
				} else {
					ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(used))).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				}
			})
			renderCompactAction(false)
		})
		return
	}

	var activeModel *agentsvc.CodexWireModelStats
	if loc.selectedModel != "" {
		for i := range modelStats {
			if modelStats[i].Model == loc.selectedModel {
				activeModel = &modelStats[i]
				break
			}
		}
		if activeModel == nil {
			loc.selectedModel = ""
		}
	}

	var (
		scopeCalls      int
		scopeInput      int64
		scopeCached     int64
		scopeOutput     int64
		scopeTotal      int64
		scopeCacheRate  float64
		scopeHasCache   bool
		scopeCostUSD    float64
		scopeCostSource string
	)
	if activeModel != nil {
		scopeCalls = activeModel.Calls
		scopeInput = activeModel.InputTokens
		scopeCached = activeModel.CachedInputTokens
		scopeOutput = activeModel.OutputTokens
		scopeTotal = scopeInput + scopeOutput
		scopeCacheRate = activeModel.CacheHitRate
		scopeHasCache = scopeInput > 0
		scopeCostUSD = activeModel.CostUSD
		scopeCostSource = activeModel.CostSource
	} else {
		scopeCostSource = "unpriced"
		for _, ms := range modelStats {
			scopeCalls += ms.Calls
			scopeInput += ms.InputTokens
			scopeCached += ms.CachedInputTokens
			scopeOutput += ms.OutputTokens
			if ms.CostUSD > 0 || (ms.CostSource != "" && ms.CostSource != "unpriced") {
				scopeCostSource = "priced"
			}
		}
		scopeTotal = scopeInput + scopeOutput
		if scopeTotal <= 0 && tu.TotalTokens > 0 {
			scopeTotal = tu.TotalTokens
			scopeInput = tu.InputTokens
			scopeCached = tu.CachedInputTokens
			scopeOutput = tu.OutputTokens
		}
		if scopeInput > 0 {
			scopeCacheRate = float64(scopeCached) / float64(scopeInput)
			scopeHasCache = true
		}
		scopeCostUSD = snap.TotalCostUSD
	}

	footerCol := ui.Column(c.Key("composer-ctx-footer-"+blk.ID)).FillWidth().Background(footerBg).Padding(10, 16, 12, 16).Gap(9)
	if sheet {
		footerCol.Radius(10).Padding(10, 12)
	}
	footerCol.Children(func() {
		// 1. Model filter pills (only when multiple models ran in this session).
		if len(modelStats) > 1 {
			ui.ScrollHorizontal(c.Key("composer-ctx-model-scroll-"+blk.ID)).FillWidth().
				TrackScroll(&loc.modelFilterScroll).ScrollbarAxes(false, false).
				Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						type modelChip struct {
							id      string
							label   string
							tooltip string
						}
						chips := make([]modelChip, 0, len(modelStats)+1)
						chips = append(chips, modelChip{
							id:      "",
							label:   tx.AgentContextFilterAll(),
							tooltip: tx.AgentContextFilterAll(),
						})
						for _, ms := range modelStats {
							short := formatWireModelShort(ms.Model)
							if short == "" {
								short = ms.Model
							}
							chips = append(chips, modelChip{
								id:      ms.Model,
								label:   short,
								tooltip: ms.Model,
							})
						}
						for _, ch := range chips {
							chip := ch
							active := loc.selectedModel == chip.id
							btn := ui.ButtonBase(c.Key("composer-ctx-model-"+blk.ID+"-"+chip.id)).
								Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
								Label(chip.label).Tooltip(chip.tooltip).AccessSelected(active)
							fg := tones.Secondary
							weight := 500
							if active {
								fg = p.Text
								weight = 600
								if t.Dark {
									btn.Background(ui.RGBA(255, 255, 255, 0.13)).Border(0.5, ui.RGBA(255, 255, 255, 0.22))
								} else {
									btn.Background(cardBg).Border(0.5, p.Text.Alpha(0.14)).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.05))
								}
							} else if btn.Pressed() {
								btn.Background(p.Pressed)
								fg = p.Text
							} else if btn.Hovered() {
								if t.Dark {
									btn.Background(ui.RGBA(255, 255, 255, 0.055))
								} else {
									btn.Background(surf.RowHover)
								}
								fg = p.Text
							}
							btn.Children(func() {
								ui.Text(c, chip.label).FontSize(10.5).FontWeight(weight).TextColor(fg).SingleLine()
							})
							btn.OnClick(func() {
								if chip.id != "" && loc.selectedModel == chip.id {
									loc.selectedModel = ""
								} else {
									loc.selectedModel = chip.id
								}
								c.Services().Invalidate()
							})
						}
					})
				})
		}

		// 2. Full-width structured cumulative summary: headline (scope + calls | total + cost) and 3-column breakdown strip.
		if compacting {
			ui.Text(c, tx.AgentCompactingAction()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		} else if scopeTotal > 0 {
			scopeTitle := tx.AgentContextSessionTotal()
			if activeModel != nil {
				scopeTitle = tx.AgentContextModelTotal()
			}
			costStr, priced := formatWireOptionalUSD(scopeCostUSD, scopeCostSource)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, scopeTitle).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine().Shrink(0)
						if scopeCalls > 0 {
							ui.Text(c, "·").FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
							ui.Text(c, tx.AgentContextCallsFmt(strconv.Itoa(scopeCalls))).FontSize(11).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
						}
					})
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, formatAgentTokenCount(scopeTotal)).FontSize(11.5).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
						ui.Text(c, "·").FontSize(11).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						if priced {
							ui.Text(c, costStr).FontSize(12).FontWeight(700).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
						} else {
							ui.Text(c, tx.AgentContextCostUnpriced()).FontSize(11).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						}
					})
				})

				statCardBg := ui.RGBA(0, 0, 0, 0.18)
				statCardBorder := ui.RGBA(255, 255, 255, 0.075)
				statDivider := ui.RGBA(255, 255, 255, 0.08)
				if !t.Dark {
					statCardBg = cardBg
					statCardBorder = tones.CardBorder
					statDivider = tones.CardBorder
				}
				ui.Row(c).FillWidth().Radius(8).Background(statCardBg).Border(0.5, statCardBorder).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
						ui.Text(c, tx.AgentContextInput()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
						ui.Text(c, formatAgentTokenCount(scopeInput)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
					})
					ui.Box(c).Width(0.5).Height(26).Background(statDivider).Shrink(0)
					ui.Column(c).Grow(1.35).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
						ui.Text(c, tx.AgentContextCached()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
						ui.Row(c).Gap(5).AlignItems(ui.Baseline).Children(func() {
							ui.Text(c, formatAgentTokenCount(scopeCached)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)
							if scopeHasCache {
								cacheCol := wireInspectorCacheColor(scopeCacheRate, p)
								ui.Text(c, formatAgentContextCachePct(scopeCacheRate)).FontSize(10.5).FontWeight(600).FontFeatures("tnum").TextColor(cacheCol).SingleLine().Shrink(0)
							}
						})
					})
					ui.Box(c).Width(0.5).Height(26).Background(statDivider).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Padding(7, 10).Gap(2).Children(func() {
						ui.Text(c, tx.AgentContextOutput()).FontSize(10.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
						ui.Text(c, formatAgentTokenCount(scopeOutput)).FontSize(12).FontWeight(600).FontFeatures("tnum").TextColor(p.Text).SingleLine()
					})
				})
			})
		} else {
			ui.Text(c, tx.AgentContextTokensOnly(formatAgentTokenCount(used))).FontSize(11).FontWeight(500).TextColor(tones.Secondary).SingleLine()
		}

		// 3. Manual compaction action (only rendered for engines that support it).
		renderCompactAction(true)
	})
}

func (a *app) renderAgentDaemonErrBanner(c *ui.Context, p uiPalette, tx locales.Messages) {
	tone := resolvePillTone("error", p)
	banner := ui.Row(c.Key("daemon-err-banner")).FillWidth().MinHeight(36).Padding(6, 10, 6, 12).Gap(10).AlignItems(ui.Center).MinWidth(0)
	a.applyPillSurface(banner, c, p, 18, false)
	banner.Children(func() {
		renderPillStatusGlyph(c, "daemon-err-glyph", tone.glyphKind, tone.indicatorColor, c.Theme().Dark, p, a.pillMotionDisabled(c))
		ui.Text(c, displayHomeText(a.agent.daemonErr)).FontSize(12.5).FontWeight(500).TextColor(tone.titleColor).Grow(1).MinWidth(0).Selectable()

		retryBtn := ui.ButtonBase(c.Key("daemon-err-retry")).Height(24).Padding(0, 10).Radius(12).Center().Shrink(0).
			Background(p.Danger.Alpha(0.14)).Border(0.5, p.Danger.Alpha(0.35)).
			Label(tx.AgentDaemonErrorRetry())
		if retryBtn.Pressed() {
			retryBtn.Background(p.Danger.Alpha(0.24))
			if !a.agentMotionDisabled(c) {
				retryBtn.Scale(0.96, 0.96)
			}
		} else if retryBtn.Hovered() {
			retryBtn.Background(p.Danger.Alpha(0.20))
		}
		retryBtn.Children(func() {
			ui.Text(c, tx.AgentDaemonErrorRetry()).FontSize(11.5).FontWeight(500).TextColor(p.Danger).SingleLine()
		})
		retryBtn.OnClick(func() {
			a.agentReconnectDaemon()
		})
	})
}
