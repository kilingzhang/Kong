package toolcards

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// section is one of the files of an opened card.
type section struct {
	fileRef
	path, rel string
	counts
	// change is what became of the file, if it was not only edited: "add",
	// "delete", or "move".
	change string
}

// sections draws the files of an opened card below each other. The header of the
// one that shows stays in view.
type sections struct {
	card
	key  string
	all  []section
	made []ui.Element
	// copyButton is in the first header.
	copyButton func()
}

// changeBadge says what became of a file.
func (c card) changeBadge(change string) {
	p, tx := c.P, c.Tx
	switch change {
	case "add":
		kit.RenderToolCardBadge(p.SuccessContainer, s.Color{}, p.SuccessOnContainer, tx.AgentToolDiffAdded(), false)
	case "delete":
		kit.RenderToolCardBadge(p.DangerContainer, s.Color{}, p.DangerOnContainer, tx.AgentToolDiffDeleted(), false)
	case "move":
		kit.RenderToolCardBadge(p.InfoContainer, s.Color{}, p.InfoOnContainer, tx.AgentToolDiffMoved(), false)
	}
}

func newSections(c card, key string, all []section, copyButton func()) *sections {
	return &sections{card: c, key: key, all: all, made: make([]ui.Element, len(all)), copyButton: copyButton}
}

// draw draws section i with body under its header.
func (d *sections) draw(i int, body func()) {
	d.made[i] = ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true))
	d.made[i].Children(func() {
		d.header(i)
		body()
	})
}

func (d *sections) header(i int) {
	is := d.all[i]
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Background(d.ct.StickyBg), s.Position(s.Sticky), s.Top(0), s.ZIndex(2)).Children(func() {
		if i > 0 {
			d.rule()
		}
		ui.Row().Style(s.Height(26), s.Padding(0, 12, 0, 8), s.Gap(6), s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			d.changeBadge(is.change)
			d.chip(chip{fileRef: is.fileRef, name: is.rel, icon: kit.ToolFileIcon(is.path), high: 21, side: 6, gap: 5, ground: d.ct.BadgeBg,
				marks: func() { d.card.counts(is.counts, d.tiny) }})
			ui.Box().Style(s.Grow(1))
			if len(d.all) > 1 {
				d.menu(i)
			}
			if i == 0 && d.copyButton != nil {
				d.copyButton()
			}
		})
		d.rule()
	})
}

// menu tells which of the files section i is, and goes to another.
func (d *sections) menu(i int) {
	p, tones, tx, open := d.P, d.Tones, d.Tx, kit.KeptOpen("sections-menu-"+d.key+"-"+strconv.Itoa(i))
	count := strconv.Itoa(i+1) + "/" + strconv.Itoa(len(d.all))
	btn := ui.ButtonBase().Key("sections-"+strconv.Itoa(i)).Label(tx.AgentToolJumpToFile()+" "+count).Tooltip(tx.AgentToolJumpToFile()).
		Style(s.Height(20), s.PaddingX(6), s.Radius(5), s.Gap(3), s.Align(s.Center), s.NoShrink(true), s.BorderWidth(.5), s.BorderColor(d.ct.BadgeBorder),
			s.Background(d.ct.BadgeBg), kit.Hovered(s.Background(p.Hover)), kit.Holds(open.Get, s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
		OnClick(func() { open.Update(func(on bool) bool { return !on }) }).
		Children(func() {
			ui.Text(count).Style(d.tiny, s.FontFeatures("tnum"), s.TextColor(tones.Secondary), s.SingleLine(true))
			kit.AgentMoreChevDn.StandardView(tones.Tertiary)
		})
	theme := kit.Theme()
	_, _, _, _, selected, _, _, ground := kit.SettingsSurfacesFor(theme)
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{
		Key: "sections-" + d.key + "-" + strconv.Itoa(i), Open: open, Title: tx.AgentToolJumpToFile(), SheetBg: ground, BorderCol: theme.Border,
		Place: ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4, EdgeMargin: 8},
	}, func(panel ui.Element, sheet bool) {
		scroll, gap := s.Of(s.MaxHeight(228)), float32(2)
		if sheet {
			scroll, gap = s.Of(s.Grow(1), s.MinHeight(0), s.PaddingBottom(8)), 5
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4, 4, 4), s.NoShrink(true)).Children(func() {
				ui.Text(tx.AgentToolJumpToFile()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Secondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		} else {
			panel.Style(s.Width(272), s.MaxHeight(240), s.Padding(5), s.Gap(2), s.Radius(9), s.Background(ground), s.BorderWidth(1), s.BorderColor(theme.Border),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, .22)}))
		}
		ui.ScrollView().Style(s.Width(s.Fill), s.Gap(gap), scroll).Children(func() {
			for j := range d.all {
				d.option(j, j == i, sheet, selected, func() {
					open.Set(false)
					d.goTo(j)
				})
			}
		})
	})
}

func (d *sections) goTo(i int) {
	at := ui.ScrollIntoViewOptions{Align: s.Start, NearestContainer: true}
	if !kit.MotionContextDisabled() {
		glide := kit.MotionScrollGlideAnimForMode(kit.MotionContextMode())
		at.Animation = &glide
	}
	d.made[i].ScrollIntoView(at)
}

// option is section i in the menu, chosen if it is the one the menu is of.
func (d *sections) option(i int, chosen, sheet bool, selected s.Color, choose func()) {
	p, is := d.P, d.all[i]
	btn := ui.ButtonBase().Label(is.rel).AccessSelected(chosen).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Start), s.MinWidth(0))
	name := s.Of(d.code)
	if sheet {
		btn.Style(s.MinHeight(46), s.Radius(12), s.Padding(8, 12), s.Gap(10), s.NoShrink(true), s.Background(p.SurfaceSubtle), s.BorderWidth(.5), s.BorderColor(p.Border))
		if chosen {
			btn.Style(s.Background(selected), s.BorderColor(p.Accent.Alpha(.35)))
		}
		kit.ApplyTouchPressScale(btn, .98, kit.MotionContextDisabled())
		name = s.Of(d.code, s.FontSize(max(kit.FontBody, d.ctrl.host.ScaledCardMonoFont(kit.FontCaption))))
	} else {
		btn.Style(s.Height(26), s.Radius(6), s.PaddingX(7), s.Gap(6), s.NoShrink(true), kit.Hovered(s.Background(selected)))
		if chosen {
			btn.Style(s.Background(selected))
		}
	}
	btn.Style(s.Pressed(s.Background(p.Pressed))).OnClick(func() {
		if sheet {
			kit.PlayTouchHapticSelection()
		}
		choose()
	}).Children(func() {
		kit.ToolFileIcon(is.path).StandardView(d.Tones.Secondary)
		label := ui.Text(is.rel).Style(name, s.TextColor(p.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		if chosen {
			label.Style(s.FontWeight(kit.WeightStrong))
		}
		d.card.counts(is.counts, d.tiny)
		if chosen {
			kit.AgentCheckIcon.StandardView(p.Accent)
		}
	})
}
