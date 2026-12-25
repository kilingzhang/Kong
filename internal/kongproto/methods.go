package kongproto

import (
	"sort"
	"strings"
	"time"
)

// Lane groups requests by how urgently they must reach the other device.
// A higher lane is always sent first, and each lane has its own concurrency
// limit per link, so background work can never delay interactive work.
type Lane uint8

const (
	// LaneInteractive carries what a person is waiting on right now: sending a
	// message, approvals, starting or stopping a turn, input control.
	LaneInteractive Lane = iota + 1
	// LaneNormal carries lists, file info and previews, opening a session, and
	// every other look at a computer's state that somebody waits for.
	LaneNormal
	// LaneBackground carries checks, sync, presence and prefetch: what nobody
	// waits for.
	LaneBackground
	// LaneBulk carries large transfers. A bulk request has no budget while the
	// link is up.
	LaneBulk
	// LaneJob carries work that takes its time and little of the line: a
	// command, a Git push, a translation, an install. It has no budget while
	// the link is up either, and many run at once: a job that takes minutes
	// keeps no other request waiting.
	LaneJob
)

// ReplyStallTimeout is the least a reply that has started may go without a
// byte before it fails with `stalled`, in every lane and on every hop. A
// started reply is never cut off for taking long, only for stopping.
const ReplyStallTimeout = 15 * time.Second

// ReplyStallRoundTrips is how many round trips of its road a started reply
// may go without a byte beyond ReplyStallTimeout. A sender whose flight was
// lost waits twice, four times, eight times the round trip before sending
// again, so on a live road that loses a third of its packets a reply is
// silent for ten round trips and more at times (13 s at a 1 s round trip,
// on a link that had measured a clean road a moment before). A road that
// really died is ended by the link within 10 s, whatever this allows.
const ReplyStallRoundTrips = 16

// maxStallRoundTrip bounds the round trip ReplyStallAfter counts: a road
// slower than this is as good as dead, and the link says so.
const maxStallRoundTrip = 10 * time.Second

// ReplyStallAfter is how long a started reply may go without a byte on a
// road with round trip rtt (zero when not known) before it fails with
// `stalled`.
func ReplyStallAfter(rtt time.Duration) time.Duration {
	return ReplyStallTimeout + ReplyStallRoundTrips*min(max(rtt, 0), maxStallRoundTrip)
}

// LanePolicy is the per-link admission policy for one lane.
type LanePolicy struct {
	// Concurrent is the maximum number of requests in flight per link.
	Concurrent int
	// NewPerSecond limits how many requests may start per second per link,
	// counted over rateWindow; zero means no rate limit beyond Concurrent.
	NewPerSecond int
	// Deadline is the default budget of a request in this lane: the time
	// until its reply starts. Zero means none while the link is up.
	Deadline time.Duration
	// Priority is the stream send priority; higher is sent first.
	Priority int
}

var lanePolicies = map[Lane]LanePolicy{
	LaneInteractive: {Concurrent: 64, Deadline: 10 * time.Second, Priority: 3},
	LaneNormal:      {Concurrent: 32, Deadline: 15 * time.Second, Priority: 2},
	LaneBackground:  {Concurrent: 16, NewPerSecond: 2, Deadline: 60 * time.Second, Priority: 1},
	LaneBulk:        {Concurrent: 4, Priority: 0},
	LaneJob:         {Concurrent: 64, Priority: 2},
}

// Policy returns the admission policy of the lane.
func (l Lane) Policy() LanePolicy {
	if p, ok := lanePolicies[l]; ok {
		return p
	}
	return lanePolicies[LaneNormal]
}

// String returns the lane's wire name.
func (l Lane) String() string {
	switch l {
	case LaneInteractive:
		return "interactive"
	case LaneNormal:
		return "normal"
	case LaneBackground:
		return "background"
	case LaneBulk:
		return "bulk"
	case LaneJob:
		return "job"
	default:
		return "unknown"
	}
}

// ParseLane reads a lane's wire name.
func ParseLane(s string) (Lane, bool) {
	switch s {
	case "interactive":
		return LaneInteractive, true
	case "normal":
		return LaneNormal, true
	case "background":
		return LaneBackground, true
	case "bulk":
		return LaneBulk, true
	case "job":
		return LaneJob, true
	default:
		return 0, false
	}
}

// RestartRule is what happens to the retry of a request that an earlier run of
// the receiver may have carried out already.
type RestartRule uint8

const (
	// RunAgain carries it out: doing it twice does no harm, or the method
	// recognises the second time itself.
	RunAgain RestartRule = iota
	// RefuseRetry refuses it: nothing recognises a second run, such as that
	// of a command.
	RefuseRetry
)

// MethodSpec declares one RPC method.
type MethodSpec struct {
	Name string
	Lane Lane
	// Deadline overrides the lane's budget when non-zero.
	Deadline time.Duration
	// Idempotent methods may be retried once after the link was lost or the
	// receiver restarted, within the original deadline.
	Idempotent bool
	// AfterRestart is what a receiver that restarted since a request was
	// first sent does with its retry.
	AfterRestart RestartRule
	// Shared methods let identical in-flight calls to the same device share
	// one request and one answer.
	Shared bool
	// Order names what the method changes together with others: of the
	// requests one client sends to a device, those with the same Order run one
	// after another, as they were sent. They wait for no other request. It is
	// empty where the order makes no difference, such as for a look, for work
	// on different things, or where the caller waits for the answer anyway.
	Order string
	// Long methods hold their reply while something on the device takes the
	// time it needs: a system prompt that waits for the user, a command with a
	// limit of its own, or file data that arrives on a slow road. Their budget
	// may exceed the usual one-minute cap.
	Long bool
	// Quiet methods pass on the reply of a model, which may think for minutes
	// between two words. Its silence says nothing about the road, so a started
	// reply never counts as stalled; the link ends it when the road dies.
	Quiet bool
	// FileData methods carry the content of files, or what a command printed,
	// in their request or reply.
	FileData    bool
	Description string
}

// fileDataAtLane is how much file content, or how much of what a job returns,
// travels at its method's own lane: a small file is as quick to ask for as
// anything else in the lane.
const fileDataAtLane = 64 << 10

// DataLane is the lane whose send priority a request or reply of size bytes
// travels at. More content than fileDataAtLane goes at bulk priority,
// whatever lane the method was admitted in: a higher priority is always sent
// first, so on a slow road it would keep every smaller message waiting.
func (m MethodSpec) DataLane(size int64) Lane {
	if (m.FileData || m.Lane == LaneJob) && size > fileDataAtLane {
		return LaneBulk
	}
	return m.Lane
}

// Budget returns the method's budget: the time until its reply starts. It is
// the only budget a request gets; a caller's deadline does not shorten it.
// Zero means none while the link is up.
func (m MethodSpec) Budget() time.Duration {
	if m.Deadline > 0 {
		return m.Deadline
	}
	return m.Lane.Policy().Deadline
}

var methodIndex = func() map[string]MethodSpec {
	idx := make(map[string]MethodSpec, len(methodTable))
	for _, m := range methodTable {
		if _, dup := idx[m.Name]; dup {
			panic("kongproto: duplicate method " + m.Name)
		}
		if m.Lane == 0 {
			panic("kongproto: method without lane " + m.Name)
		}
		idx[m.Name] = m
	}
	return idx
}()

// LookupMethod returns the declaration of a method.
func LookupMethod(name string) (MethodSpec, bool) {
	m, ok := methodIndex[name]
	return m, ok
}

// Methods returns every declared method sorted by name.
func Methods() []MethodSpec {
	out := make([]MethodSpec, len(methodTable))
	copy(out, methodTable)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// methodReadVerbs are the last segments of methods that only look. "test"
// and "models" are not among them: a provider probe sends the saved API key
// to whatever address the call names.
var methodReadVerbs = map[string]bool{
	"list": true, "get": true, "status": true, "read": true, "search": true, "stat": true,
	"detail": true, "summary": true, "stats": true, "limits": true,
	"capabilities": true, "hosts": true, "displays": true, "windows": true, "apps": true,
	"doctor": true, "guide": true, "resources": true, "older_turns": true, "item_detail": true,
	"document": true, "tool_info": true, "read_resource": true, "wire_trace": true,
	"wire_trace_turn": true, "listening_ports": true, "git_branches": true, "git_info": true,
	"git_prs": true, "git_summary": true, "git_diff": true, "runtime_mode_limits": true,
	"discover": true, "screenshot": true, "state": true, "check_updates": true,
	"logs": true, "snapshot": true, "modes": true, "nodes": true, "usage": true,
}

// MethodChanges reports whether a method changes anything, judged by its
// last segment: a reading verb such as list, get, or status only looks.
// kong_api asks the user before an unrequested change by this rule, and the
// chat labels its steps by it.
func MethodChanges(method string) bool {
	verb := method[strings.LastIndexByte(method, '.')+1:]
	return !methodReadVerbs[verb]
}
