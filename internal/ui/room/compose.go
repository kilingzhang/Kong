package room

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// cardItem is one line of the @ card, and key tells it from the others.
type cardItem struct {
	key   string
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
// when the caret leaves the word. It reports whether that changed anything.
func (s *composerState) follow(text string, from, to int) bool {
	open, at := s.card, s.word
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
	return s.card != open || s.word != at
}

// cardItems are the @ card's lines that match the word being written: the
// members, everyone, and the way to bring somebody new in.
func (v *view) cardItems() []cardItem {
	e, tx, word := v.e(), v.tx, v.st.composer.word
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
			out = append(out, cardItem{key: m.ID, kind: cardMember, m: m, label: m.Name, sub: v.activityOf(m).text})
		}
	}
	if len(active) > 1 && slices.ContainsFunc(everyoneWords(tx), func(w string) bool { return match(w) }) {
		out = append(out, cardItem{key: "everyone", kind: cardEveryone, label: tx.RoomCardEveryone(), sub: tx.RoomCardEveryoneDescFmt(len(active))})
	}
	if to := v.hears(v.st.composer.draft); q == "" && to.answers {
		if seq := v.askedAt(to); seq > 0 {
			name := to.who[0].Name
			out = append(out, cardItem{key: "question", kind: cardQuestion, label: tx.RoomCardQuestionFmt(name), seq: seq})
		}
	}
	if e.State != agentproto.RoomStateEnded && q == "" {
		out = append(out, cardItem{key: "add", kind: cardAdd, label: tx.RoomAddMembers()})
	}
	return out
}

// askedAt is the record of the question a message to to answers, 0 when it is
// not here.
func (v *view) askedAt(to hearers) int64 {
	for _, rec := range slices.Backward(v.e().Records) {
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
	if !v.st.composer.card || v.e().State == agentproto.RoomStateEnded {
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
	anchor, caret := k.Selection()
	st.composer.follow(k.Text(), anchor, caret)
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
func (v *view) atCard() {
	items := live.Memo(v.cardShows)
	live.Show(func() bool { return len(items()) > 0 }, func() {
		picked := func() string {
			if all := items(); len(all) > 0 {
				return all[min(v.st.composer.pick, len(all)-1)].key
			}
			return ""
		}
		surf := kit.AgentSurfaces(v.ctrl.host.Material(), v.args.Theme, v.p)
		card := ui.Column().Key("room-at-card").Style(style.Position(style.Absolute), style.Bottom(style.Percent(100)), style.Left(0), style.Margin(0, 0, 8, 0), style.ZIndex(7), style.Width(atWidth), style.MaxWidth(style.Percent(100)),
			style.Padding(6), style.Radius(16), style.Background(surf.PopoverBg), style.BorderWidth(1), style.BorderColor(surf.PopoverBorder), style.Shadow(style.BoxShadow{X: 0, Y: 10, Blur: 30, Spread: 0, Color: style.RGBA(0, 0, 0, .2)}))
		kit.FadeIn(card, v.still())
		window := ui.Current().Size()
		card.Children(func() {
			ui.ScrollView().Key("room-at-scroll").Style(style.Width(style.Fill), style.MaxHeight(func() float32 { return max(180, window.Get().Height*.4) })).Children(func() {
				ui.Column().Style(style.Width(style.Fill)).Children(func() {
					live.Each(items, func(it cardItem) string { return it.key }, func(key string, now func() cardItem) {
						live.From(now, func(it cardItem) { v.cardLine(it, func() bool { return picked() == key }) })
					})
				})
			})
		})
	})
}

func (v *view) cardLine(it cardItem, picked func() bool) {
	p := v.p
	line := ui.ButtonBase().Key("at-"+it.key).Style(style.Width(style.Fill), style.MinWidth(0), style.MinHeight(kit.WorkspaceControlSize(42)), style.Padding(5, 8), style.Radius(11), style.Gap(10), style.Align(style.Center), style.Justify(style.Start),
		kit.Hovered(style.Background(p.Hover)), style.When(picked, style.Background(p.Hover))).Label(it.label).AccessSelected(picked)
	line.KeepFocus()
	line.Children(func() {
		switch it.kind {
		case cardMember:
			v.face(it.m, 28)
		case cardEveryone:
			live.From(func() []agentproto.BotAvatar { return Looks(v.e()) }, func(looks []agentproto.BotAvatar) { kit.RenderHivePicture(looks, 28) })
		case cardQuestion, cardAdd:
			icon := kit.NewTabIcon
			if it.kind == cardQuestion {
				icon = kit.MessageIcon
			}
			ui.Box().Style(style.Width(28), style.Height(28), style.Radius(kit.BotPictureRadius(28)), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Background(p.Text.Alpha(.07))).Children(func() {
				icon.View(12, p.Muted)
			})
		}
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
			ui.Text(it.label).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
			if it.sub != "" {
				ui.Text(it.sub).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
			}
		})
	})
	line.OnClick(func() { v.choose(it) })
}

// ---- The composer ----

// foot is what stands under the conversation: the goal the hive works toward,
// the people about to join, and the composer.
func (v *view) foot() {
	ui.Column().Key("room-foot-"+v.args.BlockID).Style(style.Width(style.Fill), style.NoShrink(true), style.Align(style.Center), style.Padding(4, v.side(), 12, v.side())).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(kit.BotChatColumn), style.Gap(8)).Children(func() {
			live.From(func() string { return v.e().Home }, func(home string) { v.ctrl.host.RenderGoal(v.args.BlockID, home) })
			ui.Column().Style(style.Width(style.Fill)).Children(func() {
				kit.Reveal("room-bring", v.still(), func() bool { return v.st.bring != nil }, func() { v.newcomers(v.st.bring) })
				ui.Box().Key("room-composer-place").Style(style.Width(style.Fill)).Children(func() {
					v.composer()
					v.atCard()
				})
			})
		})
	})
}

// boxShadow is the shadow of the composer.
func boxShadow(dark bool) style.BoxShadow {
	if dark {
		return style.BoxShadow{Y: 6, Blur: 24, Color: style.RGBA(0, 0, 0, .24)}
	}
	return style.BoxShadow{Y: 6, Blur: 24, Color: style.RGBA(15, 18, 30, .065)}
}

// box is the look of the composer, the same as a chat's.
func (v *view) box(key string) ui.Element {
	t := v.args.Theme
	surf := kit.AgentSurfaces(v.ctrl.host.Material(), t, v.p)
	return ui.Column().Key(key).Style(style.Width(style.Fill), style.MinWidth(0), style.Radius(boxRadius), style.Background(surf.PopoverBg), style.BorderWidth(1), style.BorderColor(v.tones.CardBorder), style.Shadow(boxShadow(t.Dark)))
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
func (v *view) composer() {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	live.Show(func() bool { return e().State == agentproto.RoomStateEnded }, func() {
		ui.Row().Key("room-ended-note").Style(style.Width(style.Fill), style.Justify(style.Center), style.Padding(6, 0)).Children(func() {
			ui.Text(tx.RoomEndedNote()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		})
	}, func() {
		box := v.box("room-composer-" + v.args.BlockID)
		if e().Starting && !v.still() {
			// It comes from the message box of the chat that starts the hive.
			box.Style(ui.Animate(kit.HiveBoxFlight(v.args.BlockID)))
		}
		box.OnClick(func() { st.composer.box.Focus() })
		box.Children(func() {
			ui.Column().Key("room-composer-text").Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(12, 14, 4, 14)).Children(func() { v.words(box) })
			ui.Row().Key("room-composer-row").Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(0, 8, 8, 9), style.Gap(4), style.Align(style.Center)).Children(func() {
				size := kit.WorkspaceControlSize(30)
				bringing := live.Of(func() bool { return st.bring != nil })
				add := ui.ButtonBase().Key("room-plus-"+v.args.BlockID).Style(style.Width(size), style.Height(size), style.Radius(9), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					style.When(bringing, style.Background(p.Hover)), kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed))).
					Label(tx.RoomAddMembers()).Tooltip(tx.RoomAddMembers()).Expanded(bringing).Disabled(live.Of(func() bool { return e().Starting }))
				add.KeepFocus()
				kit.ApplyHoverColorTransition(add)
				kit.ApplyTouchPressScale(add, .92, v.still())
				add.Children(func() { kit.NewTabIcon.View(15, p.Muted) })
				add.OnClick(v.bring)
				ui.Box().Style(style.Grow(1), style.MinWidth(4))
				ready := live.Of(func() bool {
					return strings.TrimSpace(st.composer.draft) != "" && !st.composer.sending && !e().Starting
				})
				btn := ui.ButtonBase().Key("room-send-"+v.args.BlockID).Style(style.Width(size), style.Height(size), style.Radius(size/2), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					style.Background(p.Text.Alpha(.06)), style.TextColor(p.Tertiary), style.When(ready, style.Background(p.Accent), style.TextColor(p.AccentOnSolid))).
					Label(tx.RoomSend()).Disabled(func() bool { return !ready() })
				btn.KeepFocus()
				kit.ApplyHoverColorTransition(btn)
				kit.ApplyTouchPressScale(btn, .92, v.still())
				btn.Children(func() { kit.AgentSendIcon.View(15, style.Color{}) })
				kit.BindTouchClick(btn, v.send)
			})
		})
	})
}

// words is the text of the composer in box, which shows formatted while it is
// typed.
func (v *view) words(box ui.Element) {
	p, tx, st := v.p, v.tx, &v.st.composer
	value := live.Field(func() *string { return &st.draft })
	in := ui.TextAreaBase(value).Lines(1, 8).Placeholder(live.Of(v.placeholder))
	st.box = in
	in.Key("room-composer-in-"+v.args.BlockID).Style(style.Width(style.Fill), style.MinWidth(0), style.MinHeight(kit.WorkspaceControlSize(44)-16), style.FontSize(kit.FontReading), style.LineHeight(1.45), style.TextColor(p.Text), style.PlaceholderColor(p.Tertiary)).
		Label(tx.RoomComposerLabel())
	rim := func(focus float32) style.Attr {
		return style.Of(kit.CrystalRim(v.args.Theme.Dark, kit.HighContrast(), p, focus, boxShadow(v.args.Theme.Dark)), style.BorderWidth(1))
	}
	box.Style(rim(0), style.When(in.Focused, rim(.68)))
	in.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case v.cardKey(k):
			return true
		case k.Key == ui.KeyEscape && k.Mods == 0 && v.leaveBring():
			return true
		case k.Key == ui.KeyEnter && k.Mods == 0:
			v.send()
			return true
		case k.Key == ui.KeyEnter && k.Mods == ui.Shift:
			return kit.ContinueList(k)
		}
		return st.ink.Key(k)
	})
	st.ink.Format(in, value, kit.MarkdownInkOpts{Theme: kit.MarkdownThemeOf(v.ctrl.host, kit.MarkdownAnswer, kit.FontReading), Bleed: 8})
	kit.SpaceMarkers(in, value)

	// The @ card goes with the word at the caret, which moves by itself too.
	ui.Watch(live.Of(func() caretAt {
		from, to := in.TextSelection()
		return caretAt{value.Get(), from, to}
	}), func(at, _ caretAt) {
		if st.follow(at.text, at.from, at.to) {
			live.Changed()
		}
	})
	live.Sync(func() {
		if edit := st.edit; edit != nil {
			st.edit, st.focus = nil, true
			in.ReplaceText(edit.from, min(edit.to, utf8.RuneCountInString(value.Peek())), edit.text)
			// Words put here open no card.
			_, st.caret = in.TextSelection()
			st.seen = st.draft
		}
		if st.focus {
			st.focus = false
			in.Focus()
		}
	})
}

// caretAt is the message with the selection in it, from from to the caret.
type caretAt struct {
	text     string
	from, to int
}

// ---- Bringing people in ----

// bring opens and closes the row of people about to join.
func (v *view) bring() {
	st := v.st
	st.shown.tasks, st.composer.card = false, false
	if !v.beside() {
		st.shown.details = false
	}
	switch {
	case st.bring != nil && !st.bring.busy:
		st.bring = nil
	case st.bring == nil && !v.e().Starting && v.e().State != agentproto.RoomStateEnded:
		st.bring = v.ctrl.bringIn(v.e(), v.args.BlockID)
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
func (v *view) newcomers(s *starter) {
	p, tx, st := v.p, v.tx, v.st
	box := v.box("room-bring-"+v.args.BlockID).Style(style.BorderWidth(1), style.BorderColor(p.Accent.Alpha(.45)), style.Margin(0, 0, 8, 0))
	kit.FadesOut(box, v.still())
	box.Children(func() {
		ui.Shortcut(0, ui.KeyEscape, func() { v.leaveBring() })
		v.ctrl.team(kit.HiveBox{Palette: p, Surface: kit.AgentSurfaces(v.ctrl.host.Material(), v.args.Theme, p), Tx: tx, BlockID: v.args.BlockID, PutAway: func() { st.bring = nil }}, s)
		ui.Row().Key("room-bring-foot").Style(style.Width(style.Fill), style.MinWidth(0), style.Wrap(true), style.Gap(8), style.Padding(8, 9, 9, 14), style.Align(style.Center), style.Justify(style.End)).Children(func() {
			ui.Text(tx.RoomInviteDesc()).Style(style.FontSize(kit.FontBody), style.LineHeight(1.4), style.TextColor(p.Muted), style.Grow(1), style.Shrink(1), style.Basis(180), style.MinWidth(0))
			ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
				no := kit.ChatButton("room-bring-no", tx.RoomCancel(), false).Disabled(live.Of(func() bool { return s.busy }))
				kit.BindTouchClick(no, v.bring)
				live.From(func() bool { return s.busy }, func(busy bool) {
					label := tx.RoomInviteOK()
					if busy {
						label = tx.RoomStartCalling()
					}
					yes := kit.ChatButton("room-bring-yes", label, true).Style(style.Disabled(style.Opacity(.3))).
						Disabled(live.Of(func() bool { return !v.ctrl.teamCanStart(tx, s) }))
					kit.BindTouchClick(yes, func() {
						v.ctrl.invite(tx, s, func() {
							if st.bring == s {
								st.bring = nil
							}
							if st.feed.list != nil {
								st.feed.list.ScrollToEnd()
							}
						})
					})
				})
			})
		})
	})
}
