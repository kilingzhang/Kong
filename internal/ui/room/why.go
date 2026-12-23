package room

import (
	"strings"

	"kong/internal/agentproto"
)

// why is a reason in the hive's records as the person reads it. Kong's own
// reasons are in English there, for the members; anybody else's stay as they
// were said.
func (n names) why(text string) string {
	tx := n.tx
	kind, args := agentproto.ParseRoomWhy(text)
	switch kind {
	case agentproto.RoomWhyNobodyCould:
		return tx.RoomWhyNobodyCould()
	case agentproto.RoomWhyNobodyReviews:
		return tx.RoomWhyNobodyReviews()
	case agentproto.RoomWhyReviewStopped:
		return tx.RoomWhyReviewStoppedFmt(n.why(args[0]))
	case agentproto.RoomWhyNoCopy:
		return tx.RoomWhyNoCopyFmt(args[0])
	case agentproto.RoomWhyNoMerge:
		return tx.RoomWhyNoMergeFmt(tx.RoomTaskQuoteFmt(n.task(args[0])), args[1])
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
		return tx.RoomWhyCannotGoOnFmt(args[0], n.why(args[1]))
	case agentproto.RoomWhyComputerAway:
		return tx.RoomWhyComputerAwayFmt(args[0])
	case agentproto.RoomWhyNoQuota:
		// What the agent said about it is long and in its own words: its chat
		// has it.
		return tx.RoomWhyNoQuota()
	}
	return strings.TrimSpace(text)
}

// leadStuck says in a few words why somebody else hears the person instead of
// the lead.
func (v *view) leadStuck() string {
	lead, _ := v.lead()
	if why, _ := agentproto.ParseRoomWhy(lead.Stuck); why == agentproto.RoomWhyNoQuota {
		return v.tx.RoomLeadNoQuotaFmt(lead.Name)
	}
	return v.tx.RoomLeadStuckFmt(lead.Name)
}
