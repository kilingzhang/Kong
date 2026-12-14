package agentchat

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// StartTurnRequest describes the UI's intent to begin an agent turn on a session.
type StartTurnRequest struct {
	SessionID       string                       `json:"session_id"`
	Prompt          string                       `json:"prompt"`
	ClientMessageID string                       `json:"client_message_id,omitempty"`
	Engine          string                       `json:"engine,omitempty"`
	Model           string                       `json:"model,omitempty"`
	ReasoningEffort string                       `json:"reasoning_effort,omitempty"`
	RuntimeMode     string                       `json:"runtime_mode,omitempty"`
	ServiceTier     string                       `json:"service_tier,omitempty"`
	ContextWindow   string                       `json:"context_window,omitempty"`
	AlwaysThinking  *bool                        `json:"always_thinking,omitempty"`
	Ultracode       bool                         `json:"ultracode,omitempty"`
	ProfileOverride *agentproto.ExecutionProfile `json:"profile_override,omitempty"`
	Handoff         *agentproto.HandoffBundle    `json:"handoff,omitempty"`
	Attachments     []string                     `json:"attachments,omitempty"`
	Media           []agentproto.MediaInput      `json:"media,omitempty"`
	Skills          []agentproto.SkillInput      `json:"skills,omitempty"`
	Mentions        []agentproto.MentionInput    `json:"mentions,omitempty"`
	ExtraContext    string                       `json:"extra_context,omitempty"`
	SkipTranslation bool                         `json:"skip_translation,omitempty"`
}

// StartTurnResult reports the updated session and assigned turn ID returned by the backend.
type StartTurnResult struct {
	Session     agentproto.Session      `json:"session"`
	TurnID      string                  `json:"turn_id"`
	Queued      *agentproto.QueuedTurn  `json:"queued,omitempty"`
	QueuedTurns []agentproto.QueuedTurn `json:"queued_turns,omitempty"`
	Dispatched  bool                    `json:"dispatched,omitempty"`
	// Replayed reports that the server answered from an earlier request with
	// the same client message id: the message is already on the server.
	Replayed bool `json:"replayed,omitempty"`
}

// AttachRequest configures an attach/hydrate RPC against a conversation session.
type AttachRequest struct {
	SessionID   string                            `json:"session_id"`
	Hydrate     bool                              `json:"hydrate"`
	AfterSeq    uint64                            `json:"after_seq,omitempty"`
	HasAfterSeq bool                              `json:"-"`
	BatchReplay bool                              `json:"batch_replay,omitempty"`
	KnownTurns  []agentproto.KnownTurnFingerprint `json:"known_turns,omitempty"`
}

// SteerTurnResult reports the updated session, active turn ID, and steer acceptance flag.
type SteerTurnResult struct {
	Session agentproto.Session `json:"session"`
	TurnID  string             `json:"turn_id"`
	Steered *bool              `json:"steered,omitempty"`
}

// Port defines the narrow conversational command boundary between Kong's UI layer
// and any session backend (real gateway RPCs or in-memory test harnesses).
type Port interface {
	AttachSession(ctx context.Context, serverID string, req AttachRequest) (agentproto.HydrateResult, uint64, error)
	StartTurn(ctx context.Context, serverID string, req StartTurnRequest) (StartTurnResult, uint64, error)
	EnqueueOrSteerTurn(ctx context.Context, serverID string, req agentproto.StartTurnOptions) (agentproto.EnqueueTurnResult, uint64, error)
	SteerTurn(ctx context.Context, serverID string, req agentproto.StartTurnOptions) (SteerTurnResult, uint64, error)
	InterruptTurn(ctx context.Context, serverID, sessionID string) error
	ForceStopSession(ctx context.Context, serverID, sessionID string) error
	ExtendTurnStall(ctx context.Context, serverID, sessionID string, duration time.Duration) error
	RespondRequest(ctx context.Context, serverID, sessionID, requestID string, dec agentproto.RequestDecision) error
	CompactSession(ctx context.Context, serverID, sessionID string) error
	StopTask(ctx context.Context, serverID, driver, sessionID, taskID string) error
}

// RPCCaller executes a control RPC targeting a server ID and returns the
// client's connection generation for that server when the request began.
type RPCCaller interface {
	Call(ctx context.Context, serverID, method string, params, out any) (uint64, error)
}

// NodeClient is the minimal gateway transport interface needed by NewGatewayPort.
type NodeClient interface {
	CallNode(ctx context.Context, nodeID, method string, params any, out any) error
	HostID() string
}

type gatewayCaller struct {
	client NodeClient
}

func (g gatewayCaller) Call(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	if g.client == nil {
		return 0, errors.New("gateway port is disconnected")
	}
	nodeID := NormalizeServerID(serverID)
	if nodeID == localServerID {
		nodeID = ""
	} else if hid := strings.TrimSpace(g.client.HostID()); hid != "" && strings.EqualFold(hid, nodeID) {
		nodeID = ""
	}
	return 0, g.client.CallNode(ctx, nodeID, method, params, out)
}

// GatewayPort implements Port on top of an RPCCaller transport.
type GatewayPort struct {
	caller RPCCaller
}

// NewPort wraps caller as a narrow conversational Port.
func NewPort(caller RPCCaller) *GatewayPort {
	return &GatewayPort{caller: caller}
}

// NewGatewayPort wraps gw as a narrow conversational Port.
func NewGatewayPort(gw NodeClient) *GatewayPort {
	return NewPort(gatewayCaller{client: gw})
}

func (p *GatewayPort) call(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	if p == nil || p.caller == nil {
		return 0, errors.New("gateway port is disconnected")
	}
	return p.caller.Call(ctx, NormalizeServerID(serverID), method, params, out)
}

func (p *GatewayPort) AttachSession(ctx context.Context, serverID string, req AttachRequest) (agentproto.HydrateResult, uint64, error) {
	params := map[string]any{
		"session_id": req.SessionID,
		"hydrate":    req.Hydrate,
	}
	if req.HasAfterSeq {
		params["after_seq"] = req.AfterSeq
		if req.BatchReplay {
			params["batch_replay"] = true
		}
	}
	if len(req.KnownTurns) > 0 {
		params["known_turns"] = req.KnownTurns
	}
	var res agentproto.HydrateResult
	gen, err := p.call(ctx, serverID, "agent.session.attach", params, &res)
	return res, gen, err
}

func (p *GatewayPort) StartTurn(ctx context.Context, serverID string, req StartTurnRequest) (StartTurnResult, uint64, error) {
	var out StartTurnResult
	gen, err := p.call(ctx, serverID, "agent.turn.start", req, &out)
	return out, gen, err
}

func (p *GatewayPort) EnqueueOrSteerTurn(ctx context.Context, serverID string, req agentproto.StartTurnOptions) (agentproto.EnqueueTurnResult, uint64, error) {
	var out agentproto.EnqueueTurnResult
	gen, err := p.call(ctx, serverID, "agent.turn.enqueue", req, &out)
	return out, gen, err
}

func (p *GatewayPort) SteerTurn(ctx context.Context, serverID string, req agentproto.StartTurnOptions) (SteerTurnResult, uint64, error) {
	var out SteerTurnResult
	gen, err := p.call(ctx, serverID, "agent.turn.steer", req, &out)
	return out, gen, err
}

func (p *GatewayPort) InterruptTurn(ctx context.Context, serverID, sessionID string) error {
	_, err := p.call(ctx, serverID, "agent.turn.interrupt", map[string]any{
		"session_id": sessionID,
	}, nil)
	return err
}

func (p *GatewayPort) ForceStopSession(ctx context.Context, serverID, sessionID string) error {
	_, err := p.call(ctx, serverID, "agent.session.force_stop", map[string]any{
		"session_id": sessionID,
	}, nil)
	return err
}

func (p *GatewayPort) ExtendTurnStall(ctx context.Context, serverID, sessionID string, duration time.Duration) error {
	params := map[string]any{
		"session_id": sessionID,
	}
	if duration >= time.Second {
		params["duration_seconds"] = int(duration / time.Second)
	}
	_, err := p.call(ctx, serverID, "agent.turn.extend_stall", params, nil)
	return err
}

func (p *GatewayPort) RespondRequest(ctx context.Context, serverID, sessionID, requestID string, dec agentproto.RequestDecision) error {
	_, err := p.call(ctx, serverID, "agent.request.respond", map[string]any{
		"session_id": sessionID,
		"request_id": requestID,
		"decision":   dec,
	}, nil)
	return err
}

func (p *GatewayPort) CompactSession(ctx context.Context, serverID, sessionID string) error {
	_, err := p.call(ctx, serverID, "agent.session.compact", map[string]any{
		"session_id": sessionID,
	}, nil)
	return err
}

func (p *GatewayPort) StopTask(ctx context.Context, serverID, driver, sessionID, taskID string) error {
	sid := NormalizeServerID(serverID)
	rawSessionID := sessionID
	if strings.HasPrefix(sessionID, "@") {
		if slash := strings.IndexByte(sessionID, '/'); slash > 1 {
			if NormalizeServerID(sessionID[1:slash]) == sid && sessionID[slash+1:] != "" {
				rawSessionID = sessionID[slash+1:]
			}
		}
	}
	_, err := p.call(ctx, sid, "provider.task.stop", map[string]any{
		"driver":     driver,
		"session_id": rawSessionID,
		"task_id":    taskID,
	}, nil)
	return err
}
