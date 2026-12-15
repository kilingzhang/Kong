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

	"kong/internal/agentproto"
)

// saveMemory saves one entry from a bot chat and returns it.
func saveMemory(t *testing.T, svc *Service, chatID, kind, text string) agentproto.BotMemoryEntry {
	t.Helper()
	res := callMemory(t, svc, chatID, agentproto.BotMemoryArgs{Action: "save", Kind: kind, Text: text})
	if res.Saved == nil {
		t.Fatalf("save %q returned %+v", text, res)
	}
	return *res.Saved
}

func callMemory(t *testing.T, svc *Service, chatID string, args agentproto.BotMemoryArgs) botMemoryResult {
	t.Helper()
	res, err := callMemoryErr(svc, chatID, args)
	if err != nil {
		t.Fatalf("bot_memory %+v: %v", args, err)
	}
	return res
}

func callMemoryErr(svc *Service, chatID string, args agentproto.BotMemoryArgs) (botMemoryResult, error) {
	raw, _ := json.Marshal(args)
	out, err := svc.HandleBotMemory(chatID, raw)
	if err != nil {
		return botMemoryResult{}, err
	}
	var res botMemoryResult
	if err := json.Unmarshal(out, &res); err != nil {
		return botMemoryResult{}, err
	}
	return res, nil
}

func memoryTexts(entries []agentproto.BotMemoryEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Kind+":"+e.Text)
	}
	return out
}

func TestBotMemorySaveUpdateForgetListSearch(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	scout, err := svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	chat := scout.ChatSessionID

	// Save defaults to a fact, folds whitespace, and keeps one copy.
	fact := saveMemory(t, svc, chat, "", "  The release  branch is   main. ")
	if fact.Kind != agentproto.BotMemoryFact || fact.Text != "The release branch is main." || !strings.HasPrefix(fact.ID, agentproto.BotMemoryIDPrefix) {
		t.Fatalf("saved = %+v", fact)
	}
	again := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "save", Kind: "fact", Text: "the release branch is MAIN."})
	if !again.AlreadySaved || again.Saved == nil || again.Saved.ID != fact.ID {
		t.Fatalf("a repeated save should keep the first entry: %+v", again)
	}
	rule := saveMemory(t, svc, chat, "rules", "Never push to main.")
	if rule.Kind != agentproto.BotMemoryRule {
		t.Fatalf("plural kind should map to rule: %+v", rule)
	}
	saveMemory(t, svc, chat, "log", "Checked CI.")
	saveMemory(t, svc, chat, "log", "Checked CI.") // the work log keeps repeats

	// Bad input is refused with a reason the model can act on.
	for _, args := range []agentproto.BotMemoryArgs{
		{Action: "save", Kind: "secret", Text: "x"},
		{Action: "save", Text: "   "},
		{Action: "save", Text: strings.Repeat("a", agentproto.MaxBotMemoryTextBytes+1)},
		{Action: "update", Text: "x"},
		{Action: "forget", ID: "mem_nothere"},
		{Action: "search"},
		{Action: "shout"},
	} {
		var inv *agentproto.BotInvalidError
		if _, err := callMemoryErr(svc, chat, args); !errors.As(err, &inv) {
			t.Fatalf("args %+v: err = %v, want a BotInvalidError", args, err)
		}
	}

	// Update corrects an entry in place.
	up := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "update", ID: fact.ID, Text: "The release branch is release/0.2."})
	if up.Updated == nil || up.Updated.ID != fact.ID || up.Updated.Text != "The release branch is release/0.2." {
		t.Fatalf("update = %+v", up)
	}

	list := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "list"})
	got := strings.Join(memoryTexts(list.Entries), "|")
	if got != "fact:The release branch is release/0.2.|rule:Never push to main.|log:Checked CI.|log:Checked CI." {
		t.Fatalf("list = %s", got)
	}
	rules := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "list", Kind: "rule"})
	if len(rules.Entries) != 1 || rules.Entries[0].ID != rule.ID {
		t.Fatalf("list rules = %+v", rules)
	}

	// Search needs every word, in any case.
	hits := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "search", Query: "BRANCH release"})
	if len(hits.Entries) != 1 || hits.Entries[0].ID != fact.ID {
		t.Fatalf("search = %+v", hits)
	}
	if none := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "search", Query: "branch tuesday"}); len(none.Entries) != 0 {
		t.Fatalf("search should need every word: %+v", none)
	}

	forgot := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "forget", ID: rule.ID})
	if forgot.Forgot == nil || forgot.Forgot.ID != rule.ID {
		t.Fatalf("forget = %+v", forgot)
	}
	if rules := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "list", Kind: "rule"}); len(rules.Entries) != 0 {
		t.Fatalf("forgotten rule still listed: %+v", rules)
	}

	// Only a bot's own chat may use its memory.
	proj, _, err := svc.AddProject("Tmp", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	plain, _, err := svc.CreateSession(proj.ID, "Plain", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := callMemoryErr(svc, plain.ID, agentproto.BotMemoryArgs{Action: "list"}); err == nil {
		t.Fatal("an ordinary session must not reach bot memory")
	}
}

func TestBotMemoryAboutYouIsSharedAndOwnedByItsSaver(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	scout, err := svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	helper, err := svc.UpsertBot(context.Background(), botInput("Helper"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	shared := saveMemory(t, svc, scout.ChatSessionID, "about_you", "Prefers short answers.")
	saveMemory(t, svc, scout.ChatSessionID, "fact", "Scout's own fact.")

	// The other bot sees the shared fact, credited to Scout, but not Scout's own facts.
	list := callMemory(t, svc, helper.ChatSessionID, agentproto.BotMemoryArgs{Action: "list"})
	if len(list.Entries) != 1 || list.Entries[0].ID != shared.ID || list.Entries[0].SavedBy != "Scout" {
		t.Fatalf("helper list = %+v", list.Entries)
	}
	// Saving the same thing again is not a second copy.
	if again := callMemory(t, svc, helper.ChatSessionID, agentproto.BotMemoryArgs{Action: "save", Kind: "about_you", Text: "prefers short answers."}); !again.AlreadySaved {
		t.Fatalf("shared facts should not repeat across bots: %+v", again)
	}
	// Another bot may correct it, but only the saver removes it.
	if _, err := callMemoryErr(svc, helper.ChatSessionID, agentproto.BotMemoryArgs{Action: "forget", ID: shared.ID}); err == nil || !strings.Contains(err.Error(), "only Scout can remove") {
		t.Fatalf("helper forget err = %v", err)
	}
	if up := callMemory(t, svc, helper.ChatSessionID, agentproto.BotMemoryArgs{Action: "update", ID: shared.ID, Text: "Prefers very short answers."}); up.Updated == nil {
		t.Fatalf("helper update = %+v", up)
	}
	helperChat, _, _ := svc.FindSession(helper.ChatSessionID)
	if blk, _ := svc.botTurnBlock(helperChat); !strings.Contains(blk, "- Prefers very short answers. (") || strings.Contains(blk, "Scout's own fact.") {
		t.Fatalf("helper block:\n%s", blk)
	}

	// Deleting Scout removes its memory and the shared facts it saved.
	saveMemory(t, svc, helper.ChatSessionID, "about_you", "Works in Go.")
	if err := svc.DeleteBot(context.Background(), scout.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	rows, err := svc.db.ListBotMemory(scout.ID, true)
	if err != nil {
		t.Fatalf("ListBotMemory: %v", err)
	}
	if len(rows) != 1 || rows[0].Text != "Works in Go." {
		t.Fatalf("after delete = %+v, want only Helper's shared fact", rows)
	}
}

func TestBotMemoryLimits(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	scout, err := svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	chat := scout.ChatSessionID
	for i := range agentproto.MaxBotMemoryEntries {
		saveMemory(t, svc, chat, "fact", fmt.Sprintf("fact %d", i))
	}
	if _, err := callMemoryErr(svc, chat, agentproto.BotMemoryArgs{Action: "save", Text: "one too many"}); err == nil || !strings.Contains(err.Error(), "memory is full") {
		t.Fatalf("save past the cap err = %v", err)
	}
	// The work log has its own cap and drops the oldest entries.
	for i := range agentproto.MaxBotMemoryLogEntries + 5 {
		saveMemory(t, svc, chat, "log", fmt.Sprintf("work %d", i))
	}
	logs := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "list", Kind: "log"})
	if len(logs.Entries) != 100 || logs.More != agentproto.MaxBotMemoryLogEntries-100 {
		t.Fatalf("log list = %d entries, %d more", len(logs.Entries), logs.More)
	}
	if last := logs.Entries[len(logs.Entries)-1].Text; last != fmt.Sprintf("work %d", agentproto.MaxBotMemoryLogEntries+4) {
		t.Fatalf("newest log = %q", last)
	}
	plain := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "list"})
	if plain.More != agentproto.MaxBotMemoryLogEntries-botMemoryListLogs || len(plain.Entries) != agentproto.MaxBotMemoryEntries+botMemoryListLogs {
		t.Fatalf("plain list = %d entries, %d more", len(plain.Entries), plain.More)
	}
	hits := callMemory(t, svc, chat, agentproto.BotMemoryArgs{Action: "search", Query: "work"})
	if len(hits.Entries) != agentproto.MaxBotMemorySearchHits || hits.More != agentproto.MaxBotMemoryLogEntries-agentproto.MaxBotMemorySearchHits {
		t.Fatalf("search = %d hits, %d more", len(hits.Entries), hits.More)
	}
}

// TestBotBlockNamesOnlyRealTools keeps the bot block from sending the model
// to tools Kong does not have.
func TestBotBlockNamesOnlyRealTools(t *testing.T) {
	for _, b := range []agentproto.Bot{{Name: "Assistant", Primary: true}, {Name: "Scout"}} {
		blk := composeBotBlock(b, botBlockInput{})
		for _, gone := range []string{"memory_update", "memory_note", "memory_search", "decision_history_search", "request_respond", "bot_watch", "schedule_save", "BOT.md", "MEMORY.md"} {
			if strings.Contains(blk, gone) {
				t.Fatalf("%s's block names %q:\n%s", b.Name, gone, blk)
			}
		}
		if !strings.Contains(blk, "bot_memory") {
			t.Fatalf("%s's block does not say how to remember:\n%s", b.Name, blk)
		}
	}
}

func TestBotFilesMoveIntoMemory(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotTestEnv(t, stateDir)
	scout, err := env.svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	assistantIn := botInput("Assistant")
	assistantIn.Primary = true
	assistant, err := env.svc.UpsertBot(context.Background(), assistantIn)
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	_ = env.svc.Close()

	write := func(botID, rel, text string) {
		t.Helper()
		path := filepath.Join(stateDir, "bots", botID, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Scout's BOT.md was edited; the assistant's is Kong's starting text.
	write(scout.ID, "BOT.md", "# Scout\n\nDescribe this bot's job here.\n\n## Boundaries\n\n- Watch CI on main.\nNever merge anything.\n")
	write(scout.ID, "BOT.md.rev", "3")
	write(scout.ID, "memory/MEMORY.md", "# Memory\n\n- The user is in Shanghai.\n- CI runs on GitHub.\n")
	write(assistant.ID, "BOT.md", "# Assistant\n\n"+botFileAssistantText)

	env2 := newBotTestEnv(t, stateDir)
	rows, err := env2.svc.db.ListBotMemory(scout.ID, false)
	if err != nil {
		t.Fatalf("ListBotMemory: %v", err)
	}
	var got []string
	for _, r := range rows {
		got = append(got, r.Kind+":"+r.Text)
	}
	want := "fact:The user is in Shanghai.|fact:CI runs on GitHub.|rule:Watch CI on main.|rule:Never merge anything."
	if strings.Join(got, "|") != want {
		t.Fatalf("migrated = %q\nwant %q", strings.Join(got, "|"), want)
	}
	if rows, _ := env2.svc.db.ListBotMemory(assistant.ID, false); len(rows) != 0 {
		t.Fatalf("Kong's starting text must not become memory: %+v", rows)
	}
	for _, id := range []string{scout.ID, assistant.ID} {
		for _, rel := range []string{"BOT.md", "BOT.md.rev", "memory"} {
			if _, err := os.Stat(filepath.Join(stateDir, "bots", id, rel)); !os.IsNotExist(err) {
				t.Fatalf("%s/%s still exists: %v", id, rel, err)
			}
		}
	}
	// A second start finds nothing left to move.
	_ = env2.svc.Close()
	env3 := newBotTestEnv(t, stateDir)
	if rows, _ := env3.svc.db.ListBotMemory(scout.ID, false); len(rows) != 4 {
		t.Fatalf("second start changed memory: %+v", rows)
	}
}

// A notes folder that still holds files stays where it is, and Kong does not
// try again or log a failure on every start.
func TestBotFilesMoveKeepsOtherFilesQuietly(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotTestEnv(t, stateDir)
	scout, err := env.svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	dir := filepath.Join(stateDir, "bots", scout.ID)
	note := filepath.Join(dir, "memory", "notes", "2026-12-13.md")
	if err := os.MkdirAll(filepath.Dir(note), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{note: "Checked CI.", filepath.Join(dir, "memory", "MEMORY.md"): "- CI runs on GitHub.\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var failures []string
	env.svc.diag = func(_, event string, fields map[string]any) {
		if event == "bots.files_into_memory_failed" {
			failures = append(failures, fmt.Sprint(fields))
		}
	}
	for range 2 {
		env.svc.moveBotFilesIntoMemory(scout.Bot)
	}
	if len(failures) != 0 {
		t.Fatalf("leaving other files alone must not count as a failure: %v", failures)
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("the notes file must stay: %v", err)
	}
	if rows, _ := env.svc.db.ListBotMemory(scout.ID, false); len(rows) != 1 {
		t.Fatalf("memory = %+v, want the one fact, once", rows)
	}
}

func TestBotMemoryRemovesCardDetails(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Use card 4111 1111 1111 1111 for passes.", "Use card [card number removed] for passes."},
		{"Card 4111-1111-1111-1111, exp 09/27, CVV 123.", "Card [card number removed], exp [expiry removed], CVV [security code removed]."},
		{"Expires: 9/2028 and security code 4321", "Expires: [expiry removed] and security code [security code removed]"},
		// Long numbers that are not card numbers stay.
		{"Order 1234567890123 shipped.", "Order 1234567890123 shipped."},
		{"Phone +86 138 0013 8000.", "Phone +86 138 0013 8000."},
	}
	for _, tc := range cases {
		got, err := normalizeBotMemoryText(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("normalize(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}
