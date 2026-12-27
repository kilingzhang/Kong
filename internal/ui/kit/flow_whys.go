package kit

import (
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/locales"
)

// flowWhys say the sentences Kong writes into a run of a Workflow in the
// app's language.
var flowWhys = map[agentproto.FlowWhy]func(tx locales.Messages, args []string) string{
	agentproto.FlowWhyNodeGone:    plainWhy(locales.Messages.FlowWhyNodeGone),
	agentproto.FlowWhyFolderGone:  whyOf(locales.Messages.FlowWhyFolderGone),
	agentproto.FlowWhyCannotGoOn:  whyOf(locales.Messages.FlowWhyCannotGoOn),
	agentproto.FlowWhyOuterPaused: plainWhy(locales.Messages.FlowWhyOuterPaused),
	agentproto.FlowWhyOuterEnded:  plainWhy(locales.Messages.FlowWhyOuterEnded),
	agentproto.FlowWhySpent: func(tx locales.Messages, args []string) string {
		return tx.FlowWhySpent(compactTokens(args[0]), compactTokens(args[1]))
	},
	agentproto.FlowWhySkipped: plainWhy(locales.Messages.FlowWhySkipped),

	agentproto.FlowWhyReaches:  whyOf(locales.Messages.FlowWhyReaches),
	agentproto.FlowWhyCommand:  whyOf(locales.Messages.FlowWhyCommand),
	agentproto.FlowWhyRunAgain: whyOf(locales.Messages.FlowWhyRunAgain),
	agentproto.FlowWhyScript:   whyOfTwo(locales.Messages.FlowWhyScript),
	agentproto.FlowWhyOwnKind:  whyOfTwo(locales.Messages.FlowWhyOwnKind),
	agentproto.FlowWhyLookAs:   whyOf(locales.Messages.FlowWhyLookAs),

	agentproto.FlowWhyAway:       plainWhy(locales.Messages.FlowWhyAway),
	agentproto.FlowWhyComputer:   whyOf(locales.Messages.FlowWhyComputer),
	agentproto.FlowWhyLimit:      plainWhy(locales.Messages.FlowWhyLimit),
	agentproto.FlowWhyStopped:    plainWhy(locales.Messages.FlowWhyStopped),
	agentproto.FlowWhyNoTurn:     whyOf(locales.Messages.FlowWhyNoTurn),
	agentproto.FlowWhyNoSession:  whyOf(locales.Messages.FlowWhyNoSession),
	agentproto.FlowWhyNoOther:    whyOf(locales.Messages.FlowWhyNoOther),
	agentproto.FlowWhyGone:       whyOf(locales.Messages.FlowWhyGone),
	agentproto.FlowWhyUnfinished: whyOf(locales.Messages.FlowWhyUnfinished),
	agentproto.FlowWhyNoOver:     whyOf(locales.Messages.FlowWhyNoOver),
	agentproto.FlowWhyNoPlace:    whyOf(locales.Messages.FlowWhyNoPlace),

	agentproto.FlowWhyNoCopy:       whyOf(locales.Messages.FlowWhyNoCopy),
	agentproto.FlowWhyCopyBusy:     plainWhy(locales.Messages.FlowWhyCopyBusy),
	agentproto.FlowWhyCopyNotIn:    whyOf(locales.Messages.FlowWhyCopyNotIn),
	agentproto.FlowWhyCopyConflict: whyOf(locales.Messages.FlowWhyCopyConflict),

	agentproto.FlowWhyNoHive:       whyOf(locales.Messages.FlowWhyNoHive),
	agentproto.FlowWhyHiveBusy:     plainWhy(locales.Messages.FlowWhyHiveBusy),
	agentproto.FlowWhyHiveNotIn:    whyOf(locales.Messages.FlowWhyHiveNotIn),
	agentproto.FlowWhyHiveConflict: whyOf(locales.Messages.FlowWhyHiveConflict),
	agentproto.FlowWhyHiveEnded:    whyOfTwo(locales.Messages.FlowWhyHiveEnded),

	agentproto.FlowWhyNoWays:   whyOf(locales.Messages.FlowWhyNoWays),
	agentproto.FlowWhyRuleErr:  whyOfTwo(locales.Messages.FlowWhyRuleErr),
	agentproto.FlowWhyRuleWay:  whyOfTwo(locales.Messages.FlowWhyRuleWay),
	agentproto.FlowWhyRuleList: whyOf(locales.Messages.FlowWhyRuleList),

	agentproto.FlowWhyNoItems:   plainWhy(locales.Messages.FlowWhyNoItems),
	agentproto.FlowWhyItemsDone: whyOf(locales.Messages.FlowWhyItemsDone),
	agentproto.FlowWhyItemsOpen: func(tx locales.Messages, args []string) string {
		return tx.FlowWhyItemsOpen(args[0], args[1], args[2])
	},
	agentproto.FlowWhyNoRequest:    whyOf(locales.Messages.FlowWhyNoRequest),
	agentproto.FlowWhyNoBranch:     plainWhy(locales.Messages.FlowWhyNoBranch),
	agentproto.FlowWhyNoCodeHost:   plainWhy(locales.Messages.FlowWhyNoCodeHost),
	agentproto.FlowWhyMerged:       whyOf(locales.Messages.FlowWhyMerged),
	agentproto.FlowWhyClosed:       whyOf(locales.Messages.FlowWhyClosed),
	agentproto.FlowWhyNotMerged:    whyOf(locales.Messages.FlowWhyNotMerged),
	agentproto.FlowWhyApproved:     whyOf(locales.Messages.FlowWhyApproved),
	agentproto.FlowWhyChanges:      whyOf(locales.Messages.FlowWhyChanges),
	agentproto.FlowWhyReview:       whyOf(locales.Messages.FlowWhyReview),
	agentproto.FlowWhyChecksGreen:  whyOf(locales.Messages.FlowWhyChecksGreen),
	agentproto.FlowWhyChecksFailed: whyOf(locales.Messages.FlowWhyChecksFailed),
	agentproto.FlowWhyChecksRun:    whyOf(locales.Messages.FlowWhyChecksRun),
	agentproto.FlowWhyNoChecks:     whyOf(locales.Messages.FlowWhyNoChecks),
	agentproto.FlowWhyMissing:      whyOf(locales.Messages.FlowWhyMissing),
	agentproto.FlowWhyTouched:      whyOf(locales.Messages.FlowWhyTouched),
	agentproto.FlowWhyNoneChanged:  whyOf(locales.Messages.FlowWhyNoneChanged),

	agentproto.FlowWhyDone:       whyOf(locales.Messages.FlowWhyDone),
	agentproto.FlowWhyDidFail:    whyOf(locales.Messages.FlowWhyDidFail),
	agentproto.FlowWhyIsWaiting:  whyOf(locales.Messages.FlowWhyIsWaiting),
	agentproto.FlowWhyOnline:     whyOf(locales.Messages.FlowWhyOnline),
	agentproto.FlowWhyOffline:    whyOf(locales.Messages.FlowWhyOffline),
	agentproto.FlowWhyCalled:     plainWhy(locales.Messages.FlowWhyCalled),
	agentproto.FlowWhyPageNew:    whyOf(locales.Messages.FlowWhyPageNew),
	agentproto.FlowWhyPageGone:   whyOf(locales.Messages.FlowWhyPageGone),
	agentproto.FlowWhyPageShows:  whyOf(locales.Messages.FlowWhyPageShows),
	agentproto.FlowWhyNoSuchChat: whyOf(locales.Messages.FlowWhyNoSuchChat),
	agentproto.FlowWhyNoSuchHost: whyOf(locales.Messages.FlowWhyNoSuchHost),
	agentproto.FlowWhyUnread:     whyOfTwo(locales.Messages.FlowWhyUnread),

	agentproto.FlowWhyOnceMore:  plainWhy(locales.Messages.FlowWhyOnceMore),
	agentproto.FlowWhyWantsElse: plainWhy(locales.Messages.FlowWhyWantsElse),
	agentproto.FlowWhyNotSo:     plainWhy(locales.Messages.FlowWhyNotSo),
	agentproto.FlowWhyNotHeld:   plainWhy(locales.Messages.FlowWhyNotHeld),
	agentproto.FlowWhyListEmpty: plainWhy(locales.Messages.FlowWhyListEmpty),
	agentproto.FlowWhyAllDone:   whyOfTwo(locales.Messages.FlowWhyAllDone),
}

func plainWhy(say func(locales.Messages) string) func(locales.Messages, []string) string {
	return func(tx locales.Messages, _ []string) string { return say(tx) }
}

func whyOf(say func(tx locales.Messages, arg string) string) func(locales.Messages, []string) string {
	return func(tx locales.Messages, args []string) string { return say(tx, flowArg(tx, args[0])) }
}

func whyOfTwo(say func(tx locales.Messages, one, two string) string) func(locales.Messages, []string) string {
	return func(tx locales.Messages, args []string) string {
		return say(tx, flowArg(tx, args[0]), flowArg(tx, args[1]))
	}
}

// flowArg is what stands in one of Kong's sentences: the name of a node that
// Kong gave it, what a script may use, or somebody's own words.
func flowArg(tx locales.Messages, arg string) string {
	if g, ok := agentproto.ParseFlowGrants(arg); ok {
		if list := FlowGrantList(tx, g); list != "" {
			return tx.FlowMay(list)
		}
		return tx.FlowMayNothing()
	}
	return FlowWord(tx, arg)
}

// FlowGrantList lists what a script may use, "" for nothing.
func FlowGrantList(tx locales.Messages, g agentproto.FlowGrants) string {
	var parts []string
	list := func(say func(string) string, of []string) {
		if len(of) > 0 {
			parts = append(parts, say(strings.Join(of, tx.FlowListComma())))
		}
	}
	one := func(say func() string, on bool) {
		if on {
			parts = append(parts, say())
		}
	}
	list(tx.FlowMayCommands, g.Commands)
	one(tx.FlowMayFiles, g.Files)
	list(tx.FlowMayAddresses, g.Addresses)
	one(tx.FlowMayTask, g.Task)
	list(tx.FlowMaySessions, g.Sessions)
	one(tx.FlowMayTell, g.Tell)
	return strings.Join(parts, tx.FlowListComma())
}

// FlowWhy shows a sentence of a run: why it stands, what a node waits for,
// what a fact came to. One Kong wrote is said in the app's language, and so
// is one of the hive that does the node; anybody else's stays as it is.
func FlowWhy(tx locales.Messages, s string) string {
	if kind, args := agentproto.ParseFlowWhy(s); kind != agentproto.FlowWhyOther {
		return flowWhys[kind](tx, args)
	}
	return RoomWhy(tx, FlowWord(tx, s), nil)
}

// RoomWhy shows a reason in the records of a hive. Kong's own are in English
// there, for the members, and said in the app's language here; anybody
// else's stay as they were said. task names a task by its ID, where one is
// known.
func RoomWhy(tx locales.Messages, text string, task func(id string) string) string {
	again := func(s string) string { return RoomWhy(tx, s, task) }
	kind, args := agentproto.ParseRoomWhy(text)
	switch kind {
	case agentproto.RoomWhyTaskWaits:
		return tx.RoomWhyTaskWaits(args[0], again(args[1]))
	case agentproto.RoomWhyAsks:
		return tx.RoomWhyAsks(args[0], args[1])
	case agentproto.RoomWhyAnswer:
		return tx.RoomWhyAnswer(args[0])
	case agentproto.RoomWhyPaused:
		return tx.RoomWhyPaused()
	case agentproto.RoomWhyRunPaused:
		return tx.RoomWhyRunPaused()
	case agentproto.RoomWhyNobodyCould:
		return tx.RoomWhyNobodyCould()
	case agentproto.RoomWhyNobodyReviews:
		return tx.RoomWhyNobodyReviews()
	case agentproto.RoomWhyReviewStopped:
		return tx.RoomWhyReviewStoppedFmt(again(args[0]))
	case agentproto.RoomWhyNoCopy:
		return tx.RoomWhyNoCopyFmt(args[0])
	case agentproto.RoomWhyNoMerge:
		name := args[0]
		if task != nil {
			name = task(name)
		}
		return tx.RoomWhyNoMergeFmt(tx.RoomTaskQuoteFmt(name), args[1])
	case agentproto.RoomWhyRounds:
		return tx.RoomWhyRoundsFmt(args[0])
	case agentproto.RoomWhyIdle:
		return tx.RoomWhyIdleFmt(args[0])
	case agentproto.RoomWhyYouStopped:
		return tx.RoomWhyYouStoppedFmt(args[0])
	case agentproto.RoomWhySessionGone:
		return tx.RoomWhySessionGone()
	case agentproto.RoomWhySessionGoneOf:
		return tx.RoomWhySessionGoneOfFmt(args[0])
	case agentproto.RoomWhyTurnFailed:
		return tx.RoomWhyTurnFailed()
	case agentproto.RoomWhyRemovedOf:
		return tx.RoomWhyRemovedFmt(args[0])
	case agentproto.RoomWhyCannotGoOn:
		return tx.RoomWhyCannotGoOnFmt(args[0], again(args[1]))
	case agentproto.RoomWhyComputerAway:
		return tx.RoomWhyComputerAwayFmt(args[0])
	case agentproto.RoomWhyNoQuota:
		// What the agent said about it is long and in its own words: its chat
		// has it.
		return tx.RoomWhyNoQuota()
	}
	return strings.TrimSpace(text)
}

// compactTokens shortens a number of tokens that was written out.
func compactTokens(digits string) string {
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return digits
	}
	return FormatCompactTokenCount(n)
}
