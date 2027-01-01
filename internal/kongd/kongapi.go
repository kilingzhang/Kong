//go:build !ios && !android

package kongd

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/kongproto"
)

// kong_api is a bot's way to do anything the user can do in the Kong app.
// Kong's control plane is its RPC method table, so the tool finds, describes,
// and calls those methods, on this computer or another of the user's. Auto
// Review checks every change before it gets here.

// kongAPIParamsJSON holds each callable method's parameters as JSON Schema,
// generated from the handlers' source by TestKongAPIParamsAreCurrent.
//
//go:embed kongapi_params.json
var kongAPIParamsJSON []byte

// kongAPIResultLimit caps a call's result so one big list cannot flood the
// bot's context.
const kongAPIResultLimit = 48 << 10

// kongAPIPlumbing lists methods that carry Kong's own wiring rather than
// something the user does: event streams, reverse calls, OAuth callbacks,
// tickets for live connections, and calls forwarded for an attached
// workspace. The wsfs file-sync protocol is wiring too. server.stop is left
// out as well: a stopped Kong stays stopped until someone at that computer
// opens it again. Answering an offer and saying how bots
// may use a computer are the user's alone, and so are sending a draft, taking
// over a bot's browser, saving a key, and removing one of the user's devices.
// So is speaking, answering, or handing out work in a room as the person: a
// bot takes part in rooms as itself (hive.md 6). kong_api never calls them.
func kongAPIPlumbing(method string) bool {
	// Apps have a tool of their own, which never takes a key.
	return kongAPIWiring[method] || strings.HasPrefix(method, "wsfs.") || strings.HasPrefix(method, "agent.apps.")
}

var kongAPIWiring = map[string]bool{
	"help.all": true, "server.hello": true, "server.bootstrap": true, "server.config_reload": true,
	"client.perform": true, "client.reply": true, "client.close": true,
	"capability.invoke": true, "capability.list": true,
	"management.command.ack": true, "management.client.preferences": true,
	"ai.proxy.stream": true, "agent.session.attach": true, "agent.session.detach": true,
	"provider.auth.callback": true, "provider.mcp.oauth_callback": true,
	"mesh.journal.upload": true, "mesh.links.journal": true, "mesh.peers.reconcile": true,
	"mesh.profile.sync": true, "devices.sync": true, "devices.remove": true, "mesh.translate.invoke": true, "p2p.probe": true,
	// Adding a device takes a person: a bot never answers the question,
	// makes a link, or joins or asks for this device (devices.md 2.3).
	"devices.ask.answer": true, "devices.ask.start": true, "devices.join": true,
	"devices.link": true, "devices.link.cancel": true,
	"liveactivity.register": true, "liveactivity.unregister": true,
	"terminal.ticket": true, "portfwd.ticket": true, "remotehost.ticket": true,
	"workspace.loopback_ticket": true, "device.hub_ticket": true,
	"remotehost.agent.act":     true, // remote_control, which asks the user first
	"remotehost.capture.start": true, "remotehost.capture.stop": true,
	"browserhost.open": true, "browserhost.command": true, "browserhost.state": true,
	"workspace.attach": true, "workspace.checkout": true, "workspace.files": true, "workspace.worktree.create": true,
	"workspace.loan.check": true, "workspace.setup": true, "workspace.hook": true, "session.hook": true, "peer.notes.deliver": true, "session.tool": true,
	"session.owner_tool": true, "session.owner_turn": true, "session.scheduled_run": true, "session.scheduled_flow": true,
	"session.room_start": true, "session.room_state": true, "session.flow_start": true,
	"workspace.capability": true, "server.stop": true, "agent.bots.offers.answer": true,
	"agent.bots.presence": true, "agent.bots.drafts.answer": true,
	// What the user did and how they took a message is theirs to say, and a
	// digest is handed over by Kong itself.
	"agent.user.trace": true, "agent.user.words": true, "agent.user.interests": true, "agent.bots.sayings.react": true, "agent.session.digest.put": true,
	"agent.bots.device.answer": true, "agent.bots.computer.access": true,
	"agent.bots.mail.save": true, "agent.bots.secrets.save": true, "agent.bots.secrets.remove": true, "agent.bots.screens.frame": true,
	"agent.bots.screens.input": true, "agent.bots.screens.take": true,
	"agent.room.say": true, "agent.room.task": true, "agent.room.resume": true, "agent.room.bring": true,
	"agent.session.show_in_sessions": true,
	// These write to a task as the user; a bot has the task tool, which
	// writes in its own name.
	"agent.issue.create": true, "agent.issue.change": true, "agent.issue.move": true, "agent.issue.file.add": true,
	"agent.issue.number": true, "agent.issue.records": true, "agent.issue.bind": true, "agent.issue.unbind": true,
	// These move a Workflow run as the user; an agent has the flow tool,
	// which shows the user's words for it.
	"agent.flow.begin": true, "agent.flow.begin_in_chat": true, "agent.flow.act": true, "agent.flow.remove": true, "agent.flow.make_tasks": true,
	"agent.flow.template.save": true, "agent.flow.template.delete": true, "agent.flow.template.take": true,
	"agent.flow.template.decline": true, "agent.flow.kind.save": true, "agent.flow.kind.delete": true,
	"agent.flow.try": true, "agent.flow.write": true, "agent.flow.answer_in_chat": true, "agent.flow.choose": true, "agent.flow.draw": true,
}

// kongAPIForUser names the methods that answer or write as the user. Aimed
// at a bot's session, they would let a bot allow its own actions or put words
// in the user's mouth.
var kongAPIForUser = map[string]bool{
	"agent.request.respond": true, "agent.turn.start": true, "agent.turn.enqueue": true, "agent.turn.steer": true,
}

// kongAPICallableMethods lists the declared methods kong_api may call.
func kongAPICallableMethods() []kongproto.MethodSpec {
	var out []kongproto.MethodSpec
	for _, m := range kongproto.Methods() {
		if !kongAPIPlumbing(m.Name) {
			out = append(out, m)
		}
	}
	return out
}

type kongAPIArgs struct {
	Action string          `json:"action"`
	Query  string          `json:"query,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Host   string          `json:"host,omitempty"`
	Why    string          `json:"why,omitempty"`
}

var schemaKongAPI = json.RawMessage(`{"type":"object","properties":{` +
	`"action":{"type":"string","enum":["find","describe","call"],"description":"find: list operations matching query, or all of them by area without one. describe: show one operation's parameters. call: run it."},` +
	`"query":{"type":"string","description":"For find: words to look for, such as \"bot\" or \"default model\"."},` +
	`"method":{"type":"string","description":"For describe and call: the operation, such as agent.bots.upsert."},` +
	`"params":{"type":"object","description":"For call: the operation's parameters, as describe shows them."},` +
	`"host":{"type":"string","description":"For call: the computer to run it on, by name or ID. Leave it out for this computer."},` +
	`"why":{"type":"string","maxLength":200,"description":"For call: one line saying what this changes and why."}` +
	`},"required":["action"],"additionalProperties":false}`)

const kongAPIDescription = "Do anything the user can do in the Kong app, on this computer or another of theirs: bots (including new ones, and other bots' routines), projects, sessions, scheduled tasks, settings, providers and models, devices, the network, and updates. " +
	"Find the operation, describe it to see its parameters, then call it. Prefer your other tools when one fits. " +
	"Looking is free. Kong may ask the user before a change, so give a one-line why."

// registerKongAPITool offers kong_api to the helpers of every bot and in the
// user's chats with full access. A bot's own chat only talks.
func (s *Server) registerKongAPITool(gw *ctrlmcp.Gateway, svc *agentsvc.Service) {
	_ = gw.RegisterTool(ctrlmcp.ToolDecl{
		Name:          ctrlmcp.ToolKongAPI,
		Domain:        "kong",
		Action:        "api",
		Description:   kongAPIDescription,
		Risk:          agentproto.CapabilityRiskWrite,
		CLIExposed:    false,
		InputSchema:   schemaKongAPI,
		ExposeToModel: func(sess *agentproto.Session) bool { return sess != nil && sess.MayUseKongAPI() },
		ResolveRisk:   kongAPIRisk,
		TargetCheck:   ctrlmcp.TargetCallerSelf,
		// Kong asks for what needs the user itself, so an engine prompt would ask twice.
		NoEnginePrompt: true,
	}, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		return s.handleKongAPI(ctx, svc, caller.SessionID, args)
	})
}

// kongAPIRisk is read for looking and write for a change.
func kongAPIRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in kongAPIArgs
	_ = json.Unmarshal(args, &in)
	if in.Action == "call" && kongproto.MethodChanges(strings.TrimSpace(in.Method)) {
		return agentproto.CapabilityRiskWrite
	}
	return agentproto.CapabilityRiskRead
}

func (s *Server) handleKongAPI(ctx context.Context, svc *agentsvc.Service, sessionID string, args json.RawMessage) (json.RawMessage, error) {
	// The gateway checks exposure, but a call can reach a handler another
	// way, so the handler checks the caller again.
	sess, _, ok := svc.FindSessionAny(sessionID)
	if !ok || !sess.MayUseKongAPI() {
		return nil, kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, "kong_api is only for a bot's helpers and for chats with full access")
	}
	var in kongAPIArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, kongAPIError("bad_request", err.Error())
	}
	switch strings.TrimSpace(in.Action) {
	case "find":
		return json.Marshal(kongAPIFind(sess, in.Query))
	case "describe":
		return s.kongAPIDescribe(strings.TrimSpace(in.Method))
	case "call":
		return s.kongAPICall(ctx, svc, sess, in)
	}
	return nil, kongAPIError("bad_request", "action must be find, describe, or call")
}

func kongAPIError(code, msg string) error {
	return &ctrlmcp.GatewayError{Code: code, Message: msg, Tool: ctrlmcp.ToolKongAPI}
}

type kongAPIEntry struct {
	Method      string `json:"method"`
	Description string `json:"description,omitempty"`
	Changes     bool   `json:"changes"`
}

// kongAPIFind lists the methods whose name or description has the most query
// words, or every method by area when the query is empty.
func kongAPIFind(sess agentproto.Session, query string) map[string]any {
	methods := slices.DeleteFunc(kongAPICallableMethods(), func(m kongproto.MethodSpec) bool { return !kongAPIOffered(sess, m.Name) })
	words := strings.Fields(strings.ToLower(strings.NewReplacer(".", " ", "_", " ").Replace(query)))
	if len(words) == 0 {
		areas := map[string][]string{}
		for _, m := range methods {
			area := m.Name
			if i := strings.LastIndexByte(area, '.'); i > 0 {
				area = area[:i]
			}
			areas[area] = append(areas[area], m.Name[len(area)+1:])
		}
		lines := make([]string, 0, len(areas))
		for area, names := range areas {
			lines = append(lines, area+": "+strings.Join(names, " "))
		}
		sort.Strings(lines)
		return map[string]any{"areas": lines, "hint": "Find with a query to see descriptions, then describe one method."}
	}
	type scored struct {
		kongAPIEntry
		score int
	}
	var hits []scored
	for _, m := range methods {
		hay := strings.ToLower(strings.NewReplacer(".", " ", "_", " ").Replace(m.Name) + " " + m.Description)
		score := 0
		for _, w := range words {
			if strings.Contains(hay, w) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, scored{kongAPIEntry{m.Name, m.Description, kongproto.MethodChanges(m.Name)}, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].Method < hits[j].Method
	})
	out := make([]kongAPIEntry, 0, min(len(hits), 30))
	for _, h := range hits[:min(len(hits), 30)] {
		out = append(out, h.kongAPIEntry)
	}
	return map[string]any{"methods": out}
}

func kongAPIParams() map[string]json.RawMessage {
	var out map[string]json.RawMessage
	_ = json.Unmarshal(kongAPIParamsJSON, &out)
	return out
}

func kongAPICallable(method string) (kongproto.MethodSpec, error) {
	spec, ok := kongproto.LookupMethod(method)
	if !ok {
		return spec, kongAPIError("not_found", fmt.Sprintf("Kong has no operation %q; use find", method))
	}
	if kongAPIPlumbing(method) {
		return spec, kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, fmt.Sprintf("%q is part of Kong's wiring, not something the user does", method))
	}
	return spec, nil
}

func (s *Server) kongAPIDescribe(method string) (json.RawMessage, error) {
	spec, err := kongAPICallable(method)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"method":      spec.Name,
		"description": spec.Description,
		"changes":     kongproto.MethodChanges(spec.Name),
		"served_here": s.handlerFor(spec.Name) != nil,
	}
	if params, ok := kongAPIParams()[spec.Name]; ok {
		out["params"] = params
	} else {
		out["params_note"] = "No parameter list; go by the description and the error a call returns."
	}
	return json.Marshal(out)
}

func (s *Server) kongAPICall(ctx context.Context, svc *agentsvc.Service, sess agentproto.Session, in kongAPIArgs) (json.RawMessage, error) {
	method := strings.TrimSpace(in.Method)
	if _, err := kongAPICallable(method); err != nil {
		return nil, err
	}
	params := in.Params
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage(`{}`)
	}
	if sess.BotID == "" {
		if why := s.refuseForChat(method, params); why != "" {
			return nil, kongAPIDenied(why)
		}
	}
	if kongAPIForUser[method] && !mayActForUser(svc, params, in.Host) {
		return nil, kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, "only the user can answer or write there")
	}
	if method == "agent.bots.upsert" && turnsDraftsOff(params) {
		return nil, kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, "only the user can turn drafts off, in the menu of a draft")
	}
	if startsWorkflow(method, params) {
		return nil, kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, "that starts a Workflow with a message of the user; use the flow tool, which shows their words for it")
	}
	if saysYesAhead(method, params) {
		return nil, kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, "only the user says yes ahead to a node that reaches others. Leave allowed out: the run asks them when it gets there")
	}
	params, err := keepBotMode(svc, sess.ID, method, params)
	if err != nil {
		return nil, err
	}
	raw, err := s.kongAPIRun(ctx, method, params, in.Host)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"method": method, "changes": kongproto.MethodChanges(method)}
	if len(raw) > kongAPIResultLimit {
		out["result_truncated"] = true
		out["result_preview"] = string(raw[:kongAPIResultLimit])
	} else if len(raw) > 0 {
		out["result"] = raw
	}
	return json.Marshal(out)
}

// sessionStarts are the methods that make a session from nothing or from
// another one, and take its mode.
var sessionStarts = map[string]bool{
	"agent.session.create": true, "agent.session.fork": true, "agent.sidechat.create": true, "agent.room.open": true,
}

// keepBotMode keeps a bot from getting more freedom than the user gave it: it
// changes no bot's mode, gives no session more than its own, and what it makes
// without saying starts in its own.
func keepBotMode(svc *agentsvc.Service, sessionID, method string, params json.RawMessage) (json.RawMessage, error) {
	denied := func(why string) error { return kongAPIError(ctrlmcp.ErrCodeCapabilityDenied, why) }
	mine, _, ok := svc.FindSessionAny(sessionID)
	if !ok {
		return nil, denied("the calling session is gone")
	}
	above := func(mode string) bool {
		return agentproto.RuntimeModeRank(mode) > agentproto.RuntimeModeRank(mine.RuntimeMode)
	}
	var in struct {
		ID          string  `json:"id"`
		SessionID   string  `json:"session_id"`
		RuntimeMode *string `json:"runtime_mode"`
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, kongAPIError("bad_request", err.Error())
	}
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil, kongAPIError("bad_request", err.Error())
	}
	starts := sessionStarts[method]
	switch method {
	case "agent.bots.duplicate":
		// A copy takes the mode of the bot it copies.
		if source, ok := svc.Bot(in.ID); ok {
			if chat, _, ok := svc.FindSessionAny(source.ChatSessionID); ok && above(chat.RuntimeMode) {
				return nil, denied("that bot may do more than you; make a new one with agent.bots.upsert instead")
			}
		}
	case "agent.bots.upsert":
		if in.RuntimeMode != nil {
			return nil, denied("only the user can change a bot's mode, in the menu of its chat")
		}
		starts = strings.TrimSpace(in.ID) == ""
	case "agent.session.set_selection":
		if target, _, ok := svc.FindSessionAny(in.SessionID); ok && target.BotID != "" && in.RuntimeMode != nil && *in.RuntimeMode != "" {
			return nil, denied("only the user can change a bot's mode, in the menu of its chat")
		}
	}
	if in.RuntimeMode != nil && *in.RuntimeMode != "" {
		if above(*in.RuntimeMode) {
			return nil, denied("you cannot give a session more than your own mode, " + agentproto.NormalizeRuntimeMode(mine.RuntimeMode))
		}
		return params, nil
	}
	if !starts {
		return params, nil
	}
	fields["runtime_mode"], _ = json.Marshal(agentproto.NormalizeRuntimeMode(mine.RuntimeMode))
	return json.Marshal(fields)
}

// turnsDraftsOff reports whether a change to a bot would let it send without a draft.
func turnsDraftsOff(params json.RawMessage) bool {
	var in agentproto.BotUpsertInput
	return json.Unmarshal(params, &in) == nil && in.DraftsOff != nil && *in.DraftsOff
}

// startsWorkflow reports whether a new session would start a Workflow, which
// the user's message does.
func startsWorkflow(method string, params json.RawMessage) bool {
	var in struct {
		Workflow json.RawMessage `json:"workflow"`
	}
	return method == "agent.session.create" && json.Unmarshal(params, &in) == nil && len(in.Workflow) > 0 && string(in.Workflow) != "null"
}

// saysYesAhead reports whether a saved schedule or routine would let its
// Workflow do what reaches others without asking the user.
func saysYesAhead(method string, params json.RawMessage) bool {
	if method != "agent.scheduled_tasks.upsert" && method != "agent.bots.routines.save" {
		return false
	}
	var in struct {
		Flow *struct {
			Allowed []string `json:"allowed"`
		} `json:"flow"`
	}
	return json.Unmarshal(params, &in) == nil && in.Flow != nil && len(in.Flow.Allowed) > 0
}

// mayActForUser reports whether a bot may answer or write as the user in the
// session that params name: one on this computer that is no bot's.
func mayActForUser(svc *agentsvc.Service, params json.RawMessage, host string) bool {
	var in struct {
		SessionID string `json:"session_id"`
		Camel     string `json:"sessionId"`
	}
	if strings.TrimSpace(host) != "" || json.Unmarshal(params, &in) != nil {
		return false
	}
	if in.SessionID != "" && in.Camel != "" && in.SessionID != in.Camel {
		return false
	}
	sess, _, ok := svc.FindSessionAny(kongAPIFirstNonEmpty(in.SessionID, in.Camel))
	return ok && sess.BotID == ""
}

// kongAPIRun runs one method on this computer, as the user at its desktop
// would, or on the named computer through its live Kong connection.
func (s *Server) kongAPIRun(ctx context.Context, method string, params json.RawMessage, host string) (json.RawMessage, error) {
	plan := s.remoteExecPlanner()
	device, local, err := plan.resolve(host)
	if err != nil {
		return nil, remoteExecDeviceError(err, host)
	}
	if !local {
		cli, ok := plan.peer(device)
		if !ok {
			return nil, kongAPIError("unavailable", fmt.Sprintf("%s is not connected right now", kongAPIFirstNonEmpty(device.Label, host)))
		}
		var out json.RawMessage
		if err := cli.Call(ctx, method, params, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	uid := os.Getuid()
	p := kongproto.Principal{Kind: kongproto.PrincipalKindLocal, Transport: "unix", Path: "unix", Display: "Assistant", UID: &uid}
	caller := newClientState("bot-"+randomHex(6), p, nil, nil)
	// Drop whatever the call attached the throwaway client to.
	defer s.releaseClient(caller, nil)
	// What an agent does with this tool is not something the user did.
	out, apiErr := s.kongAPIDispatch(agentsvc.AsAgentCall(ctx), caller, p, method, params)
	if apiErr != nil {
		return nil, apiErr
	}
	return out, nil
}

// kongAPIDispatch turns a handler panic into an error, because handlers were
// written for app clients and a bot may send what no app ever did.
func (s *Server) kongAPIDispatch(ctx context.Context, caller *clientState, p kongproto.Principal, method string, params json.RawMessage) (out json.RawMessage, apiErr *kongproto.APIError) {
	defer func() {
		if r := recover(); r != nil {
			out, apiErr = nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, fmt.Sprintf("%s failed: %v", method, r))
		}
	}()
	return s.dispatchMethod(ctx, caller, p, method, params)
}

func kongAPIFirstNonEmpty(values ...string) string {
	if i := slices.IndexFunc(values, func(v string) bool { return strings.TrimSpace(v) != "" }); i >= 0 {
		return strings.TrimSpace(values[i])
	}
	return ""
}
