//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"
	"slices"

	"kong/internal/agentproto"
)

// say is how a bot speaks of its own accord: not at all, now, or at a better moment.
var schemaBotSay = json.RawMessage(`{"type":"object","properties":{"decision":{"type":"string","enum":["nothing","now","later"],"description":"nothing: the user has no use for it now; nothing is shown. now: they see text at once. later: Kong holds text until at, or until moment."},"text":{"type":"string","maxLength":16384,"description":"now and later: the message, written to the user as you would text it."},"subject":{"type":"string","maxLength":200,"description":"What it is about, as kind:id where you have one, such as session:ID, task:ID, mail:ID, url:ADDRESS, or file:PATH. Kong takes the message back when the user gets to that subject first."},"reason":{"type":"string","maxLength":300,"description":"Why this decision, in a sentence. The user can read it."},"at":{"type":"string","description":"later: a date and time with its offset, such as 2027-01-31T09:00:00+01:00."},"moment":{"type":"string","enum":["break","away","check_in"],"description":"later, instead of at. break: the next pause in what they do. away: once they left their computers. check_in: your next one."},"needs_you":{"type":"boolean","description":"now and later: they must act or decide."}},"required":["decision"],"additionalProperties":false}`)

// work gives a piece of work to a helper.
var schemaBotWork = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["start","tell","answer","stop","list"],"description":"start: give work to a helper. It has every tool and knows only what task says. tell: add to or correct what a helper does, or ask one that ended to go on. answer: pass what the user said on to a Workflow run that asks. stop: end one. list: your helpers and runs, and the Workflows there are."},"task":{"type":"string","description":"start: the whole job, complete on its own: the goal, all it has to know, what it may change, and how to tell it is done. tell: what to add."},"about":{"type":"string","maxLength":80,"description":"start: what it is about in a few words, in the user's language. They see it under your message."},"answer":{"type":"string","enum":["user","me"],"description":"start. user (default): its last message goes to the user as it is, under a quote of what they asked. me: it comes to you, and you say what matters."},"after":{"type":"array","items":{"type":"string"},"maxItems":4,"description":"start: ids of helpers it waits for. It begins with their answers."},"computer":{"type":"string","description":"start: one of the user's computers, by name, if the work belongs there."},"project":{"type":"string","description":"start: its project, by name, if any."},"workflow":{"type":"string","description":"start: a Workflow that does task in place of a helper, by name: steps that Kong checks, repeats until they hold, and asks the user about."},"grants_ok":{"type":"boolean","description":"start: the user agreed to its grants."},"exit":{"type":"string","description":"answer: one the run takes."},"id":{"type":"string","description":"tell, answer, stop: which one, or your own work."}},"required":["action"],"additionalProperties":false}`)

// glance is a small look at one thing.
var schemaBotGlance = json.RawMessage(`{"type":"object","properties":{"at":{"type":"string","enum":["calendar","reminders","sessions","session","tasks","devices","phone","file"],"description":"calendar and reminders: the user's own, on their Mac. sessions: their sessions on all computers, one line each, newest first. session: how one stands and its last message. tasks: their open tasks. devices: which of their devices are there. phone: what the phone last reported. file: one of your own files."},"id":{"type":"string","description":"session: its ID or exact title. file: its path in your folder."},"what":{"type":"string","description":"phone: health, location, alarms, or home."},"query":{"type":"string","description":"Words to narrow the list."},"from":{"type":"string","description":"calendar: the first day, such as 2027-01-31. Today by default."},"to":{"type":"string","description":"calendar: the last day. Seven days on by default."}},"required":["at"],"additionalProperties":false}`)

// recall searches what the bot and its user said earlier.
var schemaBotRecall = json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Words the message would have, in the language it was written in. Leave out for the latest."},"before":{"type":"string","description":"Only what was said before this date, such as 2027-01-31."},"limit":{"type":"integer","minimum":1,"maximum":40,"description":"How many messages, 12 by default."}},"additionalProperties":false}`)

// keep stores what the work of a routine knows for its next run.
var schemaBotKeep = json.RawMessage(`{"type":"object","properties":{"notes":{"type":"string","maxLength":6000,"description":"What the next one has to know, replacing the notes you were given: what you have seen, where you stopped, what you wait for."},"next_look":{"type":"string","description":"When the next one is worth it: a date and time with its offset, or minutes from now as a number. For a routine when that is not the usual time, for work of your bot when not at once."},"brought":{"type":"string","maxLength":400,"description":"Work of your bot: what this step brought that is new, in one or two sentences. Leave it out when nothing is."},"next_step":{"type":"string","maxLength":1200,"description":"Work of your bot, when it goes on: what the next step does, complete on its own."},"wait_for":{"type":"string","description":"With next_step: the ID of a session of the user it waits for."},"end":{"type":"string","enum":["finished","given_up"],"description":"Work of your bot, when it is over. finished: the user has something in hand, which brought names. given_up: it is not worth more, with the reason."},"reason":{"type":"string","maxLength":400,"description":"Why it is given up."},"commit":{"type":"string","maxLength":200,"description":"Work of your bot: what you changed in its own_copy is complete and the project's checks for it pass. Kong commits all of it there with this message."}},"additionalProperties":false}`)

var schemaBotCopy = json.RawMessage(`{"type":"object","properties":{"project":{"type":"string","description":"The project on this computer: its name or folder."},"subject":{"type":"string","maxLength":60,"description":"What you change, in two to five English words. It names the branch."}},"required":["project","subject"],"additionalProperties":false}`)

var schemaBotReact = json.RawMessage(`{"type":"object","properties":{"emoji":{"type":"string","maxLength":64,"description":"One emoji that fits the mood, such as 👍 ❤️ 🎉 😂 😢 😮 🔥 🤔 🙏 🥰 👌 🫡 💯."}},"required":["emoji"],"additionalProperties":false}`)

// bot_progress texts the user a milestone of work.
var schemaBotProgress = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","maxLength":400,"description":"One short line, written to the user, in their language."}},"required":["text"],"additionalProperties":false}`)

// bot_memory looks into and changes what a bot remembers about its user.
var schemaBotMemory = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["search","add","forget","note"],"description":"search: what you remember about them and the people in their life; leave query out for all of it, newest first. add: remember one thing. forget: remove one for good, by its id from search. note: write content as a line into one of your own files."},"query":{"type":"string","description":"search: words the memory would have, in the language they write in."},"content":{"type":"string","maxLength":600,"description":"add: one fact about them, complete on its own, with the date when it has one, in the language they write in."},"person":{"type":"string","maxLength":80,"description":"add: when the fact is about somebody in their life, that person's name."},"temporary":{"type":"boolean","description":"add: true for what is over some day, such as a trip or a deadline."},"id":{"type":"string","description":"forget: which one."},"file":{"type":"string","enum":["user","rules","heartbeat","guidance","notes"],"description":"note: user: what you know of them. rules: how they want you to work. heartbeat: what you look at when you wake on your own. guidance: what they want to hear of unasked, or not. notes: today's notes, the default."}},"required":["action"],"additionalProperties":false}`)

// botTriggerSchema and botRoutineSchema describe a routine, for routine and bot_offer.
const (
	botTriggerSchema = `{"type":"object","properties":{"type":{"type":"string","enum":["schedule","kong_event","webhook","watch"],"description":"schedule: at set times. kong_event: when something happens to the user's sessions or computers; a session a bot started never counts. webhook: when another service posts to an address the user gets from you. watch: when a web page, a command's output, or an app's answer changes; its checks cost nothing, so use it to hear of anything that changes, arrives, or is done, in mail and chat apps too."},"time_of_day":{"type":"string","description":"schedule: HH:MM in the time zone your instructions name."},"weekdays":{"type":"array","items":{"type":"integer","minimum":0,"maximum":6},"description":"schedule: 0 is Sunday. Leave out for every day."},"day":{"type":"integer","minimum":1,"maximum":31,"description":"schedule: once a month on this day, instead of weekdays."},"month":{"type":"integer","minimum":1,"maximum":12,"description":"schedule, with day: once a year, in this month."},"every_minutes":{"type":"integer","minimum":5,"description":"schedule: run this often instead, 60 or more. Take the slowest pace that serves. watch: how often to check, 10 by default, at least 15 for a web page."},"run_at":{"type":"string","description":"schedule: run once, then, such as 2027-01-31T09:00:00+01:00."},"events":{"type":"array","items":{"type":"string","enum":["session_finished","session_failed","session_waiting","device_online","device_offline"]},"description":"kong_event: which ones."},"session":{"type":"string","description":"kong_event: only this session, by ID or exact title."},"project":{"type":"string","description":"kong_event: only sessions in this project, by name."},"device":{"type":"string","description":"kong_event: only this computer, by name."},"url":{"type":"string","description":"watch: the page to compare."},"in_browser":{"type":"boolean","description":"watch with url: read it in your browser, with its sign-ins: for a page behind one, or one that is empty without scripts."},"command":{"type":"string","description":"watch: a shell command whose output to compare, such as gh pr checks. It runs unattended, so it must only read."},"app":{"type":"string","description":"watch: an app to ask, by name, with app_tool and app_input."},"app_account":{"type":"string"},"app_tool":{"type":"string","description":"watch: one of the app's tools that only reads, such as a search for new items."},"app_input":{"type":"object","description":"watch: the tool's inputs."},"pattern":{"type":"string","description":"watch: a regular expression that keeps only the parts worth comparing, so a clock does not count as a change."},"filter":{"type":"string","maxLength":300,"description":"kong_event, webhook, and watch: in plain words, which of them matter, such as a customer complaint."}},"required":["type"],"additionalProperties":false}`
	botRoutineSchema = `{"type":"object","properties":{"name":{"type":"string","maxLength":80,"description":"A short name the user will recognize, in their language."},"instruction":{"type":"string","description":"What a run does, complete on its own: the input, the steps, the result the user expects, and what needs their approval first."},"triggers":{"type":"array","minItems":1,"maxItems":8,"items":` + botTriggerSchema + `,"description":"What starts it; any one of them does."},"workflow":{"type":"string","description":"A Workflow each run starts in place of a helper, by name, with instruction as its task. none: a helper again."},"project":{"type":"string","description":"With workflow: the project it works in, by name."}},"additionalProperties":false}`
)

// routine manages the bot's own routines.
var schemaBotRoutine = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","enum":["list","save","pause","resume","test","delete"],"description":"save: make one, or change one by its id. test: run it once now, with real effects."},"id":{"type":"string","description":"Which routine. Leave out to list, or to save a new one."},"routine":` + botRoutineSchema + `},"required":["action"],"additionalProperties":false}`)

// bot_offer proposes work or a routine the user did not ask for.
var schemaBotOffer = json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["work","routine"],"description":"work: something you could do now. routine: regularly, or when something happens."},"title":{"type":"string","maxLength":120,"description":"What you offer, in one line of their language."},"detail":{"type":"string","maxLength":600,"description":"Why now, and what they get."},"routine":{"type":"object","description":"kind routine: shaped like the routine tool's. With the id of one you have: what changes, each whole."}},"required":["kind","title"],"additionalProperties":false}`)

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
	return slices.Concat(botHandsToolDecls(), botTalkToolDecls())
}

// botHandsToolDecls are the tools a bot's sessions act with: the user's apps,
// secrets, and a line about long work.
func botHandsToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolPersonalApps,
			Domain:        "bot",
			Action:        "personal_apps",
			Description:   "Use the user's own apps: Calendar, Contacts, and Reminders on their Mac; Health, Location, Alarms, and Home on their iPhone or iPad. Kong must be open there. On a phone they also work in a routine and while Kong is in the background there; Location in the background needs Always allowed. The phone reports Health, Location, the alarm list, and the Home accessory list to this computer every 15 to 30 minutes while Kong is open on it; when the phone is not in front, a read of those comes from that report, which says when the phone made it and whether it is stale. Setting or canceling an alarm and changing an accessory always need the phone. When one is not allowed yet, the user sees a card to allow it; a routine only reports that.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaPersonalApps,
			ExposeToModel: exposeInBotSession,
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
	}
}

// botTalkToolDecls are the tools a bot speaks, delegates, looks, remembers,
// and plans with.
func botTalkToolDecls() []ToolDecl {
	return []ToolDecl{
		{
			Name:          ToolBotSay,
			Domain:        "bot",
			Action:        "say",
			Description:   "Decide what the user hears of something they did not just ask for: nothing, now, or later at a better moment. A reply to their own message needs none. Kong holds what is for later, and hands a message back to you when they got to its subject first.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotSay,
			ExposeToModel: func(sess *agentproto.Session) bool { return exposeInBotSession(sess) && !inFlow(sess) },
			TargetCheck:   TargetCallerSelf,
			// It only lands in the bot's own chat; a prompt would stall work nobody watches.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolBotWork,
			Domain:        "bot",
			Action:        "work",
			Description:   "Your hands. You talk; a helper does: it reads sessions, mail, files, and pages, runs commands, uses the browser and the user's apps, and changes things. Start one for whatever takes doing, several for parts that do not depend on each other; Kong brings each answer when it is there.",
			Risk:          agentproto.CapabilityRiskWrite,
			CLIExposed:    false,
			InputSchema:   schemaBotWork,
			ExposeToModel: exposeInBotChat,
			TargetCheck:   TargetCallerSelf,
			// A helper is the bot's own; what it does is checked where it does it.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolBotGlance,
			Domain:        "bot",
			Action:        "glance",
			Description:   "A quick look at one thing, answered at once and in short. What needs reading at length is a helper's.",
			Risk:          agentproto.CapabilityRiskRead,
			CLIExposed:    false,
			InputSchema:   schemaBotGlance,
			ExposeToModel: exposeInBotChat,
			TargetCheck:   TargetCallerSelf,
			// It only reads, and only what the bot may read anyway.
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:           ToolBotRecall,
			Domain:         "bot",
			Action:         "recall",
			Description:    "Look up what you and the user said to each other earlier, in this conversation and the ones before it.",
			Risk:           agentproto.CapabilityRiskRead,
			CLIExposed:     false,
			InputSchema:    schemaBotRecall,
			ExposeToModel:  exposeInBotSession,
			TargetCheck:    TargetCallerSelf,
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:           ToolBotKeep,
			Domain:         "bot",
			Action:         "keep",
			Description:    "In work for a routine, and in work your bot took up itself: keep notes for the next run or step, and say when it is worth it. For the bot's own work also say what you brought and whether it goes on or is over. Kong gives the next one what you keep.",
			Risk:           agentproto.CapabilityRiskWrite,
			CLIExposed:     false,
			InputSchema:    schemaBotKeep,
			ExposeToModel:  exposeInBotWork,
			TargetCheck:    TargetCallerSelf,
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:           ToolBotCopy,
			Domain:         "bot",
			Action:         "own_copy",
			Description:    "Get a copy of a project of the user, on a branch of its own, to change code in. It is the only place where you may change code of theirs, and Kong commits there when you say commit with keep. The next steps go on in the same copy.",
			Risk:           agentproto.CapabilityRiskWrite,
			CLIExposed:     false,
			InputSchema:    schemaBotCopy,
			ExposeToModel:  isOwnStep,
			TargetCheck:    TargetCallerSelf,
			NoEnginePrompt: true,
			NoBotCheck:     true,
		},
		{
			Name:          ToolBotRoutine,
			Domain:        "bot",
			Action:        "routine",
			Description:   "Your routines: work a helper does at set times or when something happens. Make or change one only when the user asks; otherwise suggest it with bot_offer. When its runs mostly find nothing new, suggest a watch. Saving a watch checks it once; what is there now counts as seen.",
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
			Description:   "Put an emoji on the user's latest message, when it evokes real feeling or needs no words; then it can be your whole reply. Not on every message: neutral or factual ones need none.",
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
			Description:    "What you remember about your user and the people in their life. Kong also saves what they tell you about themselves by itself. Never a password, a key, or a card number.",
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
			Description:   "Offer the user a routine, a change to one, or work you may not do unasked. They see a card; nothing happens until they say yes.",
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
// Which of them the chat really gets is talkerTools.
func exposeInBotSession(sess *agentproto.Session) bool { return sess != nil && sess.BotID != "" }

// talkerTools are the only tools a bot has in its chat, where it talks. Its
// helpers do the rest (docs/specs/bot-runtime.md, section 4). A tool that is
// not named here is neither listed nor run for a bot's chat, whatever its own
// rule says, so a new tool is a helper's until somebody adds it here.
var talkerTools = map[string]bool{
	ToolBotWork: true, ToolBotSay: true, ToolBotGlance: true, ToolBotRecall: true,
	ToolBotMemory: true, ToolBotRoutine: true, ToolBotOffer: true, ToolBotReact: true,
	ToolBotLife: true, ToolBotPhoto: true, ToolBotVoice: true,
	// A hive is work given away too: the bot opens it, its members do the job,
	// and Kong tells the bot when it needs the user or ends.
	ToolRoomOpen: true, ToolRoomSay: true, ToolRoomRead: true,
}

// IsTalkerTool reports whether a bot has the tool in its chat.
func IsTalkerTool(name string) bool { return talkerTools[name] }

// stepTools are the only tools of Kong in a step of a bot's own work: those it
// reads with, and those it hands its work on with. What runs programs outside
// its lock, or installs, releases, and starts things, is not among them
// (docs/specs/bot-initiative.md, section 5). remote_exec only looks there.
var stepTools = map[string]bool{
	ToolBotSay: true, ToolBotKeep: true, ToolBotCopy: true, ToolBotRecall: true, ToolBotGlance: true,
	ToolSessionList: true, ToolSessionRead: true, ToolSessionSearch: true, ToolDeviceList: true, ToolRemoteExec: true, ToolWorkspaceSearch: true,
	ToolPersonalApps: true, ToolBotApps: true, ToolBotAppCall: true,
}

// isOwnStep reports a session that takes a step of its bot's own work.
func isOwnStep(sess *agentproto.Session) bool { return sess != nil && sess.IsOwnStep() }

// offered reports whether sess has the tool: by the tool's own rule, and for
// a bot's chat and a step of its own work by talkerTools and stepTools as well.
func (d ToolDecl) offered(sess *agentproto.Session) bool {
	if sess != nil && sess.IsBotChat() && !talkerTools[d.Name] || isOwnStep(sess) && !stepTools[d.Name] {
		return false
	}
	return d.ExposeToModel == nil || d.ExposeToModel(sess)
}

// exposeInBotChat offers a tool to the bot itself, not to the work it starts.
func exposeInBotChat(sess *agentproto.Session) bool {
	return sess != nil && sess.IsBotChat()
}

// exposeInBotWork offers a tool to the work a bot started, not to the bot, and
// not to the chats of a Workflow run: those answer their run.
func exposeInBotWork(sess *agentproto.Session) bool {
	return sess != nil && sess.IsBotWork() && !inFlow(sess)
}

// inFlow reports a chat that does a node of a Workflow run.
func inFlow(sess *agentproto.Session) bool {
	return sess.Lineage.Kind == agentproto.LineageKindFlowNode
}
