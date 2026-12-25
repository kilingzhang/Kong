package issues

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// cardDrag is a card held over the board.
type cardDrag struct{ id string }

// board draws the tasks as cards, a column for each stage. Dragging a card to
// another column changes its stage.
func (d *pen) board(c *ui.Context, a PageArgs, s shown) {
	ctl, st := d.ctl, &d.ctl.list
	all := s.tasks()
	cols := ctl.columns(d.tx, all)
	st.ids = st.ids[:0]
	st.line = map[string]int{}
	for _, g := range cols {
		for _, t := range g.tasks {
			st.ids = append(st.ids, t.ID)
		}
	}
	colW := max(float32(218), (a.W-40-12*float32(len(cols)-1))/float32(len(cols)))
	ui.ScrollHorizontal(c.Key("issues-board")).FillWidth().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Row(c.Key("columns")).FillHeight().Padding(14, 20, 20, 20).Gap(12).AlignItems(ui.Stretch).Children(func() {
			for _, g := range cols {
				d.column(c, g, colW, s)
			}
		})
	})
}

func (d *pen) column(c *ui.Context, g *group, w float32, s shown) {
	p, ctl := d.p, d.ctl
	col := ui.Column(c.Key(g.id)).Width(w).FillHeight().MinHeight(0).Radius(12).Padding(4, 0, 0, 0).Shrink(0).Label(g.label)
	held, over := ui.DragOver[cardDrag](col)
	comes := func(card cardDrag) bool {
		return !slices.ContainsFunc(g.tasks, func(t *task) bool { return t.ID == card.id })
	}
	fits := over && comes(held)
	if fits {
		col.Background(p.Accent.Alpha(.07)).Border(1, p.Accent.Alpha(.45))
	} else {
		col.Background(p.Text.Alpha(.03))
	}
	if card, ok := ui.Drop[cardDrag](col); ok && comes(card) {
		ctl.edit(d.tx, []string{card.id}, agentproto.IssueEdit{Stage: &g.stage})
	}
	col.Children(func() {
		ui.Row(c.Key("head")).FillWidth().Height(32).Padding(0, 8, 0, 12).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			d.stageMark(c, g.stage, d.stagesWith(g.stage), p.Text.Alpha(.5))
			d.line(c, g.label, kit.FontLabel, kit.WeightStrong, p.Text)
			d.line(c, itoa(int64(len(g.tasks))), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Grow(1)
			d.iconButton(c, "add", kit.NewTabIcon, 24, 0, d.tx.IssuesNewIn(g.label), d.tones.Tertiary).OnClick(func() { ctl.newTask(*g.add) })
		})
		ui.Scroll(c.Key("cards")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(4, 8, 76, 8).Gap(8).Children(func() {
				if fits {
					ui.Box(c.Key("slot")).FillWidth().Height(92).Radius(10).Shrink(0).Background(p.Accent.Alpha(.08)).Border(1, p.Accent.Alpha(.35))
				}
				for _, t := range g.tasks {
					d.card(c, t, s)
				}
			})
		})
	})
}

// stagesWith are the stages of the first project that has this one, so that a
// column's ring is filled as those of its cards.
func (d *pen) stagesWith(stage string) []string {
	if !slices.Contains(agentproto.DefaultIssueStages, stage) {
		for _, pr := range d.ctl.host.Projects() {
			if slices.Contains(pr.Stages, stage) {
				return pr.Stages
			}
		}
	}
	return agentproto.DefaultIssueStages
}

// card draws a task on the board.
func (d *pen) card(c *ui.Context, t *task, s shown) {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	name := ctl.name(t.IssueEntry)
	picked := st.picked[t.ID]
	card := ui.ButtonBase(c.Key(t.ID)).Column().FillWidth().Radius(10).Padding(10, 12).Gap(7).AlignItems(ui.Stretch).Shrink(0).
		KeepFocus().TabStop(false).FocusRing(false).Label(name+" "+t.Title).AccessSelected(picked).
		Background(p.SurfaceRaised).Border(.5, p.Text.Alpha(.08)).Shadow(0, 1, 3, 0, ui.RGBA(23, 25, 38, .07))
	if st.byKeys && st.at == t.ID {
		card.ScrollIntoView()
	}
	over := kit.TouchHover(c, card)
	if over && st.hover != t.ID {
		st.hover, st.at, st.byKeys = t.ID, t.ID, false
	}
	switch {
	case picked:
		card.Border(1, p.Accent.Alpha(.6))
	case over || st.byKeys && st.at == t.ID || d.rowMenuOpen(t.ID):
		card.Border(.5, p.Text.Alpha(.22))
	}
	if ctl.issues().Reachable(t.IssueEntry) {
		card.Drag(cardDrag{t.ID})
	}
	if card.Dragging() {
		// Where the card came from, while it is held.
		card.Opacity(.32)
	}
	card.Children(func() {
		ui.Row(c.Key("top")).FillWidth().Height(16).Gap(6).AlignItems(ui.Center).Children(func() {
			if ctl.shows(partNumber) {
				d.line(c, name, kit.FontCaption, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Grow(1).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if ctl.shows(partAgent) && !t.over() {
				d.agents(c, "agents", t.agents, 0)
			}
		})
		ui.Row(c.Key("title")).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Box(c.Key("ring")).Padding(1, 0, 0, 0).Shrink(0).Children(func() { d.ring(c, "r", t, 16) })
			ui.Column(c.Key("text")).Grow(1).MinWidth(0).Gap(3).Children(func() {
				d.text(c, t.Title, kit.FontBody, kit.WeightMedium, p.Text).LineHeight(1.4).MaxLines(4)
				if line := d.quietLine(t, s.found); line != "" {
					d.line(c, line, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
				}
			})
		})
		ui.Row(c.Key("foot")).FillWidth().MinHeight(22).Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Row(c.Key("tags")).Grow(1).Shrink(1).MinWidth(0).Gap(5).Clip().AlignItems(ui.Center).Children(func() { d.rowTags(c, t, false, false) })
			if ctl.shows(partTime) {
				d.timeCell(c, t)
			}
		})
	})
	card.OnClick(func() { ctl.openTask(t.ID) })
	d.rowMenus(c, card, t)
}
