package workflows

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	Left, Right, Bottom func() float32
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
func (ctl *Controller) RenderPhoneTab(a PhoneArgs) {
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	d.phone, d.clock = true, live.Every(20*time.Second, nil)
	st := &ctl.list
	live.Sync(func() {
		if ctl.phone = true; !st.turned && !ctl.flows().Loading() {
			st.flows, st.turned = len(ctl.flows().Runs()) == 0, true
		}
	})
	scroll := ui.ScrollView()
	scroll.Style(s.Position(s.Absolute), wide, s.Height(s.Fill)).TrackScroll(a.Scroll).ScrollbarAxes(false, true).Label(d.tx.FlowTitle())
	if a.Refresh != nil {
		a.Refresh(scroll)
	}
	scroll.Children(func() {
		ui.Column().Style(wide, s.MinWidth(0), s.MinHeight(func() float32 { return scroll.Size().Get().Height }), s.Gap(8),
			live.Style(func() s.Attr { return s.Padding(4, a.Right(), a.Bottom(), a.Left()) })).Children(func() {
			ui.Row().Style(wide, s.Gap(4), middle, stays).Children(func() {
				d.searchField(38, kit.FontHeading)
				d.filterButton(36)
			})
			ui.Box().Style(s.Margin(-8, -8, -4, -8), stays).Children(func() {
				d.pills()
				d.only()
			})
			d.rows(d.phoneRun, d.phoneFlow, func(word string) { d.earlier(word, 36, kit.FontLabel) })
		})
	})
}

// phoneCard gives something the look of the phone's cards.
func (d *pen) phoneCard(el ui.Element) ui.Element {
	bg, border := kit.PhoneCardSurface(d.th.Dark, d.p)
	el.Style(s.Radius(kit.PhoneCardRadius), s.Background(bg), s.BorderWidth(.5), s.BorderColor(border))
	kit.ApplyPhoneCardElevation(el, d.th.Dark)
	return el
}

// phoneRow is a card of the phone's list that opens something.
func (d *pen) phoneRow(key, label string, minH float32, body func()) ui.Element {
	card := ui.ButtonBase().Key(key).Style(wide, s.MinHeight(minH), s.Padding(8, 12), s.Gap(11), middle, s.Justify(s.Start), stays).FocusRing(false).Label(label)
	d.phoneCard(card).Style(s.Pressed(s.Background(d.p.Pressed)))
	kit.ApplyTouchPressScale(card, .985, d.still)
	return card.Children(body)
}

// phoneRun is a run as a card of two lines: its name and how long it goes on;
// then its project, its Workflow, and where it stands.
func (d *pen) phoneRun(now func() runRow) {
	live.From(func() [2]string { return [2]string{now().e.ID, now().name} }, func(at [2]string) {
		id, name := at[0], at[1]
		card := d.phoneRow("run:"+id, name, 58, func() {
			ui.Column().Style(takesRest, s.Gap(3)).Children(func() {
				live.From(now, func(r runRow) {
					ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
						d.line(name, kit.FontReading, kit.WeightMedium, d.p.Text).Style(takesRest)
						d.runTime(r.e, kit.FontLabel)
					})
					ui.Row().Style(wide, s.Gap(6), middle).Children(func() { d.runMeta(r, kit.FontLabel) })
				})
			})
		}).OnClick(func() { d.ctl.open(shown{run: id}) })
		d.rowMenu(card, "flow-run-"+id, name, func() []menuItem { return d.runItems(now().e) })
	})
}

// phoneFlow is a Workflow as a card: its name and when it ran last, then what
// it does.
func (d *pen) phoneFlow(now func() flowRow) {
	type named struct{ server, template, name string }
	live.From(func() named { r := now(); return named{r.t.ServerID, r.t.ID, r.name} }, func(at named) {
		card := d.phoneRow("tpl:"+at.server+":"+at.template, at.name, 54, func() {
			ui.Column().Style(takesRest, s.Gap(3)).Children(func() {
				ui.Row().Style(wide, s.Gap(6), middle).Children(func() {
					d.line(at.name, kit.FontReading, kit.WeightMedium, d.p.Text).Style(gives)
					live.From(now, d.flowTag)
					ui.Spacer()
					d.flowUsed(now, kit.FontLabel)
				})
				d.flowAbout(now, kit.FontLabel)
			})
		}).OnClick(func() { d.ctl.open(shown{server: at.server, template: at.template}) })
		d.rowMenu(card, "flow-row:"+at.server+":"+at.template, at.name, func() []menuItem { return d.flowItems(now().t) })
	})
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

// mapped measures and places the nodes where no canvas does: for the small map
// and the order of a list.
func (d *pen) mapped(b *board) {
	rev := -1
	live.Sync(func() {
		if rev == b.rev && b.sized && b.placed {
			return
		}
		rev = b.rev
		if b.loadPicture(d); !b.sized {
			(&ink{d: d, b: b}).size()
		}
		if !b.placed {
			b.tidy(false)
		}
		b.tick(d.ctl.now(), true)
		b.route()
	})
}

// phoneRoom is the width of what stands in a card of the phone.
func (d *pen) phoneRoom() float32 {
	c := ui.Current()
	return live.Read(func() float32 { return c.Size().Get().Width }) - 52
}

// phoneBody is a run or a Workflow on the phone: the small map, then the
// nodes. It stands where the canvas does.
func (d *pen) phoneBody(b *board) {
	d.mapped(b)
	says := live.Of(func() bool { return b.run == nil && d.ctl.canSay(b) })
	under := func() float32 {
		if says() {
			return 58
		}
		return 0
	}
	ui.ScrollView().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(under)).ScrollbarAxes(false, true).Label(d.tx.FlowPhoneNodes()).Children(func() {
		ui.Column().Style(wide, s.MinWidth(0), s.Padding(12, 14, 32, 14), s.Gap(10)).Children(func() {
			d.board(b, func() { d.phoneCards(b) })
		})
	})
	ui.Show(says, func() {
		// What is said here is about all of it, as a message at the foot of a
		// chat is.
		ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Padding(8, 14, 14, 14), s.Gap(7), s.Background(d.p.Canvas)).Children(func() {
			d.board(b, func() {
				d.saysHere(b, saidAll, d.tx.FlowTalkChange(), agentproto.FlowDraw{For: agentproto.FlowDrawChange})
			})
		})
	})
}

// phoneCards are the cards of that screen from the top down.
func (d *pen) phoneCards(b *board) {
	d.phoneTask(b)
	d.phoneAsks(b)
	d.phoneMap(b)
	d.phonePlace(b)
	d.phoneNews(b)
	if b.made != nil {
		d.phoneCard(ui.Column().Style(wide, s.Padding(12, 12), s.Gap(8), stays)).Children(func() {
			d.madeTop(b)
			d.made(b, d.phoneRoom())
		})
	}
	if b.pausedWhy() {
		d.phoneCard(d.whyPaused(b))
	}
	d.phoneFits(b)
	d.phoneCost(b)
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
			d.phoneAdd(b)
		}
		if b.starts() && b.isStart(n.ID) {
			continue // the button of the strip starts it
		}
		d.phoneNode(b, n)
	}
	if before == len(order) {
		d.phoneAdd(b)
	}
}

// phoneTask is the task that the run counts for, and the way there.
func (d *pen) phoneTask(b *board) {
	if b.entry == nil {
		return
	}
	task, ok := d.taskOf(b.entry)
	if !ok || task.gone {
		return
	}
	d.phoneRow("task", task.open, 42, func() {
		kit.TaskIcon.DrawView(14, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		d.line(task.tip, kit.FontBody, kit.WeightMedium, d.p.Text).Style(takesRest)
		d.line(task.name, kit.FontLabel, kit.WeightRegular, d.side.Meta).Style(digits, stays)
		goIcon.DrawView(10, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
	}).OnClick(task.show)
}

// phoneAsks is what the run asks the user, before all else of the run: a node
// that asks may be the tenth of the list.
func (d *pen) phoneAsks(b *board) {
	if b.run == nil || !b.asks || !d.ctl.flows().Reachable(b.entry) {
		return
	}
	d.phoneCard(ui.Column().Style(wide, s.Padding(12, 12), s.Gap(8), stays)).Children(func() {
		d.line(d.asksWords(b), kit.FontLabel, kit.WeightMedium, d.st.Pending.Mix(d.p.Text, .3))
		d.question(b, askPlace{place: "phone", w: d.phoneRoom()})
	})
}

// phonePlace asks on the phone where the change to one of Kong's Workflows
// counts.
func (d *pen) phonePlace(b *board) {
	if !b.asksPlace() {
		return
	}
	d.phoneCard(ui.Column().Style(wide, s.Padding(12, 12), s.Gap(10), stays)).Children(func() {
		d.text(d.tx.FlowPlaceAsk(b.ed.what), kit.FontBody, kit.WeightMedium, d.p.Text).Style(s.LineHeight(1.4))
		ui.Row().Style(wide, s.Gap(8), middle, s.Wrap(true)).Children(func() { d.placeButtons(b, 34) })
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
func (d *pen) phoneAdd(b *board) {
	tone := d.tones.Secondary
	btn := ui.ButtonBase().Key("add-last").Style(wide, s.Height(42), s.Radius(kit.PhoneCardRadius), s.Gap(7), centre, stays, s.BorderWidth(1), s.BorderColor(d.p.Text.Alpha(.12)), s.Pressed(s.Background(d.p.Pressed))).FocusRing(false).Label(d.tx.FlowAddNode())
	btn.OnClick(func() {
		if into := b.lastWay(b.inOrder()); into != nil {
			b.menu = &kindMenu{wire: into.ID}
		}
	})
	btn.Children(func() {
		kit.NewTabIcon.DrawView(12, tone, sfsymbols.Medium, true).Style(stays)
		d.line(d.tx.FlowAddNode(), kit.FontBody, kit.WeightMedium, tone)
	})
}

// toNodes is the button on a phone's canvas that leads back to the nodes as
// a list.
func (d *pen) toNodes(b *board) {
	btn := d.float(ui.ButtonBase().Key("to-nodes").Style(s.Position(s.Absolute), s.Left(14), s.Top(14), s.Height(34), s.Padding(0, 12, 0, 10), s.Radius(17), s.Gap(7), middle).FocusRing(false)).Label(d.tx.FlowPhoneNodes())
	btn.Style(s.Pressed(s.Background(d.p.SurfaceRaised.Mix(d.p.Text, .06))))
	btn.OnClick(func() { b.full, b.menu, b.card = false, nil, nil })
	btn.Children(func() {
		eachIcon.DrawView(13, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		d.line(d.tx.FlowPhoneNodes(), kit.FontLabel, kit.WeightMedium, d.p.Text)
	})
}

// phoneMapH is how high the small map of the phone is.
const phoneMapH = float32(96)

// phoneMap is all of the drawing, small: where each node stands in the run,
// and the ways between them. A press opens the canvas.
func (d *pen) phoneMap(b *board) {
	card := ui.ButtonBase().Key("map").Style(wide, s.Height(phoneMapH), stays).FocusRing(false).Label(d.tx.FlowPhoneCanvas())
	d.phoneCard(card).Style(s.Overflow(s.Clip), s.Pressed(s.Background(d.p.Pressed)))
	card.OnClick(func() { b.full, b.fitted = true, false })
	card.Children(func() {
		small := ui.Box().Style(s.Position(s.Absolute), wide, s.Height(s.Fill)).IgnoreInput(true).Draw(func(p *ui.Painter, r ui.Rect) { d.drawMap(p, r, b, false) })
		ui.Watch(live.Of(func() string { return b.sel }), func(_, _ string) { small.Repaint() })
		ui.Box().Style(s.Position(s.Absolute), s.Right(9), s.Top(9), s.Width(20), s.Height(20), centre).IgnoreInput(true).Children(func() {
			fitIcon.DrawView(12, d.tones.Tertiary, sfsymbols.Medium, true)
		})
	})
}

// drawMap paints the drawing as it fits into a box. named writes the name on
// every node that is large enough to hold it.
func (d *pen) drawMap(p *ui.Painter, r ui.Rect, b *board, named bool) {
	k := &ink{d: d, p: p, b: b, r: r, ground: d.ground(), amber: d.st.Pending, mono: d.ctl.host.MonoFontFamily(), z: 1, kz: 1}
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
	p.Border(box, edge, width, radius)
	size := min(10.5, max(9, box.H*.44))
	name := k.fit(say(d.tx, n.Name), size, kit.WeightMedium, "", box.W-6)
	k.centred(box.X+box.W/2, box.Y+(box.H-size*1.24)/2, name, size, kit.WeightMedium, word)
}

// nodeFace draws who does a node, as its card on the canvas does.
func (d *pen) nodeFace(b *board, n *node, size float32) {
	box := ui.Box().Style(s.Width(size), s.Height(size), stays)
	if smallKind(n.Kind) {
		ic := kindIcon(n.Kind)
		if n.Kind == agentproto.FlowNodeStart {
			ic = playIcon
		}
		box.Style(centre, s.Radius(size/2), s.Background(d.p.Text.Alpha(.07))).Children(func() {
			ic.DrawView(size*.42, d.tones.Secondary, sfsymbols.Medium, true)
		})
		return
	}
	b.loadPicture(d)
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		k := &ink{d: d, p: p, b: b, r: r, ground: d.ground(), amber: d.st.Pending, z: 1, kz: 1}
		k.avatar(n, r.X+r.W/2, r.Y+r.H/2, r.W/2, 1)
	})
}

// told is a line about a node, and how it looks.
type told struct {
	words string
	tone  s.Color
}

// phoneWords is the line of a node's card: what it does, what it waits for,
// or what came of it.
func (d *pen) phoneWords(b *board, n *node) told {
	if b.run != nil {
		switch b.state(n) {
		case agentproto.FlowNodeRunning:
			return told{b.working(d, n), d.p.Text}
		case stateHeld:
			return told{d.tx.FlowRunPaused(), d.tones.Secondary}
		case agentproto.FlowNodeAsking:
			if n.Kind == agentproto.FlowNodeAsk && n.Work != "" {
				return told{plainLine(say(d.tx, n.Work)), d.p.Text}
			}
			if w := b.asked(n); w != nil {
				return told{kit.FlowWhy(d.tx, w.Text), d.p.Text}
			}
			return told{b.waitWords(n, d), d.tones.Secondary}
		case agentproto.FlowNodeIdle:
			return told{b.waitWords(n, d), d.tones.Secondary}
		case agentproto.FlowNodeFailed:
			return told{b.result(n, d), d.st.Pending.Mix(d.p.Text, .45)}
		case agentproto.FlowNodeDone, agentproto.FlowNodeKept, agentproto.FlowNodeStale:
			return told{b.result(n, d), d.tones.Secondary}
		case agentproto.FlowNodePassed:
			return told{d.tx.FlowSkippedHere(), d.tones.Tertiary}
		case agentproto.FlowNodeOff:
			return told{d.tx.FlowLeftOut(), d.tones.Tertiary}
		}
	}
	line, _ := b.does(n, d)
	return told{line, d.tones.Secondary}
}

// phoneNode is a node as a card of the list: who does it, its name, where it
// stands in the run, a line of what it does or what came of it, and the ways
// back that leave it. What a node asks stands at the top of the screen.
func (d *pen) phoneNode(b *board, n *node) {
	name, id, asks := say(d.tx, n.Name), n.ID, d.asksHere(b, n)
	card := ui.Column().Key("node:"+id).Style(wide, stays)
	if d.phoneCard(card); n.Off && b.run == nil {
		card.Style(s.Opacity(.55))
	}
	card.Children(func() {
		ui.ButtonBase().Key("open").Style(s.Direction(s.Vertical), wide, s.Padding(10, 12), s.Gap(7), s.Align(s.Stretch), s.Radius(kit.PhoneCardRadius), s.Pressed(s.Background(d.p.Pressed))).
			FocusRing(false).Label(name).OnClick(func() { b.sel = id }).Children(func() {
			ui.Row().Style(wide, s.Gap(10), middle).Children(func() {
				d.nodeFace(b, n, 30)
				ui.Column().Style(takesRest, s.Gap(1)).Children(func() {
					d.line(name, kit.FontReading, kit.WeightStrong, d.p.Text)
					if who := b.who(n, d); who != "" {
						d.line(who, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
					}
				})
				switch {
				case len(b.marksOf(id)) > 0:
					ui.Box().Style(s.Width(16), s.Height(16), s.Radius(8), centre, stays, s.Background(d.p.Danger)).Children(func() {
						d.line("!", kit.FontCaption, kit.WeightStrong, d.p.SurfaceRaised)
					})
				case b.news.how(id) != "":
					ui.Box().Style(s.Height(18), s.Padding(0, 7), s.Radius(9), centre, stays, s.Background(d.p.Accent.Alpha(.14))).Children(func() {
						d.line(b.news.word(d.tx, id), kit.FontCaption, kit.WeightMedium, d.p.AccentOnContainer)
					})
				case b.run != nil && n.visit != nil:
					word, tone := d.stateWord(b, n, *n.visit)
					d.line(word, kit.FontLabel, kit.WeightMedium, tone).Style(stays)
				}
			})
			if smallKind(n.Kind) {
				return
			}
			live.From(func() told { return d.phoneWords(b, n) }, func(now told) {
				if now.words != "" && !asks {
					ui.Row().Style(wide, s.Padding(6, 9), s.Radius(8), s.Background(d.p.Text.Alpha(.045))).Children(func() {
						d.text(now.words, kit.FontLabel, kit.WeightRegular, now.tone).Style(s.LineHeight(1.4), s.MaxLines(2), takesRest)
					})
				}
			})
			for _, w := range b.drawing.Wires {
				to := b.node(w.To)
				if w.From != id || to == nil || !agentproto.FlowExitFails(w.Exit) || asks {
					continue
				}
				tone := d.st.Pending.Mix(d.p.Text, .3)
				ui.Row().Key("way:"+w.ID).Style(wide, s.Gap(6), middle).Children(func() {
					backIcon.DrawView(11, tone, sfsymbols.Medium, true).Style(stays)
					d.line(exitName(d.tx, n.FlowNode, w.Exit)+" → "+say(d.tx, to.Name), kit.FontLabel, kit.WeightRegular, tone).Style(takesRest)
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
func (d *pen) nodeSheet(b *board) {
	d.dialog("flow-node", d.tx.FlowPhoneNodes(), 440, func() bool { return b.node(b.sel) != nil }, func() { b.sel = "" }, func(room func() float32) {
		ui.DynamicOn(live.Of(func() string { return b.sel }), func(id string) {
			// The sheet gives the focus to what it holds first. That is not the
			// name, which is a field where the Workflow can be changed: its
			// keyboard would come up over what the node says.
			d.panelHead(b, id).AutoFocus()
			d.board(b, func() {
				n := b.node(id)
				if n == nil {
					return
				}
				foot := float32(0)
				switch {
				case d.asksHere(b, n):
					foot = 136
				case d.takesSaying(b, n):
					foot = 68
				}
				ui.ScrollView().Style(wide, s.Shrink(1), s.MinHeight(0), s.MaxHeight(live.Of(func() float32 { return max(160, room()-72-foot) }))).Children(func() {
					ui.Column().Style(wide, s.Padding(4, 16, 24, 16), s.Gap(14)).Children(func() {
						d.panelBody(b, n)
						d.phoneTools(b, n)
					})
				})
				d.panelSays(b, n, 14)
			})
		})
	})
}

// phoneTools are what the bar over a node offers on the canvas, as buttons
// of its sheet, and adding a node behind it.
func (d *pen) phoneTools(b *board, n *node) {
	tools := b.tools(n)
	add := b.ed.can && n.Kind != agentproto.FlowNodeEnd
	if len(tools) == 0 && !add {
		return
	}
	button := func(key string, ic kit.IconRef, word string, tone s.Color, run func()) {
		d.ghost(key, ic, word, tone).Style(s.Height(34), s.Padding(0, 12), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.14))).OnClick(run)
	}
	ui.Row().Style(wide, s.Gap(8), s.Wrap(true), middle).Children(func() {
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
func (d *pen) kindSheet(b *board) {
	const rowH = float32(44)
	d.dialog("flow-kinds", d.tx.FlowAddNode(), 420, func() bool { return b.menu != nil && b.ed.can }, func() { b.menu = nil }, func(room func() float32) {
		live.From(func() *kindMenu { return b.menu }, func(m *kindMenu) {
			if m == nil {
				return
			}
			ui.Column().Style(wide, s.Padding(14, 10, 18, 10)).Children(func() {
				d.line(d.tx.FlowAddNode(), kit.FontHeading, kit.WeightStrong, d.p.Text).Style(s.Margin(0, 6, 8, 6), stays)
				// The sentence stays over the kinds, which scroll where the user has
				// many of their own.
				d.kindSay(b, m, rowH, false)
				d.kindRule()
				ui.ScrollView().Style(wide, s.MaxHeight(live.Of(func() float32 { return max(200, room()-130) })), s.Shrink(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(wide).Children(func() {
						live.View(func() { d.kindList(b, m, rowH) })
					})
				})
			})
		})
	})
}
