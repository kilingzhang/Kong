//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botmemory"
)

// memoryDriver answers the questions about memory; any other gets NO.
type memoryDriver struct {
	*botScriptDriver
	mu     sync.Mutex
	answer func(question string) (string, error)
	asked  []string
}

func (d *memoryDriver) GenerateText(_ context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	about := []string{"Memories already stored:", "Cluster of related memories:", screenPrompt, journalPrompt}
	if !slices.ContainsFunc(about, func(words string) bool { return strings.Contains(req.Prompt, words) }) {
		return agentproto.ProviderTextGenResult{Text: "NO"}, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, req.Prompt)
	text, err := d.answer(req.Prompt)
	return agentproto.ProviderTextGenResult{Text: text}, err
}

func (d *memoryDriver) questions() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

func newMemoryEnv(t *testing.T, answer func(string) (string, error)) (*botEnv, *memoryDriver) {
	t.Helper()
	env := newPrimaryEnv(t, nil, "en")
	d := &memoryDriver{botScriptDriver: env.driver, answer: answer}
	env.svc.RegisterDriver(d)
	env.noCheckIns(t)
	env.later(0) // tonight's tidying is done
	env.memoryRests(t)
	return env, d
}

// memoryRests waits until nothing works on the bot's memory.
func (e *botEnv) memoryRests(t *testing.T) {
	t.Helper()
	botWait(t, "the memory to rest", func() bool {
		m := e.svc.bots
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.memoryStateLocked(e.bot.ID).busy
	})
}

func (e *botEnv) remembers(t *testing.T) []string {
	t.Helper()
	res, err := e.svc.BotMemories(agentproto.BotMemoriesInput{ID: e.bot.ID})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range res.Memories {
		out = append(out, m.Content)
	}
	slices.Sort(out)
	return out
}

func TestMemoryIsSavedOnceTheTalkRests(t *testing.T) {
	env, d := newMemoryEnv(t, func(q string) (string, error) {
		if strings.Contains(q, "1. User lives in Kyoto") && strings.Contains(q, "2. PERSON:Mei: the user's sister\n") {
			return `[{"operation":"delete","number":1},{"operation":"delete","number":2},{"operation":"add","content":"PERSON:mei: the user's sister, a vet"},{"operation":"add","content":"User lives in Osaka since 2026-12","durability":"permanent"}]`, nil
		}
		return `[{"operation":"add","content":"User lives in Kyoto"},{"operation":"add","content":"PERSON:Mei: the user's sister"},{"operation":"add","content":"The wifi password is hunter2"}]`, nil
	})
	env.writes(t, "I live in Kyoto, with my sister Mei")
	env.writes(t, "it is quiet there at night")
	env.later(time.Minute)
	if n := len(d.questions()); n != 0 {
		t.Fatalf("asked %d times while they may still be writing", n)
	}
	env.later(botMemoryRest)
	env.memoryRests(t)
	qs := d.questions()
	if len(qs) != 1 {
		t.Fatalf("a talk is one question, not %d", len(qs))
	}
	mustContain(t, "the question", qs[0], "with my sister Mei", "quiet there at night")
	if got := env.remembers(t); !slices.Equal(got, []string{"User lives in Kyoto"}) {
		t.Fatalf("remembers %q", got)
	}

	// The next conversation knows both, and names who is mentioned.
	if err := env.svc.NewBotChat(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	env.writes(t, "what should I get Mei?")
	blk, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", blk, botMemoryPart, "User lives in Kyoto", botPeoplePart+"\nMei", "- Mei: the user's sister")

	// What replaces it takes its place, also after a restart of the talk.
	env.writes(t, "we moved to Osaka this month by the way")
	env.later(botMemoryRest)
	env.memoryRests(t)
	if got := env.remembers(t); !slices.Equal(got, []string{"User lives in Osaka since 2026-12"}) {
		t.Fatalf("remembers %q", got)
	}
	if got := env.svc.botPeople(env.bot.ID); len(got) != 1 || !slices.Equal(got[0].Facts, []string{"the user's sister, a vet"}) {
		t.Fatalf("people = %+v", got)
	}
	env.later(time.Hour)
	env.memoryRests(t)
	if n := len(d.questions()); n != 2 {
		t.Fatalf("a talk is looked at once, asked %d times", n)
	}
}

func TestSmallTalkCostsNoQuestion(t *testing.T) {
	env, d := newMemoryEnv(t, func(string) (string, error) { return "NO_MEMORY", nil })
	env.writes(t, "haha ok")
	env.later(botMemoryRest)
	env.memoryRests(t)
	if n := len(d.questions()); n != 0 {
		t.Fatalf("asked %d times", n)
	}
	env.svc.bots.mu.Lock()
	defer env.svc.bots.mu.Unlock()
	if st := env.svc.bots.memoryStateLocked(env.bot.ID); st.WroteMs != 0 {
		t.Fatalf("it is still waiting: %+v", st)
	}
}

func TestJustSaidBeforeStartOver(t *testing.T) {
	env, _ := newMemoryEnv(t, func(string) (string, error) { return "NO_MEMORY", nil })
	env.writes(t, "my flight leaves at 7:40 on Monday")
	env.clock.Advance(time.Second)
	if err := env.svc.NewBotChat(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	// Start over takes the time of the computer, not the test's.
	if _, _, err := env.svc.store.UpdateSession(env.bot.ChatSessionID, func(st *agentproto.Session) {
		st.ContextClearedAtMs = env.clock.Now().UnixMilli()
	}); err != nil {
		t.Fatal(err)
	}
	env.clock.Advance(time.Second)
	env.writes(t, "when do I leave?")
	blk, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", blk, botTalkBefore, "\n- User: my flight leaves at 7:40 on Monday")
	if strings.Contains(blk, "- User: when do I leave?") {
		t.Fatal("the message itself is told as if it were from before")
	}
}

func TestMemoryIsAskedAgainAfterAFailure(t *testing.T) {
	fail := true
	env, d := newMemoryEnv(t, func(string) (string, error) {
		if fail {
			return "", errors.New("down")
		}
		return `[{"operation":"add","content":"User plays the cello"}]`, nil
	})
	env.writes(t, "I have been playing the cello for ten years")
	env.later(botMemoryRest)
	env.memoryRests(t)
	env.later(time.Minute)
	env.memoryRests(t)
	if n := len(d.questions()); n != 1 {
		t.Fatalf("asked %d times within a minute", n)
	}
	d.mu.Lock()
	fail = false
	d.mu.Unlock()
	env.later(botMemoryRetry)
	env.memoryRests(t)
	if got := env.remembers(t); !slices.Equal(got, []string{"User plays the cello"}) {
		t.Fatalf("remembers %q", got)
	}
}

func TestNightTidiesMemories(t *testing.T) {
	env, d := newMemoryEnv(t, func(q string) (string, error) {
		_, list, _ := strings.Cut(q, "Cluster of related memories:")
		var ids []string
		for _, line := range strings.Split(list, "\n") {
			if _, rest, ok := strings.Cut(line, `- id: "`); ok {
				id, _, _ := strings.Cut(rest, `"`)
				ids = append(ids, id)
			}
		}
		if strings.Contains(list, "alex-dev") {
			raw, _ := json.Marshal(map[string]any{"delete": ids, "synthesize": []any{map[string]any{"content": "GitHub username alex-dev, Discord username alexdev99", "durability": "permanent"}}})
			return string(raw), nil
		}
		return `{"delete":[],"synthesize":[]}`, nil
	})
	now := env.clock.Now()
	add := func(at time.Time, temporary bool, contents ...string) {
		t.Helper()
		for _, c := range contents {
			if err := env.svc.changeMemories(env.bot.ID, []botmemory.Memory{{Content: c, Temporary: temporary}}, "talk", at, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(now, false, "User's GitHub username is alex-dev", "User's Discord username is alexdev99", "User likes tea", "user likes  tea", "User prefers black tea in the morning")
	add(now.Add(-40*24*time.Hour), true, "User is looking for a flat")
	add(now, true, "User has guests until Sunday")
	unique := []string{"User has guests until Sunday", "User prefers black tea in the morning", "GitHub username alex-dev, Discord username alexdev99"}
	for i := range 200 {
		c := fmt.Sprintf("Fact %c%c about topic%d", 'A'+i%26, 'a'+i/26, i)
		add(now, false, c)
		unique = append(unique, c)
	}
	env.later(24 * time.Hour)
	env.memoryRests(t)
	got := env.remembers(t)
	for _, u := range unique {
		if !slices.Contains(got, u) {
			t.Errorf("lost %q", u)
		}
	}
	if len(got) != len(unique)+1 { // and one of the two "likes tea"
		t.Errorf("%d are left, want %d", len(got), len(unique)+1)
	}
	asked := len(d.questions())
	if asked == 0 || asked > maxBotMergesPerNight {
		t.Fatalf("asked %d times in a night", asked)
	}
	env.later(time.Hour)
	env.memoryRests(t)
	if n := len(d.questions()); n != asked {
		t.Fatal("tidied twice in a day")
	}
	for range 40 { // every group has been judged by now
		env.later(24 * time.Hour)
		env.memoryRests(t)
	}
	asked = len(d.questions())
	env.later(24 * time.Hour)
	env.memoryRests(t)
	if n := len(d.questions()); n != asked {
		t.Fatalf("a group that did not change is judged again: %d, %d", asked, n)
	}
}

func TestBotMemoryTool(t *testing.T) {
	env, _ := newMemoryEnv(t, func(string) (string, error) { return "NO_MEMORY", nil })
	call := func(args string) (string, error) {
		out, err := env.svc.HandleBotMemory(env.bot.ChatSessionID, json.RawMessage(args))
		return string(out), err
	}
	for _, args := range []string{`{"action":"add","content":"User's anniversary is on May 4"}`, `{"action":"add","content":"user's anniversary is on may 4"}`, `{"action":"add","content":"User plays go"}`} {
		if out, err := call(args); err != nil || out != `{"ok":true}` {
			t.Fatalf("%s = %s, %v", args, out, err)
		}
	}
	for _, args := range []string{`{"action":"add"}`, `{"action":"add","content":"password: hunter2"}`, `{"action":"forget","id":"nope"}`, `{"action":"drop"}`} {
		if out, err := call(args); err == nil {
			t.Errorf("%s = %s", args, out)
		}
	}
	out, err := call(`{"action":"search","query":"when is my anniversary"}`)
	var found agentproto.BotMemoriesResult
	if err != nil || json.Unmarshal([]byte(out), &found) != nil || len(found.Memories) != 1 {
		t.Fatalf("search = %s, %v", out, err)
	}
	if _, err := call(`{"action":"forget","id":"` + found.Memories[0].ID + `"}`); err != nil {
		t.Fatal(err)
	}
	if got := env.remembers(t); !slices.Equal(got, []string{"User plays go"}) {
		t.Fatalf("remembers %q", got)
	}
	if _, err := env.svc.HandleBotMemory(env.work.ID, json.RawMessage(`{"action":"search"}`)); err == nil {
		t.Fatal("a session of the user's reads a bot's memory")
	}

	// Nothing of it outlives the bot, and a person's name is never a path.
	if err := env.svc.noteBotPerson(env.bot.ID, botmemory.Fact{Name: "../../x", Text: "no"}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.noteBotPerson(env.bot.ID, botmemory.Fact{Name: "Mei", Text: "likes tea"}); err != nil {
		t.Fatal(err)
	}
	dir, _ := env.svc.bots.files.dir(env.bot.ID)
	if entries, _ := os.ReadDir(filepath.Join(dir, agentproto.BotPeopleDir)); len(entries) != 1 {
		t.Fatalf("files of people: %v", entries)
	}
	if err := env.svc.DeleteBot(context.Background(), env.bot.ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := env.svc.db.ListBotMemories(env.bot.ID); err != nil || len(rows) != 0 {
		t.Fatalf("left behind: %v, %v", rows, err)
	}
}
