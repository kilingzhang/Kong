//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// botTestDriver makes the codex engine available without starting a provider.
type botTestDriver struct{}

func (botTestDriver) Name() string { return agentproto.DriverCodex }

// otherBotTestDriver is a second agent on the same computer.
type otherBotTestDriver struct{ botTestDriver }

func (otherBotTestDriver) Name() string { return agentproto.DriverFake }

func (botTestDriver) OpenSession(context.Context, ProviderSessionConfig) (ProviderSession, error) {
	return nil, errors.New("bot test driver does not run turns")
}
func (botTestDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (botTestDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (botTestDriver) Close() error { return nil }

type botTestEnv struct {
	svc      *Service
	stateDir string
	mu       sync.Mutex
	lists    []agentproto.BotListResult
	notices  []agentproto.BotNotice // what open apps were told
	alerts   []agentproto.BotNotice // what the phone was told
	// alertErr has the next alerts fail, for good unless alertRetry is set.
	alertErr   error
	alertRetry bool
}

func (e *botTestEnv) seenNotices() []agentproto.BotNotice {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.notices)
}

func (e *botTestEnv) seenAlerts() []agentproto.BotNotice {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.alerts)
}

func newBotTestEnv(t *testing.T, stateDir string) *botTestEnv {
	t.Helper()
	env := &botTestEnv{stateDir: stateDir}
	svc, err := New(Options{
		StateDir: stateDir,
		Now:      func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.Local) },
		OnBotsChanged: func(res agentproto.BotListResult) {
			env.mu.Lock()
			env.lists = append(env.lists, res)
			env.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.RegisterDriver(botTestDriver{})
	env.svc = svc
	t.Cleanup(func() { _ = svc.Close() })
	return env
}

func (e *botTestEnv) lastList() (agentproto.BotListResult, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.lists) == 0 {
		return agentproto.BotListResult{}, false
	}
	return e.lists[len(e.lists)-1], true
}

func ptr[T any](v T) *T { return &v }

// botInput is a new bot on Codex.
func botInput(name string) agentproto.BotUpsertInput {
	p := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.3-codex", "medium", "")
	return agentproto.BotUpsertInput{Name: &name, Profile: &p}
}

func wantInvalid(t *testing.T, err error, field string) {
	t.Helper()
	var invalid *agentproto.BotInvalidError
	if !errors.As(err, &invalid) || invalid.Field != field {
		t.Fatalf("err = %v, want an invalid %s", err, field)
	}
}

func TestBotCreateMakesAHiddenChatInTheSharedFolder(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	in := botInput("  Release   watcher ")
	in.Label = ptr(" Watches  releases ")
	view, err := svc.UpsertBot(context.Background(), in)
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if view.Name != "Release watcher" || view.Label != "Watches releases" || !strings.HasPrefix(view.ID, agentproto.BotIDPrefix) ||
		view.Avatar.Shape == "" || view.Avatar.Color == "" || view.State != agentproto.BotStateQuiet || view.Primary {
		t.Fatalf("unexpected bot: %+v", view)
	}
	if view.Profile.Model != "gpt-5.3-codex" {
		t.Fatalf("view profile = %+v, want the engine its chat runs on", view.Profile)
	}
	chat, proj, ok := svc.FindSession(view.ChatSessionID)
	if !ok || !chat.IsBotChat() || chat.BotID != view.ID || chat.Title != "Release watcher" || chat.IsHiddenChild() {
		t.Fatalf("unexpected chat: %+v", chat)
	}
	wantRoot, _ := filepath.EvalSymlinks(filepath.Join(env.stateDir, "bots", "workspace"))
	if !proj.IsBotWorkspace() || !proj.IsSystem() || proj.RootPath != wantRoot {
		t.Fatalf("unexpected project: %+v, want the hidden one at %s", proj, wantRoot)
	}
	// A second bot works in the same folder, and starts on the engine of the
	// primary bot, or Codex without one.
	second, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{Name: ptr("Helper")})
	if err != nil {
		t.Fatalf("UpsertBot without a profile: %v", err)
	}
	if sess, p, _ := svc.FindSession(second.ChatSessionID); p.ID != proj.ID || agentproto.EngineForProfile(sess.EffectiveUserSelection()) != agentproto.EngineCodex {
		t.Fatalf("second bot's chat = %+v in %q", sess, p.RootPath)
	}
	if got, ok := env.lastList(); !ok || len(got.Bots) != 2 || got.TimeZone == "" {
		t.Fatalf("broadcast = %+v", got)
	}
	// Bot chats are never auto-archived, even when settled.
	chat.SettledAt = ptr(int64(1))
	if isAutoArchiveSettledCandidate(chat) {
		t.Fatal("bot chat must never be an auto-archive candidate")
	}
}

func TestBotCreateValidatesAndRejectsDuplicates(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	create := func(in agentproto.BotUpsertInput) error {
		_, err := env.svc.UpsertBot(context.Background(), in)
		return err
	}
	if err := create(botInput("Scout")); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if err := create(botInput("scout")); !errors.Is(err, agentproto.ErrBotNameTaken) {
		t.Fatalf("duplicate name err = %v", err)
	}
	wantInvalid(t, create(botInput("   ")), "name")
	wantInvalid(t, create(agentproto.BotUpsertInput{}), "name")
	wantInvalid(t, create(botInput(strings.Repeat("x", agentproto.MaxBotNameRunes+1))), "name")
	long := botInput("Night owl")
	long.Label = ptr(strings.Repeat("x", agentproto.MaxBotLabelRunes+1))
	wantInvalid(t, create(long), "label")
	pace := botInput("Night owl")
	pace.CheckIn = &agentproto.BotCheckIn{EveryMinutes: 1}
	wantInvalid(t, create(pace), "check_in.every_minutes")
	unknown := botInput("Ghost")
	unknown.Profile = ptr(agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "", "", ""))
	wantInvalid(t, create(unknown), "profile")
	if n := len(env.svc.ListBots().Bots); n != 1 {
		t.Fatalf("bots = %d, want 1 (failed creates must leave nothing)", n)
	}
}

func TestBotUpdateChangesOnlyWhatItNames(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	in := botInput("Scout")
	in.Label, in.Section, in.Avatar = ptr("Looks around"), ptr("Work"), &agentproto.BotAvatar{Shape: "cat", Color: "teal"}
	view, err := svc.UpsertBot(context.Background(), in)
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	update := func(in agentproto.BotUpsertInput) agentproto.BotView {
		t.Helper()
		in.ID = view.ID
		got, err := svc.UpsertBot(context.Background(), in)
		if err != nil {
			t.Fatalf("update %+v: %v", in, err)
		}
		return got
	}
	got := update(agentproto.BotUpsertInput{Name: ptr("Pathfinder")})
	if got.Name != "Pathfinder" || got.Label != "Looks around" || got.Section != "Work" || got.Avatar != (agentproto.BotAvatar{Shape: "cat", Color: "teal"}) {
		t.Fatalf("renaming changed more than the name: %+v", got.Bot)
	}
	if chat, _, _ := svc.FindSession(view.ChatSessionID); chat.Title != "Pathfinder" {
		t.Fatalf("chat title = %q", chat.Title)
	}
	got = update(agentproto.BotUpsertInput{Pinned: ptr(true), Hidden: ptr(true), Label: ptr(""), Avatar: &agentproto.BotAvatar{Color: "red"}})
	if !got.Pinned || !got.Hidden || got.Label != "" || got.Avatar != (agentproto.BotAvatar{Shape: "cat", Color: "red"}) || got.Name != "Pathfinder" {
		t.Fatalf("update = %+v", got.Bot)
	}
	// Being primary is not an ordinary field: only set_primary changes it.
	if got = update(agentproto.BotUpsertInput{Primary: true}); got.Primary {
		t.Fatal("an update made the bot primary")
	}
	p := agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-6", "high", "")
	if got = update(agentproto.BotUpsertInput{Profile: &p}); got.Profile.Model != "gpt-6" || got.Profile.Effort != "high" {
		t.Fatalf("profile = %+v, want the new model on the chat", got.Profile)
	}
	// Another agent waits for the next message once the chat has begun.
	svc.RegisterDriver(otherBotTestDriver{})
	if _, _, _, err := svc.store.UpdateSessionAny(view.ChatSessionID, false, func(st *agentproto.Session) bool { st.MessageCount = 4; return true }); err != nil {
		t.Fatal(err)
	}
	p = agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-6", "high", "fast")
	if got = update(agentproto.BotUpsertInput{Profile: &p}); got.Profile.ServiceTier != "fast" {
		t.Fatalf("profile = %+v, want fast mode", got.Profile)
	}
	p = agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "", "", "default")
	if got = update(agentproto.BotUpsertInput{Profile: &p}); got.Profile.ServiceTier == "fast" || got.Profile.Model != "" || got.Profile.Effort != "" {
		t.Fatalf("profile = %+v, want the defaults again", got.Profile)
	}
	p = agentproto.NewUserSelectionProfile(agentproto.EngineFake, "fake-1", "", "default")
	if got = update(agentproto.BotUpsertInput{Profile: &p}); agentproto.EngineForProfile(got.Profile) != agentproto.EngineFake || got.Profile.Model != "fake-1" {
		t.Fatalf("profile = %+v, want the other agent", got.Profile)
	}
	if chat, _, _ := svc.FindSession(view.ChatSessionID); chat.PendingSelection == nil || chat.MessageCount != 4 {
		t.Fatalf("the chat should go on with the other agent: %+v", chat.PendingSelection)
	}
	p = agentproto.NewUserSelectionProfile(agentproto.EngineKimi, "", "", "")
	if _, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: view.ID, Profile: &p}); err == nil {
		t.Fatal("an agent this computer does not have was taken")
	}
	if _, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: "bot_gone", Name: ptr("X")}); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("updating a missing bot = %v", err)
	}
}

func TestPrimaryBotIsOnePerComputerAndCanMove(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	in := botInput("Assistant")
	in.Primary = true
	first, err := svc.UpsertBot(context.Background(), in)
	if err != nil || !first.Primary {
		t.Fatalf("UpsertBot = %+v, %v", first.Bot, err)
	}
	again := botInput("Second")
	again.Primary = true
	if _, err := svc.UpsertBot(context.Background(), again); !errors.Is(err, agentproto.ErrBotPrimaryExists) {
		t.Fatalf("second primary err = %v", err)
	}
	other, err := svc.UpsertBot(context.Background(), botInput("Other"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	primary := func() string {
		b, _ := svc.primaryBot()
		return b.ID
	}
	if primary() != first.ID {
		t.Fatal("the first bot is not the primary one")
	}
	if err := svc.SetPrimaryBot(other.ID); err != nil {
		t.Fatalf("SetPrimaryBot: %v", err)
	}
	if primary() != other.ID {
		t.Fatal("the primary bot did not move")
	}
	if err := svc.SetPrimaryBot("bot_gone"); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("SetPrimaryBot(missing) = %v", err)
	}
	// The user picked a bot on another computer.
	if err := svc.SetPrimaryBot(""); err != nil {
		t.Fatalf("clearing: %v", err)
	}
	if _, ok := svc.primaryBot(); ok {
		t.Fatal("this computer still has a primary bot")
	}
}

func TestBotsArrangeDuplicateAndPicture(t *testing.T) {
	env := newBotEnv(t, nil)
	svc := env.svc
	second := env.createBot(t, "Second")
	if err := svc.ArrangeBots(agentproto.BotArrangeInput{Bots: []agentproto.BotPlace{
		{ID: second.ID, Section: " Home  base ", Order: 0}, {ID: env.bot.ID, Order: 1, Pinned: true}, {ID: "bot_gone", Order: 2},
	}}); err != nil {
		t.Fatalf("ArrangeBots: %v", err)
	}
	list := svc.ListBots().Bots
	if list[0].ID != second.ID || list[0].Section != "Home base" || !list[1].Pinned {
		t.Fatalf("after arranging: %+v", list)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetBotAvatarImage(env.bot.ID, []byte("not a picture")); err == nil {
		t.Fatal("text was accepted as a picture")
	}
	withPicture, err := svc.SetBotAvatarImage(env.bot.ID, buf.Bytes())
	if err != nil || withPicture.Avatar.Image == "" {
		t.Fatalf("SetBotAvatarImage = %+v, %v", withPicture.Avatar, err)
	}

	saveMemory(t, svc, env.bot.ChatSessionID, "rule", "Never touch main.")
	env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	env.addRoutine(t, "Deploy hook", agentproto.BotTrigger{Type: agentproto.BotTriggerWebhook})
	copied, err := svc.DuplicateBot(context.Background(), env.bot.ID, "Watcher copy")
	if err != nil {
		t.Fatalf("DuplicateBot: %v", err)
	}
	if copied.Avatar != withPicture.Avatar || copied.ChatSessionID == env.bot.ChatSessionID || len(copied.Routines) != 2 || copied.Profile.Model != env.bot.Profile.Model {
		t.Fatalf("copy = %+v", copied)
	}
	for i, r := range copied.Routines {
		if r.Enabled || r.ID == env.view(t, env.bot.ID).Routines[i].ID {
			t.Fatalf("copied routine = %+v, want a paused one of its own", r)
		}
	}
	if img, err := svc.BotAvatarImage(copied.ID); err != nil || !bytes.Equal(img.Data, buf.Bytes()) {
		t.Fatalf("the copy has no picture: %v", err)
	}
	if rows, _ := svc.db.ListBotMemory(copied.ID, false); len(rows) != 0 {
		t.Fatalf("the copy took the memory: %+v", rows)
	}
	if got, err := svc.SetBotAvatarImage(env.bot.ID, nil); err != nil || got.Avatar.Image != "" || got.Avatar.Shape == "" {
		t.Fatalf("removing the picture = %+v, %v", got.Avatar, err)
	}
}

func TestBotDeleteRemovesEverythingAndKeepsWork(t *testing.T) {
	env := newBotEnv(t, nil)
	svc := env.svc
	work, _, err := svc.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{
		ProjectID: env.work.ProjectID,
		Title:     "Bot work",
		BotID:     env.bot.ID,
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: env.bot.ChatSessionID},
	})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	saveMemory(t, svc, env.bot.ChatSessionID, "fact", "CI runs on GitHub.")
	if err := svc.DeleteBot(context.Background(), env.bot.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if _, ok := svc.Bot(env.bot.ID); ok {
		t.Fatal("bot still listed")
	}
	if _, _, ok := svc.FindSession(env.bot.ChatSessionID); ok {
		t.Fatal("bot chat should be archived")
	}
	if rows, _ := svc.db.ListBotRoutines(); len(rows) != 0 {
		t.Fatalf("routines left: %+v", rows)
	}
	if rows, _ := svc.db.ListBotMemory(env.bot.ID, false); len(rows) != 0 {
		t.Fatalf("memory left: %+v", rows)
	}
	if kept, _, ok := svc.FindSession(work.ID); !ok || kept.BotID != "" {
		t.Fatalf("bot work should stay as an ordinary session: %+v, %v", kept, ok)
	}
	if err := svc.DeleteBot(context.Background(), env.bot.ID); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
}

func TestBotsReloadAndRecoverMissingChatAndFolder(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotTestEnv(t, stateDir)
	view, err := env.svc.UpsertBot(context.Background(), botInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	saveMemory(t, env.svc, view.ChatSessionID, "rule", "Watch CI.")
	if err := env.svc.SetBotSettings(agentproto.BotSettingsInput{TimeZone: ptr("Europe/Paris")}); err != nil {
		t.Fatalf("SetBotSettings: %v", err)
	}
	wantInvalid(t, env.svc.SetBotSettings(agentproto.BotSettingsInput{TimeZone: ptr("Mars/Base")}), "time_zone")
	// Lose the chat and the workspace while the server is down.
	if _, err := env.svc.DeleteSession(context.Background(), view.ChatSessionID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(stateDir, "bots", "workspace")); err != nil {
		t.Fatalf("remove workspace: %v", err)
	}
	_ = env.svc.Close()

	env2 := newBotTestEnv(t, stateDir)
	got, ok := env2.svc.Bot(view.ID)
	if !ok {
		t.Fatal("bot not reloaded")
	}
	if got.ChatSessionID == view.ChatSessionID {
		t.Fatal("a lost chat must be recreated with a new session")
	}
	chat, _, ok := env2.svc.FindSession(got.ChatSessionID)
	if !ok || !chat.IsBotChat() || chat.BotID != view.ID {
		t.Fatalf("recreated chat = %+v, %v", chat, ok)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "bots", "workspace")); err != nil {
		t.Fatalf("workspace not recreated: %v", err)
	}
	if list := env2.svc.ListBots(); list.TimeZone != "Europe/Paris" || list.TimeZoneSetting != "Europe/Paris" {
		t.Fatalf("time zone = %q (%q), want the user's choice kept", list.TimeZone, list.TimeZoneSetting)
	}
	// Memory is not in the chat, so a new chat keeps it.
	if blk, _ := env2.svc.botTurnBlock(chat); !strings.Contains(blk, "- Watch CI. (mem_") {
		t.Fatalf("memory lost across the reload:\n%s", blk)
	}
}

func TestBotTurnBlockCarriesWhatTheBotKnows(t *testing.T) {
	env := newBotEnv(t, nil)
	svc := env.svc
	if _, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{ID: env.bot.ID, Label: ptr("Keeps an eye on releases.")}); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	chat := env.chat(t)
	blk, ok := svc.botTurnBlock(chat)
	if !ok || !strings.HasPrefix(blk, "<kong_bot>\nYou are Watcher, a Kong bot. Your label: Keeps an eye on releases.") {
		t.Fatalf("block = %q", blk)
	}
	mustContain(t, "an empty memory", blk, "Your rules:\n(none yet)", "What you know:\n(nothing yet)", "Now: Monday 2026-12-14 09:00, time zone ")
	if strings.Contains(blk, "Your routines") || strings.Contains(blk, "What you offered lately") {
		t.Fatalf("block lists routines or offers it does not have:\n%s", blk)
	}
	saveMemory(t, svc, chat.ID, "rule", "Only ever touch the release branch.")
	saveMemory(t, svc, chat.ID, "about_you", "Lives in Shanghai.")
	saveMemory(t, svc, chat.ID, "log", "Checked the 0.2.68 release.")
	r := env.addRoutine(t, "Morning brief", schedule(agentproto.BotTrigger{TimeOfDay: "08:30"}))
	if err := svc.EnableBotRoutine(r.ID, false); err != nil {
		t.Fatalf("EnableBotRoutine: %v", err)
	}
	if _, err := svc.addBotOffer(env.bot.Bot, agentproto.BotOffer{Kind: agentproto.BotOfferWork, Title: "Tidy the changelog"}); err != nil {
		t.Fatalf("addBotOffer: %v", err)
	}
	blk, _ = svc.botTurnBlock(chat)
	mustContain(t, "the block", blk,
		"Your rules:\n- Only ever touch the release branch. (mem_",
		"About the user (shared by all their bots):\n- Lives in Shanghai. (mem_",
		"Your recent work (oldest first):\n- 2026-12-14: Checked the 0.2.68 release.",
		"- Morning brief ("+r.ID+"), paused",
		"- Tidy the changelog (waiting for their answer)",
	)
	// More facts than the block carries: the oldest are left out and the
	// bot is told how to find them.
	for i := range 200 {
		saveMemory(t, svc, chat.ID, "fact", fmt.Sprintf("Fact number %d about the release pipeline.", i))
	}
	blk, _ = svc.botTurnBlock(chat)
	if !strings.Contains(blk, "older entries are not shown here; find them with bot_memory search.") ||
		!strings.Contains(blk, "Fact number 199 ") || strings.Contains(blk, "Fact number 0 ") {
		t.Fatalf("facts past the cap should drop oldest first with a note:\n%s", blk)
	}
	work := chat
	work.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindRoot}
	if _, ok := svc.botTurnBlock(work); ok {
		t.Fatal("bot work receives only its task prompt")
	}
}

func TestBotBlockLanguageAndPrimary(t *testing.T) {
	b := agentproto.Bot{Name: "助理", Language: "zh-Hans", Primary: true}
	got := composeBotBlock(b, botBlockInput{})
	mustContain(t, "the primary bot's block", got,
		"Write to the user in Simplified Chinese, whatever language a routine or a page is in, unless they write to you in another language.",
		"You are the user's primary bot", "make the new bot with kong_api",
		`Use "needs_you" when they must act or decide.`, "call bot_report once as the very last step",
		"suggest it with bot_offer and wait for their answer",
	)
	got = composeBotBlock(agentproto.Bot{Name: "Scout"}, botBlockInput{})
	if strings.Contains(got, "Write to the user in") || strings.Contains(got, "primary bot") {
		t.Fatalf("another bot is told about things that are not its own:\n%s", got)
	}
	mustContain(t, "every bot's block", got, "You can do anything the user can do in Kong with kong_api", "never wait for the user.", "do not try it again or get the same result another way")
}

func TestTurnOriginAndRefsForPrompt(t *testing.T) {
	event := func(kind, ref string) agentproto.SystemEventEnvelope {
		return agentproto.SystemEventEnvelope{Kind: kind, Title: "Title", Body: "Body", Ref: ref}
	}
	routine := event(agentproto.TurnItemSourceBotRoutine, "run_a")
	cases := []struct {
		prompt string
		sched  bool
		want   string
		refs   string
	}{
		{"remember I like short answers", false, TurnOriginUser, ""},
		{agentproto.FormatSystemEventPrompt(routine), false, TurnOriginRoutine, "run_a"},
		// Events waiting while the chat was busy drain together as one turn.
		{agentproto.FormatSystemEventPrompts([]agentproto.SystemEventEnvelope{
			event(agentproto.TurnItemSourceSessionWake, ""), routine, event(agentproto.TurnItemSourceBotRoutine, "run_b"),
		}), false, TurnOriginRoutine, "run_a,run_b"},
		{agentproto.FormatSystemEventPrompt(event(agentproto.TurnItemSourceSessionWake, "")), false, TurnOriginSystem, ""},
		{agentproto.FormatSystemEventPrompt(event(agentproto.TurnItemSourceBotCheckIn, "")), false, TurnOriginCheckIn, ""},
		{agentproto.FormatSystemEventPrompt(event(agentproto.TurnItemSourceBotHello, "")), false, TurnOriginHello, ""},
		{"", true, TurnOriginSystem, ""},
	}
	for i, c := range cases {
		if got := turnOriginForPrompt(c.prompt, c.sched); got != c.want {
			t.Errorf("case %d: origin = %q, want %q", i, got, c.want)
		}
		if got := strings.Join(turnRefsForPrompt(c.prompt), ","); got != c.refs {
			t.Errorf("case %d: refs = %q, want %q", i, got, c.refs)
		}
	}
}

func TestBotChatSlashCommandsReachTheBot(t *testing.T) {
	env := newBotEnv(t, nil)
	var seen []string
	env.svc.RegisterSlashCommandHandler(func(_ context.Context, sessionID, _ string, _ bool) (SlashCommandResult, error) {
		seen = append(seen, sessionID)
		return SlashCommandResult{Handled: true}, nil
	})
	res, err := env.svc.dispatchSlashCommand(context.Background(), env.bot.ChatSessionID, "/goal ship the release", false)
	if err != nil || res.Handled || len(seen) != 0 {
		t.Fatalf("a bot chat must pass /goal to the bot: res=%+v err=%v handlers=%v", res, err, seen)
	}
	if res, _ := env.svc.dispatchSlashCommand(context.Background(), env.work.ID, "/goal ship it", false); !res.Handled || len(seen) != 1 {
		t.Fatalf("an ordinary session keeps its slash commands: res=%+v handlers=%v", res, seen)
	}
}

func TestBotForkedWorkKeepsTheBotID(t *testing.T) {
	env := newBotEnv(t, nil)
	svc := env.svc
	fork, _, err := svc.CreateSession(env.work.ProjectID, "Fork", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	got := svc.adoptForkedSession(fork, env.bot.ChatSessionID, env.bot.ID)
	if got.BotID != env.bot.ID || got.Lineage.SpawnedBySessionID != env.bot.ChatSessionID {
		t.Fatalf("a fork a bot asked for is the bot's work: %+v", got)
	}
	// Another session adopting it later never takes the bot's work away.
	again := svc.adoptForkedSession(got, "sess-other", "")
	if again.BotID != env.bot.ID || again.Lineage.SpawnedBySessionID != env.bot.ChatSessionID {
		t.Fatalf("adoption must only fill what is missing: %+v", again)
	}
	plain, _, _ := svc.CreateSession(env.work.ProjectID, "Plain fork", "", "")
	if p := svc.adoptForkedSession(plain, "sess-user", ""); p.BotID != "" || p.Lineage.SpawnedBySessionID != "sess-user" {
		t.Fatalf("a fork a person asked for is not bot work: %+v", p)
	}
}
