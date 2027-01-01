package workflows

import (
	"regexp"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// say shows a text of a Workflow: in the app's language when Kong wrote it,
// as it is when somebody else did.
func say(tx locales.Messages, s string) string { return kit.FlowWord(tx, s) }

// leftWords are what a visit left. The runs inside an Each or a
// Workflow node leave Kong's own words, and so does what a node waited for:
// the user reads what happened and what it brought.
func leftWords(tx locales.Messages, n *node, v agentproto.FlowVisit) string {
	if n.Kind == agentproto.FlowNodeEach || n.Kind == agentproto.FlowNodeFlow {
		return kit.FlowWhy(tx, v.Text)
	}
	text := v.Text
	for _, f := range v.Facts {
		if f.Cond >= 0 && f.Cond < len(n.Holds) && f.OK && n.Holds[f.Cond].Kind == agentproto.FlowFactEvent {
			text = strings.Replace(text, agentproto.FlowHappened(n.Holds[f.Cond], f), strings.TrimSpace(kit.FlowWhy(tx, f.Output)+"\n"+f.Value), 1)
		}
	}
	return text
}

// kindName names a kind of node.
func kindName(tx locales.Messages, kind string) string {
	switch kind {
	case agentproto.FlowNodeStart:
		return tx.FlowKindStart()
	case agentproto.FlowNodeAgent:
		return tx.FlowKindAgent()
	case agentproto.FlowNodeCheck:
		return tx.FlowKindCheck()
	case agentproto.FlowNodeReview:
		return tx.FlowKindReview()
	case agentproto.FlowNodeAsk:
		return tx.FlowKindAsk()
	case agentproto.FlowNodeWait:
		return tx.FlowKindWait()
	case agentproto.FlowNodeBranch:
		return tx.FlowKindBranch()
	case agentproto.FlowNodeJoin:
		return tx.FlowKindJoin()
	case agentproto.FlowNodeEach:
		return tx.FlowKindEach()
	case agentproto.FlowNodeFlow:
		return tx.FlowKindFlow()
	case agentproto.FlowNodeScript:
		return tx.FlowKindScript()
	case agentproto.FlowNodeEnd:
		return tx.FlowKindEnd()
	}
	return kind
}

// kindIcon is the mark of a kind of node in the menu of kinds.
func kindIcon(kind string) kit.IconRef {
	switch kind {
	case agentproto.FlowNodeCheck:
		return kit.TerminalIcon
	case agentproto.FlowNodeReview:
		return eyeIcon
	case agentproto.FlowNodeAsk:
		return kit.PersonIcon
	case agentproto.FlowNodeBranch:
		return branchIcon
	case agentproto.FlowNodeScript:
		return codeIcon
	case agentproto.FlowNodeJoin:
		return joinIcon
	case agentproto.FlowNodeEnd:
		return doneIcon
	}
	return kit.MobileBotsIcon
}

// kindNote says in a few words what a kind of node does.
func kindNote(tx locales.Messages, kind string) string {
	switch kind {
	case agentproto.FlowNodeAgent:
		return tx.FlowKindNoteAgent()
	case agentproto.FlowNodeCheck:
		return tx.FlowKindNoteCheck()
	case agentproto.FlowNodeReview:
		return tx.FlowKindNoteReview()
	case agentproto.FlowNodeAsk:
		return tx.FlowKindNoteAsk()
	case agentproto.FlowNodeBranch:
		return tx.FlowKindNoteBranch()
	case agentproto.FlowNodeScript:
		return tx.FlowKindNoteScript()
	case agentproto.FlowNodeJoin:
		return tx.FlowKindNoteJoin()
	case agentproto.FlowNodeEnd:
		return tx.FlowKindNoteEnd()
	}
	return ""
}

// markWords says what does not add up, in the app's language. The computer
// that keeps the Workflow says it in English, for the agents.
func markWords(tx locales.Messages, m agentproto.FlowMark) string {
	switch m.Code {
	case agentproto.FlowMarkNoStart:
		return tx.FlowMarkNoStart()
	case agentproto.FlowMarkTwoStarts:
		return tx.FlowMarkTwoStarts()
	case agentproto.FlowMarkSameID:
		return tx.FlowMarkSameID()
	case agentproto.FlowMarkNoName:
		return tx.FlowMarkNoName()
	case agentproto.FlowMarkKind:
		return tx.FlowMarkKind()
	case agentproto.FlowMarkUnreached:
		return tx.FlowMarkUnreached()
	case agentproto.FlowMarkLoop:
		return tx.FlowMarkLoop()
	case agentproto.FlowMarkJoin:
		return tx.FlowMarkJoin()
	case agentproto.FlowMarkWire:
		return tx.FlowMarkWire()
	case agentproto.FlowMarkNoCondition:
		return tx.FlowMarkNoCondition()
	case agentproto.FlowMarkNoWork:
		return tx.FlowMarkNoWork()
	case agentproto.FlowMarkNoRule:
		return tx.FlowMarkNoRule()
	case agentproto.FlowMarkNoScript:
		return tx.FlowMarkNoScript()
	case agentproto.FlowMarkNoTemplate:
		return tx.FlowMarkNoTemplate()
	case agentproto.FlowMarkNoBody:
		return tx.FlowMarkNoBody()
	case agentproto.FlowMarkNoExits:
		return tx.FlowMarkNoExits()
	case agentproto.FlowMarkWays:
		return tx.FlowMarkWays()
	case agentproto.FlowMarkSame:
		return tx.FlowMarkSame()
	case agentproto.FlowMarkHive:
		return tx.FlowMarkHive()
	case agentproto.FlowMarkSense:
		return tx.FlowMarkSense()
	case agentproto.FlowMarkInside:
		return tx.FlowMarkInside()
	case agentproto.FlowMarkMeet:
		return tx.FlowMarkMeet()
	}
	return m.Text
}

// exitName names an exit of a node as its tag says it: why the work goes
// that way.
func exitName(tx locales.Messages, n agentproto.FlowNode, exit string) string {
	for _, e := range n.Exits {
		if e.ID == exit && e.Name != "" {
			return say(tx, e.Name)
		}
	}
	switch exit {
	case agentproto.FlowExitOK:
		if n.Kind == agentproto.FlowNodeAsk {
			return tx.FlowExitAgree()
		}
		return tx.FlowExitHolds()
	case agentproto.FlowExitStuck:
		return tx.FlowExitStuck()
	case agentproto.FlowExitNo:
		switch n.Kind {
		case agentproto.FlowNodeAsk:
			return tx.FlowExitChange()
		case agentproto.FlowNodeReview:
			return tx.FlowExitFindings()
		case agentproto.FlowNodeJoin:
			return tx.FlowExitOneFailed()
		}
		return tx.FlowExitFailed()
	}
	return exit
}

// commandMeans are the words that say what a command proves, where a condition
// has any beside the command itself.
func commandMeans(tx locales.Messages, c agentproto.FlowCondition) string {
	words := strings.TrimSpace(say(tx, c.Words))
	if c.Kind != agentproto.FlowFactCommand || words == strings.TrimSpace(c.Command) {
		return ""
	}
	return words
}

// bareCommand reports whether a condition is read as the command it is: it has
// no words that say what the command proves.
func bareCommand(tx locales.Messages, c agentproto.FlowCondition) bool {
	return c.Kind == agentproto.FlowFactCommand && commandMeans(tx, c) == ""
}

// condWords says a condition in a line.
func condWords(tx locales.Messages, c agentproto.FlowCondition) string {
	if means := commandMeans(tx, c); means != "" {
		return means
	}
	switch {
	case c.Kind == agentproto.FlowFactCommand && c.Command != "":
		return c.Command
	case c.Words != "":
		return say(tx, c.Words)
	case c.Rule != "":
		return c.Rule
	}
	switch c.Kind {
	case agentproto.FlowFactItems:
		return tx.FlowFactItemsDone()
	case agentproto.FlowFactRequest:
		switch c.Request {
		case agentproto.FlowRequestApproved:
			return tx.FlowFactApproved()
		case agentproto.FlowRequestMerged:
			return tx.FlowFactMerged()
		}
		return tx.FlowFactChecks()
	case agentproto.FlowFactFiles:
		return strings.Join(c.Files, ", ")
	case agentproto.FlowFactTime:
		return tx.FlowFactTime()
	case agentproto.FlowFactEvent:
		return senseWords(tx, c)
	}
	return c.Kind
}

// senseWords says what a condition waits for to happen, whatever words an
// agent wrote for it.
func senseWords(tx locales.Messages, c agentproto.FlowCondition) string {
	if c.Sense == nil {
		return ""
	}
	t := *c.Sense
	if sense, err := c.Listens(); err == nil {
		t = sense.BotTrigger
	}
	out := tx.FlowFactCall()
	if t.Type != agentproto.BotTriggerWebhook {
		out = kit.BotTriggerWhen(tx, t, "")
	}
	if c.Shows != "" {
		out += " · " + tx.FlowFactShows(c.Shows)
	}
	return out
}

// firstLine is the first line of a text that says something.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// plainLine is the first line of a text without the marks of its Markdown: a
// line on a card or in a list is read, not rendered.
func plainLine(s string) string {
	line := firstLine(agentproto.PlainDigestText(s))
	return line[len(lineMarks.FindString(line)):]
}

// lineMarks make a line a heading, a quote, or an item.
var lineMarks = regexp.MustCompile(`^(?:#{1,6}\s+|>\s*|[-*+]\s+(?:\[[ xX]\]\s+)?)+`)

// stageName names a task stage. The usual ones are translated; a project's
// own have the name the user gave them.
func stageName(tx locales.Messages, stage string) string {
	switch stage {
	case agentproto.IssueStagePlan:
		return tx.IssueStagePlan()
	case agentproto.IssueStageBuild:
		return tx.IssueStageBuild()
	case agentproto.IssueStageTest:
		return tx.IssueStageTest()
	case agentproto.IssueStageDeploy:
		return tx.IssueStageDeploy()
	}
	return stage
}
