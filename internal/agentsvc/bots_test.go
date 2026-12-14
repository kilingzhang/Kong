//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// botTestDriver makes the codex engine available without starting a provider.
type botTestDriver struct{}

func (botTestDriver) Name() string { return agentproto.DriverCodex }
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

func codexBotProfile() agentproto.ExecutionProfile {
	return agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "gpt-5.3-codex", "medium", "")
}

func blankBotInput(name string) agentproto.BotUpsertInput {
	return agentproto.BotUpsertInput{
		Name:        name,
		Role:        "Keeps an eye on releases",
		Profile:     codexBotProfile(),
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		DecidesFor:  agentproto.BotDecidesOwnWork,
		QuietHours:  agentproto.DefaultBotQuietHours(),
		Enabled:     true,
	}
}

func TestBotCreateMakesHiddenChatOwnFolderAndFiles(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	view, err := svc.UpsertBot(context.Background(), blankBotInput("  Release   watcher "))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if view.Name != "Release watcher" || !strings.HasPrefix(view.ID, agentproto.BotIDPrefix) || view.AvatarSeed == 0 {
		t.Fatalf("unexpected bot: %+v", view.Bot)
	}
	if !view.OwnProject || view.State != agentproto.BotStateQuiet || !view.Enabled {
		t.Fatalf("unexpected bot state: %+v", view)
	}
	chat, proj, ok := svc.FindSession(view.ChatSessionID)
	if !ok {
		t.Fatal("bot chat missing")
	}
	if !chat.IsBotChat() || chat.BotID != view.ID || chat.Title != "Release watcher" || chat.ProjectID != view.ProjectID {
		t.Fatalf("unexpected chat: %+v", chat)
	}
	if chat.RuntimeMode != agentproto.RuntimeModeWorkspaceWrite || chat.IsHiddenChild() {
		t.Fatalf("chat runtime %q hidden child %v", chat.RuntimeMode, chat.IsHiddenChild())
	}
	if !proj.IsBotWorkspace() || !proj.IsSystem() || proj.Meta[agentproto.ProjectMetaBotIDKey] != view.ID {
		t.Fatalf("unexpected project: %+v", proj)
	}
	wantRoot, _ := filepath.EvalSymlinks(filepath.Join(env.stateDir, "bots", view.ID, "workspace"))
	if proj.RootPath != wantRoot {
		t.Fatalf("project root = %q, want %q", proj.RootPath, wantRoot)
	}
	instr, err := svc.BotInstructions(view.ID)
	if err != nil || instr.Revision != 1 || !strings.Contains(instr.Text, "# Release watcher") {
		t.Fatalf("instructions = %+v, %v", instr, err)
	}
	if _, err := os.Stat(filepath.Join(env.stateDir, "bots", view.ID, "memory", "MEMORY.md")); err != nil {
		t.Fatalf("MEMORY.md: %v", err)
	}
	if got, ok := env.lastList(); !ok || len(got.Bots) != 1 || got.Bots[0].ID != view.ID {
		t.Fatalf("broadcast = %+v", got)
	}
	// Bot chats are never auto-archived, even when settled.
	settled := int64(1)
	chat.SettledAt = &settled
	if isAutoArchiveSettledCandidate(chat) {
		t.Fatal("bot chat must never be an auto-archive candidate")
	}
}

func TestBotCreateValidatesAndRejectsDuplicates(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	if _, err := svc.UpsertBot(context.Background(), blankBotInput("Scout")); err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if _, err := svc.UpsertBot(context.Background(), blankBotInput("scout")); !errors.Is(err, agentproto.ErrBotNameTaken) {
		t.Fatalf("duplicate name err = %v", err)
	}
	var invalid *agentproto.BotInvalidError
	if _, err := svc.UpsertBot(context.Background(), blankBotInput("   ")); !errors.As(err, &invalid) || invalid.Field != "name" {
		t.Fatalf("blank name err = %v", err)
	}
	long := blankBotInput(strings.Repeat("x", agentproto.MaxBotNameRunes+1))
	if _, err := svc.UpsertBot(context.Background(), long); !errors.As(err, &invalid) || invalid.Field != "name" {
		t.Fatalf("long name err = %v", err)
	}
	bad := blankBotInput("Night owl")
	bad.QuietHours = agentproto.BotQuietHours{Enabled: true, Start: "25:00", End: "08:00"}
	if _, err := svc.UpsertBot(context.Background(), bad); !errors.As(err, &invalid) || invalid.Field != "quiet_hours.start" {
		t.Fatalf("bad quiet hours err = %v", err)
	}
	unknown := blankBotInput("Ghost")
	unknown.Profile = agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "", "", "")
	if _, err := svc.UpsertBot(context.Background(), unknown); !errors.As(err, &invalid) || invalid.Field != "profile" {
		t.Fatalf("unavailable engine err = %v", err)
	}
	if n := len(svc.ListBots().Bots); n != 1 {
		t.Fatalf("bots = %d, want 1 (failed creates must leave nothing)", n)
	}
	entries, _ := os.ReadDir(filepath.Join(env.stateDir, "bots"))
	if len(entries) != 1 {
		t.Fatalf("bot folders = %d, want 1", len(entries))
	}
}

func TestBotUpdateRenamesChatAndProjectAndGuardsRuntimeMode(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	view, err := svc.UpsertBot(context.Background(), blankBotInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	in := blankBotInput("Pathfinder")
	in.ID = view.ID
	in.DecidesFor = agentproto.BotDecidesAll
	in.QuietHours = agentproto.BotQuietHours{Enabled: true, Start: "23:30", End: "07:15"}
	updated, err := svc.UpsertBot(context.Background(), in)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Name != "Pathfinder" || updated.DecidesFor != agentproto.BotDecidesAll || updated.QuietHours.Start != "23:30" {
		t.Fatalf("unexpected update: %+v", updated.Bot)
	}
	chat, proj, _ := svc.FindSession(view.ChatSessionID)
	if chat.Title != "Pathfinder" || proj.Name != "Pathfinder" {
		t.Fatalf("chat title %q project name %q", chat.Title, proj.Name)
	}
	raise := in
	raise.RuntimeMode = agentproto.RuntimeModeFullAccess
	var invalid *agentproto.BotInvalidError
	if _, err := svc.UpsertBot(context.Background(), raise); !errors.As(err, &invalid) || invalid.Field != "runtime_mode" {
		t.Fatalf("unconfirmed raise err = %v", err)
	}
	raise.Confirmed = true
	raised, err := svc.UpsertBot(context.Background(), raise)
	if err != nil || raised.RuntimeMode != agentproto.RuntimeModeFullAccess {
		t.Fatalf("confirmed raise = %+v, %v", raised.Bot, err)
	}
	// Lowering never needs confirmation.
	lower := in
	lower.RuntimeMode = agentproto.RuntimeModeReadOnly
	if got, err := svc.UpsertBot(context.Background(), lower); err != nil || got.RuntimeMode != agentproto.RuntimeModeReadOnly {
		t.Fatalf("lower = %+v, %v", got.Bot, err)
	}
	// Disable keeps the bot and its chat.
	off := lower
	off.Enabled = false
	if got, err := svc.UpsertBot(context.Background(), off); err != nil || got.Enabled {
		t.Fatalf("disable = %+v, %v", got.Bot, err)
	}
}

func TestBotMovesBetweenOwnFolderAndProject(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	repo := t.TempDir()
	userProj, _, err := svc.AddProject("Kong", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	view, err := svc.UpsertBot(context.Background(), blankBotInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	ownProjectID := view.ProjectID
	in := blankBotInput("Scout")
	in.ID = view.ID
	in.ProjectID = userProj.ID
	moved, err := svc.UpsertBot(context.Background(), in)
	if err != nil {
		t.Fatalf("move to project: %v", err)
	}
	if moved.ProjectID != userProj.ID || moved.OwnProject {
		t.Fatalf("moved = %+v", moved.Bot)
	}
	if chat, _, _ := svc.FindSession(view.ChatSessionID); chat.ProjectID != userProj.ID {
		t.Fatalf("chat project = %q", chat.ProjectID)
	}
	if _, ok := svc.store.FindProject(ownProjectID); ok {
		t.Fatal("the unused own folder project should be removed")
	}
	in.ProjectID = ""
	back, err := svc.UpsertBot(context.Background(), in)
	if err != nil || !back.OwnProject || back.ProjectID == userProj.ID {
		t.Fatalf("move back = %+v, %v", back.Bot, err)
	}
	if _, err := svc.UpsertBot(context.Background(), agentproto.BotUpsertInput{
		ID: view.ID, Name: "Scout", Profile: codexBotProfile(), ProjectID: back.ProjectID, Enabled: true,
	}); err == nil {
		t.Fatal("choosing a system project directly must fail")
	}
}

func TestBotDeleteRemovesEverythingAndKeepsWork(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	repo := t.TempDir()
	userProj, _, err := svc.AddProject("Kong", repo)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	view, err := svc.UpsertBot(context.Background(), blankBotInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	work, _, err := svc.CreateSessionWithContext(context.Background(), agentproto.CreateSessionOptions{
		ProjectID: userProj.ID,
		Title:     "Bot work",
		BotID:     view.ID,
		Lineage:   &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: view.ChatSessionID},
	})
	if err != nil {
		t.Fatalf("create work: %v", err)
	}
	if got, _ := svc.botView(view.ID); got.WorkCount != 1 {
		t.Fatalf("work count = %d", got.WorkCount)
	}
	if err := svc.DeleteBot(context.Background(), view.ID); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if _, ok := svc.Bot(view.ID); ok {
		t.Fatal("bot still listed")
	}
	if _, _, ok := svc.FindSession(view.ChatSessionID); ok {
		t.Fatal("bot chat should be archived")
	}
	if _, ok := svc.store.FindProject(view.ProjectID); ok {
		t.Fatal("own folder project should be removed")
	}
	if _, err := os.Stat(filepath.Join(env.stateDir, "bots", view.ID)); !os.IsNotExist(err) {
		t.Fatalf("bot folder still exists: %v", err)
	}
	kept, _, ok := svc.FindSession(work.ID)
	if !ok || kept.BotID != "" {
		t.Fatalf("bot work should stay as an ordinary session: %+v, %v", kept, ok)
	}
	if err := svc.DeleteBot(context.Background(), view.ID); !errors.Is(err, agentproto.ErrBotNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
}

func TestBotsReloadAndRecoverMissingChatAndFiles(t *testing.T) {
	stateDir := t.TempDir()
	env := newBotTestEnv(t, stateDir)
	view, err := env.svc.UpsertBot(context.Background(), blankBotInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if _, err := env.svc.SaveBotInstructions(agentproto.BotFileSaveInput{ID: view.ID, Text: "# Scout\n\nWatch CI.\n", BaseRevision: 1}); err != nil {
		t.Fatalf("SaveBotInstructions: %v", err)
	}
	// Lose the chat and the memory file while the server is down.
	if _, err := env.svc.DeleteSession(context.Background(), view.ChatSessionID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if err := os.Remove(filepath.Join(stateDir, "bots", view.ID, "memory", "MEMORY.md")); err != nil {
		t.Fatalf("remove memory: %v", err)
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
	instr, err := env2.svc.BotInstructions(view.ID)
	if err != nil || !strings.Contains(instr.Text, "Watch CI.") || instr.Revision != 2 {
		t.Fatalf("instructions after reload = %+v, %v", instr, err)
	}
	if v, _ := env2.svc.botView(view.ID); !v.FilesRecreated {
		t.Fatal("recreated files should be reported to the bot page")
	}
}

func TestBotInstructionsRevisionConflict(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	view, err := env.svc.UpsertBot(context.Background(), blankBotInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	if res, err := env.svc.SaveBotInstructions(agentproto.BotFileSaveInput{ID: view.ID, Text: "one", BaseRevision: 1}); err != nil || res.Revision != 2 {
		t.Fatalf("first save = %+v, %v", res, err)
	}
	if _, err := env.svc.SaveBotInstructions(agentproto.BotFileSaveInput{ID: view.ID, Text: "stale", BaseRevision: 1}); !errors.Is(err, agentproto.ErrBotRevisionConflict) {
		t.Fatalf("stale save err = %v", err)
	}
	if instr, _ := env.svc.BotInstructions(view.ID); instr.Text != "one" {
		t.Fatalf("a conflicting save must write nothing, got %q", instr.Text)
	}
	big := strings.Repeat("a", agentproto.MaxBotInstructionsBytes+1)
	if _, err := env.svc.SaveBotInstructions(agentproto.BotFileSaveInput{ID: view.ID, Text: big, BaseRevision: 2}); err == nil {
		t.Fatal("oversized instructions must be refused")
	}
}

func TestBotTurnBlockCarriesIdentityInstructionsAndMemory(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	view, err := svc.UpsertBot(context.Background(), blankBotInput("Scout"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	chat, _, _ := svc.FindSession(view.ChatSessionID)
	blk, ok := svc.botTurnBlock(chat)
	if !ok || !strings.HasPrefix(blk, "<kong_bot>\nYou are Scout, a Kong bot. Your role: Keeps an eye on releases.") {
		t.Fatalf("block = %q", blk)
	}
	if !strings.Contains(blk, "# Scout") || !strings.Contains(blk, "(nothing yet)") || strings.Contains(blk, "deciding one pending request") {
		t.Fatalf("block content = %q", blk)
	}
	memPath, _ := svc.bots.files.memoryPath(view.ID)
	long := strings.Repeat("- remember this line\n", 600)
	if err := os.WriteFile(memPath, []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	blk, _ = svc.botTurnBlock(chat)
	if !strings.Contains(blk, botMemoryTruncationNotice) || len(blk) > botMemoryInjectBytes+4096 {
		t.Fatalf("memory should be cut at 8 KB with a notice (block %d bytes)", len(blk))
	}
	work := chat
	work.Lineage = agentproto.SessionLineage{Kind: agentproto.LineageKindRoot}
	if _, ok := svc.botTurnBlock(work); ok {
		t.Fatal("bot work receives only its task prompt")
	}
}

func TestTurnOriginForPrompt(t *testing.T) {
	chat := agentproto.Session{BotID: "bot_a", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindBot}}
	decision := agentproto.Session{BotID: "bot_a", Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting},
		SideChat: &agentproto.SideChatState{Purpose: agentproto.SideChatPurposeBotDecision}}
	routine := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceBotRoutine, Title: "Morning brief", Body: "Write my morning brief."})
	wake := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{Kind: agentproto.TurnItemSourceSessionWake, Body: "done"})
	// Events waiting while the chat was busy drain together as one turn.
	batch := agentproto.FormatSystemEventPrompts([]agentproto.SystemEventEnvelope{
		{Kind: agentproto.TurnItemSourceSessionWake, Body: "done"},
		{Kind: agentproto.TurnItemSourceBotRoutine, Title: "Morning brief", Body: "Write my morning brief."},
	})
	cases := []struct {
		sess   agentproto.Session
		prompt string
		sched  bool
		want   string
	}{
		{chat, "remember I like short answers", false, TurnOriginUser},
		{chat, routine, false, TurnOriginScheduled},
		{chat, batch, false, TurnOriginScheduled},
		{chat, wake, false, TurnOriginSystem},
		{chat, "", true, TurnOriginSystem},
		{decision, "anything", false, TurnOriginDecision},
	}
	for i, c := range cases {
		if got := turnOriginForPrompt(c.sess, c.prompt, c.sched); got != c.want {
			t.Errorf("case %d: origin = %q, want %q", i, got, c.want)
		}
	}
}

func TestBotChatSlashCommandsReachTheBot(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	view, err := svc.UpsertBot(context.Background(), blankBotInput("Release watcher"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	var seen []string
	svc.RegisterSlashCommandHandler(func(_ context.Context, sessionID, _ string, _ bool) (SlashCommandResult, error) {
		seen = append(seen, sessionID)
		return SlashCommandResult{Handled: true}, nil
	})
	res, err := svc.dispatchSlashCommand(context.Background(), view.ChatSessionID, "/goal ship the release", false)
	if err != nil || res.Handled || len(seen) != 0 {
		t.Fatalf("a bot chat must pass /goal to the bot: res=%+v err=%v handlers=%v", res, err, seen)
	}
	proj, _, err := svc.AddProject("Tmp", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Plain", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if res, _ := svc.dispatchSlashCommand(context.Background(), sess.ID, "/goal ship it", false); !res.Handled || len(seen) != 1 {
		t.Fatalf("an ordinary session keeps its slash commands: res=%+v handlers=%v", res, seen)
	}
}

func TestBotForkedWorkKeepsTheBotID(t *testing.T) {
	env := newBotTestEnv(t, t.TempDir())
	svc := env.svc
	view, err := svc.UpsertBot(context.Background(), blankBotInput("Release watcher"))
	if err != nil {
		t.Fatalf("UpsertBot: %v", err)
	}
	proj, _, err := svc.AddProject("Tmp", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	fork, _, err := svc.CreateSession(proj.ID, "Fork", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	got := svc.adoptForkedSession(fork, view.ChatSessionID, view.ID)
	if got.BotID != view.ID || got.Lineage.SpawnedBySessionID != view.ChatSessionID {
		t.Fatalf("a fork a bot asked for is the bot's work: %+v", got)
	}
	// Another session adopting it later never takes the bot's work away.
	again := svc.adoptForkedSession(got, "sess-other", "")
	if again.BotID != view.ID || again.Lineage.SpawnedBySessionID != view.ChatSessionID {
		t.Fatalf("adoption must only fill what is missing: %+v", again)
	}
	plain, _, _ := svc.CreateSession(proj.ID, "Plain fork", "", "")
	if p := svc.adoptForkedSession(plain, "sess-user", ""); p.BotID != "" || p.Lineage.SpawnedBySessionID != "sess-user" {
		t.Fatalf("a fork a person asked for is not bot work: %+v", p)
	}
}

func TestBotBlockAsksForTheBotsLanguage(t *testing.T) {
	b := agentproto.Bot{Name: "助理", Language: "zh-Hans"}
	if got := composeBotBlock(b, "", "", false); !strings.Contains(got, "Write to the user in Simplified Chinese, unless they write to you in another language.") {
		t.Fatalf("block without the language line:\n%s", got)
	}
	b.Language = ""
	if got := composeBotBlock(b, "", "", false); strings.Contains(got, "Write to the user in") {
		t.Fatalf("block names a language the bot has none of:\n%s", got)
	}
	if got := composeBotBlock(b, "", "", false); !strings.Contains(got, `Use "needs_you" when anything in the report needs the user to act or decide.`) ||
		!strings.Contains(got, "call bot_report once as the very last step") {
		t.Fatalf("block misses the report rules:\n%s", got)
	}
}

// TestOnlyTheAssistantIsToldItCanDoEverything checks that the assistant's
// block says it can do anything the user can do in Kong, and that an extra
// bot's block and a decision side chat's block do not.
func TestOnlyTheAssistantIsToldItCanDoEverything(t *testing.T) {
	assistant := agentproto.Bot{Name: "Assistant", Main: true}
	got := composeBotBlock(assistant, "", "", false)
	if !strings.Contains(got, "anything they can do in Kong with kong_api") {
		t.Fatalf("the assistant's block misses kong_api:\n%s", got)
	}
	// A bot's regular checks belong on its watch list, which gives it a real
	// heartbeat, not on a routine the assistant makes up.
	if !strings.Contains(got, "agent.bots.watch.add rather than making a routine") {
		t.Fatalf("the assistant's block does not say how a bot keeps watch:\n%s", got)
	}
	if got := composeBotBlock(assistant, "", "", true); strings.Contains(got, "kong_api") {
		t.Fatalf("a decision side chat is told about kong_api:\n%s", got)
	}
	if got := composeBotBlock(agentproto.Bot{Name: "Scout"}, "", "", false); strings.Contains(got, "kong_api") {
		t.Fatalf("an extra bot is told about kong_api:\n%s", got)
	}
}
