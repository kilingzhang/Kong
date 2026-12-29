package chat

import (
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// flowMenuState is where the user is in the picker of Workflows while it is open.
type flowMenuState struct {
	open bool
	// at is the line the arrow keys are on: a Workflow by its place, after them
	// the one for none, or -1. shown is the one last scrolled into view.
	at, shown int
	// draft is what the message box held as the picker opened. Writing on puts
	// the picker away, so that Return sends again.
	draft  string
	scroll ui.ScrollState
}

// flowMenuPen draws the picker behind the Workflow button that is on: which
// Workflow the message starts, whether the run gets a worktree, and starting
// none. It looks and works as the pickers of the project and the branch do.
type flowMenuPen struct {
	*composerRenderCtx
	a      *Controller
	offers []agentchat.FlowOffer
	sheet  bool
	// laid says that the panel was laid out before this frame.
	laid bool
	rowH float32
}

func (a *Controller) toggleFlowMenu(c *ui.Context, fc *composerRenderCtx) {
	a.Host.TouchHapticSelection(c)
	pv := fc.Pv
	if pv.Flow.menu.open {
		pv.Flow.menu.open = false
		return
	}
	a.openFlowMenu(c, fc.Tx, fc.flow.at, pv, fc.flow.offer.FlowPick)
}

// openFlowMenu opens the picker, with the arrow keys on a Workflow.
func (a *Controller) openFlowMenu(c *ui.Context, tx locales.Messages, place agentchat.FlowPlace, pv *PaneView, on agentchat.FlowPick) {
	at := slices.IndexFunc(a.Host.FlowStart().FlowOffers(tx, place, pv.Flow.Pick), func(o agentchat.FlowOffer) bool { return o.FlowPick == on })
	pv.Flow.menu = flowMenuState{open: true, at: at, shown: -1, draft: pv.Draft}
	if kit.UsesTouchControls(c) {
		a.Host.BlurFocusedInputs(c)
	} else {
		pv.CompFocus.ComposerHandle.Focus() // The arrow keys come from there.
	}
}

func (a *Controller) pickFlow(pv *PaneView, o agentchat.FlowOffer) {
	pv.Flow.Pick, pv.Flow.menu.open = o.FlowPick, false
	pv.CompFocus.ComposerHandle.Focus()
	a.Host.InvalidateAllWindows()
}

// handleFlowMenuKey is what a key without modifiers does while the picker is
// open. It reports whether the picker took it.
func (a *Controller) handleFlowMenuKey(fc *composerRenderCtx, key ui.Key) bool {
	m := &fc.Pv.Flow.menu
	if !m.open {
		return false
	}
	offers := a.Host.FlowStart().FlowOffers(fc.Tx, fc.flow.at, fc.Pv.Flow.Pick)
	lines := len(offers) + 1
	at := min(m.at, lines-1)
	switch key {
	case ui.KeyEscape:
		m.open = false
	case ui.KeyDown:
		m.at = (at + 1) % lines
	case ui.KeyUp:
		m.at = (max(at, 0) - 1 + lines) % lines
	case ui.KeyEnter:
		switch {
		case at < 0:
			m.open = false
		case at < len(offers):
			a.pickFlow(fc.Pv, offers[at])
		default:
			a.putFlowOff(fc.Pv)
		}
	default:
		return false
	}
	a.Host.InvalidateAllWindows()
	return true
}

func (a *Controller) renderFlowMenu(c *ui.Context, fc *composerRenderCtx, anchor ui.Element) {
	m, surf, title, key := &fc.Pv.Flow.menu, fc.Surf, fc.Tx.FlowTitle(), "composer-flow-menu-"+fc.Blk.ID
	if m.draft != fc.Pv.Draft {
		m.open = false
	}
	if !m.open && !kit.PhoneSheetShown(c, key) {
		return
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: key, Open: &m.open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		// The message box passes these keys on while the caret is in it. They
		// come here when it is not, as with a sheet over the box, whose line
		// has the focus and takes Return itself.
		for _, k := range []ui.Key{ui.KeyDown, ui.KeyUp, ui.KeyEnter} {
			if panel.OverlayShortcut(0, k) {
				a.handleFlowMenuKey(fc, k)
			}
		}
		d := flowMenuPen{composerRenderCtx: fc, a: a, offers: a.Host.FlowStart().FlowOffers(fc.Tx, fc.flow.at, fc.Pv.Flow.Pick), sheet: sheet, laid: panel.LayoutBounds().H > 0, rowH: 48}
		// A new chat says with its Worktree chip where the run works.
		folder := fc.Blk.SessionID != "" && !a.AgentProjectLacksGit(fc.Proj)
		scrolls, most := m.scroll.MaxY > 0, float32(math.MaxFloat32)
		if !sheet {
			d.rowH = kit.WorkspaceControlSize(c, 32)
			kit.StylePickerPanel(c, panel, surf, title, 332)
			lines := func(n float32) float32 { return n*(d.rowH+2) + 8 }
			// Around the list are the panel's border, the title, and under a rule
			// each No Workflow and the switch.
			rest := 2 + d.titleH(false) + 1 + lines(1)
			if folder {
				rest += 1 + lines(1)
			}
			all := lines(float32(len(d.offers)))
			room := kit.PlacePickerPanelOver(c, panel, anchor, fc.Pv.ComposerCardBounds, min(320, rest+all)) - rest
			if scrolls = all > room; scrolls {
				// Whole lines only, so that none is cut under the title.
				room -= d.titleH(true) + 1 - d.titleH(false)
				most = lines(max(1, float32(math.Floor(float64((room-8)/(d.rowH+2))))))
			}
		}
		d.title(c, title, scrolls)
		// The bar stays while there is more than fits: such a list looks whole.
		ui.Scroll(c.Key(key+"-scroll")).FillWidth().Shrink(1).MinHeight(0).MaxHeight(most).TrackScroll(&m.scroll).
			ScrollbarAxes(false, !sheet).KeepScrollbars(!sheet).ScrollbarStyle(kit.AgentReqScrollbarStyle(fc.Tones)).Children(func() {
			d.group(c, "offers", func() {
				for i, o := range d.offers {
					d.line(c, i, o.Name, o.About, o.FlowPick == fc.flow.offer.FlowPick, func() { a.pickFlow(fc.Pv, o) })
				}
			})
		})
		if folder {
			d.rule(c)
			d.group(c, "folder", func() { d.folder(c) })
		}
		d.rule(c)
		d.group(c, "off", func() {
			d.line(c, len(d.offers), fc.Tx.FlowBoxOff(), "", false, func() { a.putFlowOff(fc.Pv) })
		})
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

func (d flowMenuPen) title(c *ui.Context, title string, scrolls bool) {
	text := ui.Text(c, title).FontWeight(kit.WeightStrong).SingleLine().Shrink(0).Role(ui.RoleHeading)
	if d.sheet {
		text.FontSize(kit.FontHeading).TextColor(d.P.Text).Padding(0, d.padX(), 8, d.padX())
	} else {
		text.FontSize(kit.FontCaption).TextColor(d.Tones.Tertiary).Height(d.titleH(scrolls)).Padding(9, 14, 0, 14)
	}
	if scrolls {
		d.rule(c)
	}
}

func (d flowMenuPen) rule(c *ui.Context) {
	ui.Box(c).Height(1).FillWidth().Background(d.Surf.PopoverBorder).Shrink(0)
}

// group sets lines in from the panel's edges, so that their words start under
// the title's.
func (d flowMenuPen) group(c *ui.Context, key string, lines func()) {
	col := ui.Column(c.Key("flow-menu-" + key)).FillWidth().Shrink(0).Gap(2)
	if d.sheet {
		col.Padding(4, 0)
	} else {
		col.Padding(5, 6)
	}
	col.Children(lines)
}

// line is a choice: its name, and at the end of the line what it does.
func (d flowMenuPen) line(c *ui.Context, index int, name, about string, picked bool, pick func()) {
	m := &d.Pv.Flow.menu
	radius, size := float32(7), kit.FontBody
	if d.sheet {
		radius, size = 10, kit.FontHeading
	}
	row := ui.ButtonBase(c.Key(index)).FillWidth().Height(d.rowH).Shrink(0).Padding(0, d.padX()).Radius(radius).Gap(16).
		AlignItems(ui.Center).Justify(ui.Start).KeepFocus().Label(name).Description(about).AccessSelected(picked).FocusRing(m.at != index)
	switch {
	case row.Pressed():
		row.Background(d.P.Pressed)
	case picked:
		row.Background(d.Surf.RowSelected)
	case m.at == index:
		// Return picks this line, so it stands out the most.
		row.Background(d.Surf.PopoverBorder)
	case kit.TouchHover(c, row) && c.Theme().Dark:
		// RowHover is all but the panel's own color there.
		row.Background(d.P.Hover)
	case kit.TouchHover(c, row):
		row.Background(d.Surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, row, .985, d.DisableMotion)
	row.Children(func() {
		// What a sheet asks for before it was laid out is lost.
		if m.at == index && m.shown != index && (!d.sheet || d.laid) {
			m.shown = index
			// It comes into view with the room it has around it in the list.
			ui.Box(c.Key("around")).Absolute().Top(-5).Right(0).Bottom(-5).Left(0).IgnoreInput(true).ScrollIntoView()
			if d.sheet && d.a.Host.IsDesktopPlatform() {
				row.Focus()
			}
		}
		text := ui.Text(c, name).FontSize(size).TextColor(d.P.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		if picked {
			text.FontWeight(kit.WeightStrong)
		}
		if index == len(d.offers) {
			text.TextColor(d.Tones.Secondary)
		}
		if about == "" {
			return
		}
		does := ui.Text(c, about).FontSize(kit.FontLabel).TextColor(d.Tones.Tertiary).SingleLine().Ellipsis("…").TextAlign(ui.End).Grow(1).MinWidth(96).Shrink(4)
		if m.at == index && !picked {
			does.TextColor(d.Tones.Secondary) // The ground of this line is the strongest.
		}
		if !d.sheet && (text.Truncated() || does.Truncated()) {
			row.Tooltip(name + "\n" + about)
		}
	})
	row.OnClick(func() {
		d.a.Host.TouchHapticSelection(c)
		pick()
	})
}

// folder is the switch that gives the run of a chat that goes on a worktree of
// its own. Its words flip it too.
func (d flowMenuPen) folder(c *ui.Context) {
	own, title, hint := !d.Pv.Flow.InProject, d.Tx.FlowBeginFolderOwn(), d.Tx.FlowBeginFolderOwnHint()
	set := func(on bool) {
		d.a.Host.TouchHapticSelection(c)
		d.Pv.Flow.InProject = !on
	}
	rowH := d.rowH
	if d.sheet {
		rowH = 60
	}
	ui.Row(c.Key("row")).FillWidth().MinHeight(rowH).Padding(0, d.padX()).Gap(10).AlignItems(ui.Stretch).Children(func() {
		words := ui.ButtonBase(c.Key("words")).Column().Grow(1).MinWidth(0).Gap(1).AlignItems(ui.Start).Justify(ui.Center).
			TabStop(false).KeepFocus().Label(title)
		size := kit.FontBody
		if d.sheet {
			size = kit.FontHeading
			words.Padding(8, 0)
		} else {
			words.Tooltip(hint)
		}
		words.Children(func() {
			ui.Text(c, title).FontSize(size).TextColor(d.P.Text).SingleLine()
			if d.sheet {
				ui.Text(c, hint).FontSize(kit.FontLabel).TextColor(d.Tones.Tertiary).MaxLines(2)
			}
		})
		words.OnClick(func() { set(!own) })
		ui.Row(c.Key("end")).Shrink(0).AlignItems(ui.Center).Children(func() {
			next := own
			c.Key("switch")
			if kit.SettingsSwitchKeyed(c, &next).Label(title).Shrink(0).KeepFocus().Changed() {
				set(next)
			}
		})
	})
}
