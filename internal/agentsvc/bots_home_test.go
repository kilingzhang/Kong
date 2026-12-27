//go:build !ios && !android

package agentsvc

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/agentsvc/botrt"
)

// botFile reads one of a bot's files, or "" when there is none.
func botFile(svc *Service, botID, name string) string {
	text, _ := svc.bots.files.read(botID, name)
	return text
}

func writeBotFile(t *testing.T, svc *Service, botID, name, text string) {
	t.Helper()
	if err := svc.bots.files.write(botID, name, text); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// A bot is made with its files, and its chat is given them.
func TestNewBotStartsWithItsFiles(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	scout, err := svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	dir := filepath.Join(env.stateDir, "bots", scout.ID)
	if scout.Folder != dir || !slices.Equal(scout.Files, agentproto.BotFileNames) {
		t.Fatalf("folder %q, files %v", scout.Folder, scout.Files)
	}
	mustContain(t, "IDENTITY.md", botFile(svc, scout.ID, agentproto.BotFileIdentity), "- **Name:** Scout")
	if svc.hasBotHeartbeat(scout.ID) {
		t.Fatal("a bot that is not the primary one starts with nothing to check")
	}
	chat, _, _ := svc.FindSession(scout.ChatSessionID)
	blk, ok := svc.botTurnBlock(chat)
	if !ok {
		t.Fatal("no block for the bot's chat")
	}
	// HEARTBEAT.md comes with the check-in it is for, not with every conversation.
	for _, name := range []string{agentproto.BotFileAgents, agentproto.BotFileSoul, agentproto.BotFileIdentity, agentproto.BotFileUser, agentproto.BotFileMemory, agentproto.BotFileBootstrap} {
		mustContain(t, "the chat's block", blk, "## "+filepath.Join(dir, name)+"\n")
	}
	if strings.Contains(blk, agentproto.BotFileHeartbeat+"\n") {
		t.Fatalf("the block carries HEARTBEAT.md:\n%s", blk)
	}

	assistantIn := botInput("Assistant")
	assistantIn.Primary = true
	assistant, err := svc.UpsertBot(context.Background(), assistantIn)
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if !svc.hasBotHeartbeat(assistant.ID) {
		t.Fatal("the primary bot starts with a checklist")
	}

	// Renaming the bot renames it in its own file too.
	if _, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: scout.ID, Name: ptr("Ranger")}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	mustContain(t, "IDENTITY.md", botFile(svc, scout.ID, agentproto.BotFileIdentity), "- **Name:** Ranger\n- **Creature:**")

	if err := svc.DeleteBot(context.Background(), scout.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a deleted bot's files stayed: %v", err)
	}
}

func TestBotBlockCarriesItsFiles(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	scout, err := svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	dir := filepath.Join(env.stateDir, "bots", scout.ID)
	writeBotFile(t, svc, scout.ID, agentproto.BotFileMemory, "# MEMORY.md\n\nThe card is 4111 1111 1111 1111.\n\n\n- CI runs on GitHub.\n")
	writeBotFile(t, svc, scout.ID, agentproto.BotFileUser, "# USER.md\n"+strings.Repeat("- Always be brief.\n", 2000))
	if err := os.Remove(filepath.Join(dir, agentproto.BotFileSoul)); err != nil {
		t.Fatal(err)
	}
	for day, text := range map[string]string{"2026-12-12": "Old news.", "2026-12-13": "Checked CI.", "2026-12-14": "Cut the release."} {
		writeBotFile(t, svc, scout.ID, "memory/"+day+".md", "- "+text+"\n")
	}
	chat, _, _ := svc.FindSession(scout.ChatSessionID)
	blk, _ := svc.botTurnBlock(chat)
	mustContain(t, "the block", blk,
		"The card is [card number removed].\n- CI runs on GitHub.",
		"(Cut here: this is longer than a conversation begins with. A helper can read all of it.)",
		"- Checked CI.", "- Cut the release.",
		"## "+filepath.Join(dir, "memory", "2026-12-14.md"),
	)
	if strings.Contains(blk, "## "+filepath.Join(dir, agentproto.BotFileSoul)) {
		t.Fatalf("a file that is gone is given:\n%s", blk)
	}
	// Whatever the files hold, the block stays within what a conversation
	// may begin with.
	if n := botrt.Tokens(blk); n > botrt.BudgetFiles+botrt.BudgetMemory+botrt.BudgetDesk+botrt.BudgetTalk {
		t.Fatalf("the block takes %d tokens", n)
	}
	if strings.Contains(blk, "Old news.") {
		t.Fatalf("notes older than yesterday came along:\n%s", blk)
	}
	if n := strings.Count(blk, "- Always be brief."); n == 0 || n >= 2000 {
		t.Fatalf("USER.md was given %d of its lines", n)
	}
	mustContain(t, "the file after the card number", botFile(svc, scout.ID, agentproto.BotFileMemory), "[card number removed]")
	if strings.Contains(botFile(svc, scout.ID, agentproto.BotFileMemory), "4111") {
		t.Fatal("the card number stayed on disk")
	}
	view := env.svc.ListBots().Bots[0]
	notes := []string{"memory/2026-12-14.md", "memory/2026-12-13.md", "memory/2026-12-12.md"}
	if i := slices.Index(view.Files, notes[0]); i < 0 || !slices.Equal(view.Files[i:], notes) || slices.Contains(view.Files, agentproto.BotFileSoul) {
		t.Fatalf("files = %v", view.Files)
	}
}

// Codex hears what changed in a file, but not the notes it wrote itself.
func TestBotHearsAFileChangeButNotItsNotes(t *testing.T) {
	env := newBotEnv(t, nil)
	env.say(t, "Hi")
	env.say(t, "Hi")
	writeBotFile(t, env.svc, env.bot.ID, "memory/2026-12-14.md", "- Booked the room.\n")
	env.say(t, "Hi")
	if strings.Contains(env.driver.notes, "Booked the room.") {
		t.Fatalf("its own notes came back:\n%s", env.driver.notes)
	}
	writeBotFile(t, env.svc, env.bot.ID, agentproto.BotFileUser, "# USER.md\n\n- Never book before ten.\n")
	env.say(t, "Hi")
	mustContain(t, "what came with the message", env.driver.notes, "<kong_bot_update>", "Never book before ten.")
}

// A session a bot starts is told the bot's AGENTS.md and nothing else of it.
func TestBotWorkGetsOnlyItsRules(t *testing.T) {
	env := newBotEnv(t, nil)
	svc := env.svc
	writeBotFile(t, svc, env.bot.ID, agentproto.BotFileAgents, "# AGENTS.md\n\n- Never push to main.\n")
	writeBotFile(t, svc, env.bot.ID, agentproto.BotFileUser, "- Lives in Shanghai.\n")
	work := agentproto.Session{ID: "work", BotID: env.bot.ID}
	blk, ok := svc.botWorkBlock(context.Background(), work)
	if !ok {
		t.Fatal("bot work is not told the rules")
	}
	mustContain(t, "the work's block", blk, "The bot Watcher started this session.", "- Never push to main.")
	if strings.Contains(blk, "Shanghai") || strings.Contains(blk, "<kong_bot>") {
		t.Fatalf("bot work got more than the rules:\n%s", blk)
	}
	if _, ok := svc.botTurnBlock(work); ok {
		t.Fatal("bot work is not the bot")
	}
	if _, ok := svc.botWorkBlock(context.Background(), env.chat(t)); ok {
		t.Fatal("the chat has its own block")
	}
	if _, ok := svc.botWorkBlock(context.Background(), env.work); ok {
		t.Fatal("a session no bot started got a bot's rules")
	}
}

// What a bot is told names no tool Kong does not have, and no tool that is
// a helper's: a chat sent to one would only be refused.
func TestBotBlockNamesOnlyRealTools(t *testing.T) {
	env := newBotEnv(t, nil)
	blk, ok := env.svc.botTurnBlock(env.chat(t))
	if !ok {
		t.Fatal("the chat has no block")
	}
	told := botpersona.Character(env.bot.Name) + "\n" + blk
	for _, gone := range []string{
		"memory_update", "memory_note", "memory_search", "decision_history_search", "request_respond", "bot_watch", "schedule_save", "BOT.md", "TODO.md",
		"bot_report", "session_list", "session_read", "session_send", "session_start", "kong_api",
	} {
		if strings.Contains(told, gone) {
			t.Fatalf("the bot is told of %q:\n%s", gone, told)
		}
	}
	mustContain(t, "the block", blk, "USER.md", "SOUL.md", "IDENTITY.md")
}

// Memory that lived in kong.db moves into the files once: each bot's own
// entries into its own, and what all bots shared into every bot's USER.md.
func TestOldBotMemoryMovesIntoFiles(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotTestEnv(t, stateDir)
	var ids []string
	for _, name := range []string{"Scout", "Helper"} {
		v, err := env.svc.UpsertBot(context.Background(), botInput(name))
		if err != nil {
			t.Fatalf("UpsertBot: %v", err)
		}
		ids = append(ids, v.ID)
		// As a bot made before files had them: none.
		if err := os.RemoveAll(filepath.Join(stateDir, "bots", v.ID)); err != nil {
			t.Fatal(err)
		}
	}
	scout, helper := ids[0], ids[1]
	path := env.svc.db.Path()
	_ = env.svc.Close()

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec(`CREATE TABLE bot_memory (id TEXT PRIMARY KEY, bot_id TEXT NOT NULL, saved_by TEXT NOT NULL,
		kind TEXT NOT NULL, text TEXT NOT NULL, created_ms INTEGER NOT NULL, updated_ms INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local).UnixMilli()
	for i, row := range [][3]string{
		{scout, "rule", "Never merge anything."},
		{scout, "preference", "Short briefs."},
		{scout, "fact", "CI runs on GitHub."},
		{scout, "log", "Cut the release."},
		{"", "about_you", "Lives in Shanghai."},
		{helper, "fact", "The sheet is in Drive."},
	} {
		if _, err := raw.Exec(`INSERT INTO bot_memory VALUES (?, ?, ?, ?, ?, ?, ?)`, fmt.Sprint("m", i), row[0], scout, row[1], row[2], at+int64(i), at); err != nil {
			t.Fatal(err)
		}
	}

	check := func(svc *Service) {
		t.Helper()
		mustContain(t, "Scout's AGENTS.md", botFile(svc, scout, agentproto.BotFileAgents), "## Rules they gave you\n\n- Never merge anything.\n\n## Tools")
		mustContain(t, "Scout's USER.md", botFile(svc, scout, agentproto.BotFileUser), "## About them\n\n- Lives in Shanghai.\n\n## Directives\n\n- Short briefs.\n")
		mustContain(t, "Scout's MEMORY.md", botFile(svc, scout, agentproto.BotFileMemory), "- CI runs on GitHub.\n")
		mustContain(t, "Scout's notes", botFile(svc, scout, "memory/2026-12-10.md"), "- Cut the release.\n")
		mustContain(t, "Helper's USER.md", botFile(svc, helper, agentproto.BotFileUser), "- Lives in Shanghai.\n")
		mustContain(t, "Helper's MEMORY.md", botFile(svc, helper, agentproto.BotFileMemory), "- The sheet is in Drive.\n")
		if strings.Contains(botFile(svc, helper, agentproto.BotFileMemory), "GitHub") {
			t.Fatal("Helper got Scout's facts")
		}
		if n := strings.Count(botFile(svc, scout, agentproto.BotFileAgents), "Never merge anything."); n != 1 {
			t.Fatalf("the rule is there %d times", n)
		}
		if rows, err := svc.db.OldBotMemory(); err != nil || rows != nil {
			t.Fatalf("the old memory is still there: %+v, %v", rows, err)
		}
	}
	env2 := newBotTestEnv(t, stateDir)
	check(env2.svc)
	for _, v := range env2.svc.ListBots().Bots {
		if slices.Contains(v.Files, agentproto.BotFileBootstrap) {
			t.Fatalf("a bot that was already there got first steps: %v", v.Files)
		}
	}
	_ = env2.svc.Close()
	check(newBotTestEnv(t, stateDir).svc)
}

func TestOldBotFilesMoveIntoTheNewOnes(t *testing.T) {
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
	note := filepath.Join(stateDir, "bots", scout.ID, "memory", "notes", "2026-12-13.md")
	write(scout.ID, "memory/notes/2026-12-13.md", "Checked CI.")
	write(assistant.ID, "BOT.md", "# Assistant\n\n"+botFileAssistantText)

	env2 := newBotTestEnv(t, stateDir)
	mustContain(t, "AGENTS.md", botFile(env2.svc, scout.ID, agentproto.BotFileAgents), "- Watch CI on main.\n- Never merge anything.\n")
	mustContain(t, "MEMORY.md", botFile(env2.svc, scout.ID, agentproto.BotFileMemory), "- The user is in Shanghai.\n- CI runs on GitHub.\n")
	if strings.Contains(botFile(env2.svc, assistant.ID, agentproto.BotFileAgents), "attention") {
		t.Fatal("Kong's starting text must not become the bot's rules")
	}
	for _, id := range []string{scout.ID, assistant.ID} {
		for _, rel := range []string{"BOT.md", "BOT.md.rev", "memory/MEMORY.md"} {
			if _, err := os.Stat(filepath.Join(stateDir, "bots", id, rel)); !os.IsNotExist(err) {
				t.Fatalf("%s/%s still exists: %v", id, rel, err)
			}
		}
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("a file Kong did not read must stay: %v", err)
	}
}

func TestBotFilesLoseCardDetails(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Use card 4111 1111 1111 1111 for passes.", "Use card [card number removed] for passes."},
		{"Card 4111-1111-1111-1111, exp 09/27, CVV 123.", "Card [card number removed], exp [expiry removed], CVV [security code removed]."},
		{"Expires: 9/2028 and security code 4321", "Expires: [expiry removed] and security code [security code removed]"},
		// Long numbers that are not card numbers stay, and so do dates.
		{"Order 1234567890123 shipped.", "Order 1234567890123 shipped."},
		{"Phone +86 138 0013 8000.", "Phone +86 138 0013 8000."},
		{"Remind them on 12/26.", "Remind them on 12/26."},
	}
	for _, tc := range cases {
		if got := redactCardDetails(tc.in); got != tc.want {
			t.Errorf("redact(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}
