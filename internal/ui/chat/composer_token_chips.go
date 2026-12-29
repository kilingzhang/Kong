package chat

import (
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

const (
	composerTokenChipPadX   float32 = 7
	composerTokenChipPadY   float32 = 4
	composerTokenChipRadius float32 = 7
)

// inlineLegacyAgentComposerSkills folds skill chips restored from older
// drafts, queued turns, and session snapshots into the draft as normal
// inline skill tokens.
func inlineLegacyAgentComposerSkills(pv *PaneView) {
	if pv == nil || len(pv.SelectedSkills) == 0 {
		return
	}
	catalog := make([]agentproto.SkillMeta, 0, len(pv.SelectedSkills))
	for _, sk := range pv.SelectedSkills {
		catalog = append(catalog, agentproto.SkillMeta{Name: sk.Name, Path: sk.Path, Enabled: true})
	}
	present := make(map[string]bool, len(pv.SelectedSkills))
	for _, tok := range agentchat.ScanSkillTokens(pv.Draft, catalog) {
		present[strings.ToLower(tok.Name)] = true
	}
	var missing []string
	seen := make(map[string]bool, len(pv.SelectedSkills))
	for _, sk := range pv.SelectedSkills {
		name := strings.TrimSpace(sk.Name)
		key := strings.ToLower(name)
		if name == "" || present[key] || seen[key] {
			continue
		}
		seen[key] = true
		missing = append(missing, name)
	}
	if len(missing) > 0 {
		draft := strings.TrimRight(pv.Draft, " \t")
		for _, name := range missing {
			if draft != "" && !strings.HasSuffix(draft, "\n") {
				draft += " "
			}
			draft += "$" + name + " "
		}
		pv.Draft = draft
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: draft}
	}
	pv.SelectedSkills = nil
}

// agentComposerDraftHasSkill reports whether the draft already names the
// skill outside the trigger being replaced, so choosing it again does not
// write a second $skill token.
func agentComposerDraftHasSkill(draft, name string, triggerStart, triggerEnd int) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	catalog := []agentproto.SkillMeta{{Name: name, Enabled: true}}
	for _, tok := range agentchat.ScanSkillTokens(draft, catalog) {
		if tok.Start >= triggerStart && tok.End <= triggerEnd {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(tok.Name), name) {
			return true
		}
	}
	return false
}

type composerTokenChipKind uint8

const (
	composerChipCommand composerTokenChipKind = iota
	composerChipSkill
	composerChipMention
	composerChipTask
)

type agentComposerTokenChip struct {
	Start int
	End   int
	Text  string
	TextW float32
	TextH float32
	CardW float32
	CardH float32
	Kind  composerTokenChipKind
}

// selection snaps an interior endpoint outward so mouse selections and caret
// motion treat a settled token card as an atomic inline unit.
func (chip agentComposerTokenChip) selection(anchor, caret int) (int, int) {
	if anchor == caret && chip.Start < caret && caret < chip.End {
		return chip.End, chip.End
	}
	from, to := min(anchor, caret), max(anchor, caret)
	if chip.Start < from && from < chip.End {
		from = chip.Start
	}
	if chip.Start < to && to < chip.End {
		to = chip.End
	}
	if anchor > caret {
		return to, from
	}
	return from, to
}

type agentComposerTokenChipArgs struct {
	T       *ui.Theme
	P       kit.Palette
	Tones   kit.AgentTones
	Blk     *kit.UIBlock
	Pv      *PaneView
	Proj    agentproto.Project
	HasProj bool
	Trig    AgentComposerTrigger
}

// snapAgentComposerTokenChipSelection moves a caret clicked inside a settled
// token card to its outer edge before trigger detection runs, preventing the
// completion popup from flashing when clicking a card.
func (a *Controller) snapAgentComposerTokenChipSelection(in ui.Element, args agentComposerTokenChipArgs) {
	if args.Pv == nil || args.Blk == nil {
		return
	}
	runes := []rune(args.Pv.Draft)
	var settled []agentComposerTokenChip
	for _, chip := range a.agentComposerTokenChipRanges(args.Pv.Draft, args) {
		// Leave a trailing $skill or @mention unlocked until trigger state
		// decides whether the completion popup owns it.
		if (chip.Kind == composerChipSkill || chip.Kind == composerChipMention) && chip.End == len(runes) {
			continue
		}
		settled = append(settled, chip)
	}
	if len(settled) == 0 {
		return
	}
	anchor, caret := in.TextAnchorCaret()
	from, to := anchor, caret
	for _, chip := range settled {
		from, to = chip.selection(from, to)
	}
	if from != anchor || to != caret {
		in.SetTextSelection(from, to)
	}
}

// renderAgentComposerTokenChips turns every settled command and skill token in
// the draft into an inline-object card with symmetric padding while keeping the
// raw token text and trailing separator space intact for editing and submit.
func (a *Controller) renderAgentComposerTokenChips(
	c *ui.Context, body, in ui.Element, args agentComposerTokenChipArgs,
) []agentComposerTokenChip {
	if c == nil || args.Pv == nil || args.Blk == nil {
		return nil
	}
	pv := args.Pv
	chips := a.agentComposerTokenChipRanges(pv.Draft, args)
	if len(chips) == 0 {
		pv.ComposerChips.Rects = pv.ComposerChips.Rects[:0]
		return nil
	}

	fontSize := a.Host.ContentFontSize()
	ranges := a.measureAgentComposerTokenChips(c, in, chips, args.T, fontSize)
	in.TextRanges(ranges...)

	anchor, caret := in.TextAnchorCaret()
	from, to := anchor, caret
	for _, chip := range chips {
		from, to = chip.selection(from, to)
	}
	if from != anchor || to != caret {
		in.SetTextSelection(from, to)
	}

	dark := args.T != nil && args.T.Dark
	tones := args.Tones
	if tones == (kit.AgentTones{}) && a.Host != nil && args.T != nil {
		tones = a.Host.AgentChatTones(args.T, args.P)
	}
	accentFg, accentBg, accentBorder := agentAccentInlineChipColors(args.P, dark)
	accentStyle := composerTokenChipStyle{
		fontSize:  fontSize,
		textColor: accentFg,
		fill:      accentBg,
		border:    accentBorder,
	}
	mentionFg, mentionBg, mentionBorder := agentMentionInlineChipColors(args.P, tones, dark)
	mentionStyle := composerTokenChipStyle{
		fontSize:  fontSize,
		textColor: mentionFg,
		fill:      mentionBg,
		border:    mentionBorder,
	}
	// The body paints before its children, which places the card fill and
	// label under the input's selection highlight and caret.
	body.Draw(func(pt *ui.Painter, bodyBox ui.Rect) {
		drawAll := func() {
			rects := pv.ComposerChips.Rects[:0]
			for _, chip := range chips {
				chipStyle := accentStyle
				if chip.Kind == composerChipMention || chip.Kind == composerChipTask {
					chipStyle = mentionStyle
				}
				for _, r := range in.TextRangeRects(chip.Start, chip.Start+1) {
					if r.W <= 1 || r.H <= 1 {
						continue
					}
					card := drawAgentComposerTokenChipCard(pt, chip, r, bodyBox, chipStyle)
					rects = append(rects, card)
					break
				}
			}
			pv.ComposerChips.Rects = rects
		}
		if bodyBox.W > 0 && bodyBox.H > 0 {
			pt.Clip(bodyBox, 0, drawAll)
			return
		}
		drawAll()
	})
	return chips
}

func (a *Controller) measureAgentComposerTokenChips(
	c *ui.Context, in ui.Element, chips []agentComposerTokenChip, theme *ui.Theme, fontSize float32,
) []ui.TextRange {
	fontFamily := ""
	if theme != nil {
		fontFamily = theme.Font
	}
	metrics := (ui.Font{Family: fontFamily, Size: fontSize}).Metrics()
	objAscent := metrics.Ascent + composerTokenChipPadY
	objDescent := metrics.Descent + composerTokenChipPadY
	maxCardW := in.Bounds().W
	ranges := make([]ui.TextRange, 0, len(chips)*2)
	for i := range chips {
		chip := &chips[i]
		tw, th := c.MeasureText(0, ui.Span{Text: chip.Text, Size: fontSize, Weight: agentSkillTokenWeight})
		chip.TextW = tw
		chip.TextH = th
		chip.CardW = float32(math.Ceil(float64(tw))) + 2*composerTokenChipPadX
		if maxCardW > 2*composerTokenChipPadX+1 && chip.CardW > maxCardW {
			chip.CardW = maxCardW
		}
		chip.CardH = th + 2*composerTokenChipPadY
		ranges = append(ranges, ui.TextRange{
			Start:         chip.Start,
			End:           chip.Start + 1,
			ObjectWidth:   chip.CardW,
			ObjectHeight:  objAscent,
			ObjectDescent: objDescent,
		})
		if chip.Start+1 < chip.End {
			ranges = append(ranges, ui.TextRange{
				Start:  chip.Start + 1,
				End:    chip.End,
				Size:   0.0001,
				Hidden: true,
			})
		}
	}
	return ranges
}

type composerTokenChipStyle struct {
	fontSize  float32
	textColor ui.Color
	fill      ui.Color
	border    ui.Color
}

func drawAgentComposerTokenChipCard(
	pt *ui.Painter, chip agentComposerTokenChip, r, inBox ui.Rect, style composerTokenChipStyle,
) ui.Rect {
	cardH := chip.CardH
	if cardH <= 0 {
		cardH = r.H
	}
	cardY := r.Y + (r.H-cardH)/2
	if r.H < cardH-0.5 && inBox.H > 0 {
		if r.Y <= inBox.Y+0.5 {
			cardY = r.Y + r.H - cardH
		} else if r.Y+r.H >= inBox.Y+inBox.H-0.5 {
			cardY = r.Y
		}
	}
	card := ui.Rect{X: r.X, Y: cardY, W: chip.CardW, H: cardH}
	pt.Fill(card, style.fill, composerTokenChipRadius)
	pt.Stroke(card, style.border, composerTokenChipRadius, 0.5)

	textY := card.Y + (card.H-chip.TextH)/2
	span := ui.Span{
		Text:   chip.Text,
		Size:   style.fontSize,
		Weight: agentSkillTokenWeight,
		Color:  style.textColor,
	}
	if chip.TextW+2*composerTokenChipPadX > card.W+0.5 {
		inner := ui.Rect{
			X: card.X + composerTokenChipPadX,
			Y: card.Y,
			W: max(float32(0), card.W-2*composerTokenChipPadX),
			H: card.H,
		}
		pt.Clip(inner, 0, func() {
			pt.RichText(inner.X, textY, 0, span)
		})
		return card
	}
	textX := card.X + (card.W-chip.TextW)/2
	pt.RichText(textX, textY, 0, span)
	return card
}

// handleComposerTokenChipKey keeps caret motion and deletion atomic across
// inline command and skill token cards.
func (a *Controller) handleComposerTokenChipKey(
	k ui.TextKey, draft string, chips []agentComposerTokenChip, args agentComposerTokenChipArgs,
) bool {
	text := k.Text()
	if text != draft {
		chips = a.agentComposerTokenChipRanges(text, args)
	}
	anchor, caret := k.Selection()
	for _, chip := range chips {
		from, to := chip.selection(anchor, caret)
		if from != anchor || to != caret {
			k.SetSelection(from, to)
			anchor, caret = from, to
		}
	}

	mods := k.Mods &^ ui.Shift
	if mods == 0 || mods == ui.Alt || mods == ui.Ctrl {
		extend := k.Mods&ui.Shift != 0
		word := mods != 0
		var runes []rune
		if word {
			runes = []rune(text)
		}
		for _, chip := range chips {
			after := caret == chip.End || word && caret > chip.End && composerCitationWordGap(runes[chip.End:caret])
			before := caret == chip.Start || word && caret < chip.Start && composerCitationWordGap(runes[caret:chip.Start])
			switch k.Key {
			case ui.KeyLeft, ui.KeyRight:
				if anchor != caret && !extend {
					break
				}
				next := caret
				if k.Key == ui.KeyLeft && after {
					next = chip.Start
				}
				if k.Key == ui.KeyRight && before {
					next = chip.End
				}
				if next != caret {
					if !extend {
						anchor = next
					}
					k.SetSelection(anchor, next)
					return true
				}
			case ui.KeyBackspace, ui.KeyDelete:
				if anchor == caret && (k.Key == ui.KeyBackspace && after ||
					k.Key == ui.KeyDelete && before) {
					k.SetSelection(min(chip.Start, caret), max(chip.End, caret))
					return false
				}
			}
		}
	}
	return false
}

func (a *Controller) agentComposerTokenChipRanges(draft string, args agentComposerTokenChipArgs) []agentComposerTokenChip {
	if draft == "" || args.Blk == nil || args.Pv == nil {
		return nil
	}
	runes := []rune(draft)
	var chips []agentComposerTokenChip
	engine := a.effectivePaneEngine(args.Blk, args.Pv)
	if strings.Contains(draft, "$") {
		var skills []agentproto.SkillMeta
		if args.HasProj && args.Proj.ID != "" {
			skills = a.paneSkills(args.Blk, args.Pv, args.Proj.ID, engine)
		}
		skills = agentMergeSkillCatalogWithInputs(skills, args.Pv.SelectedSkills)
		for _, tok := range agentchat.ScanSkillTokens(draft, skills) {
			// Skip an actively typed trailing $skill while its popup is open so
			// longer names sharing a prefix remain editable.
			if args.Trig.Kind == "$" && args.Trig.Start == tok.Start && tok.End == len(runes) {
				continue
			}
			if tok.Start < 0 || tok.End > len(runes) || tok.Start >= tok.End {
				continue
			}
			chips = append(chips, agentComposerTokenChip{
				Start: tok.Start,
				End:   tok.End,
				Text:  string(runes[tok.Start:tok.End]),
				Kind:  composerChipSkill,
			})
		}
	}
	if strings.Contains(draft, "@") {
		projectRoot := ""
		if args.HasProj {
			projectRoot = args.Proj.RootPath
		}
		var fileExists func(string) bool
		if projectRoot != "" && a.gwMgr != nil {
			fileExists = func(absPath string) bool {
				exists, _ := a.gwMgr.AgentCachedFileExistsForServer(a.FileServerID(args.Blk.ID, absPath), absPath)
				return exists
			}
		}
		for _, tok := range agentScanInlineMentionTokens(draft, projectRoot, a.withBotApps(args.Blk, args.Pv.Mentions), fileExists) {
			if args.Trig.Kind == "@" && args.Trig.Start == tok.Start && tok.End == len(runes) {
				continue
			}
			if tok.Start < 0 || tok.End > len(runes) || tok.Start >= tok.End {
				continue
			}
			chips = append(chips, agentComposerTokenChip{
				Start: tok.Start,
				End:   tok.End,
				Text:  string(runes[tok.Start:tok.End]),
				Kind:  composerChipMention,
			})
		}
	}
	chips = append(chips, a.composerTaskChips(draft)...)
	for _, chip := range a.agentComposerCommandChips(draft, a.paneExecutionServerID(args.Blk, args.Pv), engine) {
		chip.Text = string(runes[chip.Start:chip.End])
		chip.Kind = composerChipCommand
		chips = append(chips, chip)
	}
	if len(chips) > 1 {
		slices.SortFunc(chips, func(x, y agentComposerTokenChip) int {
			if x.Start != y.Start {
				return x.Start - y.Start
			}
			return x.End - y.End
		})
		filtered := chips[:0]
		for _, chip := range chips {
			if len(filtered) > 0 && chip.Start < filtered[len(filtered)-1].End {
				continue
			}
			filtered = append(filtered, chip)
		}
		chips = filtered
	}
	return chips
}

// composerTaskChips are the full names of tasks in a draft, as a # writes them:
// what the sent message shows as links.
func (a *Controller) composerTaskChips(draft string) (chips []agentComposerTokenChip) {
	for _, readings := range kit.ScanTextTasks(draft) {
		for _, at := range readings {
			name := draft[at.Start:at.End]
			if _, ok := a.Host.TaskNamed(name); !ok {
				continue
			}
			start := utf8.RuneCountInString(draft[:at.Start])
			chips = append(chips, agentComposerTokenChip{
				Start: start, End: start + utf8.RuneCountInString(name), Text: name, Kind: composerChipTask,
			})
			break
		}
	}
	return chips
}

// agentComposerCommandChips recognizes a leading "/command" followed by
// whitespace, and the command paired with it when that comes next. A bare
// command word belongs to the completion popup; only the form that can carry
// an argument reads as a settled token.
func (a *Controller) agentComposerCommandChips(draft, serverID, engine string) []agentComposerTokenChip {
	start, end, name, ok := agentComposerCommandToken(draft)
	if !ok || !a.agentComposerCommandKnown(name, serverID, engine) {
		return nil
	}
	chips := []agentComposerTokenChip{{Start: start, End: end}}
	if cmd, known := agentBuiltinSlashCommand(name); known && cmd.pairs != "" {
		next, stop, second, ok := agentComposerCommandToken(string([]rune(draft)[end:]))
		if ok && second == string(cmd.pairs) {
			chips = append(chips, agentComposerTokenChip{Start: end + next, End: end + stop})
		}
	}
	return chips
}

// agentComposerCommandToken finds a leading "/command" that is followed by
// whitespace. A bare command word belongs to the completion popup; only the
// form that can carry an argument reads as a settled token.
func agentComposerCommandToken(draft string) (start, stop int, name string, ok bool) {
	runes := []rune(draft)
	i := 0
	for i < len(runes) && unicode.IsSpace(runes[i]) {
		i++
	}
	if i >= len(runes) || runes[i] != '/' {
		return 0, 0, "", false
	}
	stop = i + 1
	for stop < len(runes) && agentIsCommandNameRune(runes[stop]) {
		stop++
	}
	if stop == i+1 || stop >= len(runes) || !unicode.IsSpace(runes[stop]) {
		return 0, 0, "", false
	}
	return i, stop, strings.ToLower(string(runes[i+1 : stop])), true
}

func agentIsCommandNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == ':'
}

func agentNormalizeCommandName(raw string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
}

func (a *Controller) agentComposerCommandKnown(name, serverID, engine string) bool {
	if name == "" {
		return false
	}
	if _, ok := agentBuiltinSlashCommand(name); ok {
		return true
	}
	for _, def := range a.State.ProviderStat.Catalog.SlashCommands(serverID, engine) {
		if agentNormalizeCommandName(def.Name) == name {
			return true
		}
	}
	switch engine {
	case agentproto.EngineClaude:
		for _, raw := range a.Host.ClaudeSlashCommandsForServer(serverID) {
			if agentNormalizeCommandName(raw) == name {
				return true
			}
		}
	case agentproto.EngineAntigravity:
		for _, raw := range a.Host.AntigravitySlashCommandsForServer(serverID) {
			if agentNormalizeCommandName(raw) == name {
				return true
			}
		}
	}
	return false
}
