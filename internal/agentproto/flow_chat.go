package agentproto

import "strings"

// What ties a run and the chats of the app together (docs/specs/workflows.md 5):
// a chat a run was started from, and a chat that does one of its nodes.

// TurnItemSourceFlowWake identifies a turn a Workflow run woke: a node's
// session gets its work, is asked to go on, or hears that the run moved.
const TurnItemSourceFlowWake = "flow_wake"

// TurnItemSourceFlowStart marks a message of the user that started a run. No
// turn of the chat's agent has it, so it cannot be rolled back to.
const TurnItemSourceFlowStart = "flow_start"

// TurnItemSourceFlowAnswer marks a message of the user that answered a run.
const TurnItemSourceFlowAnswer = "flow_answer"

// IsFlowMessageSource reports a message of the user that went to a run and not
// to the chat's agent.
func IsFlowMessageSource(source string) bool {
	return source == TurnItemSourceFlowStart || source == TurnItemSourceFlowAnswer
}

// SchedulerModuleFlow keeps what Workflows add to the timeline of a chat:
// FlowEventMessage is a message of the user that started or answered a run. It
// stands in the chat beside the turns of its agent.
const (
	SchedulerModuleFlow = "flow"
	FlowEventMessage    = "flow_message"
)

// LineageKindFlowNode is a session Kong started to do a node of a run.
const LineageKindFlowNode = "flow_node"

// FlowSeat marks a session as the one that does a node of a run.
type FlowSeat struct {
	// Home is the device that keeps the run, empty for this one.
	Home string `json:"home,omitempty"`
	Flow string `json:"flow"`
	Node string `json:"node"`
	// Schedule is the scheduled task that started the run, if one did.
	Schedule string `json:"schedule,omitempty"`
	// Over says that a run on another computer needs the session no more. The
	// run of a session here is asked itself.
	Over bool `json:"over,omitempty"`
}

// Clone returns a copy of s.
func (s *FlowSeat) Clone() *FlowSeat {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// SessionFlowState is how a chat stands to runs of Workflows, as the computer
// that keeps it tells the apps.
type SessionFlowState struct {
	// FlowsWaiting is how many runs started in this chat ask the user.
	FlowsWaiting int `json:"flows_waiting,omitempty"`
	// FlowSteps is how far the run under way in this chat is, as in
	// FlowSummary.Steps.
	FlowSteps string `json:"flow_steps,omitempty"`
	// Doing is what the agent of a chat that does a node says it is doing.
	Doing string `json:"doing,omitempty"`
	// Talk says that the user says in this chat how a Workflow or a run is to
	// be.
	Talk FlowTalk `json:"flow_talk,omitzero"`
}

// FlowStepAt reads from the steps of a run (FlowSummary.Steps) at which of them
// it is, counted from one. It is 0 of 0 without steps.
func FlowStepAt(steps string) (at, of int) {
	if i := strings.IndexAny(steps, string([]rune{FlowStepNow, FlowStepAsks})); i >= 0 {
		return i + 1, len(steps)
	}
	return max(strings.Count(steps, string(rune(FlowStepDone))), min(1, len(steps))), len(steps)
}

// FlowOwner is what a run belongs to that is started in this chat: the chat,
// or the Bot whose chat or helper it is. A chat that is part of another one,
// that does a node of a run already, or whose Bot lives on another computer
// starts none. The task the chat works on goes along.
func (s Session) FlowOwner() (FlowOwner, bool) {
	var task IssueRef
	if s.Issue != nil {
		task = s.Issue.IssueRef
	}
	switch {
	case s.ID == "" || s.Schedulers.Flow != nil || s.Lineage.Kind == LineageKindFlowNode:
	case s.BotID != "":
		if s.BotHost == "" && (s.IsBotChat() || s.MayWorkOnIssue()) {
			return FlowOwner{Kind: FlowOwnerBot, ID: s.BotID, Title: s.Title, Task: task}, true
		}
	case s.MayWorkOnIssue():
		return FlowOwner{Kind: FlowOwnerChat, ID: s.ID, Title: s.Title, Task: task}, true
	}
	return FlowOwner{}, false
}
