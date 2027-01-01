package chat

import (
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	// AgentSkillCardDelay is how long the pointer rests on a $skill before its
	// card shows, so that passing over the message box does not flash it.
	AgentSkillCardDelay = 160 * time.Millisecond
	// AgentSkillCardCloseDelay lets the pointer travel from a skill onto its
	// card.
	AgentSkillCardCloseDelay = 140 * time.Millisecond
	// agentSkillTokenWeight is the weight of the names in the message box.
	agentSkillTokenWeight = 500
	agentSkillCardWidth   = 336
)

type agentSkillToken = agentchat.SkillToken

// AgentSkillCardState is the card over a $skill in the message box.
type AgentSkillCardState struct {
	Open bool
	// Pinned is for a card that was clicked open, and stays.
	Pinned bool

	name, desc, path string
	Start, End       int

	// HoverKey is the skill under the pointer, and suppressKey the one whose
	// card was closed there: it opens again once the pointer was away.
	HoverKey, suppressKey string
	onCard                bool
}

func (st *AgentSkillCardState) setToken(tok agentSkillToken) {
	st.name, st.desc, st.path, st.Start, st.End = tok.Name, tok.Desc, tok.Path, tok.Start, tok.End
}

func (st *AgentSkillCardState) dismiss() {
	*st = AgentSkillCardState{HoverKey: st.HoverKey, suppressKey: st.suppressKey}
}

// closeAtPointer closes the card, which stays closed while the pointer is still
// at its skill.
func (st *AgentSkillCardState) closeAtPointer() {
	st.dismiss()
	if st.HoverKey != "" {
		st.suppressKey = st.HoverKey
	}
}

func agentSkillTokenKey(tok agentSkillToken) string { return strconv.Itoa(tok.Start) + ":" + tok.Name }

// skillCard shows what a skill that the message names is for, over its name.
type skillCard struct {
	chipBox
	st *AgentSkillCardState
	// wait ends what waits for the pointer to rest.
	wait *func()
}

// tokens are the skills that the message names.
func (b skillCard) tokens() []agentSkillToken {
	draft, proj := b.Pv.Draft, b.now.Proj
	if !strings.Contains(draft, "$") || (!b.now.HasProj || proj.ID == "") && len(b.Pv.SelectedSkills) == 0 {
		return nil
	}
	var skills []agentproto.SkillMeta
	if b.now.HasProj && proj.ID != "" {
		skills = b.paneSkills(b.Blk, b.Pv, proj.ID, b.now.Agent)
	}
	return agentchat.ScanSkillTokens(draft, agentMergeSkillCatalogWithInputs(skills, b.Pv.SelectedSkills))
}

// under is the skill at x and y of the text box.
func (b skillCard) under(x, y float32) (agentSkillToken, bool) {
	if !b.pops() {
		for _, tok := range b.tokens() {
			for _, r := range b.in.RangeRects(tok.Start, tok.End) {
				if x >= r.X-1 && x <= r.X+r.W+1 && y >= r.Y-1 && y <= r.Y+r.H+1 {
					return tok, true
				}
			}
		}
	}
	return agentSkillToken{}, false
}

// after has fn run in d, unless the pointer goes on first.
func (b skillCard) after(d time.Duration, fn func()) {
	*b.wait = ui.Current().After(d, fn)
}

func (b skillCard) hover(tok agentSkillToken, on bool) {
	st, key := b.st, ""
	if on {
		key = agentSkillTokenKey(tok)
	}
	if key == st.HoverKey {
		live.Quiet()
		return
	}
	st.HoverKey = key
	(*b.wait)()
	if !on {
		st.suppressKey = ""
	}
	switch {
	case st.Open && st.Pinned:
	case st.Open && on:
		st.setToken(tok)
	case st.Open:
		b.closesSoon()
	case on && key != st.suppressKey:
		b.after(AgentSkillCardDelay, func() {
			st.Open, st.Pinned = true, false
			st.setToken(tok)
		})
	}
}

// closesSoon closes the card once the pointer is neither at its skill nor on it.
func (b skillCard) closesSoon() {
	(*b.wait)()
	b.after(AgentSkillCardCloseDelay, func() {
		if !b.st.onCard && b.st.HoverKey == "" && !b.st.Pinned {
			b.st.dismiss()
		}
	})
}

// clicked opens the card of the skill that the caret was put in, to stay.
func (b skillCard) clicked() {
	st, start, end := b.st, 0, 0
	if start, end = b.in.TextSelection(); start != end {
		return
	}
	for _, tok := range b.tokens() {
		if start < tok.Start || start > tok.End {
			continue
		}
		// The caret is at a word that would open the list of skills as well. The
		// card is what was asked for.
		if trig := detectAgentComposerTrigger(b.Pv.Draft, start, end); trig.Kind != "" {
			b.Pv.TriggerUI.trig = trig
			b.Pv.TriggerUI.putListAway()
		}
		(*b.wait)()
		if st.Open && st.Pinned && st.Start == tok.Start {
			st.dismiss()
			st.suppressKey = agentSkillTokenKey(tok)
			return
		}
		st.Open, st.Pinned, st.suppressKey = true, true, ""
		st.setToken(tok)
		return
	}
	if st.Open && st.Pinned {
		st.dismiss()
	}
}

// follow has the card come with the pointer, and go with its skill. It is made
// in the slot of the text.
func (b skillCard) follow() {
	stop := func() {}
	b.wait = &stop
	st := b.st
	if !kit.HasTouchPointer() {
		b.in.OnPointerMove(func(x, y float32) {
			tok, on := b.under(x, y)
			b.hover(tok, on)
		})
		b.in.OnHover(func(over bool) {
			if !over {
				b.hover(agentSkillToken{}, false)
			}
		})
	}
	b.in.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerUp && ev.Button == 0 {
			ui.Current().Post(b.clicked)
		}
	})
	live.Sync(func() {
		if !st.Open {
			return
		}
		for _, tok := range b.tokens() {
			if tok.Start == st.Start && tok.End == st.End && tok.Name == st.name {
				return
			}
		}
		st.dismiss()
	})
	if kit.IsPhoneWorkspace() {
		b.sheet()
		return
	}
	live.Show(func() bool { return st.Open }, b.card)
}

// sheet is the card on a phone.
func (b skillCard) sheet() {
	open := live.Via(func() bool { return b.st.Open }, func(on bool) {
		if !on {
			b.st.dismiss()
		}
	})
	kit.PhonePopoverOrSheet(b.in.Element, kit.PhonePopoverSheetOpts{
		Key: "composer-skill-sheet-" + b.Blk.ID, Open: open, SheetBg: b.surf().PopoverBg, BorderCol: b.surf().PopoverBorder,
		OnOpenSheet: func() { ui.Current().Blur() },
	}, func(ui.Element, bool) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(4, 2, 10, 2), s.Gap(10)).Children(func() {
			b.about(28, kit.FontHeading, s.Of(s.FontSize(kit.FontReading), s.LineHeight(1.45)), func(view ui.Element) {
				view.Style(s.Width(s.Fill), s.MinHeight(46), s.PaddingX(14), s.Radius(12), s.BorderWidth(.5))
				kit.ApplyTouchPressScale(view, .98, kit.MotionContextDisabled())
			}, kit.FontReading)
		})
	})
}

// card is the card beside the skill.
func (b skillCard) card() {
	st, lines := b.st, b.in.TrackLines()
	// Around the whole name, which may go over lines.
	place := live.Of(func() ui.Rect {
		lines.Get()
		var all ui.Rect
		for i, r := range b.in.RangeRects(st.Start, st.End) {
			if i == 0 {
				all = r
				continue
			}
			right, low := max(all.X+all.W, r.X+r.W), max(all.Y+all.H, r.Y+r.H)
			all.X, all.Y = min(all.X, r.X), min(all.Y, r.Y)
			all.W, all.H = right-all.X, low-all.Y
		}
		dx, dy := b.inSlot()
		all.X, all.Y, all.W, all.H = all.X+dx, all.Y+dy, max(1, all.W), max(1, all.H)
		return all
	})
	marker := ui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(func() float32 { return place().X }), s.Top(func() float32 { return place().Y }),
		s.Width(func() float32 { return place().W }), s.Height(func() float32 { return place().H }))
	ui.AttachTo(marker, ui.Placement{Side: ui.SideTop, Align: s.Start, Offset: 8, EdgeMargin: 10}, func(panel ui.Element) {
		ground := b.surf().PopoverBg
		ground.A = 255
		panel.Role(ui.RolePopup).Style(s.Direction(s.Vertical), s.Width(agentSkillCardWidth), s.MaxWidth(s.Percent(92)), s.Padding(14, 14, 12, 14), s.Gap(9), s.Radius(12),
			s.Background(ground), kit.CrystalRim(b.T.Dark, kit.HighContrast(), b.P, .22, s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, .24)}))
		panel.OnHover(func(on bool) {
			if st.onCard = on; !on && !st.Pinned {
				b.closesSoon()
			}
		})
		// A press in the text is a click on a skill, or the caret put elsewhere.
		panel.OnPressOutside(func() {
			if !b.in.Hovering().Peek() {
				st.closeAtPointer()
			}
		})
		panel.OverlayShortcut(0, ui.KeyEscape, st.closeAtPointer)
		panel.Children(func() {
			b.about(26, kit.FontBody, s.Of(s.FontSize(kit.FontBody), s.LineHeight(1.42), s.MaxLines(9)), func(view ui.Element) {
				view.Style(s.AlignSelf(s.Start), s.Height(30), s.PaddingX(12), s.Radius(8), s.BorderWidth(1), kit.Hovered(s.Background(b.surf().RowHover)))
			}, kit.FontLabel)
		})
	})
}

// about is what the card tells. tile is the size of its sign, and dress gives
// the button that opens the skill's instructions its shape.
func (b skillCard) about(tile, titleSize float32, text s.Attr, dress func(view ui.Element), viewSize float32) {
	p, tx, st := b.P, b.Tx, b.st
	ui.Row().Style(s.Width(s.Fill), s.Gap(9)).Children(func() {
		ui.Row().Style(s.Width(tile), s.Height(tile), s.Radius(8), s.Justify(s.Center), s.NoShrink(true),
			s.Background(p.Accent.Alpha(.13)), s.BorderWidth(.5), s.BorderColor(p.Accent.Alpha(.28))).Children(func() { kit.SkillIcon.StandardView(p.Accent) })
		ui.Text(live.Of(func() string { return "$" + st.name })).Style(s.FontSize(titleSize), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0))
	})
	live.Show(func() bool { return st.desc != "" }, func() {
		ui.Text(live.Of(func() string { return st.desc })).Style(s.TextColor(p.Text), text)
	})
	live.Show(func() bool { return st.path != "" }, func() {
		label := tx.AgentSkillPreviewViewInstructions()
		view := ui.ButtonBase().Key("composer-skill-card-view").Label(label).Tooltip(label).
			Style(s.NoShrink(true), s.BorderColor(b.surf().PopoverBorder), s.Background(b.surf().SegmentTrackBg), s.Pressed(s.Background(p.Pressed)))
		dress(view)
		view.Children(func() {
			ui.Text(label).Style(s.FontSize(viewSize), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
		})
		view.OnClick(func() {
			kit.PlayTouchHapticSelection()
			path := st.path
			st.dismiss()
			b.openSkillFile(b.Blk, b.now.Proj, path)
		})
	})
}

// openSkillFile shows what a skill tells the agent.
func (a *Controller) openSkillFile(blk *kit.UIBlock, proj agentproto.Project, path string) {
	if path == "" {
		return
	}
	block := ""
	if blk != nil {
		block = blk.ID
	}
	a.Host.OpenFilePreviewFromBlock(block, proj.RootPath, kit.FilePreviewTarget{Path: path})
}
