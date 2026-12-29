package workflows

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// What an agent changed last (docs/specs/workflows.md 4.8). It counts at once:
// the canvas marks the nodes it added or changed, says in a line what it was,
// and takes it back at a press.

// newsLast is how long a change is news.
const newsLast = 30 * time.Minute

// news is the last change of a Workflow or a run, where an agent made it and
// the user has not put it away.
type news struct {
	// key names the change, words say what it was, and nodes are those it added
	// or changed, each with how as in agentproto.FlowFit.
	key   string
	words string
	nodes map[string]string
	at    int64
}

// how is what the change did to a node, "" for nothing that is marked.
func (w *news) how(id string) string {
	if w == nil {
		return ""
	}
	switch how := w.nodes[id]; how {
	case agentproto.FlowFitAdded, agentproto.FlowFitOn, agentproto.FlowFitChanged:
		return how
	}
	return ""
}

// word is the tag of a node that is news.
func (w *news) word(tx locales.Messages, id string) string {
	switch w.how(id) {
	case "":
		return ""
	case agentproto.FlowFitChanged:
		return tx.FlowNewsChanged()
	}
	return tx.FlowNewsAdded()
}

// newsOf is what an agent changed last in what the canvas shows, nil for
// nothing that is new.
func (ctl *Controller) newsOf(tx locales.Messages, b *board) *news {
	w := &news{nodes: map[string]string{}}
	switch told := b.ed.told; {
	case told != nil && !b.looksBack():
		if ctl.now().Sub(time.UnixMilli(told.at)) > newsLast {
			return nil
		}
		return told
	case b.looksBack() || b.ed.open || b.ed.sending || b.ed.stale:
		return nil
	case b.run != nil:
		if b.run.State == agentproto.FlowOver {
			return nil
		}
		var last agentproto.FlowFit
		for _, f := range b.run.Fits {
			if f.AtMs > last.AtMs {
				last = f
			}
		}
		if last.By.Kind != agentproto.IssueBySession && last.Why == "" {
			return nil // by hand, and not at a word
		}
		for _, f := range b.run.Fits {
			if f.AtMs == last.AtMs {
				w.nodes[f.Node] = f.How
			}
		}
		w.key, w.words, w.at = b.key.run+"@"+strconv.FormatInt(last.AtMs, 10), last.Why, last.AtMs
	default:
		t, ok := ctl.flows().Template(b.key.server, b.key.template)
		// What an agent made from nothing is all new, and nothing of it is
		// taken back but all of it.
		if !ok || t.By == nil || t.Version == 1 && t.Base == "" {
			return nil
		}
		w.key, w.words, w.nodes, w.at = t.ID+"@"+strconv.Itoa(t.Version), changedSay(tx, t.Changed), t.News, t.ChangedAtMs
	}
	if ctl.newsSeen == w.key || ctl.now().Sub(time.UnixMilli(w.at)) > newsLast {
		return nil
	}
	if w.words = strings.Join(strings.Fields(agentproto.PlainDigestText(w.words)), " "); w.words == "" {
		w.words = tx.FlowNewsWords()
	}
	return w
}

// hear takes the news onto the canvas, and brings what is new into sight.
func (ctl *Controller) hear(tx locales.Messages, b *board) {
	was := b.news
	if b.news = ctl.newsOf(tx, b); b.news == nil || was != nil && was.key == b.news.key {
		return
	}
	if !b.fitted && b.focus() != nil {
		return // a run opens where it is at, not where it was changed
	}
	for _, n := range b.inOrder() {
		if b.news.how(n.ID) != "" {
			b.ed.fresh = n.ID
			return
		}
	}
}

// forgetNews puts the last change away: it is no news any more.
func (ctl *Controller) forgetNews(b *board) {
	if b.news != nil {
		ctl.newsSeen, b.news, b.ed.told = b.news.key, nil, nil
	}
}

// takeNewsBack undoes the last change of an agent. In a run every node it
// touched goes back to what the run began with. A Workflow gets the version
// before as its next one, and where the change made the version that stands in
// for one of Kong's, that version goes.
func (d *pen) takeNewsBack(b *board) {
	ctl, tx, w := d.ctl, d.tx, b.news
	if w == nil {
		return
	}
	if w == b.ed.told {
		ctl.undo(b, tx)
		return
	}
	if b.run != nil {
		var nodes []string
		for _, f := range b.run.Fits {
			if _, ok := w.nodes[f.Node]; ok {
				nodes = append(nodes, f.Node)
			}
		}
		ctl.forgetNews(b)
		d.putBack(b, w.at, nodes)
		return
	}
	t, ok := ctl.flows().Template(b.key.server, b.key.template)
	if !ok {
		return
	}
	if t.Version == 1 {
		ctl.forgetNews(b)
		ctl.dropWorkflow(tx, b.key)
		return
	}
	ctl.flows().ReadTemplate(t.ServerID, t.ID, t.Version-1, false, func(out agentproto.FlowTemplateOutput, err error) {
		if err != nil {
			ctl.host.QueueToast("error", tx.FlowChangeFailed(), ctl.host.FormatError(err))
			return
		}
		ctl.change(b, tx, changedUndone, func(d *agentproto.FlowDrawing) { *d = out.Template.Drawing.Clone() })
	})
}

// putBack puts the nodes of a run that a change at a moment touched back, one
// after the other: with a node that goes, the ways around it may be as they were
// already.
func (d *pen) putBack(b *board, at int64, nodes []string) {
	if len(nodes) == 0 {
		return
	}
	id := b.key.run
	next := func() { d.putBack(b, at, nodes[1:]) }
	e, ok := d.ctl.flows().Get(id)
	if !ok {
		return
	}
	f, _ := e.Whole()
	if f == nil || !slices.ContainsFunc(f.Fits, func(f agentproto.FlowFit) bool { return f.Node == nodes[0] && f.AtMs == at }) {
		next()
		return
	}
	title := d.tx.FlowActFailed()
	d.ctl.flows().Act(agentproto.FlowAct{Flow: id, Do: agentproto.FlowDoRestore, Node: nodes[0]}, func(_ *agentchat.FlowEntry, err error) {
		if err != nil {
			d.ctl.host.QueueToast("error", title, d.ctl.host.FormatError(err))
			return
		}
		next()
	})
}

// canTakeBack reports whether the last change can be undone from here.
func (d *pen) canTakeBack(b *board) bool {
	if b.run != nil {
		return d.ctl.flows().Reachable(b.entry)
	}
	return b.ed.can
}

// newsBar says over the canvas what the last change was, and before it how far
// the one is that the user asked for.
func (d *pen) newsBar(c *ui.Context, b *board) {
	said := d.saidOver(b)
	if b.news == nil && said == nil || b.asksPlace() && said == nil || b.card != nil || b.rect.W <= 0 {
		return
	}
	_, room := b.clear()
	if said != nil {
		top := float32(14)
		if b.asksPlace() {
			top = 14 + b.ed.askH + 8
		}
		ui.Row(c.Key("said-room")).Absolute().Left(0).Width(room).Top(top).Justify(ui.Center).PassThrough().Children(func() {
			bar := d.float(ui.Row(c.Key("said")).MinHeight(38).MaxWidth(room-28).Radius(12).Gap(8).AlignItems(ui.Center).Padding(5, 6, 5, 12))
			if !said.busy {
				bar.Padding(10, 10, 10, 12)
			}
			kit.FadeIn(c, bar, d.still)
			bar.Children(func() { d.saidBar(c, b, said, min(420, room-52)) })
		})
		return
	}
	ui.Row(c.Key("news-room")).Absolute().Left(0).Width(room).Top(14).Justify(ui.Center).PassThrough().Children(func() {
		bar := d.float(ui.Row(c.Key("news")).MinHeight(38).MaxWidth(room-28).Radius(12).Gap(8).AlignItems(ui.Center).Padding(5, 6, 5, 12)).Label(b.news.words)
		kit.FadeIn(c, bar, d.still)
		bar.Children(func() { d.newsLine(c, b) })
	})
}

// phoneNews is the same line as a card of the phone's list of nodes.
func (d *pen) phoneNews(c *ui.Context, b *board) {
	if said := d.saidOver(b); said != nil {
		w, _ := c.Size()
		d.phoneCard(ui.Row(c.Key("said")).FillWidth().MinHeight(46).Padding(6, 6, 6, 12).Gap(8).AlignItems(ui.Center).Shrink(0)).Children(func() { d.saidBar(c, b, said, w-46) })
		return
	}
	if b.news == nil || b.asksPlace() {
		return
	}
	d.phoneCard(ui.Row(c.Key("news")).FillWidth().MinHeight(46).Padding(6, 6, 6, 12).Gap(8).AlignItems(ui.Center).Shrink(0)).Label(b.news.words).Children(func() { d.newsLine(c, b) })
}

// newsLine is what the last change was, whole: it is all the user is told of what
// a model or an agent did. On the phone it is as wide as its card.
func (d *pen) newsLine(c *ui.Context, b *board) {
	ui.Box(c.Key("mark")).Size(18, 18).Radius(9).Center().Shrink(0).Background(d.p.Accent.Alpha(.14)).Children(func() {
		penIcon.DrawView(c, 10, d.p.AccentOnContainer, sfsymbols.Medium, true)
	})
	words := d.text(c, b.news.words, kit.FontBody, kit.WeightMedium, d.p.Text).LineHeight(1.4).MaxLines(4).Shrink(1).MinWidth(0)
	if d.phone {
		words.Grow(1).Basis(0)
	}
	if d.canTakeBack(b) {
		d.ghostWord(c, "undo", d.tx.FlowUndo(), d.p.Text).OnClick(func() { d.takeNewsBack(b) })
	}
	d.iconButton(c, "seen", crossIcon, 26, 9, d.tx.FlowNewsSeen(), d.tones.Secondary).OnClick(func() { d.ctl.forgetNews(b) })
}
