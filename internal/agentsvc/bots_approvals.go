//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"
	"kong/internal/citation"
	"kong/internal/kongdb"
)

// What an engine or Kong asks of a Bot's session. The Bot's mode says what its
// engine asks about, as it does for any chat (bots_mode.go). What is left to the
// user becomes a card (bots_asks.go), and so does what a computer's setting for
// Bots wants asked (bots_computers.go). This file says which is which, and keeps
// what the user decided.

// kongToolServer is the server of Kong's own tools.
const kongToolServer = "kong-ctrlmcp"

// kongToolServers are the names engines know that server by.
var kongToolServers = []string{kongToolServer, "kong-ctrlmcp-direct", "kong"}

// botSaidNo is what a Bot hears about something the user turned down.
const botSaidNo = "The user said no to this. Do not try it again, in this or another way, until they write to you."

// botRefusals is what the user said no to, by session and action, until they write.
type botRefusals struct {
	mu   sync.Mutex
	keys map[string]map[string]bool
}

func (r *botRefusals) add(sessionID, key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys == nil {
		r.keys = map[string]map[string]bool{}
	}
	if r.keys[sessionID] == nil {
		r.keys[sessionID] = map[string]bool{}
	}
	r.keys[sessionID][key] = true
}

func (r *botRefusals) has(sessionID, key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.keys[sessionID][key]
}

func (r *botRefusals) forget(sessionID string) {
	r.mu.Lock()
	delete(r.keys, sessionID)
	r.mu.Unlock()
}

// isBotSession reports a session of a Bot: its chat, or work it started.
func (s *Service) isBotSession(ctx context.Context, sessionID string) bool {
	if s == nil || s.bots == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	sess, ok := s.botSession(ctx, sessionID)
	return ok && sess.BotID != ""
}

// noteBotUserMessage hears the user's own words in a Bot's session. They can
// answer an open card, and what the user said no to may be asked again. A
// message Kong wrote because they answered a card, as its ID says, does neither.
func (s *Service) noteBotUserMessage(ctx context.Context, sessionID, prompt, messageID string, media []agentproto.MediaInput) {
	if s == nil || s.bots == nil {
		return
	}
	sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID))
	if !ok {
		return
	}
	if evs, isEvent := agentproto.ParseSystemEventPrompts(prompt); isEvent && len(evs) > 0 {
		return
	}
	if sess.BotID == "" {
		// The user wrote in a session of their own: the bots see that they did.
		s.NoteUserActed(ctx, agentproto.UserTraceWrote, sess.ID)
		return
	}
	if agentproto.IsBotAskID(messageID) || strings.HasPrefix(messageID, agentproto.BotAnswerIDPrefix) {
		return
	}
	if sess.BotHost == "" {
		s.noteUserWrote(sess.BotID)
	}
	s.bots.refused.forget(sess.ID)
	s.noteBotTalk(sess.ID, botTalkUser, prompt)
	s.noteBotHeard(sess.ID, agentproto.HasVoiceNote(media))
	if sess.BotHost == "" && sess.IsBotChat() {
		s.sayingsSeenInChat(sess.BotID, true)
		s.keepBotTalk(sess.BotID, kongdb.BotTalkUser, citation.PromptDisplayText(agentproto.StripConversationContext(prompt, sess)))
	}
	s.answerCardsInWords(sess.ID, strings.TrimSpace(citation.PromptDisplayText(agentproto.StripConversationContext(prompt, sess))))
}

// yesWords are the messages that answer an open card with Allow once.
var yesWords = map[string]bool{
	"yes": true, "yes please": true, "y": true, "yep": true, "yeah": true, "ok": true, "okay": true, "sure": true,
	"allow": true, "approve": true, "approved": true, "go ahead": true, "do it": true, "go for it": true, "yes go ahead": true, "yes do it": true,
	"好": true, "好的": true, "可以": true, "行": true, "是": true, "是的": true, "嗯": true, "对": true, "同意": true, "允许": true,
	"批准": true, "确认": true, "没问题": true, "去吧": true, "做吧": true, "可以的": true, "好的去吧": true,
}

// noWords are the messages that answer an open card with Deny.
var noWords = map[string]bool{
	"no": true, "no thanks": true, "n": true, "nope": true, "nah": true, "don't": true, "dont": true, "do not": true,
	"don't do it": true, "deny": true, "denied": true, "reject": true, "not now": true, "skip": true, "skip it": true,
	"不": true, "不行": true, "不要": true, "不用": true, "不用了": true, "不可以": true, "不同意": true, "不允许": true,
	"别": true, "别做": true, "拒绝": true, "算了": true, "先不要": true, "先不用": true, "跳过": true,
}

// saysYes reports whether a whole message means yes.
func saysYes(text string) bool { return isOneOf(yesWords, text) }

// saysNo reports whether a whole message means no.
func saysNo(text string) bool { return isOneOf(noWords, text) }

func isOneOf(words map[string]bool, text string) bool {
	text = strings.ReplaceAll(strings.ToLower(text), "’", "'")
	plain := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\r\n.,!~。，！～、", r) })
	return words[strings.Join(plain, " ")] || words[strings.Join(plain, "")]
}

// settleBotRequest answers a request of a Bot's session when nobody has to be
// asked. answered is false when the user decides, with what the card says on req.
func (s *Service) settleBotRequest(ctx context.Context, req *agentproto.PendingRequest, resolve resolveRequest) (resp any, answered bool) {
	run := func() (any, bool) {
		out, _, err := resolve(agentproto.RequestDecision{Action: "accept", HandlerAttribution: agentproto.HandledByKong})
		return out, err == nil
	}
	// Kong's own tools ask about a computer when the call arrives (CheckBotTool),
	// and some ask to be confirmed. An engine that asks before running one asks
	// for nothing more.
	fromGateway := req.Card != nil
	ofKong := fromKongTools(*req)
	confirms := ofKong && !fromGateway && req.Kind == agentproto.PendingRequestPermissions
	if ofKong && !fromGateway && !confirms {
		return run()
	}
	sess, ok := s.botSession(ctx, req.SessionID)
	if !ok {
		return nil, false
	}
	_, proj, _ := s.store.FindSession(sess.ID)
	// What the user allowed on a card runs now, once.
	allowed := func() (any, bool) {
		d, ok := s.takeBotOK(sess.ID, botAskKey(*req))
		if !ok {
			return nil, false
		}
		out, _, err := resolve(d)
		return out, err == nil
	}
	a, ok := botaction.FromRequest(*req)
	if !ok {
		return allowed()
	}
	// A card allows one action, and is answered after the engine has moved on.
	req.AllowSessionScope, req.ExecpolicyAmendment, req.NetworkPolicyAmendment = false, nil, nil
	if !fromGateway && !confirms && a.Kind != botaction.KindTool {
		c, err := s.sessionComputer(ctx, sess, proj, a)
		if err != nil {
			return s.refuseBot(sess, *req, resolve, err.Error())
		}
		if c != nil {
			req.Card = s.askComputer(sess.ID, *c)
		}
	}
	if out, ok := allowed(); ok {
		return out, true
	}
	if s.bots.refused.has(sess.ID, botAskKey(*req)) {
		return s.refuseBot(sess, *req, resolve, botSaidNo)
	}
	if req.Card != nil {
		return nil, false // about a computer: only the user says
	}
	if req.OnlyUser {
		req.Card = &agentproto.RequestCard{Title: botCardTitle(s.botMessages(sess.ID), *req), Why: req.Reason}
		return nil, false
	}
	a.InPlace = a.Kind == botaction.KindFiles &&
		botaction.FilesInside(s.botFolders(sess, proj), firstNonEmptyString(a.Cwd, s.resolveSessionCwd(sess, proj)), a.Files)
	switch mode := agentproto.NormalizeRuntimeMode(sess.RuntimeMode); {
	case mode == agentproto.RuntimeModeFullAccess:
		return run()
	case confirms && s.onlyOwnWork(sess, req.ToolName, json.RawMessage(req.ToolArguments)):
		return run()
	case !confirms && a.Harmless() && s.botMustAsk(ctx, sess):
		// Only the computer's setting made the engine ask.
		return run()
	}
	req.Card = &agentproto.RequestCard{Title: botCardTitle(s.botMessages(sess.ID), *req), Why: req.Reason}
	return nil, false
}

// fromKongTools reports a request about one of Kong's own tools.
func fromKongTools(req agentproto.PendingRequest) bool {
	for _, server := range []string{req.ServerName, req.ToolNamespace} {
		if slices.Contains(kongToolServers, strings.ToLower(strings.TrimSpace(server))) {
			return true
		}
	}
	name := strings.ToLower(strings.TrimSpace(req.ToolName))
	if req.ServerName == "" {
		if _, ok := BuiltInControlToolBaseName(name); ok {
			return true
		}
	}
	return slices.ContainsFunc(kongToolServers, func(server string) bool { return strings.HasPrefix(name, "mcp__"+server+"__") })
}

// botFolders are a Bot's own places: the folder all bots share, its own with
// its files, what the session works in, and the temporary folders.
func (s *Service) botFolders(sess agentproto.Session, proj agentproto.Project) []string {
	out := append(s.ownBotFolders(), s.resolveSessionCwd(sess, proj))
	if dir, err := s.bots.files.dir(sess.BotID); err == nil && sess.IsBotChat() {
		out = append(out, dir)
	}
	return out
}

// ownBotFolders are the ones that hold nothing of the user's.
func (s *Service) ownBotFolders() []string {
	out := []string{os.TempDir()}
	if runtime.GOOS != "windows" {
		out = append(out, "/tmp")
	}
	if shared, err := s.bots.files.ensureWorkspace(); err == nil {
		out = append(out, shared)
	}
	return out
}

// noteCardAnswer keeps how a card ended. ended is set when it closed without the
// user's answer.
func (s *Service) noteCardAnswer(ask botAsk, d agentproto.RequestDecision, ended string) {
	req := ask.Req
	a, _ := botaction.FromRequest(req)
	// The line names what was decided on. A card about a computer asked about
	// the computer, so its question stays behind the line.
	rec := agentproto.BotCardRecord{Outcome: ended, Title: botCardName(a, req), Detail: cardDetail(a, req), Why: req.Card.Why}
	switch {
	case rec.Title == "":
		rec.Title = req.Card.Title
	case req.Card.Computer != nil:
		rec.Why = req.Card.Title
	}
	switch {
	case ended != "":
	case !acceptsRequest(d):
		rec.Outcome = agentproto.BotCardDenied
		if c := req.Card.Computer; c != nil && d.NeverAllow && s.answerComputer(*c, agentproto.BotsNever) {
			rec.Computer = c
		}
	default:
		rec.Outcome = agentproto.BotCardAllowed
		if c := req.Card.Computer; c != nil && d.AlwaysAllow && s.answerComputer(*c, agentproto.BotsFree) {
			rec.Outcome, rec.Computer = agentproto.BotCardSaved, c
		}
	}
	if rec.Outcome == agentproto.BotCardDenied {
		s.bots.refused.add(ask.WorkID, ask.Key)
	}
	if chat, _, ok := s.store.FindSession(req.SessionID); ok {
		s.recordBotCard(chat, req, rec)
	}
}

// recordBotCard adds a row to the chat the card was in.
func (s *Service) recordBotCard(sess agentproto.Session, req agentproto.PendingRequest, rec agentproto.BotCardRecord) {
	rec.Detail = agentproto.TruncateRunes(rec.Detail, maxCardDetailRunes)
	s.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventCard,
		Title:        firstNonEmptyString(rec.Title, firstLine(rec.Detail), agentproto.PlainName(req.ToolName)),
		TargetTurnID: req.TurnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: sess.BotID, Card: &rec},
	})
}

// cardDetail says what an action was, for the card and the row that stays. The
// name of one of Kong's own tools would tell the user nothing.
func cardDetail(a botaction.Action, req agentproto.PendingRequest) string {
	if !fromKongTools(req) {
		return a.Detail()
	}
	var in struct {
		Command json.RawMessage `json:"command"`
	}
	_ = json.Unmarshal([]byte(req.ToolArguments), &in)
	line, _ := commandLine(in.Command)
	return line
}

// maxCardDetailRunes caps the command or the file list a row keeps.
const maxCardDetailRunes = 2000

// acceptsRequest reports a decision that lets the action run.
func acceptsRequest(d agentproto.RequestDecision) bool {
	switch strings.ToLower(strings.TrimSpace(d.Action)) {
	case "decline", "deny", "reject", "cancel", "abort":
		return false
	}
	return true
}

// CheckBotTool looks at a call of one of Kong's own tools before a Bot's session
// runs it, and returns why it may not: a command must not hold up the chat, and
// a computer the user does not let Bots use by themselves is asked about.
func (s *Service) CheckBotTool(ctx context.Context, sessionID, tool string, risk agentproto.CapabilityRisk, args json.RawMessage) error {
	if err := s.tooLongForChat(sessionID, tool, args); err != nil {
		return err
	}
	if !s.isBotSession(ctx, sessionID) || risk == agentproto.CapabilityRiskConfirm {
		// A tool that always wants the user's word asks for it itself.
		return nil
	}
	computer, err := s.toolComputer(ctx, sessionID, tool, risk, args)
	if err != nil || computer == nil {
		return err
	}
	req := agentproto.PendingRequest{
		Kind: agentproto.PendingRequestDynamicToolCall, SessionID: sessionID, TurnID: s.activeTurn(sessionID),
		ToolName: tool, ServerName: kongToolServer, ToolNamespace: kongToolServer, ToolArguments: string(args),
		Card: s.askComputer(sessionID, *computer),
	}
	reason := ""
	resp, err := s.waitPendingRequest(ctx, req, false, func(d agentproto.RequestDecision) (any, string, error) {
		if acceptsRequest(d) {
			return true, "approved", nil
		}
		if why := d.Answers["reason"]; len(why) > 0 {
			reason = why[0]
		}
		return false, "declined", nil
	})
	if err != nil {
		return err
	}
	if allowed, _ := resp.(bool); allowed {
		return nil
	}
	return errors.New(firstNonEmptyString(reason, "This did not run, because the turn ended."))
}

// commandReads reports a tool call that runs one command, and that command only reads.
func commandReads(args json.RawMessage) bool {
	var in struct {
		Command json.RawMessage   `json:"command"`
		Argv    []string          `json:"argv"`
		Env     map[string]string `json:"env"`
	}
	if json.Unmarshal(args, &in) != nil || len(in.Env) > 0 {
		return false
	}
	line, ok := commandLine(in.Command)
	return ok && len(in.Argv) == 0 && lineReads(line)
}

// lineReads reports a shell command that only looks.
func lineReads(line string) bool {
	a, ok := botaction.FromRequest(agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, Command: line})
	return ok && a.Reads
}

// commandLine reads a tool's command input: one line, or a list of words.
func commandLine(raw json.RawMessage) (line string, ok bool) {
	var words []string
	if json.Unmarshal(raw, &line) == nil {
		return line, true
	}
	if json.Unmarshal(raw, &words) == nil {
		return strings.Join(words, " "), true
	}
	return "", false
}
