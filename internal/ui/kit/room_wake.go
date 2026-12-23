package kit

import (
	"strings"

	"kong/internal/agentproto"
	"kong/locales"
)

// MarkdownMarks drops the marks of code and emphasis from a line of markdown
// shown as plain text.
var MarkdownMarks = strings.NewReplacer("`", "", "**", "", "__", "")

// RoomWakeWords says who woke a room member and what for, in the person's
// words (docs/specs/hive.md 7.4). from is the person (agentproto.RoomAuthorPerson),
// a member's name, or agentproto.RoomWakeFromKong; who is how the chat names
// them. A detail it cannot read comes from Kong, with a general line.
func RoomWakeWords(tx locales.Messages, detail string) (from, who, text string) {
	note, ok := agentproto.ParseRoomWakeDetail(detail)
	if !ok {
		return agentproto.RoomWakeFromKong, "Kong", tx.RoomWakeOther()
	}
	said := MarkdownMarks.Replace(note.Text)
	switch note.From {
	case agentproto.RoomAuthorPerson:
		return note.From, tx.RoomYou(), said
	case agentproto.RoomWakeFromKong:
		return note.From, "Kong", roomWakeReason(tx, note.Text, note.Arg)
	}
	return note.From, note.From, said
}

func roomWakeReason(tx locales.Messages, reason, arg string) string {
	arg = strings.TrimSpace(arg)
	switch reason {
	case agentproto.RoomWakeOpenSplit:
		return tx.RoomWakeOpenSplit()
	case agentproto.RoomWakeOpenJoin:
		return tx.RoomWakeOpenJoin()
	case agentproto.RoomWakeOpenEach:
		return tx.RoomWakeOpenEach()
	case agentproto.RoomWakeToolsReady:
		return tx.RoomWakeToolsReady()
	case agentproto.RoomWakeTaskStopped:
		return tx.RoomWakeTaskStopped()
	case agentproto.RoomWakeCutOff:
		return tx.RoomWakeCutOff()
	case agentproto.RoomWakeReview:
		return tx.RoomWakeReview()
	case agentproto.RoomWakeReviewEach:
		return tx.RoomWakeReviewEach()
	case agentproto.RoomWakeReviewReminder:
		return tx.RoomWakeReviewReminder()
	case agentproto.RoomWakeStandStill:
		return tx.RoomWakeStandStill()
	case agentproto.RoomWakeRoomNews:
		return tx.RoomWakeRoomNews()
	case agentproto.RoomWakeFinished:
		return tx.RoomWakeFinished()
	}
	if arg == "" {
		return tx.RoomWakeOther()
	}
	switch reason {
	case agentproto.RoomWakeTaskGiven:
		return tx.RoomWakeTaskGivenFmt(arg)
	case agentproto.RoomWakeTaskFree:
		return tx.RoomWakeTaskFreeFmt(arg)
	case agentproto.RoomWakeTaskYours:
		return tx.RoomWakeTaskYoursFmt(arg)
	case agentproto.RoomWakeTaskHeld:
		return tx.RoomWakeTaskHeldFmt(arg)
	case agentproto.RoomWakeSplitNow:
		return tx.RoomWakeSplitNowFmt(arg)
	case agentproto.RoomWakeConflict:
		return tx.RoomWakeConflictFmt(arg)
	case agentproto.RoomWakeReviewTakeover:
		return tx.RoomWakeReviewTakeoverFmt(arg)
	case agentproto.RoomWakeFreshLook:
		return tx.RoomWakeFreshLookFmt(arg)
	}
	return tx.RoomWakeOther()
}
