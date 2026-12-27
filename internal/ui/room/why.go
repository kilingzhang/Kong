package room

import (
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// why is a reason in the hive's records as the person reads it. Kong's own
// reasons are in English there, for the members; anybody else's stay as they
// were said.
func (n names) why(text string) string { return kit.RoomWhy(n.tx, text, n.task) }

// leadStuck says in a few words why somebody else hears the person instead of
// the lead.
func (v *view) leadStuck() string {
	lead, _ := v.lead()
	if why, _ := agentproto.ParseRoomWhy(lead.Stuck); why == agentproto.RoomWhyNoQuota {
		return v.tx.RoomLeadNoQuotaFmt(lead.Name)
	}
	return v.tx.RoomLeadStuckFmt(lead.Name)
}
