package chat

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// The pieces of a message that stand in the message box as one thing: quotes of
// answers, files and chats, and the commands, skills, files and tasks it names.

const (
	composerTokenChipPadX   float32 = 7
	composerTokenChipPadY   float32 = 4
	composerTokenChipRadius float32 = 7
)

type composerChipKind uint8

const (
	composerChipCommand composerChipKind = iota
	composerChipSkill
	composerChipMention
	composerChipTask
	composerChipQuote // of an answer, a file or another chat
)

// composerChip is such a piece, runes Start to End of the message.
type composerChip struct {
	Start, End int
	Kind       composerChipKind
	// Text is what it shows.
	Text string
	// Ref is what a quote refers to, and Label its name in full.
	Ref   AgentPromptReference
	Label string
	// Width is how wide it stands in its line, chrome what of that a quote's
	// icon and buttons take, and textW and textH the size of its text.
	Width, chrome, textW, textH float32
}

// selection takes an end of the selection that lies within the chip to its
// edge.
func (chip composerChip) selection(anchor, caret int) (int, int) {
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

// outsideChips is the selection with no end of it within a chip.
func outsideChips(chips []composerChip, anchor, caret int) (int, int) {
	for _, chip := range chips {
		anchor, caret = chip.selection(anchor, caret)
	}
	return anchor, caret
}

// composerChipsIn is what the names in a message are looked up by.
type composerChipsIn struct {
	Blk     *kit.UIBlock
	Pv      *PaneView
	Proj    agentproto.Project
	HasProj bool
	// Trig is the word that a list is open for.
	Trig AgentComposerTrigger
}

// composerChips are the chips of a message, in its order.
func (a *Controller) composerChips(draft string, in composerChipsIn) []composerChip {
	chips := a.tokenChips(draft, in)
	for _, ref := range CollectAgentPromptReferences(draft) {
		start, end := AssistantCitationByteRangeToRune(draft, ref.Start, ref.End)
		chip := composerChip{Start: start, End: end, Kind: composerChipQuote, Ref: ref, Label: a.agentPromptReferenceLabel(a.Host.Tx(), ref)}
		if chip.Text = chip.Label; ref.Session != nil {
			chip.Text = "· " + ref.Session.displayTitle(a.Host.Tx())
		}
		// Whatever is written in a quote is part of it.
		chips = slices.DeleteFunc(chips, func(c composerChip) bool { return c.Kind != composerChipQuote && c.Start < end && start < c.End })
		chips = append(chips, chip)
	}
	slices.SortFunc(chips, func(x, y composerChip) int { return cmp.Or(cmp.Compare(x.Start, y.Start), cmp.Compare(x.End, y.End)) })
	return chips
}

// tokenChips are the commands, skills, files and tasks that draft names.
func (a *Controller) tokenChips(draft string, in composerChipsIn) []composerChip {
	if draft == "" || in.Blk == nil || in.Pv == nil {
		return nil
	}
	runes := []rune(draft)
	var chips []composerChip
	engine := a.effectivePaneEngine(in.Blk, in.Pv)
	if strings.Contains(draft, "$") {
		var skills []agentproto.SkillMeta
		if in.HasProj && in.Proj.ID != "" {
			skills = a.paneSkills(in.Blk, in.Pv, in.Proj.ID, engine)
		}
		skills = agentMergeSkillCatalogWithInputs(skills, in.Pv.SelectedSkills)
		for _, tok := range agentchat.ScanSkillTokens(draft, skills) {
			// Skip an actively typed trailing $skill while its popup is open so
			// longer names sharing a prefix remain editable.
			if in.Trig.Kind == "$" && in.Trig.Start == tok.Start && tok.End == len(runes) {
				continue
			}
			if tok.Start < 0 || tok.End > len(runes) || tok.Start >= tok.End {
				continue
			}
			chips = append(chips, composerChip{
				Start: tok.Start,
				End:   tok.End,
				Text:  string(runes[tok.Start:tok.End]),
				Kind:  composerChipSkill,
			})
		}
	}
	if strings.Contains(draft, "@") {
		projectRoot := ""
		if in.HasProj {
			projectRoot = in.Proj.RootPath
		}
		var fileExists func(string) bool
		if projectRoot != "" && a.gwMgr != nil {
			fileExists = func(absPath string) bool {
				exists, _ := a.gwMgr.AgentCachedFileExistsForServer(a.FileServerID(in.Blk.ID, absPath), absPath)
				return exists
			}
		}
		for _, tok := range agentScanInlineMentionTokens(draft, projectRoot, a.withBotApps(in.Blk, in.Pv.Mentions), fileExists) {
			if in.Trig.Kind == "@" && in.Trig.Start == tok.Start && tok.End == len(runes) {
				continue
			}
			if tok.Start < 0 || tok.End > len(runes) || tok.Start >= tok.End {
				continue
			}
			chips = append(chips, composerChip{
				Start: tok.Start,
				End:   tok.End,
				Text:  string(runes[tok.Start:tok.End]),
				Kind:  composerChipMention,
			})
		}
	}
	chips = append(chips, a.composerTaskChips(draft)...)
	for _, chip := range a.agentComposerCommandChips(draft, a.paneExecutionServerID(in.Blk, in.Pv), engine) {
		chip.Text = string(runes[chip.Start:chip.End])
		chip.Kind = composerChipCommand
		chips = append(chips, chip)
	}
	if len(chips) > 1 {
		slices.SortFunc(chips, func(x, y composerChip) int {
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
func (a *Controller) composerTaskChips(draft string) (chips []composerChip) {
	for _, readings := range kit.ScanTextTasks(draft) {
		for _, at := range readings {
			name := draft[at.Start:at.End]
			if _, ok := a.Host.TaskNamed(name); !ok {
				continue
			}
			start := utf8.RuneCountInString(draft[:at.Start])
			chips = append(chips, composerChip{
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
func (a *Controller) agentComposerCommandChips(draft, serverID, engine string) []composerChip {
	start, end, name, ok := agentComposerCommandToken(draft)
	if !ok || !a.agentComposerCommandKnown(name, serverID, engine) {
		return nil
	}
	chips := []composerChip{{Start: start, End: end}}
	if cmd, known := agentBuiltinSlashCommand(name); known && cmd.pairs != "" {
		next, stop, second, ok := agentComposerCommandToken(string([]rune(draft)[end:]))
		if ok && second == string(cmd.pairs) {
			chips = append(chips, composerChip{Start: end + next, End: end + stop})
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

// chipKey keeps the caret and what is deleted to whole chips. chips are those of
// draft; the keys may be ahead of it.
func (a *Controller) chipKey(k ui.TextKey, draft string, chips []composerChip, in composerChipsIn) bool {
	text := k.Text()
	if text != draft {
		chips = a.composerChips(text, in)
	}
	if len(chips) == 0 {
		return false
	}
	anchor, caret := k.Selection()
	if from, to := outsideChips(chips, anchor, caret); from != anchor || to != caret {
		k.SetSelection(from, to)
		anchor, caret = from, to
	}
	mods := k.Mods &^ ui.Shift
	if mods != 0 && mods != ui.Alt && mods != ui.Ctrl {
		return false
	}
	extend, word := k.Mods&ui.Shift != 0, mods != 0
	var runes []rune
	if word {
		runes = []rune(text)
	}
	for _, chip := range chips {
		after := caret == chip.End || word && caret > chip.End && noWordIn(runes[chip.End:caret])
		before := caret == chip.Start || word && caret < chip.Start && noWordIn(runes[caret:chip.Start])
		switch k.Key {
		case ui.KeyLeft, ui.KeyRight:
			if anchor != caret && !extend {
				continue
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
			if anchor == caret && (k.Key == ui.KeyBackspace && after || k.Key == ui.KeyDelete && before) {
				// The box deletes the selection as an edit of its own, to be undone.
				k.SetSelection(min(chip.Start, caret), max(chip.End, caret))
				return false
			}
		}
	}
	return false
}

func noWordIn(runes []rune) bool {
	return !slices.ContainsFunc(runes, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' })
}

// chipSizes are the sizes that the chips of a message box share.
type chipSizes struct {
	font, icon, button, gap float32
	// most is how wide the text box is, 0 for not laid out yet.
	most float32
}

func (b composer) chipSizes(most float32) chipSizes {
	size := b.Host.ContentFontSize()
	z := chipSizes{font: size, icon: min(14, size), gap: 3, most: most}
	z.button = z.icon + z.gap
	if kit.UsesTouchControls() {
		z.button = max(z.button, 22)
	}
	return z
}

// measure finds how wide chip stands.
func (z chipSizes) measure(chip *composerChip) {
	if chip.Kind != composerChipQuote {
		text := ui.ShapeText(chip.Text, s.Of(s.FontSize(z.font), s.FontWeight(agentSkillTokenWeight)), 0)
		chip.textW, chip.textH = text.Width, text.Height
		chip.Width = float32(math.Ceil(float64(text.Width))) + 2*composerTokenChipPadX
		if z.most > 2*composerTokenChipPadX+1 {
			chip.Width = min(chip.Width, z.most)
		}
		return
	}
	switch buttons := quoteButtons(chip.Ref); {
	case chip.Ref.Session != nil:
		chip.chrome = z.icon + z.gap
	default:
		chip.chrome = z.icon + z.gap + float32(buttons)*(z.button+z.gap)
	}
	most := float32(260)
	if z.most > 0 {
		most = min(most, z.most)
	}
	chip.Width = min(most, chip.chrome+wordWidth(chip.Text, z.font, kit.WeightMedium))
}

// quoteButtons is how many buttons a quote has after its name: one for a comment
// on it, and for a picture to draw on or a sound to play one more.
func quoteButtons(ref AgentPromptReference) int {
	if m, ok := quotedMedia(ref); ok && (composerImageCitationEditable(m) || composerAudioCitationPlayable(m)) {
		return 2
	}
	return 1
}

// quotedMedia is the picture, the sound or the video that ref quotes as a file.
func quotedMedia(ref AgentPromptReference) (agentproto.MediaInput, bool) {
	if ref.Session != nil || !ref.Citation.IsFile() {
		return agentproto.MediaInput{}, false
	}
	return AgentCitationToMedia(ref.Citation)
}

func composerImageCitationEditable(m agentproto.MediaInput) bool {
	if m.Kind != agentproto.MediaKindLocalImage && m.Kind != agentproto.MediaKindImage {
		return false
	}
	return strings.TrimSpace(m.Path) != "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:image/")
}

func composerAudioCitationPlayable(m agentproto.MediaInput) bool {
	if m.Kind != agentproto.MediaKindLocalAudio && m.Kind != agentproto.MediaKindAudio {
		return false
	}
	return strings.TrimSpace(AgentMediaItemSource(m)) != ""
}

// chipRanges have the text box leave room for the chips: the first rune of each
// takes it, and the rest shows nothing.
func chipRanges(chips []composerChip, font ui.Font) []ui.TextRange {
	out := make([]ui.TextRange, 0, 2*len(chips))
	high := font.Metrics()
	for _, chip := range chips {
		var pad float32
		if chip.Kind != composerChipQuote {
			pad = composerTokenChipPadY
		}
		out = append(out, ui.TextRange{Start: chip.Start, End: chip.Start + 1, ObjectWidth: chip.Width, ObjectHeight: high.Ascent + pad, ObjectDescent: high.Descent + pad})
		if chip.Start+1 < chip.End {
			out = append(out, ui.TextRange{Start: chip.Start + 1, End: chip.End, Size: .0001, Hidden: true})
		}
	}
	return out
}
