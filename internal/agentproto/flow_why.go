package agentproto

import "strings"

// FlowWhy names a sentence Kong itself writes into a run of a Workflow: what
// it waits for, why it stands, what one of its facts came to. Agents read it
// in English, as the record has it; the app says it in the user's language.
type FlowWhy int

// The sentences, with their arguments in order.
const (
	FlowWhyOther FlowWhy = iota

	// Why a run stands or was ended, and why a node was passed over.
	FlowWhyNodeGone    // its node was taken out
	FlowWhyFolderGone  // the run's folder is gone: why
	FlowWhyCannotGoOn  // the rules refused Kong's step: why
	FlowWhyOuterPaused // the run it belongs to was paused
	FlowWhySpent       // the run reached its limit: tokens used, the limit
	FlowWhyOuterEnded  // the run it belongs to ended
	FlowWhySkipped     // the user skipped the node

	// What the user is asked before a node or a command begins.
	FlowWhyReaches  // a node that cannot be undone: its name
	FlowWhyCommand  // a command an agent put in: the command
	FlowWhyRunAgain // a command a restart cut off: the command
	FlowWhyScript   // a script an agent put in: the node, what it may use
	FlowWhyOwnKind  // a node of the user's own kind an agent put in: its name, what it may use
	FlowWhyLookAs   // a look an agent put in, with the user's sign-ins or apps: at what

	// What a session waits for.
	FlowWhyAway       // the computer of its project is out of reach
	FlowWhyComputer   // the computer its session is on is out of reach: its name
	FlowWhyLimit      // its agent reached its usage limit
	FlowWhyStopped    // its turn was stopped
	FlowWhyNoTurn     // its session could not start a turn: why
	FlowWhyNoSession  // no session could be started: why
	FlowWhyNoOther    // no other session could be started: why
	FlowWhyGone       // its session is gone, and no other could be started: why
	FlowWhyUnfinished // two sessions ended without finishing: what the last one said
	FlowWhyNoOver     // the folder could not be put back: why
	FlowWhyNoPlace    // its session could not go back to the run's folder: why

	// What the hive of a node waits for.
	FlowWhyNoHive       // no hive could be opened: why
	FlowWhyHiveBusy     // its work goes in once the folder is free
	FlowWhyHiveNotIn    // its work could not be brought in: why
	FlowWhyHiveConflict // its work conflicts with the run's folder: the files
	FlowWhyHiveEnded    // it was ended, and its branch conflicts: the branch, the files

	// What a node that works in a folder of its own waits for.
	FlowWhyNoCopy       // no folder could be made for it: why
	FlowWhyCopyBusy     // its work goes in once the run's folder is free
	FlowWhyCopyNotIn    // its work could not be brought in: why
	FlowWhyCopyConflict // its work still conflicts with the run's folder: the files

	// What a rule cannot be used for.
	FlowWhyNoWays   // a Branch without ways: its name
	FlowWhyRuleErr  // the rule could not be worked out: the node, why
	FlowWhyRuleWay  // the rule gave none of the ways: the node, what it gave
	FlowWhyRuleList // the rule gave no list: the node

	// What a fact came to.
	FlowWhyNoItems      // there are no items
	FlowWhyItemsDone    // every item is ticked: how many
	FlowWhyItemsOpen    // some are open: how many, of how many, which
	FlowWhyNoRequest    // no pull or merge request yet: the branch
	FlowWhyNoBranch     // the run has no branch of its own
	FlowWhyNoCodeHost   // the project is on no code host Kong knows
	FlowWhyMerged       // the request is merged: its name
	FlowWhyClosed       // closed without a merge: its name
	FlowWhyNotMerged    // not merged yet: its name
	FlowWhyApproved     // approved: its name
	FlowWhyChanges      // changes were requested: its name
	FlowWhyReview       // waits for a review: its name
	FlowWhyChecksGreen  // its checks are green: its name
	FlowWhyChecksFailed // its checks failed: its name
	FlowWhyChecksRun    // its checks still run: its name
	FlowWhyNoChecks     // it has no checks: its name
	FlowWhyMissing      // files that are not there: which
	FlowWhyTouched      // files that were not to be touched: which
	FlowWhyNoneChanged  // none of these changed: which

	// What happened, or why Kong cannot tell yet.
	FlowWhyDone       // a session finished: its name
	FlowWhyDidFail    // a session failed: its name
	FlowWhyIsWaiting  // a session waits for the user: its name
	FlowWhyOnline     // a computer is online: its name
	FlowWhyOffline    // a computer is offline: its name
	FlowWhyCalled     // a call came in
	FlowWhyPageNew    // a page or an app shows something new: its name
	FlowWhyPageGone   // something is gone from it: its name
	FlowWhyPageShows  // a page or an app shows it: its name
	FlowWhyNoSuchChat // no session is called that now: the name
	FlowWhyNoSuchHost // Kong knows no such computer: the name
	FlowWhyUnread     // a page or an app cannot be looked at: its name, why

	// What Kong finds and leaves.
	FlowWhyOnceMore  // the user wants the node done again
	FlowWhyWantsElse // the user wants it changed
	FlowWhyNotSo     // it cannot be done this way
	FlowWhyNotHeld   // it did not hold
	FlowWhyListEmpty // an Each with nothing to do
	FlowWhyAllDone   // runs inside a node that are done: how many, of how many
)

// flowWhys are the words of each sentence around its arguments.
var flowWhys = [...][]string{
	FlowWhyOther: nil,

	FlowWhyNodeGone:    {"The node the run stood at was taken out. Send the run to a node to let it go on."},
	FlowWhyFolderGone:  {"The run's folder is gone and Kong could not bring it back: ", ""},
	FlowWhyCannotGoOn:  {"Kong could not go on: ", ""},
	FlowWhyOuterPaused: {"The run it belongs to was paused."},
	FlowWhySpent:       {"It has used ", " tokens, and the user wants to be asked at ", "."},
	FlowWhyOuterEnded:  {"The run it belongs to ended."},
	FlowWhySkipped:     {"The user skipped it."},

	FlowWhyReaches:  {"", " reaches others or cannot be undone. Let it begin?"},
	FlowWhyCommand:  {"An agent put this command into the run. Kong runs it only with your yes: ", ""},
	FlowWhyRunAgain: {"Kong restarted while this command ran, and it must not run twice by itself. Run it again? ", ""},
	FlowWhyScript:   {"An agent put a script into ", ". Kong runs it only with your yes. ", ""},
	FlowWhyOwnKind:  {"An agent put ", ", a node of your own kind, into the run. Kong runs it only with your yes. ", ""},
	FlowWhyLookAs:   {"An agent wants this node to look at ", ", which uses the user's sign-ins or apps. Kong looks only with their yes."},

	FlowWhyAway:       {"The computer of its project is out of reach."},
	FlowWhyComputer:   {"", " is out of reach. The node goes on when it is back."},
	FlowWhyLimit:      {"Its agent reached its usage limit."},
	FlowWhyStopped:    {"Its turn was stopped. Write to its session to let it go on, or send the run elsewhere."},
	FlowWhyNoTurn:     {"Its session could not start a turn: ", ""},
	FlowWhyNoSession:  {"No session could be started for this node: ", ""},
	FlowWhyNoOther:    {"No other session could be started for this node: ", ""},
	FlowWhyGone:       {"Its session is gone, and no other could be started: ", ""},
	FlowWhyUnfinished: {"Two sessions ended their turns without finishing this node. The last one said: ", ""},
	FlowWhyNoOver:     {"The folder could not be put back to how it was when this node began: ", ""},
	FlowWhyNoPlace:    {"Its session could not go back to the run's folder: ", ""},

	FlowWhyNoHive:       {"No hive could be opened for this node: ", ""},
	FlowWhyHiveBusy:     {"The hive has finished. Its work goes into the run's folder once nobody is in a turn there."},
	FlowWhyHiveNotIn:    {"What its hive finished could not be brought into the run's folder: ", ""},
	FlowWhyHiveConflict: {"What its hive finished conflicts with the run's folder: ", ""},
	FlowWhyHiveEnded:    {"Its hive was ended, and its work on the branch ", " conflicts with the run's folder in ", "."},

	FlowWhyNoCopy:       {"No folder of its own could be made for this node: ", ""},
	FlowWhyCopyBusy:     {"The node has finished. Its work goes into the run's folder once nobody is in a turn there."},
	FlowWhyCopyNotIn:    {"What this node did could not be brought into the run's folder: ", ""},
	FlowWhyCopyConflict: {"What this node did still conflicts with the run's folder: ", ""},

	FlowWhyNoWays:   {"", " has no ways to pick from."},
	FlowWhyRuleErr:  {"The rule of ", " could not be worked out: ", ""},
	FlowWhyRuleWay:  {"The rule of ", " gave ", ", which is none of its ways."},
	FlowWhyRuleList: {"The rule of ", " gave no list."},

	FlowWhyNoItems:      {"There are no items."},
	FlowWhyItemsDone:    {"All ", " items are ticked."},
	FlowWhyItemsOpen:    {"", " of ", " items are still open:\n", ""},
	FlowWhyNoRequest:    {"The branch ", " has no pull or merge request yet."},
	FlowWhyNoBranch:     {"The run works on no branch of its own, so it has no request."},
	FlowWhyNoCodeHost:   {"Kong knows no GitHub or GitLab for this project."},
	FlowWhyMerged:       {"", " is merged."},
	FlowWhyClosed:       {"", " was closed without a merge."},
	FlowWhyNotMerged:    {"", " is not merged yet."},
	FlowWhyApproved:     {"", " is approved."},
	FlowWhyChanges:      {"", ": changes were requested."},
	FlowWhyReview:       {"", " waits for a review."},
	FlowWhyChecksGreen:  {"The checks of ", " are green."},
	FlowWhyChecksFailed: {"The checks of ", " failed."},
	FlowWhyChecksRun:    {"The checks of ", " still run."},
	FlowWhyNoChecks:     {"", " has no checks."},
	FlowWhyMissing:      {"Not there: ", ""},
	FlowWhyTouched:      {"Changed though it was not to be touched: ", ""},
	FlowWhyNoneChanged:  {"None of these changed: ", ""},

	FlowWhyDone:       {"The session ", " has finished."},
	FlowWhyDidFail:    {"The session ", " has failed."},
	FlowWhyIsWaiting:  {"The session ", " waits for the user."},
	FlowWhyOnline:     {"The computer ", " is online."},
	FlowWhyOffline:    {"The computer ", " is offline."},
	FlowWhyCalled:     {"A call came in."},
	FlowWhyPageNew:    {"", " shows something new."},
	FlowWhyPageGone:   {"", " no longer shows this."},
	FlowWhyPageShows:  {"", " shows it."},
	FlowWhyNoSuchChat: {"Kong sees no session called ", " now."},
	FlowWhyNoSuchHost: {"Kong knows no computer called ", "."},
	FlowWhyUnread:     {"", " could not be looked at: ", ""},

	FlowWhyOnceMore:  {"The user wants this done again."},
	FlowWhyWantsElse: {"The user wants it changed."},
	FlowWhyNotSo:     {"It cannot be done this way."},
	FlowWhyNotHeld:   {"It did not hold."},
	FlowWhyListEmpty: {"The list was empty."},
	FlowWhyAllDone:   {"", " of ", " done."},
}

// Text is the sentence as a record has it.
func (w FlowWhy) Text(args ...string) string { return aroundWords(flowWhys[w], args) }

// ParseFlowWhy finds which of Kong's sentences text is, and its arguments.
// One in anybody else's words is FlowWhyOther.
func ParseFlowWhy(text string) (FlowWhy, []string) {
	text = strings.TrimSpace(text)
	for w, words := range flowWhys {
		if args, ok := betweenWords(text, words); ok {
			return FlowWhy(w), args
		}
	}
	return FlowWhyOther, nil
}

// The words of what a script may use, as the user is asked for it.
const (
	flowMayNothing   = "It may use nothing but its own head."
	flowMay          = "It may use "
	flowMayCommands  = "these commands: "
	flowMayFiles     = "the files of the run's folder"
	flowMayAddresses = "these addresses: "
	flowMayTask      = "the task"
	flowMaySessions  = "sessions on "
	flowMayTell      = "messages to you"
	flowMayBetween   = "; "
	flowMayComma     = ", "
)

// FlowGranted is what the script of a node may use.
type FlowGranted struct {
	Name   string
	Grants FlowGrants
}

// Granted lists the nodes of a drawing whose scripts may use something, those
// inside other nodes too.
func (d FlowDrawing) Granted() []FlowGranted {
	var out []FlowGranted
	for _, n := range d.Nodes {
		if n.Off {
			continue
		}
		if n.Script != nil && n.Script.Grants.Any() {
			out = append(out, FlowGranted{n.Name, n.Script.Grants})
		}
		if n.Body != nil {
			out = append(out, n.Body.Granted()...)
		}
	}
	return out
}

// Words says in a sentence what a script may use.
func (g FlowGrants) Words() string {
	var parts []string
	list := func(words string, of []string) {
		if len(of) > 0 {
			parts = append(parts, words+strings.Join(of, flowMayComma))
		}
	}
	one := func(words string, on bool) {
		if on {
			parts = append(parts, words)
		}
	}
	list(flowMayCommands, g.Commands)
	one(flowMayFiles, g.Files)
	list(flowMayAddresses, g.Addresses)
	one(flowMayTask, g.Task)
	list(flowMaySessions, g.Sessions)
	one(flowMayTell, g.Tell)
	if len(parts) == 0 {
		return flowMayNothing
	}
	return flowMay + strings.Join(parts, flowMayBetween) + "."
}

// ParseFlowGrants reads the sentence of Words back. A command that has what
// stands between two grants in it gives no grants, and the sentence is shown
// as it is: nothing a script may use is ever left out.
func ParseFlowGrants(text string) (FlowGrants, bool) {
	var g FlowGrants
	if text == flowMayNothing {
		return g, true
	}
	rest, ok := strings.CutPrefix(text, flowMay)
	if rest, ok = strings.CutSuffix(rest, "."); !ok {
		return g, false
	}
	for part := range strings.SplitSeq(rest, flowMayBetween) {
		switch {
		case strings.HasPrefix(part, flowMayCommands):
			g.Commands = strings.Split(part[len(flowMayCommands):], flowMayComma)
		case part == flowMayFiles:
			g.Files = true
		case strings.HasPrefix(part, flowMayAddresses):
			g.Addresses = strings.Split(part[len(flowMayAddresses):], flowMayComma)
		case part == flowMayTask:
			g.Task = true
		case strings.HasPrefix(part, flowMaySessions):
			g.Sessions = strings.Split(part[len(flowMaySessions):], flowMayComma)
		case part == flowMayTell:
			g.Tell = true
		default:
			return FlowGrants{}, false
		}
	}
	return g, g.Words() == text
}
