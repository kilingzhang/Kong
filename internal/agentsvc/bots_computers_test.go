//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"
	"kong/internal/kongproto"
)

// otherComputers is a laptop and an old computer next to the bots' own.
type otherComputers struct {
	mu     sync.Mutex
	access map[string]string
	saves  []string
}

func (o *otherComputers) install(s *Service) {
	s.SetBotComputers(BotComputers{
		Find: func(host string) (agentproto.CardComputer, error) {
			switch strings.ToLower(host) {
			case "", "local", "home":
				return agentproto.CardComputer{ID: "home", Name: "Studio", Here: true}, nil
			case "laptop", "sam's laptop":
				return agentproto.CardComputer{ID: "laptop", Name: "Sam's laptop"}, nil
			}
			return agentproto.CardComputer{}, errors.New("no such computer")
		},
		Access: func(_ context.Context, id, set string) (string, error) {
			o.mu.Lock()
			defer o.mu.Unlock()
			if set != "" {
				o.saves = append(o.saves, id+"="+set)
				o.access[id] = set
			}
			return o.access[id], nil
		},
	})
}

func (o *otherComputers) set(id, access string) {
	o.mu.Lock()
	o.access[id] = access
	o.mu.Unlock()
}

func (o *otherComputers) saved() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.saves, " ")
}

// tool calls one of Kong's own tools as the bot and returns what it hears.
func (e *cardEnv) tool(name string, risk agentproto.CapabilityRisk, args string) <-chan error {
	out := make(chan error, 1)
	go func() {
		out <- e.svc.CheckBotTool(context.Background(), e.bot.ChatSessionID, name, risk, json.RawMessage(args))
	}()
	return out
}

func TestBotsAskBeforeAnotherComputer(t *testing.T) {
	e := newCardEnv(t)
	laptop := &otherComputers{access: map[string]string{"laptop": agentproto.BotsAsk}}
	laptop.install(e.svc)
	end := e.begin(t, "check the disk of my laptop")
	defer end()
	// asks has the bot try something that needs an answer, and try it again after d.
	asks := func(d agentproto.RequestDecision, tool string, risk agentproto.CapabilityRisk, args string) error {
		t.Helper()
		if err := <-e.tool(tool, risk, args); err == nil || err.Error() != askedForOK {
			t.Fatalf("heard %v", err)
		}
		card := e.card(t)
		if card.Card.Computer == nil || card.Card.Computer.Name != "Sam's laptop" || !strings.Contains(card.Card.Title, "Sam's laptop") {
			t.Fatalf("the card: %+v", card.Card)
		}
		e.answer(t, card, d)
		return <-e.tool(tool, risk, args)
	}

	// Looking at files there asks too.
	if err := asks(agentproto.RequestDecision{Action: "accept"}, "remote_exec", agentproto.CapabilityRiskWrite, `{"host":"Sam's laptop","command":["df","-h"]}`); err != nil {
		t.Fatal(err)
	}
	// The line names what ran, and keeps the question about the computer behind it.
	if row := e.lastRow(t); row.Outcome != agentproto.BotCardAllowed || row.Computer != nil || row.Title != "df -h" || !strings.Contains(row.Why, "Sam's laptop") {
		t.Fatalf("row %+v", row)
	}

	// Reading a file through kong_api is work there, listing sessions is not.
	if err := <-e.tool("kong_api", agentproto.CapabilityRiskRead, `{"action":"call","method":"agent.session.list","host":"laptop"}`); err != nil {
		t.Fatal(err)
	}
	if err := asks(agentproto.RequestDecision{Action: "decline"}, "kong_api", agentproto.CapabilityRiskRead, `{"action":"call","method":"fs.read","host":"laptop","params":{"path":"/etc/hosts"}}`); err == nil || err.Error() != botSaidNo {
		t.Fatalf("heard %v", err)
	}

	// Always allow opens the computer, and nothing is asked any more.
	if err := asks(agentproto.RequestDecision{Action: "accept", AlwaysAllow: true}, "session_start", agentproto.CapabilityRiskWrite, `{"server_id":"laptop","prompt":"fix the build"}`); err != nil || laptop.saved() != "laptop=free" {
		t.Fatalf("err %v, saved %q", err, laptop.saved())
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotCardSaved || row.Computer == nil || row.Computer.Name != "Sam's laptop" {
		t.Fatalf("row %+v", row)
	}
	if err := <-e.tool("session_start", agentproto.CapabilityRiskWrite, `{"server_id":"laptop","prompt":"run the tests"}`); err != nil {
		t.Fatal(err)
	}

	// So does having a schedule work there, or keep its clock there.
	laptop.set("laptop", agentproto.BotsNever)
	for _, args := range []string{`{"server_id":"laptop","prompt":"p"}`, `{"keep_on":"laptop","prompt":"p"}`} {
		if err := <-e.tool("schedule_save", agentproto.CapabilityRiskWrite, args); err == nil || !strings.Contains(err.Error(), "does not let Bots use Sam's laptop") {
			t.Fatalf("%s: heard %v", args, err)
		}
	}

	// Never closes it, without another card.
	laptop.set("laptop", agentproto.BotsAsk)
	if err := asks(agentproto.RequestDecision{Action: "decline", NeverAllow: true}, "remote_exec", agentproto.CapabilityRiskWrite, `{"host":"laptop","command":["uptime"]}`); err == nil || laptop.saved() != "laptop=free laptop=never" {
		t.Fatalf("err %v, saved %q", err, laptop.saved())
	}
	if row := e.lastRow(t); row.Outcome != agentproto.BotCardDenied || row.Computer == nil || row.Computer.Name != "Sam's laptop" {
		t.Fatalf("row %+v", row)
	}
	if err := <-e.tool("remote_exec", agentproto.CapabilityRiskWrite, `{"host":"laptop","command":["date"]}`); err == nil || !strings.Contains(err.Error(), "does not let Bots use Sam's laptop") {
		t.Fatalf("heard %v", err)
	}
	// A computer nobody knows is the tool's to complain about.
	if err := <-e.tool("remote_exec", agentproto.CapabilityRiskWrite, `{"host":"fridge","command":["date"]}`); err != nil {
		t.Fatal(err)
	}
}

// A new chat may land on another computer that the call does not name.
func TestBotsAskAboutTheComputerAChatGoesTo(t *testing.T) {
	e := newCardEnv(t)
	laptop := &otherComputers{access: map[string]string{"laptop": agentproto.BotsAsk}}
	laptop.install(e.svc)
	e.svc.SetSessionDirectory(SessionDirectory{Self: "home", Computers: func() []SessionComputer {
		return []SessionComputer{{HostID: "laptop", Name: "Sam's laptop", Online: true,
			Projects: []agentproto.Project{{ID: "proj-laptop", Name: "Shop"}}, Sessions: []agentproto.Session{{ID: "sess-laptop", Title: "Shop"}}}}
	}})
	e.svc.elsewhere.selectTaskDevice = func(context.Context, kongproto.DeviceRequirements, string) (string, error) { return "laptop", nil }
	defer e.begin(t, "fix the shop")()
	start := func(args string) error {
		t.Helper()
		return <-e.tool("session_start", agentproto.CapabilityRiskWrite, args)
	}
	if err := start(`{"prompt":"tidy up"}`); err != nil {
		t.Fatalf("a chat on this computer: %v", err)
	}
	for _, args := range []string{`{"prompt":"fix it","project_id":"proj-laptop"}`, `{"prompt":"go on","context":"fork","source_session_id":"sess-laptop"}`} {
		if err := start(args); err == nil || err.Error() != askedForOK {
			t.Fatalf("%s: heard %v", args, err)
		}
		card := e.card(t)
		if card.Card.Computer == nil || card.Card.Computer.Name != "Sam's laptop" {
			t.Fatalf("%s: the card: %+v", args, card.Card)
		}
		e.answer(t, card, agentproto.RequestDecision{Action: "decline"})
	}

	// Kong's own pick is known only once it is made.
	fits := func() error {
		_, err := e.svc.HandleSessionStartMCP(t.Context(), e.bot.ChatSessionID, json.RawMessage(`{"prompt":"render it","device_requirements":{"gpu":"nvidia"}}`))
		return err
	}
	if err := fits(); err == nil || !strings.Contains(err.Error(), `server_id "laptop"`) {
		t.Fatalf("heard %v", err)
	}
	laptop.set("laptop", agentproto.BotsNever)
	if err := fits(); err == nil || !strings.Contains(err.Error(), "does not let Bots use Sam's laptop") {
		t.Fatalf("heard %v", err)
	}
	if err := start(`{"prompt":"fix it","project_id":"proj-laptop"}`); err == nil || !strings.Contains(err.Error(), "does not let Bots use Sam's laptop") {
		t.Fatalf("heard %v", err)
	}
}

func TestBotsOnTheirOwnComputer(t *testing.T) {
	e := &cardEnv{botEnv: newBotEnv(t, nil)}
	(&otherComputers{}).install(e.svc)
	if got := e.svc.BotComputerAccess(); got.Access != agentproto.BotsFree || !got.Home {
		t.Fatalf("a computer with bots starts as %+v", got)
	}
	if _, err := e.svc.SetBotComputerAccess("sometimes"); err == nil {
		t.Fatal("an unknown setting was kept")
	}
	set := func(access string) {
		t.Helper()
		if got, err := e.svc.SetBotComputerAccess(access); err != nil || got.Access != access {
			t.Fatalf("%+v %v", got, err)
		}
	}
	set(agentproto.BotsAsk)
	end := e.begin(t, "tidy up")
	defer end()
	files := func(path string) agentproto.PendingRequest {
		return agentproto.PendingRequest{Kind: agentproto.PendingRequestFileChange, SessionID: e.bot.ChatSessionID, TurnID: e.svc.activeTurn(e.bot.ChatSessionID),
			Changes: []agentproto.FileChangeSummary{{Path: path, Kind: "add", Diff: "+x"}}}
	}
	shared, err := e.svc.bots.files.ensureWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	mine, yours := filepath.Join(shared, "notes.md"), filepath.Join(string(filepath.Separator), "home-of-sam", "notes.md")

	// Looking and the bots' own folder never ask.
	for _, req := range []agentproto.PendingRequest{e.command("ls -la"), files(mine)} {
		if d := answerOf(t, e.ask(req)); d.Action != "accept" {
			t.Fatalf("%+v: %+v", req, d)
		}
	}
	for _, req := range []agentproto.PendingRequest{e.command("npm install"), files(yours)} {
		answerOf(t, e.ask(req))
		card := e.card(t)
		if card.Card.Computer == nil || !card.Card.Computer.Here {
			t.Fatalf("the card: %+v", card.Card)
		}
		e.answer(t, card, agentproto.RequestDecision{Action: "accept"})
		if d := answerOf(t, e.ask(req)); d.Action != "accept" {
			t.Fatalf("%+v", d)
		}
	}
	// A service runs here, a change to Kong does not.
	start := func() error {
		return <-e.tool("service_start", agentproto.CapabilityRiskWrite, `{"name":"web","command":["npm","run","dev"]}`)
	}
	if err := start(); err == nil || err.Error() != askedForOK {
		t.Fatalf("heard %v", err)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "accept"})
	if err := start(); err != nil {
		t.Fatalf("the service did not start: %v", err)
	}
	// So does a command that a routine's watch would run later by itself.
	watch := `"triggers":[{"type":"watch","command":"npm install left-pad"}]`
	save := func() error {
		return <-e.tool("routine", agentproto.CapabilityRiskWrite, `{"action":"save","routine":{"name":"w","instruction":"x",`+watch+`}}`)
	}
	if err := save(); err == nil || err.Error() != askedForOK {
		t.Fatalf("heard %v", err)
	}
	e.answer(t, e.card(t), agentproto.RequestDecision{Action: "decline"})
	if err := <-e.tool("kong_api", agentproto.CapabilityRiskWrite, `{"action":"call","method":"agent.bots.upsert","params":{}}`); err != nil {
		t.Fatal(err)
	}

	set(agentproto.BotsNever)
	if d := answerOf(t, e.ask(e.command("npm install left-pad"))); d.Action != "decline" || !strings.Contains(strings.Join(d.Answers["reason"], ""), "does not let Bots change anything") {
		t.Fatalf("%+v", d)
	}
	if d := answerOf(t, e.ask(files(mine))); d.Action != "accept" {
		t.Fatalf("their own folder: %+v", d)
	}
	// Saying yes to an offer does not get such a command past a no.
	if err := save(); err == nil || !strings.Contains(err.Error(), "does not let Bots change anything") {
		t.Fatalf("heard %v", err)
	}
	if err := offer(e.svc, e.bot.ChatSessionID, `{"kind":"routine","title":"Keep it fresh","routine":{"name":"w","instruction":"x",`+watch+`}}`); err != nil {
		t.Fatalf("bot_offer: %v", err)
	}
	offered := e.view(t, e.bot.ID).Offers
	if err := e.svc.AnswerBotOffer(context.Background(), agentproto.BotOfferAnswerInput{BotID: e.bot.ID, OfferID: offered[len(offered)-1].ID, Accept: true}); err == nil {
		t.Fatal("the offer's command was saved")
	}
	if _, err := e.svc.runBotWatchCommand(context.Background(), "npm install left-pad"); err == nil {
		t.Fatal("a command that changes things ran unasked")
	}
	if _, err := e.svc.runBotWatchCommand(context.Background(), "ls"); err != nil {
		t.Fatalf("a command that only looks: %v", err)
	}
	set(agentproto.BotsFree)
	if d := answerOf(t, e.ask(e.command("npm install left-pad"))); d.Action != "accept" {
		t.Fatalf("%+v", d)
	}
}

// A session that a bot of another computer started here was allowed when it
// started. From then on only a no stops what it changes.
func TestBotWorkForAnotherComputer(t *testing.T) {
	e := newCardEnv(t)
	(&otherComputers{access: map[string]string{}}).install(e.svc)
	sess, proj, _ := e.svc.store.FindSession(e.bot.ChatSessionID)
	check := func(access, cmd string) (*agentproto.CardComputer, error) {
		t.Helper()
		if _, err := e.svc.SetBotComputerAccess(access); err != nil {
			t.Fatal(err)
		}
		a, _ := botaction.FromRequest(e.command(cmd))
		return e.svc.sessionComputer(context.Background(), sess, proj, a)
	}
	if ask, err := check(agentproto.BotsAsk, "npm test"); ask == nil || err != nil {
		t.Fatalf("work of a bot here: %+v %v", ask, err)
	}
	sess.BotHost = "laptop"
	if ask, err := check(agentproto.BotsAsk, "npm test"); ask != nil || err != nil {
		t.Fatalf("%+v %v", ask, err)
	}
	if _, err := check(agentproto.BotsNever, "npm test"); err == nil {
		t.Fatal("it went on after a no")
	}
	if ask, err := check(agentproto.BotsNever, "ls"); ask != nil || err != nil {
		t.Fatalf("looking: %+v %v", ask, err)
	}
}

// A hive starts chats where its members are put: with its project, or on the
// computer each names.
func TestBotsAskAboutTheComputersOfAHive(t *testing.T) {
	e := newCardEnv(t)
	other := &otherComputers{access: map[string]string{"laptop": agentproto.BotsAsk}}
	other.install(e.svc)
	e.svc.SetSessionDirectory(SessionDirectory{Self: "home", Computers: func() []SessionComputer {
		return []SessionComputer{{HostID: "laptop", Name: "Sam's laptop", Online: true, Projects: []agentproto.Project{{ID: "proj-laptop", Name: "Shop"}}}}
	}})
	defer e.begin(t, "fix the shop")()
	for _, c := range []struct {
		tool, args string
		asks       bool
	}{
		{"room_open", `{"project_id":"proj-here","with":[{"agent":"codex"}]}`, false},
		{"room_open", `{"project_id":"proj-laptop","with":[{"agent":"codex"}]}`, true},
		{"room_open", `{"project_id":"proj-laptop","with":[{"agent":"codex","computer":"home"}]}`, false},
		{"room_open", `{"project_id":"proj-here","with":[{"agent":"codex"},{"agent":"kimi","computer":"Sam's laptop"}]}`, true},
		{"room_invite", `{"with":[{"agent":"codex"}]}`, false},
		{"room_invite", `{"with":[{"agent":"codex","computer":"laptop"}]}`, true},
	} {
		err := <-e.tool(c.tool, agentproto.CapabilityRiskWrite, c.args)
		if !c.asks {
			if err != nil {
				t.Errorf("%s %s: heard %v", c.tool, c.args, err)
			}
			continue
		}
		if err == nil || err.Error() != askedForOK {
			t.Fatalf("%s %s: heard %v", c.tool, c.args, err)
		}
		card := e.card(t)
		if card.Card.Computer == nil || card.Card.Computer.Name != "Sam's laptop" {
			t.Fatalf("%s %s: the card: %+v", c.tool, c.args, card.Card)
		}
		e.answer(t, card, agentproto.RequestDecision{Action: "decline"})
	}
	other.set("laptop", agentproto.BotsNever)
	if err := <-e.tool("room_open", agentproto.CapabilityRiskWrite, `{"project_id":"proj-here","with":[{"agent":"codex","computer":"laptop"}]}`); err == nil || !strings.Contains(err.Error(), "does not let Bots use Sam's laptop") {
		t.Fatalf("heard %v", err)
	}
}
