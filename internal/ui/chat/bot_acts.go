package chat

import (
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// A bot's work shows in its chat as short lines. What it changed in the user's
// world has a line of its own, such as "Sent an email to Mira". Everything it
// only looked at or worked through is one line, and a click lists the steps.

// botAct is one such line.
type botAct struct {
	key  string
	icon kit.IconRef
	text string
	// steps are the single steps behind the line, for a click.
	steps []string
	// quiet is true for work that changed nothing.
	quiet bool
	// sessionID links to a session this step started or messaged.
	sessionID string
}

// opens reports whether a click shows more than the line says.
func (act botAct) opens() bool {
	return len(act.steps) > 1 || len(act.steps) == 1 && act.steps[0] != act.text
}

// botQuiet collects the steps that need no line of their own.
type botQuiet struct {
	key            string
	sites          []string
	apps           []string
	files          map[string]bool
	steps          []string
	searched, read bool
	commands       int
}

// botActs turns the work of one stretch into its lines, in order. The line for
// quiet work stands where that work began. While the stretch goes on, only the
// finished changes show. botFolder holds the files the bot remembers in, and
// writing to them takes one line however often it happens.
func botActs(tx locales.Messages, projectRoot, botFolder string, items []*AgentRenderItem, ended bool) []botAct {
	var out []botAct
	quiet, at, noted := botQuiet{}, -1, false
	for _, it := range items {
		if it == nil || !agentIsToolTraceItem(it) || isBotCardStep(it) || isBotGlance(it) || botRichItem(it) {
			continue
		}
		// A refused step did nothing, and its approval line already says so.
		if it.Status == "declined" {
			continue
		}
		failed := it.Status == "failed"
		if agentTurnItemRunning(it) && !ended {
			continue
		}
		if botNotes(it, botFolder) && !failed {
			if !noted {
				noted = true
				out = append(out, botAct{key: agentchat.ItemKey(it), icon: kit.BrainIcon, text: tx.BotsDidNote()})
			}
			continue
		}
		if act, ok := botChange(tx, it); ok && !failed {
			act.key = agentchat.ItemKey(it)
			out = append(out, act)
			continue
		}
		if botOwnCommand(it, botFolder) {
			continue
		}
		if at < 0 {
			at, quiet.key = len(out), agentchat.ItemKey(it)
		}
		quiet.add(tx, projectRoot, it)
	}
	if at < 0 || !ended {
		return out
	}
	act := botAct{key: quiet.key, steps: quiet.steps, quiet: true}
	act.icon, act.text = quiet.line(tx)
	return slices.Insert(out, at, act)
}

// isBotHook reports a hook of the model the bot runs on. It is setup and
// nothing the bot did, so the chat passes over it.
func isBotHook(it *AgentRenderItem) bool { return it.Kind == "hook" || it.Kind == "hook_prompt" }

// isBotCardStep reports a step that needs no line: one whose outcome the chat
// shows in its own way, and one that is the bot's own affair.
func isBotCardStep(it *AgentRenderItem) bool {
	if it.Kind != "mcp_tool" {
		return false
	}
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	if !ok {
		return false
	}
	action := jsonMapString(parseControlMCPJSONMap(it.Query), "action")
	switch name {
	case agentproto.CtrlMCPToolHandOver, agentproto.CtrlMCPToolSecretRequest, agentproto.CtrlMCPToolBotReact, agentproto.CtrlMCPToolBotLife, agentproto.CtrlMCPToolBotProgress:
		return true
	case agentproto.CtrlMCPToolBotWork:
		// Starting a helper is a line that opens it, see botChange. Asking
		// after one, telling it more, and stopping it are the bot's affair.
		return action != "start" || it.Status == "failed" || agentTurnItemRunning(it)
	case agentproto.CtrlMCPToolBotKeep, agentproto.CtrlMCPToolBotCopy, agentproto.CtrlMCPToolBotGlance, agentproto.CtrlMCPToolBotRecall:
		// What a routine keeps is its own, and looking something up is how
		// the bot thinks.
		return true
	case agentproto.CtrlMCPToolBotVoice:
		return action != "say"
	case agentproto.CtrlMCPToolBotPhoto:
		return action != "take"
	case agentproto.CtrlMCPToolBotMemory: // what it keeps is one line, see botNotes
		return action == "search" || it.Status == "failed" || agentTurnItemRunning(it)
	}
	return isBotChatTool(it)
}

// botRichItem reports an item with something to look at, such as a picture the
// bot made. It shows as itself.
func botRichItem(it *AgentRenderItem) bool {
	if it == nil {
		return false
	}
	switch it.Kind {
	case "image_gen":
		return it.Completed && it.Status != "failed"
	case agentproto.TurnItemKindSessionProposal:
		return it.SessionProposal != nil
	}
	return agentMcpAppItem(it) != nil
}

// isBotGlance reports a look at the list of sessions, which a bot takes at
// every check-in.
func isBotGlance(it *AgentRenderItem) bool {
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	return it.Kind == "mcp_tool" && ok && name == "session_list"
}

// botNotes reports a step that wrote only in the bot's own folder, or in what
// it remembers.
func botNotes(it *AgentRenderItem, botFolder string) bool {
	if name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); it.Kind == "mcp_tool" && ok && name == agentproto.CtrlMCPToolBotMemory {
		return true
	}
	if it.Kind != "file_change" || botFolder == "" || len(it.Changes) == 0 {
		return false
	}
	inside := slashed(botFolder) + "/"
	return !slices.ContainsFunc(it.Changes, func(ch agentproto.FileChangeMeta) bool {
		return !strings.HasPrefix(slashed(ch.Path), inside)
	})
}

// botOwnCommand reports a command on the bot's own files, such as reading what
// it remembers. That is no work to tell the user about.
func botOwnCommand(it *AgentRenderItem, botFolder string) bool {
	return it.Kind == "command" && botFolder != "" && strings.Contains(slashed(it.Command), slashed(botFolder))
}

func slashed(path string) string { return strings.ReplaceAll(path, `\`, "/") }

// botChange is the line for a step that changed something for the user.
func botChange(tx locales.Messages, it *AgentRenderItem) (botAct, bool) {
	if it.Kind != "mcp_tool" {
		return botAct{}, false
	}
	name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
	if !ok {
		return botAct{}, false
	}
	args := parseControlMCPJSONMap(it.Query)
	action := jsonMapString(args, "action")
	label := func(icon kit.IconRef) (botAct, bool) {
		text, ok := ControlMCPToolStepLabel(tx, it, false)
		return botAct{icon: icon, text: text}, ok && text != ""
	}
	switch name {
	case agentproto.CtrlMCPToolRoomSay:
		// It spoke for the user in a room it opened.
		return label(kit.AgentCollabIcon)
	case agentproto.CtrlMCPToolBotRoutine:
		if slices.Contains([]string{"save", "pause", "resume", "delete"}, action) {
			return label(kit.ClockIcon)
		}
	case agentproto.CtrlMCPToolBotApps:
		if action == "add" || action == "remove" {
			return label(kit.AppsIcon)
		}
	case agentproto.CtrlMCPToolBotAppCall:
		if !readsOnly(jsonMapString(args, "tool")) {
			return botAppChange(tx, args), true
		}
	case agentproto.CtrlMCPToolPersonalApps:
		return botDeviceChange(tx, args, action)
	case agentproto.CtrlMCPToolBotWork:
		// A helper began, or waits for its turn: the line names what it
		// works on and opens it once it stands.
		out := parseControlMCPJSONMap(controlMCPResult(it))
		act := botAct{icon: kit.MessageIcon, text: tx.CtrlMcpSessionStartDone()}
		if about := kit.FirstNonEmptyString(jsonMapString(out, "about"), jsonMapString(args, "about")); about != "" {
			act.text = tx.CtrlMcpSessionStartNamedFmt(about)
		}
		if jsonMapBool(out, "started") {
			act.sessionID = jsonMapString(out, "id")
		}
		return act, true
	case "session_start", "session_send":
		act, ok := label(kit.MessageIcon)
		if !ok {
			return botAct{}, false
		}
		act.sessionID, _ = ControlMCPStepActions(it)
		if act.sessionID == "" {
			act.sessionID = jsonMapString(args, "session_id")
		}
		return act, true
	case "kong_api":
		if method := jsonMapString(args, "method"); action == "call" && kongproto.MethodChanges(method) {
			return botAct{icon: kit.SettingsIcon, text: tx.BotsDidSetting()}, true
		}
	}
	return botAct{}, false
}

// readsOnly tells by its name whether an app's tool only reads. Apps name
// their tools after what they do, such as list_events or create_issue.
func readsOnly(tool string) bool {
	words := strings.FieldsFunc(strings.ToLower(tool), func(r rune) bool { return r == '_' || r == '-' || r == '.' || r == ' ' || r == '/' })
	for _, w := range words {
		switch w {
		case "get", "list", "search", "read", "find", "fetch", "query", "describe", "show", "check", "lookup", "count", "view", "retrieve", "whoami":
			return true
		case "create", "send", "update", "add", "delete", "remove", "write", "post", "reply", "set", "move", "edit", "draft", "archive", "upload":
			return false
		}
	}
	return false
}

// botAppChange says what a bot did in an app, in the user's words for mail and
// calendars and with the app's own words otherwise.
func botAppChange(tx locales.Messages, args map[string]any) botAct {
	in, _ := args["arguments"].(map[string]any)
	tool, app := strings.ToLower(jsonMapString(args, "tool")), jsonMapString(args, "app")
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(tool, w) })
	}
	mail := strings.Contains(strings.ToLower(app), "mail") || has("mail")
	switch {
	case mail && has("send", "reply"):
		if who := kit.FirstNonEmptyString(jsonMapString(args, "recipient_name"), firstOf(in, "to", "recipient", "recipients")); who != "" {
			return botAct{icon: kit.MailIcon, text: tx.BotsDidEmailTo(who)}
		}
		return botAct{icon: kit.MailIcon, text: tx.BotsDidEmail()}
	case has("event") && has("create", "add", "insert", "quick"):
		if what := firstOf(in, "summary", "title", "name", "text"); what != "" {
			return botAct{icon: kit.CalendarIcon, text: tx.BotsDidEvent(what)}
		}
	case has("message") && has("send", "post", "reply"):
		if who := kit.FirstNonEmptyString(jsonMapString(args, "recipient_name"), firstOf(in, "channel", "to", "recipient")); who != "" {
			return botAct{icon: kit.MessageIcon, text: tx.BotsDidMessageTo(who)}
		}
	}
	return botAct{icon: kit.AppsIcon, text: controlMCPBotAppStepLabel(tx, agentproto.CtrlMCPToolBotAppCall, args, false, false)}
}

// botDeviceChange says what a bot changed in an app of the user's own device.
func botDeviceChange(tx locales.Messages, args map[string]any, action string) (botAct, bool) {
	if action == "" || agentproto.DeviceActionLooks(action) {
		return botAct{}, false
	}
	in, _ := args["args"].(map[string]any)
	what := firstOf(in, "title", "name", "label")
	app := jsonMapString(args, "app")
	switch {
	case what == "":
	case action == "add" && app == "calendar", action == "create" && app == "calendar":
		return botAct{icon: kit.CalendarIcon, text: tx.BotsDidEvent(what)}, true
	case action == "add" && app == "reminders", action == "create" && app == "reminders":
		return botAct{icon: kit.ClockIcon, text: tx.BotsDidReminder(what)}, true
	}
	icon := kit.AppsIcon
	switch app {
	case "calendar":
		icon = kit.CalendarIcon
	case "reminders", "alarms":
		icon = kit.ClockIcon
	}
	return botAct{icon: icon, text: controlMCPPersonalAppStepLabel(tx, args, false, false)}, true
}

// firstOf returns the first of the named inputs as text: a value, or the
// values of a list.
func firstOf(in map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := in[k].(type) {
		case string:
			if s := strings.Join(strings.Fields(v), " "); s != "" {
				return s
			}
		case []any:
			var names []string
			for _, x := range v {
				if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
					names = append(names, strings.TrimSpace(s))
				}
			}
			if len(names) > 0 {
				return strings.Join(names, ", ")
			}
		}
	}
	return ""
}

func (q *botQuiet) add(tx locales.Messages, projectRoot string, it *AgentRenderItem) {
	if label := strings.TrimSpace(AgentToolStepLabel(tx, projectRoot, it)); label != "" {
		if n := len(q.steps); n == 0 || q.steps[n-1] != label {
			q.steps = append(q.steps, label)
		}
	}
	switch it.Kind {
	case "command":
		q.commands++
	case "file_change":
		if q.files == nil {
			q.files = map[string]bool{}
		}
		for _, ch := range it.Changes {
			q.files[ch.Path] = true
		}
	case "web_search":
		q.searched = true
	case "mcp_tool":
		name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
		if !ok {
			return
		}
		args := parseControlMCPJSONMap(it.Query)
		switch name {
		case agentproto.CtrlMCPToolBrowser:
			q.read = true
			if site := agentproto.SiteName(jsonMapString(args, "address")); site != "" && !slices.Contains(q.sites, site) {
				q.sites = append(q.sites, site)
			}
		case agentproto.CtrlMCPToolBotAppCall:
			q.useApp(jsonMapString(args, "app"))
		case agentproto.CtrlMCPToolPersonalApps:
			q.useApp(tx.DeviceApp(jsonMapString(args, "app")))
		}
	}
}

func (q *botQuiet) useApp(name string) {
	if name != "" && !slices.Contains(q.apps, name) {
		q.apps = append(q.apps, name)
	}
}

// line sums the quiet work up in a few words: what the user would ask about
// first.
func (q *botQuiet) line(tx locales.Messages) (kit.IconRef, string) {
	switch {
	case len(q.sites) == 1:
		return kit.EyeIcon, tx.BotsDidSite(q.sites[0])
	case len(q.sites) > 1:
		return kit.EyeIcon, tx.BotsDidSites(len(q.sites))
	case q.searched:
		return kit.EyeIcon, tx.BotsDidSearch()
	case q.read:
		return kit.EyeIcon, tx.BotsDidRead()
	case len(q.apps) > 0:
		return kit.EyeIcon, tx.BotsDidApps(strings.Join(q.apps, tx.ListSeparator()))
	case len(q.files) > 0:
		return kit.ScreenIcon, tx.BotsDidFiles(len(q.files))
	case q.commands > 0:
		return kit.ScreenIcon, tx.BotsDidWork()
	}
	if len(q.steps) == 1 {
		return kit.EyeIcon, q.steps[0]
	}
	return kit.EyeIcon, tx.BotsDidSteps(len(q.steps))
}

// botPresence reads from the running turn what the bot does, and its current
// step in a few words.
func botPresence(tx locales.Messages, projectRoot string, sv *SessionView) (kit.BotDoes, string) {
	if sv == nil || sv.ActiveTurnID == "" {
		return kit.BotIdle, ""
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || it.TurnID != sv.ActiveTurnID {
			continue
		}
		switch {
		case it.Kind == "user", it.Kind == "thought" && agentTurnItemRunning(it), it.Kind == agentproto.TurnItemKindNotification:
			return kit.BotThinks, ""
		case it.Kind == "assistant" && agentTurnItemRunning(it) && strings.TrimSpace(it.Text) != "" && it.Phase != "commentary":
			return kit.BotWrites, ""
		case isBotHook(it):
		case agentIsToolTraceItem(it) && !isBotCardStep(it):
			kind := kit.BotWorks
			if botLooks(it) {
				kind = kit.BotLooks
			}
			if name, _ := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); kind == kit.BotLooks && it.Kind == "mcp_tool" && name == agentproto.CtrlMCPToolBrowser {
				// The line in the chat says what it looked at once it is done.
				if site := agentproto.SiteName(jsonMapString(parseControlMCPJSONMap(it.Query), "address")); site != "" {
					return kind, tx.BotsLookingAt(site)
				}
				return kind, tx.BotsPresenceLooking()
			}
			if what, _ := agentCommandStepTarget(projectRoot, it); it.Kind == "command" && what == "command" {
				return kind, "" // a command line tells the user nothing
			}
			return kind, strings.TrimSpace(AgentToolStepLabel(tx, projectRoot, it))
		}
	}
	return kit.BotThinks, ""
}

// botLooks reports a step that only looks at something.
func botLooks(it *AgentRenderItem) bool {
	switch it.Kind {
	case "web_search", "image_view":
		return true
	case "mcp_tool":
		name, _ := NormalizeControlMCPToolName(it.ToolServer, it.ToolName)
		args := parseControlMCPJSONMap(it.Query)
		switch name {
		case agentproto.CtrlMCPToolBrowser:
			return !slices.Contains([]string{"type", "select", "upload"}, jsonMapString(args, "action"))
		case agentproto.CtrlMCPToolBotAppCall:
			return readsOnly(jsonMapString(args, "tool"))
		}
		return name == agentproto.CtrlMCPToolBotApps || strings.HasSuffix(name, "_search") || strings.HasSuffix(name, "_read")
	}
	return false
}

// BotNow says what goes on in a bot's chat.
func (a *Controller) BotNow(tx locales.Messages, chatSessionID string) kit.BotNow {
	sv := a.State.Sessions[chatSessionID]
	if sv == nil {
		return kit.BotNow{}
	}
	var n kit.BotNow
	n.Does, n.Step = botPresence(tx, a.agentBlockProjectRoot("", chatSessionID), sv)
	n.Failed = strings.TrimSpace(sv.TurnError) != ""
	for i := len(sv.Items) - 1; i >= 0 && n.Heard.ID == ""; i-- {
		switch it := sv.Items[i]; {
		case it == nil:
		case it.Kind == "user":
			n.Heard = kit.BotWords{ID: agentchat.ItemKey(it), Text: it.Text}
		case n.Said.ID == "" && isBotAnswer(it):
			n.Said = kit.BotWords{ID: agentchat.ItemKey(it), Text: it.Text}
		}
	}
	return n
}

// WritingIn reports that the user has begun to write in a pane.
func (a *Controller) WritingIn(blockID string) bool {
	pv := a.State.Panes[blockID]
	return pv != nil && strings.TrimSpace(pv.Draft) != ""
}

// botStepsShown caps the steps a line lists.
const botStepsShown = 24

func botStepList(tx locales.Messages, steps []string) []string {
	if len(steps) <= botStepsShown {
		return steps
	}
	return append(slices.Clone(steps[:botStepsShown]), tx.BotsDidMore(strconv.Itoa(len(steps)-botStepsShown)))
}

// botPickedUp stands on a message the bot is working on, or has worked on.
const botPickedUp = "👀"

// botReaction is the emoji on a message of the user, given what follows it in
// the turn: the one the bot chose, or the sign that it began to work on it.
// Words alone get none, spoken ones neither, and what the bot keeps in its own
// files is no work.
func botReaction(then []AgentTurnSegment, botFolder string) string {
	emoji := ""
	for _, seg := range then {
		if seg.UserItem != nil {
			break
		}
		for _, it := range seg.TraceItems {
			if it == nil || !agentIsToolTraceItem(it) {
				continue
			}
			if name, ok := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); it.Kind == "mcp_tool" && ok {
				switch name {
				case agentproto.CtrlMCPToolBotReact:
					if own := jsonMapString(parseControlMCPJSONMap(controlMCPResult(it)), "emoji"); agentproto.IsReactionEmoji(own) {
						return own
					}
					continue
				case agentproto.CtrlMCPToolBotVoice, agentproto.CtrlMCPToolBotLife, agentproto.CtrlMCPToolBotMemory:
					// Speaking, feeling something, and remembering it are no work.
					continue
				}
			}
			if !isBotHook(it) && !isBotChatTool(it) && !botNotes(it, botFolder) && !botOwnCommand(it, botFolder) {
				emoji = botPickedUp
			}
		}
	}
	return emoji
}
