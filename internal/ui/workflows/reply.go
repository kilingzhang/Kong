package workflows

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// What the user writes under a question of a run answers it
// (docs/specs/workflows.md 7.2): in the message box of the chat that started
// the run, and in the field that a question has everywhere else. A model says
// what the words mean, the question says what sending them does, and the user
// can pick something else.

// readAfter is how long the user has to have stopped writing until the words
// are read.
const readAfter = 700 * time.Millisecond

// asking is what the user did with a question of a run and has not sent.
type asking struct {
	visit string
	// off are the findings that the user left out, by their keys.
	off map[string]bool
	// at is what is being written, by the place that shows the question.
	at map[string]*reply
}

// reading is what a model makes of words while they are written.
type reading struct {
	// text are the words, as they stood last and since when.
	text  string
	since time.Time
	// read are the words that key is the choice for, and why the reason of the
	// model. now are those that are being read, and unread those that no model
	// could read.
	read, key, why string
	now, unread    string
	// sent says that Return came before the choice was known.
	sent bool
}

// write takes the words as they stand now, and reports whether they are others
// than before.
func (r *reading) write(text string, now time.Time) bool {
	if text = strings.TrimSpace(text); text == r.text {
		return false
	}
	r.text, r.since, r.sent = text, now, false
	return true
}

// reply is what the user writes to a question in one place.
type reply struct {
	reading
	// picked is the meaning the user picked by hand.
	picked string
	// sure are the words that were sent once and do something that cannot be
	// undone.
	sure string
	busy bool
	// whole says that all of what the node before left is open.
	whole bool
	// own are the words in a field of the question's own.
	own draft
}

// meaning is one thing that words under a question can do.
type meaning struct {
	key string
	// pick is what the menu calls it, and says what the question says of the
	// words while it is what they mean.
	pick, says string
	icon       kit.IconRef
	// name and about tell a model what it is.
	name, about string
	act         agentproto.FlowAct
	// to is the node the work goes back to, chat has the words go to the
	// agent of the chat, and holds says that it cannot be undone.
	to          string
	chat, holds bool
}

const meansChat = "chat"

// asked is what the user did with the question a run asks now.
func (ctl *Controller) questionOf(b *board) *asking {
	run := b.key.run
	a := ctl.asks[run]
	if a == nil || a.visit != b.ask.Visit {
		if ctl.asks == nil {
			ctl.asks = map[string]*asking{}
		}
		for id := range ctl.asks {
			if e, ok := ctl.flows().Get(id); !ok || e.State != agentproto.FlowWaiting {
				delete(ctl.asks, id)
			}
		}
		a = &asking{visit: b.ask.Visit, off: map[string]bool{}, at: map[string]*reply{}}
		for _, f := range b.ask.Open {
			if f.Unsure {
				a.off[f.Key] = true // nobody proved it: the user says that it is worth the work
			}
		}
		ctl.asks[run] = a
	}
	return a
}

func (a *asking) reply(place string) *reply {
	r := a.at[place]
	if r == nil {
		r = &reply{}
		a.at[place] = r
	}
	return r
}

// write takes the words as they stand now, and reports whether they are others
// than before.
func (r *reply) write(text string, now time.Time) bool {
	changed := r.reading.write(text, now)
	if changed && r.text == "" {
		r.picked, r.sure = "", ""
	}
	return changed
}

// waysBack are the nodes that the work can go back to from the question, the
// one a drawn way leads to by itself first.
func (b *board) waysBack() []string {
	var out []string
	dec := b.ask
	n := b.node(dec.Node)
	if n == nil {
		return nil
	}
	add := func(id string) {
		if id != "" && !slices.Contains(out, id) && b.canGoBack(n.ID, id) {
			out = append(out, id)
		}
	}
	switch dec.Kind {
	case agentproto.FlowDecidePlan, agentproto.FlowDecideResult, agentproto.FlowDecideOpen:
		if n.Kind != agentproto.FlowNodeAsk {
			break
		}
		ways := b.graph.Out(n.ID, agentproto.FlowExitNo)
		if len(ways) == 0 {
			return nil // it asks for a choice, and none of them is to go back
		}
		out = append(out, defaultWay(ways).To)
		for _, w := range ways {
			add(w.To)
		}
	case agentproto.FlowDecideReach:
		add(dec.From)
	case agentproto.FlowDecideStuck:
		if n.visit == nil || !agentproto.FlowExitFails(n.visit.Exit) {
			return nil // nobody judged it: the run stands for another reason
		}
		for _, w := range b.graph.Out(n.ID, agentproto.FlowExitNo) {
			add(w.To)
		}
	default:
		return nil
	}
	nodes := b.inOrder()
	slices.Reverse(nodes)
	for _, o := range nodes {
		if o.Kind == agentproto.FlowNodeAgent && !o.Off {
			add(o.ID)
		}
	}
	return out
}

// defaultWay is the one of several ways that is taken when no reason is given.
func defaultWay(ways []agentproto.FlowWire) agentproto.FlowWire {
	if i := slices.IndexFunc(ways, func(w agentproto.FlowWire) bool { return w.Default }); i >= 0 {
		return ways[i]
	}
	return ways[0]
}

// canGoBack reports whether a run may be sent back from a node that asks to
// another: one that stands before it and that the run has passed.
func (b *board) canGoBack(from, to string) bool {
	n := b.node(to)
	if n == nil || from == to || n.visit == nil || n.small() {
		return false
	}
	return b.graph.Behind(from)[to]
}

// checkedAgain reports whether something is looked at between two nodes: a
// change is not only shown to the user again.
func (b *board) checkedAgain(from, till string) bool {
	ahead, behind := b.graph.Ahead(from), b.graph.Behind(till)
	return slices.ContainsFunc(b.nodes, func(n *node) bool {
		return ahead[n.ID] && behind[n.ID] && !n.Off && (n.Kind == agentproto.FlowNodeCheck || n.Kind == agentproto.FlowNodeReview)
	})
}

// takesWords reports whether words answer the question of the run on the
// canvas. What else a run asks is for the agent of the chat to pass on.
func (b *board) takesWords() bool {
	switch b.ask.Kind {
	case agentproto.FlowDecidePlan, agentproto.FlowDecideResult, agentproto.FlowDecideOpen, agentproto.FlowDecideReach:
		return true
	case agentproto.FlowDecideStuck:
		return len(b.waysBack()) > 0
	}
	return false
}

// meanings are the things that words can do, the way back that is taken without
// a reason first. chat says that an agent hears them where they are written.
func (d *pen) meanings(b *board, chat bool) []meaning {
	if !b.takesWords() {
		return nil
	}
	tx, dec := d.tx, b.ask
	var out []meaning
	for i, id := range b.waysBack() {
		n := b.node(id)
		name := say(tx, n.Name)
		m := meaning{
			key: "back:" + id, to: id, icon: backIcon, name: "Back to " + n.Name, pick: tx.FlowSaysPickBack(name), says: tx.FlowSaysAsk(name),
			about: "they want something changed, and this step does it: " + agentproto.TruncateRunes(firstLine(n.Work), 200),
			act:   agentproto.FlowAct{Do: agentproto.FlowDoBack, Node: id},
		}
		if b.checkedAgain(id, dec.Node) {
			m.says = tx.FlowSaysCheck(name)
		}
		if asks := b.node(dec.Node); i == 0 && asks.Kind == agentproto.FlowNodeAsk && asks.state == agentproto.FlowNodeAsking {
			// The answer alone takes the drawn way.
			m.act = agentproto.FlowAct{Do: agentproto.FlowDoAnswer, Node: dec.Node, Exit: agentproto.FlowExitNo}
		}
		out = append(out, m)
	}
	for _, a := range dec.Answers {
		word := d.answerLabel(b, a)
		m := meaning{
			key: answerKey(a), icon: doneIcon, name: word, pick: word, says: tx.FlowSaysYes(word), about: "they agree",
			act: d.answerAct(b, a), holds: len(a.Covers) > 0 || dec.Kind == agentproto.FlowDecideReach,
		}
		switch {
		case a.Exit != agentproto.FlowExitOK:
			m.about = "they choose this"
		case len(a.Covers) > 0:
			m.about = "they agree, and say themselves that this is to happen too: " + strings.Join(b.names(a.Covers), ", ") + ", which cannot be undone"
		case len(a.Holds) > 0:
			m.about = "they agree with the result and say nothing of this: " + strings.Join(b.names(a.Holds), ", ")
		}
		out = append(out, m)
	}
	if chat {
		out = append(out, meaning{
			key: meansChat, icon: kit.MessageIcon, name: "The agent of this chat", pick: tx.FlowSaysPickChat(), says: tx.FlowSaysChat(), chat: true,
			about: "a question, something about other work, or no answer to what was asked",
		})
	}
	return out
}

// startsOver is a way back that throws away what is there. Only the user picks
// it.
func (d *pen) startsOver(b *board, m meaning) (meaning, bool) {
	if m.to == "" || !b.run.Worktree {
		return m, false
	}
	name := say(d.tx, b.node(m.to).Name)
	m.key, m.icon, m.pick, m.says = "over:"+m.to, againIcon, d.tx.FlowSaysPickOver(name), d.tx.FlowSaysOver(name)
	m.act = agentproto.FlowAct{Do: agentproto.FlowDoBack, Node: m.to, How: agentproto.FlowStartOver}
	return m, true
}

func answerKey(a agentproto.FlowDecideAnswer) string {
	if len(a.Covers) > 0 {
		return "yes:" + a.Exit + "+" + strings.Join(a.Covers, "+")
	}
	return "yes:" + a.Exit
}

// names are the names of nodes, as they are kept.
func (b *board) names(ids []string) []string {
	var out []string
	for _, id := range ids {
		if n := b.node(id); n != nil {
			out = append(out, n.Name)
		}
	}
	return out
}

// means is what the words do: what the user picked, what a model read, or
// without one that goes to the agent of the chat, and else back.
func (d *pen) means(b *board, r *reply, all []meaning) (m meaning, known bool) {
	find := func(key string) (meaning, bool) {
		if i := slices.IndexFunc(all, func(m meaning) bool { return m.key == key }); i >= 0 {
			return all[i], true
		}
		if to, ok := strings.CutPrefix(key, "over:"); ok {
			if i := slices.IndexFunc(all, func(m meaning) bool { return m.to == to }); i >= 0 {
				return d.startsOver(b, all[i])
			}
		}
		return meaning{}, false
	}
	if m, ok := find(r.picked); ok {
		return m, true
	}
	if r.text != "" && r.read == r.text {
		if m, ok := find(r.key); ok {
			return m, true
		}
	}
	if r.unread == r.text || !d.ctl.flows().CanChoose(d.ctl.models(b.home())) {
		if m, ok := find(meansChat); ok {
			m.says = d.tx.FlowSaysPassedOn()
			return m, true
		}
		if all[0].to != "" {
			return all[0], true
		}
		// Words that nobody read are never a yes: the user picks.
	}
	return meaning{}, false
}

// models are the computers that are asked what words mean, one of them first.
func (ctl *Controller) models(first string) []string {
	var out []string
	if first != "" {
		out = append(out, first)
	}
	for _, d := range ctl.host.Devices() {
		if !slices.Contains(out, d.ServerID) {
			out = append(out, d.ServerID)
		}
	}
	return out
}

// read has the words read once the user stopped writing, or at once after
// Return.
func (d *pen) read(c *ui.Context, b *board, r *reply, all []meaning) {
	if r.busy {
		return
	}
	if _, known := d.means(b, r, all); known {
		return
	}
	d.ctl.have(c, d.now, &r.reading, d.ctl.models(b.home()), func() agentproto.FlowChoose {
		in := agentproto.FlowChoose{For: agentproto.FlowChooseAnswer, About: b.askText()}
		for _, m := range all {
			in.Options = append(in.Options, agentproto.FlowChoice{Key: m.key, Name: m.name, About: m.about})
		}
		return in
	})
}

// have has words read on one of the computers, when they stand still or were
// sent, and nobody read them yet. of names what they can mean.
func (ctl *Controller) have(c *ui.Context, now time.Time, r *reading, models []string, of func() agentproto.FlowChoose) {
	if r.text == "" || r.now == r.text || r.read == r.text || r.unread == r.text || !ctl.flows().CanChoose(models) {
		return
	}
	if wait := readAfter - now.Sub(r.since); wait > 0 && !r.sent {
		if c != nil {
			c.After(wait)
		}
		return
	}
	in := of()
	in.Text = r.text
	r.now = r.text
	ctl.flows().Choose(models, in, func(out agentproto.FlowChosen, err error) {
		if r.now == in.Text {
			r.now = ""
		}
		if err != nil {
			r.unread = in.Text
			return
		}
		r.read, r.key, r.why = in.Text, out.Key, out.Why
	})
}

// askText is the question with what the user sees of it, for a model.
func (b *board) askText() string {
	dec := b.ask
	var out strings.Builder
	fmt.Fprintf(&out, "%s asks: %s\n", dec.Name, dec.Asks)
	if dec.Short != "" {
		out.WriteString(dec.Short + "\n")
	}
	for _, it := range dec.Items {
		out.WriteString("- " + it.Text)
		if it.Proof != "" {
			out.WriteString(" (proven by: " + it.Proof + ")")
		}
		out.WriteString("\n")
	}
	if dec.Leaves != "" {
		out.WriteString(dec.Leaves + "\n")
	}
	for _, f := range dec.Open {
		out.WriteString("- found: " + f.Text + "\n")
	}
	return strings.TrimSpace(out.String())
}

// settle is Return under a question: what the words do now, unless that has to
// be read first or said once more.
func (d *pen) settle(b *board, r *reply, all []meaning) (m meaning, ok bool) {
	if r.text == "" || r.busy {
		return m, false // nothing written never counts as a yes
	}
	if m, ok = d.means(b, r, all); !ok {
		r.sent = true
		d.read(nil, b, r, all)
		if m, ok = d.means(b, r, all); !ok {
			r.sent = r.now != ""
			return m, false
		}
	}
	r.sent = false
	if m.holds && r.sure != r.text {
		r.sure = r.text
		return m, false
	}
	return m, true
}

// answerIn does what the words in a field of the question's own say.
func (d *pen) answerIn(b *board, r *reply, all []meaning) {
	m, ok := d.settle(b, r, all)
	if !ok {
		return
	}
	in := m.act
	in.Text = r.text
	d.give(b, r, in)
}

// give sends an answer. What was written goes once the run has it.
func (d *pen) give(b *board, r *reply, in agentproto.FlowAct) {
	if r.busy {
		return
	}
	r.busy = true
	d.actThen(b, in, func(ok bool) {
		if r.busy = false; ok {
			r.own.text = ""
			r.write("", d.now)
		}
	})
}

// A message box of a chat.

// asksIn is the run that a message in a chat answers: the first of those the
// chat shows that ask something words can answer.
func (ctl *Controller) asksIn(tx locales.Messages, chatID string) *board {
	var runs []*agentchat.FlowEntry
	for _, e := range ctl.flows().Of(agentproto.FlowOwnerChat, chatID) {
		if e.State == agentproto.FlowWaiting && ctl.flows().Reachable(e) {
			runs = append(runs, e)
		}
	}
	sortFolds(runs)
	for _, e := range runs {
		if b := ctl.part(tx, e); b != nil && b.asks && b.takesWords() {
			return b
		}
	}
	return nil
}

// chatPlace names the lines over a message box among the places that show a
// question.
func chatPlace(pane string) string { return "chat:" + pane }

// FlowAsk says which question of a run the next message of a chat answers. It
// takes what stands in the message box, so that the question can say what
// sending it does.
func (ctl *Controller) FlowAsk(c *ui.Context, tx locales.Messages, pane, chatID, text string) (agentchat.FlowAsk, bool) {
	b := ctl.asksIn(tx, chatID)
	if b == nil {
		return agentchat.FlowAsk{}, false
	}
	d := &pen{ctl: ctl, tx: tx, now: ctl.now()}
	r := ctl.questionOf(b).reply(chatPlace(pane))
	changed := r.write(text, d.now)
	all := d.meanings(b, true)
	d.read(c, b, r, all)
	if changed {
		c.Invalidate() // the question was drawn before the words were known
	}
	_, known := d.means(b, r, all)
	return agentchat.FlowAsk{Run: b.key.run, Placeholder: d.sayHint(b), Go: r.sent && known}, true
}

// FlowReply is what a message does that is sent under a question.
func (ctl *Controller) FlowReply(tx locales.Messages, pane, run, text string) agentchat.FlowReply {
	e, ok := ctl.flows().Get(run)
	if !ok {
		return agentchat.FlowReply{ToChat: true}
	}
	b := ctl.part(tx, e)
	if b == nil || !b.asks {
		return agentchat.FlowReply{ToChat: true}
	}
	d := &pen{ctl: ctl, tx: tx, now: ctl.now()}
	r := ctl.questionOf(b).reply(chatPlace(pane))
	r.write(text, d.now)
	all := d.meanings(b, true)
	if len(all) == 0 || r.text == "" {
		return agentchat.FlowReply{ToChat: true}
	}
	m, ok := d.settle(b, r, all)
	switch {
	case !ok:
		return agentchat.FlowReply{}
	case m.chat:
		return agentchat.FlowReply{ToChat: true}
	}
	in := m.act
	in.Flow = run
	r.busy = true
	return agentchat.FlowReply{Act: &in, ServerID: e.ServerID}
}

// FlowReplied hears that the run has the answer of a message, or that it could
// not be given.
func (ctl *Controller) FlowReplied(run string, now agentproto.Flow, err error) {
	if a := ctl.asks[run]; a != nil {
		for _, r := range a.at {
			r.busy = false
		}
	}
	if e, ok := ctl.flows().Get(run); ok && err == nil && now.LastSeq > 0 {
		ctl.flows().Began(e.ServerID, now)
	}
}
