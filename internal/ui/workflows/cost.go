package workflows

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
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
func (d *pen) costChip(c *ui.Context, b *board) {
	words := d.costShort(b.run)
	chip := ui.ButtonBase(c.Key("cost")).Height(22).Padding(0, 9).Radius(11).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).
		Label(d.tx.FlowCostTitle() + d.tx.FlowListSep() + words).Background(d.p.Text.Alpha(.06))
	if b.costShow() {
		chip.Background(d.p.Text.Alpha(.12))
	} else if kit.TouchHover(c, chip) {
		chip.Background(d.p.Text.Alpha(.10))
	}
	chip.OnClick(func() { d.ctl.openCost(b) })
	chip.Children(func() {
		d.line(c, words, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).FontFeatures("tnum")
	})
}

// costPanel is the list at the right over the canvas, where the panel of a
// node stands.
func (d *pen) costPanel(c *ui.Context, b *board) {
	if !b.costShow() || b.rect.W < panelW+120 {
		return
	}
	panel := d.float(ui.Column(c.Key("cost")).Absolute().Right(14).Top(14).Width(panelW).MaxHeight(max(160, b.rect.H-28)).Radius(13).Clip()).Label(d.tx.FlowCostTitle())
	c.OnWindowShortcut(0, ui.KeyEscape, func() { b.cost = nil })
	panel.Children(func() { d.costBody(c, b, max(120, b.rect.H-28-190)) })
}

// costSheet is the same list as a sheet, where the canvas has no room for a
// panel.
func (d *pen) costSheet(c *ui.Context, b *board) {
	narrow := d.phone || b.rect.W < panelW+120
	open := b.costShow() && narrow
	shut := func() { b.cost = nil }
	d.dialog(c, "flow-cost", &open, 440, shut, func(maxH float32) {
		if b.cost == nil || b.run == nil {
			return
		}
		d.costBody(c, b, max(160, maxH-210))
	})
	if !open && b.costShow() && narrow {
		shut()
	}
}

// costBody is the list: the run as a whole, every node with its rounds, and
// the number of tokens at which the run asks.
func (d *pen) costBody(c *ui.Context, b *board, room float32) {
	f, nodes := b.run, b.costs()
	ui.Row(c.Key("head")).FillWidth().Padding(14, 10, 6, 16).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		d.line(c, d.tx.FlowCostTitle(), kit.FontHeading, kit.WeightStrong, d.p.Text).Grow(1).Basis(0).MinWidth(0)
		d.iconButton(c, "close", crossIcon, 24, 10, d.tx.FlowPanelClose(), d.tones.Secondary).AutoFocus().OnClick(func() { b.cost = nil })
	})
	var ms int64
	for _, n := range nodes {
		ms += n.workMs
	}
	ui.Column(c.Key("all")).FillWidth().Padding(0, 16, 10, 16).Gap(2).Shrink(0).Children(func() {
		words := d.costWords(f.Use, ms)
		if words == "" {
			d.text(c, d.tx.FlowCostNone(), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			return
		}
		d.line(c, words, kit.FontBody, kit.WeightMedium, d.p.Text).FontFeatures("tnum")
		if f.Use.Cached > 0 {
			d.line(c, d.tx.FlowCostCached(kit.FormatCompactTokenCount(f.Use.Cached)), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).FontFeatures("tnum")
		}
	})
	if len(nodes) > 0 {
		ui.Scroll(c.Key("list")).FillWidth().MaxHeight(room).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(0, 10, 10, 10).Gap(6).Children(func() {
				for _, n := range nodes {
					d.costRow(c, b, n)
				}
			})
		})
	}
	if f.State != agentproto.FlowOver {
		d.costLimit(c, b)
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
func (d *pen) costRow(c *ui.Context, b *board, n *nodeCost) {
	name, words := d.goneName(b, n.id), d.costWords(n.use, n.workMs)
	if n.node != nil {
		name = say(d.tx, n.node.Name)
	}
	var row ui.Element
	if n.node == nil {
		row = ui.Column(c.Key("cost:" + n.id))
	} else {
		// A press opens the node, with all of its rounds.
		row = ui.ButtonBase(c.Key("cost:" + n.id)).Column().AlignItems(ui.Stretch).KeepFocus().FocusRing(false)
		row.OnClick(func() {
			b.sel = n.id
			d.goTo(b, n.node)
		})
	}
	row.FillWidth().Padding(8, 10, 9, 10).Radius(9).Gap(6).Background(d.p.Text.Alpha(.042)).Label(name + d.tx.FlowListSep() + words)
	if n.node != nil && kit.TouchHover(c, row) {
		row.Background(d.p.Text.Alpha(.07))
	}
	row.Children(func() {
		ui.Row(c.Key("top")).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			d.line(c, name, kit.FontLabel, kit.WeightStrong, d.p.Text).Shrink(1).MinWidth(0)
			if len(n.rounds) > 1 {
				d.line(c, d.tx.FlowCostRounds(len(n.rounds)), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
			}
			ui.Spacer(c)
			d.line(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).FontFeatures("tnum").Shrink(0)
		})
		if all := b.run.Use.Tokens; all > 0 && n.use.Tokens > 0 {
			share := min(float32(n.use.Tokens)/float32(all), 1)
			ui.Box(c.Key("share")).FillWidth().Height(3).Radius(1.5).Clip().Background(d.p.Text.Alpha(.07)).Children(func() {
				ui.Box(c.Key("part")).WidthPercent(max(share*100, 1)).Height(3).Radius(1.5).Background(d.p.Text.Alpha(.34))
			})
		}
		if len(n.rounds) < 2 {
			return
		}
		for _, v := range n.rounds {
			ui.Row(c.Key(v.ID)).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				round := d.tx.FlowChipRound(max(v.Round, 1))
				if v.Off {
					round += " · " + d.tx.FlowStateCalledOff()
				}
				d.line(c, round, kit.FontCaption, kit.WeightRegular, d.tones.Secondary).Grow(1).Basis(0).MinWidth(0)
				d.line(c, d.costWords(v.Use, v.WorkMs), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
			})
		}
	})
}

// costLimit is the number of tokens at which the run asks the user. Without
// one it takes as many as the work needs.
func (d *pen) costLimit(c *ui.Context, b *board) {
	st, f, can := b.cost, b.run, d.ctl.flows().Reachable(b.entry)
	shown := ""
	if f.Limit > 0 {
		shown = kit.FormatCompactTokenCount(f.Limit)
	}
	d.rule(c, "limit-line")
	ui.Column(c.Key("limit")).FillWidth().Padding(10, 16, 13, 16).Gap(5).Shrink(0).Children(func() {
		ui.Row(c.Key("row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			d.line(c, d.tx.FlowCostAsk(), kit.FontLabel, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
			d.entry("limit:"+b.key.run, shown, func(text string) { d.setLimit(b, st, text) }, func(text *string) ui.Element {
				return ui.TextInputBase(c.Key("limit"), text).Width(104).Height(kit.TouchReach(c, 28)).Padding(0, 9).Radius(8).FontSize(kit.FontLabel).TextColor(d.p.Text).TextAlign(ui.End).
					Background(d.p.Text.Alpha(.05)).Placeholder(d.tx.FlowCostNoLimit()).PlaceholderColor(d.tones.Tertiary).Label(d.tx.FlowCostAsk()).Disabled(!can)
			}).Shrink(0)
		})
		words, tone := d.tx.FlowCostAskHint(), d.tones.Secondary
		if st.trouble != "" {
			words, tone = st.trouble, d.p.Danger
		}
		d.text(c, words, kit.FontLabel, kit.WeightRegular, tone).LineHeight(1.4)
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
func (d *pen) phoneCost(c *ui.Context, b *board) {
	if b.run == nil || b.run.Use.Tokens == 0 && b.run.Limit == 0 {
		return
	}
	words := d.costShort(b.run)
	d.phoneRow(c, "cost", d.tx.FlowCostTitle()+d.tx.FlowListSep()+words, 44, func() {
		d.line(c, d.tx.FlowCostTitle(), kit.FontBody, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
		d.line(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).FontFeatures("tnum").Shrink(0)
		goIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	}).OnClick(func() { d.ctl.openCost(b) })
}
