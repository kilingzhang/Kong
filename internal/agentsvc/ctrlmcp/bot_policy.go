//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

	"kong/internal/agentproto"
)

// bot_report ends an automated bot turn: quietly, or with a message.
var schemaBotReport = json.RawMessage(`{"type":"object","properties":{"status":{"type":"string","enum":["quiet","message","needs_you"],"description":"quiet: nothing the user would want to know; the turn leaves no trace. message: they see your last message. needs_you: they see it, and it is marked as waiting for them."},"text":{"type":"string","maxLength":16384,"description":"The message to show instead of your last one. Leave it out when your last message already says it."}},"required":["status"],"additionalProperties":false}`)

var schemaBotReact = json.RawMessage(`{"type":"object","properties":{"emoji":{"type":"string","maxLength":64,"description":"One emoji that fits the mood, such as 👍 ❤️ 🎉 😂 😢 😮 🔥 🤔 🙏 🥰 👌 🫡 💯."}},"required":["emoji"],"additionalProperties":false}`)

// bot_progress texts the user a milestone of work.
var schemaBotProgress = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","maxLength":400,"description":"One short line, written to the user, in their language."}},"required":["text"],"additionalProperties":false}`)

// bot_memory looks into and changes what a bot remembers about its user.
var schemaBotMemory = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["search","add","forget"],"description":"search: what you remember about them and the people in their life; leave query out for all of it, newest first. add: remember one thing. forget: remove one for good, by its id from search."},"query":{"type":"string","description":"search: words the memory would have, in the language they write in. Try other words before you give up."},"content":{"type":"string","maxLength":600,"description":"add: one fact about them, complete on its own, with the date when it has one, in the language they write in."},"person":{"type":"string","maxLength":80,"description":"add: when the fact is about somebody in their life, that person's name. Each has a file in people/ in your folder, which you can also edit."},"temporary":{"type":"boolean","description":"add: true for what is over some day, such as a trip or a deadline."},"id":{"type":"string","description":"forget: which one."}},"required":["action"],"additionalProperties":false}`)

// botTriggerSchema and botRoutineSchema describe a routine, for routine and bot_offer.
const (
	botTriggerSchema = `{"type":"object","properties":{"type":{"type":"string","enum":["schedule","kong_event","webhook","watch"],"description":"schedule: at set times, for work to do then. kong_event: when something happens to the user's sessions or computers. A session that you or another bot started never counts: what yours writes last reaches them by itself. webhook: when another service posts to an address the user gets from you. watch: when a web page, a command's output, or what an app answers changes. Use it for mail, chat, and issue apps too, and for every wish to hear when something changes, arrives, or is done: looking costs nothing there, while a schedule that only looks costs a full turn each time."},"time_of_day":{"type":"string","description":"schedule: HH:MM in the time zone your instructions name."},"weekdays":{"type":"array","items":{"type":"integer","minimum":0,"maximum":6},"description":"schedule with time_of_day: 0 is Sunday. Leave out for every day."},"day":{"type":"integer","minimum":1,"maximum":31,"description":"schedule with time_of_day: once a month on this day, instead of weekdays. A shorter month runs it on its last day."},"month":{"type":"integer","minimum":1,"maximum":12,"description":"schedule with time_of_day and day: once a year, in this month."},"every_minutes":{"type":"integer","minimum":5,"description":"schedule: run this often instead of at a time of day. Every run costs the user a full turn, so take the slowest pace that still serves them: what is due in days needs a look once or twice a day. watch: how often to check, 10 by default, at least 15 for a web page. Checks cost nothing until something changed."},"run_at":{"type":"string","description":"schedule: run once, at this date and time with its offset, such as 2027-01-31T09:00:00+01:00."},"events":{"type":"array","items":{"type":"string","enum":["session_finished","session_failed","session_waiting","device_online","device_offline"]},"description":"kong_event: which ones."},"session":{"type":"string","description":"kong_event: only this session, by ID or exact title."},"project":{"type":"string","description":"kong_event: only sessions in this project, by name."},"device":{"type":"string","description":"kong_event: only this computer, by name."},"url":{"type":"string","description":"watch: the page to compare."},"in_browser":{"type":"boolean","description":"watch with url: true reads the page in your browser, with its sign-ins. Use it for a page behind a sign-in, such as an order or an account, and for one that is empty without scripts."},"command":{"type":"string","description":"watch: a shell command whose output to compare, such as gh pr checks. It runs unattended, so it must only read."},"app":{"type":"string","description":"watch: an app to ask, by name, with app_tool and app_input."},"app_account":{"type":"string"},"app_tool":{"type":"string","description":"watch: one of the app's tools that only reads, such as a search for new items. Keep the input narrow."},"app_input":{"type":"object","description":"watch: the tool's inputs."},"pattern":{"type":"string","description":"watch: a regular expression that keeps only the parts worth comparing, so a clock or a counter does not count as a change."},"filter":{"type":"string","maxLength":300,"description":"kong_event, webhook, and watch: in plain words, which of them matter, such as a customer complaint."}},"required":["type"],"additionalProperties":false}`
	botRoutineSchema = `{"type":"object","properties":{"name":{"type":"string","maxLength":80,"description":"A short name the user will recognize, in their language."},"instruction":{"type":"string","description":"What you do on each run, complete on its own: the input, the steps, the result the user expects, what needs their approval first, and what to do when a source is missing."},"triggers":{"type":"array","minItems":1,"maxItems":8,"items":` + botTriggerSchema + `,"description":"What starts it; any one of them does."}},"additionalProperties":false}`
)

// routine manages the bot's own routines.
var schemaBotRoutine = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","save","pause","resume","test","delete"],"description":"list: your routines with their runs and next times. save: make one, or change one by its id. test: run it once now, with real effects."},"id":{"type":"string","description":"Which routine. Leave out to list, or to save a new one."},"routine":` + botRoutineSchema + `},"required":["action"],"additionalProperties":false}`)

// bot_offer proposes work or a routine the user did not ask for.
var schemaBotOffer = json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["work","routine"],"description":"work: something you could do for them now. routine: something you could do regularly or when something happens."},"title":{"type":"string","maxLength":120,"description":"What you offer, in one line, in their language."},"detail":{"type":"string","maxLength":600,"description":"Why now, and what they get, in a sentence or two."},"routine":` + botRoutineSchema + `},"required":["kind","title"],"additionalProperties":false}`)

// apps finds, adds, and describes the apps of the user's bots; app_call uses one.
var (
	schemaBotApps    = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","search","tools","add","connect","remove"],"description":"list: the apps you can use now. search: find apps to add. tools: what an app can do, with the inputs of each tool. add: add one the user asked for. connect: show the user the card to sign in. remove: take an app away, with its sign-ins, when the user asks."},"app":{"type":"string","description":"The app's name; for add, its catalog_id from a search."},"account":{"type":"string","description":"The label of one of the app's accounts, when it has several."},"query":{"type":"string","description":"search: a service or a kind of work, in English, such as calendar."},"tool":{"type":"string","description":"tools: a tool's name, or words to narrow the list."},"custom":{"type":"object","properties":{"name":{"type":"string","maxLength":60},"type":{"type":"string","enum":["remote","command"]},"url":{"type":"string","description":"remote: the https address of the MCP server."},"command":{"type":"string","description":"command: the program that starts the MCP server on this computer."},"args":{"type":"array","items":{"type":"string"}}},"additionalProperties":false,"description":"add: an MCP server that is not in the catalog. Never put keys in it; the user enters them on the app's page."}},"required":["action"],"additionalProperties":false}`)
	schemaBotAppCall = json.RawMessage(`{"type":"object","properties":{"app":{"type":"string","description":"The app's name."},"tool":{"type":"string","description":"The tool's exact name, from apps with action tools."},"arguments":{"type":"object","description":"The tool's inputs, as its schema says. Where one wants a file's content in base64, give {\"$file\":\"/path/to/file\"} and Kong fills it in."},"account":{"type":"string","description":"The label of one of the app's accounts, when it has several."},"recipient_name":{"type":"string","description":"When you write to a channel or a person by an ID: the name the user knows them by."}},"required":["app","tool"],"additionalProperties":false}`)
)

// secret_request asks the user for an API key and secret_run uses it.
var (
	schemaSecretRequest = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"The environment variable commands find it in, such as LINEAR_API_KEY."},"description":{"type":"string","maxLength":200,"description":"What it is and what you need it for, in the user's language."},"url":{"type":"string","description":"The https page where they get it."},"replace":{"type":"boolean","description":"Ask again because the saved one no longer works."}},"required":["name","description"],"additionalProperties":false}`)
	schemaSecretRun     = json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"The shell command. It finds each secret in the environment variable of that name; never print one."},"secrets":{"type":"array","items":{"type":"string"},"minItems":1,"description":"The names of the secrets it needs, and no others."},"reason":{"type":"string","maxLength":300,"description":"What it does, in a sentence."},"timeout_seconds":{"type":"integer","minimum":1,"maximum":600,"description":"120 by default."}},"required":["command","secrets"],"additionalProperties":false}`)
)

// personal_apps uses the apps of the user's own devices.
var schemaPersonalApps = json.RawMessage(`{"type":"object","properties":{"app":{"type":"string","enum":["calendar","contacts","reminders","health","location","alarms","home"]},"action":{"type":"string","description":"What to do, with its args. Times are such as 2027-01-31T09:00 in the device's time zone, days such as 2027-01-31.\ncalendar: calendars; list {from, to, query, calendar, limit}, the next 7 days by default; add {title, start, end, all_day, location, notes, url, calendar, alert_minutes}; change {id, and what changes}; delete {id}. Events that repeat or have guests are the user's to change.\ncontacts: find {query}, by name, email, phone, or company; list {offset, limit}.\nreminders: lists; list {list, query, done, due_before, limit}; add {title, due, notes, priority, list}; change {id, and what changes}; done {id, done}; delete {id}.\nhealth, read only: numbers {what, from, to, by}, the last 7 days by default, by day, week, or month; latest {what}; sleep {from, to}; workouts {from, to}. what is one or more of steps, walking_running_km, cycling_km, flights_climbed, active_kcal, exercise_minutes, heart_rate_bpm, resting_heart_rate_bpm, heart_rate_variability_ms, blood_oxygen_percent, breaths_per_minute, vo2_max, weight_kg, body_fat_percent, with commas between. A read of health numbers or sleep, location where, alarms list, or home list that names no device, and does not come while the phone is in front, is answered from the phone's last report on this computer and says when that was and whether it is stale; latest, workouts, and every action need the phone. Ask only for what the question needs, and keep no health data in your memory unless the user asks you to.\nlocation: where.\nalarms: list; alarm {time, title}, time as HH:MM, rings once within 24 hours; timer {seconds, title}; cancel {id}, only those you set.\nhome: list {room, query}; set {id, what, value}, where what is one of the names in list, such as on, brightness, target_temperature, lock, or door."},"args":{"type":"object","description":"The action's args."},"device":{"type":"string","description":"The device's name, when the user means a certain one. Kong picks one otherwise."}},"required":["app","action"],"additionalProperties":false}`)

func builtInBotToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolPersonalApps,
			Domain:        "bot",
			Action:        "personal_apps",
			Description:   "Use the user's own apps: Calendar, Contacts, and Reminders on their Mac; Health, Location, Alarms, and Home on their iPhone or iPad. Kong must be open there. On a phone they also work in a routine and while Kong is in the background there; Location in the background needs Always allowed. The phone reports Health, Location, the alarm list, and the Home accessory list to this computer every 15 to 30 minutes while Kong is open on it; when the phone is not in front, a read of those comes from that report, which says when the phone made it and whether it is stale. Setting or canceling an alarm and changing an accessory always need the phone. When one is not allowed yet, the user sees a card to allow it; a routine only reports that.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaPersonalApps,
			ExposeToModel: exposeInBotChat,
			ResolveRisk:   personalAppsRisk,
			TargetCheck:   TargetCallerSelf,
			// Kong asks for what needs the user itself, so an engine prompt would ask twice.
			NoEnginePrompt: true,
		},
		{
			Name:          ToolSecretRequest,
			Domain:        "bot",
			Action:        "secret_request",
			Description:   "Ask the user for an API key or another secret that is not a login or a card. They enter it in a card; you never see it.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaSecretRequest,
			ExposeToModel: exposeInBotSession,
			TargetCheck:   TargetCallerSelf,
			// The card is the question; a prompt before it would ask twice.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolSecretRun,
			Domain:        "bot",
			Action:        "secret_run",
			Description:   "Run a shell command that needs saved secrets, such as a call to an API. They are in its environment, and are taken out of what it prints.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaSecretRun,
			ExposeToModel: exposeInBotSession,
			TargetCheck:   TargetCallerSelf,
			// Kong asks for what needs the user itself, so an engine prompt would ask twice.
			NoEnginePrompt: true,
		},
		{
			Name:          ToolBotApps,
			Domain:        "bot",
			Action:        "apps",
			Description:   "List, find, add, describe, connect, or remove the apps you can use, such as mail, calendars, chat, issue trackers, and files.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotApps,
			ExposeToModel: exposeInBotSession,
			ResolveRisk:   botAppsRisk,
			TargetCheck:   TargetCallerSelf,
			// Kong asks for what needs the user itself, so an engine prompt would ask twice.
			NoEnginePrompt: true,
		},
		{
			Name:          ToolBotAppCall,
			Domain:        "bot",
			Action:        "app_call",
			Description:   "Use an app: run one of its tools. Text comes back as text; pictures and files are saved, and you get their paths. Mail and messages become a draft the user sends.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotAppCall,
			ExposeToModel: exposeInBotSession,
			TargetCheck:   TargetCallerSelf,
			// Kong asks for what needs the user itself, so an engine prompt would ask twice.
			NoEnginePrompt: true,
		},
		{
			Name:          ToolBotProgress,
			Domain:        "bot",
			Action:        "progress",
			Description:   "Text the user one line about a real milestone of long work: you found the options, or you hit a blocker. At most three reach them, minutes apart. Never for routine steps, and never for the result, which is your last message.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotProgress,
			ExposeToModel: exposeInBotWork,
			TargetCheck:   TargetCallerSelf,
			// It only lands in the bot's own chat.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolBotReport,
			Domain:        "bot",
			Action:        "report",
			Description:   "End a turn that a routine, a check-in, or Kong started (not the user): quietly, or with your message. Call it once, as the last step.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotReport,
			ExposeToModel: exposeInBotChat,
			TargetCheck:   TargetCallerSelf,
			// A report only lands in the bot's own chat; a prompt would stall the routine until someone answers.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolBotRoutine,
			Domain:        "bot",
			Action:        "routine",
			Description:   "List, save, pause, resume, test, or delete your routines: work you do on your own at set times or when something happens. Make one only when the user asks; otherwise suggest it with bot_offer. To tell them when something changes, use a watch, not a schedule, also where an older routine of yours did it otherwise. Saving a watch checks it once first, and what is there now counts as seen. Returns all your routines.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotRoutine,
			ExposeToModel: exposeInBotChat,
			ResolveRisk:   botRoutineRisk,
			TargetCheck:   TargetCallerSelf,
			// Kong asks for what needs the user itself, so an engine prompt would ask twice.
			NoEnginePrompt: true,
		},
		{
			Name:          ToolBotReact,
			Domain:        "bot",
			Action:        "react",
			Description:   "Put an emoji on the user's latest message. Use it when a message evokes genuine emotion (excitement, gratitude, humor, surprise), is funny or heartwarming, or when an acknowledgment needs no words; then the emoji can be your whole reply. Don't react to every message; neutral or factual ones need none.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotReact,
			ExposeToModel: exposeInBotChat,
			TargetCheck:   TargetCallerSelf,
			// It only shows in the bot's own chat.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:           ToolBotMemory,
			Domain:         "bot",
			Action:         "memory",
			Description:    "What you remember about your user and the people in their life: look something up, remember what they ask you to, or forget what they want forgotten. Kong also saves what they tell you about themselves by itself. Never a password, a key, or a card number.",
			Risk:           agentproto.CapabilityRiskWrite,
			CLIExposed:     false,
			InputSchema:    schemaBotMemory,
			ExposeToModel:  exposeInBotChat,
			TargetCheck:    TargetCallerSelf,
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolBotOffer,
			Domain:        "bot",
			Action:        "offer",
			Description:   "Offer the user a piece of work or a routine they did not ask for. They see a card and say yes or no; nothing happens until they do.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotOffer,
			ExposeToModel: exposeInBotChat,
			TargetCheck:   TargetCallerSelf,
			// The card is the question; a prompt before it would ask twice.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
	}
}

// botAppsRisk is write for a change to the user's apps.
func botAppsRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(args, &in) == nil && (in.Action == "add" || in.Action == "remove") {
		return agentproto.CapabilityRiskWrite
	}
	return agentproto.CapabilityRiskRead
}

// personalAppsRisk is read for looking. Where the user is and how they are
// count as a change.
func personalAppsRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		App    string `json:"app"`
		Action string `json:"action"`
	}
	if json.Unmarshal(args, &in) == nil && in.App != agentproto.DeviceLocation && in.App != agentproto.DeviceHealth && agentproto.DeviceActionLooks(in.Action) {
		return agentproto.CapabilityRiskRead
	}
	return agentproto.CapabilityRiskWrite
}

// botRoutineRisk is read for looking and write for a change.
func botRoutineRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(args, &in) == nil && in.Action == "list" {
		return agentproto.CapabilityRiskRead
	}
	return agentproto.CapabilityRiskWrite
}

// exposeInBotSession offers a tool in a bot's chat and in the work it started.
func exposeInBotSession(sess *agentproto.Session) bool { return sess != nil && sess.BotID != "" }

// exposeInBotChat offers a tool to the bot itself, not to the work it starts.
func exposeInBotChat(sess *agentproto.Session) bool {
	return sess != nil && sess.IsBotChat()
}

// exposeInBotWork offers a tool to the work a bot started, not to the bot.
func exposeInBotWork(sess *agentproto.Session) bool {
	return sess != nil && sess.IsBotWork()
}
