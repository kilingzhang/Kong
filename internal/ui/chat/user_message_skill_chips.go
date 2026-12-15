package chat

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

func agentAccentInlineChipColors(p kit.Palette, dark bool) (fg, bg, border ui.Color) {
	return p.Accent,
		p.Accent.Alpha(kit.MapBoolFloat(dark, 0.15, 0.08)),
		p.Accent.Alpha(kit.MapBoolFloat(dark, 0.32, 0.22))
}

func agentMentionInlineChipColors(p kit.Palette, tones kit.AgentTones, dark bool) (fg, bg, border ui.Color) {
	return p.Text.Alpha(kit.MapBoolFloat(dark, 0.92, 0.88)), tones.CardBg, tones.CardBorder
}

func (a *Controller) agentUserBlockContext(blockID string, pv *PaneView) (blk *kit.UIBlock, proj agentproto.Project, hasProj bool, serverID, engine string) {
	if a != nil && a.Host != nil {
		if blockID != "" {
			if wl := a.Host.EnsureLayout(); wl != nil {
				blk = wl.Blocks[blockID]
			}
			serverID = a.Host.BlockWorkspaceServerIDByID(blockID)
		}
		if blk != nil {
			proj, hasProj = a.AgentPaneProject(blk)
			engine = a.effectivePaneEngine(blk, pv)
			if serverID == "" || serverID == gateway.LocalServerID {
				serverID = a.Host.BlockWorkspaceServerID(blk)
			}
		}
		if (serverID == "" || serverID == gateway.LocalServerID) && hasProj && proj.ID != "" {
			serverID, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	if serverID == "" {
		serverID = gateway.LocalServerID
	}
	return blk, proj, hasProj, serverID, engine
}

func (a *Controller) agentUserMessageLeadingCommand(blockID string, pv *PaneView, text string, itemSkills ...agentproto.SkillInput) string {
	start, end, name, ok := agentComposerCommandToken(text)
	if !ok {
		return ""
	}
	blk, proj, hasProj, serverID, engine := a.agentUserBlockContext(blockID, pv)
	known := a.agentComposerCommandKnown(name, serverID, engine)
	if !known && hasProj && strings.TrimSpace(proj.ID) != "" && strings.Contains(name, ":") {
		bare := strings.TrimPrefix(name, "agents-skills:")
		for _, sk := range a.paneSkills(blk, pv, proj.ID, engine) {
			skLower := strings.ToLower(strings.TrimSpace(sk.Name))
			if skLower == name || strings.TrimPrefix(skLower, "agents-skills:") == bare {
				known = true
				break
			}
		}
	}
	if !known {
		bare := strings.TrimPrefix(name, "agents-skills:")
		for _, sk := range itemSkills {
			skLower := strings.ToLower(strings.TrimSpace(sk.Name))
			if skLower == name || strings.TrimPrefix(skLower, "agents-skills:") == bare {
				known = true
				break
			}
		}
	}
	if !known {
		return ""
	}
	runes := []rune(text)
	if start < 0 || end > len(runes) || start >= end {
		return ""
	}
	return string(runes[start:end])
}

func agentMatchLeadingUserCommand(paraRun, leadingCmd, trimmedFull string) (startByte, endByte int, ok bool) {
	if leadingCmd == "" || paraRun == "" {
		return 0, 0, false
	}
	for startByte < len(paraRun) {
		r, w := utf8.DecodeRuneInString(paraRun[startByte:])
		if !unicode.IsSpace(r) {
			break
		}
		startByte += w
	}
	rest := paraRun[startByte:]
	if !strings.HasPrefix(rest, leadingCmd) {
		return 0, 0, false
	}
	if len(rest) > len(leadingCmd) {
		next, _ := utf8.DecodeRuneInString(rest[len(leadingCmd):])
		if !unicode.IsSpace(next) {
			return 0, 0, false
		}
	}
	if trimmedFull != "" && !strings.HasPrefix(trimmedFull, rest) {
		return 0, 0, false
	}
	return startByte, startByte + len(leadingCmd), true
}

type userMessageInlineChipArgs struct {
	Opts           *markdown.Options
	BlockID        string
	ProjectRoot    string
	Pv             *PaneView
	P              kit.Palette
	Tones          kit.AgentTones
	Dark           bool
	StaticMentions []agentproto.MentionInput
	StaticSkills   []agentproto.SkillInput
	StaticText     string
	NoCommand      bool
}

func agentMergeSkillCatalogWithInputs(catalog []agentproto.SkillMeta, inputs []agentproto.SkillInput) []agentproto.SkillMeta {
	if len(inputs) == 0 {
		return catalog
	}
	seen := make(map[string]struct{}, len(catalog))
	out := make([]agentproto.SkillMeta, 0, len(catalog)+len(inputs))
	for _, sk := range catalog {
		out = append(out, sk)
		if name := strings.ToLower(strings.TrimSpace(sk.Name)); name != "" {
			seen["n:"+name] = struct{}{}
			if bare, ok := strings.CutPrefix(name, "agents-skills:"); ok && bare != "" {
				seen["n:"+bare] = struct{}{}
			}
		}
		if p := strings.TrimSpace(sk.Path); p != "" {
			seen["p:"+p] = struct{}{}
		}
	}
	for _, in := range inputs {
		name := strings.TrimSpace(in.Name)
		path := strings.TrimSpace(in.Path)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if _, ok := seen["n:"+lower]; ok {
			continue
		}
		if path != "" {
			if _, ok := seen["p:"+path]; ok {
				continue
			}
		}
		seen["n:"+lower] = struct{}{}
		if path != "" {
			seen["p:"+path] = struct{}{}
		}
		out = append(out, agentproto.SkillMeta{
			Name:    name,
			Path:    path,
			Enabled: true,
		})
	}
	return out
}

// configureAgentUserMessageSkillChips shows leading /command, $skill, and
// @mention tokens a user wrote as inline chips in their own messages, matching
// the composer's inline cards, and wires click and hover tooltips.
func (a *Controller) configureAgentUserMessageSkillChips(args userMessageInlineChipArgs) {
	opts := args.Opts
	if opts == nil {
		return
	}
	// Keep @path/to/file mentions in one Text run so InlineChip can match the full path.
	opts.Extensions = parser.Default &^ parser.ExtMentions
	a.setUserMessageInlineChipFunc(args)
	blk, proj, hasProj, serverID, engine := a.agentUserBlockContext(args.BlockID, args.Pv)
	effectiveRoot := args.ProjectRoot
	if effectiveRoot == "" && hasProj {
		effectiveRoot = proj.RootPath
	}

	prevClick := opts.OnTokenClick
	opts.OnTokenClick = func(c *ui.Context, tok markdown.InlineToken) {
		if tok.Kind == markdown.TokenSkill {
			switch {
			case strings.HasPrefix(tok.Raw, "$"):
				a.agentOpenUserMessageSkill(c, blk, args.Pv, proj, engine, tok)
			case strings.HasPrefix(tok.Raw, "@"):
				a.agentOpenUserMessageMention(c, args.BlockID, effectiveRoot, serverID, tok)
			case strings.HasPrefix(tok.Raw, "/"):
				// Commands are read-only badges in sent bubbles.
			}
			return
		}
		if prevClick != nil {
			prevClick(c, tok)
		}
	}
	prevPreview := opts.TokenPreview
	opts.TokenPreview = func(c *ui.Context, tok markdown.InlineToken) func(tip ui.Element) {
		if tok.Kind == markdown.TokenSkill {
			switch {
			case strings.HasPrefix(tok.Raw, "$"):
				return a.agentUserMessageSkillTip(c, blk, args.Pv, proj, engine, tok)
			case strings.HasPrefix(tok.Raw, "@"):
				return a.agentUserMessageMentionTip(c, effectiveRoot, tok)
			case strings.HasPrefix(tok.Raw, "/"):
				return a.agentUserMessageCommandTip(c, serverID, engine, tok)
			}
			return nil
		}
		if prevPreview != nil {
			return prevPreview(c, tok)
		}
		return nil
	}
}

func (a *Controller) setUserMessageInlineChipFunc(args userMessageInlineChipArgs) {
	opts, blockID, projectRoot, pv, p, tones, dark, staticMentions, staticSkills, staticText :=
		args.Opts, args.BlockID, args.ProjectRoot, args.Pv, args.P, args.Tones, args.Dark, args.StaticMentions, args.StaticSkills, args.StaticText
	if opts == nil {
		return
	}
	blk, proj, hasProj, serverID, engine := a.agentUserBlockContext(blockID, pv)
	effectiveRoot := projectRoot
	if effectiveRoot == "" && hasProj {
		effectiveRoot = proj.RootPath
	}
	staticCmd := ""
	staticFull := ""
	if pv == nil && staticText != "" && !args.NoCommand {
		staticCmd = a.agentUserMessageLeadingCommand(blockID, nil, staticText, staticSkills...)
		staticFull = strings.TrimLeft(staticText, " \t\r\n")
	}

	opts.InlineChip = func(text string) []markdown.InlineChip {
		if text == "" {
			return nil
		}
		mentions := staticMentions
		itemSkills := staticSkills
		leadingCmd := staticCmd
		trimmedFull := staticFull
		if pv != nil {
			mentions = pv.MdLayout.userChipMentions
			itemSkills = pv.MdLayout.userChipSkills
			leadingCmd = pv.MdLayout.userChipCommand
			trimmedFull = pv.MdLayout.userChipFullText
		}

		var chips []markdown.InlineChip
		accentFg, accentBg, accentBorder := agentAccentInlineChipColors(p, dark)

		if leadingCmd != "" {
			if start, end, ok := agentMatchLeadingUserCommand(text, leadingCmd, trimmedFull); ok {
				cmdName := strings.ToLower(strings.TrimPrefix(text[start:end], "/"))
				chips = append(chips, markdown.InlineChip{
					Raw:         text[start:end],
					Dest:        "command:" + cmdName,
					Start:       start,
					End:         end,
					Color:       accentFg,
					Background:  accentBg,
					Border:      accentBorder,
					BorderWidth: 0.5,
					Radius:      composerTokenChipRadius,
					PaddingX:    composerTokenChipPadX,
					PaddingY:    3,
					Weight:      agentSkillTokenWeight,
				})
			}
		}

		var byteAt []int
		runeBytes := func() []int {
			if byteAt != nil {
				return byteAt
			}
			runes := []rune(text)
			byteAt = make([]int, len(runes)+1)
			for i, r := range runes {
				byteAt[i+1] = byteAt[i] + utf8.RuneLen(r)
			}
			return byteAt
		}

		if strings.ContainsRune(text, '$') {
			var skills []agentproto.SkillMeta
			if hasProj && strings.TrimSpace(proj.ID) != "" {
				skills = a.paneSkills(blk, pv, proj.ID, engine)
			}
			skills = agentMergeSkillCatalogWithInputs(skills, itemSkills)
			if tokens := agentchat.ScanSkillTokens(text, skills); len(tokens) > 0 {
				offsets := runeBytes()
				for _, tok := range tokens {
					start, end := offsets[tok.Start], offsets[tok.End]
					if start >= end || end > len(text) {
						continue
					}
					chips = append(chips, markdown.InlineChip{
						Raw:         text[start:end],
						Dest:        tok.Path,
						Start:       start,
						End:         end,
						Color:       accentFg,
						Background:  accentBg,
						Border:      accentBorder,
						BorderWidth: 0.5,
						Radius:      composerTokenChipRadius,
						PaddingX:    composerTokenChipPadX,
						PaddingY:    3,
						Weight:      agentSkillTokenWeight,
					})
				}
			}
		}

		if strings.ContainsRune(text, '@') {
			var fileExists func(string) bool
			if effectiveRoot != "" && a != nil && a.gwMgr != nil {
				fileExists = func(absPath string) bool {
					exists, _ := a.gwMgr.AgentCachedFileExistsForServer(serverID, absPath)
					return exists
				}
			}
			if mTokens := agentScanInlineMentionTokens(text, effectiveRoot, mentions, fileExists); len(mTokens) > 0 {
				offsets := runeBytes()
				mentionFg, mentionBg, mentionBorder := agentMentionInlineChipColors(p, tones, dark)
				for _, tok := range mTokens {
					start, end := offsets[tok.Start], offsets[tok.End]
					if start >= end || end > len(text) {
						continue
					}
					dest := strings.TrimSpace(tok.Mention.Path)
					if dest == "" {
						dest = strings.TrimSpace(tok.Mention.Name)
					}
					chips = append(chips, markdown.InlineChip{
						Raw:         text[start:end],
						Dest:        dest,
						Start:       start,
						End:         end,
						Color:       mentionFg,
						Background:  mentionBg,
						Border:      mentionBorder,
						BorderWidth: 0.5,
						Radius:      composerTokenChipRadius,
						PaddingX:    composerTokenChipPadX,
						PaddingY:    3,
						Weight:      agentSkillTokenWeight,
					})
				}
			}
		}

		if len(chips) > 1 {
			slices.SortFunc(chips, func(x, y markdown.InlineChip) int {
				if x.Start != y.Start {
					return x.Start - y.Start
				}
				return x.End - y.End
			})
			filtered := chips[:0]
			for _, ch := range chips {
				if len(filtered) > 0 && ch.Start < filtered[len(filtered)-1].End {
					continue
				}
				filtered = append(filtered, ch)
			}
			chips = filtered
		}
		return chips
	}
}

func (a *Controller) agentOpenUserMessageMention(
	c *ui.Context, blockID, projectRoot, serverID string, tok markdown.InlineToken,
) {
	if a == nil || a.Host == nil {
		return
	}
	rawPath := strings.TrimSpace(tok.Dest)
	if rawPath == "" {
		rawPath = strings.TrimSpace(strings.TrimPrefix(tok.Raw, "@"))
	}
	if rawPath == "" || strings.Contains(rawPath, "://") {
		return
	}
	tgt, ok := kit.ParseFilePreviewTarget(rawPath, projectRoot)
	if !ok {
		return
	}
	tgt.ServerID = serverID
	a.Host.TouchHapticSelection(c)
	a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, tgt)
	c.Services().Invalidate()
}

func (a *Controller) agentUserMessageMentionTip(
	c *ui.Context, projectRoot string, tok markdown.InlineToken,
) func(tip ui.Element) {
	rawPath := strings.TrimSpace(tok.Dest)
	if rawPath == "" {
		rawPath = strings.TrimSpace(strings.TrimPrefix(tok.Raw, "@"))
	}
	if rawPath == "" {
		return nil
	}
	displayTip := rawPath
	if !strings.Contains(rawPath, "://") {
		if rel := kit.RelPath(projectRoot, rawPath); rel != "" {
			displayTip = rel
		}
	}
	name := strings.TrimPrefix(strings.TrimSpace(tok.Raw), "@")
	if name == "" {
		name = displayTip
	}
	if displayTip == name {
		displayTip = ""
	}
	return a.agentTokenTooltipCard(c, "@"+name, displayTip, false)
}

func (a *Controller) agentUserMessageCommandTip(
	c *ui.Context, serverID, engine string, tok markdown.InlineToken,
) func(tip ui.Element) {
	if a == nil || a.Host == nil {
		return nil
	}
	cmdName := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(tok.Raw), "/"))
	if cmdName == "" {
		return nil
	}
	tx := a.Host.Tx(c)
	desc := agentBuiltinSlashDesc(tx, cmdName)
	if desc == "" {
		for _, def := range a.State.ProviderStat.Catalog.SlashCommands(serverID, engine) {
			if agentNormalizeCommandName(def.Name) == cmdName {
				desc = strings.TrimSpace(def.Description)
				if desc == "" {
					desc = strings.TrimSpace(def.ArgumentHint)
				}
				break
			}
		}
	}
	if desc == "" {
		return nil
	}
	return a.agentTokenTooltipCard(c, "/"+cmdName, desc, true)
}

func agentBuiltinSlashDesc(tx locales.Messages, cmdName string) string {
	switch cmdName {
	case "compact":
		return tx.AgentSlashCompactDesc()
	case "new":
		return tx.AgentSlashNewDesc()
	case "clear":
		return tx.AgentSlashClearDesc()
	case "review":
		return tx.AgentSlashReviewDesc()
	case "hooks":
		return tx.AgentSlashHooksDesc()
	case "fork":
		return tx.AgentSlashForkDesc()
	case "btw":
		return tx.AgentSlashBtwDesc()
	case "rollback":
		return tx.AgentSlashRollbackDesc()
	case "goal":
		return tx.AgentSlashGoalDesc()
	case "orchestrator", "orc":
		return tx.AgentSlashOrchestratorDesc()
	case "swarm":
		return tx.AgentSlashSwarmDesc()
	default:
		return ""
	}
}

func (a *Controller) agentTokenTooltipCard(c *ui.Context, title, subtitle string, accentTitle bool) func(tip ui.Element) {
	t := c.Theme()
	p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.Host.AgentChatTones(t, p)
	surf := a.Host.AgentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 255
	titleCol := p.Text
	if accentTitle {
		titleCol = p.Accent
	}
	return func(tip ui.Element) {
		tip.MaxWidth(280).Padding(10, 12).Radius(10).
			Background(bg).Border(1, surf.PopoverBorder).
			Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24))
		tip.Column().Gap(6).MinWidth(160)
		tip.Children(func() {
			ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(titleCol).
				SingleLine().Ellipsis("…")
			if subtitle != "" {
				ui.Text(c, subtitle).FontSize(12.5).TextColor(tones.Secondary).LineHeight(1.4)
			}
		})
	}
}

// agentUserMessageSkill finds the skill a chip names, by the path the token
// carried, else by its name.
func (a *Controller) agentUserMessageSkill(blk *kit.UIBlock, pv *PaneView, projID, engine string, tok markdown.InlineToken, extra ...agentproto.SkillInput) (agentproto.SkillMeta, bool) {
	var skills []agentproto.SkillMeta
	if strings.TrimSpace(projID) != "" {
		skills = a.paneSkills(blk, pv, projID, engine)
	}
	skills = agentMergeSkillCatalogWithInputs(skills, extra)
	path := strings.TrimSpace(tok.Dest)
	name := strings.TrimSpace(strings.TrimPrefix(tok.Raw, "$"))
	bare := strings.TrimPrefix(strings.ToLower(name), "agents-skills:")
	for _, sk := range skills {
		if path != "" && strings.TrimSpace(sk.Path) == path {
			return sk, true
		}
	}
	for _, sk := range skills {
		if name == "" {
			continue
		}
		skLower := strings.ToLower(strings.TrimSpace(sk.Name))
		if skLower == strings.ToLower(name) || strings.TrimPrefix(skLower, "agents-skills:") == bare {
			return sk, true
		}
	}
	return agentproto.SkillMeta{}, false
}

func (a *Controller) agentOpenUserMessageSkill(
	c *ui.Context, blk *kit.UIBlock, pv *PaneView, proj agentproto.Project, engine string, tok markdown.InlineToken,
) {
	sk, ok := a.agentUserMessageSkill(blk, pv, proj.ID, engine, tok)
	path := strings.TrimSpace(tok.Dest)
	if ok && strings.TrimSpace(sk.Path) != "" {
		path = sk.Path
	}
	if path == "" {
		return
	}
	a.Host.TouchHapticSelection(c)
	agentOpenSkillPreview(a, blk, proj, path)
	c.Services().Invalidate()
}

func (a *Controller) agentUserMessageSkillTip(
	c *ui.Context, blk *kit.UIBlock, pv *PaneView, proj agentproto.Project, engine string, tok markdown.InlineToken,
) func(tip ui.Element) {
	var extra []agentproto.SkillInput
	if pv != nil {
		extra = pv.MdLayout.userChipSkills
	}
	sk, ok := a.agentUserMessageSkill(blk, pv, proj.ID, engine, tok, extra...)
	if !ok {
		return nil
	}
	desc := strings.TrimSpace(sk.Description)
	if desc == "" {
		desc = strings.TrimSpace(sk.ShortDescription)
	}
	return a.agentTokenTooltipCard(c, "$"+sk.Name, desc, true)
}
