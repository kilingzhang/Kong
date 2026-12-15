package chat

import (
	"kong/internal/client/gateway"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"kong/locales"
)

type agentSlashDef struct {
	Id            AgentSlashCmdID
	providerSlash string
	desc          string
	searchDesc    string
}

func (a *Controller) BuildAgentComposerPopupItems(args AgentComposerTriggerArgs) []AgentComposerPopupItem {
	q := strings.ToLower(strings.TrimSpace(args.Trig.Query))
	switch args.Trig.Kind {
	case "@":
		items := a.botAppItems(args, q)
		if !args.HasProj || args.Proj.ID == "" {
			return items
		}
		return append(items, buildAgentComposerFileItems(args.Pv)...)
	case "$":
		return a.buildAgentComposerSkillItems(args, q)
	case "/":
		return a.buildAgentComposerSlashItems(args, q)
	default:
		return nil
	}
}

func buildAgentComposerFileItems(pv *PaneView) []AgentComposerPopupItem {
	items := make([]AgentComposerPopupItem, 0, len(pv.TriggerUI.fileHits))
	for _, hit := range pv.TriggerUI.fileHits {
		sub := ""
		if dir := filepath.Dir(hit.Path); dir != "." && dir != "" && dir != hit.Path {
			sub = hit.FileName
		}
		items = append(items, AgentComposerPopupItem{
			Key:      "file-" + hit.Path,
			Kind:     "@",
			Title:    hit.Path,
			subtitle: sub,
			indices:  hit.Indices,
			fileHit:  hit,
		})
	}
	return items
}

func (a *Controller) buildAgentComposerSkillItems(args AgentComposerTriggerArgs, q string) []AgentComposerPopupItem {
	blk, pv, proj, hasProj := args.Blk, args.Pv, args.Proj, args.HasProj
	if !hasProj || proj.ID == "" {
		return nil
	}
	skills := a.agentEnsureSkillsLoadedForEngine(proj.ID, a.effectivePaneEngine(blk, pv), false)
	type rankedSkillItem struct {
		tier int
		Item AgentComposerPopupItem
	}
	ranked := make([]rankedSkillItem, 0, len(skills))
	for _, sk := range skills {
		if !sk.Enabled || (sk.UserInvocable != nil && !*sk.UserInvocable) {
			continue
		}
		ns := agentchat.SkillNamespace(sk)
		lowerName := strings.ToLower(strings.TrimSpace(sk.Name))
		lowerBase := strings.ToLower(agentchat.SkillBaseName(sk, ns))
		shortDesc := strings.TrimSpace(sk.ShortDescription)
		fullDesc := strings.TrimSpace(sk.Description)
		desc := shortDesc
		if desc == "" {
			desc = fullDesc
		}

		tier := 0
		if q != "" {
			primary := ns != "" && (lowerBase == ns || lowerBase == "using-"+ns)
			switch {
			case lowerName == q || lowerBase == q:
				tier = 0
			case ns != "" && (ns == q || q == ns+":"):
				if primary {
					tier = 0
				} else {
					tier = 1
				}
			case strings.HasPrefix(lowerName, q) || strings.HasPrefix(lowerBase, q):
				tier = 1
			case ns != "" && strings.HasPrefix(ns, q):
				if primary {
					tier = 1
				} else {
					tier = 2
				}
			case strings.Contains(lowerName, q):
				tier = 2
			case strings.Contains(strings.ToLower(shortDesc), q) || strings.Contains(strings.ToLower(fullDesc), q):
				tier = 3
			default:
				continue
			}
		}
		ranked = append(ranked, rankedSkillItem{
			tier: tier,
			Item: AgentComposerPopupItem{
				Key:      "skill-" + sk.Name + "-" + sk.Path,
				Kind:     "$",
				Title:    sk.Name,
				subtitle: desc,
				nsBadge: ns,
				skill:    sk,
			},
		})
	}
	if q != "" {
		sort.SliceStable(ranked, func(i, j int) bool {
			return ranked[i].tier < ranked[j].tier
		})
	}
	items := make([]AgentComposerPopupItem, len(ranked))
	for i, r := range ranked {
		items[i] = r.Item
	}
	return items
}

func (a *Controller) buildAgentComposerSlashItems(args AgentComposerTriggerArgs, q string) []AgentComposerPopupItem {
	blk, pv, proj, hasProj, tx :=
		args.Blk, args.Pv, args.Proj, args.HasProj, args.Tx
	slashSID := a.Host.BlockWorkspaceServerID(blk)
	if slashSID == gateway.LocalServerID && hasProj && proj.ID != "" {
		slashSID, _ = kit.SplitServerEntityID(proj.ID)
	}
	effEngine := a.effectivePaneEngine(blk, pv)
	blkID := ""
	if blk != nil {
		blkID = blk.ID
	}
	btwDesc := tx.AgentSlashBtwDesc()
	btwSubtitle := kit.FirstNonEmptyString(a.Host.Companion().SideChatDisabledReason(tx, blkID), btwDesc)
	defs := make([]agentSlashDef, 0, 16)
	addBuiltIn := func(id AgentSlashCmdID, desc, searchDesc string) {
		defs = append(defs, agentSlashDef{Id: id, desc: desc, searchDesc: searchDesc})
	}
	hasSession := blk != nil && strings.TrimSpace(blk.SessionID) != ""
	if hasSession && a.Host.SupportsManualCompactionForServer(slashSID, effEngine) {
		addBuiltIn(AgentSlashCompact, tx.AgentSlashCompactDesc(), tx.AgentSlashCompactDesc())
	}
	addBuiltIn(agentSlashNew, tx.AgentSlashNewDesc(), tx.AgentSlashNewDesc())
	addBuiltIn(agentSlashClear, tx.AgentSlashClearDesc(), tx.AgentSlashClearDesc())
	if hasSession && a.Host.SupportsNativeReviewForServer(slashSID, effEngine) {
		addBuiltIn(AgentSlashReview, tx.AgentSlashReviewDesc(), tx.AgentSlashReviewDesc())
	}
	if a.Host.SupportsHooksForServer(slashSID, effEngine) {
		addBuiltIn(AgentSlashHooks, tx.AgentSlashHooksDesc(), tx.AgentSlashHooksDesc()+" hooks")
	}
	if hasSession {
		addBuiltIn(AgentSlashFork, tx.AgentSlashForkDesc(), tx.AgentSlashForkDesc())
	}
	addBuiltIn(agentSlashBtw, btwSubtitle, btwDesc)
	if hasSession {
		addBuiltIn(AgentSlashRollback, tx.AgentSlashRollbackDesc(), tx.AgentSlashRollbackDesc())
	}
	isRootPane := true
	if kit.IsDraftSideChatBlock(blk) {
		isRootPane = false
	} else if hasSession {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok && (sess.IsSideChat() || sess.IsSubagent()) {
			isRootPane = false
		}
	}
	// A bot schedules its own work, so its chat offers no Goal, Orchestrator, or Swarm.
	if isRootPane && !a.isBotChatBlock(blk) {
		addBuiltIn(AgentSlashGoal, tx.AgentSlashGoalDesc(), tx.AgentSlashGoalDesc())
		addBuiltIn(AgentSlashOrchestrator, tx.AgentSlashOrchestratorDesc(), tx.AgentSlashOrchestratorDesc()+" orc")
		addBuiltIn(AgentSlashSwarm, tx.AgentSlashSwarmDesc(), tx.AgentSlashSwarmDesc())
	}
	var projSkills []agentproto.SkillMeta
	if hasProj && proj.ID != "" {
		projSkills = a.agentEnsureSkillsLoadedForEngine(proj.ID, effEngine, false)
	}
	defs = a.appendProviderSlashDefs(defs, slashSID, effEngine, projSkills, tx)
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			var drop []AgentSlashCmdID
			switch {
			case sess.IsBotChat():
				// A bot chat is one permanent conversation: no new session,
				// review, side chat, fork, or rewind.
				drop = []AgentSlashCmdID{agentSlashNew, AgentSlashReview, agentSlashBtw, AgentSlashFork, AgentSlashRollback}
			case sess.IsHiddenChild():
				drop = []AgentSlashCmdID{agentSlashBtw, AgentSlashFork}
			}
			if len(drop) > 0 {
				defs = slices.DeleteFunc(defs, func(def agentSlashDef) bool { return slices.Contains(drop, def.Id) })
			}
		}
	}
	return filterSlashPopupItems(defs, q)
}

func (a *Controller) appendProviderSlashDefs(
	defs []agentSlashDef, slashSID, effEngine string, skills []agentproto.SkillMeta, tx locales.Messages,
) []agentSlashDef {
	// Keep model, effort, sandbox, and fast reserved because those controls live in the composer UI.
	reserved := map[string]bool{
		"compact": true, "clear": true, "new": true, "model": true, "effort": true,
		"sandbox": true, "fast": true, "review": true, "hooks": true, "fork": true, "btw": true,
		"rollback": true, "goal": true, "orchestrator": true, "orc": true, "swarm": true,
	}
	fallbackDesc := tx.AgySlashProviderCommandDesc()
	for _, d := range a.State.ProviderStat.Catalog.SlashCommands(slashSID, effEngine) {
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
		hiddenSkillCmds := make(map[string]bool)
		for _, sk := range skills {
			if !sk.Enabled || (sk.UserInvocable != nil && !*sk.UserInvocable) {
				continue
			}
			if n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sk.Name), "/")); n != "" {
				hiddenSkillCmds[n] = true
			}
		}
		detailByCmd := make(map[string]agentproto.ClaudeSlashCommand)
		if clSt, ok := a.Host.ClaudeStatusForServer(slashSID); ok {
			for _, d := range clSt.SlashCommandDetails {
				n := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d.Name), "/"))
				if n != "" {
					detailByCmd[n] = d
				}
			}
		}
		cmdDesc := tx.ClaudeSlashProviderCommandDesc()
		for _, rawCmd := range a.Host.ClaudeSlashCommandsForServer(slashSID) {
			cmdName := strings.TrimPrefix(strings.TrimSpace(rawCmd), "/")
			lowerCmd := strings.ToLower(cmdName)
			if cmdName == "" || reserved[lowerCmd] || hiddenSkillCmds[lowerCmd] {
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
		for _, rawCmd := range a.Host.AntigravitySlashCommandsForServer(slashSID) {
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

func filterSlashPopupItems(defs []agentSlashDef, q string) []AgentComposerPopupItem {
	makePopupItem := func(def agentSlashDef) AgentComposerPopupItem {
		if def.providerSlash != "" {
			return AgentComposerPopupItem{
				Key:           "provider-slash-" + def.providerSlash,
				Kind:          "/",
				Title:         "/" + def.providerSlash,
				subtitle:      def.desc,
				providerSlash: def.providerSlash,
			}
		}
		return AgentComposerPopupItem{
			Key:      "slash-" + string(def.Id),
			Kind:     "/",
			Title:    "/" + string(def.Id),
			subtitle: def.desc,
			SlashID:  def.Id,
		}
	}
	if q == "" {
		items := make([]AgentComposerPopupItem, 0, len(defs))
		for _, def := range defs {
			items = append(items, makePopupItem(def))
		}
		return items
	}
	var prefixMatches, idMatches, descMatches []AgentComposerPopupItem
	for _, def := range defs {
		idStr := string(def.Id)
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
	items := make([]AgentComposerPopupItem, 0, len(prefixMatches)+len(idMatches)+len(descMatches))
	items = append(items, prefixMatches...)
	items = append(items, idMatches...)
	items = append(items, descMatches...)
	return items
}
