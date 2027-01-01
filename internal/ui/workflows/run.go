package workflows

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// stateRest is the state of a node on the canvas of a Workflow, where nothing
// runs.
const stateRest = "rest"

// stateHeld is the state of a node that was working when its run was paused.
const stateHeld = "held"

// answer is one thing the user can say to a node that asks.
type answer struct {
	exit string
	// name is what a script calls an answer of its question.
	name string
	// first says the answer lets a node that reaches others begin.
	first bool
}

// answerMore stands on a node's face for the answers it has no room for: a
// press opens the node's panel, whose question has them all.
const answerMore = "\x00more"

// asked is the question the script of a node waits on, nil when the node
// asks nothing of its script's own.
func (b *board) asked(n *node) *agentproto.FlowWait {
	if b.run == nil || n.state != agentproto.FlowNodeAsking || n.visit == nil {
		return nil
	}
	if w := n.visit.Wait; w != nil && w.For == agentproto.FlowWaitUser && w.Step > 0 {
		return w
	}
	return nil
}

// askLine is the room a node's face gives the question of its script, over
// the answers.
func (b *board) askLine(n *node) float32 {
	if b.asked(n) != nil {
		return 20
	}
	return 0
}

// faceAnswers are the answers a node's face has room for.
func (b *board) faceAnswers(n *node) []answer {
	all := b.answers(n)
	if len(all) > 3 {
		return append(slices.Clone(all[:2]), answer{exit: answerMore})
	}
	return all
}

// answers are what the user can say to a node that asks now, the yes first.
// A node that is stuck asks nothing that a button answers.
func (b *board) answers(n *node) []answer {
	if b.run == nil || n.state != agentproto.FlowNodeAsking || n.visit == nil || n.visit.Wait == nil {
		return nil
	}
	switch n.visit.Wait.For {
	case agentproto.FlowWaitFirst:
		return []answer{{exit: agentproto.FlowExitOK, first: true}}
	case agentproto.FlowWaitUser:
		var out []answer
		if w := n.visit.Wait; w.Step > 0 {
			// A script asks, and its question names the answers.
			for _, a := range w.Answers {
				out = append(out, answer{exit: a.ID, name: a.Name})
			}
			return out
		}
		for _, exit := range agentproto.FlowExitsOf(n.FlowNode) {
			if exit != agentproto.FlowExitStuck && len(out) < 3 {
				out = append(out, answer{exit: exit})
			}
		}
		return out
	}
	return nil
}

// answerBoxes are the answers of an asking node, in the canvas's measure.
func (b *board) answerBoxes(n *node, count int) []ui.Rect {
	if count == 0 {
		return nil
	}
	each := (n.w - 12 - 6*float32(count-1)) / float32(count)
	out := make([]ui.Rect, count)
	for i := range out {
		out[i] = ui.Rect{X: n.x + 6 + float32(i)*(each+6), Y: n.y + headH + 4 + b.askLine(n), W: each, H: 30}
	}
	return out
}

// button is the answer of an asking node that a place of the canvas is on.
func (b *board) button(n *node, wx, wy float32) string {
	answers := b.faceAnswers(n)
	if n.h < headH+32 {
		return ""
	}
	for i, box := range b.answerBoxes(n, len(answers)) {
		if wx >= box.X && wx <= box.X+box.W && wy >= box.Y && wy <= box.Y+box.H {
			return answers[i].exit
		}
	}
	return ""
}

// answerWord is what the button of an answer says.
func (k *ink) answerWord(n *node, a answer) string {
	tx := k.d.tx
	switch {
	case a.first:
		return tx.FlowGoAhead()
	case a.exit == answerMore:
		return tx.FlowMore()
	case a.name != "":
		return a.name // the script's own word, never one of Kong's
	case k.b.asked(n) == nil:
		return exitName(tx, n.FlowNode, a.exit)
	case a.exit == agentproto.FlowExitOK:
		return tx.FlowAnswerYes()
	case a.exit == agentproto.FlowExitNo:
		return tx.FlowAnswerNo()
	}
	return a.exit
}

// buttons are the answers on a node that waits for the user.
func (k *ink) buttons(n *node, rect ui.Rect, z, a float32, answers []answer) {
	b, d, p := k.b, k.d, k.p
	size := kit.FontLabel * z
	if w := b.asked(n); w != nil {
		// What its script asks stands over the answers.
		small := kit.FontCaption * z
		k.text(rect.X+10*z, rect.Y+(headH+13)*z-small*.66, k.fit(plainLine(kit.FlowWhy(d.tx, w.Text)), small, kit.WeightRegular, "", rect.W-20*z), small, kit.WeightRegular, d.tones.Secondary.Alpha(a))
	}
	for i, box := range b.answerBoxes(n, len(answers)) {
		at := ui.Rect{X: rect.X + (box.X-n.x)*z, Y: rect.Y + (box.Y-n.y)*z, W: box.W * z, H: box.H * z}
		hot := b.ptr.node == n.ID && b.ptr.btn == answers[i].exit
		word := k.fit(k.answerWord(n, answers[i]), size, kit.WeightMedium, "", at.W-12*z)
		if i == 0 {
			fill := d.p.Text.Alpha(.92 * a)
			if hot {
				fill = d.p.Text.Alpha(.78 * a)
			}
			p.Fill(at, fill, 10*z)
			k.centred(at.X+at.W/2, at.Y+at.H/2-size*.66, word, size, kit.WeightMedium, d.p.SurfaceRaised.Alpha(a))
			continue
		}
		fill := d.p.Text.Alpha(.06 * a)
		if hot {
			fill = d.p.Text.Alpha(.11 * a)
		}
		p.Fill(at, fill, 10*z)
		k.centred(at.X+at.W/2, at.Y+at.H/2-size*.66, word, size, kit.WeightMedium, d.p.Text.Alpha(a))
	}
}

// cameIn reports whether a way into a place where ways meet has brought
// something that still counts.
func (b *board) cameIn(n *node, in agentproto.FlowWire) bool {
	if b.run == nil {
		return false
	}
	if n.state == agentproto.FlowNodeDone {
		return true
	}
	from := map[string]string{}
	for _, v := range b.run.Visits {
		from[v.ID] = v.Node
	}
	return slices.ContainsFunc(b.run.Visits, func(v agentproto.FlowVisit) bool {
		return v.Node == n.ID && !v.Off && v.LeftMs == 0 && from[v.From] == in.From
	})
}

// strip is the lower part of a node's face: what it does, what it is doing,
// or what came of it.
func (k *ink) strip(n *node, rect, strip ui.Rect, z float32, state string, near, dim float32) {
	b, d, p := k.b, k.d, k.p
	if answers := b.faceAnswers(n); len(answers) > 0 {
		k.buttons(n, rect, z, near, answers)
		return
	}
	tint := d.p.Text.Alpha(.042 * near)
	switch state {
	case agentproto.FlowNodeRunning:
		tint = d.st.Running.Alpha(.085 * near)
	case agentproto.FlowNodeFailed, agentproto.FlowNodeAsking:
		tint = k.amber.Alpha(.12 * near)
	}
	p.Fill(strip, tint, 10*z)
	p.Clip(strip, 10*z, func() {
		if state == agentproto.FlowNodeRunning && n.Kind == agentproto.FlowNodeCheck && len(n.Holds) > 0 {
			k.rows(n, strip, z, near)
			return
		}
		k.stripLine(n, strip, z, state, near, dim)
	})
}

// stripLine writes the one line of a strip, with its mark.
func (k *ink) stripLine(n *node, strip ui.Rect, z float32, state string, near, dim float32) {
	b, d := k.b, k.d
	size := kit.FontCaption * z
	left, room := strip.X+10*z, strip.W-20*z
	top := strip.Y + 13*z - size*.66
	cy := strip.Y + 13*z
	write := func(word string, col style.Color, font string) {
		k.textf(left, top, k.fit(word, size, kit.WeightRegular, font, room), size, kit.WeightRegular, col, font)
	}
	marked := func() { left, room = left+15*z, room-15*z }
	switch state {
	case agentproto.FlowNodeRunning:
		w := k.text(left, top, k.fit(b.working(d, n), size, kit.WeightRegular, "", room-9*z), size, kit.WeightRegular, d.p.Text.Alpha(near))
		if !d.still {
			on := .35 + .45*k.beat()
			k.p.Fill(ui.Rect{X: left + w + 3*z, Y: cy - 6*z, W: 5.5 * z, H: 12 * z}, d.st.Running.Alpha(on*near), 1.5*z)
		}
	case agentproto.FlowNodeAsking, agentproto.FlowNodeIdle:
		k.icon(clockIcon, left+4.5*z, cy, 11*z, d.tones.Secondary.Alpha(near))
		marked()
		write(b.waitWords(n, d), d.tones.Secondary.Alpha(near), "")
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept, agentproto.FlowNodeFailed, agentproto.FlowNodeStale:
		col := d.tones.Secondary
		switch {
		case state == agentproto.FlowNodeStale:
			col = d.tones.Tertiary
			k.tick(left+4.5*z, cy, 4*z, 1.6*z, d.tones.Tertiary.Alpha(near))
		case state == agentproto.FlowNodeFailed:
			col = k.amber.Mix(d.p.Text, .45)
			k.icon(backIcon, left+4.5*z, cy, 11*z, k.amber.Mix(d.p.Text, .2).Alpha(near))
		case n.visit != nil && n.visit.Passed:
			// The user let it through: their own mark stands for it.
			k.user(left+5*z, cy, 6.6*z, near)
		default:
			k.tick(left+4.5*z, cy, 4*z, 1.6*z, d.p.Success.Alpha(near))
		}
		marked()
		write(b.result(n, d), col.Alpha(near), "")
	case stateHeld:
		k.icon(pauseIcon, left+4.5*z, cy, 11*z, d.tones.Secondary.Alpha(near))
		marked()
		write(d.tx.FlowRunPaused(), d.tones.Secondary.Alpha(near), "")
	case agentproto.FlowNodePassed:
		write(d.tx.FlowSkippedHere(), d.tones.Tertiary.Alpha(near), "")
	case agentproto.FlowNodeOff:
		if b.run == nil {
			// On a Workflow it still says what it would do.
			k.told(n, strip, z, near*dim)
			break
		}
		write(d.tx.FlowLeftOut(), d.tones.Tertiary.Alpha(near), "")
	default:
		k.told(n, strip, z, near*dim)
	}
}

// told writes what a node is told to do. Looked at closely, a check lists
// every one of its conditions.
func (k *ink) told(n *node, strip ui.Rect, z, a float32) {
	b, d := k.b, k.d
	size := kit.FontCaption * z
	left, room := strip.X+10*z, strip.W-20*z
	if strip.H > 30*z && n.Kind == agentproto.FlowNodeCheck {
		for i, c := range n.Holds {
			font := ""
			if bareCommand(d.tx, c) {
				font = k.mono
			}
			k.textf(left, strip.Y+(13+float32(i)*18)*z-size*.66, k.fit(condWords(d.tx, c), size, kit.WeightRegular, font, room), size, kit.WeightRegular, d.tones.Secondary.Alpha(a), font)
		}
		return
	}
	line, mono := b.does(n, d)
	font := ""
	if mono {
		font = k.mono
	}
	if more := len(n.Holds); more > 1 && (n.Kind == agentproto.FlowNodeCheck || n.Kind == agentproto.FlowNodeWait) {
		word := d.tx.FlowMoreConditions(more)
		small := kit.FontMicro * z
		mw := k.width(word, small, kit.WeightMedium)
		k.text(strip.X+strip.W-10*z-mw, strip.Y+13*z-small*.66, word, small, kit.WeightMedium, d.tones.Tertiary.Alpha(a))
		room -= mw + 8*z
	}
	k.textf(left, strip.Y+13*z-size*.66, k.fit(line, size, kit.WeightRegular, font, room), size, kit.WeightRegular, d.tones.Secondary.Alpha(a), font)
}

// rows are a check's conditions while it works them off: each with its mark.
func (k *ink) rows(n *node, strip ui.Rect, z, a float32) {
	d := k.d
	size, small := kit.FontCaption*z, kit.FontMicro*z
	facts := map[int]agentproto.FlowFact{}
	if n.visit != nil {
		for _, f := range n.visit.Facts {
			facts[f.Cond] = f
		}
	}
	working := true // the first one without an outcome is the one that runs
	for i, c := range n.Holds {
		cy := strip.Y + (6+float32(i)*22+11)*z
		mx := strip.X + 15*z
		f, known := facts[i]
		word, col := "", d.p.Text
		switch {
		case known && !f.Pending && f.OK:
			k.tick(mx, cy, 4*z, 1.6*z, d.p.Success.Alpha(a))
			if f.DurationMs > 0 {
				word = d.took(f.DurationMs)
			}
		case known && !f.Pending:
			k.cross(mx, cy, 3.4*z, 1.7*z, d.p.Danger.Alpha(a))
			word = d.tx.FlowFactFailed()
		case working:
			k.spinner(mx, cy, 4.4*z, 1.5*z, d.st.Running.Alpha(a))
			working = false
		default:
			k.ring(mx, cy, 3.2*z, 1.2*z, d.p.Text.Alpha(.3*a))
			col = d.tones.Secondary
		}
		ww := float32(0)
		if word != "" {
			ww = k.width(word, small, kit.WeightMedium)
			tone := d.tones.Tertiary
			if known && !f.OK {
				tone = d.p.Danger
			}
			k.text(strip.X+strip.W-10*z-ww, cy-small*.66, word, small, kit.WeightMedium, tone.Alpha(a))
			ww += 8 * z
		}
		font := ""
		if bareCommand(d.tx, c) {
			font = k.mono
		}
		k.textf(strip.X+27*z, cy-size*.66, k.fit(condWords(d.tx, c), size, kit.WeightRegular, font, strip.W-37*z-ww), size, kit.WeightRegular, col.Alpha(a), font)
	}
}

// waitWords says in a few words what a node waits for.
func (b *board) waitWords(n *node, d *pen) string {
	if n.visit == nil || n.visit.Wait == nil {
		if n.Kind == agentproto.FlowNodeJoin {
			return d.tx.FlowWaitOthers()
		}
		return d.tx.FlowWaiting()
	}
	switch n.visit.Wait.For {
	case agentproto.FlowWaitLimit:
		return d.tx.FlowWaitLimit()
	case agentproto.FlowWaitAway:
		if ref, _ := b.awayAt(n); ref != "" {
			dev, _ := d.ctl.host.Computer(ref)
			return d.tx.FlowHomeAway(dev.Label)
		}
		return d.tx.FlowWaitAway()
	case agentproto.FlowWaitFact:
		// Why it cannot be told now, or what is waited for.
		if s := say(d.tx, n.visit.Wait.Text); s != "" {
			return plainLine(kit.FlowWhy(d.tx, s))
		}
		for _, f := range n.visit.Facts {
			if f.Pending && f.Cond >= 0 && f.Cond < len(n.Holds) {
				return condWords(d.tx, n.Holds[f.Cond])
			}
		}
		return d.tx.FlowWaitFact()
	case agentproto.FlowWaitStuck:
		return d.tx.FlowWaitStuck()
	case agentproto.FlowWaitHive:
		return d.tx.FlowWaitHive()
	case agentproto.FlowWaitFolder:
		if n.visit.Wait.UntilMs == 0 {
			return d.tx.FlowWaitStuck()
		}
		return d.tx.FlowWaitFolder()
	}
	return d.tx.FlowWaitYou()
}

// result is the one line a node leaves when it is through.
func (b *board) result(n *node, d *pen) string {
	v, tx := n.visit, d.tx
	if v == nil {
		return tx.FlowResultDone()
	}
	switch {
	case v.Passed:
		return tx.FlowResultPassed()
	case n.state == agentproto.FlowNodeFailed || agentproto.FlowExitFails(v.Exit):
		for _, f := range v.Findings {
			if !f.Remark && f.Text != "" {
				line := plainLine(b.finding(tx, f, true))
				if len(v.Findings) > 1 {
					return tx.FlowResultFindings(line, len(v.Findings)-1)
				}
				return line
			}
		}
		if line := plainLine(leftWords(tx, n, *v)); line != "" {
			return line
		}
		return tx.FlowResultSentBack()
	case n.Kind == agentproto.FlowNodeAsk:
		return tx.FlowResultAnswered(exitName(tx, n.FlowNode, v.Exit))
	case n.Kind == agentproto.FlowNodeCheck && len(n.Holds) > 0:
		return tx.FlowResultHolds(len(n.Holds))
	}
	if line := plainLine(leftWords(tx, n, *v)); line != "" {
		return line
	}
	return tx.FlowResultDone()
}

// finding says a finding in the reader's language where Kong wrote it: a
// condition that does not hold. What an agent or the user found is theirs.
// short names only the condition, for a place that already says it failed.
func (b *board) finding(tx locales.Messages, f agentproto.FlowFinding, short bool) string {
	if !f.Fact {
		return kit.FlowWhy(tx, f.Text)
	}
	judge := b.node(f.Node)
	if judge == nil || f.Cond < 0 || f.Cond >= len(judge.Holds) {
		return tx.FlowFindingCond()
	}
	c := judge.Holds[f.Cond]
	switch {
	case short:
		return condWords(tx, c)
	case bareCommand(tx, c):
		return tx.FlowFindingCommand(c.Command)
	}
	return tx.FlowFindingWords(condWords(tx, c))
}

// tool is something that can be done to a node of a run.
type tool struct {
	icon kit.IconRef
	do   string
}

// What the bar over a node offers beside what a run knows by hand: the
// session of the node, and on a Workflow switching the node off or on and
// taking it out.
const (
	toolOpen   = "open"
	toolSwitch = "switch"
	toolDelete = "delete"
)

// tools are what can be done to a node now: a judge that said no can be run
// again or counted as passed; the run can be sent back to a node it has
// passed; the node it stands at can be skipped, and given to another computer
// while it waits for one out of reach; its session can be opened.
func (b *board) tools(n *node) []tool {
	if b.run == nil {
		switch {
		case !b.ed.can || n.Kind == agentproto.FlowNodeStart:
			return nil
		case n.Kind == agentproto.FlowNodeEnd || n.Kind == agentproto.FlowNodeJoin:
			return []tool{{trashIcon, toolDelete}}
		}
		return []tool{{powerIcon, toolSwitch}, {trashIcon, toolDelete}}
	}
	if n.Kind == agentproto.FlowNodeStart || n.Kind == agentproto.FlowNodeEnd || n.Kind == agentproto.FlowNodeJoin {
		return nil
	}
	var out []tool
	v := n.visit
	active := n.state == agentproto.FlowNodeRunning || n.state == agentproto.FlowNodeAsking || n.state == agentproto.FlowNodeIdle
	over := b.run.State == agentproto.FlowOver
	if v != nil && !active && !over && agentproto.FlowExitFails(v.Exit) && !v.Passed && n.state == agentproto.FlowNodeFailed {
		out = append(out, tool{againIcon, agentproto.FlowDoAgain})
		if slices.Contains(agentproto.FlowExitsOf(n.FlowNode), agentproto.FlowExitOK) {
			out = append(out, tool{doneIcon, agentproto.FlowDoPass})
		}
	}
	if v != nil && !active {
		out = append(out, tool{backIcon, agentproto.FlowDoBack})
	}
	if _, waits := b.awayAt(n); waits && !over {
		out = append(out, tool{kit.WSDeviceIcon, agentproto.FlowDoGive})
	}
	if active && !over {
		out = append(out, tool{skipIcon, agentproto.FlowDoSkip})
	}
	if v != nil && v.Session != nil {
		out = append(out, tool{chatIcon, toolOpen})
	}
	return out
}

// toolWord names an action of the bar over a node.
func (d *pen) toolWord(n *node, do string) string {
	switch do {
	case toolSwitch:
		if n.Off {
			return d.tx.FlowEditOn()
		}
		return d.tx.FlowEditOff()
	case toolDelete:
		return d.tx.FlowEditDelete()
	case agentproto.FlowDoAgain:
		return d.tx.FlowDoAgain()
	case agentproto.FlowDoPass:
		return d.tx.FlowDoPass()
	case agentproto.FlowDoBack:
		return d.tx.FlowDoBack()
	case agentproto.FlowDoSkip:
		return d.tx.FlowDoSkip()
	case agentproto.FlowDoGive:
		return d.tx.FlowDoGive()
	}
	return d.openWord(n.visit)
}

// doing is what the agent of a node says it is doing, "" where nobody said.
func (b *board) doing(d *pen, n *node) string {
	if b.entry == nil || n.visit == nil || n.visit.Session == nil || b.state(n) != agentproto.FlowNodeRunning {
		return ""
	}
	return d.ctl.host.Doing(b.entry.ServerID, *n.visit.Session)
}

// working is the line of a node that works: what its agent says it is doing,
// or only that it works.
func (b *board) working(d *pen, n *node) string {
	return cmp.Or(b.doing(d, n), d.tx.FlowWorking())
}

// lineWords adds to where a run stands what the agent there is doing.
func (b *board) lineWords(d *pen, at string) string {
	for _, n := range b.nodes {
		if len(b.entry.At) > 0 && n.Name == b.entry.At[0] {
			if does := b.doing(d, n); does != "" {
				return at + " · " + does
			}
		}
	}
	return at
}

// openWord is the button that leads to who does a visit: its session, or the
// hive that lives in the session of the one that leads it.
func (d *pen) openWord(v *agentproto.FlowVisit) string {
	if v != nil && v.Hive != "" {
		return d.tx.FlowOpenHive()
	}
	return d.tx.FlowOpenSession()
}

// runBar is the bar over the node under the pointer while a run is followed:
// what can be done to that node now, in words.
func (k *ink) runBar() {
	b, d, p := k.b, k.d, k.p
	n := b.node(b.bar)
	if n == nil || n.bar < .02 || b.card != nil || b.drag.moved {
		return
	}
	acts := b.tools(n)
	if len(acts) == 0 {
		return
	}
	a, u := n.bar, max(.86, min(k.kz, 1.15))
	size := kit.FontLabel * u
	widths := make([]float32, len(acts))
	bw := 8 * u
	for i, t := range acts {
		widths[i] = k.width(d.toolWord(n, t.do), size, kit.WeightMedium) + 38*u
		bw += widths[i]
	}
	bh := 36 * u
	left, top := k.x(n.x+n.w)-bw, k.y(n.y)-bh-14*k.kz+(1-a)*5*u-1.2*n.hot*k.kz
	if b.leavesUp(n) {
		left = k.x(n.x) // its top right carries an exit: the bar keeps off it
	}
	left = max(k.r.X+6, min(left, k.r.X+k.r.W-bw-6))
	box := ui.Rect{X: left, Y: top, W: bw, H: bh}
	// Where another node stands right above, or the canvas ends, the bar goes
	// under the node.
	under := box.Y < k.r.Y+4
	for _, m := range b.nodes {
		mx, my := k.x(m.x), k.y(m.y)
		if m != n && box.X < mx+m.w*k.z && box.X+box.W > mx && box.Y < my+m.h*k.z && box.Y+box.H > my {
			under = true
		}
	}
	if under {
		top = k.y(n.y+n.h) + 16*k.kz - (1-a)*5*u
		box.Y = top
	}
	p.Shadow(box, 12*u, 0, 5*u, 16*u, 0, style.RGBA(15, 18, 30, .15*a))
	p.Fill(box, d.p.SurfaceRaised.Alpha(a), 12*u)
	p.Border(box, d.p.Text.Alpha(.12*a), .75, 12*u)
	cx := left + 4*u
	for i, t := range acts {
		cell := ui.Rect{X: cx, Y: top + 4*u, W: widths[i], H: bh - 8*u}
		tint := d.tones.Secondary
		switch t.do {
		case agentproto.FlowDoAgain:
			tint = d.st.Running
		case agentproto.FlowDoPass:
			tint = d.p.Success
		case agentproto.FlowDoBack:
			tint = k.amber.Mix(d.p.Text, .2)
		case toolDelete:
			tint = d.p.Danger
		}
		if b.ptr.tool == i {
			p.Fill(cell, tint.Alpha(.13*a), 9*u)
		}
		k.icon(t.icon, cell.X+16*u, cell.Y+cell.H/2, 14*u, tint.Alpha(a))
		k.text(cell.X+28*u, cell.Y+cell.H/2-size*.66, d.toolWord(n, t.do), size, kit.WeightMedium, d.p.Text.Alpha(a))
		k.spot(fmt.Sprintf("tool:%d", i), cell)
		cx += widths[i]
	}
	// The pointer may cross from the node to the bar without losing it.
	if under {
		k.spot("bar", ui.Rect{X: left - 8, Y: k.y(n.y+n.h) - 4, W: bw + 16, H: bh + 16*k.kz + 12})
		return
	}
	k.spot("bar", ui.Rect{X: left - 8, Y: top - 6, W: bw + 16, H: bh + 14*k.kz + 14})
}
