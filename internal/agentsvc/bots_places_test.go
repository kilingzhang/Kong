//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// tool is a Kong tool call of a bot's session, through the hook that every
// such call passes. It is safe to call from inside a scripted turn.
func (e *botEnv) tool(t *testing.T, sessionID, tool, args string) string {
	ctx := context.Background()
	raw, err := e.svc.BotToolCall(ctx, sessionID, tool, json.RawMessage(args), func(a json.RawMessage) (json.RawMessage, error) {
		return e.runTool(ctx, sessionID, tool, a)
	})
	if err != nil {
		t.Errorf("%s %s: %v", tool, args, err)
	}
	return string(raw)
}

// helperDoes gives a helper of the bot a turn that runs do, and waits until
// the helper is gone. A status other than "" has it end that way.
func (e *botEnv) helperDoes(t *testing.T, status string, do func(id string)) {
	t.Helper()
	step := botTurnStep{reply: "Read it.", status: status, during: do}
	if status == "failed" {
		step.errText = "the engine gave up"
	}
	e.driver.push(step)
	e.giveWork(t, e.bot.ChatSessionID, `{"action":"start","about":"Reading","task":"Read the release session."}`)
	e.noHelpers(t)
}

// routineDoes runs a routine once, in a helper whose turn runs do.
func (e *botEnv) routineDoes(t *testing.T, routineID string, do func(id string)) {
	t.Helper()
	n := len(e.detail(t, routineID).Runs)
	e.driver.push(botTurnStep{reply: "Looked.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}, during: do})
	if err := e.svc.TestBotRoutine(routineID); err != nil {
		t.Fatalf("TestBotRoutine: %v", err)
	}
	e.waitRuns(t, routineID, n+1)
	e.noHelpers(t)
}

// Kong keeps how far a bot has read each session. A helper's read begins
// after that place and says how much is new, so a long session is read once
// and afterwards only where it moved. A helper that fails leaves the place
// alone, and a routine has places of its own.
func TestHelperReadsOnlyWhatIsNew(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.innerTools()
	work := env.work.ID
	for i := 1; i <= 6; i++ {
		clerk.wrote(work, fmt.Sprintf("Question %d", i), fmt.Sprintf("Answer %d.", i))
	}
	read := `{"session_id":"` + work + `"}`
	var first, again, second string
	env.helperDoes(t, "", func(id string) {
		first = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read)
		again = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read)
	})
	mustContain(t, "the first read", first, "You have not read this before: 12 messages.", "Question 1", "Answer 6.")
	mustContain(t, "the same helper reading again", again, "Nothing new since you last read this")
	if strings.Contains(again, "Answer 6.") {
		t.Fatalf("the helper read the same messages twice:\n%s", again)
	}

	// The session moves by one turn: the next helper gets that turn alone.
	env.clock.Advance(10 * time.Minute)
	clerk.wrote(work, "Question 7", "Answer 7.")
	env.helperDoes(t, "", func(id string) { second = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read) })
	mustContain(t, "the second read", second, "2 messages new; 12 older, last read 10 min ago.", "Question 7", "Answer 7.")
	if strings.Contains(second, "Answer 6.") || strings.Contains(second, "Question 1") {
		t.Fatalf("the second read holds what was read before:\n%s", second)
	}

	// The bot's chat sees that it moved without reading it.
	clerk.wrote(work, "Question 8", "Answer 8.")
	raw, err := env.svc.HandleBotGlance(context.Background(), env.bot.ChatSessionID, json.RawMessage(`{"at":"session","id":"`+work+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "the chat's glance", string(raw), "It has moved since a helper of yours last read it", "Answer 8.")

	// A helper that fails has read nothing, as far as the next one is concerned.
	var failed, retried, nothing string
	env.helperDoes(t, "failed", func(id string) { failed = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read) })
	env.helperDoes(t, "", func(id string) { retried = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read) })
	for what, got := range map[string]string{"the helper that failed": failed, "the one after it": retried} {
		mustContain(t, what, got, "2 messages new; 14 older", "Answer 8.")
	}
	env.helperDoes(t, "", func(id string) { nothing = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read) })
	mustContain(t, "a read with nothing new", nothing, "Nothing new since you last read this")

	// A position the bot names itself is what it gets, and moves nothing back.
	var asked string
	env.helperDoes(t, "", func(id string) {
		asked = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, `{"session_id":"`+work+`","before_position":4}`)
	})
	mustContain(t, "older messages asked for", asked, "Answer 1.")
	if strings.Contains(asked, botAnswerNote) {
		t.Fatalf("Kong added words to a read the bot placed itself:\n%s", asked)
	}

	// A routine reads for itself: the first time it gets the newest part, with
	// what came before as the clerk's digest, written from those messages alone.
	r := env.addRoutine(t, "Release watch", schedule(agentproto.BotTrigger{TimeOfDay: "23:00"}))
	var own, next string
	env.routineDoes(t, r.ID, func(id string) {
		own = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, `{"session_id":"`+work+`","limit":2}`)
	})
	mustContain(t, "the routine's first read", own, "You have not read this before: the newest 2 messages below; 14 older", "What came before, written by Kong's clerk: "+clerk.digest, "Answer 8.")
	// The digest the chat's glance had written goes further already: it is
	// used as it is, and the clerk is not asked again.
	if n := len(clerk.asked("Write the digest of a working session")); n != 1 {
		t.Fatalf("the clerk wrote %d digests of one session that hardly moved", n)
	}
	// A session nobody asked about before gets its digest now, written from
	// the messages before the ones the helper reads, and from those alone.
	other, _, err := env.svc.CreateSession(env.work.ProjectID, "Old migration", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		clerk.wrote(other.ID, fmt.Sprintf("Step %d", i), fmt.Sprintf("Did step %d.", i))
	}
	env.routineDoes(t, r.ID, func(id string) {
		own = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, `{"session_id":"`+other.ID+`","limit":2}`)
	})
	mustContain(t, "the first read of another session", own, "the newest 2 messages below; 4 older", "What came before, written by Kong's clerk: "+clerk.digest, "Did step 3.")
	digests := clerk.asked("Its title: Old migration")
	if len(digests) != 1 || !strings.Contains(digests[0], "Did step 2.") || strings.Contains(digests[0], "Did step 3.") {
		t.Fatalf("the digest of what came before was written from:\n%s", strings.Join(digests, "\n---\n"))
	}
	clerk.wrote(work, "Question 9", "Answer 9.")
	env.routineDoes(t, r.ID, func(id string) { next = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read) })
	mustContain(t, "the routine's next read", next, "2 messages new; 16 older", "Answer 9.")
	if strings.Contains(next, "Answer 8.") {
		t.Fatalf("the routine read again what its last run read:\n%s", next)
	}
}

// A second look at a list says which entries changed, so a bot opens those
// and no others. What the user did about something comes with the answer that
// names it, once.
func TestHelperSeesWhatChangedAndWhatTheUserDid(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.innerTools()
	work := env.work.ID
	env.workTurn(t, clerk, "Ship it", "Shipped to staging.")
	list := `{"limit":20}`
	var first, second, third string
	env.helperDoes(t, "", func(id string) { first = env.tool(t, id, botToolSessionList, list) })
	mustContain(t, "the first look", first, "You have not looked at this list before", work)
	env.clock.Advance(5 * time.Minute)
	env.helperDoes(t, "", func(id string) { second = env.tool(t, id, botToolSessionList, list) })
	mustContain(t, "the second look", second, "Nothing in this list changed since you last looked, 5 min ago.")
	env.clock.Advance(5 * time.Minute)
	env.workTurn(t, clerk, "And production?", "Production waits for your yes.")
	env.helperDoes(t, "", func(id string) { third = env.tool(t, id, botToolSessionList, list) })
	mustContain(t, "the third look", third, "1 of 1 changed since you last looked", work, "Fix release script", ", moved")

	// The user opens the session and answers it. The next read says so, once.
	subject := agentproto.Subject(agentproto.SubjectSession, work)
	if err := env.svc.NoteUserTraces(agentproto.UserTraceInput{Traces: []agentproto.UserTrace{
		{Kind: agentproto.UserTraceOpened, Subject: subject, Detail: "Fix release script", Device: "Mac"},
		{Kind: agentproto.UserTraceAnswered, Subject: subject, Detail: "Fix release script", Device: "Mac"},
	}}); err != nil {
		t.Fatal(err)
	}
	read := `{"session_id":"` + work + `"}`
	var seen, twice string
	env.helperDoes(t, "", func(id string) {
		seen = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read)
		twice = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read)
	})
	mustContain(t, "the read after the user was there", seen, "What the user did about this lately:", "Mac")
	if strings.Contains(twice, "What the user did about this lately:") {
		t.Fatalf("the helper was told twice what the user did:\n%s", twice)
	}
	if err := env.svc.NoteUserTraces(agentproto.UserTraceInput{Traces: []agentproto.UserTrace{{Kind: "danced", Subject: subject}}}); err == nil {
		t.Fatal("an act Kong does not know was recorded")
	}
}

// The server sees itself what the user does in their sessions: writing,
// answering, stopping, marking read. A list that names such a session carries
// it. What an agent does with its tools, and talk with a bot, are no such acts.
func TestServerSeesWhatTheUserDoes(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.innerTools()
	work := env.work.ID
	subject := agentproto.Subject(agentproto.SubjectSession, work)
	acts := func() []string {
		var kinds []string
		for _, tr := range env.svc.BotAttention().Traces {
			if tr.Subject == subject {
				kinds = append(kinds, tr.Kind)
			}
		}
		return kinds
	}
	ctx := context.Background()
	env.svc.NoteUserActed(agentsvcAgentCall(ctx), agentproto.UserTraceStopped, work)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceMarked, env.bot.ChatSessionID)
	if got := env.svc.BotAttention().Traces; len(got) != 0 {
		t.Fatalf("an agent's call, or reading the bot's chat, counts as an act of the user: %+v", got)
	}
	clerk.wrote(work, "Ship it", "Shipped.")
	env.driver.push(botTurnStep{reply: "Shipped."})
	if _, err := env.svc.StartTurnWithClientMessageID(ctx, work, "Ship it", agentproto.TurnOptions{ClientMessageID: "m-ship"}); err != nil {
		t.Fatal(err)
	}
	waitForSessionIdle(t, env.svc, work)
	env.clock.Advance(3 * time.Minute)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceAnswered, work)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceAnswered, work) // the same act twice within moments is one
	if got := acts(); len(got) != 2 || got[0] != agentproto.UserTraceAnswered || got[1] != agentproto.UserTraceWrote {
		t.Fatalf("the acts Kong saw = %q", got)
	}
	var list string
	env.helperDoes(t, "", func(id string) { list = env.tool(t, id, botToolSessionList, `{"limit":20}`) })
	mustContain(t, "a list that names the session", list, "What the user did about this lately:", "Fix release script")
	mustContain(t, "what a helper begins with", env.driver.lastPrompt(), "What they did lately, newest last:")

	// With the sense off, Kong records nothing more, and can forget what it has.
	env.svc.SetBotSenses(agentproto.BotAttentionSetInput{Senses: agentproto.BotSenses{ActsOff: true}})
	env.clock.Advance(3 * time.Minute)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceStopped, work)
	if got := acts(); len(got) != 2 {
		t.Fatalf("with the sense off Kong recorded %q", got)
	}
	if err := env.svc.ClearBotAttention(); err != nil || len(env.svc.BotAttention().Traces) != 0 {
		t.Fatalf("after clearing: %v, %+v", err, env.svc.BotAttention().Traces)
	}
}

func agentsvcAgentCall(ctx context.Context) context.Context { return AsAgentCall(ctx) }

// The apps say what is in front and how busy the user is. A bot reads it in
// the situation, what stayed in front long enough becomes an act, and on the
// bot's own computer the screen memory names the app in front outside Kong.
func TestAppsSayWhatIsInFront(t *testing.T) {
	env, _ := newClerkEnv(t)
	work := agentproto.Subject(agentproto.SubjectSession, env.work.ID)
	seq := uint64(0)
	report := func(change func(*agentproto.BotPresenceInput)) {
		seq++
		in := agentproto.BotPresenceInput{ClientID: "mac", Platform: "darwin", Device: "Mac", Seq: seq, Here: true, SameComputer: true}
		change(&in)
		env.svc.SetBotPresence(in)
	}
	situation := func() string { return env.svc.BotAttention().Situation }
	looked := func() []string {
		var out []string
		for _, tr := range env.svc.BotAttention().Traces {
			if tr.Kind == agentproto.UserTraceOpened {
				out = append(out, tr.Subject)
			}
		}
		return out
	}
	onWork := func(in *agentproto.BotPresenceInput) {
		in.Focused, in.Pace = true, agentproto.UserPaceSteady
		in.Front = agentproto.UserFront{Subject: work, Title: "Fix release script", SinceMs: env.clock.Now().UnixMilli()}
	}
	report(onWork)
	mustContain(t, "the situation with a session in front", situation(), "at Mac, on Fix release script ("+work+")", "They type steadily")

	// A glance of two seconds is no look; half a minute is.
	env.clock.Advance(2 * time.Second)
	report(func(in *agentproto.BotPresenceInput) { in.Focused = true })
	if got := looked(); len(got) != 0 {
		t.Fatalf("a glance counted as a look: %q", got)
	}
	report(onWork)
	env.clock.Advance(30 * time.Second)
	chat := agentproto.UserFront{Subject: agentproto.Subject(agentproto.SubjectBot, env.bot.ID), Title: env.bot.Name, SinceMs: env.clock.Now().UnixMilli()}
	report(func(in *agentproto.BotPresenceInput) { in.Focused, in.BotID, in.Front = true, env.bot.ID, chat })
	if got := looked(); len(got) != 1 || got[0] != work {
		t.Fatalf("what the user looked at = %q", got)
	}
	// Being in the bot's own chat is talk, not an act about anything.
	env.clock.Advance(30 * time.Second)
	report(func(in *agentproto.BotPresenceInput) {})
	if got := looked(); len(got) != 1 {
		t.Fatalf("the bot's chat counted as something looked at: %q", got)
	}
	if text := situation(); strings.Contains(text, " on ") && strings.Contains(text, "Safari") {
		t.Fatalf("without screen memory Kong named an app: %s", text)
	}

	// Screen memory is on: its span under way says which app is in front.
	dir := env.svc.bots.screen.watch.Dir
	if dir == "" {
		t.Fatal("the screen memory has no folder")
	}
	span := func(events ...agentproto.ActivityLine) {
		now := env.clock.Now().UnixMilli()
		raw, _ := json.Marshal(agentproto.ActivitySpan{
			ID: "span-1", StartMs: now - 60_000, EndMs: now, Events: events,
			Titles: []agentproto.ActivityLine{{AtMs: now - 20_000, App: "Safari", Text: "Flights to Lisbon"}},
		})
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "span.json"), raw, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	at := env.clock.Now().UnixMilli()
	span(agentproto.ActivityLine{AtMs: at - 50_000, App: "Kong", Text: "focus"}, agentproto.ActivityLine{AtMs: at - 20_000, App: "Safari", Text: "focus"}, agentproto.ActivityLine{AtMs: at - 5_000, App: "Safari", Text: "key"})
	report(func(in *agentproto.BotPresenceInput) {})
	mustContain(t, "the situation outside Kong", situation(), "at Mac, on Safari Flights to Lisbon")

	// Another computer's app does not get this computer's screen.
	report(func(in *agentproto.BotPresenceInput) { in.SameComputer = false })
	if text := situation(); strings.Contains(text, "Safari") {
		t.Fatalf("an app elsewhere was given this computer's screen: %s", text)
	}
	// An app the user hides from screen memory is not named either.
	span(agentproto.ActivityLine{AtMs: at - 5_000, App: "Notes", Text: "hidden"})
	report(func(in *agentproto.BotPresenceInput) {})
	if text := situation(); strings.Contains(text, "Notes") || strings.Contains(text, "Safari") {
		t.Fatalf("a hidden app was named: %s", text)
	}
	// With the sense off nothing outside Kong is named.
	span(agentproto.ActivityLine{AtMs: at - 5_000, App: "Safari", Text: "focus"})
	env.svc.SetBotSenses(agentproto.BotAttentionSetInput{Senses: agentproto.BotSenses{OutsideOff: true}})
	report(func(in *agentproto.BotPresenceInput) {})
	if text := situation(); strings.Contains(text, "Safari") {
		t.Fatalf("with the sense off Kong named the app: %s", text)
	}
}

// A session on another computer is read like one here: only what is new,
// with a digest of what came before that is kept on its own computer, and
// with what the user did about it there.
func TestHelperReadsASessionOnAnotherComputer(t *testing.T) {
	env, clerk := newClerkEnv(t)
	env.innerTools()
	const there = "sess-0123456789abcdef"
	count := 40
	var asked []string
	env.svc.SetSessionDirectory(SessionDirectory{
		Self: "home",
		Computers: func() []SessionComputer {
			return []SessionComputer{{HostID: "studio", Name: "Studio", Online: true, Sessions: []agentproto.Session{{ID: there, Title: "Ship the phone app", Status: "idle"}}}}
		},
		Call: func(_ context.Context, device string, in agentproto.SessionToolInput) (json.RawMessage, error) {
			if device != "studio" || in.Tool != agentproto.CtrlMCPToolSessionRead {
				return nil, fmt.Errorf("unexpected call %s on %s", in.Tool, device)
			}
			asked = append(asked, string(in.Args))
			var req ThreadReadRequest
			if err := json.Unmarshal(in.Args, &req); err != nil {
				return nil, err
			}
			limit := req.Limit
			if limit <= 0 {
				limit = 20
			}
			lo, hi := 0, count // positions lo..hi-1
			if req.BeforePosition != nil {
				hi = min(hi, *req.BeforePosition)
			}
			res := ThreadReadResult{Thread: ThreadReadSummary{ThreadID: there, Title: "Ship the phone app", ItemCount: count}, Items: []ThreadReadItem{}}
			if req.AfterPosition != nil {
				lo = *req.AfterPosition + 1
				if hi-lo > limit {
					hi, res.HasMore = lo+limit, true
				}
			} else if hi-lo > limit {
				lo = hi - limit
			}
			for pos := lo; pos < hi; pos++ {
				res.Items = append(res.Items, ThreadReadItem{Position: pos, Role: "assistant", Type: "assistant", Text: fmt.Sprintf("Step %d is done.", pos)})
			}
			return json.Marshal(res)
		},
	})
	kept := map[string]agentproto.SessionDigest{}
	env.svc.SetBotComputers(BotComputers{
		Digest: func(_ context.Context, id, sessionID string) (agentproto.SessionDigest, bool, error) {
			d, ok := kept[id+"/"+sessionID]
			return d, ok, nil
		},
		PutDigest: func(_ context.Context, id string, d agentproto.SessionDigest) error {
			kept[id+"/"+d.SessionID] = d
			return nil
		},
	})
	read := `{"session_id":"` + there + `"}`
	var first, again string
	env.helperDoes(t, "", func(id string) {
		first = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read)
		again = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read)
	})
	mustContain(t, "the first read", first, "You have not read this before", "Step 39 is done.", "What came before, written by Kong's clerk: "+clerk.digest, `"computer":"Studio"`)
	mustContain(t, "reading again", again, "Nothing new since you last read this")
	if d := kept["studio/"+there]; d.Text != clerk.digest || d.Position != 19 {
		t.Fatalf("the digest kept on the session's computer = %+v", d)
	}
	wrote := clerk.asked("Write the digest of a working session")
	if len(wrote) != 1 {
		t.Fatalf("the clerk wrote %d digests", len(wrote))
	}
	mustContain(t, "what the clerk read", wrote[0], "Step 0 is done.", "Step 5 is done.", "Step 19 is done.")
	if strings.Contains(wrote[0], "Step 20 is done.") {
		t.Fatalf("the clerk read what the helper reads itself:\n%s", wrote[0])
	}

	// It moves by two messages, and the user answers in it over there.
	count = 42
	env.clock.Advance(10 * time.Minute)
	act, _ := json.Marshal(agentproto.UserTrace{AtMs: env.clock.Now().UnixMilli(), Device: "Studio", Kind: agentproto.UserTraceAnswered, Subject: agentproto.Subject(agentproto.SubjectSession, there), Detail: "Ship the phone app"})
	if err := env.svc.peerNoteHandler(agentproto.PeerNoteUserTrace)(context.Background(), "studio", act); err != nil {
		t.Fatal(err)
	}
	asked = nil
	var second string
	env.helperDoes(t, "", func(id string) { second = env.tool(t, id, agentproto.CtrlMCPToolSessionRead, read) })
	mustContain(t, "the second read", second, "2 messages new; 40 older, last read 10 min ago.", "Step 41 is done.", "What the user did about this lately:", "on Studio: answered what was asked in Ship the phone app")
	if strings.Contains(second, "Step 39 is done.") {
		t.Fatalf("the second read holds what was read before:\n%s", second)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], `"after_position":39`) {
		t.Fatalf("the other computer was asked %q", asked)
	}
	if n := len(clerk.asked("Write the digest of a working session")); n != 1 {
		t.Fatalf("the clerk wrote %d digests for two new messages", n)
	}
}

// A bot's notice is taken back from every device once the user got to what
// it was about, and the message counts as acted on. A notice about something
// else stays.
func TestNoticeGoesOnceItsSubjectWasOpened(t *testing.T) {
	env, _ := newClerkEnv(t)
	work := env.work.ID
	ctx := context.Background()
	env.svc.SetBotPresence(desktop("mac", nil))
	tells := func(text, subject string) {
		t.Helper()
		n := len(env.seenNotices())
		args, _ := json.Marshal(agentproto.BotSay{Decision: agentproto.BotSayNow, Text: text, Subject: subject})
		if _, err := env.svc.HandleBotSay(ctx, env.bot.ChatSessionID, args); err != nil {
			t.Fatal(err)
		}
		botWait(t, "the notice about "+text, func() bool {
			all := env.seenNotices()
			return len(all) > n && all[len(all)-1].Text == text
		})
	}
	tells("The release session waits for your approval.", agentproto.Subject(agentproto.SubjectSession, work))
	n := len(env.seenNotices())
	env.svc.NoteUserActed(ctx, agentproto.UserTraceAnswered, work)
	botWait(t, "the notice to go", func() bool { all := env.seenNotices(); return len(all) == n+1 && all[n].Clear })
	said, err := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: agentproto.BotSayingSaid})
	if err != nil || len(said) != 1 || said[0].Taken != agentproto.BotTakenActed {
		t.Fatalf("how the message was taken = %+v, %v", said, err)
	}

	tells("Your flight is delayed by an hour.", "url:https://example.com/flight")
	n = len(env.seenNotices())
	env.clock.Advance(3 * time.Minute)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceStopped, work)
	time.Sleep(60 * time.Millisecond)
	if all := env.seenNotices(); len(all) != n {
		t.Fatalf("a notice about something else was taken back: %+v", all[n:])
	}
}

// What a bot said of its own accord in its chat counts as answered when the
// user writes back soon, as opened when they read the chat, and as left when
// a day goes by without either.
func TestOwnMessagesAreAnsweredOpenedOrLeft(t *testing.T) {
	env, _ := newClerkEnv(t)
	ctx := context.Background()
	chat := env.bot.ChatSessionID
	says := func(text string) {
		t.Helper()
		args, _ := json.Marshal(agentproto.BotSay{Decision: agentproto.BotSayNow, Text: text, Subject: "url:https://example.com/" + text})
		if _, err := env.svc.HandleBotSay(ctx, chat, args); err != nil {
			t.Fatal(err)
		}
	}
	taken := func() map[string]string {
		t.Helper()
		said, err := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: agentproto.BotSayingSaid})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, v := range said {
			out[v.Text] = v.Taken
		}
		return out
	}
	says("first")
	env.clock.Advance(5 * time.Minute)
	env.svc.noteBotUserMessage(ctx, chat, "thanks, on it", "msg-1", nil)
	says("second")
	env.clock.Advance(2 * time.Hour)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceMarked, chat)
	says("third")
	env.clock.Advance(2 * time.Hour)
	if got := taken(); got["first"] != agentproto.BotTakenAnswered || got["second"] != agentproto.BotTakenOpened || got["third"] != "" {
		t.Fatalf("taken = %v", got)
	}
	env.clock.Advance(23 * time.Hour)
	if got := taken(); got["third"] != agentproto.BotTakenLeft || got["first"] != agentproto.BotTakenAnswered {
		t.Fatalf("a day later, taken = %v", got)
	}
	if lines := strings.Join(env.svc.echoOfLastDays(), "\n"); !strings.Contains(lines, "they left it unread") || !strings.Contains(lines, "they answered") {
		t.Fatalf("what Kong learns from:\n%s", lines)
	}
	// What the user says about a message themselves stays.
	said, _ := env.svc.BotSayings(agentproto.BotSayingsInput{BotID: env.bot.ID, State: agentproto.BotSayingSaid})
	for _, v := range said {
		if v.Text == "third" {
			if err := env.svc.ReactToBotSaying(agentproto.BotSayingReactInput{BotID: env.bot.ID, ID: v.ID, Taken: agentproto.BotTakenUnneeded}); err != nil {
				t.Fatal(err)
			}
		}
	}
	env.svc.NoteUserActed(ctx, agentproto.UserTraceMarked, chat)
	if got := taken(); got["third"] != agentproto.BotTakenUnneeded {
		t.Fatalf("after calling it not needed and reading the chat, taken = %v", got)
	}
}

// What a computer without the primary bot sees the user do goes to the bot's
// computer, once per act and thing in a while, and is an act there.
func TestActsTravelToThePrimaryBot(t *testing.T) {
	env, _ := newClerkEnv(t)
	work := env.work.ID
	ctx := context.Background()
	// The bot's computer takes what another one saw.
	seen := agentproto.UserTrace{AtMs: env.clock.Now().UnixMilli(), Device: "Studio", Kind: agentproto.UserTraceWrote, Subject: "session:sess-elsewhere", Detail: "Plan the trip"}
	raw, _ := json.Marshal(seen)
	if err := env.svc.peerNoteHandler(agentproto.PeerNoteUserTrace)(ctx, "studio", raw); err != nil {
		t.Fatal(err)
	}
	if got := env.svc.BotAttention().Traces; len(got) != 1 || got[0].Device != "Studio" || got[0].Subject != seen.Subject {
		t.Fatalf("what the bot's computer kept = %+v", got)
	}
	mustContain(t, "the situation", env.svc.BotAttention().Situation, "on Studio: wrote in Plan the trip (session:sess-elsewhere)")
	if err := env.svc.peerNoteHandler(agentproto.PeerNoteUserTrace)(ctx, "studio", json.RawMessage(`{"kind":"made_up","subject":"session:x"}`)); err != nil || len(env.svc.BotAttention().Traces) != 1 {
		t.Fatalf("an unknown kind of act was kept: %v", err)
	}

	// Without the primary bot here, the act goes to its computer.
	if err := env.svc.DeleteBot(ctx, env.bot.ID); err != nil {
		t.Fatal(err)
	}
	env.svc.SetBotDevices(func() []BotDevice {
		return []BotDevice{{HostID: "me", Name: "Desk", Online: true, Self: true}, {HostID: "studio", Name: "Studio", Online: true}}
	})
	env.svc.SetBotComputers(BotComputers{HasPrimary: func(_ context.Context, id string) (bool, error) { return id == "studio", nil }})
	env.clock.Advance(primaryHomeFor + time.Minute)
	sent := func() []agentproto.UserTrace {
		rows, err := env.svc.db.ListPeerNotes("studio", 10)
		if err != nil {
			t.Fatal(err)
		}
		var out []agentproto.UserTrace
		for _, r := range rows {
			if r.Kind != agentproto.PeerNoteUserTrace {
				continue
			}
			var tr agentproto.UserTrace
			if err := json.Unmarshal([]byte(r.BodyJSON), &tr); err != nil {
				t.Fatal(err)
			}
			out = append(out, tr)
		}
		return out
	}
	env.svc.NoteUserActed(ctx, agentproto.UserTraceAnswered, work)
	botWait(t, "the act to go", func() bool { return len(sent()) == 1 })
	if got := sent()[0]; got.Kind != agentproto.UserTraceAnswered || got.Subject != agentproto.Subject(agentproto.SubjectSession, work) || got.Detail != "Fix release script" || got.AtMs == 0 {
		t.Fatalf("the act that went = %+v", got)
	}
	env.svc.NoteUserActed(ctx, agentproto.UserTraceAnswered, work)
	env.svc.NoteUserActed(agentsvcAgentCall(ctx), agentproto.UserTraceStopped, work)
	env.clock.Advance(3 * time.Minute)
	env.svc.NoteUserActed(ctx, agentproto.UserTraceStopped, work)
	botWait(t, "the next act to go", func() bool { return len(sent()) == 2 })
	if got := sent(); got[1].Kind != agentproto.UserTraceStopped {
		t.Fatalf("the acts that went = %+v", got)
	}
}

// What the user says they want to hear of is written into the guidance at
// once, for every bot. Once a night the clerk adds what it learns from how
// they took the bots' messages, and leaves the user's own lines alone.
func TestEchoBecomesGuidance(t *testing.T) {
	env, clerk := newClerkEnv(t)
	chat := env.bot.ChatSessionID
	if g := env.svc.BotGuidance(); g.Edited || !strings.Contains(g.Text, "Restraint:") {
		t.Fatalf("the guidance a bot begins with = %+v", g)
	}
	if _, err := env.svc.HandleBotMemory(chat, json.RawMessage(`{"action":"note","file":"guidance","content":"Never tell me about green CI runs."}`)); err != nil {
		t.Fatal(err)
	}
	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the bot's block", block, botGuidancePart, "- Never tell me about green CI runs.", "Restraint:")

	// Seven messages, taken one way or the other.
	for i := range 7 {
		subject := agentproto.Subject(agentproto.SubjectURL, fmt.Sprintf("https://ci.example/run/%d", i))
		raw, err := env.svc.HandleBotSay(context.Background(), chat, json.RawMessage(fmt.Sprintf(`{"decision":"now","text":"CI run %d is green.","subject":%q}`, i, subject)))
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(raw, &out)
		env.clock.Advance(time.Minute)
		if i%2 == 0 {
			if err := env.svc.ReactToBotSaying(agentproto.BotSayingReactInput{BotID: env.bot.ID, ID: out.ID, Taken: agentproto.BotTakenUnneeded}); err != nil {
				t.Fatal(err)
			}
		} else if err := env.svc.NoteUserTraces(agentproto.UserTraceInput{Traces: []agentproto.UserTrace{{Kind: agentproto.UserTracePutAway, Subject: subject}}}); err != nil {
			t.Fatal(err)
		}
	}
	botWait(t, "the messages in the chat", func() bool { return len(env.reports()) == 7 })
	block, _ = env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "how they took it, on the desk", block, "they called it not needed: CI run 6 is green.", "they put it away unread: CI run 5 is green.")

	// Before four at night nothing is learned; after it, once.
	clerk.echo = "- They do not want to hear of CI runs that went well.\n- A failure is worth a word.\nSome other text."
	env.later(10 * time.Hour) // 19:07
	if n := len(clerk.asked("sent them without being asked")); n != 0 {
		t.Fatalf("the clerk looked %d times before the night", n)
	}
	env.later(10 * time.Hour) // 05:07 the next day
	botWait(t, "the learned lines", func() bool { return strings.Contains(env.svc.BotGuidance().Text, "A failure is worth a word.") })
	g := env.svc.BotGuidance().Text
	mustContain(t, "the guidance", g, "- Never tell me about green CI runs.", botEchoLearned+"\n- They do not want to hear of CI runs that went well.\n- A failure is worth a word.")
	if strings.Contains(g, "Some other text") {
		t.Fatalf("the guidance took more than the advice:\n%s", g)
	}
	asked := clerk.asked("sent them without being asked")
	if len(asked) != 1 {
		t.Fatalf("the clerk looked %d times", len(asked))
	}
	mustContain(t, "what the clerk read", asked[0], "they called it not needed (about a url): CI run 6 is green.", "they put it away unread")
	env.later(time.Hour)
	if n := len(clerk.asked("sent them without being asked")); n != 1 {
		t.Fatalf("the clerk looked %d times in one night", n)
	}

	// The next night replaces the learned lines and keeps the user's own.
	clerk.echo = "- Only failures."
	env.later(24 * time.Hour)
	botWait(t, "the new lines", func() bool { return strings.Contains(env.svc.BotGuidance().Text, "- Only failures.") })
	if g := env.svc.BotGuidance().Text; strings.Contains(g, "A failure is worth a word.") || !strings.Contains(g, "- Never tell me about green CI runs.") || strings.Count(g, botEchoLearned) != 1 {
		t.Fatalf("after the second night:\n%s", g)
	}
	// Empty text puts Kong's own guidance back.
	if g, err := env.svc.SetBotGuidance(""); err != nil || g.Edited {
		t.Fatalf("after putting it back: %+v, %v", g, err)
	}
}

// Whatever a tool returns, a bot's chat gets at most a page of it, and the
// rest is a file a helper can read. A helper gets all of it.
func TestLongAnswersAreCutForTheChat(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	long, _ := json.Marshal(map[string]string{"text": strings.Repeat("All of the log. ", 600)})
	big := func(sessionID string) string {
		raw, err := env.svc.BotToolCall(context.Background(), sessionID, "task", nil, func(json.RawMessage) (json.RawMessage, error) { return long, nil })
		if err != nil {
			t.Errorf("tool: %v", err)
		}
		return string(raw)
	}
	got := big(env.bot.ChatSessionID)
	var out struct {
		Note      string `json:"about_this_answer"`
		Beginning string `json:"beginning"`
	}
	if err := json.Unmarshal([]byte(got), &out); err != nil || len([]rune(got)) > 4400 || !strings.Contains(out.Beginning, "All of the log.") {
		t.Fatalf("the chat got %d characters: %v\n%.300s", len([]rune(got)), err, got)
	}
	mustContain(t, "the note", out.Note, fmt.Sprintf("This answer has %d characters", len([]rune(string(long)))), "A helper can read it.")
	_, path, _ := strings.Cut(out.Note, "The whole of it is in ")
	path = strings.TrimSuffix(path, ". A helper can read it.")
	if kept, err := os.ReadFile(path); err != nil || string(kept) != string(long) {
		t.Fatalf("the whole answer at %q: %v", path, err)
	}
	var whole string
	env.helperDoes(t, "", func(id string) { whole = big(id) })
	if whole != string(long) {
		t.Fatalf("a helper got %d of %d characters", len(whole), len(long))
	}
	// A session that is no bot's is left alone.
	if plain := big(env.work.ID); plain != string(long) {
		t.Fatal("the hook changed the answer of an ordinary session")
	}
}

// A routine's helper keeps notes for the next run and says when the next look
// is worth it. Kong hands the notes on and holds the schedule back until then.
func TestRoutineKeepsNotesAndItsNextLook(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	r := env.addRoutine(t, "CI watch", schedule(agentproto.BotTrigger{EveryMinutes: 90}))
	keep := func(id, args string) (string, error) {
		raw, err := env.svc.HandleBotKeep(context.Background(), id, json.RawMessage(args))
		return string(raw), err
	}
	var kept string
	env.routineDoes(t, r.ID, func(id string) {
		out, err := keep(id, `{"notes":"Build 41 was red, 42 runs.","next_look":240}`)
		if err != nil {
			t.Errorf("keep: %v", err)
		}
		kept = out
		for _, bad := range []string{`{}`, `{"next_look":-5}`, `{"next_look":"2020-01-01T09:00:00+01:00"}`} {
			if _, err := keep(id, bad); err == nil {
				t.Errorf("keep %s was accepted", bad)
			}
		}
	})
	mustContain(t, "what keep answers", kept, "The next run begins with them.", "No schedule or watch starts it before 2026-12-14 13:00")
	prompts := len(env.driver.allPrompts())

	// Its schedule comes up twice within the four hours and starts nothing.
	env.later(90 * time.Minute)
	env.later(90 * time.Minute)
	env.noPrompts(t, prompts, "its look is held back")
	if runs := env.detail(t, r.ID).Runs; len(runs) != 1 {
		t.Fatalf("%d runs while its look was held back", len(runs))
	}

	// After that it runs again, and begins with the notes.
	env.driver.push(botTurnStep{reply: "Build 42 is green.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}})
	env.later(90 * time.Minute)
	env.waitRuns(t, r.ID, 2)
	mustContain(t, "the next run's prompt", env.driver.lastPrompt(), "What its last run kept for this one:\nBuild 41 was red, 42 runs.", "- Its schedule.")

	// The user can still start it meanwhile, and work no routine started has nothing to keep.
	env.routineDoes(t, r.ID, func(id string) {
		if _, err := keep(id, `{"next_look":600}`); err != nil {
			t.Errorf("keep: %v", err)
		}
	})
	env.routineDoes(t, r.ID, func(string) {})
	env.helperDoes(t, "", func(id string) {
		if _, err := keep(id, `{"notes":"x"}`); err == nil {
			t.Error("a helper that works for no routine kept notes with one")
		}
	})
	if _, err := keep(env.bot.ChatSessionID, `{"notes":"x"}`); err == nil {
		t.Fatal("the bot's chat kept notes with a routine")
	}
}

// By time alone a routine runs at most once an hour, whatever its schedule says.
func TestRoutineRestsAnHour(t *testing.T) {
	env := newBotEnv(t, nil)
	env.noCheckIns(t)
	r := env.addRoutine(t, "Twice",
		schedule(agentproto.BotTrigger{TimeOfDay: "09:30"}),
		schedule(agentproto.BotTrigger{TimeOfDay: "09:50"}),
		schedule(agentproto.BotTrigger{TimeOfDay: "10:40"}))
	quiet := botTurnStep{reply: "Nothing.", say: &agentproto.BotSay{Decision: agentproto.BotSayNothing}}
	env.driver.push(quiet)
	env.later(30 * time.Minute)
	env.waitRuns(t, r.ID, 1)
	env.later(20 * time.Minute)
	env.noPrompts(t, 1, "twenty minutes after its last run")
	env.driver.push(quiet)
	env.later(50 * time.Minute)
	env.waitRuns(t, r.ID, 2)
}
