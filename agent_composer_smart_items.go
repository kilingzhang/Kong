package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"path/filepath"
	"sort"
	"strings"

	"kong/locales"
)

type agentSlashDef struct {
	id            agentSlashCmdID
	providerSlash string
	desc          string
	searchDesc    string
}

func (a *app) buildAgentComposerPopupItems(args agentComposerTriggerArgs) []agentComposerPopupItem {
	q := strings.ToLower(strings.TrimSpace(args.trig.query))
	switch args.trig.kind {
	case "@":
		if !args.hasProj || args.proj.ID == "" {
			return nil
		}
		return buildAgentComposerFileItems(args.pv)
	case "$":
		return a.buildAgentComposerSkillItems(args, q)
	case "/":
		return a.buildAgentComposerSlashItems(args, q)
	default:
		return nil
	}
}

func buildAgentComposerFileItems(pv *agentPaneView) []agentComposerPopupItem {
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
}

func (a *app) buildAgentComposerSkillItems(args agentComposerTriggerArgs, q string) []agentComposerPopupItem {
	blk, pv, proj, hasProj := args.blk, args.pv, args.proj, args.hasProj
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
		extID := agentchat.SkillExtensionID(sk)
		baseName := agentchat.SkillBaseName(sk, extID)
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
}

func (a *app) buildAgentComposerSlashItems(args agentComposerTriggerArgs, q string) []agentComposerPopupItem {
	blk, pv, proj, hasProj, effModel, shownEffort, tx :=
		args.blk, args.pv, args.proj, args.hasProj, args.effModel, args.shownEffort, args.tx
	slashSID := a.blockWorkspaceServerID(blk)
	if slashSID == localServerID && hasProj && proj.ID != "" {
		slashSID, _ = splitServerEntityID(proj.ID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	effortDesc := tx.AgentSlashEffortDesc()
	if shownEffort == "" {
		shownEffort = a.settingsCtrl().DefaultEffortForEngineModel(slashSID, effEngine, effModel)
	}
	if lbl := kit.AgentEffortLabel(tx, shownEffort); lbl != "" {
		effortDesc += " · " + lbl
	}
	blkID := ""
	if blk != nil {
		blkID = blk.ID
	}
	btwDesc := tx.AgentSlashBtwDesc()
	btwSubtitle := firstNonEmptyString(a.companion().SideChatDisabledReason(tx, blkID), btwDesc)
	fastDesc := tx.AgentSlashFastDesc()
	if !a.settingsCtrl().ModelSupportsFastForEngine(slashSID, effEngine, effModel) {
		fastDesc = tx.AgentFastModeUnsupported()
	}
	defs := make([]agentSlashDef, 0, 20)
	addBuiltIn := func(id agentSlashCmdID, desc, searchDesc string) {
		defs = append(defs, agentSlashDef{id: id, desc: desc, searchDesc: searchDesc})
	}
	hasSession := blk != nil && strings.TrimSpace(blk.SessionID) != ""
	if hasSession && a.settingsCtrl().SupportsManualCompactionForServer(slashSID, effEngine) {
		addBuiltIn(agentSlashCompact, tx.AgentSlashCompactDesc(), tx.AgentSlashCompactDesc())
	}
	addBuiltIn(agentSlashNew, tx.AgentSlashNewDesc(), tx.AgentSlashNewDesc())
	addBuiltIn(agentSlashModel, tx.AgentSlashModelDesc(), tx.AgentSlashModelDesc())
	addBuiltIn(agentSlashEffort, effortDesc, effortDesc)
	addBuiltIn(agentSlashSandbox, tx.AgentSlashSandboxDesc(), tx.AgentSlashSandboxDesc())
	if a.settingsCtrl().ProviderCapabilitiesForServer(slashSID, effEngine).SupportsFastMode && !kit.IsSecondaryOptionalCLIDriver(effEngine) {
		addBuiltIn(agentSlashFast, fastDesc, fastDesc)
	}
	addBuiltIn(agentSlashClear, tx.AgentSlashClearDesc(), tx.AgentSlashClearDesc())
	if hasSession && a.settingsCtrl().SupportsNativeReviewForServer(slashSID, effEngine) {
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
	if kit.IsDraftSideChatBlock(blk) {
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
	defs = a.appendProviderSlashDefs(defs, slashSID, effEngine, tx)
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
	return filterSlashPopupItems(defs, q)
}

func (a *app) appendProviderSlashDefs(
	defs []agentSlashDef, slashSID, effEngine string, tx locales.Messages,
) []agentSlashDef {
	reserved := map[string]bool{
		"compact": true, "clear": true, "new": true, "model": true, "effort": true,
		"sandbox": true, "fast": true, "review": true, "fork": true, "btw": true,
		"rollback": true, "goal": true, "orchestrator": true, "orc": true, "swarm": true,
	}
	fallbackDesc := tx.AgySlashProviderCommandDesc()
	for _, d := range a.agent.providerStat.Catalog.SlashCommands(slashSID, effEngine) {
		cmdName := strings.TrimPrefix(strings.TrimSpace(d.Name), "/")
		lowerCmd := strings.ToLower(cmdName)
		if cmdName == "" || reserved[lowerCmd] {
			continue
		}
		reserved[lowerCmd] = true
		parts := make([]string, 0, 2)
		if h := strings.TrimSpace(d.ArgumentHint); h != "" {
			parts = append(parts, h)
		}
		if ds := strings.TrimSpace(d.Description); ds != "" {
			parts = append(parts, ds)
		}
		dDesc := fallbackDesc
		if len(parts) > 0 {
			dDesc = strings.Join(parts, " — ")
		}
		defs = append(defs, agentSlashDef{providerSlash: cmdName, desc: dDesc, searchDesc: dDesc})
	}
	if effEngine == agentproto.EngineClaude {
		detailByCmd := make(map[string]agentproto.ClaudeSlashCommand)
		if clSt, ok := a.settingsCtrl().ClaudeStatusForServer(slashSID); ok {
			for _, d := range clSt.SlashCommandDetails {
				n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d.Name), "/"))
				if n != "" {
					detailByCmd[n] = d
				}
			}
		}
		cmdDesc := tx.ClaudeSlashProviderCommandDesc()
		for _, rawCmd := range a.settingsCtrl().ClaudeSlashCommandsForServer(slashSID) {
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
			defs = append(defs, agentSlashDef{providerSlash: cmdName, desc: dDesc, searchDesc: dDesc})
		}
		return defs
	}
	if effEngine == agentproto.EngineAntigravity {
		cmdDesc := tx.AgySlashProviderCommandDesc()
		for _, rawCmd := range a.settingsCtrl().AntigravitySlashCommandsForServer(slashSID) {
			cmdName := strings.TrimPrefix(strings.TrimSpace(rawCmd), "/")
			lowerCmd := strings.ToLower(cmdName)
			if cmdName == "" || reserved[lowerCmd] {
				continue
			}
			reserved[lowerCmd] = true
			defs = append(defs, agentSlashDef{providerSlash: cmdName, desc: cmdDesc, searchDesc: cmdDesc})
		}
	}
	return defs
}

func filterSlashPopupItems(defs []agentSlashDef, q string) []agentComposerPopupItem {
	makePopupItem := func(def agentSlashDef) agentComposerPopupItem {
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
}
