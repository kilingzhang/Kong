package agentchat

import "kong/internal/agentproto"

// SwarmBoardView tracks incrementally merged cursor-paged Swarm board state for one session.
type SwarmBoardView struct {
	SwarmID              string
	LastSeq              int64
	HasMore              bool
	Plan                 *agentproto.SwarmPlan
	Members              []agentproto.SwarmMemberStatus
	Messages             []agentproto.SwarmBoardMessage
	NeedsYouReason       string
	WaitingOnCoordinator []string
}
