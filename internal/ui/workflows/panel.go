package workflows

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// panelW is the width of the panel of a picked node.
const panelW = float32(316)

// inspector is the panel of the picked node, at the right over the canvas,
// which does not move: what the node is told, how it is judged, where its
// exits lead, and in a run its rounds and what they found.
func (d *pen) inspector(c *ui.Context, b *board) {
	n := b.node(b.sel)
	if n == nil || b.card != nil || b.rect.W < panelW+120 {
		return // nothing is picked, or the card that sends the run back has the room
	}
	// It comes in softly from the edge it stands at.
	q := kit.EaseOutCubic(b.shown)
	if d.still {
		q = 1
	}
	top := b.panelTop()
	panel := d.float(ui.Column(c.Key("panel")).Absolute().Right(14 - (1-q)*10).Top(top).Width(panelW).MaxHeight(max(160, b.rect.H-top-14)).Radius(13).Clip().Opacity(q)).Label(say(d.tx, n.Name))
	panel.Children(func() {
		d.panelHead(c, b, n)
		ui.Scroll(c.Key("body")).FillWidth().Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(4, 16, 16, 16).Gap(14).Children(func() { d.panelBody(c, b, n) })
		})
	})
}

// panelBody is what the panel says of a node: what does not add up, what the
// node is told and where it leads, and in a run its rounds.
func (d *pen) panelBody(c *ui.Context, b *board, n *node) {
	d.panelMarks(c, b, n)
	if b.ed.can {
		// A Workflow that can be changed is written here.
		d.formTold(c, b, n)
		d.formWays(c, b, n)
		return
	}
	d.panelTold(c, b, n)
	d.panelFits(c, b, n)
	d.panelWays(c, b, n)
	if b.run != nil {
		d.panelRounds(c, b, n)
	}
}

// panelHead is the top of a node's panel: its name, what kind of node it is,
// and the button that closes the panel, which it returns.
func (d *pen) panelHead(c *ui.Context, b *board, n *node) (shut ui.Element) {
	ui.Row(c.Key("head")).FillWidth().Padding(14, 10, 10, 16).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Column(c.Key("names")).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			// What kind of node it is, and who does it; a kind that the name
			// or the doer already says is left out.
			name, words, who := say(d.tx, n.Name), kindName(d.tx, n.Kind), b.who(n, d)
			switch {
			case who == "":
			case words == name || strings.Contains(who, words):
				words = who
			default:
				words += " · " + who
			}
			if b.ed.can && n.Kind != agentproto.FlowNodeStart {
				d.formName(c, b, n)
			} else {
				d.line(c, name, kit.FontHeading, kit.WeightStrong, d.p.Text)
			}
			d.line(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
		})
		shut = d.iconButton(c, "close", crossIcon, 24, 10, d.tx.FlowPanelClose(), d.tones.Secondary).OnClick(func() { b.sel, b.card = "", nil })
	})
	return shut
}

// panelMarks says what does not add up at the node, before anything else.
func (d *pen) panelMarks(c *ui.Context, b *board, n *node) {
	marks := b.marksOf(n.ID)
	if len(marks) == 0 {
		return
	}
	tone := d.p.Danger
	ui.Column(c.Key("marks")).FillWidth().Padding(8, 10).Radius(9).Gap(5).Background(tone.Alpha(.09)).Children(func() {
		seen := map[string]bool{}
		for i, m := range marks {
			words := markWords(d.tx, m)
			if seen[words] {
				continue
			}
			seen[words] = true
			ui.Row(c.Key(i)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Box(c.Key("dot")).Size(5, 5).Radius(2.5).Margin(6, 0, 0, 2).Background(tone).Shrink(0)
				d.text(c, words, kit.FontLabel, kit.WeightRegular, tone.Mix(d.p.Text, .45)).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0)
			})
		}
	})
}

// whyPaused says why Kong or an agent paused the run. A pause of the user's
// own mostly has no words, and then nothing is drawn.
func (d *pen) whyPaused(c *ui.Context, b *board) ui.Element {
	return ui.Row(c.Key("why-paused")).FillWidth().Padding(9, 12).Radius(10).Gap(9).AlignItems(ui.Start).Shrink(0).Children(func() {
		ui.Box(c.Key("mark")).Size(14, 18).Center().Shrink(0).Children(func() { pauseIcon.DrawView(c, 11, d.st.Pending.Mix(d.p.Text, .3), sfsymbols.Medium, true) })
		d.text(c, kit.FlowWhy(d.tx, b.run.Why), kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).MaxLines(6).Grow(1).Basis(0).MinWidth(0).Selectable()
	})
}

// pausedWhy reports whether the run stands and a reason was given.
func (b *board) pausedWhy() bool {
	return b.run != nil && b.run.State == agentproto.FlowPaused && b.run.Why != ""
}

// pauseNote is that reason over the bottom of the canvas, which does not
// move for it.
func (d *pen) pauseNote(c *ui.Context, b *board) {
	if !b.pausedWhy() || b.card != nil || b.rect.W <= 0 {
		return
	}
	ui.Row(c.Key("pause-room")).Absolute().Left(0).Right(0).Bottom(62).Justify(ui.Center).PassThrough().Children(func() {
		d.float(ui.Box(c.Key("pause-note")).Width(min(460, b.rect.W-28)).Radius(12)).Children(func() { d.whyPaused(c, b) })
	})
}

// part is a part of the panel under a small heading.
func (d *pen) part(c *ui.Context, key, title string, body func()) {
	ui.Column(c.Key(key)).FillWidth().Gap(6).Children(func() {
		d.line(c, title, kit.FontCaption, kit.WeightMedium, d.tones.Tertiary)
		body()
	})
}

// panelTold shows what the node is told, and what has to hold.
func (d *pen) panelTold(c *ui.Context, b *board, n *node) {
	if work := say(d.tx, n.Work); work != "" {
		title := d.tx.FlowPanelWork()
		if n.Kind == agentproto.FlowNodeAsk {
			title = d.tx.FlowPanelAsks()
		}
		d.part(c, "work", title, func() {
			d.text(c, work, kit.FontBody, kit.WeightRegular, d.p.Text).LineHeight(1.5).Selectable()
		})
	}
	d.panelHive(c, b, n)
	d.panelFields(c, b, n)
	d.panelCode(c, b, n)
	facts, said := map[int]agentproto.FlowFact{}, ""
	if v := n.visit; v != nil && b.run != nil {
		said = v.Text
		for _, f := range v.Facts {
			facts[f.Cond] = f
		}
	}
	if len(n.Holds) > 0 {
		d.part(c, "holds", d.tx.FlowPanelHolds(), func() {
			for i, cond := range n.Holds {
				f, known := facts[i]
				d.condRow(c, b, placeKey(n.ID, fmt.Sprintf("hold:%d", i)), cond, f, known, said)
			}
		})
	}
	if n.Needed != nil {
		d.part(c, "needed", d.tx.FlowPanelNeeded(), func() {
			f, known := facts[agentproto.FlowCondNeeded]
			d.condRow(c, b, placeKey(n.ID, placeNeeded), *n.Needed, f, known, said)
		})
	}
	if n.Reaches {
		ui.Row(c.Key("reaches")).FillWidth().Padding(8, 10).Radius(9).Gap(8).AlignItems(ui.Start).Background(d.st.Pending.Alpha(.10)).Children(func() {
			lockIcon.DrawView(c, 13, d.st.Pending.Mix(d.p.Text, .25), sfsymbols.Medium, true).Shrink(0).Margin(2, 0, 0, 0)
			d.text(c, d.tx.FlowPanelReaches(), kit.FontLabel, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .45)).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0)
		})
	}
}

// condRow is one condition: its words, and in a run whether it held. A rule
// has its code folded under its words, at place. said is what the visit left.
func (d *pen) condRow(c *ui.Context, b *board, place string, cond agentproto.FlowCondition, f agentproto.FlowFact, known bool, said string) {
	judged := known && !f.Pending
	ui.Column(c.Key(place)).FillWidth().Padding(7, 10).Radius(9).Gap(5).Background(d.p.Text.Alpha(.042)).Children(func() {
		ui.Row(c.Key("row")).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Box(c.Key("mark")).Size(14, 18).Center().Shrink(0).Children(func() {
				switch {
				case judged && f.OK:
					doneIcon.DrawView(c, 12, d.p.Success, sfsymbols.Bold, true)
				case judged:
					crossIcon.DrawView(c, 11, d.p.Danger, sfsymbols.Bold, true)
				case cond.Kind == agentproto.FlowFactCommand:
					kit.TerminalIcon.DrawView(c, 12, d.tones.Tertiary, sfsymbols.Medium, true)
				default:
					ui.Box(c.Key("dot")).Size(5, 5).Radius(2.5).Background(d.tones.Tertiary)
				}
			})
			words := d.text(c, condWords(d.tx, cond), kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0).Selectable()
			if cond.Kind == agentproto.FlowFactCommand {
				words.Font(d.ctl.host.MonoFontFamily())
			}
		})
		if cond.Kind == agentproto.FlowFactEvent {
			d.sensed(c, b, cond, judged, f, said)
		} else if judged && !f.OK && f.Output != "" {
			// What a command printed stays as it is; what else a fact came to
			// is Kong's own sentence.
			out, command := f.Output, cond.Kind == agentproto.FlowFactCommand
			if !command {
				out = kit.FlowWhy(d.tx, out)
			}
			text := d.text(c, out, kit.FontCaption, kit.WeightRegular, d.tones.Secondary).LineHeight(1.45).MaxLines(8).Selectable()
			if command {
				text.Font(d.ctl.host.MonoFontFamily())
			}
		}
		if f.Pending && f.Output != "" && f.Output != cond.Words {
			// Why Kong cannot tell yet.
			ui.Box(c.Key("pending")).FillWidth().Padding(0, 0, 0, 22).Children(func() {
				d.text(c, kit.FlowWhy(d.tx, f.Output), kit.FontCaption, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .3)).LineHeight(1.45).MaxLines(8).Selectable()
			})
		}
		if cond.Kind == agentproto.FlowFactRule && cond.Words != "" {
			d.codeUnder(c, b, place, cond.Words, cond.Rule)
		}
	})
}

// sensed is what stands under a condition that waits for something to happen:
// what that is when somebody wrote other words for it, the address a call has
// to go to until one came, and what happened with what it brought, unless that
// is what the node left, which its rounds show.
func (d *pen) sensed(c *ui.Context, b *board, cond agentproto.FlowCondition, judged bool, f agentproto.FlowFact, said string) {
	small := func(key, text string, tone ui.Color) ui.Element {
		return ui.Box(c.Key(key)).FillWidth().Padding(0, 0, 0, 22).Children(func() {
			d.text(c, text, kit.FontCaption, kit.WeightRegular, tone).LineHeight(1.45).MaxLines(8).Selectable()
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
		d.hook(c, *b.run.Hook)
	}
}

// hook is the address of the run for a call from outside, with its key in it,
// so that it is all the caller needs.
func (d *pen) hook(c *ui.Context, hook agentproto.BotWebhook) {
	address := cmp.Or(hook.URL, hook.Path) + "/" + hook.Key
	ui.Column(c.Key("hook")).FillWidth().Padding(2, 0, 2, 22).Gap(5).Children(func() {
		ui.Row(c.Key("address")).FillWidth().MinWidth(0).Padding(4, 4, 4, 9).Radius(8).Gap(6).AlignItems(ui.Center).
			Background(d.p.Text.Alpha(.035)).Border(.5, d.p.Text.Alpha(.09)).Children(func() {
			ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(1).Children(func() {
				d.line(c, d.tx.FlowHookAddress(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
				d.line(c, address, kit.FontCaption, kit.WeightRegular, d.p.Text).Font(d.ctl.host.MonoFontFamily()).Selectable()
			})
			label, icon := d.tx.FlowHookCopy(), kit.CopyIcon
			if left := copiedFor - d.ctl.now().Sub(d.ctl.copiedAt); d.ctl.copied == address && left > 0 {
				label, icon = d.tx.BotsCopied(), kit.CopiedIcon
				c.After(left)
			}
			d.iconButton(c, "copy", icon, kit.TouchReach(c, 24), 12, label, d.tones.Secondary).OnClick(func() {
				c.Services().WriteClipboard(address)
				d.ctl.copied, d.ctl.copiedAt = address, d.ctl.now()
			})
		})
		if !kit.PublicAddress(hook.URL) {
			d.text(c, d.tx.BotsWebhookUnreachable(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.45)
		}
	})
}

// copiedFor is how long a copied address says so.
const copiedFor = 2 * time.Second

// panelWays lists where each exit of the node leads.
func (d *pen) panelWays(c *ui.Context, b *board, n *node) {
	ways := b.graph.Out(n.ID, "")
	if len(ways) == 0 {
		return
	}
	d.part(c, "ways", d.tx.FlowPanelWays(), func() {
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
			ui.Row(c.Key(w.ID)).FillWidth().Height(24).Gap(7).AlignItems(ui.Center).Children(func() {
				tone, ic := d.tones.Secondary, doneIcon
				if back {
					tone, ic = d.st.Pending.Mix(d.p.Text, .3), backIcon
				}
				ic.DrawView(c, 11, tone, sfsymbols.Medium, true).Shrink(0)
				d.line(c, word, kit.FontLabel, kit.WeightMedium, tone).Shrink(0)
				d.line(c, "→", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
				d.line(c, say(d.tx, to.Name), kit.FontLabel, kit.WeightRegular, d.p.Text).Grow(1).Basis(0).MinWidth(0)
				for _, use := range b.wires {
					if use.ID == w.ID && b.run != nil && use.times > 0 {
						d.line(c, d.tx.FlowTimes(use.times), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
					}
				}
			})
		}
	})
}

// stateWord names what a visit came to.
func (d *pen) stateWord(b *board, n *node, v agentproto.FlowVisit) (string, ui.Color) {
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
func (d *pen) panelRounds(c *ui.Context, b *board, n *node) {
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
	d.part(c, "rounds", d.tx.FlowPanelRounds(), func() {
		for _, v := range visits {
			d.visitRow(c, b, n, v)
		}
	})
}

func (d *pen) visitRow(c *ui.Context, b *board, n *node, v agentproto.FlowVisit) {
	word, tone := d.stateWord(b, n, v)
	ui.Column(c.Key(v.ID)).FillWidth().Padding(8, 10).Radius(9).Gap(6).Background(d.p.Text.Alpha(.042)).Children(func() {
		ui.Row(c.Key("row")).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			d.line(c, d.tx.FlowChipRound(max(v.Round, 1)), kit.FontLabel, kit.WeightMedium, d.p.Text).Shrink(0)
			d.line(c, word, kit.FontLabel, kit.WeightMedium, tone.Mix(d.p.Text, .25)).Grow(1).Basis(0).MinWidth(0)
			end := v.LeftMs
			if end == 0 {
				end = d.now.UnixMilli()
			}
			words := d.took(end - v.EnteredMs)
			if v.Use.Tokens > 0 {
				words = d.tokens(v.Use) + " · " + words
			}
			d.line(c, words, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
		})
		quote := func(key, s string, col ui.Color) {
			if s != "" {
				d.text(c.Key(key), s, kit.FontLabel, kit.WeightRegular, col).LineHeight(1.45).MaxLines(12).Selectable()
			}
		}
		if v.Hand && v.Say != "" {
			quote("say", d.tx.FlowPanelYouSaid(v.Say), d.tones.Secondary)
		}
		if w := v.Wait; w != nil && v.LeftMs == 0 && w.Text != n.Work && w.For != agentproto.FlowWaitFact {
			// What the node asks and what has to hold stand above; this is what
			// else it waits for.
			quote("wait", kit.FlowWhy(d.tx, w.Text), d.tones.Secondary)
			if n.visit != nil && n.visit.ID == v.ID {
				d.giveButton(c, b, n)
			}
		}
		if !d.phone && n.visit != nil && n.visit.ID == v.ID && b.asked(n) != nil && d.ctl.flows().Reachable(b.entry) {
			// Every answer of its script's question, also those the node's
			// face has no room for. A phone has them under the sheet.
			d.ownerAnswers(c, b, n)
		}
		for i, f := range v.Findings {
			ui.Row(c.Key(i)).FillWidth().Gap(7).AlignItems(ui.Start).Children(func() {
				ui.Box(c.Key("dot")).Size(5, 5).Radius(2.5).Margin(6, 0, 0, 2).Background(d.st.Pending).Shrink(0)
				d.text(c, b.finding(d.tx, f, false), kit.FontLabel, kit.WeightRegular, d.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0).MaxLines(10).Selectable()
			})
		}
		quote("text", leftWords(d.tx, n, v), d.p.Text)
		if v.Why != "" && v.Skipped {
			quote("why", kit.FlowWhy(d.tx, v.Why), d.tones.Secondary)
		}
		d.visitSteps(c, b, v)
		if s := v.Session; s != nil {
			ref := *s
			d.ghost(c, "open", chatIcon, d.openWord(&v), d.tones.Secondary).AlignSelf(ui.Start).Margin(0, 0, 0, -6).OnClick(func() {
				if !d.ctl.host.OpenChat(b.entry.ServerID, ref) {
					d.ctl.host.QueueToast("info", d.tx.FlowSessionGone(), "")
				}
			})
		}
	})
}

// backCard asks how to send the run back: where to, going on from what is
// there or starting over, and why. The canvas shows the way it would take.
func (d *pen) backCard(c *ui.Context, b *board) {
	card := b.card
	if card == nil || b.run == nil {
		return
	}
	to := b.node(card.to)
	if to == nil {
		b.card = nil
		return
	}
	q := kit.EaseOutCubic(card.born)
	if d.still {
		q = 1
	}
	ui.Row(c.Key("back-room")).Absolute().Left(0).Right(0).Bottom(62 - (1-q)*8).Justify(ui.Center).PassThrough().Children(func() {
		box := d.float(ui.Column(c.Key("back-card")).Width(min(440, b.rect.W-28)).Padding(12, 12, 12, 14).Radius(14).Gap(10).Opacity(q)).Label(d.tx.FlowBackTitle(say(d.tx, to.Name)))
		box.OnShortcut(0, ui.KeyEscape, func() { b.card = nil })
		box.Children(func() {
			ui.Row(c.Key("head")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				backIcon.DrawView(c, 14, d.st.Pending.Mix(d.p.Text, .2), sfsymbols.Medium, true).Shrink(0)
				d.line(c, d.tx.FlowBackTitle(say(d.tx, to.Name)), kit.FontBody, kit.WeightStrong, d.p.Text).Grow(1).Basis(0).MinWidth(0)
				d.iconButton(c, "close", crossIcon, 22, 9, d.tx.FlowCancel(), d.tones.Secondary).OnClick(func() { b.card = nil })
			})
			if card.from != "" {
				d.backTargets(c, b, card)
			}
			d.backModes(c, b, card)
			if kept := d.keptBehind(b, card.to); kept != "" {
				d.text(c, d.tx.FlowBackKept(kept), kit.FontLabel, kit.WeightRegular, d.st.Pending.Mix(d.p.Text, .45)).LineHeight(1.4)
			}
			ui.Row(c.Key("why")).FillWidth().Height(34).Padding(0, 4, 0, 11).Radius(9).Gap(8).AlignItems(ui.Center).Background(d.p.Text.Alpha(.05)).Children(func() {
				ui.TextInputBase(c.Key("say"), &card.why).Grow(1).MinWidth(0).FontSize(kit.FontBody).TextColor(d.p.Text).
					Placeholder(d.tx.FlowBackWhy()).PlaceholderColor(d.tones.Tertiary).Label(d.tx.FlowBackWhy()).Disabled(card.busy).OnSubmit(func() { d.goBack(b) })
				kit.PageSolidButton(c, "go", d.p, d.tx.FlowBackGo(), 26, kit.FontLabel, false).Disabled(card.busy).OnClick(func() { d.goBack(b) })
			})
		})
	})
}

// backTargets are the nodes the work can go back to from a node that asked:
// those its drawn ways lead to, and any earlier one pressed on the canvas.
func (d *pen) backTargets(c *ui.Context, b *board, card *backCard) {
	targets := slices.Clone(card.targets)
	if !slices.Contains(targets, card.to) {
		targets = append(targets, card.to)
	}
	ui.Row(c.Key("targets")).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		for _, id := range targets {
			n := b.node(id)
			if n == nil {
				continue
			}
			on := id == card.to
			chip := ui.ButtonBase(c.Key(id)).Height(kit.TouchReach(c, 24)).Padding(0, 10).Radius(12).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).
				Label(say(d.tx, n.Name)).AccessSelected(on)
			tone := d.tones.Secondary
			switch {
			case on:
				chip.Background(d.st.Pending.Alpha(.16))
				tone = d.st.Pending.Mix(d.p.Text, .4)
			case kit.TouchHover(c, chip):
				chip.Background(d.p.Text.Alpha(.08))
			default:
				chip.Background(d.p.Text.Alpha(.05))
			}
			chip.Children(func() { d.line(c, say(d.tx, n.Name), kit.FontLabel, kit.WeightMedium, tone) })
			chip.OnClick(func() { b.aim(id) })
		}
		d.line(c, d.tx.FlowBackPick(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
	})
}

// backModes picks between going on from what is there and starting over.
func (d *pen) backModes(c *ui.Context, b *board, card *backCard) {
	own := b.run.Worktree
	if !own {
		card.over = false
	}
	ui.Row(c.Key("modes")).FillWidth().Height(30).Padding(2).Radius(9).Gap(2).Background(d.p.Text.Alpha(.05)).Children(func() {
		mode := func(key, word string, over, can bool) {
			on := card.over == over
			m := ui.ButtonBase(c.Key(key)).Grow(1).Basis(0).FillHeight().Radius(7).Center().KeepFocus().FocusRing(false).Label(word).AccessSelected(on).Disabled(!can)
			tone := d.tones.Secondary
			switch {
			case !can:
				tone = d.tones.Tertiary.Alpha(.6)
			case on:
				m.Background(d.p.SurfaceRaised).Shadow(0, 1, 2, 0, ui.RGBA(23, 25, 38, .10))
				tone = d.p.Text
			}
			m.Children(func() { d.line(c, word, kit.FontLabel, kit.WeightMedium, tone) })
			m.OnClick(func() { card.over = over })
		}
		mode("on", d.tx.FlowBackGoOn(), false, true)
		mode("over", d.tx.FlowBackOver(), true, own)
	})
	hint := d.tx.FlowBackGoOnHint()
	switch {
	case card.over && b.graph.Beside(card.to):
		hint = d.tx.FlowBackOverBesideHint()
	case card.over:
		hint = d.tx.FlowBackOverHint()
	case !own:
		hint = d.tx.FlowBackNoOver()
	}
	d.text(c, hint, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).LineHeight(1.4)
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
