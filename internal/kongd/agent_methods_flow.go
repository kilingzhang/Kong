//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
	"kong/internal/kongproto"
)

// dispatchAgentFlowMethod serves the Workflows and runs whose home is this
// computer, for the user (docs/specs/workflows.md 9). Agents have the flow
// tool, which shows the user's words for what only the user may do.
func (s *Server) dispatchAgentFlowMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if !strings.HasPrefix(method, "agent.flow.") {
		return nil, errAgentMethodUnhandled
	}
	mod, engine := s.agent.Flows(), s.agent.FlowEngine()
	if mod == nil || engine == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "Workflows unavailable")
	}
	you := agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	shown := func(f agentproto.Flow, err error) (agentproto.FlowOutput, error) {
		if err != nil {
			return agentproto.FlowOutput{}, err
		}
		return agentproto.FlowOutput{Flow: f, Sharing: engine.Sharing(f.ID)}, nil
	}
	switch method {
	case "agent.flow.list":
		return flowCall(payload, func(struct{}) (agentproto.FlowListOutput, error) {
			return agentproto.FlowListOutput{Flows: mod.Flows()}, nil
		})
	case "agent.flow.get":
		return flowCall(payload, func(in agentproto.FlowGetInput) (agentproto.FlowOutput, error) {
			return shown(mod.Flow(in.ID))
		})
	case "agent.flow.records":
		return flowCall(payload, func(in agentproto.FlowRecordsInput) (out agentproto.FlowRecordsOutput, err error) {
			out.Records, err = mod.Records(in.ID, in.After)
			return out, err
		})
	case "agent.flow.begin":
		return flowCall(payload, func(in agentproto.FlowBegin) (agentproto.FlowOutput, error) {
			return shown(engine.Begin(ctx, you, nil, in))
		})
	case "agent.flow.begin_in_chat":
		return flowCall(payload, func(in agentFlowInChatPayload) (agentproto.FlowChatOutput, error) {
			ctx, done := keepMessage(ctx, in.ClientMessageID)
			defer done()
			opts := in.Message.options()
			opts.ClientMessageID = in.ClientMessageID
			return s.agent.BeginFlowWithMessage(ctx, agentsvc.FlowMessageInput{SessionID: in.SessionID, Prompt: in.Message.Prompt, Opts: opts, Begin: in.Workflow})
		})
	case "agent.flow.answer_in_chat":
		return flowCall(payload, func(in agentFlowAnswerPayload) (agentproto.FlowChatOutput, error) {
			ctx, done := keepMessage(ctx, in.ClientMessageID)
			defer done()
			opts := in.Message.options()
			opts.ClientMessageID = in.ClientMessageID
			return s.agent.AnswerFlowWithMessage(ctx, agentsvc.FlowAnswerInput{SessionID: in.SessionID, Prompt: in.Message.Prompt, Opts: opts, Answer: in.Answer})
		})
	case "agent.flow.choose":
		return flowCall(payload, func(in agentproto.FlowChoose) (agentproto.FlowChosen, error) {
			return s.agent.ChooseFlow(ctx, in)
		})
	case "agent.flow.draw":
		return flowCall(payload, func(in agentproto.FlowDraw) (agentproto.FlowDrawn, error) {
			return s.agent.DrawFlow(ctx, in)
		})
	case "agent.flow.act":
		return flowCall(payload, func(in agentproto.FlowAct) (agentproto.FlowOutput, error) {
			return shown(engine.Act(ctx, you, nil, in))
		})
	case "agent.flow.make_tasks":
		return flowCall(payload, func(in agentproto.FlowFileInput) (agentproto.FlowFileOutput, error) {
			return s.agent.FileFlowFindings(ctx, you, in)
		})
	case "agent.flow.remove":
		return flowCall(payload, func(in agentproto.FlowGetInput) (struct{}, error) {
			return struct{}{}, engine.Remove(ctx, in.ID)
		})
	case "agent.flow.shelf":
		return flowCall(payload, func(struct{}) (agentproto.FlowShelfOutput, error) {
			return agentproto.FlowShelfOutput{Templates: mod.Templates(), Kinds: mod.Kinds(), Chooses: s.agent.ChoosesFlows()}, nil
		})
	case "agent.flow.template.get":
		return flowCall(payload, func(in agentproto.FlowTemplateGetInput) (out agentproto.FlowTemplateOutput, err error) {
			read := mod.Template
			if in.Whole {
				read = mod.Whole
			}
			if out.Template, err = read(in.ID, in.Version); err != nil {
				return out, err
			}
			out.Marks = out.Template.Drawing.Marks()
			if in.Versions {
				out.Versions, err = mod.TemplateVersions(in.ID)
			}
			return out, err
		})
	case "agent.flow.template.save":
		return flowCall(payload, func(in agentproto.FlowTemplateSaveInput) (out agentproto.FlowTemplateOutput, err error) {
			save := mod.SaveTemplate
			if in.Place {
				save = mod.PlaceTemplate
			}
			out.Template, err = save(in.Template, in.Changed)
			out.Marks = out.Template.Drawing.Marks()
			return out, err
		})
	case "agent.flow.template.take":
		return flowCall(payload, func(in agentproto.FlowTakeInput) (out agentproto.FlowTemplateOutput, err error) {
			out.Template, err = mod.Take(in.Flow, in.Node)
			out.Marks = out.Template.Drawing.Marks()
			return out, err
		})
	case "agent.flow.template.decline":
		return flowCall(payload, func(in agentproto.FlowTakeInput) (agentproto.FlowOutput, error) {
			return shown(mod.Decline(in.Flow, in.Node))
		})
	case "agent.flow.template.delete":
		return flowCall(payload, func(in agentproto.FlowGetInput) (struct{}, error) {
			return struct{}{}, mod.DeleteTemplate(in.ID)
		})
	case "agent.flow.kind.save":
		return flowCall(payload, func(in agentproto.FlowKindInput) (out agentproto.FlowKindOutput, err error) {
			out.Kind, err = s.agent.SaveFlowKind(in.Kind)
			return out, err
		})
	case "agent.flow.kind.delete":
		return flowCall(payload, func(in agentproto.FlowGetInput) (struct{}, error) {
			return struct{}{}, mod.DeleteKind(in.ID)
		})
	case "agent.flow.try":
		return flowCall(payload, func(in agentproto.FlowTry) (out agentproto.FlowTryOutput, err error) {
			out.Tried, err = s.agent.TryFlow(ctx, in)
			return out, err
		})
	case "agent.flow.write":
		return flowCall(payload, func(in agentproto.FlowWrite) (out agentproto.FlowWriteOutput, err error) {
			out.Written, err = s.agent.WriteFlowCode(ctx, in)
			return out, err
		})
	}
	return nil, errAgentMethodUnhandled
}

func flowCall[In, Out any](payload json.RawMessage, call func(In) (Out, error)) (json.RawMessage, *kongproto.APIError) {
	var in In
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	out, err := call(in)
	if err != nil {
		return nil, flowError(err)
	}
	return marshalResp(out)
}

func flowError(err error) *kongproto.APIError {
	switch {
	case errors.Is(err, flow.ErrNoFlow):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.Is(err, flow.ErrRefused):
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, err.Error())
	case errors.Is(err, agentsvc.ErrNoIssueModel):
		return kongproto.NewAPIError(kongproto.ErrCodeNotSupported, 501, err.Error())
	}
	return kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
}

// agentFlowInChatPayload is a message that starts a run in a chat that exists.
type agentFlowInChatPayload struct {
	SessionID       string                         `json:"session_id"`
	ClientMessageID string                         `json:"client_message_id"`
	Message         agentSessionInitialTurnPayload `json:"message"`
	Workflow        agentproto.FlowBegin           `json:"workflow"`
}

// agentFlowAnswerPayload is a message that answers a run in the chat that
// follows it.
type agentFlowAnswerPayload struct {
	SessionID       string                         `json:"session_id"`
	ClientMessageID string                         `json:"client_message_id"`
	Message         agentSessionInitialTurnPayload `json:"message"`
	Answer          agentproto.FlowAnswerInChat    `json:"answer"`
}

// handleAgentSessionWorkflowCreate makes a chat whose first message starts a
// Workflow. A run that cannot start leaves no chat behind.
func (s *Server) handleAgentSessionWorkflowCreate(ctx context.Context, caller *clientState, in agentSessionCreatePayload, createOpts agentproto.CreateSessionOptions) (json.RawMessage, *kongproto.APIError) {
	if in.InitialTurn == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "a Workflow is started with a message: initial_turn is required")
	}
	createOpts.WorktreePath = strings.TrimSpace(in.Workflow.Checkout)
	sess, _, err := s.agent.CreateSessionWithContext(ctx, createOpts)
	if err != nil {
		return nil, mapAgentError(err)
	}
	attached := caller != nil && in.Attach
	if attached {
		s.attachAgentSession(caller, sess.ID)
	}
	opts := in.InitialTurn.options()
	opts.ClientMessageID = in.Workflow.Change
	out, err := s.agent.BeginFlowWithMessage(ctx, agentsvc.FlowMessageInput{SessionID: sess.ID, Prompt: in.InitialTurn.Prompt, Opts: opts, Begin: *in.Workflow, Fresh: true})
	if err != nil {
		if attached {
			s.detachAgentSession(caller, sess.ID)
		}
		delCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = s.agent.DeleteSession(delCtx, sess.ID)
		return nil, flowError(err)
	}
	s.agent.FlushSession(sess.ID)
	return marshalResp(map[string]any{
		"session": out.Session, "index": s.agent.Index(), "attached": attached, "last_seq": s.agent.SessionLastSeq(sess.ID),
		"flow": out.Flow, "message": out.Message,
	})
}
