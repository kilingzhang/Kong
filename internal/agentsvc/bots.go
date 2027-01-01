//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/internal/agentsvc/botrt"
	"kong/internal/agentsvc/botsecrets"
	"kong/internal/agentsvc/botvoice"
	"kong/internal/kongdb"
	"kong/internal/mailbox"
	"maps"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// botNotifyDelay coalesces bot list broadcasts caused by bursts of session updates.
const botNotifyDelay = 150 * time.Millisecond

// botsProjectName names the hidden project all bot chats live in.
const botsProjectName = "Bots"

// botManager owns the bots of this host: their records, their routines, and
// what spans their sessions (latest messages, offers, usage, the check-in).
// A bot's chat is an ordinary session.
type botManager struct {
	mu sync.Mutex
	// lifeMu keeps creating, changing, and deleting bots from interleaving. Taken before mu.
	lifeMu            sync.Mutex
	bots              map[string]*agentproto.Bot
	routines          map[string]*botRoutineRecord
	meta              botsMetaDoc
	files             *botFiles
	engine            botEngine
	refused           botRefusals
	apps              *apphub.Hub
	secrets           *botsecrets.Store
	browser           *botBrowserState
	presence          map[string]botPresence    // open apps by client ID
	convs             map[string]*botConv       // the open conversation of each chat
	talks             map[string]*botTalk       // by chat
	tracker           botrt.Tracker             // where the user is
	interests         interestsShare            // how the list of what the user cares about is shared
	own               botOwnWork                // what the bots carry on of their own accord
	lateTraces        map[string][]string       // by session: what waits for its next tool answer
	turnSubjects      map[string][]string       // by chat: what its running turn read about
	tracesSent        map[string]time.Time      // by kind and subject: when an act last went to the primary bot's computer
	toldTraces        map[string]map[int64]bool // by session: the user's acts an answer already carried
	innerTool         BotInnerTool              // how glance reaches the handlers of other tools
	deviceCalls       map[string]chan agentproto.BotDeviceAnswerInput
	lastBroadcastJSON string
	notifyTimer       *time.Timer
	devices           func() []BotDevice
	computers         BotComputers
	rooms             botRooms
	inbox             botInbox
	screen            screenMemory
	closed            bool
	ctx               context.Context // ends when Kong closes, and everything bots do with it
	cancel            context.CancelFunc
	helpers           botHelperLine
	wg                workCount // runs, checks, and the engine loop
	// record reads words out into a recording, nil on a computer without a voice.
	record func(ctx context.Context, words string) (botvoice.Recording, error)
}

// botsMetaDoc is persisted as the bots_meta config value.
type botsMetaDoc struct {
	TimeZone string                           `json:"time_zone,omitempty"` // the user's choice; empty follows this computer
	Activity map[string]*botActivity          `json:"activity,omitempty"`  // by bot ID
	Offers   map[string][]agentproto.BotOffer `json:"offers,omitempty"`    // by bot ID, oldest first
	Drafts   map[string][]*botDraft           `json:"drafts,omitempty"`    // by bot ID, oldest first
	// SecretAsks are the cards that ask for a secret, by bot ID, oldest first.
	SecretAsks map[string][]agentproto.BotSecretAsk `json:"secret_asks,omitempty"`
	AppWaits   []botAppWait                         `json:"app_waits,omitempty"`
	DeviceAsks []botDeviceAsk                       `json:"device_asks,omitempty"`
	// Handovers are the steps bots asked the user to do in their browser, oldest first.
	Handovers []*botHandover `json:"handovers,omitempty"`
	// Asks are the approvals and questions that wait for the user, and the
	// answers bots have not heard of yet, oldest first.
	Asks []botAsk `json:"asks,omitempty"`
	// Notices is what the user was told and has not seen, by bot ID.
	Notices map[string]*botNotice `json:"notices,omitempty"`
	// Sides is how much is counted of each conversation an engine ran beside
	// a bot's session: its reviews of commands and its own sub-agents.
	Sides map[string]*botSideCount `json:"sides,omitempty"`
	// Senses says which of the senses about the user are switched off.
	Senses agentproto.BotSenses `json:"senses,omitzero"`
	// EchoDay is the day the clerk last looked at how the user took the bots' messages.
	EchoDay string `json:"echo_day,omitempty"`
	// CheckIns is each bot's check-ins, by bot ID.
	CheckIns map[string]*botCheckInState `json:"check_ins,omitempty"`
	// Memory is where each bot's memory stands, by bot ID.
	Memory map[string]*botMemoryState `json:"memory,omitempty"`
	// Interests is where the reading of what the user wrote stands.
	Interests interestsState `json:"interests,omitzero"`
	// OwnLooks is where each bot stands with looking for work of its own, by
	// bot ID.
	OwnLooks map[string]*botOwnLook `json:"own_looks,omitempty"`
	// LockWorks are the engines whose agent got through a step in the lock.
	LockWorks map[string]bool `json:"lock_works,omitempty"`
	// Life is where each bot's inner life stands, by bot ID.
	Life map[string]*botLifeState `json:"life,omitempty"`
	// Pats are when the user patted each bot, by bot ID.
	Pats map[string][]int64 `json:"pats,omitempty"`
	// Reactions are the emoji the user put on messages, by bot ID.
	Reactions map[string][]agentproto.BotReaction `json:"reactions,omitempty"`
	// OwnTurns are the turns under way that bots started themselves, by chat.
	OwnTurns map[string]*botOwnTurn `json:"own_turns,omitempty"`
	// Held are the messages being sorted while a bot works, oldest first.
	Held []*botHeld `json:"held,omitempty"`
	// Asides is the talk beside a turn that the next one reads about, by chat.
	Asides map[string][]botAside `json:"asides,omitempty"`
	// LastTurns is the turn each chat ended with, which talk after it joins.
	LastTurns map[string]string `json:"last_turns,omitempty"`
	// Jobs is what each bot's chat knows of the work it waits for, by session.
	Jobs map[string]*botJob `json:"jobs,omitempty"`
	// Posts are the messages of jobs that wait for the end of a turn, by chat,
	// oldest first.
	Posts map[string][]botPost `json:"posts,omitempty"`
	// Waiting are the helpers that wait for a free place or for others, oldest
	// first, and Answers what ended helpers answered, by helper.
	Waiting []*botWaitingHelper        `json:"waiting,omitempty"`
	Answers map[string]botHelperAnswer `json:"answers,omitempty"`
	// Retries are the helpers whose first message is sent again, and when.
	Retries map[string]int64 `json:"retries,omitempty"`
	// Access is how bots may use this computer, empty until the user chose.
	Access string `json:"access,omitempty"`
	// Guests are the Bots of other computers whose work runs here, by bot ID.
	Guests map[string]agentproto.GuestBot `json:"guests,omitempty"`
	// Hives are the hives that bots of this computer opened on others, by
	// their ID.
	Hives map[string]botHive `json:"hives,omitempty"`
	// Inbox says what of this computer goes to the bot, NoticeApps which apps
	// showed notifications, and MailCursors the newest mail seen, by mailbox.
	Inbox       agentproto.InboxSettings  `json:"inbox,omitzero"`
	NoticeApps  []agentproto.NoticeApp    `json:"notice_apps,omitempty"`
	MailCursors map[string]mailbox.Cursor `json:"mail_cursors,omitempty"`
	// Screen says what this Mac remembers of its screen, ScreenApps which apps
	// were in front.
	Screen     *agentproto.ActivitySettings `json:"screen,omitempty"`
	ScreenApps []agentproto.ActivityApp     `json:"screen_apps,omitempty"`
	// PrimaryHome is the computer of the primary bot when it is another one.
	PrimaryHome string `json:"primary_home,omitempty"`
	// Routes are the jobs that messages from outside go to, oldest first.
	Routes []botRoute `json:"routes,omitempty"`
}

func newBotManager(stateDir string) *botManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &botManager{
		ctx:      ctx,
		cancel:   cancel,
		bots:     make(map[string]*agentproto.Bot),
		routines: make(map[string]*botRoutineRecord),
		convs:    make(map[string]*botConv),
		talks:    make(map[string]*botTalk),
		files:    newBotFiles(stateDir),
	}
	if botvoice.CanSpeak() {
		m.record = botvoice.Record
	}
	return m
}

// initBots loads bots and their routines, moves what an older Kong saved to
// today's shape, repairs anything lost while the server was down, and starts
// the routine engine.
func (s *Service) initBots() {
	m := newBotManager(s.stateDir)
	s.bots = m
	s.openBotApps()
	s.openBotSecrets()
	s.openBotBrowser("")
	if s.db == nil {
		return
	}
	rows, metaJSON, err := s.db.LoadBotsState()
	if err != nil {
		s.diagEvent("agent", "bots.load_failed", map[string]any{"error": err.Error()})
		return
	}
	var old []oldBot
	for _, row := range rows {
		var b agentproto.Bot
		if json.Unmarshal([]byte(row.DataJSON), &b) != nil || !isSafeBotID(b.ID) {
			continue
		}
		if o, ok := parseOldBot(row.DataJSON, &b); ok {
			old = append(old, o)
		}
		m.bots[b.ID] = &b
	}
	if strings.TrimSpace(metaJSON) != "" {
		_ = json.Unmarshal([]byte(metaJSON), &m.meta)
	}
	s.findCutBotTurns()
	s.findCutHelpers()
	s.loadBotRoutines()
	s.loadOwnWork()
	s.recoverBots()
	s.moveOldBots(old, metaJSON)
	s.leaveReviewedMode(metaJSON)
	s.moveOldBotUsage(metaJSON)
	s.restoreBotAsks()
	s.startBotEngine()
	s.openBotInbox()
	s.openBotActivity()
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
	m.mu.Unlock()
	m.cancel()
	m.apps.Close()
	m.browser.close()
	m.wg.Wait()
}

// recoverBots recreates a lost bot chat and puts every chat in the shared bots project.
func (s *Service) recoverBots() {
	m := s.bots
	m.mu.Lock()
	bots := make([]agentproto.Bot, 0, len(m.bots))
	for _, b := range m.bots {
		bots = append(bots, *b)
	}
	m.mu.Unlock()
	sort.Slice(bots, func(i, j int) bool { return bots[i].ID < bots[j].ID })
	for _, b := range bots {
		if !s.bots.files.has(b.ID, agentproto.BotFileAgents, agentproto.BotFileSoul, agentproto.BotFileIdentity) {
			s.seedBotHome(b, false)
		}
		s.moveOldBotFiles(b)
	}
	s.moveOldBotMemory(bots)
	changed := false
	for _, b := range bots {
		if b.Primary {
			s.seedBotHeartbeat(b)
		}
		chatID, err := s.repairBotChat(context.Background(), b)
		if err != nil {
			s.diagEvent("agent", "bots.chat_repair_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			continue
		}
		if chatID != b.ChatSessionID {
			m.mu.Lock()
			if cur := m.bots[b.ID]; cur != nil {
				cur.ChatSessionID = chatID
			}
			m.mu.Unlock()
			changed = true
		}
	}
	if changed {
		m.mu.Lock()
		_ = s.saveBotsLocked()
		m.mu.Unlock()
	}
}

// repairBotChat returns the bot's chat, creating it again when it is lost and
// moving it to the shared bots project when it is elsewhere.
func (s *Service) repairBotChat(ctx context.Context, b agentproto.Bot) (string, error) {
	proj, err := s.ensureBotsProject()
	if err != nil {
		return "", err
	}
	if sess, _, ok := s.store.FindSession(b.ChatSessionID); ok && sess.IsBotChat() && sess.BotID == b.ID {
		if sess.ProjectID == proj.ID {
			return sess.ID, nil
		}
		// The engine's thread was started in the old folder, so the next turn
		// opens a new one in the shared folder, handed the conversation so far.
		if _, err := s.dropProviderThreads(sess.ID, false); err != nil {
			return "", err
		}
		_, _, err := s.store.UpdateSession(sess.ID, func(st *agentproto.Session) { st.ProjectID = proj.ID })
		return sess.ID, err
	}
	chat, err := s.createBotChat(ctx, b, s.defaultBotProfile(), agentproto.RuntimeModeFullAccess)
	if err != nil {
		return "", err
	}
	s.EmitSchedulerEvent(chat.ID, agentproto.SchedulerEventMeta{
		Module:    agentproto.SchedulerModuleBot,
		EventKind: agentproto.BotEventChatRecreated,
		Title:     "This chat was recreated after its session was lost",
	})
	return chat.ID, nil
}

// ensureBotsProject creates or finds the hidden project rooted at the folder all bots share.
func (s *Service) ensureBotsProject() (agentproto.Project, error) {
	root, err := s.bots.files.ensureWorkspace()
	if err != nil {
		return agentproto.Project{}, err
	}
	proj, snap, created, err := s.store.addProjectWithMeta(botsProjectName, root, map[string]string{
		agentproto.ProjectMetaSystemKey: agentproto.SessionRoleBot,
	})
	if err != nil {
		return agentproto.Project{}, err
	}
	if created {
		s.notifyIndexChanged(snap)
	}
	return proj, nil
}

func (s *Service) createBotChat(ctx context.Context, b agentproto.Bot, profile agentproto.ExecutionProfile, mode string) (agentproto.Session, error) {
	proj, err := s.ensureBotsProject()
	if err != nil {
		return agentproto.Session{}, err
	}
	profile = agentproto.NormalizeExecutionProfile(profile.Clone())
	sess, _, err := s.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID:     proj.ID,
		Title:         b.Name,
		UserSelection: &profile,
		RuntimeMode:   mode,
		Lineage:       &agentproto.SessionLineage{Kind: agentproto.LineageKindBot},
		BotID:         b.ID,
	})
	return sess, err
}

// defaultBotProfile is what a bot chat runs on when nothing else says: the
// primary bot's engine, or the first one this computer has, Codex first.
func (s *Service) defaultBotProfile() agentproto.ExecutionProfile {
	if b, ok := s.primaryBot(); ok {
		if chat, _, found := s.store.FindSession(b.ChatSessionID); found {
			return chat.EffectiveUserSelection()
		}
	}
	ctx, cancel := context.WithTimeout(s.bots.ctx, 5*time.Second)
	defer cancel()
	for _, engine := range []string{agentproto.EngineCodex, agentproto.EngineClaude, agentproto.EngineAntigravity} {
		p := agentproto.NewUserSelectionProfile(engine, "", "", "")
		if _, ok := s.DriverForProfile(p); !ok {
			continue
		}
		if st, err := s.ProviderBinaryStatus(ctx, engine); err == nil && st.Installed {
			return p
		}
	}
	return agentproto.NewUserSelectionProfile(agentproto.EngineCodex, "", "", "")
}

func newBotRandomID(prefix string, n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return prefix + string(buf)
}

// UpsertBot creates a bot when in.ID is empty and updates it otherwise.
func (s *Service) UpsertBot(ctx context.Context, in agentproto.BotUpsertInput) (agentproto.BotView, error) {
	if s == nil || s.bots == nil {
		return agentproto.BotView{}, errors.New("bots are not available")
	}
	s.bots.lifeMu.Lock()
	defer s.bots.lifeMu.Unlock()
	if strings.TrimSpace(in.ID) == "" {
		return s.createBot(ctx, in)
	}
	return s.updateBot(ctx, in)
}

// applyBotInput copies the fields in names onto b, checked.
func (s *Service) applyBotInput(b *agentproto.Bot, in agentproto.BotUpsertInput) error {
	if in.Name != nil {
		name, err := agentproto.ValidateBotName(*in.Name)
		if err != nil {
			return err
		}
		if s.botNameTaken(name, b.ID) {
			return agentproto.ErrBotNameTaken
		}
		b.Name = name
	}
	if in.Label != nil {
		label, err := agentproto.ValidateBotLabel(*in.Label)
		if err != nil {
			return err
		}
		b.Label = label
	}
	if in.Section != nil {
		section, err := agentproto.ValidateBotSection(*in.Section)
		if err != nil {
			return err
		}
		b.Section = section
	}
	if in.Avatar != nil {
		// The picture itself changes only through agent.bots.avatar.set.
		next, was := agentproto.NormalizeBotAvatar(*in.Avatar), b.Avatar
		b.Avatar.Shape = firstNonEmptyString(next.Shape, b.Avatar.Shape)
		b.Avatar.Color = firstNonEmptyString(next.Color, b.Avatar.Color)
		s.relookBot(b.ID, was, b.Avatar)
	}
	if in.Language != nil {
		if lang := agentproto.NormalizeBotLanguage(*in.Language); lang != "" {
			b.Language = lang
		}
	}
	if in.CheckIn != nil {
		c, err := agentproto.ValidateBotCheckIn(*in.CheckIn)
		if err != nil {
			return err
		}
		b.CheckIn = c
	}
	if in.Companion != nil {
		b.Companion = in.Companion
	}
	if in.Voice != nil {
		if !slices.Contains(agentproto.BotVoiceSettings, *in.Voice) {
			return &agentproto.BotInvalidError{Field: "voice", Reason: "use one of " + strings.Join(agentproto.BotVoiceSettings, ", ")}
		}
		b.Voice = *in.Voice
	}
	if in.TalkEffort != nil {
		effort := strings.ToLower(strings.TrimSpace(*in.TalkEffort))
		if effort != "" && !slices.Contains(agentproto.BotTalkEfforts, effort) {
			return &agentproto.BotInvalidError{Field: "talk_effort", Reason: "use one of " + strings.Join(agentproto.BotTalkEfforts, ", ")}
		}
		if effort == agentproto.BotTalkEffortDefault {
			effort = ""
		}
		b.TalkEffort = effort
	}
	if in.OwnEffort != nil {
		effort := strings.ToLower(strings.TrimSpace(*in.OwnEffort))
		if effort != "" && !slices.Contains(agentproto.BotOwnEfforts, effort) {
			return &agentproto.BotInvalidError{Field: "own_effort", Reason: "use one of " + strings.Join(agentproto.BotOwnEfforts, ", ")}
		}
		if effort == agentproto.BotOwnEffortDefault {
			effort = ""
		}
		b.OwnEffort = effort
	}
	if in.Pinned != nil {
		b.Pinned = *in.Pinned
	}
	if in.Hidden != nil {
		b.Hidden = *in.Hidden
	}
	if in.Order != nil {
		b.Order = *in.Order
	}
	if in.DraftsOff != nil {
		b.DraftsOff = *in.DraftsOff
	}
	if in.RuntimeMode != nil && !slices.Contains(botModes, *in.RuntimeMode) {
		return &agentproto.BotInvalidError{Field: "runtime_mode", Reason: "use one of " + strings.Join(botModes, ", ")}
	}
	if in.NotificationsOff != nil {
		b.NotificationsOff = *in.NotificationsOff
	}
	return nil
}

func (s *Service) botNameTaken(name, selfID string) bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, b := range m.bots {
		if id != selfID && strings.EqualFold(b.Name, name) {
			return true
		}
	}
	return false
}

func (s *Service) checkBotProfile(p agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	p = agentproto.NormalizeExecutionProfile(p.Clone())
	if _, ok := s.DriverForProfile(p); !ok {
		return p, &agentproto.BotInvalidError{Field: "profile", Reason: "this agent is not available on this computer"}
	}
	return p, nil
}

func (s *Service) createBot(ctx context.Context, in agentproto.BotUpsertInput) (agentproto.BotView, error) {
	if in.Primary {
		if _, ok := s.primaryBot(); ok {
			return agentproto.BotView{}, agentproto.ErrBotPrimaryExists
		}
	}
	nowMs := s.currentTime().UnixMilli()
	b := agentproto.Bot{
		ID:        newBotRandomID(agentproto.BotIDPrefix, 12),
		Avatar:    agentproto.BotAvatarFor(rand.Uint64()),
		Primary:   in.Primary,
		CreatedAt: nowMs,
		UpdatedAt: nowMs,
	}
	if b.Primary {
		b.PrimaryAtMs = nowMs
	}
	if in.Name == nil {
		in.Name = new(string)
	}
	if err := s.applyBotInput(&b, in); err != nil {
		return agentproto.BotView{}, err
	}
	profile := s.defaultBotProfile()
	if in.Profile != nil {
		p, err := s.checkBotProfile(*in.Profile)
		if err != nil {
			return agentproto.BotView{}, err
		}
		profile = p
	}
	mode := agentproto.RuntimeModeFullAccess
	if in.RuntimeMode != nil {
		mode = *in.RuntimeMode
	}
	chat, err := s.createBotChat(ctx, b, profile, mode)
	if err != nil {
		return agentproto.BotView{}, err
	}
	b.ChatSessionID = chat.ID
	m := s.bots
	m.mu.Lock()
	m.bots[b.ID] = &b
	if err := s.saveBotsLocked(); err != nil {
		delete(m.bots, b.ID)
		m.mu.Unlock()
		_, _ = s.DeleteSession(context.Background(), chat.ID)
		return agentproto.BotView{}, err
	}
	m.mu.Unlock()
	s.seedBotHome(b, true)
	if b.Primary {
		s.seedBotHeartbeat(b)
		s.startPrimaryBot(b)
	}
	s.wakeBotEngine()
	s.notifyBotsChanged()
	return s.botView(b.ID)
}

func (s *Service) updateBot(ctx context.Context, in agentproto.BotUpsertInput) (agentproto.BotView, error) {
	prev, ok := s.Bot(in.ID)
	if !ok {
		return agentproto.BotView{}, agentproto.ErrBotNotFound
	}
	next := prev
	if err := s.applyBotInput(&next, in); err != nil {
		return agentproto.BotView{}, err
	}
	chat, _, chatOK := s.store.FindSession(prev.ChatSessionID)
	if chatOK && next.Name != prev.Name {
		if _, _, err := s.RenameSession(ctx, chat.ID, next.Name); err != nil {
			return agentproto.BotView{}, err
		}
	}
	if chatOK && (in.Profile != nil || in.RuntimeMode != nil) {
		p, mode := chat.EffectiveUserSelection(), chat.RuntimeMode
		if in.Profile != nil {
			var err error
			if p, err = s.checkBotProfile(*in.Profile); err != nil {
				return agentproto.BotView{}, err
			}
		}
		if in.RuntimeMode != nil {
			mode = *in.RuntimeMode
		}
		if _, _, err := s.SetSessionSelectionFull(chat.ID, agentproto.SessionSelectionUpdate{
			Engine:             agentproto.EngineForProfile(p),
			ProviderInstanceID: p.ProviderInstanceID,
			Model:              p.Model,
			Effort:             p.Effort,
			ServiceTier:        p.ServiceTier,
			RuntimeMode:        mode,
		}); err != nil {
			return agentproto.BotView{}, err
		}
	}
	next.UpdatedAt = s.currentTime().UnixMilli()
	if err := s.storeBot(next); err != nil {
		return agentproto.BotView{}, err
	}
	if next.Name != prev.Name {
		s.renameBotIdentity(next.ID, next.Name)
	}
	s.wakeBotEngine()
	s.notifyBotsChanged()
	return s.botView(next.ID)
}

// storeBot replaces a bot's record and saves it.
func (s *Service) storeBot(next agentproto.Bot) error {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.bots[next.ID]
	if !ok {
		return agentproto.ErrBotNotFound
	}
	prev := *cur
	*cur = next
	if err := s.saveBotsLocked(); err != nil {
		*cur = prev
		return err
	}
	return nil
}

// SetPrimaryBot makes a bot the primary one in place of the current one. An
// empty ID only clears this computer's primary bot, for when the user picks
// one on another computer.
func (s *Service) SetPrimaryBot(botID string) error {
	m := s.bots
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	botID = strings.TrimSpace(botID)
	m.mu.Lock()
	if _, ok := m.bots[botID]; botID != "" && !ok {
		m.mu.Unlock()
		return agentproto.ErrBotNotFound
	}
	for id, b := range m.bots {
		b.Primary, b.PrimaryAtMs = false, 0
		if id == botID {
			b.Primary, b.PrimaryAtMs = true, s.currentTime().UnixMilli()
		}
	}
	// A new primary bot starts by taking stock, not with what its predecessor had coming.
	for _, st := range m.meta.CheckIns {
		st.Inbox, st.InboxMs, st.Events = nil, 0, nil
	}
	var primary agentproto.Bot
	if b := m.bots[botID]; b != nil {
		primary = *b
		m.checkInStateLocked(botID).LastAtMs = 0
	}
	err := s.saveBotsLocked()
	m.mu.Unlock()
	if primary.ID != "" {
		s.seedBotHeartbeat(primary)
	}
	s.wakeBotEngine()
	s.notifyBotsChanged()
	return err
}

// ArrangeBots sets the section and order of several bots at once, after a drag.
func (s *Service) ArrangeBots(in agentproto.BotArrangeInput) error {
	m := s.bots
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	places := make([]agentproto.BotPlace, 0, len(in.Bots))
	for _, p := range in.Bots {
		section, err := agentproto.ValidateBotSection(p.Section)
		if err != nil {
			return err
		}
		p.Section = section
		places = append(places, p)
	}
	m.mu.Lock()
	for _, p := range places {
		if b := m.bots[p.ID]; b != nil {
			b.Section, b.Pinned, b.Order = p.Section, p.Pinned, p.Order
		}
	}
	err := s.saveBotsLocked()
	m.mu.Unlock()
	s.notifyBotsChanged()
	return err
}

// DeleteBot removes a bot completely, with its files and its routines. Its
// chat is archived and its work stays as ordinary sessions.
func (s *Service) DeleteBot(ctx context.Context, botID string) error {
	if s == nil || s.bots == nil {
		return agentproto.ErrBotNotFound
	}
	m := s.bots
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	b, ok := s.Bot(botID)
	if !ok {
		return agentproto.ErrBotNotFound
	}
	if _, _, ok := s.store.FindSession(b.ChatSessionID); ok {
		if _, err := s.ArchiveSession(ctx, b.ChatSessionID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return err
		}
	}
	s.clearBotIDOnSessions(b.ID)
	s.tellWorkComputers(agentproto.BotChanged{BotID: b.ID, Deleted: true})
	if err := m.files.remove(b.ID); err != nil {
		s.diagEvent("agent", "bots.files_remove_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
	s.closeBotAsks(agentproto.BotCardClosed, func(a botAsk) bool { return a.BotID == b.ID })
	s.clearBotNotice(b.ID)

	m.mu.Lock()
	for id, r := range m.routines {
		if r.Routine.BotID == b.ID {
			s.dropBotRoutineLocked(id)
		}
	}
	delete(m.bots, b.ID)
	delete(m.meta.Activity, b.ID)
	delete(m.meta.Offers, b.ID)
	delete(m.meta.Notices, b.ID)
	delete(m.meta.CheckIns, b.ID)
	delete(m.meta.Memory, b.ID)
	delete(m.meta.Life, b.ID)
	delete(m.meta.Pats, b.ID)
	delete(m.meta.Reactions, b.ID)
	delete(m.meta.Posts, b.ChatSessionID)
	delete(m.meta.Asides, b.ChatSessionID)
	delete(m.meta.LastTurns, b.ChatSessionID)
	maps.DeleteFunc(m.meta.Jobs, func(_ string, j *botJob) bool { return j.BotID == b.ID })
	if s.db != nil {
		if err := errors.Join(s.db.DeleteBotLog(b.ID), s.db.DeleteBotMemories(b.ID), s.db.DeleteBotTalk(b.ID), s.db.DeleteBotRuntime(b.ID)); err != nil {
			s.diagEvent("agent", "bots.log_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
	}
	maps.DeleteFunc(m.meta.Hives, func(_ string, h botHive) bool { return h.BotID == b.ID })
	err := s.saveBotsLocked()
	m.mu.Unlock()
	s.dropOwnWorkOf(b.ID)
	if err := s.dropInterestsOf(b.ID); err != nil {
		s.diagEvent("agent", "bots.interests_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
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
			st.BotID, st.BotHost = "", ""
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

// SetBotSettings changes what all bots of this computer share.
func (s *Service) SetBotSettings(in agentproto.BotSettingsInput) error {
	if in.TimeZone == nil {
		return nil
	}
	zone := strings.TrimSpace(*in.TimeZone)
	if zone != "" {
		if _, err := time.LoadLocation(zone); err != nil || zone == "Local" {
			return &agentproto.BotInvalidError{Field: "time_zone", Reason: "unknown time zone"}
		}
	}
	m := s.bots
	m.mu.Lock()
	m.meta.TimeZone = zone
	s.rescheduleBotRoutinesLocked()
	err := s.saveBotsLocked()
	m.mu.Unlock()
	s.wakeBotEngine()
	s.notifyBotsChanged()
	return err
}

// botLocationLocked is the time zone bots keep time in. Callers hold m.mu.
func (s *Service) botLocationLocked() *time.Location {
	if zone := s.bots.meta.TimeZone; zone != "" {
		if loc, err := time.LoadLocation(zone); err == nil {
			return loc
		}
	}
	return s.currentTime().Location()
}

func (s *Service) botNow() time.Time {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	return s.currentTime().In(s.botLocationLocked())
}

// Bots lists the bots of this computer, oldest first.
func (s *Service) Bots() []agentproto.Bot {
	if s == nil || s.bots == nil {
		return nil
	}
	m := s.bots
	m.mu.Lock()
	out := make([]agentproto.Bot, 0, len(m.bots))
	for _, b := range m.bots {
		out = append(out, *b)
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b agentproto.Bot) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), strings.Compare(a.ID, b.ID))
	})
	return out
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
	return *b, true
}

// primaryBot returns this computer's primary bot.
func (s *Service) primaryBot() (agentproto.Bot, bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, b := range m.bots {
		if b.Primary {
			return *b, true
		}
	}
	return agentproto.Bot{}, false
}

func (s *Service) saveBotsLocked() error {
	if s == nil || s.db == nil {
		return nil
	}
	m := s.bots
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
		rows = append(rows, kongdb.BotRow{ID: b.ID, Name: b.Name, Enabled: true, ChatSessionID: b.ChatSessionID, DataJSON: string(raw), UpdatedAtMs: b.UpdatedAt})
	}
	raw, err := json.Marshal(m.meta)
	if err != nil {
		return err
	}
	metaJSON := string(raw)
	if metaJSON == "{}" {
		metaJSON = ""
	}
	return s.db.SaveBotsState(rows, metaJSON, s.currentTime().UnixMilli())
}

// saveBotsNoteLocked saves after a change that has no caller to report an error to.
func (s *Service) saveBotsNoteLocked(what string) {
	if err := s.saveBotsLocked(); err != nil {
		s.diagEvent("agent", "bots.save_failed", map[string]any{"what": what, "error": err.Error()})
	}
}

// notifyBotsChanged broadcasts the bot list when it differs from the last broadcast.
func (s *Service) notifyBotsChanged() {
	if s == nil || s.bots == nil {
		return
	}
	snap := s.ListBots()
	s.clearReadBotNotices(snap.Bots)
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
