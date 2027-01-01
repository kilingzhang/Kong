package chat

import (
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func agentAccentInlineChipColors(p kit.Palette, dark bool) (fg, bg, border s.Color) {
	return p.Accent,
		p.Accent.Alpha(kit.MapBoolFloat(dark, 0.15, 0.08)),
		p.Accent.Alpha(kit.MapBoolFloat(dark, 0.32, 0.22))
}

func agentMentionInlineChipColors(p kit.Palette, tones kit.AgentTones, dark bool) (fg, bg, border s.Color) {
	return p.Text.Alpha(kit.MapBoolFloat(dark, 0.92, 0.88)), tones.CardBg, tones.CardBorder
}

// sentWords is a text of the user, with what its message names.
type sentWords struct {
	Text     string
	Mentions []agentproto.MentionInput
	Skills   []agentproto.SkillInput
	// Inner says that the text is not the beginning of its message, which is
	// where a command is.
	Inner bool
}

// sentNames shows the command, the skills and the files a text of the user names
// as the chips they were in the message box.
type sentNames struct {
	look
	at    textPlace
	words func() sentWords
	known *ui.Signal[namesKnown]
	rev   *ui.Signal[int]
}

// namesKnown is what there is of the things a text may name.
type namesKnown struct {
	words  sentWords
	root   string
	cmd    string // as it is written, "/review"
	skills []agentproto.SkillMeta
	files  []string
}

func (l look) sentNames(at textPlace, words func() sentWords) *sentNames {
	n := &sentNames{
		look: l, at: at, words: words, rev: ui.NewSignal(0).OwnedWrite(),
		known: ui.NewSignalFunc(namesKnown{}, func(a, b namesKnown) bool { return reflect.DeepEqual(a, b) }).OwnedWrite(),
	}
	live.Sync(func() {
		if now := n.look.namesOf(at, words()); !reflect.DeepEqual(now, n.known.Peek()) {
			n.known.Set(now)
			n.rev.Set(n.rev.Peek() + 1)
		}
	})
	return n
}

// namesOf looks up what a text may name, and asks for what is not known yet.
func (a *Controller) namesOf(at textPlace, words sentWords) namesKnown {
	blk, proj, hasProj, engine := a.agentUserBlockContext(at.Block, at.Pv)
	now := namesKnown{words: words, root: at.Root}
	if now.root == "" && hasProj {
		now.root = proj.RootPath
	}
	if !words.Inner {
		now.cmd = a.agentUserMessageLeadingCommand(at.Block, at.Pv, words.Text, words.Skills...)
	}
	if strings.ContainsRune(words.Text, '$') {
		if hasProj && strings.TrimSpace(proj.ID) != "" {
			now.skills = a.paneSkills(blk, at.Pv, proj.ID, engine)
		}
		now.skills = agentMergeSkillCatalogWithInputs(now.skills, words.Skills)
	}
	if now.root != "" && a.gwMgr != nil && strings.ContainsRune(words.Text, '@') {
		agentScanInlineMentionTokens(words.Text, now.root, words.Mentions, func(path string) bool {
			there, _ := a.gwMgr.AgentCachedFileExistsForServer(a.FileServerID(at.Block, path), path)
			if there && !slices.Contains(now.files, path) {
				now.files = append(now.files, path)
			}
			return there
		})
	}
	return now
}

func (a *Controller) agentUserBlockContext(blockID string, pv *PaneView) (blk *kit.UIBlock, proj agentproto.Project, hasProj bool, engine string) {
	if a != nil && a.Host != nil {
		if wl := a.Host.EnsureLayout(); wl != nil && blockID != "" {
			blk = wl.Blocks[blockID]
		}
		if blk != nil {
			proj, hasProj = a.AgentPaneProject(blk)
			engine = a.effectivePaneEngine(blk, pv)
		}
	}
	return blk, proj, hasProj, engine
}

func (a *Controller) agentUserMessageLeadingCommand(blockID string, pv *PaneView, text string, itemSkills ...agentproto.SkillInput) string {
	start, end, name, ok := agentComposerCommandToken(text)
	if !ok {
		return ""
	}
	blk, proj, hasProj, engine := a.agentUserBlockContext(blockID, pv)
	bare := strings.TrimPrefix(name, "agents-skills:")
	isSkill := func(named string) bool {
		named = strings.ToLower(strings.TrimSpace(named))
		return named == name || strings.TrimPrefix(named, "agents-skills:") == bare
	}
	known := a.agentComposerCommandKnown(name, a.paneExecutionServerID(blk, pv), engine) ||
		slices.ContainsFunc(itemSkills, func(sk agentproto.SkillInput) bool { return isSkill(sk.Name) })
	if !known && hasProj && strings.TrimSpace(proj.ID) != "" && strings.Contains(name, ":") {
		known = slices.ContainsFunc(a.paneSkills(blk, pv, proj.ID, engine), func(sk agentproto.SkillMeta) bool { return isSkill(sk.Name) })
	}
	if !known {
		return ""
	}
	return string([]rune(text)[start:end])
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

// sentName is one of the things named, as it is written and with the path it has.
type sentName struct{ raw, path string }

// A chip is a link to an address of its own.
const sentNameScheme = "named:"

func (n sentName) address() string { return sentNameScheme + n.raw + "\n" + n.path }

func sentNameAt(address string) (n sentName, ok bool) {
	rest, ok := strings.CutPrefix(address, sentNameScheme)
	if ok {
		n.raw, n.path, ok = strings.Cut(rest, "\n")
	}
	return n, ok
}

func isSentName(address string) bool { return strings.HasPrefix(address, sentNameScheme) }

// mark has the links of opts show the chips among them, and do what they do.
func (n *sentNames) mark(opts *markdown.Options) {
	// A path after an @ stays in one piece, to be found whole.
	opts.Extensions = parser.Default &^ parser.ExtMentions
	find, rev, onLink, preview, menu := opts.Find, opts.FindRev, opts.OnLink, opts.Preview, opts.LinkMenu
	opts.Find = func(text string) []markdown.Found {
		chips := n.find(text)
		for _, link := range find(text) {
			if !slices.ContainsFunc(chips, func(chip markdown.Found) bool { return link.Start < chip.End && chip.Start < link.End }) {
				chips = append(chips, link)
			}
		}
		return chips
	}
	opts.FindRev = func() int { return rev()*31 + n.rev.Get() }
	opts.OnLink = func(dest string) bool {
		if name, ok := sentNameAt(dest); ok {
			n.open(name)
			return true
		}
		return onLink(dest)
	}
	opts.Preview = func(dest string) func(tip ui.Element) {
		if name, ok := sentNameAt(dest); ok {
			return n.tip(name)
		}
		return preview(dest)
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		if isSentName(dest) {
			m.EditItems()
			return
		}
		menu(m, dest)
	}
}

// find finds the chips in a run of the text.
func (n *sentNames) find(text string) (found []markdown.Found) {
	known, dark := n.known.Get(), n.T.Dark
	chip := func(start, end int, path string, fg, bg, border s.Color) {
		if start >= end || end > len(text) {
			return
		}
		found = append(found, markdown.Found{
			Start: start, End: end, Dest: sentName{text[start:end], path}.address(),
			Look: s.Of(
				s.TextColor(fg), s.Background(bg), s.BorderWidth(.5), s.BorderColor(border), s.Radius(composerTokenChipRadius),
				s.Padding(3, composerTokenChipPadX), s.FontWeight(agentSkillTokenWeight), s.Hover(s.Underline(false)),
			),
		})
	}
	accentFg, accentBg, accentBorder := agentAccentInlineChipColors(n.P, dark)
	if start, end, ok := agentMatchLeadingUserCommand(text, known.cmd, strings.TrimLeft(known.words.Text, " \t\r\n")); ok {
		chip(start, end, "", accentFg, accentBg, accentBorder)
	}
	if !strings.ContainsAny(text, "$@") {
		return found
	}
	runes := []rune(text)
	byteAt := make([]int, len(runes)+1)
	for i, r := range runes {
		byteAt[i+1] = byteAt[i] + utf8.RuneLen(r)
	}
	for _, tok := range agentchat.ScanSkillTokens(text, known.skills) {
		chip(byteAt[tok.Start], byteAt[tok.End], tok.Path, accentFg, accentBg, accentBorder)
	}
	there := func(path string) bool { return slices.Contains(known.files, path) }
	fg, bg, border := agentMentionInlineChipColors(n.P, n.Tones, dark)
	for _, tok := range agentScanInlineMentionTokens(text, known.root, known.words.Mentions, there) {
		path := kit.FirstNonEmptyString(strings.TrimSpace(tok.Mention.Path), strings.TrimSpace(tok.Mention.Name))
		chip(byteAt[tok.Start], byteAt[tok.End], path, fg, bg, border)
	}
	return found
}

// open opens what a chip names. A command is only read.
func (n *sentNames) open(name sentName) {
	known := n.known.Peek()
	blk, proj, _, _ := n.agentUserBlockContext(n.at.Block, n.at.Pv)
	switch {
	case strings.HasPrefix(name.raw, "$"):
		path := name.path
		if sk, ok := findSkill(known.skills, name); ok && strings.TrimSpace(sk.Path) != "" {
			path = sk.Path
		}
		if path == "" {
			return
		}
		kit.PlayTouchHapticSelection()
		n.openSkillFile(blk, proj, path)
	case strings.HasPrefix(name.raw, "@"):
		path := name.file()
		if path == "" || strings.Contains(path, "://") {
			return
		}
		if target, ok := kit.ParseFilePreviewTarget(path, known.root); ok {
			kit.PlayTouchHapticSelection()
			n.Host.OpenFilePreviewFromBlock(n.at.Block, known.root, target)
		}
	}
}

func (n sentName) file() string {
	return kit.FirstNonEmptyString(n.path, strings.TrimSpace(strings.TrimPrefix(n.raw, "@")))
}

// findSkill finds the skill a chip names by the path it has, or else by its name.
func findSkill(skills []agentproto.SkillMeta, name sentName) (agentproto.SkillMeta, bool) {
	if i := slices.IndexFunc(skills, func(sk agentproto.SkillMeta) bool {
		return name.path != "" && strings.TrimSpace(sk.Path) == name.path
	}); i >= 0 {
		return skills[i], true
	}
	word := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(name.raw, "$")))
	bare := strings.TrimPrefix(word, "agents-skills:")
	if i := slices.IndexFunc(skills, func(sk agentproto.SkillMeta) bool {
		named := strings.ToLower(strings.TrimSpace(sk.Name))
		return word != "" && (named == word || strings.TrimPrefix(named, "agents-skills:") == bare)
	}); i >= 0 {
		return skills[i], true
	}
	return agentproto.SkillMeta{}, false
}

// tip is what shows while the pointer rests on a chip.
func (n *sentNames) tip(name sentName) func(tip ui.Element) {
	known := n.known.Peek()
	switch {
	case strings.HasPrefix(name.raw, "$"):
		sk, ok := findSkill(known.skills, name)
		if !ok {
			return nil
		}
		return n.nameCard("$"+sk.Name, kit.FirstNonEmptyString(strings.TrimSpace(sk.Description), strings.TrimSpace(sk.ShortDescription)), true)
	case strings.HasPrefix(name.raw, "/"):
		cmd := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name.raw), "/"))
		if desc := n.commandWords(cmd); desc != "" {
			return n.nameCard("/"+cmd, desc, true)
		}
		return nil
	}
	path := name.file()
	if path == "" {
		return nil
	}
	if !strings.Contains(path, "://") {
		if rel := kit.RelPath(known.root, path); rel != "" {
			path = rel
		}
	}
	title := strings.TrimPrefix(strings.TrimSpace(name.raw), "@")
	if title == "" || title == path {
		return n.nameCard("@"+path, "", false)
	}
	return n.nameCard("@"+title, path, false)
}

// commandWords says what a command does.
func (n *sentNames) commandWords(name string) string {
	if name == "" {
		return ""
	}
	if cmd, ok := agentBuiltinSlashCommand(name); ok {
		if desc := cmd.desc(n.Tx); desc != "" {
			return desc
		}
	}
	blk, _, _, engine := n.agentUserBlockContext(n.at.Block, n.at.Pv)
	for _, def := range n.State.ProviderStat.Catalog.SlashCommands(n.paneExecutionServerID(blk, n.at.Pv), engine) {
		if agentNormalizeCommandName(def.Name) == name {
			return kit.FirstNonEmptyString(strings.TrimSpace(def.Description), strings.TrimSpace(def.ArgumentHint))
		}
	}
	return ""
}

func (l look) nameCard(title, detail string, accent bool) func(tip ui.Element) {
	surf, titleCol := l.surf(), l.P.Text
	bg := surf.PopoverBg
	bg.A = 255
	if accent {
		titleCol = l.P.Accent
	}
	return func(tip ui.Element) {
		tip.Style(
			s.Direction(s.Vertical), s.Gap(6), s.MinWidth(160), s.MaxWidth(280), s.Padding(10, 12), s.Radius(10),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(surf.PopoverBorder), s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, 0.24)}),
		).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(titleCol), s.SingleLine(true))
			if detail != "" {
				ui.Text(detail).Style(s.FontSize(kit.FontBody), s.TextColor(l.Tones.Secondary), s.LineHeight(1.4))
			}
		})
	}
}
