package chat

import (
	"math"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// flowMenuState is where the user is in the picker of Workflows while it is open.
type flowMenuState struct {
	open ui.Signal[bool]
	// at is the line the arrow keys are on: a Workflow by its place, after them
	// the one for none, or -1.
	at int
	// draft is what the message box held as the picker opened. Writing on puts
	// the picker away, so that Return sends again.
	draft  string
	scroll ui.ScrollState
}

func (b composer) toggleFlowMenu() {
	kit.PlayTouchHapticSelection()
	if open := &b.Pv.flowMenu.open; open.Peek() {
		open.Set(false)
		return
	}
	b.openFlowMenu(b.Tx, b.now.Flow.at, b.Pv, b.now.Flow.offer.FlowPick)
}

// openFlowMenu opens the picker, with the arrow keys on a Workflow.
func (a *Controller) openFlowMenu(tx locales.Messages, place agentchat.FlowPlace, pv *PaneView, on agentchat.FlowPick) {
	m := &pv.flowMenu
	m.at = slices.IndexFunc(a.Host.FlowStart().FlowOffers(tx, place, pv.Flow.Pick), func(o agentchat.FlowOffer) bool { return o.FlowPick == on })
	m.draft = pv.Draft
	if kit.HasTouchPointer() {
		ui.Current().Blur()
	} else if box := pv.composer(); box != nil {
		box.Focus() // The arrow keys come from there, and a sheet gives the focus back to it.
	}
	m.open.Set(true)
}

func (a *Controller) pickFlow(pv *PaneView, o agentchat.FlowOffer) {
	pv.Flow.Pick = o.FlowPick
	pv.flowMenu.open.Set(false)
	pv.FocusComposer()
}

func (b composer) flowOffers() []agentchat.FlowOffer {
	return b.Host.FlowStart().FlowOffers(b.Tx, b.now.Flow.at, b.Pv.Flow.Pick)
}

// flowMenuKey is what a key without modifiers does while the picker is open. It
// reports whether the picker took it.
func (b composer) flowMenuKey(key ui.Key) bool {
	m := &b.Pv.flowMenu
	if !m.open.Peek() {
		return false
	}
	offers := b.flowOffers()
	lines := len(offers) + 1
	at := min(m.at, lines-1)
	switch key {
	case ui.KeyEscape:
		m.open.Set(false)
	case ui.KeyDown:
		m.at = (at + 1) % lines
	case ui.KeyUp:
		m.at = (max(at, 0) - 1 + lines) % lines
	case ui.KeyEnter:
		switch {
		case at < 0:
			m.open.Set(false)
		case at < len(offers):
			b.pickFlow(b.Pv, offers[at])
		default:
			b.putFlowOff(b.Pv)
		}
	default:
		return false
	}
	return true
}

// flowMenuPen draws the picker behind the Workflow button that is on: which
// Workflow the message starts, whether the run gets a worktree, and starting
// none. It looks and works as the pickers of the project and the branch do.
type flowMenuPen struct {
	composer
	offers func() []agentchat.FlowOffer
	sheet  bool
	rowH   float32
	// high is how much of the lines there is room for.
	high func() float32
}

func (b composer) flowMenu(anchor ui.Element) {
	m, surf, title, key := &b.Pv.flowMenu, b.surf(), b.Tx.FlowTitle(), "composer-flow-menu-"+b.Blk.ID
	live.Sync(func() {
		if m.draft != b.Pv.Draft && m.open.Peek() {
			m.open.Set(false)
		}
	})
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: key, Open: &m.open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, Place: kit.PickerPlace,
	}, func(panel ui.Element, sheet bool) {
		// The message box passes these keys on while the caret is in it. They
		// come here when it is not, as with a sheet over the box, whose line
		// has the focus and takes Return itself.
		for _, k := range []ui.Key{ui.KeyDown, ui.KeyUp, ui.KeyEnter} {
			panel.OverlayShortcut(0, k, func() { b.flowMenuKey(k) })
		}
		d := flowMenuPen{composer: b, offers: live.Memo(b.flowOffers), sheet: sheet, rowH: 48}
		// A new chat says with its Worktree chip where the run works.
		folder := live.Of(func() bool { return b.sid() != "" && !b.AgentProjectLacksGit(b.now.Proj) })
		scrolls, most := live.Of(func() bool { return m.scroll.MaxY() > 0 }), func() float32 { return math.MaxFloat32 }
		if !sheet {
			d.rowH = kit.WorkspaceControlSize(32)
			kit.StylePickerPanel(panel, surf, title, 332)
			scrolls, most = d.room(panel, anchor, folder)
		}
		d.title(title, scrolls)
		// The bar stays while there is more than fits: such a list looks whole.
		lines := ui.ScrollView().Key(key + "-scroll")
		d.high = func() float32 { return lines.Size().Get().Height }
		lines.TrackScroll(&m.scroll).ScrollbarAxes(false, !sheet).KeepScrollbars(!sheet).
			ScrollbarStyle(kit.AgentReqScrollbarStyle(b.Tones)).Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0), s.MaxHeight(most)).Children(func() {
			d.group("offers", func() {
				live.From(d.offers, func(offers []agentchat.FlowOffer) {
					for i, o := range offers {
						d.line(flowMenuLine{at: live.Just(i), name: o.Name, about: o.About, pick: func() { b.pickFlow(b.Pv, o) },
							picked: func() bool { return o.FlowPick == b.now.Flow.offer.FlowPick }})
					}
				})
			})
		})
		live.Show(folder, func() {
			d.rule()
			d.group("folder", d.folder)
		})
		d.rule()
		d.group("off", func() {
			d.line(flowMenuLine{at: func() int { return len(d.offers()) }, name: b.Tx.FlowBoxOff(), quiet: true, picked: live.Just(false), pick: func() { b.putFlowOff(b.Pv) }})
		})
	})
}

// room places the panel, and tells whether its list scrolls and how high that
// gets: whole lines only, so that none is cut under the title.
func (d flowMenuPen) room(panel, anchor ui.Element, folder func() bool) (scrolls func() bool, most func() float32) {
	lines := func(n float32) float32 { return n*(d.rowH+2) + 8 }
	// Around the list are the panel's border, the title, and under a rule each
	// No Workflow and the switch.
	rest := func() float32 {
		high := 2 + d.titleH(false) + 1 + lines(1)
		if folder() {
			high += 1 + lines(1)
		}
		return high
	}
	all := func() float32 { return lines(float32(len(d.offers()))) }
	high := kit.PickerPanelRoomOver(panel, anchor, d.at.card, func() float32 { return min(320, rest()+all()) })
	scrolls = live.Of(func() bool { return all() > high()-rest() })
	return scrolls, live.Of(func() float32 {
		if !scrolls() {
			return math.MaxFloat32
		}
		room := high() - rest() - d.titleH(true) - 1 + d.titleH(false)
		return lines(max(1, float32(math.Floor(float64((room-8)/(d.rowH+2))))))
	})
}

func (d flowMenuPen) padX() float32 {
	if d.sheet {
		return 12
	}
	return 8
}

// titleH is the height of the title over a panel's list, with room under it
// when the lines scroll away there.
func (d flowMenuPen) titleH(scrolls bool) float32 {
	if scrolls {
		return 31
	}
	return 23
}

func (d flowMenuPen) title(title string, scrolls func() bool) {
	text := ui.Text(title).Role(ui.RoleHeading).Style(s.FontWeight(kit.WeightStrong), s.SingleLine(true), s.NoShrink(true))
	if d.sheet {
		text.Style(s.FontSize(kit.FontHeading), s.TextColor(d.P.Text), s.Padding(0, d.padX(), 8, d.padX()))
	} else {
		text.Style(s.FontSize(kit.FontCaption), s.TextColor(d.Tones.Tertiary), s.Height(func() float32 { return d.titleH(scrolls()) }), s.Padding(9, 14, 0, 14))
	}
	live.Show(scrolls, d.rule)
}

func (d flowMenuPen) rule() {
	ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(d.surf().PopoverBorder), s.NoShrink(true))
}

// group sets lines in from the panel's edges, so that their words start under
// the title's.
func (d flowMenuPen) group(key string, lines func()) {
	col := ui.Column().Key("flow-menu-"+key).Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(2), s.Padding(5, 6))
	if d.sheet {
		col.Style(s.Padding(4, 0))
	}
	col.Children(lines)
}

// flowMenuLine is a choice: its name, and at the end of the line what it does.
type flowMenuLine struct {
	at          func() int
	name, about string
	quiet       bool
	picked      func() bool
	pick        func()
}

func (d flowMenuPen) line(o flowMenuLine) {
	m, p, surf := &d.Pv.flowMenu, d.P, d.surf()
	radius, size := float32(7), kit.FontBody
	if d.sheet {
		radius, size = 10, kit.FontHeading
	}
	picked, here := live.Of(o.picked), live.Of(func() bool { return m.at == o.at() })
	// RowHover is all but the panel's own color in the dark.
	hover := surf.RowHover
	if d.T.Dark {
		hover = p.Hover
	}
	row := ui.ButtonBase().KeepFocus().Label(o.name).Description(o.about).AccessSelected(picked).FocusRing(false).Style(
		s.Width(s.Fill), s.Height(d.rowH), s.NoShrink(true), s.PaddingX(d.padX()), s.Radius(radius), s.Gap(16), s.Justify(s.Start),
		kit.Hovered(s.Background(hover)),
		// Return picks the line the keys are on, so it stands out the most.
		kit.Holds(func() bool { return here() && !picked() }, s.Background(surf.PopoverBorder)),
		kit.Holds(picked, s.Background(surf.RowSelected)), s.Pressed(s.Background(p.Pressed)))
	kit.ApplyTouchPressScale(row, .985, kit.MotionContextDisabled())
	row.Children(func() {
		// It comes into view with the room it has around it in the list.
		around := ui.Box().Style(s.Position(s.Absolute), s.Top(-5), s.Right(0), s.Bottom(-5), s.Left(0)).IgnoreInput(true)
		// The title takes some of the room once the list turns out longer than that.
		type at struct {
			here bool
			high float32
		}
		ui.Watch(func() at { return at{here(), d.high()} }, func(now, _ at) {
			if !now.here {
				return
			}
			ui.Current().Post(func() {
				around.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
				if d.sheet && d.Host.IsDesktopPlatform() {
					row.Focus()
				}
			})
		})
		text := ui.Text(o.name).Style(s.FontSize(size), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1),
			s.When(picked, s.FontWeight(kit.WeightStrong)))
		if o.quiet {
			text.Style(s.TextColor(d.Tones.Secondary))
		}
		if o.about == "" {
			return
		}
		does := ui.Text(o.about).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Tertiary), s.SingleLine(true), s.Ellipsis("…"), s.TextAlign(s.End), s.Grow(1), s.MinWidth(96), s.Shrink(4),
			// The ground of the line the keys are on is the strongest.
			s.When(live.Of(func() bool { return here() && !picked() }), s.TextColor(d.Tones.Secondary)))
		if !d.sheet {
			row.Tooltip(func() string {
				if text.Truncated().Get() || does.Truncated().Get() {
					return o.name + "\n" + o.about
				}
				return ""
			})
		}
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
		o.pick()
	})
}

// folder is the switch that gives the run of a chat that goes on a worktree of
// its own. Its words flip it too.
func (d flowMenuPen) folder() {
	title, hint, pv := d.Tx.FlowBeginFolderOwn(), d.Tx.FlowBeginFolderOwnHint(), d.Pv
	own := live.Via(func() bool { return !pv.Flow.InProject }, func(on bool) {
		kit.PlayTouchHapticSelection()
		pv.Flow.InProject = !on
	})
	rowH, size := d.rowH, kit.FontBody
	if d.sheet {
		rowH, size = 60, kit.FontHeading
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(rowH), s.PaddingX(d.padX()), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		words := ui.ButtonBase().Style(s.Direction(s.Vertical), s.Grow(1), s.MinWidth(0), s.Gap(1), s.Align(s.Start), s.Justify(s.Center)).
			TabStop(false).KeepFocus().Label(title)
		if d.sheet {
			words.Style(s.Padding(8, 0))
		} else {
			words.Tooltip(hint)
		}
		words.Children(func() {
			ui.Text(title).Style(s.FontSize(size), s.TextColor(d.P.Text), s.SingleLine(true))
			if d.sheet {
				ui.Text(hint).Style(s.FontSize(kit.FontLabel), s.TextColor(d.Tones.Tertiary), s.MaxLines(2))
			}
		})
		words.OnClick(func() { own.Set(!own.Peek()) })
		ui.Row().Style(s.NoShrink(true)).Children(func() { kit.SettingsSwitch(own).Label(title).Style(s.NoShrink(true)).KeepFocus() })
	})
}
