package workflows

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// panelW is the width of the panel of a picked node.
const panelW = float32(316)

// inspector is the panel of the picked node, at the right over the canvas,
// which does not move: what the node is told, how it is judged, where its
// exits lead, and in a run its rounds and what they found.
func (d *pen) inspector(b *board) {
	// Without the room, and where the card that sends the run back has it, there
	// is none.
	live.Show(func() bool { return b.node(b.sel) != nil && b.card == nil && b.rect.W >= panelW+120 }, func() {
		name := live.Of(func() string {
			if n := b.node(b.sel); n != nil {
				return say(d.tx, n.Name)
			}
			return ""
		})
		panel := d.float(ui.Column().Style(s.Position(s.Absolute), s.Right(14), s.Top(live.Of(b.panelTop)), s.Width(panelW),
			s.MaxHeight(live.Of(func() float32 { return max(160, b.rect.H-b.panelTop()-14) })), s.Radius(13), s.Overflow(s.Clip))).Label(name)
		if !d.still {
			// It comes in softly from the edge it stands at.
			panel.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: kit.MotionEaseOut}, Pose: true, Opacity: true, ExitDuration: -1}),
				s.Enter(s.Opacity(0), s.X(10)))
		}
		panel.Children(func() {
			ui.DynamicOn(live.Of(func() string { return b.sel }), func(id string) {
				d.panelHead(b, id)
				d.board(b, func() {
					n := b.node(id)
					if n == nil {
						return
					}
					ui.ScrollView().Style(wide, s.Shrink(1), s.MinHeight(0)).Children(func() {
						ui.Column().Style(wide, s.Padding(4, 16, 16, 16), s.Gap(14)).Children(func() { d.panelBody(b, n) })
					})
					d.panelSays(b, n, 16)
				})
			})
		})
	})
}

// aside is a list about all of a board: the versions of a Workflow, or what a
// run changed or used. It stands at the right over the canvas, where the panel
// of a node does, and is a sheet where the canvas has no room for that: on a
// phone, and in a window too narrow for one.
type aside struct {
	key, title string
	shows      func() bool
	shut       func()
	// panel and sheet are what stands around the list of body in each.
	panel, sheet float32
	body         func(room func() float32)
}

func (d *pen) narrow(b *board) bool { return d.phone || b.rect.W < panelW+120 }

func (d *pen) asidePanel(b *board, a aside) {
	live.Show(func() bool { return a.shows() && !d.narrow(b) }, func() {
		// Escape shuts it wherever the caret is. A menu or a sheet over the canvas
		// takes the key first.
		ui.Shortcut(0, ui.KeyEscape, a.shut)
		d.float(ui.Column().Style(s.Position(s.Absolute), s.Right(14), s.Top(14), s.Width(panelW),
			s.MaxHeight(live.Of(func() float32 { return max(160, b.rect.H-28) })), s.Radius(13), s.Overflow(s.Clip))).Label(a.title).Children(func() {
			a.body(func() float32 { return max(120, b.rect.H-28-a.panel) })
		})
	})
}

func (d *pen) asideSheet(b *board, a aside) {
	d.dialog(a.key, a.title, 440, func() bool { return a.shows() && d.narrow(b) }, a.shut, func(room func() float32) {
		a.body(func() float32 { return max(160, room()-a.sheet) })
	})
}

// asideHead heads such a list.
func (d *pen) asideHead(title string, shut func()) {
	ui.Row().Style(wide, s.Padding(14, 10, 6, 16), s.Gap(10), middle, stays).Children(func() {
		d.line(title, kit.FontHeading, kit.WeightStrong, d.p.Text).Style(takesRest)
		d.iconButton("close", crossIcon, 24, 10, d.tx.FlowPanelClose(), d.tones.Secondary).AutoFocus().OnClick(shut)
	})
}

// asideList is its list, which scrolls.
func (d *pen) asideList(room func() float32, side, gap float32, rows func()) {
	ui.ScrollView().Style(wide, s.MaxHeight(live.Of(room)), s.Shrink(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(wide, s.Padding(0, side, side, side), s.Gap(gap)).Children(rows)
	})
}

// panelBody is what the panel says of a node: what does not add up, what the
// node is told and where it leads, and in a run its rounds.
func (d *pen) panelBody(b *board, n *node) {
	d.panelMarks(b, n)
	if b.ed.can {
		// A Workflow that can be changed is written here.
		d.formTold(b, n)
		d.formWays(b, n)
		return
	}
	if b.run != nil && n.Kind == agentproto.FlowNodeStart {
		d.panelBegun(b)
	}
	asks := d.asksHere(b, n)
	if asks {
		d.panelAsks(b)
	}
	if end := b.madeAt(); end != nil && end.ID == n.ID {
		d.madeBox().Children(func() {
			d.madeTop(b)
			d.made(b, d.panelRoom()-24)
		})
	}
	if !asks || n.Kind != agentproto.FlowNodeAsk {
		d.panelTold(b, n) // the question says what a node of that kind is told
	}
	d.panelWays(b, n)
	if b.run != nil {
		d.panelRounds(b, n)
	}
}

// panelBegun is how a run began: what the user wrote, and why Auto took this
// Workflow for it.
func (d *pen) panelBegun(b *board) {
	for _, p := range []struct{ key, title, words string }{
		{"wanted", d.tx.FlowPanelWanted(), b.run.Wanted}, {"chosen", d.tx.FlowPanelChosen(), b.run.Chosen},
	} {
		if p.words != "" {
			d.part(p.key, p.title, func() {
				d.text(p.words, kit.FontBody, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.5)).Selectable()
			})
		}
	}
}

// asksHere reports whether the user can answer the run at a node now.
func (d *pen) asksHere(b *board, n *node) bool {
	return b.run != nil && b.asks && b.ask.Node == n.ID && d.ctl.flows().Reachable(b.entry)
}

// panelAsks is what the run asks, as the first part of the panel of the node
// that asks.
func (d *pen) panelAsks(b *board) {
	tone := d.st.Pending
	ui.Column().Style(wide, s.Padding(10, 12, 12, 12), s.Radius(11), s.Gap(8), s.Background(tone.Alpha(.07)), s.BorderWidth(.5), s.BorderColor(tone.Alpha(.22))).Children(func() {
		d.line(d.asksWords(b), kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .35))
		d.question(b, askPlace{place: "canvas", w: d.panelRoom() - 24, foot: true})
	})
}

// panelAnswers are the answers to that at the foot of the panel.
func (d *pen) panelAnswers(b *board, side float32) {
	q := d.ctl.questionOf(b)
	r := q.reply("canvas")
	d.rule()
	ui.Column().Style(wide, s.Padding(12, side, side, side), s.Gap(10), stays, d.fades(r)).Children(func() {
		d.questionAnswers(b, askPlace{place: "canvas", w: d.panelRoom()}, q, r)
	})
}

// fades is how a question looks while its answer is on the way.
func (d *pen) fades(r *reply) s.Attr {
	return s.When(live.Of(func() bool { return r.busy }), s.Opacity(.6))
}

// panelRoom is how wide what the panel holds can be. The view that asks is made
// anew with a phone that is turned.
func (d *pen) panelRoom() float32 {
	if d.phone {
		c := ui.Current()
		return live.Read(func() float32 { return c.Size().Get().Width }) - 32
	}
	return panelW - 32
}

// panelHead is the top of a node's panel: its name, what kind of node it is,
// and the button that closes the panel, which it returns.
func (d *pen) panelHead(b *board, id string) (shut ui.Element) {
	ui.Row().Style(wide, s.Padding(14, 10, 10, 16), s.Gap(10), middle, stays).Children(func() {
		ui.Column().Style(takesRest, s.Gap(2)).Children(func() {
			d.board(b, func() {
				if n := b.node(id); n != nil {
					d.panelName(b, n)
				}
			})
		})
		shut = d.iconButton("close", crossIcon, 24, 10, d.tx.FlowPanelClose(), d.tones.Secondary).OnClick(func() { b.sel, b.card = "", nil })
	})
	return shut
}

// panelName is what a node is called, what kind it is of, and who does it. A
// kind that the name or the doer already says is left out.
func (d *pen) panelName(b *board, n *node) {
	name, words, who := say(d.tx, n.Name), kindName(d.tx, n.Kind), b.who(n, d)
	switch {
	case who == "" && words == name:
		words = ""
	case who == "":
	case words == name || strings.Contains(who, words):
		words = who
	default:
		words += " · " + who
	}
	if b.ed.can && n.Kind != agentproto.FlowNodeStart {
		d.formName(b, n)
	} else {
		d.line(name, kit.FontHeading, kit.WeightStrong, d.p.Text)
	}
	if words != "" {
		d.line(words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
	}
}

// panelMarks says what does not add up at the node, before anything else.
func (d *pen) panelMarks(b *board, n *node) {
	marks := b.marksOf(n.ID)
	if len(marks) == 0 {
		return
	}
	tone := d.p.Danger
	ui.Column().Style(wide, s.Padding(8, 10), s.Radius(9), s.Gap(5), s.Background(tone.Alpha(.09))).Children(func() {
		seen := map[string]bool{}
		for i, m := range marks {
			words := markWords(d.tx, m)
			if seen[words] {
				continue
			}
			seen[words] = true
			ui.Row().Key(i).Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
				kit.RenderStatusDot(6, tone).Key("dot").Style(s.Margin(6, 0, 0, 2))
				d.text(words, kit.FontLabel, kit.WeightRegular, tone.Mix(d.p.Text, .45)).Style(s.LineHeight(1.45), takesRest)
			})
		}
		if d.ctl.canSay(b) {
			ui.Row().Style(s.Padding(3, 0, 2, 13)).Children(func() { d.mendButton(b, d.p.Text) })
		}
	})
}

// whyPaused says why Kong or an agent paused the run. A pause of the user's
// own mostly has no words, and then nothing is drawn.
func (d *pen) whyPaused(b *board) ui.Element {
	return ui.Row().Style(wide, s.Padding(9, 12), s.Radius(10), s.Gap(9), s.Align(s.Start), stays).Children(func() {
		d.mark(14, 18, pauseIcon, 11, d.st.Pending.Mix(d.p.Text, .3))
		why := kit.FlowWhy(d.tx, b.run.Why)
		ui.Column().Style(takesRest, s.Gap(4)).Children(func() {
			d.text(why, kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45), s.MaxLines(6)).Selectable()
			if d.ctl.flows().Reachable(b.entry) {
				// The words wait in the message box: the user sends them, or
				// says something else.
				d.ghostWord("hand", d.tx.FlowPausedHand(), d.p.Text).Style(s.AlignSelf(s.Start), s.Margin(0, 0, 0, -6)).OnClick(func() {
					d.ctl.talkAbout()
					d.ctl.host.TalkWrite(d.tx.FlowPausedAsk(why))
				})
			}
		})
	})
}

// pausedWhy reports whether the run stands and a reason was given.
func (b *board) pausedWhy() bool {
	return b.run != nil && b.run.State == agentproto.FlowPaused && b.run.Why != ""
}

// pauseNote is that reason over the bottom of the canvas, which does not
// move for it.
func (d *pen) pauseNote(b *board) {
	live.Show(func() bool { return b.pausedWhy() && b.card == nil && b.rect.W > 0 }, func() {
		ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(62), s.Justify(s.Center)).PassThrough(true).Children(func() {
			d.float(ui.Box().Style(s.Width(live.Of(func() float32 { return min(460, b.rect.W-28) })), s.Radius(12))).Children(func() {
				d.board(b, func() {
					if b.pausedWhy() {
						d.whyPaused(b)
					}
				})
			})
		})
	})
}

// partGap is the room between the lines of a part.
const partGap = float32(6)

// part is a part of the panel under a small heading.
func (d *pen) part(key, title string, body func()) {
	ui.Column().Key(key).Style(wide, s.Gap(partGap)).Children(func() {
		d.line(title, kit.FontCaption, kit.WeightMedium, d.tones.Tertiary)
		body()
	})
}

// panelTold shows what the node is told, and what has to hold.
func (d *pen) panelTold(b *board, n *node) {
	if work := say(d.tx, n.Work); work != "" {
		title := d.tx.FlowPanelWork()
		if n.Kind == agentproto.FlowNodeAsk {
			title = d.tx.FlowPanelAsks()
		}
		d.part("work", title, func() {
			kit.MarkdownText(work, kit.MarkdownThemeOf(d.ctl.host, kit.MarkdownNotes, kit.FontBody)).Style(wide)
		})
	}
	d.panelHive(b, n)
	d.panelFields(b, n)
	d.panelCode(b, n)
	facts, said := map[int]agentproto.FlowFact{}, ""
	if v := n.visit; v != nil && b.run != nil {
		said = v.Text
		for _, f := range v.Facts {
			facts[f.Cond] = f
		}
	}
	if len(n.Holds) > 0 {
		d.part("holds", d.tx.FlowPanelHolds(), func() {
			for i, cond := range n.Holds {
				f, known := facts[i]
				d.condRow(b, placeKey(n.ID, fmt.Sprintf("hold:%d", i)), cond, condSeen{fact: f, known: known, said: said})
			}
		})
	}
	if n.Needed != nil {
		d.part("needed", d.tx.FlowPanelNeeded(), func() {
			f, known := facts[agentproto.FlowCondNeeded]
			d.condRow(b, placeKey(n.ID, placeNeeded), *n.Needed, condSeen{fact: f, known: known, said: said})
		})
	}
	if n.Reaches {
		ui.Row().Style(wide, s.Padding(8, 10), s.Radius(9), s.Gap(8), s.Align(s.Start), s.Background(d.st.Pending.Alpha(.10))).Children(func() {
			lockIcon.DrawView(13, d.st.Pending.Mix(d.p.Text, .25), sfsymbols.Medium, true).Style(stays, s.Margin(2, 0, 0, 0))
			d.text(d.tx.FlowPanelReaches(), kit.FontLabel, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .45)).Style(s.LineHeight(1.45), takesRest)
		})
	}
}

// condSeen is what there is to a condition beside its words: what a run found,
// where known says it did, what the visit left, and how the condition is taken
// away, nil where it cannot be.
type condSeen struct {
	fact  agentproto.FlowFact
	known bool
	said  string
	drop  func()
}

// condRow is one condition: its words, and in a run whether it held. A rule
// has its code folded under its words, at place.
func (d *pen) condRow(b *board, place string, cond agentproto.FlowCondition, o condSeen) {
	f, known, said, drop := o.fact, o.known, o.said, o.drop
	judged := known && !f.Pending
	row := ui.Column().Key(place).Style(wide, s.Padding(7, 10), s.Radius(9), s.Gap(5), s.Background(d.p.Text.Alpha(.042)))
	if drop != nil {
		row.Style(s.Padding(7, 32, 7, 10))
	}
	row.Children(func() {
		if drop != nil {
			d.iconButton("drop", crossIcon, 22, 9, d.tx.FlowFieldRemove(), d.tones.Tertiary).Style(s.Position(s.Absolute), s.Right(4), s.Top(5)).OnClick(drop)
		}
		ui.Row().Style(wide, s.Gap(8), s.Align(s.Start)).Children(func() {
			ui.Box().Style(square(14, 18)).Children(func() {
				switch {
				case judged && f.OK:
					doneIcon.DrawView(12, d.p.Success, sfsymbols.Bold, true)
				case judged:
					crossIcon.DrawView(11, d.p.Danger, sfsymbols.Bold, true)
				case cond.Kind == agentproto.FlowFactCommand:
					kit.TerminalIcon.DrawView(12, d.tones.Tertiary, sfsymbols.Medium, true)
				default:
					kit.RenderStatusDot(6, d.tones.Tertiary).Key("dot")
				}
			})
			if means := commandMeans(d.tx, cond); means != "" {
				ui.Column().Style(takesRest, s.Gap(2)).Children(func() {
					d.text(means, kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45)).Selectable()
					d.text(cond.Command, kit.FontCaption, kit.WeightRegular, d.tones.Secondary).Style(s.Font(d.ctl.host.MonoFontFamily()), s.LineHeight(1.45)).Selectable()
				})
				return
			}
			words := d.text(condWords(d.tx, cond), kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45), takesRest).Selectable()
			if cond.Kind == agentproto.FlowFactCommand {
				words.Style(s.Font(d.ctl.host.MonoFontFamily()))
			}
		})
		if cond.Kind == agentproto.FlowFactEvent {
			d.sensed(b, cond, judged, f, said)
		} else if judged && !f.OK && f.Output != "" {
			// What a command printed stays as it is; what else a fact came to
			// is Kong's own sentence.
			out, command := f.Output, cond.Kind == agentproto.FlowFactCommand
			if !command {
				out = kit.FlowWhy(d.tx, out)
			}
			text := d.text(out, kit.FontCaption, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.45), s.MaxLines(8)).Selectable()
			if command {
				text.Style(s.Font(d.ctl.host.MonoFontFamily()))
			}
		}
		if f.Pending && f.Output != "" && f.Output != cond.Words {
			// Why Kong cannot tell yet.
			ui.Box().Style(wide, s.Padding(0, 0, 0, 22)).Children(func() {
				d.text(kit.FlowWhy(d.tx, f.Output), kit.FontCaption, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .3)).Style(s.LineHeight(1.45), s.MaxLines(8)).Selectable()
			})
		}
		if cond.Kind == agentproto.FlowFactRule && cond.Words != "" {
			d.codeUnder(b, place, cond.Words, cond.Rule, 5)
		}
	})
}

// sensed is what stands under a condition that waits for something to happen:
// what that is when somebody wrote other words for it, the address a call has
// to go to until one came, and what happened with what it brought, unless that
// is what the node left, which its rounds show.
func (d *pen) sensed(b *board, cond agentproto.FlowCondition, judged bool, f agentproto.FlowFact, said string) {
	small := func(key, text string, tone s.Color) ui.Element {
		return ui.Box().Key(key).Style(wide, s.Padding(0, 0, 0, 22)).Children(func() {
			d.text(text, kit.FontCaption, kit.WeightRegular, tone).Style(s.LineHeight(1.45), s.MaxLines(8)).Selectable()
		})
	}
	if cond.Words != "" {
		small("what", senseWords(d.tx, cond), d.tones.Secondary)
	}
	if judged && f.Output != "" && !strings.Contains(said, agentproto.FlowHappened(cond, f)) {
		small("came", kit.FlowWhy(d.tx, f.Output), d.tones.Secondary)
		if f.Value != "" {
			small("brought", f.Value, d.tones.Tertiary)
		}
	}
	if !judged && b.run != nil && b.run.Hook != nil && cond.Sense != nil && cond.Sense.Type == agentproto.BotTriggerWebhook {
		d.hook(*b.run.Hook)
	}
}

// hook is the address of the run for a call from outside, with its key in it,
// so that it is all the caller needs.
func (d *pen) hook(hook agentproto.BotWebhook) {
	c, ctl := ui.Current(), d.ctl
	address := cmp.Or(hook.URL, hook.Path) + "/" + hook.Key
	ui.Column().Style(wide, s.Padding(2, 0, 2, 22), s.Gap(5)).Children(func() {
		ui.Row().Style(wide, s.MinWidth(0), s.Padding(4, 4, 4, 9), s.Radius(8), s.Gap(6), middle, s.Background(d.p.Text.Alpha(.035)), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.09))).Children(func() {
			ui.Column().Style(takesRest, s.Gap(1)).Children(func() {
				d.line(d.tx.FlowHookAddress(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
				d.line(address, kit.FontCaption, kit.WeightRegular, d.p.Text).Style(s.Font(ctl.host.MonoFontFamily())).Selectable()
			})
			live.From(func() bool { return ctl.copied == address && ctl.now().Sub(ctl.copiedAt) < copiedFor }, func(copied bool) {
				label, icon := d.tx.FlowHookCopy(), kit.CopyIcon
				if copied {
					label, icon = d.tx.BotsCopied(), kit.CopiedIcon
				}
				d.iconButton("copy", icon, kit.TouchReach(24), 12, label, d.tones.Secondary).OnClick(func() {
					c.WriteClipboard(address)
					ctl.copied, ctl.copiedAt = address, ctl.now()
					live.Again(copiedFor)
				})
			})
		})
		if !kit.PublicAddress(hook.URL) {
			d.text(d.tx.BotsWebhookUnreachable(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.45))
		}
	})
}

// copiedFor is how long a copied address says so.
const copiedFor = 2 * time.Second

// panelWays lists where each exit of the node leads.
func (d *pen) panelWays(b *board, n *node) {
	ways := b.graph.Out(n.ID, "")
	if len(ways) == 0 {
		return
	}
	d.part("ways", d.tx.FlowPanelWays(), func() {
		for _, w := range ways {
			to := b.node(w.To)
			if to == nil {
				continue
			}
			back := b.graph.Back(w.ID)
			word := exitName(d.tx, n.FlowNode, w.Exit)
			if w.Why != "" {
				word = say(d.tx, w.Why)
			}
			ui.Row().Key(w.ID).Style(wide, s.Height(24), s.Gap(7), middle).Children(func() {
				tone, ic := d.tones.Secondary, doneIcon
				if back {
					tone, ic = d.st.Pending.Mix(d.p.Text, .3), backIcon
				}
				ic.DrawView(11, tone, sfsymbols.Medium, true).Style(stays)
				d.line(word, kit.FontLabel, kit.WeightMedium, tone).Style(stays)
				d.line("→", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(stays)
				d.line(say(d.tx, to.Name), kit.FontLabel, kit.WeightRegular, d.p.Text).Style(takesRest)
				for _, use := range b.wires {
					if use.ID == w.ID && b.run != nil && use.times > 0 {
						d.line(d.tx.FlowTimes(use.times), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
					}
				}
			})
		}
	})
}

// stateWord names what a visit came to.
func (d *pen) stateWord(b *board, n *node, v agentproto.FlowVisit) (string, s.Color) {
	tx := d.tx
	switch {
	case v.Off:
		return tx.FlowStateCalledOff(), d.tones.Tertiary
	case v.Passed:
		return tx.FlowStatePassed(), d.p.Success
	case v.Skipped:
		return tx.FlowStateSkipped(), d.tones.Tertiary
	}
	switch v.State {
	case agentproto.FlowNodeRunning:
		if b.run.State == agentproto.FlowPaused {
			return tx.FlowRunPaused(), d.tones.Secondary
		}
		return tx.FlowStateRunning(), d.st.Running
	case agentproto.FlowNodeAsking:
		return tx.FlowStateAsking(), d.st.Pending
	case agentproto.FlowNodeIdle:
		return tx.FlowStateWaiting(), d.tones.Secondary
	case agentproto.FlowNodeFailed:
		return exitName(tx, n.FlowNode, v.Exit), d.st.Pending
	case agentproto.FlowNodeStale:
		return tx.FlowStateStale(), d.tones.Tertiary
	case agentproto.FlowNodeKept:
		return tx.FlowStateKept(), d.st.Pending
	}
	if agentproto.FlowExitFails(v.Exit) {
		return exitName(tx, n.FlowNode, v.Exit), d.st.Pending
	}
	return tx.FlowStateDone(), d.p.Success
}

// panelRounds lists the node's passes in the run, the last first: how each
// ended, what it found, and its session.
func (d *pen) panelRounds(b *board, n *node) {
	var visits []agentproto.FlowVisit
	for _, v := range b.run.Visits {
		if v.Node == n.ID {
			visits = append(visits, v)
		}
	}
	if len(visits) == 0 {
		return
	}
	slices.Reverse(visits)
	d.part("rounds", d.tx.FlowPanelRounds(), func() {
		for _, v := range visits {
			d.visitRow(b, n, v)
		}
	})
}

func (d *pen) visitRow(b *board, n *node, v agentproto.FlowVisit) {
	word, tone := d.stateWord(b, n, v)
	now := n.visit != nil && n.visit.ID == v.ID
	ui.Column().Key(v.ID).Style(wide, s.Padding(8, 10), s.Radius(9), s.Gap(6), s.Background(d.p.Text.Alpha(.042))).Children(func() {
		ui.Row().Style(wide, s.Gap(7), middle).Children(func() {
			d.line(d.tx.FlowChipRound(max(v.Round, 1)), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(stays)
			d.line(word, kit.FontLabel, kit.WeightMedium, tone.Mix(d.p.Text, .25)).Style(takesRest)
			took := live.Just(d.took(v.LeftMs - v.EnteredMs))
			if v.LeftMs == 0 {
				took = d.lasts(v.EnteredMs)
			}
			used := ""
			if v.Use.Tokens > 0 {
				used = d.tokens(v.Use) + " · "
			}
			d.line(func() string { return used + took() }, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
		})
		quote := func(words string, col s.Color) {
			if words != "" {
				d.text(agentproto.PlainDigestText(words), kit.FontLabel, kit.WeightRegular, col).Style(s.LineHeight(1.45), s.MaxLines(12)).Selectable()
			}
		}
		if v.Hand && v.Say != "" {
			quote(d.tx.FlowPanelYouSaid(v.Say), d.tones.Secondary)
		}
		asks := d.asksHere(b, n) && b.ask.Visit == v.ID
		if w := v.Wait; w != nil && v.LeftMs == 0 && w.Text != n.Work && w.For != agentproto.FlowWaitFact {
			// What the node asks and what has to hold stand above; this is what
			// else it waits for.
			if !asks {
				quote(kit.FlowWhy(d.tx, w.Text), d.tones.Secondary)
			}
			if now {
				d.giveButton(b, n)
			}
		}
		for i, f := range v.Findings {
			ui.Row().Key(i).Style(wide, s.Gap(7), s.Align(s.Start)).Children(func() {
				kit.RenderStatusDot(6, d.st.Pending).Key("dot").Style(s.Margin(6, 0, 0, 2))
				d.text(agentproto.PlainDigestText(b.finding(d.tx, f, false)), kit.FontLabel, kit.WeightRegular, d.p.Text).Style(s.LineHeight(1.45), takesRest, s.MaxLines(10)).Selectable()
				if n.Kind == agentproto.FlowNodeReview && (now || b.filed(f)) {
					d.fileMark(b, f)
				}
			})
		}
		quote(leftWords(d.tx, n, v), d.p.Text)
		if now {
			live.From(func() string { return b.doing(d, n) }, func(words string) { quote(words, d.p.Text) })
		}
		if v.Why != "" && v.Skipped {
			quote(kit.FlowWhy(d.tx, v.Why), d.tones.Secondary)
		}
		d.visitSteps(b, v)
		if v.Session != nil {
			ref := *v.Session
			d.ghost("open", chatIcon, d.openWord(&v), d.tones.Secondary).Style(s.AlignSelf(s.Start), s.Margin(0, 0, 0, -6)).OnClick(func() {
				d.ctl.host.OpenChat(b.entry.ServerID, ref)
			})
		}
	})
}

// backCard asks how to send the run back: where to, going on from what is
// there or starting over, and why. The canvas shows the way it would take.
func (d *pen) backCard(b *board) {
	live.From(func() *backCard {
		if b.run == nil {
			return nil
		}
		return b.card
	}, func(card *backCard) {
		if card == nil {
			return
		}
		shut := func() { b.card = nil }
		ui.Shortcut(0, ui.KeyEscape, shut)
		title := live.Of(func() string {
			if to := b.node(card.to); to != nil {
				return d.tx.FlowBackTitle(say(d.tx, to.Name))
			}
			return ""
		})
		busy := live.Of(func() bool { return card.busy })
		ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(62), s.Justify(s.Center)).PassThrough(true).Children(func() {
			box := d.float(ui.Column().Style(s.Width(live.Of(func() float32 { return min(440, b.rect.W-28) })), s.Padding(12, 12, 12, 14), s.Radius(14), s.Gap(10))).Label(title)
			d.comesUp(box, 8, 160*time.Millisecond).Children(func() {
				ui.Row().Style(wide, s.Gap(8), middle).Children(func() {
					backIcon.DrawView(14, d.st.Pending.Mix(d.p.Text, .2), sfsymbols.Medium, true).Style(stays)
					d.line(title, kit.FontBody, kit.WeightStrong, d.p.Text).Style(takesRest)
					d.iconButton("close", crossIcon, 22, 9, d.tx.FlowCancel(), d.tones.Secondary).OnClick(shut)
				})
				d.backModes(b, card)
				kept := live.Of(func() string { return d.keptBehind(b, card.to) })
				live.Show(func() bool { return kept() != "" }, func() {
					d.text(func() string { return d.tx.FlowBackKept(kept()) }, kit.FontLabel, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .45)).Style(s.LineHeight(1.4))
				})
				ui.Row().Style(wide, s.Height(34), s.Padding(0, 4, 0, 11), s.Radius(9), s.Gap(8), middle, s.Background(d.p.Text.Alpha(.05))).Children(func() {
					ui.TextInputBase(live.Field(func() *string { return &card.why })).Placeholder(d.tx.FlowBackWhy()).OnSubmit(func() { d.goBack(b) }).
						Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(d.p.Text), s.PlaceholderColor(d.tones.Tertiary)).Label(d.tx.FlowBackWhy()).Disabled(busy)
					kit.PageSolidButton("go", d.p, d.tx.FlowBackGo(), 26, kit.FontLabel, false).Disabled(busy).OnClick(func() { d.goBack(b) })
				})
			})
		})
	})
}

// backModes picks between going on from what is there and starting over.
func (d *pen) backModes(b *board, card *backCard) {
	own := live.Of(func() bool { return b.run != nil && b.run.Worktree })
	over := live.Of(func() bool { return card.over })
	ui.Row().Style(wide, s.Height(30), s.Padding(2), s.Radius(9), s.Gap(2), s.Background(d.p.Text.Alpha(.05))).Children(func() {
		mode := func(key, word string, its bool, can func() bool) {
			on := func() bool { return can() && over() == its }
			ui.ButtonBase().Key(key).Style(s.Grow(1), s.Basis(0), s.Height(s.Fill), s.Radius(7), centre,
				s.When(on, s.Background(d.p.SurfaceRaised), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(23, 25, 38, .10)}))).
				KeepFocus().FocusRing(false).Label(word).AccessSelected(on).Disabled(func() bool { return !can() }).
				OnClick(func() { card.over = its }).
				Children(func() {
					d.line(word, kit.FontLabel, kit.WeightMedium, func() s.Color {
						switch {
						case !can():
							return d.tones.Tertiary.Alpha(.6)
						case on():
							return d.p.Text
						}
						return d.tones.Secondary
					})
				})
		}
		mode("on", d.tx.FlowBackGoOn(), false, live.Just(true))
		mode("over", d.tx.FlowBackOver(), true, own)
	})
	d.text(func() string {
		switch {
		case over() && b.graph.Beside(card.to):
			return d.tx.FlowBackOverBesideHint()
		case over():
			return d.tx.FlowBackOverHint()
		case !own():
			return d.tx.FlowBackNoOver()
		}
		return d.tx.FlowBackGoOnHint()
	}, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.4))
}

// keptBehind names the nodes behind a node that reached others and ran:
// going back does not undo them.
func (d *pen) keptBehind(b *board, to string) string {
	ahead := b.graph.Ahead(to)
	out := ""
	for _, n := range b.nodes {
		if !ahead[n.ID] || !n.Reaches || n.visit == nil || (n.state != agentproto.FlowNodeDone && n.state != agentproto.FlowNodeKept) {
			continue
		}
		if out != "" {
			out += d.tx.FlowListComma()
		}
		out += say(d.tx, n.Name)
	}
	return out
}
