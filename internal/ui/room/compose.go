package room

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
)

// toEveryone is the recipient that wakes every member: the person picks it
// on purpose, since each member spends a turn (docs/specs/hive.md 4.3).
const toEveryone = "everyone"

// recipient is who the message being written goes to: a member still in
// the room, everyone, or "" for the lead.
func (v *view) recipient() string {
	to := v.st.composer.to
	if to == toEveryone {
		return to
	}
	if m, ok := v.e.Member(to); ok && !m.Left {
		return to
	}
	return ""
}

// lead is the member the person's plain messages go to.
func (v *view) lead() (agentproto.RoomMember, bool) {
	m, ok := v.e.Member(v.e.Lead)
	return m, ok && !m.Left
}

// talkTo makes m the recipient of the message being written.
func (v *view) talkTo(m agentproto.RoomMember) {
	st := v.st
	st.composer.to = m.ID
	if m.ID == v.e.Lead {
		st.composer.to = ""
	}
	st.composer.card, st.composer.focus = false, true
	if !v.beside {
		st.shown.details = false
	}
}

// cardKind is what a line of the @ card does.
type cardKind int

const (
	cardMember cardKind = iota
	cardEveryone
	cardAdd
	cardMore
)

// cardItem is one line of the @ card.
type cardItem struct {
	kind  cardKind
	m     agentproto.RoomMember
	with  agentchat.RoomWith
	agent string
	label string
	sub   string
}

// atQuery is the word after an @ the person is typing at the end of the
// draft, and where that @ starts.
func atQuery(draft string) (string, int, bool) {
	at := strings.LastIndexByte(draft, '@')
	if at < 0 || (at > 0 && !strings.ContainsAny(draft[at-1:at], " \n\t")) {
		return "", 0, false
	}
	q := draft[at+1:]
	if strings.ContainsAny(q, " \n\t") {
		return "", 0, false
	}
	return q, at, true
}

// cardItems are the @ card's lines that match q: the members, everyone,
// then who can join, one per computer that can hold a member, and more
// choices.
func (v *view) cardItems(q string) []cardItem {
	e, tx := v.e, v.tx
	q = strings.ToLower(strings.TrimSpace(q))
	match := func(words ...string) bool {
		if q == "" {
			return true
		}
		for _, w := range words {
			if strings.Contains(strings.ToLower(w), q) {
				return true
			}
		}
		return false
	}
	var out []cardItem
	active := v.activeMembers()
	for _, m := range active {
		if match(m.Name, engineName(m.Agent), m.ComputerName) {
			out = append(out, cardItem{kind: cardMember, m: m, label: m.Name})
		}
	}
	if len(active) > 1 && match(tx.RoomCardEveryone(), toEveryone) {
		out = append(out, cardItem{kind: cardEveryone, label: tx.RoomCardEveryone(), sub: tx.RoomCardEveryoneDescFmt(len(active))})
	}
	if e.State == agentproto.RoomStateEnded {
		return out
	}
	for _, pc := range v.ctrl.host.Computers(tx, e.ServerID) {
		if pc.Why != "" || v.ctrl.noAgents(pc.ServerID) {
			continue
		}
		agent := v.ctrl.host.DefaultEngine(pc.ServerID)
		if !match(engineName(agent), pc.Label) {
			continue
		}
		w := agentchat.RoomWith{Agent: agent}
		if pc.ServerID != e.ServerID {
			w.Computer = pc.Ref
		}
		out = append(out, cardItem{kind: cardAdd, with: w, agent: agent, label: engineName(agent) + " · " + pc.Label, sub: tx.RoomCardAddDesc()})
	}
	out = append(out, cardItem{kind: cardMore, label: tx.RoomCardMore()})
	return out
}

// cardShows reports whether the @ card is open, and what it filters by.
func (v *view) cardShows() (string, bool) {
	st := v.st
	if q, _, ok := atQuery(st.composer.draft); ok && st.composer.draft != st.composer.dismissed {
		return q, true
	}
	return "", st.composer.card
}

// closeCard closes the @ card, dropping the @word that opened it.
func (v *view) closeCard() {
	st := v.st
	if _, at, ok := atQuery(st.composer.draft); ok {
		st.composer.put = strings.TrimRight(st.composer.draft[:at], " ")
		if st.composer.put != "" {
			st.composer.put += " "
		} else {
			st.composer.clear = true
		}
	}
	st.composer.card, st.composer.pick, st.composer.focus = false, 0, true
}

// choose does what a line of the @ card says. alt is its second button:
// See work for a member, Add only for someone new.
func (v *view) choose(it cardItem, alt bool) {
	st, e, tx := v.st, v.e, v.tx
	v.closeCard()
	switch it.kind {
	case cardMember:
		if alt {
			v.seeWork(it.m)
			return
		}
		v.talkTo(it.m)
	case cardEveryone:
		st.composer.to = toEveryone
	case cardAdd:
		before := map[string]bool{}
		for _, m := range e.Members {
			before[m.ID] = true
		}
		st.composer.adding = true
		v.ctrl.host.Rooms().Invite(e.Key, []agentchat.RoomWith{it.with}, func(err error) {
			st.composer.adding = false
			if err != nil {
				v.ctrl.fail(tx, err)
				return
			}
			if alt {
				return
			}
			// The room the reply carries has the new member last.
			if now, ok := v.ctrl.host.Rooms().Room(e.Key); ok {
				for _, m := range slices.Backward(now.Members) {
					if !before[m.ID] && !m.Left {
						st.composer.to = m.ID
						break
					}
				}
			}
		})
	case cardMore:
		v.ctrl.OpenInvite(e.Key)
	}
}

// cardKey moves through the @ card's lines and picks one, while it shows.
func (v *view) cardKey(k ui.TextKey) bool {
	st := v.st
	if k.Mods != 0 {
		return false
	}
	q, shows := v.cardShows()
	if !shows {
		// Backspace in an empty message goes back to the lead.
		if k.Key == ui.KeyBackspace && k.Text() == "" && st.composer.to != "" {
			st.composer.to = ""
			return true
		}
		return false
	}
	items := v.cardItems(q)
	if k.Key == ui.KeyEscape {
		st.composer.card, st.composer.dismissed = false, k.Text()
		return true
	}
	if len(items) == 0 {
		return false
	}
	i := min(st.composer.pick, len(items)-1)
	switch k.Key {
	case ui.KeyUp:
		st.composer.pick = (i - 1 + len(items)) % len(items)
	case ui.KeyDown:
		st.composer.pick = (i + 1) % len(items)
	case ui.KeyTab, ui.KeyEnter:
		st.composer.draft = k.Text()
		v.choose(items[i], false)
	default:
		return false
	}
	return true
}

// atCard is the @ card: who in the group the message can go to, everyone,
// and who can join (docs/specs/hive.md 7.2).
func (v *view) atCard(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	q, shows := v.cardShows()
	if !shows {
		return
	}
	items := v.cardItems(q)
	ui.Column(c.Key("room-at-card-"+v.args.BlockID)).FillWidth().Gap(1).Padding(0, 0, 6, 0).Children(func() {
		if len(items) == 0 {
			ui.Text(c, tx.RoomCardNoneFmt(q)).FontSize(12.5).TextColor(p.Muted).Padding(8, 6)
			return
		}
		pick := min(st.composer.pick, len(items)-1)
		section := ""
		for i, it := range items {
			sec := tx.RoomCardInGroup()
			if it.kind != cardMember && it.kind != cardEveryone {
				sec = tx.RoomCardAdd()
			}
			if sec != section {
				section = sec
				ui.Text(c, sec).FontSize(11).FontWeight(600).TextColor(p.Tertiary).Padding(6, 6, 2, 6)
			}
			v.cardLine(c, i, it, i == pick)
		}
		if !v.args.Phone {
			ui.Text(c, tx.RoomCardKeys()).FontSize(11).TextColor(p.Tertiary).Padding(4, 6, 0, 6)
		}
		ui.Box(c).FillWidth().Height(1).Margin(6, 0, 0, 0).Background(p.Border)
	})
}

func (v *view) cardLine(c *ui.Context, i int, it cardItem, picked bool) {
	p, tx := v.p, v.tx
	side := v.ctrl.host.TouchControlSize(c, 38)
	// The line is its main button and, beside it, the line's own actions,
	// each a control of its own.
	line := ui.Row(c.Key("at-"+strconv.Itoa(i)+"-"+it.label)).FillWidth().MinHeight(side).Padding(0, 6, 0, 0).Radius(8).Gap(6).AlignItems(ui.Center)
	hovered := kit.TouchHover(c, line)
	if picked || hovered {
		line.Background(p.Hover)
	}
	line.Children(func() {
		main := ui.ButtonBase(c.Key("main")).Grow(1).Shrink(1).MinWidth(0).MinHeight(side).Padding(4, 6).Radius(8).Gap(9).AlignItems(ui.Center).
			Label(it.label).AccessSelected(picked)
		main.KeepFocus()
		main.Children(func() {
			switch it.kind {
			case cardMember:
				v.avatar(c, it.m, 22, false)
			case cardEveryone:
				v.stack(c, v.activeMembers(), 18)
			case cardAdd:
				tint := kit.EngineBrandColor(it.agent, v.args.Theme.Dark, p.Accent, true, false)
				ui.Box(c).Size(22, 22).Radius(11).Center().Shrink(0).Border(1, p.Border).Children(func() {
					kit.EngineBrandIcon(it.agent).View(c, kit.EngineBrandOpticalSize(it.agent, 12), tint)
				})
			case cardMore:
				ui.Box(c).Size(22, 22).Radius(11).Center().Shrink(0).Border(1, p.Border).Children(func() {
					kit.AddIcon.View(c, 11, p.Muted)
				})
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, it.label).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if it.kind == cardMember && it.m.ID == v.e.Lead {
						v.leadTag(c)
					}
				})
				sub := it.sub
				if it.kind == cardMember {
					parts := []string{}
					if n := engineName(it.m.Agent); n != it.m.Name {
						parts = append(parts, n)
					}
					if it.m.ComputerName != "" && v.multiComputer() {
						parts = append(parts, it.m.ComputerName)
					}
					sub = strings.Join(append(parts, v.activityOf(it.m).text), " · ")
				}
				if sub != "" {
					ui.Text(c, sub).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
				}
			})
		})
		main.OnClick(func() { v.choose(it, false) })
		switch it.kind {
		case cardMember:
			if picked || hovered {
				v.cardButton(c, "see", tx.RoomCardSeeWork(), tx.RoomCardSeeWorkOfFmt(it.m.Name), false, func() { v.choose(it, true) })
			}
		case cardAdd:
			v.cardButton(c, "add-msg", tx.RoomCardAddMessage(), tx.RoomCardAddMessageOfFmt(it.label), true, func() { v.choose(it, false) })
			v.cardButton(c, "add-only", tx.RoomCardAddOnly(), tx.RoomCardAddOnlyOfFmt(it.label), false, func() { v.choose(it, true) })
		}
	})
}

// cardButton is one of a card line's actions: label shows, and name says
// for the line it acts on.
func (v *view) cardButton(c *ui.Context, key, label, name string, primary bool, run func()) {
	p := v.p
	b := ui.ButtonBase(c.Key("at-btn-"+key)).Padding(3, 9).Radius(7).Shrink(0).Label(name)
	b.KeepFocus()
	fg := p.Text
	switch {
	case primary:
		b.Background(p.Accent.Alpha(.14))
		fg = p.Accent
	case kit.TouchHover(c, b):
		b.Background(p.Hover)
	default:
		b.Border(1, p.Border)
	}
	b.Children(func() { ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine() })
	b.OnClick(run)
}

// leadTag marks the lead, whom the person's plain messages go to.
func (v *view) leadTag(c *ui.Context) {
	p := v.p
	ui.Box(c).Padding(0, 5).Radius(5).Background(p.Text.Alpha(.07)).Shrink(0).Children(func() {
		ui.Text(c, v.tx.RoomLeadTag()).FontSize(10.5).FontWeight(600).TextColor(p.Muted).SingleLine()
	})
}

// stack overlaps a few members' logos.
func (v *view) stack(c *ui.Context, ms []agentproto.RoomMember, size float32) {
	shown := ms[:min(len(ms), 3)]
	w := size + float32(max(len(shown)-1, 0))*size*.55
	ui.Box(c).Size(w, size).Shrink(0).Children(func() {
		for i, m := range shown {
			ui.Box(c.Key(i)).Absolute().Left(float32(i) * size * .55).Top(0).Children(func() { v.avatar(c, m, size, true) })
		}
	})
}

// toRow says who the message goes to, and opens the @ card to change it.
func (v *view) toRow(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	to := v.recipient()
	who := tx.RoomCardEveryone()
	if to != toEveryone {
		m, ok := v.e.Member(to)
		if to == "" {
			m, ok = v.lead()
		}
		if ok {
			who = m.Name
		}
	}
	ui.Row(c.Key("room-composer-to")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.RoomComposerTo()).FontSize(11.5).TextColor(p.Tertiary).SingleLine().Shrink(0)
		chip := ui.ButtonBase(c.Key("room-to-chip-"+v.args.BlockID)).Padding(2, 8, 2, 4).Radius(11).Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).
			Label(tx.RoomToFmt(who)).Role(ui.RolePopUpButton).Expanded(st.composer.card)
		chip.KeepFocus()
		if chip.Pressed() {
			chip.Background(p.Pressed)
		} else if kit.TouchHover(c, chip) || st.composer.card {
			chip.Background(p.Hover)
		} else {
			chip.Background(p.Text.Alpha(.05))
		}
		chip.Children(func() {
			switch {
			case st.composer.adding:
				ui.Text(c, tx.RoomCardAdding()).FontSize(12).TextColor(p.Muted).SingleLine()
			case to == toEveryone:
				v.stack(c, v.activeMembers(), 16)
				ui.Text(c, tx.RoomCardEveryone()).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine()
			case to != "":
				m, _ := v.e.Member(to)
				v.avatar(c, m, 16, false)
				ui.Text(c, m.Name).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			default:
				if m, ok := v.lead(); ok {
					v.avatar(c, m, 16, false)
					ui.Text(c, m.Name).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					v.leadTag(c)
				}
			}
			kit.WSChevronDownIcon.View(c, 10, p.Muted)
		})
		chip.OnClick(func() {
			st.composer.card, st.composer.pick, st.composer.focus = !st.composer.card, 0, true
			st.composer.dismissed = ""
		})
		if to != "" && !st.composer.adding {
			x := ui.ButtonBase(c.Key("room-to-clear-"+v.args.BlockID)).Size(18, 18).Radius(9).Center().Shrink(0).Label(tx.RoomComposerBackToLead())
			x.KeepFocus()
			if kit.TouchHover(c, x) {
				x.Background(p.Hover)
			}
			x.Children(func() { kit.CloseIcon.View(c, 9, p.Muted) })
			x.OnClick(func() { st.composer.to = "" })
		}
	})
}

// placeholder says who the message goes to, and how to pick someone else.
func (v *view) placeholder() string {
	tx := v.tx
	switch to := v.recipient(); {
	case to == toEveryone:
		return tx.RoomComposerToFmt(tx.RoomCardEveryoneLower())
	case to != "":
		m, _ := v.e.Member(to)
		return tx.RoomComposerToFmt(m.Name)
	}
	if m, ok := v.lead(); ok {
		return tx.RoomComposerLeadFmt(m.Name)
	}
	return tx.RoomComposerLabel()
}

func (v *view) composer(c *ui.Context) {
	p, tx, e, st := v.p, v.tx, v.e, v.st
	if e.State == agentproto.RoomStateEnded {
		ui.Row(c.Key("room-ended-note")).FillWidth().Justify(ui.Center).Padding(6, 0).Children(func() {
			ui.Text(c, tx.RoomEndedNote()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		return
	}
	send := func() {
		text := strings.TrimSpace(st.composer.draft)
		if text == "" || st.composer.sending || st.composer.adding {
			return
		}
		st.composer.sending = true
		v.ctrl.host.Rooms().Say(e.Key, v.recipient(), text, func(err error) {
			st.composer.sending = false
			if err != nil {
				v.ctrl.fail(tx, err)
				return
			}
			// The next message goes to the lead again, unless the person
			// picks somebody.
			st.composer.draft, st.composer.to = "", ""
			st.feed.pinned = true
		})
	}
	if st.composer.sendNow {
		st.composer.sendNow = false
		send()
	}
	box := ui.Column(c.Key("room-composer-"+v.args.BlockID)).FillWidth().Radius(13).Padding(8, 8, 8, 12).Gap(6).
		Background(p.SurfaceRaised).Border(1, p.Border)
	box.Children(func() {
		v.atCard(c)
		v.toRow(c)
		// Keyed: the lines that come and go above must not take the caret
		// out of the message being typed.
		ui.Row(c.Key("room-composer-row")).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
			in := ui.TextAreaBase(c.Key("room-composer-in-"+v.args.BlockID), &st.composer.draft).Bind(&st.composer.input).Grow(1).MinWidth(0).MinHeight(22).MaxHeight(160).
				FontSize(14).LineHeight(1.45).TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(v.placeholder()).Label(tx.RoomComposerLabel()).
				Padding(3, 0)
			if put := st.composer.put; put != "" || st.composer.clear {
				st.composer.put, st.composer.clear = "", false
				in.ReplaceText(0, math.MaxInt, put)
				st.composer.focus = true
			}
			if st.composer.focus {
				st.composer.focus = false
				st.composer.input.Focus(c)
			}
			in.OnTextKey(func(k ui.TextKey) bool {
				if v.cardKey(k) {
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					st.composer.draft, st.composer.sendNow = k.Text(), true
					return true
				}
				return false
			})
			side := v.ctrl.host.TouchControlSize(c, 28)
			ready := strings.TrimSpace(st.composer.draft) != "" && !st.composer.sending && !st.composer.adding
			btn := ui.ButtonBase(c.Key("room-send-"+v.args.BlockID)).Size(side, side).Radius(side / 2).Center().Shrink(0).Label(tx.RoomSend()).Disabled(!ready)
			bg, fg := p.Text.Alpha(.08), p.Tertiary
			if ready {
				bg, fg = p.Accent, p.AccentOnSolid
			}
			btn.Background(bg)
			kit.ApplyTouchPressScale(c, btn, .92, v.still(c))
			btn.Children(func() { kit.AgentSendIcon.View(c, 14, fg) })
			btn.OnClick(send)
		})
	})
}
