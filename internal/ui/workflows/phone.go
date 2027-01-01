package workflows

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The Workflow side on a phone (docs/specs/workflows.md 4.6). The list is the
// second page of the Tasks tab. A run or a Workflow is a screen of its own:
// its small map, and its nodes as a list in the order the work takes. A node
// opens as a sheet, where it is read, answered, and written. The canvas is a
// press on the map away; wires are drawn there and on the desktop.

// PhoneArgs describe the Workflow page of the phone's Tasks tab.
type PhoneArgs struct {
	Args
	// Left and Right are the room beside the cards, and Bottom what the dock
	// covers.
	Left, Right, Bottom float32
	Scroll              *ui.ScrollState
	// Refresh hangs the pull that refreshes on the list.
	Refresh func(scroll ui.Element)
}

// Opened reports whether a run or a Workflow shows as a screen of its own.
func (ctl *Controller) Opened() bool { return ctl.screen }

// open shows a run or a Workflow. On a phone that is a screen of its own,
// which begins with the nodes as a list.
func (ctl *Controller) open(at shown) {
	if b := ctl.board; b != nil {
		b.full = false
	}
	ctl.turn(at)
	ctl.screen, ctl.list.flows, ctl.list.turned = true, at.run == "", true
	ctl.host.Moved()
}

// RenderPhoneTab draws the list of the phone, which has the same two sides as
// the one beside the canvas.
func (ctl *Controller) RenderPhoneTab(c *ui.Context, a PhoneArgs) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	d.phone, ctl.phone = true, true
	st := &ctl.list
	if !st.turned && !ctl.flows().Loading() {
		st.flows, st.turned = len(ctl.flows().Runs()) == 0, true
	}
	m := d.listed()
	scroll := ui.Scroll(c.Key("flows-scroll")).Absolute().Fill().TrackScroll(a.Scroll).ScrollbarAxes(false, true).Label(d.tx.FlowTitle())
	if a.Refresh != nil {
		a.Refresh(scroll)
	}
	scroll.Children(func() {
		ui.Column(c.Key("flows-content")).FillWidth().MinWidth(0).MinHeight(kit.ScrollViewH(c, scroll)).Padding(4, a.Right, a.Bottom, a.Left).Gap(8).Children(func() {
			ui.Row(c.Key("tools")).FillWidth().Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				d.searchField(c, 38, kit.FontHeading)
				d.filterButton(c, m, 36)
			})
			ui.Box(c.Key("sides")).Margin(-8, -8, -4, -8).Shrink(0).Children(func() {
				d.pills(c, m)
				d.only(c, m)
			})
			if len(m.runs)+len(m.flows) == 0 {
				d.rows(c, m)
				return
			}
			for _, g := range m.runs {
				if !d.groupHead(c, g.key, g.word, g.at) {
					continue
				}
				for _, r := range g.runs {
					d.phoneRun(c, r)
				}
			}
			if m.earlier > 0 {
				word := d.tx.FlowListEarlier(m.earlier)
				d.row(c, "earlier", word, 36, false, func(bool) {
					d.line(c, word, kit.FontLabel, kit.WeightRegular, d.side.Meta)
				}).OnClick(func() { st.more++ })
			}
			for _, g := range m.flows {
				if !d.groupHead(c, g.key, d.tx.FlowListAll(), g.at) {
					continue
				}
				for _, r := range g.rows {
					d.phoneFlow(c, r)
				}
			}
		})
	})
}

// phoneCard gives something the look of the phone's cards.
func (d *pen) phoneCard(el ui.Element) ui.Element {
	bg, border := kit.PhoneCardSurface(d.th.Dark, d.p)
	el.Radius(kit.PhoneCardRadius).Background(bg).Border(.5, border)
	kit.ApplyPhoneCardElevation(el, d.th.Dark)
	return el
}

// phoneRow is a card of the phone's list that opens something.
func (d *pen) phoneRow(c *ui.Context, key, label string, minH float32, body func()) ui.Element {
	card := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(minH).Padding(8, 12).Gap(11).AlignItems(ui.Center).Justify(ui.Start).Shrink(0).FocusRing(false).Label(label)
	if d.phoneCard(card); card.Pressed() {
		card.Background(d.p.Pressed)
	}
	kit.ApplyTouchPressScale(c, card, .985, d.still)
	card.Children(body)
	return card
}

// phoneRun is a run as a card of two lines: its name and how long it goes on;
// then its project, its Workflow, and where it stands.
func (d *pen) phoneRun(c *ui.Context, r runRow) {
	e, id := r.e, r.e.ID
	card := d.phoneRow(c, "run:"+id, r.name, 58, func() {
		ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c.Key("top")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				d.line(c, r.name, kit.FontReading, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
				d.runTime(c, e, kit.FontLabel)
			})
			ui.Row(c.Key("meta")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() { d.runMeta(c, r, kit.FontLabel) })
		})
	}).OnClick(func() { d.ctl.open(shown{run: id}) })
	d.rowMenu(c, card, "flow-run-"+id, r.name, func() []menuItem { return d.runItems(e) })
}

// phoneFlow is a Workflow as a card: its name and when it ran last, then what
// it does.
func (d *pen) phoneFlow(c *ui.Context, r flowRow) {
	t, sid, id := r.t, r.t.ServerID, r.t.ID
	card := d.phoneRow(c, "tpl:"+sid+":"+id, r.name, 54, func() {
		ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c.Key("top")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				d.line(c, r.name, kit.FontReading, kit.WeightMedium, d.p.Text).Shrink(1).MinWidth(0)
				d.flowTag(c, r)
				ui.Spacer(c)
				if r.used > 0 {
					d.line(c, d.ago(r.used), kit.FontLabel, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Shrink(0)
				}
			})
			about, tone := d.aboutNow(r)
			d.line(c, about, kit.FontLabel, kit.WeightRegular, tone)
		})
	}).OnClick(func() { d.ctl.open(shown{server: sid, template: id}) })
	d.rowMenu(c, card, "flow-row:"+sid+":"+id, r.name, func() []menuItem { return d.flowItems(t) })
}

// inOrder are the nodes in the order the work takes: from left to right, and
// from the top down where ways lie side by side.
func (b *board) inOrder() []*node {
	out := slices.Clone(b.nodes)
	slices.SortStableFunc(out, func(x, y *node) int {
		xx, xy := x.place()
		yx, yy := y.place()
		if mx, my := xx+x.w/2, yx+y.w/2; mx < my-8 || mx > my+8 {
			return cmp.Compare(mx, my)
		}
		return cmp.Compare(xy, yy)
	})
	return out
}

// phoneBody is a run or a Workflow on the phone: the small map, then the
// nodes. It stands where the canvas does.
func (d *pen) phoneBody(c *ui.Context, b *board) {
	if !b.sized || !b.placed {
		c.Invalidate() // the map measures and places the nodes; the order follows
	}
	says := b.run == nil && d.ctl.canSay(b)
	under := float32(0)
	if says {
		under = 58
	}
	ui.Scroll(c.Key("phone")).Absolute().Left(0).Right(0).Top(0).Bottom(under).ScrollbarAxes(false, true).Label(d.tx.FlowPhoneNodes()).Children(func() {
		ui.Column(c.Key("in")).FillWidth().MinWidth(0).Padding(12, 14, 32, 14).Gap(10).Children(func() {
			d.phoneTask(c, b)
			d.phoneAsks(c, b)
			d.phoneMap(c, b)
			d.phonePlace(c, b)
			d.phoneNews(c, b)
			if b.made != nil {
				w, _ := c.Size()
				d.phoneCard(ui.Column(c.Key("made")).FillWidth().Padding(12, 12).Gap(8).Shrink(0)).Children(func() {
					d.madeTop(c, b)
					d.made(c, b, w-52)
				})
			}
			if b.pausedWhy() {
				d.phoneCard(d.whyPaused(c, b))
			}
			d.phoneFits(c, b)
			d.phoneCost(c, b)
			order := b.inOrder()
			// A Workflow that can be changed has a button for one more node,
			// where that node goes: before the End the work comes to last.
			before := -1
			if into := b.lastWay(order); b.ed.can && into != nil {
				if before = len(order); order[before-1].ID == into.To {
					before--
				}
			}
			for i, n := range order {
				if i == before {
					d.phoneAdd(c, b)
				}
				if b.starts() && b.isStart(n.ID) {
					continue // the button of the strip starts it
				}
				d.phoneNode(c, b, n)
			}
			if before == len(order) {
				d.phoneAdd(c, b)
			}
		})
	})
	if says {
		// What is said here is about all of it, as a message at the foot of a
		// chat is.
		ui.Column(c.Key("says")).Absolute().Left(0).Right(0).Bottom(0).Padding(8, 14, 14, 14).Gap(7).Background(d.p.Canvas).Children(func() {
			d.saysHere(c, b, saidAll, d.tx.FlowTalkChange(), agentproto.FlowDraw{For: agentproto.FlowDrawChange})
		})
	}
}

// phoneTask is the task that the run counts for, and the way there.
func (d *pen) phoneTask(c *ui.Context, b *board) {
	if b.entry == nil {
		return
	}
	task, ok := d.taskOf(b.entry)
	if !ok || task.gone {
		return
	}
	d.phoneRow(c, "task", task.open, 42, func() {
		kit.TaskIcon.DrawView(c, 14, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, task.tip, kit.FontBody, kit.WeightMedium, d.p.Text).Grow(1).Basis(0).MinWidth(0)
		d.line(c, task.name, kit.FontLabel, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Shrink(0)
		goIcon.DrawView(c, 10, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
	}).OnClick(task.show)
}

// phoneAsks is what the run asks the user, before all else of the run: a node
// that asks may be the tenth of the list.
func (d *pen) phoneAsks(c *ui.Context, b *board) {
	if b.run == nil || !b.asks || !d.ctl.flows().Reachable(b.entry) {
		return
	}
	w, _ := c.Size()
	d.phoneCard(ui.Column(c.Key("asks")).FillWidth().Padding(12, 12).Gap(8).Shrink(0)).Children(func() {
		d.line(c, d.asksWords(b), kit.FontLabel, kit.WeightMedium, d.st.Pending.Mix(d.p.Text, .3))
		d.question(c, b, askPlace{place: "phone", w: w - 52})
	})
}

// phonePlace asks on the phone where the change to one of Kong's Workflows
// counts.
func (d *pen) phonePlace(c *ui.Context, b *board) {
	if !b.asksPlace() {
		return
	}
	d.phoneCard(ui.Column(c.Key("place")).FillWidth().Padding(12, 12).Gap(10).Shrink(0)).Children(func() {
		d.text(c, d.tx.FlowPlaceAsk(b.ed.what), kit.FontBody, kit.WeightMedium, d.p.Text).LineHeight(1.4)
		ui.Row(c.Key("answers")).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() { d.placeButtons(c, b, 34) })
	})
}

// lastWay is the way forward into the End that stands last in the order of
// the work, nil where no way leads to an End.
func (b *board) lastWay(order []*node) *agentproto.FlowWire {
	for i := len(order) - 1; i >= 0; i-- {
		if order[i].Kind != agentproto.FlowNodeEnd {
			continue
		}
		for _, w := range b.graph.In(order[i].ID) {
			if !b.graph.Back(w.ID) && !agentproto.FlowExitFails(w.Exit) {
				return &w
			}
		}
	}
	return nil
}

// phoneAdd is the button of the list that adds a node at the end of the
// work.
func (d *pen) phoneAdd(c *ui.Context, b *board) {
	tone := d.tones.Secondary
	btn := ui.ButtonBase(c.Key("add-last")).FillWidth().Height(42).Radius(kit.PhoneCardRadius).Gap(7).Center().Shrink(0).FocusRing(false).Label(d.tx.FlowAddNode()).
		Border(1, d.p.Text.Alpha(.12))
	if btn.Pressed() {
		btn.Background(d.p.Pressed)
	}
	btn.OnClick(func() {
		if into := b.lastWay(b.inOrder()); into != nil {
			b.menu = &kindMenu{wire: into.ID}
		}
	})
	btn.Children(func() {
		kit.NewTabIcon.DrawView(c, 12, tone, sfsymbols.Medium, true).Shrink(0)
		d.line(c, d.tx.FlowAddNode(), kit.FontBody, kit.WeightMedium, tone)
	})
}

// toNodes is the button on a phone's canvas that leads back to the nodes as
// a list.
func (d *pen) toNodes(c *ui.Context, b *board) {
	btn := d.float(ui.ButtonBase(c.Key("to-nodes")).Absolute().Left(14).Top(14).Height(34).Padding(0, 12, 0, 10).Radius(17).Gap(7).AlignItems(ui.Center).FocusRing(false)).Label(d.tx.FlowPhoneNodes())
	if btn.Pressed() {
		btn.Background(d.p.SurfaceRaised.Mix(d.p.Text, .06))
	}
	btn.OnClick(func() { b.full, b.menu, b.card = false, nil, nil })
	btn.Children(func() {
		eachIcon.DrawView(c, 13, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		d.line(c, d.tx.FlowPhoneNodes(), kit.FontLabel, kit.WeightMedium, d.p.Text)
	})
}

// phoneMapH is how high the small map of the phone is.
const phoneMapH = float32(96)

// phoneMap is all of the drawing, small: where each node stands in the run,
// and the ways between them. A press opens the canvas.
func (d *pen) phoneMap(c *ui.Context, b *board) {
	card := ui.ButtonBase(c.Key("map")).FillWidth().Height(phoneMapH).Shrink(0).FocusRing(false).Label(d.tx.FlowPhoneCanvas())
	if d.phoneCard(card).Clip(); card.Pressed() {
		card.Background(d.p.Pressed)
	}
	card.OnClick(func() { b.full, b.fitted = true, false })
	card.Children(func() {
		ui.Box(c.Key("ink")).Absolute().Fill().IgnoreInput(true).Draw(func(p *ui.Painter, r ui.Rect) { d.drawMap(p, r, b, false) })
		ui.Box(c.Key("open")).Absolute().Right(9).Top(9).Size(20, 20).Center().IgnoreInput(true).Children(func() {
			fitIcon.DrawView(c, 12, d.tones.Tertiary, sfsymbols.Medium, true)
		})
	})
}

// drawMap paints the drawing as it fits into a box. It measures and places
// the nodes where the canvas has not done so. named writes the name on every
// node that is large enough to hold it.
func (d *pen) drawMap(p *ui.Painter, r ui.Rect, b *board, named bool) {
	k := &ink{d: d, p: p, b: b, r: r, ground: d.ground(), amber: d.st.Pending, mono: d.ctl.host.MonoFontFamily(), z: 1, kz: 1}
	if !b.sized {
		k.size()
	}
	if !b.placed {
		b.tidy(false)
	}
	b.tick(p.Now(), true)
	b.route()
	// As large as the nodes and their ways fit, and no larger than reads as
	// a map.
	all := kit.CanvasBounds{}
	for _, n := range b.nodes {
		all = all.Add(n.x, n.y, n.w, n.base())
	}
	for _, wr := range b.wires {
		for _, q := range wr.pts {
			all = all.Add(q.X, q.Y, 0, 0)
		}
	}
	if all.Empty() {
		return
	}
	w, h := all.X1-all.X0, all.Y1-all.Y0
	z := min((r.W-40)/w, (r.H-28)/h, .3)
	was := b.view
	b.view = kit.CanvasView{Z: z, OX: (r.W-w*z)/2 - all.X0*z, OY: (r.H-h*z)/2 - all.Y0*z}
	k.z = z
	for _, wr := range b.wires {
		if len(wr.pts) < 2 {
			continue
		}
		path, col := k.line(wr.pts), d.p.Text.Alpha(.22)
		if wr.back {
			path.Dash(0, 3, 3)
			col = k.amber.Alpha(.6)
		}
		p.StrokePath(path, 1, col)
	}
	for _, n := range b.nodes {
		box := ui.Rect{X: k.x(n.x), Y: k.y(n.y), W: max(n.w*z, 5), H: max(n.base()*z, 5)}
		if named && !n.small() && box.W >= 44 && box.H >= 18 {
			k.mapName(n, box)
			continue
		}
		p.Fill(box, d.mapTone(b, n), min(4, box.H/2))
	}
	b.view = was
}

// mapName draws a node of the small map as a light box with its name: tinted
// by what it does in the run, and framed where the run stands.
func (k *ink) mapName(n *node, box ui.Rect) {
	d, p := k.d, k.p
	fill, edge, width, word := d.p.SurfaceRaised, d.p.Text.Alpha(.10), float32(.5), d.tones.Tertiary
	if k.b.run == nil {
		word = d.tones.Secondary
	}
	switch n.state {
	case agentproto.FlowNodeRunning:
		tone := d.st.Running
		if k.b.run != nil && k.b.run.State == agentproto.FlowPaused {
			tone = d.p.Text.Alpha(.5)
		}
		fill, edge, width, word = d.p.SurfaceRaised.Mix(tone, .08), tone, 1.5, d.p.Text
	case agentproto.FlowNodeAsking:
		fill, edge, width, word = d.p.SurfaceRaised.Mix(d.st.Pending, .10), d.st.Pending, 1.5, d.p.Text
	case agentproto.FlowNodeFailed:
		fill, edge, word = d.p.SurfaceRaised.Mix(d.st.Pending, .07), d.st.Pending.Alpha(.55), d.tones.Secondary
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept:
		fill, edge, word = d.p.SurfaceRaised.Mix(d.p.Success, .09), d.p.Success.Alpha(.42), d.p.Text.Alpha(.78)
	case agentproto.FlowNodeStale, agentproto.FlowNodeIdle:
		word = d.tones.Secondary
	}
	radius := min(6, box.H/2)
	p.Fill(box, fill, radius)
	p.Stroke(box, edge, radius, width)
	size := min(10.5, max(9, box.H*.44))
	name := k.fit(say(d.tx, n.Name), size, kit.WeightMedium, "", box.W-6)
	k.centred(box.X+box.W/2, box.Y+(box.H-size*1.24)/2, name, size, kit.WeightMedium, word)
}

// nodeFace draws who does a node, as its card on the canvas does.
func (d *pen) nodeFace(c *ui.Context, b *board, n *node, size float32) {
	box := ui.Box(c.Key("face")).Size(size, size).Shrink(0)
	if smallKind(n.Kind) {
		ic := kindIcon(n.Kind)
		if n.Kind == agentproto.FlowNodeStart {
			ic = playIcon
		}
		box.Center().Radius(size / 2).Background(d.p.Text.Alpha(.07)).Children(func() {
			ic.DrawView(c, size*.42, d.tones.Secondary, sfsymbols.Medium, true)
		})
		return
	}
	b.loadPicture(d)
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		k := &ink{d: d, p: p, b: b, r: r, ground: d.ground(), amber: d.st.Pending, z: 1, kz: 1}
		k.avatar(n, r.X+r.W/2, r.Y+r.H/2, r.W/2, 1)
	})
}

// phoneWords is the line of a node's card: what it does, what it waits for,
// or what came of it.
func (d *pen) phoneWords(b *board, n *node) (string, ui.Color) {
	if b.run != nil {
		switch b.state(n) {
		case agentproto.FlowNodeRunning:
			return b.working(d, n), d.p.Text
		case stateHeld:
			return d.tx.FlowRunPaused(), d.tones.Secondary
		case agentproto.FlowNodeAsking:
			if n.Kind == agentproto.FlowNodeAsk && n.Work != "" {
				return plainLine(say(d.tx, n.Work)), d.p.Text
			}
			if w := b.asked(n); w != nil {
				return kit.FlowWhy(d.tx, w.Text), d.p.Text
			}
			return b.waitWords(n, d), d.tones.Secondary
		case agentproto.FlowNodeIdle:
			return b.waitWords(n, d), d.tones.Secondary
		case agentproto.FlowNodeFailed:
			return b.result(n, d), d.st.Pending.Mix(d.p.Text, .45)
		case agentproto.FlowNodeDone, agentproto.FlowNodeKept, agentproto.FlowNodeStale:
			return b.result(n, d), d.tones.Secondary
		case agentproto.FlowNodePassed:
			return d.tx.FlowSkippedHere(), d.tones.Tertiary
		case agentproto.FlowNodeOff:
			return d.tx.FlowLeftOut(), d.tones.Tertiary
		}
	}
	line, _ := b.does(n, d)
	return line, d.tones.Secondary
}

// phoneNode is a node as a card of the list: who does it, its name, where it
// stands in the run, a line of what it does or what came of it, and the ways
// back that leave it. What a node asks stands at the top of the screen.
func (d *pen) phoneNode(c *ui.Context, b *board, n *node) {
	name, id, asks := say(d.tx, n.Name), n.ID, d.asksHere(b, n)
	card := ui.Column(c.Key("node:" + id)).FillWidth().Shrink(0)
	if d.phoneCard(card); n.Off && b.run == nil {
		card.Opacity(.55)
	}
	card.Children(func() {
		open := ui.ButtonBase(c.Key("open")).Column().FillWidth().Padding(10, 12).Gap(7).AlignItems(ui.Stretch).Radius(kit.PhoneCardRadius).FocusRing(false).Label(name)
		if open.Pressed() {
			open.Background(d.p.Pressed)
		}
		open.OnClick(func() {
			b.sel = id
		})
		open.Children(func() {
			ui.Row(c.Key("top")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				d.nodeFace(c, b, n, 30)
				ui.Column(c.Key("names")).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
					d.line(c, name, kit.FontReading, kit.WeightStrong, d.p.Text)
					if who := b.who(n, d); who != "" {
						d.line(c, who, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
					}
				})
				switch {
				case len(b.marksOf(id)) > 0:
					ui.Box(c.Key("flag")).Size(16, 16).Radius(8).Center().Shrink(0).Background(d.p.Danger).Children(func() {
						d.line(c, "!", kit.FontCaption, kit.WeightStrong, d.p.SurfaceRaised)
					})
				case b.news.how(id) != "":
					ui.Box(c.Key("news")).Height(18).Padding(0, 7).Radius(9).Center().Shrink(0).Background(d.p.Accent.Alpha(.14)).Children(func() {
						d.line(c, b.news.word(d.tx, id), kit.FontCaption, kit.WeightMedium, d.p.AccentOnContainer)
					})
				case b.run != nil && n.visit != nil:
					word, tone := d.stateWord(b, n, *n.visit)
					d.line(c, word, kit.FontLabel, kit.WeightMedium, tone).Shrink(0)
				}
			})
			if smallKind(n.Kind) {
				return
			}
			if words, tone := d.phoneWords(b, n); words != "" && !asks {
				ui.Row(c.Key("words")).FillWidth().Padding(6, 9).Radius(8).Background(d.p.Text.Alpha(.045)).Children(func() {
					d.text(c, words, kit.FontLabel, kit.WeightRegular, tone).LineHeight(1.4).MaxLines(2).Grow(1).Basis(0).MinWidth(0)
				})
			}
			for _, w := range b.drawing.Wires {
				to := b.node(w.To)
				if w.From != id || to == nil || !agentproto.FlowExitFails(w.Exit) || asks {
					continue
				}
				tone := d.st.Pending.Mix(d.p.Text, .3)
				ui.Row(c.Key("way:" + w.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					backIcon.DrawView(c, 11, tone, sfsymbols.Medium, true).Shrink(0)
					d.line(c, exitName(d.tx, n.FlowNode, w.Exit)+" → "+say(d.tx, to.Name), kit.FontLabel, kit.WeightRegular, tone).Grow(1).Basis(0).MinWidth(0)
				})
			}
		})
	})
}

// phoneDo does something to a node from the list. The card that sends the run
// back stands on the canvas, which shows where to.
func (d *pen) phoneDo(b *board, do func()) {
	b.sel = ""
	if do(); b.card != nil {
		b.full, b.fitted = true, false
	}
}

// nodeSheet is the picked node as a sheet: what its panel on the canvas
// says, and what can be done with it.
func (d *pen) nodeSheet(c *ui.Context, b *board) {
	if b.card != nil {
		// The card that sends the run back has the screen, and no sheet comes
		// up when it goes.
		b.sel = ""
	}
	n := b.node(b.sel)
	open := n != nil
	shut := func() { b.sel = "" }
	d.dialog(c, "flow-node", &open, 440, shut, func(maxH float32) {
		if n == nil {
			return
		}
		// The sheet gives the focus to what it holds first. That is not the
		// name, which is a field where the Workflow can be changed: its
		// keyboard would come up over what the node says.
		d.panelHead(c, b, n).AutoFocus()
		foot := float32(0)
		switch {
		case d.asksHere(b, n):
			foot = 136
		case d.takesSaying(b, n):
			foot = 68
		}
		ui.Scroll(c.Key("body")).FillWidth().Shrink(1).MinHeight(0).MaxHeight(max(160, maxH-72-foot)).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(4, 16, 24, 16).Gap(14).Children(func() {
				d.panelBody(c, b, n)
				d.phoneTools(c, b, n)
			})
		})
		d.panelSays(c, b, n, 14)
	})
	if !open && n != nil {
		shut()
	}
}

// phoneTools are what the bar over a node offers on the canvas, as buttons
// of its sheet, and adding a node behind it.
func (d *pen) phoneTools(c *ui.Context, b *board, n *node) {
	tools := b.tools(n)
	add := b.ed.can && n.Kind != agentproto.FlowNodeEnd
	if len(tools) == 0 && !add {
		return
	}
	button := func(key string, ic kit.IconRef, word string, tone ui.Color, run func()) {
		d.ghost(c, key, ic, word, tone).Height(34).Padding(0, 12).Border(.5, d.p.Text.Alpha(.14)).OnClick(run)
	}
	ui.Row(c.Key("tools")).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if add {
			button("add", kit.NewTabIcon, d.tx.FlowPhoneAddAfter(), d.p.Text, func() { d.phoneDo(b, func() { d.askAfter(b, n) }) })
		}
		for i, t := range tools {
			if t.do == agentproto.FlowDoGive {
				continue // what the node waits for has it, above
			}
			tone := d.p.Text
			if t.do == toolDelete {
				tone = d.p.Danger
			}
			button(fmt.Sprintf("tool-%d", i), t.icon, d.toolWord(n, t.do), tone, func() { d.phoneDo(b, func() { d.doTool(b, n, t.do) }) })
		}
	})
}

// kindSheet asks what the new node is, as the menu of kinds does on the
// canvas.
func (d *pen) kindSheet(c *ui.Context, b *board) {
	m := b.menu
	open := m != nil && b.ed.can
	shut := func() { b.menu = nil }
	d.dialog(c, "flow-kinds", &open, 420, shut, func(maxH float32) {
		if m == nil {
			return
		}
		const rowH = float32(44)
		ui.Column(c.Key("col")).FillWidth().Padding(14, 10, 18, 10).Children(func() {
			d.line(c, d.tx.FlowAddNode(), kit.FontHeading, kit.WeightStrong, d.p.Text).Margin(0, 6, 8, 6).Shrink(0)
			// The sentence stays over the kinds, which scroll where the user has
			// many of their own.
			d.kindSay(c, b, m, rowH, false)
			d.kindRule(c, "rule")
			ui.Scroll(c.Key("list")).FillWidth().MaxHeight(max(200, maxH-130)).Shrink(1).MinHeight(0).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Children(func() { d.kindList(c, b, m, rowH) })
			})
		})
	})
	if !open && m != nil {
		shut()
	}
}
