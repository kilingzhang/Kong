package workflows

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What a run costs (docs/specs/workflows.md 8.5): its time and tokens by node
// and round, and the number of tokens at which it asks the user.

// costList is the list of what a run used, while it is open. trouble says
// what is wrong with the limit that was written.
type costList struct{ trouble string }

// nodeCost is what one node used, in all its rounds.
type nodeCost struct {
	id string
	// node is where it stands, nil once it was taken out.
	node   *node
	rounds []agentproto.FlowVisit
	use    agentproto.ModelUse
	workMs int64
}

// costs are the nodes that used something, in the order the run came to them.
func (b *board) costs() []*nodeCost {
	var out []*nodeCost
	for _, v := range b.run.Visits {
		if v.Use.Tokens == 0 && v.WorkMs == 0 {
			continue
		}
		i := slices.IndexFunc(out, func(c *nodeCost) bool { return c.id == v.Node })
		if i < 0 {
			i = len(out)
			out = append(out, &nodeCost{id: v.Node, node: b.node(v.Node)})
		}
		out[i].rounds = append(out[i].rounds, v)
		out[i].use, out[i].workMs = out[i].use.Plus(v.Use), out[i].workMs+v.WorkMs
	}
	return out
}

// tokens says how many tokens something used, in a few characters.
func (d *pen) tokens(use agentproto.ModelUse) string {
	return d.tx.FlowCostTokens(kit.FormatCompactTokenCount(use.Tokens))
}

// costWords are the time and tokens of a node or a round.
func (d *pen) costWords(use agentproto.ModelUse, ms int64) string {
	var parts []string
	if use.Tokens > 0 {
		parts = append(parts, d.tokens(use))
	}
	if ms > 0 {
		parts = append(parts, d.took(ms))
	}
	return strings.Join(parts, " · ")
}

// costShort is what a run used, next to the number at which it asks.
func (d *pen) costShort(f *agentproto.Flow) string {
	switch {
	case f.Limit > 0:
		return kit.FormatCompactTokenCount(f.Use.Tokens) + " / " + d.tx.FlowCostTokens(kit.FormatCompactTokenCount(f.Limit))
	case f.Use.Tokens > 0:
		return d.tokens(f.Use)
	}
	return ""
}

// openCost opens the list of what the run on the canvas used, and shuts it
// where it is open.
func (ctl *Controller) openCost(b *board) {
	if b == nil || b.run == nil {
		return
	}
	if b.costShow() {
		b.cost = nil
		return
	}
	b.cost, b.fits, b.sel, b.card = &costList{}, nil, "", nil
}

// costShow reports whether the list has the room of the panel, as fitsShow.
func (b *board) costShow() bool {
	return b.cost != nil && b.run != nil && b.node(b.sel) == nil && b.card == nil
}

// costChip is what the run used, in its strip. A press opens the list.
func (d *pen) costChip(b *board) {
	words := d.costShort(b.run)
	chip := ui.ButtonBase().Key("cost").Style(s.Height(22), s.Padding(0, 9), s.Radius(11), middle, stays, s.Background(d.p.Text.Alpha(.06))).KeepFocus().FocusRing(false).
		Label(d.tx.FlowCostTitle() + d.tx.FlowListSep() + words)
	chip.Style(s.When(live.Of(func() bool { return b.costShow() }), s.Background(d.p.Text.Alpha(.12))))
	chip.Style(s.When(live.Of(func() bool { return !b.costShow() }), kit.Hovered(s.Background(d.p.Text.Alpha(.10)))))
	chip.OnClick(func() { d.ctl.openCost(b) })
	chip.Children(func() {
		d.line(words, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).Style(digits)
	})
}

// costAside is the list of what the run used beside the canvas.
func (d *pen) costAside(b *board) aside {
	return aside{key: "flow-cost", title: d.tx.FlowCostTitle(), shows: b.costShow, shut: func() { b.cost = nil }, panel: 190, sheet: 210, body: func(room func() float32) {
		live.From(func() *costList { return b.cost }, func(st *costList) {
			if st != nil {
				d.asideHead(d.tx.FlowCostTitle(), func() { b.cost = nil })
				d.board(b, func() { d.costBody(b, st, room) })
			}
		})
	}}
}

// costBody is the list: the run as a whole, every node with its rounds, and
// the number of tokens at which the run asks.
func (d *pen) costBody(b *board, st *costList, room func() float32) {
	f, nodes := b.run, b.costs()
	var ms int64
	for _, n := range nodes {
		ms += n.workMs
	}
	ui.Column().Style(wide, s.Padding(0, 16, 10, 16), s.Gap(2), stays).Children(func() {
		words := d.costWords(f.Use, ms)
		if words == "" {
			d.text(d.tx.FlowCostNone(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			return
		}
		d.line(words, kit.FontBody, kit.WeightMedium, d.p.Text).Style(digits)
		if f.Use.Cached > 0 {
			d.line(d.tx.FlowCostCached(kit.FormatCompactTokenCount(f.Use.Cached)), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(digits)
		}
	})
	if len(nodes) > 0 {
		d.asideList(room, 10, 6, func() {
			for _, n := range nodes {
				d.costRow(b, n)
			}
		})
	}
	if f.State != agentproto.FlowOver {
		d.costLimit(b, st)
	}
}

// goneName names a node that is in the run's drawing no more.
func (d *pen) goneName(b *board, id string) string {
	for _, f := range b.run.Fits {
		if f.Node == id && f.Name != "" {
			return say(d.tx, f.Name)
		}
	}
	return id
}

// costRow is one node: what it used, how much of the run's tokens that is,
// and each of its rounds where it went more than one.
func (d *pen) costRow(b *board, n *nodeCost) {
	name, words := d.goneName(b, n.id), d.costWords(n.use, n.workMs)
	if n.node != nil {
		name = say(d.tx, n.node.Name)
	}
	var row ui.Element
	if n.node == nil {
		row = ui.Column().Key("cost:" + n.id)
	} else {
		// A press opens the node, with all of its rounds.
		row = ui.ButtonBase().Key("cost:"+n.id).Style(s.Direction(s.Vertical), s.Align(s.Stretch), kit.Hovered(s.Background(d.p.Text.Alpha(.07)))).KeepFocus().FocusRing(false)
		row.OnClick(func() {
			b.sel = n.id
			d.goTo(b, n.node)
		})
	}
	row.Style(wide, s.Padding(8, 10, 9, 10), s.Radius(9), s.Gap(6), s.Background(d.p.Text.Alpha(.042))).Label(name + d.tx.FlowListSep() + words)
	row.Children(func() {
		ui.Row().Style(wide, s.Gap(7), middle).Children(func() {
			d.line(name, kit.FontLabel, kit.WeightStrong, d.p.Text).Style(gives)
			if len(n.rounds) > 1 {
				d.line(d.tx.FlowCostRounds(len(n.rounds)), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(stays)
			}
			ui.Spacer()
			d.line(words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(digits, stays)
		})
		if all := b.run.Use.Tokens; all > 0 && n.use.Tokens > 0 {
			share := min(float32(n.use.Tokens)/float32(all), 1)
			ui.Box().Style(wide, s.Height(3), s.Radius(1.5), s.Overflow(s.Clip), s.Background(d.p.Text.Alpha(.07))).Children(func() {
				ui.Box().Style(s.Width(s.Percent(max(share*100, 1))), s.Height(3), s.Radius(1.5), s.Background(d.p.Text.Alpha(.34)))
			})
		}
		if len(n.rounds) < 2 {
			return
		}
		for _, v := range n.rounds {
			ui.Row().Key(v.ID).Style(wide, s.Gap(7), middle).Children(func() {
				round := d.tx.FlowChipRound(max(v.Round, 1))
				if v.Off {
					round += " · " + d.tx.FlowStateCalledOff()
				}
				d.line(round, kit.FontCaption, kit.WeightRegular, d.tones.Secondary).Style(takesRest)
				d.line(d.costWords(v.Use, v.WorkMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
			})
		}
	})
}

// costLimit is the number of tokens at which the run asks the user. Without
// one it takes as many as the work needs.
func (d *pen) costLimit(b *board, st *costList) {
	f, can := b.run, d.ctl.flows().Reachable(b.entry)
	shown := ""
	if f.Limit > 0 {
		shown = kit.FormatCompactTokenCount(f.Limit)
	}
	d.rule()
	ui.Column().Style(wide, s.Padding(10, 16, 13, 16), s.Gap(5), stays).Children(func() {
		ui.Row().Style(wide, s.Gap(10), middle).Children(func() {
			d.line(d.tx.FlowCostAsk(), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(takesRest)
			d.entry("limit:"+b.key.run, shown, func(text string) { d.setLimit(b, st, text) }, func(text *ui.Signal[string]) *ui.TextInputElement {
				in := ui.TextInputBase(text).Placeholder(d.tx.FlowCostNoLimit())
				in.Key("limit").Style(s.Width(104), s.Height(kit.TouchReach(28)), s.Padding(0, 9), s.Radius(8), s.FontSize(kit.FontLabel), s.TextColor(d.p.Text), s.TextAlign(s.End), s.Background(d.p.Text.Alpha(.05)), s.PlaceholderColor(d.tones.Tertiary)).Label(d.tx.FlowCostAsk()).Disabled(!can)
				return in
			}).Style(stays)
		})
		wrong := live.Of(func() bool { return st.trouble != "" })
		d.text(live.Of(func() string { return cmp.Or(st.trouble, d.tx.FlowCostAskHint()) }), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.4), s.When(wrong, s.TextColor(d.p.Danger)))
	})
}

// setLimit takes the number the user wrote; an empty field is no limit.
func (d *pen) setLimit(b *board, st *costList, text string) {
	st.trouble = ""
	limit, used := int64(0), b.run.Use.Tokens
	if text != "" {
		n, ok := kit.ParseTokenCount(text)
		switch {
		case !ok:
			st.trouble = d.tx.FlowCostBad()
			return
		case n <= used:
			st.trouble = d.tx.FlowCostUsed(kit.FormatCompactTokenCount(used))
			return
		}
		limit = n
	}
	if limit == b.run.Limit {
		return
	}
	d.act(b, agentproto.FlowAct{Do: agentproto.FlowDoLimit, Tokens: limit})
}

// phoneCost is the line of a phone's run that says what it used, and opens
// the list.
func (d *pen) phoneCost(b *board) {
	if b.run == nil || b.run.Use.Tokens == 0 && b.run.Limit == 0 {
		return
	}
	words := d.costShort(b.run)
	d.phoneRow("cost", d.tx.FlowCostTitle()+d.tx.FlowListSep()+words, 44, func() {
		d.line(d.tx.FlowCostTitle(), kit.FontBody, kit.WeightMedium, d.p.Text).Style(takesRest)
		d.line(words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(digits, stays)
		goIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
	}).OnClick(func() { d.ctl.openCost(b) })
}
