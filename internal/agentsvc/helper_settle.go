//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/childproc"
)

// A chat that works for something else than the user settles by itself once its
// result has arrived where it was awaited (docs/specs/session-list.md 7). From
// there the archive setting for settled chats takes it. Whether one is done is
// read from how things stand, not from who reports what, so a restart, a
// failure, or an owner that is gone need no rule of their own.

const (
	// helperSweepDelay gathers what changes at about the same time.
	helperSweepDelay = 2 * time.Second
	// helperFolderRecheck is how long the answer counts that a worktree holds
	// changes that are merged nowhere.
	helperFolderRecheck = time.Minute
	// helperFolderWait is how long Git has for that answer.
	helperFolderWait = 30 * time.Second
	// helpersNotedKey says that the chats agents opened before Kong noted who
	// waits for them were looked through.
	helpersNotedKey = "agent.helpers_noted"
)

type helperSweepState struct {
	mu    sync.Mutex
	on    bool // set once the work a restart interrupted had its time to go on
	timer *time.Timer
	run   sync.Mutex           // one sweep at a time
	held  map[string]time.Time // chat -> when its worktree was last seen to hold changes
}

// StartPuttingAway has helpers that are done settle from now on. What a restart
// interrupted gets its time to go on first, and those who wait for it to hear if
// it did not.
func (s *Service) StartPuttingAway() {
	h := &s.archiveSweep.helpers
	h.mu.Lock()
	h.on = true
	h.mu.Unlock()
	s.sweepHelpersIn(sessionWakeRestartGrace + helperSweepDelay)
}

// sweepHelpersSoon looks a moment from now for helpers that are done.
func (s *Service) sweepHelpersSoon() { s.sweepHelpersIn(helperSweepDelay) }

func (s *Service) sweepHelpersIn(wait time.Duration) {
	if s == nil || s.isClosed() {
		return
	}
	h := &s.archiveSweep.helpers
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.on && h.timer == nil {
		h.timer = time.AfterFunc(wait, s.sweepHelpers)
	}
}

func (s *Service) closeHelperSweep() {
	h := &s.archiveSweep.helpers
	h.mu.Lock()
	defer h.mu.Unlock()
	h.on = false
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
}

// noteHelpersChanged looks for helpers that are done, if the list has one that
// may be.
func (s *Service) noteHelpersChanged(sessions []agentproto.Session) {
	if slices.ContainsFunc(sessions, func(sess agentproto.Session) bool { return mayPutAway(&sess) }) {
		s.sweepHelpersSoon()
	}
}

// settlesItself reports whether a chat settles once its result has arrived. What
// a schedule opened does a day after it was last used
// (SweepExpiredScheduledSessions).
func settlesItself(sess *agentproto.Session) bool {
	kind := agentproto.OwnerOf(sess).Kind
	return kind != agentproto.OwnerUser && kind != agentproto.OwnerSchedule
}

// mayPutAway reports whether a chat is one that settles by itself and does
// nothing now, as far as its own record says.
func mayPutAway(sess *agentproto.Session) bool {
	if sess.SettledAt != nil || sess.ArchivedAt != nil || agentproto.InUserList(sess) || sess.IsHiddenChild() || sess.IsBotChat() || sess.IsCreation() {
		return false
	}
	return settlesItself(sess) && sess.Status != "running" && !sess.HasActiveWork() && !sess.HasRunningServices() && !sess.AwaitingInput && !sess.ResourcePaused() &&
		sess.PendingCount == 0 && sess.PendingApprovalCount == 0 && sess.FlowsWaiting == 0 &&
		sess.FolderWait == nil && sess.UsageLimitRecovery == nil && sess.Schedulers.Room == nil && !sess.HasActiveSchedulers() &&
		strings.TrimSpace(sess.Lineage.WakeParentSessionID) == ""
}

// sweepHelpers settles the helpers that are done.
func (s *Service) sweepHelpers() {
	h := &s.archiveSweep.helpers
	h.mu.Lock()
	h.timer = nil
	h.mu.Unlock()
	h.run.Lock()
	defer h.run.Unlock()
	if s.isClosed() {
		return
	}
	s.noteOldHelpers()
	snap := s.withPendingCounts(s.store.Snapshot())
	var done []string
	var again time.Duration
	for i := range snap.Sessions {
		sess := &snap.Sessions[i]
		if s.isClosed() {
			return
		}
		if !mayPutAway(sess) || !s.resultArrived(sess) {
			continue
		}
		if wait := s.holdsChanges(sess); wait > 0 {
			if again == 0 || wait < again {
				again = wait
			}
			continue
		} else if wait < 0 {
			continue
		}
		if s.nothingOpen(sess.ID) { // looking at its folder took a while
			done = append(done, sess.ID)
		}
	}
	if len(done) > 0 {
		if _, _, err := s.SetSessionsSettled(done, true); err != nil {
			s.diagEvent("agent", "helpers.not_settled", map[string]any{"count": len(done), "error": err.Error()})
		}
	}
	if again > 0 {
		s.sweepHelpersIn(again)
	}
}

// settleHelper looks at once whether one chat is done.
func (s *Service) settleHelper(sessionID string) {
	if sess, _, ok := s.store.FindSession(sessionID); ok && !agentproto.InUserList(&sess) {
		s.sweepHelpersSoon()
	}
}

// resultArrived reports whether nobody waits for a chat any more, and it for
// nobody.
func (s *Service) resultArrived(sess *agentproto.Session) bool {
	if !s.nothingOpen(sess.ID) {
		return false
	}
	if sess.Lineage.Kind == agentproto.LineageKindFlowNode {
		return s.runIsOver(sess.Schedulers.Flow)
	}
	return sess.MessageCount > 0 || sess.Status == "error" || strings.TrimSpace(sess.LastError) != ""
}

// nothingOpen reports whether a chat has nothing under way that its own record
// does not say: a turn that starts, messages that wait, asks, a run it started,
// or a job of a Bot.
func (s *Service) nothingOpen(sessionID string) bool {
	return !s.hasActiveOrStartingTurn(sessionID) && !s.hasQueuedTurns(sessionID) && !s.hasBackgroundWorkForSession(sessionID, time.Now()) &&
		s.pendingCountForSession(sessionID) == 0 && !s.hasActiveWorktreeLaunch(sessionID) && !s.isRollingBack(sessionID) &&
		!s.hasOpenAsk(sessionID) && !s.hasUnfinishedFlow(sessionID) && (s.bots == nil || !s.hasBotJob(sessionID))
}

// hasOpenAsk reports whether an ask to a chat or by it is still open: it has no
// answer, or the answer has not arrived.
func (s *Service) hasOpenAsk(sessionID string) bool {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	for _, a := range s.asksLocked().asks {
		if (a.Answerer == sessionID || a.Asker == sessionID) && a.open() && a.State != askWithdrawn {
			return true
		}
	}
	return false
}

// runIsOver reports whether the run that a chat did a node of is over, or gone.
func (s *Service) runIsOver(seat *agentproto.FlowSeat) bool {
	switch {
	case seat == nil:
		return false // the run has not said yet that it is its
	case seat.Home != "":
		return seat.Over
	case s.Flows() == nil:
		return false
	}
	f, err := s.Flows().Flow(seat.Flow)
	return err != nil || f.State == agentproto.FlowOver
}

// holdsChanges says for a chat with a worktree of its own whether there is work
// in it that is merged nowhere: 0 when there is none, how long to wait before
// looking again when it was looked at a moment ago, and less than 0 when it
// holds some. The folder of a run or a hive is theirs to clean up.
func (s *Service) holdsChanges(sess *agentproto.Session) time.Duration {
	path := strings.TrimSpace(sess.WorktreePath)
	if path == "" || sess.Schedulers.Flow != nil || sess.Lineage.Kind == agentproto.LineageKindRoomMember || s.sharesFolder(sess) {
		return 0
	}
	h := &s.archiveSweep.helpers
	h.mu.Lock()
	seen, ok := h.held[sess.ID]
	h.mu.Unlock()
	if ago := s.currentTime().Sub(seen); ok && ago < helperFolderRecheck {
		return helperFolderRecheck - ago
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperFolderWait)
	defer cancel()
	_, proj, _ := s.store.FindSession(sess.ID)
	unmerged, err := s.workspaceOf(*sess, proj).Unmerged(ctx, path)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil && !unmerged {
		delete(h.held, sess.ID)
		return 0
	}
	if h.held == nil {
		h.held = map[string]time.Time{}
	}
	h.held[sess.ID] = s.currentTime()
	return -1
}

// sharesFolder reports whether a chat of the user works in the same worktree:
// what is in there is that one's.
func (s *Service) sharesFolder(sess *agentproto.Session) bool {
	for _, other := range s.sessionsInCheckout(sess.WorktreePath, false) {
		if other.ID != sess.ID && agentproto.InUserList(&other) {
			return true
		}
	}
	return false
}

// checkoutUnmerged reports whether a checkout has changes that are not
// committed, or commits that no other branch has. A folder that is gone has
// none.
func checkoutUnmerged(ctx context.Context, dir string) (bool, error) {
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	git := func(args ...string) (string, error) {
		cmd := childproc.Command(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	changed, err := git("status", "--porcelain", "--untracked-files=normal")
	if err != nil || changed != "" {
		return true, err
	}
	branch, _ := git("symbolic-ref", "--short", "-q", "HEAD")
	refs, err := git("for-each-ref", "--contains", "HEAD", "--format=%(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return true, err
	}
	for _, ref := range strings.Fields(refs) {
		name := strings.TrimPrefix(ref, "refs/heads/")
		if rest, remote := strings.CutPrefix(ref, "refs/remotes/"); remote {
			_, name, _ = strings.Cut(rest, "/") // where the branch was pushed is not where it was merged
		}
		if name != branch {
			return false, nil
		}
	}
	if branch == "" {
		return true, nil
	}
	// A rebase or a picked commit is on the other branch under another name.
	base := readKongBaseRef(ctx, dir, branch)
	if base == "" {
		return true, nil
	}
	left, err := git("cherry", base, "HEAD")
	if err != nil {
		return true, err
	}
	return slices.ContainsFunc(strings.Split(left, "\n"), func(line string) bool { return strings.HasPrefix(line, "+") }), nil
}

// noteOldHelpers looks once through the chats that agents opened before Kong
// noted whether the opener waits for the result. The first message says it: an
// ask has a number.
func (s *Service) noteOldHelpers() {
	var noted bool
	if s.readConfigJSON(helpersNotedKey, &noted) && noted {
		return
	}
	s.noteOldMembers()
	for _, sess := range s.store.Snapshot().Sessions {
		if s.isClosed() {
			return
		}
		if sess.Lineage.Kind != agentproto.LineageKindRoot || sess.Lineage.SpawnedBySessionID == "" || sess.Lineage.ReportsBack || sess.BotID != "" {
			continue
		}
		_, proj, _ := s.store.FindSessionAny(sess.ID)
		hist, ok, err := s.loadPersistedHistory(context.Background(), sess, proj, HistoryLoadOptions{AllowSpawn: false})
		if err != nil || !ok || !beganWithAsk(hist.Turns) {
			continue
		}
		if _, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.Lineage.ReportsBack = true
			return true
		}); err == nil && changed {
			s.notifyIndexChanged(snap)
		}
	}
	_ = s.writeConfigJSON(helpersNotedKey, true)
}

// noteOldMembers names the chat of the hive on the chats of its other members,
// where no chat had opened it.
func (s *Service) noteOldMembers() {
	mod := s.roomsHere()
	if mod == nil {
		return
	}
	rooms, err := mod.Rooms("")
	if err != nil {
		s.diagEvent("agent", "helpers.old_hives", map[string]any{"error": err.Error()})
		return
	}
	for _, room := range rooms {
		if _, _, here := s.store.FindSessionAny(room.Home); !here {
			continue
		}
		for _, mem := range room.Members {
			if mem.SessionID == room.Home {
				continue
			}
			if _, snap, changed, err := s.store.UpdateSessionAny(mem.SessionID, false, func(st *agentproto.Session) bool {
				if st.Lineage.Kind != agentproto.LineageKindRoomMember || st.Lineage.SpawnedBySessionID != "" {
					return false
				}
				st.Lineage.SpawnedBySessionID = room.Home
				return true
			}); err == nil && changed {
				s.notifyIndexChanged(snap)
			}
		}
	}
}

// beganWithAsk reports whether the first message of a chat is one that another
// agent sent and waits for. A message kept without its number counts as one: its
// chat was in the folder of the opener until now.
func beganWithAsk(turns []agentproto.HydrateTurn) bool {
	for _, t := range turns {
		for _, it := range t.Items {
			if it.Kind == agentproto.TurnItemKindNotification && it.Source == agentproto.TurnItemSourceSessionHandoff {
				return true
			}
			if it.Kind != "user" {
				continue
			}
			evs, ok := agentproto.ParseSystemEventPrompts(it.Text)
			return ok && slices.ContainsFunc(evs, func(ev agentproto.SystemEventEnvelope) bool {
				return ev.Kind == agentproto.TurnItemSourceSessionHandoff && strings.HasPrefix(ev.Ref, "ask-")
			})
		}
	}
	return false
}
