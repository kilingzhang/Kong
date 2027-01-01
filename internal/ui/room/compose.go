package room

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	// boxRadius is the corner of the composer, as of a chat's.
	boxRadius = float32(18)
	// atWidth is the width of the @ card.
	atWidth = float32(300)
)

// ---- The @ card ----

// cardKind is what a line of the @ card does.
type cardKind int

const (
	cardMember cardKind = iota
	cardEveryone
	cardQuestion
	cardAdd
)

// cardItem is one line of the @ card.
type cardItem struct {
	kind  cardKind
	m     agentproto.RoomMember
	label string
	sub   string
	// seq is the record of a question.
	seq int64
}

// atWord is an @ the person is writing: the word between it and the caret, and
// the runes both take in the message.
type atWord struct {
	q        string
	from, to int
	// glued says that the @ stands right after a Latin word, as in an email
	// address.
	glued bool
}

// atCaret is the @ word that ends at the caret, given in runes. A Chinese
// input method may write a full-width @.
func atCaret(text string, caret int) (atWord, bool) {
	runes := []rune(text)
	caret = min(max(caret, 0), len(runes))
	for i := caret - 1; i >= 0 && !unicode.IsSpace(runes[i]); i-- {
		if runes[i] == '@' || runes[i] == '＠' {
			before := string(runes[:i]) + "@"
			return atWord{q: string(runes[i+1 : caret]), from: i, to: caret, glued: !agentproto.MentionStarts(before, len(before)-1)}, true
		}
	}
	return atWord{}, false
}

// follow keeps the @ card with what is typed: it opens as an @ word is
// written, or when the caret goes to an @ with nothing after it, and closes
// when the caret leaves the word.
func (s *composerState) follow(text string, from, to int) {
	word, ok := atCaret(text, to)
	typed, moved := text != s.seen, to != s.caret
	s.seen, s.caret = text, to
	switch {
	case !ok || from != to:
		s.card = false
	case typed, moved && word.q == "":
		s.card = true
	case word.from != s.word.from:
		s.card = false
	}
	if word != s.word {
		s.word, s.pick = word, 0
	}
}

// cardItems are the @ card's lines that match the word being written: the
// members, everyone, and the way to bring somebody new in.
func (v *view) cardItems() []cardItem {
	e, tx, word := v.e, v.tx, v.st.composer.word
	q := strings.ToLower(word.q)
	match := func(name string, more ...string) bool {
		name = strings.ToLower(name)
		if q == "" || strings.HasPrefix(name, q) {
			return true
		}
		// After a Latin word it may be an email address: only a name counts.
		return !word.glued && (strings.Contains(name, q) || slices.ContainsFunc(more, func(w string) bool { return strings.Contains(strings.ToLower(w), q) }))
	}
	var out []cardItem
	active := v.activeMembers()
	for _, m := range active {
		if match(m.Name, kit.EngineName(m.Agent), m.ComputerName) {
			out = append(out, cardItem{kind: cardMember, m: m, label: m.Name, sub: v.activityOf(m).text})
		}
	}
	if len(active) > 1 && slices.ContainsFunc(everyoneWords(tx), func(w string) bool { return match(w) }) {
		out = append(out, cardItem{kind: cardEveryone, label: tx.RoomCardEveryone(), sub: tx.RoomCardEveryoneDescFmt(len(active))})
	}
	if to := v.hears(v.st.composer.draft); q == "" && to.answers {
		if seq := v.askedAt(to); seq > 0 {
			name := to.who[0].Name
			out = append(out, cardItem{kind: cardQuestion, label: tx.RoomCardQuestionFmt(name), seq: seq})
		}
	}
	if e.State != agentproto.RoomStateEnded && q == "" {
		out = append(out, cardItem{kind: cardAdd, label: tx.RoomAddMembers()})
	}
	return out
}

// askedAt is the record of the question a message to to answers, 0 when it is
// not here.
func (v *view) askedAt(to hearers) int64 {
	for _, rec := range slices.Backward(v.e.Records) {
		if rec.Author != to.to {
			continue
		}
		if to.task == "" && rec.Say != nil || to.task != "" && rec.Task != nil && rec.Task.Task == to.task && rec.Task.Action == agentproto.RoomTaskAsk {
			return rec.Seq
		}
	}
	return 0
}

// cardShows are the lines of the @ card while it is open. An @ word that names
// nobody is just a word.
func (v *view) cardShows() []cardItem {
	if !v.st.composer.card || v.e.State == agentproto.RoomStateEnded {
		return nil
	}
	return v.cardItems()
}

// choose does what a line of the @ card says: it puts the name in the message,
// in place of the @ word that opened the card.
func (v *view) choose(it cardItem) {
	st := v.st
	word, runes := st.composer.word, []rune(st.composer.draft)
	edit := &textEdit{from: word.from, to: word.to}
	st.composer.card, st.composer.pick, st.composer.focus, st.composer.edit = false, 0, true, edit
	switch it.kind {
	case cardAdd:
		v.bring()
	case cardQuestion:
		v.show(it.seq)
	default:
		edit.text = "@" + it.label + " "
		if word.glued {
			edit.text = " " + edit.text
		}
		if edit.to < len(runes) && runes[edit.to] == ' ' {
			edit.to++
		}
	}
}

// cardKey moves through the @ card's lines and picks one, while it shows.
func (v *view) cardKey(k ui.TextKey) bool {
	st := v.st
	if k.Mods != 0 {
		return false
	}
	// The keys may be ahead of what the last frame drew.
	st.composer.draft = k.Text()
	anchor, caret := k.Selection()
	st.composer.follow(st.composer.draft, anchor, caret)
	items := v.cardShows()
	if len(items) == 0 {
		return false
	}
	i := min(st.composer.pick, len(items)-1)
	switch k.Key {
	case ui.KeyEscape:
		st.composer.card = false
	case ui.KeyUp:
		st.composer.pick = (i - 1 + len(items)) % len(items)
	case ui.KeyDown:
		st.composer.pick = (i + 1) % len(items)
	case ui.KeyTab, ui.KeyEnter:
		v.choose(items[i])
	default:
		return false
	}
	return true
}

// atCard floats right above the composer, whatever else stands there: who the
// message can go to, and the way to bring somebody new in (docs/specs/hive.md
// 7.2).
func (v *view) atCard(c *ui.Context) {
	p, st := v.p, v.st
	items := v.cardShows()
	if len(items) == 0 {
		return
	}
	pick := min(st.composer.pick, len(items)-1)
	surf := kit.AgentSurfaces(v.ctrl.host.Material(), v.args.Theme, p)
	card := ui.Column(c.Key("room-at-card")).Absolute().BottomPercent(100).Left(0).Margin(0, 0, 8, 0).ZIndex(7).
		Width(atWidth).MaxWidthPercent(100).Padding(6).Gap(1).Radius(16).
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).Shadow(0, 10, 30, 0, ui.RGBA(0, 0, 0, .2))
	kit.FadeIn(c, card, v.still(c))
	_, winH := c.Size()
	card.Children(func() {
		ui.Scroll(c.Key("room-at-scroll")).FillWidth().MaxHeight(max(180, winH*.4)).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for i, it := range items {
					v.cardLine(c, i, it, i == pick)
				}
			})
		})
	})
}

func (v *view) cardLine(c *ui.Context, i int, it cardItem, picked bool) {
	p := v.p
	line := ui.ButtonBase(c.Key("at-"+strconv.Itoa(i)+"-"+it.label)).FillWidth().MinWidth(0).MinHeight(v.ctrl.host.TouchControlSize(c, 42)).
		Padding(5, 8).Radius(11).Gap(10).AlignItems(ui.Center).Justify(ui.Start).Label(it.label).AccessSelected(picked)
	line.KeepFocus()
	if picked || kit.TouchHover(c, line) {
		line.Background(p.Hover)
	}
	line.Children(func() {
		switch it.kind {
		case cardMember:
			v.face(c, it.m, 28)
		case cardEveryone:
			kit.RenderHivePicture(c, Looks(v.e), 28)
		case cardQuestion, cardAdd:
			icon := kit.NewTabIcon
			if it.kind == cardQuestion {
				icon = kit.MessageIcon
			}
			ui.Box(c).Size(28, 28).Radius(kit.BotPictureRadius(28)).Center().Shrink(0).Background(p.Text.Alpha(.07)).Children(func() {
				icon.View(c, 12, p.Muted)
			})
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, it.label).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0)
			if it.sub != "" {
				ui.Text(c, it.sub).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
			}
		})
	})
	line.OnClick(func() { v.choose(it) })
}

// ---- The composer ----

// foot is what stands under the conversation: the goal the hive works toward,
// the people about to join, and the composer.
func (v *view) foot(c *ui.Context) {
	ui.Column(c.Key("room-foot-"+v.args.BlockID)).FillWidth().Shrink(0).AlignItems(ui.Center).Padding(4, v.side(), 12, v.side()).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(kit.BotChatColumn).Gap(8).Children(func() {
			v.ctrl.host.RenderGoal(c, v.args.BlockID, v.e.Home)
			ui.Column(c).FillWidth().Children(func() {
				var people func()
				if s := v.st.bring; s != nil {
					people = func() { v.newcomers(c, s) }
				}
				kit.Reveal(c, "room-bring", v.still(c), people)
				ui.Box(c.Key("room-composer-place")).FillWidth().Children(func() {
					v.composer(c)
					v.atCard(c)
				})
			})
		})
	})
}

// box is the look of the composer, the same as a chat's.
func (v *view) box(c *ui.Context, key string) ui.Element {
	t := v.args.Theme
	surf := kit.AgentSurfaces(v.ctrl.host.Material(), t, v.p)
	shadow := ui.RGBA(15, 18, 30, .065)
	if t.Dark {
		shadow = ui.RGBA(0, 0, 0, .24)
	}
	return ui.Column(c.Key(key)).FillWidth().MinWidth(0).Radius(boxRadius).Background(surf.PopoverBg).Border(1, v.tones.CardBorder).Shadow(0, 6, 24, 0, shadow)
}

// placeholder is what the empty message box says: whom a plain message goes
// to, when it is not the lead, and that an @ names somebody.
func (v *view) placeholder() string {
	switch to := v.hears(""); {
	case to.answers:
		return v.tx.RoomReplyingFmt(to.who[0].Name)
	case to.standsIn:
		return v.tx.RoomToStandInFmt(to.who[0].Name, v.leadStuck())
	}
	return v.tx.RoomComposerPlaceholder()
}

// composer is where the person writes: the words, and under them the way to
// bring people in and Send.
func (v *view) composer(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	if e.State == agentproto.RoomStateEnded {
		ui.Row(c.Key("room-ended-note")).FillWidth().Justify(ui.Center).Padding(6, 0).Children(func() {
			ui.Text(c, tx.RoomEndedNote()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		return
	}
	if st.composer.sendNow {
		st.composer.sendNow = false
		v.send()
	}
	box := v.box(c, "room-composer-"+v.args.BlockID)
	if e.Starting && !v.still(c) {
		// It comes from the message box of the chat that starts the hive.
		box.Transition(kit.HiveBoxFlight(c, v.args.BlockID))
	}
	box.OnClick(func() { st.composer.input.Focus(c) })
	box.Children(func() {
		text := ui.Column(c.Key("room-composer-text")).FillWidth().MinWidth(0).Padding(12, 14, 4, 14)
		text.Children(func() { v.words(c, box, text) })
		ui.Row(c.Key("room-composer-row")).FillWidth().MinWidth(0).Padding(0, 8, 8, 9).Gap(4).AlignItems(ui.Center).Children(func() {
			size := kit.WorkspaceControlSize(c, 30)
			add := ui.ButtonBase(c.Key("room-plus-"+v.args.BlockID)).Size(size, size).Radius(9).Center().Shrink(0).
				Label(tx.RoomAddMembers()).Tooltip(tx.RoomAddMembers()).Expanded(st.bring != nil).Disabled(e.Starting)
			add.KeepFocus()
			switch {
			case add.Pressed():
				add.Background(p.Pressed)
			case kit.TouchHover(c, add) || st.bring != nil:
				add.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, add)
			kit.ApplyTouchPressScale(c, add, .92, v.still(c))
			add.Children(func() { kit.NewTabIcon.View(c, 15, p.Muted) })
			add.OnClick(v.bring)
			ui.Box(c).Grow(1).MinWidth(4)
			ready := strings.TrimSpace(st.composer.draft) != "" && !st.composer.sending && !e.Starting
			btn := ui.ButtonBase(c.Key("room-send-"+v.args.BlockID)).Size(size, size).Radius(size / 2).Center().Shrink(0).Label(tx.RoomSend()).Disabled(!ready)
			btn.KeepFocus()
			bg, fg := p.Text.Alpha(.06), p.Tertiary
			if ready {
				bg, fg = p.Accent, p.AccentOnSolid
			}
			btn.Background(bg)
			kit.ApplyHoverColorTransition(c, btn)
			kit.ApplyTouchPressScale(c, btn, .92, v.still(c))
			btn.Children(func() { kit.AgentSendIcon.View(c, 15, fg) })
			kit.BindTouchClickEnabled(c, btn, ready, v.send)
		})
	})
}

// words is the text of the composer, which shows formatted while it is typed.
func (v *view) words(c *ui.Context, box, text ui.Element) {
	p, tx, st := v.p, v.tx, v.st
	in := ui.TextAreaBase(c.Key("room-composer-in-"+v.args.BlockID), &st.composer.draft).Bind(&st.composer.input).FillWidth().MinWidth(0).Lines(1, 8).
		MinHeight(kit.WorkspaceControlSize(c, 44) - 16).FontSize(kit.FontReading).LineHeight(1.45).TextColor(p.Text).PlaceholderColor(p.Tertiary).
		Placeholder(v.placeholder()).Label(tx.RoomComposerLabel())
	kit.ApplyHD2DCrystalRim(box, v.args.Theme.Dark, c.Preferences().HighContrast, p, boxRadius, .68*kit.BoolToFloat(in.Focused()))
	box.BorderWidth(1, 1, 1, 1)
	from, to := in.TextSelection()
	if edit := st.composer.edit; edit != nil {
		in.ReplaceText(edit.from, edit.to, edit.text)
		from, to = in.TextSelection()
		// Words put here open no card.
		st.composer.edit, st.composer.seen, st.composer.caret, st.composer.focus = nil, st.composer.draft, to, true
	}
	st.composer.typing.Space(in, &st.composer.draft)
	st.composer.follow(st.composer.draft, from, to)
	if st.composer.focus {
		st.composer.focus = false
		st.composer.input.Focus(c)
	}
	in.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case v.cardKey(k):
			return true
		case k.Key == ui.KeyEscape && k.Mods == 0 && v.leaveBring():
			return true
		case k.Key == ui.KeyEnter && k.Mods == 0:
			st.composer.draft, st.composer.sendNow = k.Text(), true
			return true
		case k.Key == ui.KeyEnter && k.Mods == ui.Shift:
			return kit.ContinueList(k)
		}
		return st.composer.ink.Key(k)
	})
	st.composer.ink.Apply(c, text, in, &st.composer.draft, kit.MarkdownInkOpts{
		Theme: kit.MarkdownThemeOf(v.ctrl.host, c, kit.MarkdownAnswer, kit.FontReading), LineHeight: 1.45, Bleed: 8, Lines: [2]int{1, 8},
	})
	st.composer.ink.Layer(c, in)
}

// ---- Bringing people in ----

// bring opens and closes the row of people about to join.
func (v *view) bring() {
	st := v.st
	st.shown.tasks, st.composer.card = false, false
	if !v.beside {
		st.shown.details = false
	}
	switch {
	case st.bring != nil && !st.bring.busy:
		st.bring = nil
	case st.bring == nil && !v.e.Starting && v.e.State != agentproto.RoomStateEnded:
		st.bring = v.ctrl.bringIn(v.e)
	}
}

// leaveBring closes a card of the people about to join, or else their row, and
// reports whether either was there.
func (v *view) leaveBring() bool {
	s := v.st.bring
	if s == nil {
		return false
	}
	if !s.closeCard() && !s.busy {
		v.st.bring = nil
	}
	return true
}

// newcomers are the people about to join, over the composer: the same row a
// hive starts with.
func (v *view) newcomers(c *ui.Context, s *starter) {
	p, tx, st := v.p, v.tx, v.st
	s.at.BlockID = v.args.BlockID
	box := v.box(c, "room-bring-"+v.args.BlockID).Border(1, p.Accent.Alpha(.45)).Margin(0, 0, 8, 0)
	kit.FadesOut(c, box, v.still(c))
	box.Children(func() {
		c.OnWindowShortcut(0, ui.KeyEscape, func() { v.leaveBring() })
		surf := kit.AgentSurfaces(v.ctrl.host.Material(), v.args.Theme, p)
		v.ctrl.team(c, kit.HiveBox{Palette: p, Surface: surf, Tx: tx, Place: s.at, PutAway: func() { st.bring = nil }}, s)
		ui.Row(c.Key("room-bring-foot")).FillWidth().MinWidth(0).Wrap().Gap(8).Padding(8, 9, 9, 14).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			ui.Text(c, tx.RoomInviteDesc()).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted).Grow(1).Shrink(1).Basis(180).MinWidth(0)
			ui.Row(c).Gap(8).Shrink(0).Children(func() {
				no := kit.ChatButton(c, "room-bring-no", tx.RoomCancel(), false).Disabled(s.busy)
				kit.BindTouchClickEnabled(c, no, !s.busy, v.bring)
				label, ready := tx.RoomInviteOK(), v.ctrl.teamCanStart(tx, s)
				if s.busy {
					label = tx.RoomStartCalling()
				}
				yes := kit.ChatButton(c, "room-bring-yes", label, true).Disabled(!ready)
				if !ready {
					yes.Opacity(.6)
				}
				kit.BindTouchClickEnabled(c, yes, ready, func() {
					v.ctrl.invite(tx, s, func() {
						if st.bring == s {
							st.bring = nil
						}
						st.feed.list.ScrollToEnd()
					})
				})
			})
		})
	})
}
