//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// botNotifyDelay coalesces bot list broadcasts caused by bursts of session updates.
const botNotifyDelay = 150 * time.Millisecond

// botManager owns the bots of this host. Bot chats, routines, and decisions are
// ordinary sessions and scheduled tasks; the manager only keeps the bot records
// and the per-bot meta (reports, usage, alerts) that spans sessions.
type botManager struct {
	mu sync.Mutex
	// lifeMu keeps giving a bot its heartbeat routine from interleaving with
	// another such call or with deleting the bot. Taken before mu and the
	// scheduled task store.
	lifeMu            sync.Mutex
	bots              map[string]*agentproto.Bot
	meta              botsMetaDoc
	files             *botFiles
	filesRecreated    map[string]bool
	lastBroadcastJSON string
	notifyTimer       *time.Timer
	nudgeTimer        *time.Timer // an early heartbeat waiting for a burst of session events to end
	peerSessions      func() []PeerSessions
	peerSearch        func(ctx context.Context, args json.RawMessage) []PeerSearch
	closed            bool
}

// botsMetaDoc is persisted as the bots_meta config value.
type botsMetaDoc struct {
	Reports    map[string][]botReportRecord  `json:"reports,omitempty"`
	Usage      map[string]map[string]int64   `json:"usage,omitempty"` // bot ID -> "YYYY-MM-DD" -> tokens
	Alerts     []botAlertRecord              `json:"alerts,omitempty"`
	Heartbeats map[string]*botHeartbeatState `json:"heartbeats,omitempty"` // bot ID -> watch list and what the last heartbeat saw
}

func newBotManager(stateDir string) *botManager {
	return &botManager{
		bots:           make(map[string]*agentproto.Bot),
		files:          newBotFiles(stateDir),
		filesRecreated: make(map[string]bool),
	}
}

// initBots loads bots and repairs anything lost while the server was down:
// missing files are recreated empty, and a missing chat or own folder is recreated.
func (s *Service) initBots() {
	m := newBotManager(s.stateDir)
	s.bots = m
	if s.db == nil {
		return
	}
	rows, metaJSON, err := s.db.LoadBotsState()
	if err != nil {
		s.diagEvent("agent", "bots.load_failed", map[string]any{"error": err.Error()})
		return
	}
	for _, row := range rows {
		var b agentproto.Bot
		if json.Unmarshal([]byte(row.DataJSON), &b) != nil || !isSafeBotID(b.ID) {
			continue
		}
		cp := b
		m.bots[b.ID] = &cp
	}
	if strings.TrimSpace(metaJSON) != "" {
		_ = json.Unmarshal([]byte(metaJSON), &m.meta)
	}
	s.recoverBots()
}

func (s *Service) closeBots() {
	if s == nil || s.bots == nil {
		return
	}
	m := s.bots
	m.mu.Lock()
	m.closed = true
	if m.notifyTimer != nil {
		m.notifyTimer.Stop()
		m.notifyTimer = nil
	}
	if m.nudgeTimer != nil {
		m.nudgeTimer.Stop()
		m.nudgeTimer = nil
	}
	m.mu.Unlock()
}

func (s *Service) recoverBots() {
	m := s.bots
	m.mu.Lock()
	ids := make([]string, 0, len(m.bots))
	for id := range m.bots {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	sort.Strings(ids)
	changed := false
	for _, id := range ids {
		m.mu.Lock()
		b := m.bots[id].Clone()
		m.mu.Unlock()
		recreated, err := m.files.ensure(b.ID, botBlankInstructions(b.Name), b.OwnProject)
		if err != nil {
			s.diagEvent("agent", "bots.files_repair_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
		if recreated {
			m.mu.Lock()
			m.filesRecreated[b.ID] = true
			m.mu.Unlock()
		}
		next, repaired, err := s.repairBotSessionAndProject(context.Background(), b)
		if err != nil {
			s.diagEvent("agent", "bots.chat_repair_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			continue
		}
		if repaired {
			m.mu.Lock()
			if cur := m.bots[b.ID]; cur != nil {
				*cur = next
			}
			m.mu.Unlock()
			changed = true
		}
	}
	s.archiveInterruptedDecisionChats()
	if changed {
		m.mu.Lock()
		_ = s.saveBotsLocked()
		m.mu.Unlock()
	}
}

// repairBotSessionAndProject recreates a lost own folder project and a lost bot chat.
func (s *Service) repairBotSessionAndProject(ctx context.Context, b agentproto.Bot) (agentproto.Bot, bool, error) {
	repaired := false
	if _, ok := s.store.FindProject(b.ProjectID); !ok {
		proj, err := s.ensureBotOwnProject(b.ID, b.Name)
		if err != nil {
			return b, false, err
		}
		b.ProjectID = proj.ID
		b.OwnProject = true
		repaired = true
	}
	if sess, _, ok := s.store.FindSession(b.ChatSessionID); ok && sess.IsBotChat() && sess.BotID == b.ID {
		if sess.ProjectID != b.ProjectID {
			if _, _, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) { st.ProjectID = b.ProjectID }); err != nil {
				return b, repaired, err
			}
		}
		return b, repaired, nil
	}
	chat, err := s.createBotChat(ctx, b)
	if err != nil {
		return b, repaired, err
	}
	b.ChatSessionID = chat.ID
	s.EmitSchedulerEvent(chat.ID, agentproto.SchedulerEventMeta{
		Module:    agentproto.SchedulerModuleBot,
		EventKind: agentproto.BotEventChatRecreated,
		Title:     "This chat was recreated after its session was lost",
	})
	return b, true, nil
}

// ensureBotOwnProject creates or reuses the hidden project rooted at the bot's workspace folder.
func (s *Service) ensureBotOwnProject(botID, name string) (agentproto.Project, error) {
	root, err := s.bots.files.workspacePath(botID)
	if err != nil {
		return agentproto.Project{}, err
	}
	if _, err := s.bots.files.ensure(botID, botBlankInstructions(name), true); err != nil {
		return agentproto.Project{}, err
	}
	proj, snap, _, err := s.store.addProjectWithMeta(name, root, map[string]string{
		agentproto.ProjectMetaSystemKey: agentproto.SessionRoleBot,
		agentproto.ProjectMetaBotIDKey:  botID,
	})
	if err != nil {
		return agentproto.Project{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, nil
}

func (s *Service) createBotChat(ctx context.Context, b agentproto.Bot) (agentproto.Session, error) {
	profile := agentproto.NormalizeExecutionProfile(b.Profile.Clone())
	sess, _, err := s.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID:     b.ProjectID,
		Title:         b.Name,
		UserSelection: &profile,
		RuntimeMode:   b.RuntimeMode,
		Lineage:       &agentproto.SessionLineage{Kind: agentproto.LineageKindBot},
		BotID:         b.ID,
	})
	return sess, err
}

func newBotID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, 12)
	for i := range buf {
		buf[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return agentproto.BotIDPrefix + string(buf)
}

func newBotAvatarSeed() uint64 {
	for {
		if seed := rand.Uint64(); seed != 0 {
			return seed
		}
	}
}

func botBlankInstructions(name string) string {
	return "# " + name + "\n\nDescribe this bot's job here.\n"
}

// botInput is a validated BotUpsertInput.
type botInput struct {
	name        string
	role        string
	runtimeMode string
	decidesFor  string
	quietHours  agentproto.BotQuietHours
	profile     agentproto.ExecutionProfile
}

func (s *Service) validateBotInput(in agentproto.BotUpsertInput, selfID string) (botInput, error) {
	name, err := agentproto.ValidateBotName(in.Name)
	if err != nil {
		return botInput{}, err
	}
	role, err := agentproto.ValidateBotRole(in.Role)
	if err != nil {
		return botInput{}, err
	}
	quiet, err := agentproto.ValidateBotQuietHours(in.QuietHours)
	if err != nil {
		return botInput{}, err
	}
	profile := agentproto.NormalizeExecutionProfile(in.Profile.Clone())
	if _, ok := s.DriverForProfile(profile); !ok {
		return botInput{}, &agentproto.BotInvalidError{Field: "profile", Reason: "this agent is not available on this computer"}
	}
	m := s.bots
	m.mu.Lock()
	for id, b := range m.bots {
		if id != selfID && strings.EqualFold(b.Name, name) {
			m.mu.Unlock()
			return botInput{}, agentproto.ErrBotNameTaken
		}
	}
	m.mu.Unlock()
	return botInput{
		name:        name,
		role:        role,
		runtimeMode: agentproto.NormalizeRuntimeMode(in.RuntimeMode),
		decidesFor:  agentproto.NormalizeBotDecidesFor(in.DecidesFor),
		quietHours:  quiet,
		profile:     profile,
	}, nil
}

// UpsertBot creates a bot when in.ID is empty and updates it otherwise.
func (s *Service) UpsertBot(ctx context.Context, in agentproto.BotUpsertInput) (agentproto.BotView, error) {
	if s == nil || s.bots == nil {
		return agentproto.BotView{}, errors.New("bots are not available")
	}
	if strings.TrimSpace(in.ID) == "" {
		return s.createBot(ctx, in)
	}
	return s.updateBot(ctx, in)
}

func (s *Service) createBot(ctx context.Context, in agentproto.BotUpsertInput) (agentproto.BotView, error) {
	v, err := s.validateBotInput(in, "")
	if err != nil {
		return agentproto.BotView{}, err
	}
	if in.Main && s.hasMainBot() {
		return agentproto.BotView{}, agentproto.ErrBotMainExists
	}
	nowMs := s.currentTime().UnixMilli()
	b := agentproto.Bot{
		ID:          newBotID(),
		Name:        v.name,
		Role:        v.role,
		AvatarSeed:  in.AvatarSeed,
		Main:        in.Main,
		Language:    agentproto.NormalizeBotLanguage(in.Language),
		Profile:     v.profile,
		RuntimeMode: v.runtimeMode,
		DecidesFor:  v.decidesFor,
		QuietHours:  v.quietHours,
		Enabled:     true,
		CreatedAt:   nowMs,
		UpdatedAt:   nowMs,
	}
	if b.AvatarSeed == 0 {
		b.AvatarSeed = newBotAvatarSeed()
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		proj, ok := s.store.FindProject(projectID)
		if !ok || proj.IsSystem() {
			return agentproto.BotView{}, &agentproto.BotInvalidError{Field: "project_id", Reason: "project not found"}
		}
	}

	m := s.bots
	instructions := botBlankInstructions(b.Name)
	if b.Main {
		instructions = assistantInstructions(b.Name)
	}
	if err := m.files.create(b.ID, instructions, projectID == ""); err != nil {
		return agentproto.BotView{}, fmt.Errorf("create bot files: %w", err)
	}
	rollback := func() {
		if b.ChatSessionID != "" {
			_, _ = s.DeleteSession(context.Background(), b.ChatSessionID)
		}
		if b.OwnProject && b.ProjectID != "" {
			_, _ = s.RemoveProject(b.ProjectID)
		}
		_ = m.files.remove(b.ID)
	}
	if projectID == "" {
		proj, err := s.ensureBotOwnProject(b.ID, b.Name)
		if err != nil {
			rollback()
			return agentproto.BotView{}, err
		}
		b.ProjectID = proj.ID
		b.OwnProject = true
	} else {
		b.ProjectID = projectID
	}
	chat, err := s.createBotChat(ctx, b)
	if err != nil {
		rollback()
		return agentproto.BotView{}, err
	}
	b.ChatSessionID = chat.ID

	m.mu.Lock()
	if b.Main && m.hasMainLocked() {
		m.mu.Unlock()
		rollback()
		return agentproto.BotView{}, agentproto.ErrBotMainExists
	}
	m.bots[b.ID] = &b
	if err := s.saveBotsLocked(); err != nil {
		delete(m.bots, b.ID)
		m.mu.Unlock()
		rollback()
		return agentproto.BotView{}, err
	}
	m.mu.Unlock()

	if b.Main {
		if err := s.createAssistantRoutines(b); err != nil {
			s.diagEvent("agent", "bots.assistant_routines_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
	}
	s.notifyBotsChanged()
	return s.botView(b.ID)
}

// hasMainBot reports whether this host already has an assistant.
func (s *Service) hasMainBot() bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasMainLocked()
}

func (m *botManager) hasMainLocked() bool {
	for _, b := range m.bots {
		if b.Main {
			return true
		}
	}
	return false
}

func (s *Service) updateBot(ctx context.Context, in agentproto.BotUpsertInput) (agentproto.BotView, error) {
	m := s.bots
	m.mu.Lock()
	cur, ok := m.bots[strings.TrimSpace(in.ID)]
	if !ok {
		m.mu.Unlock()
		return agentproto.BotView{}, agentproto.ErrBotNotFound
	}
	prev := cur.Clone()
	m.mu.Unlock()

	v, err := s.validateBotInput(in, prev.ID)
	if err != nil {
		return agentproto.BotView{}, err
	}
	chat, _, chatOK := s.store.FindSession(prev.ChatSessionID)
	currentMode := prev.RuntimeMode
	if chatOK {
		currentMode = chat.RuntimeMode
	}
	if agentproto.RuntimeModeRank(v.runtimeMode) > agentproto.RuntimeModeRank(currentMode) && !in.Confirmed {
		return agentproto.BotView{}, &agentproto.BotInvalidError{Field: "runtime_mode", Reason: "raising the runtime mode needs confirmation"}
	}

	next := prev.Clone()
	next.Name = v.name
	next.Role = v.role
	if in.AvatarSeed != 0 {
		next.AvatarSeed = in.AvatarSeed
	}
	if lang := agentproto.NormalizeBotLanguage(in.Language); lang != "" {
		next.Language = lang
	}
	next.Profile = v.profile
	next.RuntimeMode = v.runtimeMode
	next.DecidesFor = v.decidesFor
	next.QuietHours = v.quietHours
	next.Enabled = in.Enabled
	next.UpdatedAt = s.currentTime().UnixMilli()

	// Project: an empty project ID means the bot's own folder.
	wantProject := strings.TrimSpace(in.ProjectID)
	oldOwnProjectID := ""
	if wantProject == "" && !prev.OwnProject {
		proj, err := s.ensureBotOwnProject(prev.ID, next.Name)
		if err != nil {
			return agentproto.BotView{}, err
		}
		next.ProjectID = proj.ID
		next.OwnProject = true
	} else if wantProject != "" && wantProject != prev.ProjectID {
		proj, ok := s.store.FindProject(wantProject)
		if !ok || proj.IsSystem() {
			return agentproto.BotView{}, &agentproto.BotInvalidError{Field: "project_id", Reason: "project not found"}
		}
		if prev.OwnProject {
			oldOwnProjectID = prev.ProjectID
		}
		next.ProjectID = wantProject
		next.OwnProject = false
	}

	if chatOK {
		if next.ProjectID != chat.ProjectID {
			if s.SessionHasActiveWork(chat.ID) {
				return agentproto.BotView{}, &agentproto.BotInvalidError{Field: "project_id", Reason: "wait until the bot finishes its current turn"}
			}
			// The provider thread was started in the old folder, so the next turn opens a new one in
			// the new folder, handed the conversation so far.
			if _, err := s.dropProviderThreads(chat.ID, false); err != nil {
				return agentproto.BotView{}, err
			}
			if _, snap, err := s.store.UpdateSession(chat.ID, func(st *agentproto.Session) { st.ProjectID = next.ProjectID }); err != nil {
				return agentproto.BotView{}, err
			} else {
				s.notifyIndexChanged(snap)
			}
		}
		if next.Name != prev.Name {
			if _, _, err := s.RenameSession(ctx, chat.ID, next.Name); err != nil {
				return agentproto.BotView{}, err
			}
		}
		if !botProfilesEqual(next.Profile, chat.EffectiveUserSelection()) || next.RuntimeMode != chat.RuntimeMode {
			upd := agentproto.SessionSelectionUpdate{
				Engine:             agentproto.EngineForProfile(next.Profile),
				ProviderInstanceID: next.Profile.ProviderInstanceID,
				Model:              next.Profile.Model,
				Effort:             next.Profile.Effort,
				ServiceTier:        next.Profile.ServiceTier,
				RuntimeMode:        next.RuntimeMode,
			}
			if _, _, err := s.SetSessionSelectionFull(chat.ID, upd); err != nil {
				return agentproto.BotView{}, err
			}
		}
	}
	if next.OwnProject && next.Name != prev.Name {
		if _, err := s.ensureBotOwnProject(next.ID, next.Name); err != nil {
			s.diagEvent("agent", "bots.project_rename_failed", map[string]any{"bot_id": next.ID, "error": err.Error()})
		}
	}

	m.mu.Lock()
	if cur, ok := m.bots[next.ID]; ok {
		*cur = next
	}
	err = s.saveBotsLocked()
	m.mu.Unlock()
	if err != nil {
		return agentproto.BotView{}, err
	}
	if oldOwnProjectID != "" {
		s.removeBotOwnProjectIfEmpty(oldOwnProjectID, next.ChatSessionID)
	}
	if next.Enabled != prev.Enabled {
		s.notifyScheduledTasksChanged()
	}
	s.notifyBotsChanged()
	return s.botView(next.ID)
}

// removeBotOwnProjectIfEmpty drops a bot's old own folder project once nothing but the chat used it.
func (s *Service) removeBotOwnProjectIfEmpty(projectID, chatSessionID string) {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.ProjectID == projectID && sess.ArchivedAt == nil && sess.ID != chatSessionID {
			return
		}
	}
	if _, err := s.RemoveProject(projectID); err != nil {
		s.diagEvent("agent", "bots.project_remove_failed", map[string]any{"project_id": projectID, "error": err.Error()})
	}
}

func botProfilesEqual(a, b agentproto.ExecutionProfile) bool {
	a, b = agentproto.NormalizeExecutionProfile(a), agentproto.NormalizeExecutionProfile(b)
	return agentproto.EngineForProfile(a) == agentproto.EngineForProfile(b) &&
		a.ProviderInstanceID == b.ProviderInstanceID &&
		a.Model == b.Model && a.Effort == b.Effort && a.ServiceTier == b.ServiceTier
}

// DeleteBot removes a bot completely. Its chat is archived, its work stays as
// ordinary sessions, and decision history rows stay because they describe the
// user's sessions.
func (s *Service) DeleteBot(ctx context.Context, botID string) error {
	if s == nil || s.bots == nil {
		return agentproto.ErrBotNotFound
	}
	m := s.bots
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	m.mu.Lock()
	cur, ok := m.bots[strings.TrimSpace(botID)]
	if !ok {
		m.mu.Unlock()
		return agentproto.ErrBotNotFound
	}
	b := cur.Clone()
	m.mu.Unlock()

	s.cancelBotDecisions(b.ID)
	s.DeleteScheduledTasksForBot(b.ID)
	s.dropBotAlerts(ctx, b.ID)

	if _, _, ok := s.store.FindSession(b.ChatSessionID); ok {
		if _, err := s.ArchiveSession(ctx, b.ChatSessionID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return err
		}
	}
	s.clearBotIDOnSessions(b.ID)
	for _, proj := range s.store.Snapshot().Projects {
		if proj.ArchivedAt == nil && proj.Meta[agentproto.ProjectMetaBotIDKey] == b.ID {
			if _, err := s.RemoveProject(proj.ID); err != nil && !errors.Is(err, ErrProjectNotFound) {
				return err
			}
		}
	}
	if err := m.files.remove(b.ID); err != nil {
		s.diagEvent("agent", "bots.files_remove_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}

	m.mu.Lock()
	delete(m.bots, b.ID)
	delete(m.filesRecreated, b.ID)
	delete(m.meta.Reports, b.ID)
	delete(m.meta.Usage, b.ID)
	delete(m.meta.Heartbeats, b.ID)
	err := s.saveBotsLocked()
	m.mu.Unlock()
	s.notifyBotsChanged()
	return err
}

// clearBotIDOnSessions turns a deleted bot's work into ordinary sessions. The archived chat keeps nothing pointing at the bot either.
func (s *Service) clearBotIDOnSessions(botID string) {
	var changedSnap *agentproto.IndexSnapshot
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.BotID != botID {
			continue
		}
		_, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			if st.BotID != botID {
				return false
			}
			st.BotID = ""
			return true
		})
		if err == nil && changed {
			changedSnap = &snap
		}
	}
	if changedSnap != nil {
		s.notifyIndexChanged(*changedSnap)
	}
}

// NewBotChat clears the bot chat's working context. The timeline stays.
func (s *Service) NewBotChat(ctx context.Context, botID string) error {
	b, ok := s.Bot(botID)
	if !ok {
		return agentproto.ErrBotNotFound
	}
	if _, err := s.ClearSessionContext(ctx, b.ChatSessionID); err != nil {
		return err
	}
	s.EmitSchedulerEvent(b.ChatSessionID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventNewChat,
		Title:        "New chat",
		TargetTurnID: "",
	})
	return nil
}

// BotUpsertBase returns the input that saves the bot as it is. An update
// decoded on top of it changes only the fields the caller names, so a call
// that only renames a bot leaves it enabled and its quiet hours as they were.
func (s *Service) BotUpsertBase(botID string) (agentproto.BotUpsertInput, bool) {
	b, ok := s.Bot(botID)
	if !ok {
		return agentproto.BotUpsertInput{}, false
	}
	in := agentproto.BotUpsertInput{
		ID:          b.ID,
		Name:        b.Name,
		Role:        b.Role,
		AvatarSeed:  b.AvatarSeed,
		Language:    b.Language,
		Profile:     b.Profile.Clone(),
		RuntimeMode: b.RuntimeMode,
		DecidesFor:  b.DecidesFor,
		QuietHours:  b.QuietHours,
		Enabled:     b.Enabled,
	}
	if !b.OwnProject {
		in.ProjectID = b.ProjectID // empty means the bot's own folder
	}
	if chat, _, ok := s.store.FindSession(b.ChatSessionID); ok {
		in.RuntimeMode = chat.RuntimeMode // what a raise is measured against
	}
	return in, true
}

// Bot returns one bot record.
func (s *Service) Bot(botID string) (agentproto.Bot, bool) {
	if s == nil || s.bots == nil {
		return agentproto.Bot{}, false
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.bots[strings.TrimSpace(botID)]
	if !ok {
		return agentproto.Bot{}, false
	}
	return b.Clone(), true
}

// IsAssistantChat reports whether a session is the assistant's own chat. Only
// that chat may do everything the user can do in Kong (kong_api): not an extra
// bot, not a decision side chat, and not the work the assistant starts.
func (s *Service) IsAssistantChat(sess *agentproto.Session) bool {
	if sess == nil || !sess.IsBotChat() {
		return false
	}
	b, ok := s.Bot(sess.BotID)
	return ok && b.Main && b.ChatSessionID == sess.ID
}

// BotForSession returns the bot a session belongs to: its chat, a decision side chat, or bot work.
func (s *Service) BotForSession(sessionID string) (agentproto.Bot, bool) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok || sess.BotID == "" {
		return agentproto.Bot{}, false
	}
	return s.Bot(sess.BotID)
}

// BotInstructions reads BOT.md.
func (s *Service) BotInstructions(botID string) (agentproto.BotInstructionsResult, error) {
	b, ok := s.Bot(botID)
	if !ok {
		return agentproto.BotInstructionsResult{}, agentproto.ErrBotNotFound
	}
	path, err := s.bots.files.instructionsPath(b.ID)
	if err != nil {
		return agentproto.BotInstructionsResult{}, err
	}
	text, rev, err := s.bots.files.read(b.ID, path)
	if err != nil {
		return agentproto.BotInstructionsResult{}, err
	}
	return agentproto.BotInstructionsResult{Text: text, Revision: rev}, nil
}

// SaveBotInstructions replaces BOT.md when the base revision is current. Only the Kong UI calls it.
func (s *Service) SaveBotInstructions(in agentproto.BotFileSaveInput) (agentproto.BotRevisionResult, error) {
	b, ok := s.Bot(in.ID)
	if !ok {
		return agentproto.BotRevisionResult{}, agentproto.ErrBotNotFound
	}
	if len(in.Text) > agentproto.MaxBotInstructionsBytes {
		return agentproto.BotRevisionResult{}, &agentproto.BotInvalidError{Field: "text", Reason: fmt.Sprintf("at most %d KB", agentproto.MaxBotInstructionsBytes/1024)}
	}
	if !utf8.ValidString(in.Text) {
		return agentproto.BotRevisionResult{}, &agentproto.BotInvalidError{Field: "text", Reason: "not valid text"}
	}
	path, err := s.bots.files.instructionsPath(b.ID)
	if err != nil {
		return agentproto.BotRevisionResult{}, err
	}
	_, rev, err := s.bots.files.write(b.ID, path, in.Text, in.BaseRevision)
	if err != nil {
		return agentproto.BotRevisionResult{Revision: rev}, err
	}
	s.bots.mu.Lock()
	delete(s.bots.filesRecreated, b.ID)
	s.bots.mu.Unlock()
	s.notifyBotsChanged()
	return agentproto.BotRevisionResult{Revision: rev}, nil
}

// ListBots returns every bot with its computed state.
func (s *Service) ListBots() agentproto.BotListResult {
	out := agentproto.BotListResult{Bots: []agentproto.BotView{}, TimeZone: agentproto.ServerLocalTimeZoneName()}
	if s == nil || s.bots == nil {
		return out
	}
	m := s.bots
	m.mu.Lock()
	if len(m.bots) == 0 {
		m.mu.Unlock()
		return out
	}
	bots := make([]agentproto.Bot, 0, len(m.bots))
	for _, b := range m.bots {
		bots = append(bots, b.Clone())
	}
	m.mu.Unlock()
	snap := s.Index()
	views := make([]agentproto.BotView, 0, len(bots))
	for _, b := range bots {
		views = append(views, s.composeBotView(b, snap))
	}
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].CreatedAt != views[j].CreatedAt {
			return views[i].CreatedAt < views[j].CreatedAt
		}
		return views[i].ID < views[j].ID
	})
	out.Bots = views
	return out
}

func (s *Service) botView(botID string) (agentproto.BotView, error) {
	for _, v := range s.ListBots().Bots {
		if v.ID == botID {
			return v, nil
		}
	}
	return agentproto.BotView{}, agentproto.ErrBotNotFound
}

// composeBotView fills the values the home host computes from sessions, routines, reports, and usage.
func (s *Service) composeBotView(b agentproto.Bot, snap agentproto.IndexSnapshot) agentproto.BotView {
	v := agentproto.BotView{Bot: b, State: agentproto.BotStateQuiet}
	var chat *agentproto.Session
	working := false
	for i := range snap.Sessions {
		sess := &snap.Sessions[i]
		if sess.BotID != b.ID || sess.ArchivedAt != nil {
			continue
		}
		if sess.ID == b.ChatSessionID {
			chat = sess
		} else if !sess.IsSideChat() {
			v.WorkCount++
		}
		if sess.HasActiveWork() {
			working = true
		}
	}
	if chat != nil {
		// The chat is the single source of truth for the bot's engine and runtime mode:
		// a change in the chat's model picker is a change to the bot.
		v.Profile = chat.EffectiveUserSelection()
		v.RuntimeMode = agentproto.NormalizeRuntimeMode(chat.RuntimeMode)
	}
	m := s.bots
	m.mu.Lock()
	v.FilesRecreated = m.filesRecreated[b.ID]
	m.mu.Unlock()
	s.fillBotReportState(&v, chat)
	s.fillBotRoutineState(&v)
	s.fillBotHeartbeatState(&v)
	v.UsageTokens7d = s.botUsage7d(b.ID)
	v.AlertsAvailable = s.botAlertsAvailable()
	switch {
	case v.AttentionCount > 0:
		v.State = agentproto.BotStateNeedsYou
	case working:
		v.State = agentproto.BotStateWorking
	}
	return v
}

func (s *Service) saveBotsLocked() error {
	if s == nil || s.db == nil {
		return nil
	}
	m := s.bots
	nowMs := s.currentTime().UnixMilli()
	rows := make([]kongdb.BotRow, 0, len(m.bots))
	ids := make([]string, 0, len(m.bots))
	for id := range m.bots {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		b := m.bots[id]
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		rows = append(rows, kongdb.BotRow{
			ID:            b.ID,
			Name:          b.Name,
			Enabled:       b.Enabled,
			ChatSessionID: b.ChatSessionID,
			ProjectID:     b.ProjectID,
			DataJSON:      string(raw),
			UpdatedAtMs:   b.UpdatedAt,
		})
	}
	metaJSON := ""
	if len(m.meta.Reports) > 0 || len(m.meta.Usage) > 0 || len(m.meta.Alerts) > 0 || len(m.meta.Heartbeats) > 0 {
		raw, err := json.Marshal(m.meta)
		if err != nil {
			return err
		}
		metaJSON = string(raw)
	}
	return s.db.SaveBotsState(rows, metaJSON, nowMs)
}

// notifyBotsChanged broadcasts the bot list when it differs from the last broadcast.
func (s *Service) notifyBotsChanged() {
	if s == nil || s.bots == nil {
		return
	}
	snap := s.ListBots()
	raw, _ := json.Marshal(snap)
	m := s.bots
	m.mu.Lock()
	if m.closed || string(raw) == m.lastBroadcastJSON {
		m.mu.Unlock()
		return
	}
	m.lastBroadcastJSON = string(raw)
	cb := s.callbacks.onBotsChanged
	m.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// notifyBotsChangedSoon coalesces bot list refreshes after session updates of bot sessions.
func (s *Service) notifyBotsChangedSoon() {
	if s == nil || s.bots == nil {
		return
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || len(m.bots) == 0 || m.notifyTimer != nil {
		return
	}
	m.notifyTimer = time.AfterFunc(botNotifyDelay, func() {
		m.mu.Lock()
		m.notifyTimer = nil
		m.mu.Unlock()
		s.notifyBotsChanged()
	})
}
