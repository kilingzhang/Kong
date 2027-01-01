package issues

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// cardDrag is a card held over the board.
type cardDrag struct{ id string }

const (
	columnW   = float32(218) // at least
	columnGap = float32(12)
	boardSide = float32(20)
)

// board draws the tasks as cards, a column for each stage. Dragging a card to
// another column changes its stage.
func (l *listing) board() {
	ctl, st := l.ctl, &l.ctl.list
	cols := live.Memo(func() []*group { return ctl.columns(l.tx, l.shows().tasks()) })
	live.Sync(func() {
		st.ids, st.line, st.reveal = nil, map[string]int{}, nil
		for _, g := range cols() {
			for _, t := range g.tasks {
				st.ids = append(st.ids, t.ID)
			}
		}
	})
	w := live.Of(func() float32 {
		n := float32(len(cols()))
		return max(columnW, (l.a.W()-2*boardSide-columnGap*(n-1))/n)
	})
	heads := func() (out []band) {
		for _, g := range cols() {
			out = append(out, band{id: g.id, stage: g.stage, label: g.label, count: len(g.tasks)})
		}
		return out
	}
	ui.ScrollView().Key("issues-board").TrackScroll(&st.cols).Style(wide, s.Grow(1), s.MinHeight(0), s.Overflow(s.ScrollX)).Children(func() {
		ui.Row().Style(s.Height(s.Fill), s.Padding(14, boardSide, 20, boardSide), s.Gap(columnGap), s.Align(s.Stretch)).Children(func() {
			live.Each(heads, func(g band) string { return g.id }, func(id string, now func() band) {
				l.column(live.Read(now), w, func() []*task {
					for _, g := range cols() {
						if g.id == id {
							return g.tasks
						}
					}
					return nil
				})
			})
		})
	})
}

func (l *listing) column(g band, w func() float32, tasks func() []*task) {
	d, p, ctl := l.pen, l.p, l.ctl
	// over is a card held over the column that would come into it.
	over := ui.NewSignal(false)
	comes := func(card cardDrag) bool {
		return !slices.ContainsFunc(tasks(), func(t *task) bool { return t.ID == card.id })
	}
	ui.Column().Key("column").Style(s.Width(w), s.Height(s.Fill), s.MinHeight(0), s.Radius(12), s.Padding(4, 0, 0, 0), stays, s.Background(p.Text.Alpha(.03)),
		s.When(over.Get, s.Background(p.Accent.Alpha(.07)), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.45)))).Label(g.label).
		OnDragOver(func(card cardDrag, in bool) { over.Set(in && comes(card)) }).
		OnDrop(func(card cardDrag, _ ui.Point) {
			if comes(card) {
				ctl.setStage(d.tx, []string{card.id}, g.stage)
			}
		}).Children(func() {
		ui.Row().Style(wide, s.Height(32), s.Padding(0, 8, 0, 12), s.Gap(8), middle, stays).Children(func() {
			live.From(func() mark { return stageMarkOf(g.stage, d.stagesWith(g.stage)) }, func(m mark) { m.draw(16, p.Text.Alpha(.5)) })
			d.line(g.label, kit.FontLabel, kit.WeightStrong, p.Text)
			d.line(itoa(int64(g.count)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, s.Grow(1))
			d.iconButton("add", kit.NewTabIcon, 24, 0, d.tx.IssuesNewIn(g.label), d.tones.Tertiary).OnClick(func() { ctl.newTask(agentproto.IssueOpen{Stage: g.stage}) })
		})
		ui.ScrollView().Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(wide, s.Padding(4, 8, 76, 8), s.Gap(8)).Children(func() {
				ui.Show(over, func() {
					ui.Box().Style(wide, s.Height(92), s.Radius(10), stays, s.Background(p.Accent.Alpha(.08)), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.35)))
				})
				live.Each(func() []string { return idsOf(tasks()) }, func(id string) string { return id }, func(id string, _ func() string) {
					look := l.looks(id)
					live.From(func() rowLook {
						t := look()
						t.stage, t.tight = "", false
						return t
					}, l.card)
				})
			})
		})
	})
}

func idsOf(tasks []*task) []string {
	out := make([]string, len(tasks))
	for i, t := range tasks {
		out[i] = t.ID
	}
	return out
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
func (l *listing) card(t rowLook) {
	d, p, ctl, st := l.pen, l.p, l.ctl, &l.ctl.list
	card := ui.ButtonBase().Key("card").Style(column, wide, s.Radius(10), s.Padding(10, 12), s.Gap(7), s.Align(s.Stretch), s.Justify(s.Start), stays,
		s.Background(p.SurfaceRaised), s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.08)), s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(23, 25, 38, .07)})).
		KeepFocus().TabStop(false).FocusRing(false).Label(t.name + " " + t.title)
	picked, held := d.follow(card, t.id)
	card.AccessSelected(picked).Style(kit.Hovered(s.BorderColor(p.Text.Alpha(.22))), kit.Holds(held, s.BorderColor(p.Text.Alpha(.22))),
		kit.Holds(picked, s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.6))))
	ui.Watch(live.Of(func() bool { return st.byKeys && st.at == t.id }), func(on, _ bool) {
		if on {
			card.ScrollIntoView(ui.ScrollIntoViewOptions{})
		}
	})
	if e, ok := ctl.issues().Get(t.id); ok && ctl.issues().Reachable(e) {
		// Where the card came from, while it is held.
		away := ui.NewSignal(false)
		card.Drag(cardDrag{t.id}).OnDragging(away.Set).Style(s.When(away.Get, s.Opacity(.32)))
	}
	card.Children(func() {
		ui.Row().Style(wide, s.Height(16), s.Gap(6), middle).Children(func() {
			if t.hasName {
				d.line(t.name, kit.FontCaption, kit.WeightRegular, d.side.Meta).Style(digits, s.Grow(1), s.MinWidth(0))
			} else {
				ui.Spacer()
			}
			if t.hasAgents {
				d.agents(t.agents)
			}
		})
		ui.Row().Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
			ui.Box().Style(s.Padding(1, 0, 0, 0), stays).Children(func() { d.ring(t.ring, 16) })
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				d.text(t.title, kit.FontBody, kit.WeightMedium, p.Text).Style(s.LineHeight(1.4), s.MaxLines(4))
				if t.quiet != "" {
					d.line(t.quiet, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
				}
			})
		})
		ui.Row().Style(wide, s.MinHeight(22), s.Gap(5), middle).Children(func() {
			ui.Row().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(5), s.Overflow(s.Clip), middle).Children(func() { d.rowTags(t) })
			if t.hasTime {
				d.timeCell(t)
			}
		})
	})
	card.OnClick(func() { ctl.openTask(t.id) })
	d.rowMenus(card, t.id)
}
