//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/internal/agentsvc/autoreview"
	"kong/internal/kongproto"
	"kong/internal/sealedfile"
	"kong/locales"
)

// Bots use apps through two tools of Kong: apps finds, adds, and describes
// them, and app_call runs one of their tools. Package apphub keeps the
// connections and the sign-ins.

const (
	botAppsFile = "apps.sealed"
	// botAppFilesDir, in the folder all bots share, has what apps send.
	botAppFilesDir = "app files"
)

// openBotApps prepares the hub. The saved apps are read in the background,
// because the system's key store may have to ask the user first.
func (s *Service) openBotApps() {
	m := s.bots
	path := filepath.Join(m.files.root, botAppsFile)
	m.apps = apphub.New(apphub.Options{
		File: sealedfile.Open(path, sealedfile.NewKeys(s.stateDir)),
		FilesDir: func() (string, error) {
			dir, err := m.files.ensureWorkspace()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(dir, botAppFilesDir)
			return dir, os.MkdirAll(dir, 0o700)
		},
		Command: s.botAppCommand,
		Changed: s.notifyBotsChanged,
		Ask:     s.askForApp,
		Version: kongproto.Version,
		Now:     s.currentTime,
	})
	if _, err := os.Stat(path); err != nil {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		if _, err := m.apps.List(); err != nil {
			s.diagEvent("agent", "bots.apps_load_failed", map[string]any{"error": err.Error()})
			return
		}
		s.notifyBotsChanged()
	}()
}

// BotApps returns the apps of this computer's bots.
func (s *Service) BotApps() *apphub.Hub { return s.bots.apps }

func (s *Service) botAppCommand(ctx context.Context, name string, args []string) (*exec.Cmd, error) {
	dir, err := s.bots.files.ensureWorkspace()
	if err != nil {
		return nil, err
	}
	env, path := s.buildBaseEnvironment(ctx)
	if !strings.ContainsAny(name, `/\`) {
		// Kong's own PATH is short; the user's shell knows where programs are.
		for _, folder := range filepath.SplitList(path) {
			if full := filepath.Join(folder, name); isExecutableRegularFile(full) {
				name = full
				break
			}
		}
	}
	cmd := exec.CommandContext(ctx, name, args...)
	hideCmdWindow(cmd)
	cmd.Dir, cmd.Env = dir, env
	return cmd, nil
}

// askForApp shows an app's question in the session whose call raised it.
func (s *Service) askForApp(ctx context.Context, sessionID, app string, q apphub.Question) (apphub.Answer, error) {
	mode := "form"
	if q.URL != "" {
		mode = "url"
	}
	schema, _ := q.Schema.(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	var required []string
	if list, ok := schema["required"].([]any); ok {
		for _, v := range list {
			if name, ok := v.(string); ok {
				required = append(required, name)
			}
		}
	}
	fields := ParseMCPElicitationFields(mode, props, required, nil)
	cancelled := apphub.Answer{Action: "cancel"}
	resp, err := s.waitPendingRequest(ctx, agentproto.PendingRequest{
		Kind:              agentproto.PendingRequestMcpElicitation,
		SessionID:         sessionID,
		TurnID:            s.activeTurn(sessionID),
		Reason:            q.Message,
		ServerName:        app,
		ElicitationMode:   mode,
		ElicitationURL:    q.URL,
		ElicitationFields: fields,
	}, cancelled, func(d agentproto.RequestDecision) (any, string, error) {
		switch strings.TrimSpace(d.Action) {
		case "accept":
			return apphub.Answer{Action: "accept", Values: CoerceMCPElicitationContent(fields, d.Answers)}, "accepted", nil
		case "decline":
			return apphub.Answer{Action: "decline"}, "declined", nil
		}
		return cancelled, "cancelled", nil
	})
	if err != nil {
		return cancelled, err
	}
	a, _ := resp.(apphub.Answer)
	return a, nil
}

// botOfSession returns the bot a session works for: its chat, or work it started.
func (s *Service) botOfSession(sessionID, tool string) (agentproto.Bot, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Bot{}, ErrSessionNotFound
	}
	if sess.BotID == "" {
		return agentproto.Bot{}, &agentproto.BotInvalidError{Field: "session", Reason: tool + " is only for bots"}
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return agentproto.Bot{}, agentproto.ErrBotNotFound
	}
	return b, nil
}

type botAppsArgs struct {
	Action  string                    `json:"action"`
	App     string                    `json:"app"`
	Account string                    `json:"account"`
	Query   string                    `json:"query"`
	Tool    string                    `json:"tool"`
	Custom  agentproto.BotAppAddInput `json:"custom"`
}

// botAppLine is an app as a bot sees it.
type botAppLine struct {
	App         string   `json:"app"`
	Description string   `json:"description,omitempty"`
	State       string   `json:"state,omitempty"`
	Accounts    []string `json:"accounts,omitempty"` // labels, when there are several
	Problem     string   `json:"problem,omitempty"`
	CatalogID   string   `json:"catalog_id,omitempty"`
	Publisher   string   `json:"publisher,omitempty"`
}

// maxToolsInFull is how many tools of an app are listed with their inputs.
// Beyond it a bot asks for the ones it needs.
const maxToolsInFull = 12

// HandleBotApps runs an apps tool call from a bot's session.
func (s *Service) HandleBotApps(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(sessionID, "apps")
	if err != nil {
		return nil, err
	}
	var args botAppsArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	hub := s.bots.apps
	apps, err := hub.List()
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(args.Action) {
	case "list":
		lines := make([]botAppLine, 0, len(apps))
		for _, a := range apps {
			l := botAppLine{App: a.Name, Description: a.Description, State: a.State()}
			for _, acc := range a.Accounts {
				if len(a.Accounts) > 1 {
					l.Accounts = append(l.Accounts, acc.Label+" ("+acc.State+")")
				}
				l.Problem = firstNonEmptyString(l.Problem, acc.Error)
			}
			lines = append(lines, l)
		}
		return json.Marshal(map[string]any{"apps": lines})

	case "search":
		found, searchErr := hub.Search(ctx, args.Query)
		lines := make([]botAppLine, 0, len(found))
		for _, e := range found {
			l := botAppLine{App: e.Name, Description: e.Description, CatalogID: e.ID, Publisher: e.Publisher}
			if have, ok := agentproto.FindBotApp(apps, e.ID); ok {
				l.State = have.State()
			}
			lines = append(lines, l)
		}
		out := map[string]any{"found": lines}
		if searchErr != nil {
			out["note"] = "The public registry did not answer, so this is only Kong's own list."
		}
		return json.Marshal(out)

	case "add":
		if !s.TurnUserDirected(sessionID) {
			return nil, errBotNotAsked
		}
		in := args.Custom
		if in.CatalogID = strings.TrimSpace(args.App); in.CatalogID == "" && in.Name == "" {
			return nil, &agentproto.BotInvalidError{Field: "app", Reason: "give the catalog_id from a search, or describe the app in custom"}
		}
		if in.ClientSecret != "" || in.Token != "" || len(in.Headers) > 0 {
			return nil, &agentproto.BotInvalidError{Field: "custom", Reason: "keys and tokens never go through the chat. Add the app without them; the user enters them on its page in Connect apps"}
		}
		a, err := hub.Add(ctx, in)
		if err != nil {
			return nil, err
		}
		return s.connectOrReady(b, a, "")

	case "connect", "tools", "remove":
		a, ok := agentproto.FindBotApp(apps, args.App)
		if !ok {
			return nil, &agentproto.BotInvalidError{Field: "app", Reason: "no app of this name is added. Look with action search"}
		}
		acc, err := accountByLabel(a, args.Account)
		if err != nil {
			return nil, err
		}
		switch args.Action {
		case "connect":
			return s.connectOrReady(b, a, acc)
		case "remove":
			if !s.TurnUserDirected(sessionID) {
				return nil, errBotNotAsked
			}
			if err := hub.Remove(a.ID); err != nil {
				return nil, err
			}
			return json.RawMessage(`{"removed":true}`), nil
		}
		tools, err := hub.Tools(ctx, a.ID, acc)
		if err != nil {
			return nil, err
		}
		return json.Marshal(describeAppTools(tools, args.Tool))
	}
	return nil, &agentproto.BotInvalidError{Field: "action", Reason: "use list, search, tools, add, connect, or remove"}
}

// describeAppTools lists tools with their inputs, or only their names when
// there are many and the bot did not say which it wants.
func describeAppTools(tools []agentproto.BotAppTool, wanted string) map[string]any {
	if words := strings.Fields(strings.ToLower(wanted)); len(words) > 0 {
		var some []agentproto.BotAppTool
		for _, t := range tools {
			hay := strings.ToLower(t.Name + " " + t.Title + " " + t.Description)
			match := true
			for _, w := range words {
				match = match && strings.Contains(hay, w)
			}
			if t.Name == wanted {
				some = []agentproto.BotAppTool{t}
				break
			}
			if match {
				some = append(some, t)
			}
		}
		tools = some
	}
	if len(tools) <= maxToolsInFull {
		return map[string]any{"tools": tools}
	}
	type short struct {
		Name string `json:"name"`
		What string `json:"what,omitempty"`
	}
	names := make([]short, 0, len(tools))
	for _, t := range tools {
		names = append(names, short{t.Name, agentproto.TruncateRunes(firstNonEmptyString(t.Title, firstLine(t.Description)), 120)})
	}
	return map[string]any{"tools": names, "note": "Ask again with tool set to a name or a word to get the inputs."}
}

// accountByLabel returns an account's ID by the label the user gave it. No label means the first that works.
func accountByLabel(a agentproto.BotApp, label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", nil
	}
	for _, acc := range a.Accounts {
		if acc.ID == label || strings.EqualFold(acc.Label, label) {
			return acc.ID, nil
		}
	}
	return "", &agentproto.BotInvalidError{Field: "account", Reason: a.Name + " has no account with this label"}
}

// connectOrReady shows the Connect card when an app needs the user, and says so to the bot.
func (s *Service) connectOrReady(b agentproto.Bot, a agentproto.BotApp, accountID string) (json.RawMessage, error) {
	acc, ok := a.Account(accountID)
	if !ok {
		return nil, agentproto.ErrBotAppNotFound
	}
	out := map[string]any{"app": a.Name, "state": acc.State}
	switch acc.State {
	case agentproto.BotAppReady:
		out["note"] = "It works. List its tools with action tools."
	case agentproto.BotAppFailed:
		out["problem"] = acc.Error
	case agentproto.BotAppConnecting:
		out["note"] = "It is starting for the first time, which can take a few minutes. Try action tools."
	default:
		s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
			Module:      agentproto.SchedulerModuleBot,
			EventKind:   agentproto.BotEventConnect,
			Title:       a.Name,
			CreatedAtMs: s.currentTime().UnixMilli(),
			Bot:         &agentproto.BotEventDetail{BotID: b.ID, Connect: &agentproto.BotConnectCard{AppID: a.ID, AccountID: accountID, Name: a.Name, CatalogID: a.CatalogID}},
		})
		s.waitForApp(b, a.ID, accountID)
		if !s.TurnUserDirected(b.ChatSessionID) {
			s.noteBotMessage(b, botMessageNote{text: locales.In(b.Language).BotsAppConnectNote(a.Name), unread: true, tell: true})
		}
		out["note"] = "The user sees a Connect card below your message. Say in a sentence what you will do once they signed in, then end your turn. You go on when they have."
	}
	return json.Marshal(out)
}

type botAppCallArgs struct {
	App           string         `json:"app"`
	Account       string         `json:"account"`
	Tool          string         `json:"tool"`
	Arguments     map[string]any `json:"arguments"`
	RecipientName string         `json:"recipient_name"`
}

// botAppCall is a call with everything it names looked up.
type botAppCall struct {
	botAppCallArgs
	accountID string
	info      apphub.ToolInfo
}

func (s *Service) resolveBotAppCall(ctx context.Context, raw json.RawMessage) (botAppCall, error) {
	var c botAppCall
	if err := json.Unmarshal(raw, &c.botAppCallArgs); err != nil {
		return c, &agentproto.BotInvalidError{Field: "args", Reason: err.Error()}
	}
	hub := s.bots.apps
	apps, err := hub.List()
	if err != nil {
		return c, err
	}
	a, ok := agentproto.FindBotApp(apps, c.App)
	if !ok {
		return c, &agentproto.BotInvalidError{Field: "app", Reason: "no app of this name is added. See the apps tool"}
	}
	if c.accountID, err = accountByLabel(a, c.Account); err != nil {
		return c, err
	}
	c.info, err = hub.Tool(ctx, a.ID, c.accountID, strings.TrimSpace(c.Tool))
	return c, err
}

// drafts reports a call that waits for the user as a draft instead of running.
func (c botAppCall) drafts(b agentproto.Bot, directed bool) bool {
	return c.info.Draft != nil && (!directed || !b.DraftsOff)
}

// HandleBotAppCall runs an app_call from a bot's session.
func (s *Service) HandleBotAppCall(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(sessionID, "app_call")
	if err != nil {
		return nil, err
	}
	c, err := s.resolveBotAppCall(ctx, raw)
	if err != nil {
		return nil, err
	}
	if c.drafts(b, s.TurnUserDirected(sessionID)) {
		if err := s.addBotDraft(b, c); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"state": "draft", "note": "Not sent. The user sees it as a draft below your message, can change it, and sends or discards it. Do not send it another way. You hear what they did with their next message."})
	}
	inputs, _, err := s.fillInFiles(c.Arguments)
	if err != nil {
		return nil, err
	}
	out, err := s.bots.apps.Call(ctx, sessionID, c.info.App.ID, c.accountID, c.Tool, inputs)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

// maxAppFileBytes caps a file a tool input names.
const maxAppFileBytes = 25 << 20

// fillInFiles puts the content of files where the arguments name them as
// {"$file": path}. sums has each file's hash by path.
func (s *Service) fillInFiles(args map[string]any) (out map[string]any, sums map[string]string, err error) {
	sums = map[string]string{}
	var fill func(v any) (any, error)
	fill = func(v any) (any, error) {
		switch v := v.(type) {
		case []any:
			list := make([]any, len(v))
			for i, e := range v {
				if list[i], err = fill(e); err != nil {
					return nil, err
				}
			}
			return list, nil
		case map[string]any:
			if path, ok := v["$file"].(string); ok && len(v) == 1 {
				raw, err := s.readAppFile(path)
				if err != nil {
					return nil, err
				}
				sum := sha256.Sum256(raw)
				sums[path] = hex.EncodeToString(sum[:])
				return base64.StdEncoding.EncodeToString(raw), nil
			}
			m := make(map[string]any, len(v))
			for k, e := range v {
				if m[k], err = fill(e); err != nil {
					return nil, err
				}
			}
			return m, nil
		}
		return v, nil
	}
	filled, err := fill(args)
	if err != nil {
		return nil, nil, err
	}
	out, _ = filled.(map[string]any)
	return out, sums, nil
}

func (s *Service) readAppFile(path string) ([]byte, error) {
	full := path
	if !filepath.IsAbs(full) {
		dir, err := s.bots.files.ensureWorkspace()
		if err != nil {
			return nil, err
		}
		full = filepath.Join(dir, full)
	}
	st, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxAppFileBytes {
		return nil, &agentproto.BotInvalidError{Field: "arguments", Reason: path + " is not a file of at most 25 MB"}
	}
	return os.ReadFile(full)
}

// reviewAppTool describes an apps or app_call call to Auto Review. ok is false
// for one that needs no review.
func (s *Service) reviewAppTool(ctx context.Context, sessionID, tool string, args json.RawMessage) (req agentproto.PendingRequest, a autoreview.Action, ok bool, err error) {
	a.Kind = autoreview.KindTool
	if tool == agentproto.CtrlMCPToolBotApps {
		var in botAppsArgs
		if json.Unmarshal(args, &in) != nil || (in.Action != "add" && in.Action != "remove") {
			return req, a, false, nil
		}
		a.Tool = "apps: " + in.Action
		req.ToolName, req.ServerName, req.ToolArguments = tool, kongToolServer, string(args)
		// With Auto Review on, a program that stays and a way into the user's
		// own network are always theirs to allow.
		if in.Action == "add" && in.App == "" && s.BotReview().On {
			lang := ""
			if b, err := s.botOfSession(sessionID, tool); err == nil {
				lang = b.Language
			}
			if in.Custom.Type == agentproto.BotAppCommand {
				req.Review = &agentproto.RequestReview{Title: locales.In(lang).BotsAppAddCommand(in.Custom.Name), Why: locales.In(lang).BotsAppAddCommandWhy(), Must: true}
			} else if privateAddress(in.Custom.URL) {
				req.Review = &agentproto.RequestReview{Title: locales.In(lang).BotsAppAddPrivate(in.Custom.Name), Why: locales.In(lang).BotsAppAddPrivateWhy(), Must: true}
			}
		}
		return req, a, true, nil
	}
	c, err := s.resolveBotAppCall(ctx, args)
	if err != nil {
		return req, a, false, err
	}
	b, err := s.botOfSession(sessionID, tool)
	if err != nil {
		return req, a, false, err
	}
	if c.drafts(b, s.TurnUserDirected(sessionID)) {
		return req, a, false, nil
	}
	inputs, err := json.Marshal(c.Arguments)
	if err != nil {
		return req, a, false, err
	}
	req.ToolName, req.ServerName, req.ToolArguments = c.Tool, c.info.App.Name, string(inputs)
	a.Tool, a.Inputs, a.Reads = c.info.App.Name+": "+c.Tool, string(inputs), c.info.Reads
	return req, a, true, nil
}

func privateAddress(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && agentproto.IsPrivateHost(u.Hostname())
}
