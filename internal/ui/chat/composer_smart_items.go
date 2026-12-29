package chat

import (
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
		var files []AgentComposerPopupItem
		if args.HasProj && args.Proj.ID != "" {
			files = buildAgentComposerFileItems(args.Pv)
		}
		var tasks []TaskOffer
		if saysATask(q) {
			tasks = a.Host.TasksCalled(q, args.Proj.ID, maxTasksAmongFiles)
		}
		return append(a.botAppItems(args, q), withComposerTasks(files, tasks)...)
	case "#":
		return withComposerTasks(nil, a.Host.TasksCalled(q, args.Proj.ID, maxTasksListed))
	case "$":
		return a.buildAgentComposerSkillItems(args, q)
	case "/":
		return a.buildAgentComposerSlashItems(args, q)
	default:
		return nil
	}
}

// TaskOffer is a task of the user's as a # or an @ in the message box offers it,
// and as a link to it shows it.
type TaskOffer struct {
	ID, Name, Title string
	// Standing is its stage, or how it ended.
	Standing string
	// ByNumber says that its number was typed, and not a word of its title.
	ByNumber bool
}

const (
	// maxTasksListed is how many tasks a # lists, and maxTasksAmongFiles how
	// many an @ puts among the files.
	maxTasksListed     = 20
	maxTasksAmongFiles = 4
	// filesBeforeTasks is how many files stand above the tasks whose title holds
	// the word, so that these are in view however many files there are.
	filesBeforeTasks = 5
)

// saysATask reports whether the word after an @, which finds files first, is
// enough to look for tasks too: a number, or two letters of a title.
func saysATask(word string) bool {
	rest := strings.TrimPrefix(word, "t-")
	return len([]rune(rest)) > 1 || rest != "" && strings.Trim(rest, "0123456789") == ""
}

// withComposerTasks puts the tasks among the files a word can mean. A typed
// number means a task before any file.
func withComposerTasks(files []AgentComposerPopupItem, tasks []TaskOffer) []AgentComposerPopupItem {
	if len(tasks) == 0 {
		return files
	}
	at := min(len(files), filesBeforeTasks)
	if tasks[0].ByNumber {
		at = 0
	}
	var items []AgentComposerPopupItem
	for _, t := range tasks {
		items = append(items, AgentComposerPopupItem{Key: "task-" + t.ID, Kind: "#", Title: t.Title, subtitle: t.Name, task: t})
	}
	return slices.Insert(slices.Clone(files), at, items...)
}

func buildAgentComposerFileItems(pv *PaneView) []AgentComposerPopupItem {
	items := make([]AgentComposerPopupItem, 0, len(pv.TriggerUI.fileHits))
	for _, hit := range pv.TriggerUI.fileHits {
		sub := ""
		if dir := kit.RemotePathDir(hit.Path); dir != "." && dir != "" && dir != hit.Path {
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
	skills := a.paneSkills(blk, pv, proj.ID, a.effectivePaneEngine(blk, pv))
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
				nsBadge:  ns,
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
	slashSID := a.paneExecutionServerID(blk, pv)
	effEngine := a.effectivePaneEngine(blk, pv)
	blkID := ""
	scope := agentSlashScope{a: a, blk: blk, pv: pv, engine: effEngine}
	if blk != nil {
		blkID = blk.ID
		scope.hasSession = strings.TrimSpace(blk.SessionID) != ""
		if sess, ok := a.AgentFindSession(blk.SessionID); blk.SessionID != "" && ok {
			// A bot chat is one permanent conversation: no new session,
			// review, side chat, fork, or rewind.
			scope.botChat = sess.IsBotChat()
			scope.hiddenChild = sess.IsHiddenChild()
		}
	}
	scope.rootWork = a.isRootChatPane(blk) && !a.isBotChatBlock(blk)
	_, scope.hive = a.hivePlace(blk, pv)
	_, scope.workflow = a.flowPlace(blk, pv)
	defs := make([]agentSlashDef, 0, 16)
	for _, cmd := range agentSlashCommands {
		if cmd.offered != nil && !cmd.offered(scope) {
			continue
		}
		desc := cmd.desc(tx)
		def := agentSlashDef{Id: cmd.id, desc: desc, searchDesc: desc + " " + cmd.keywords}
		if cmd.id == agentSlashBtw {
			def.desc = kit.FirstNonEmptyString(a.Host.Companion().SideChatDisabledReason(tx, blkID), desc)
		}
		defs = append(defs, def)
	}
	if after := args.Trig.After; after != "" {
		// After a first command only its partner can follow, by name.
		defs = slices.DeleteFunc(defs, func(def agentSlashDef) bool {
			return def.Id != after || !strings.HasPrefix(string(def.Id), q)
		})
		return filterSlashPopupItems(defs, "")
	}
	var projSkills []agentproto.SkillMeta
	if hasProj && proj.ID != "" {
		projSkills = a.paneSkills(blk, pv, proj.ID, effEngine)
	}
	defs = a.appendProviderSlashDefs(defs, slashSID, effEngine, projSkills, tx)
	return filterSlashPopupItems(defs, q)
}

func (a *Controller) appendProviderSlashDefs(
	defs []agentSlashDef, slashSID, effEngine string, skills []agentproto.SkillMeta, tx locales.Messages,
) []agentSlashDef {
	// Keep model, effort, sandbox, and fast reserved because those controls live in the composer UI.
	reserved := map[string]bool{"model": true, "effort": true, "sandbox": true, "fast": true}
	for _, cmd := range agentSlashCommands {
		reserved[string(cmd.id)] = true
		if cmd.alias != "" {
			reserved[cmd.alias] = true
		}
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
