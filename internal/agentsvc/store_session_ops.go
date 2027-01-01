//go:build !ios && !android

package agentsvc

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// UpdateSession mutates an existing active session and returns the updated index.
func (s *Store) UpdateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, err := s.updateSessionLocked(sessionID, fn)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return sess, s.snapshotLocked(), nil
}

// updateSession commits a session change and returns its exact revision without cloning the index.
func (s *Store) updateSession(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, err := s.updateSessionLocked(sessionID, fn)
	if err != nil {
		return agentproto.Session{}, 0, err
	}
	return sess, s.revision, nil
}

func (s *Store) updateSessionLocked(sessionID string, fn func(*agentproto.Session)) (agentproto.Session, error) {
	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, ErrSessionNotFound
	}

	next := agentproto.CloneSession(s.sessions[idx])
	fn(&next)
	next.UpdatedAt = s.now().UnixMilli()
	if err := s.replaceSessionLocked(idx, next); err != nil {
		return agentproto.Session{}, err
	}
	return agentproto.CloneSession(next), nil
}

const pinOrderDigits = "abcdefghijklmnopqrstuvwxyz"

func isValidPinOrderKey(key string) bool {
	if len(key) == 0 {
		return false
	}
	for i := 0; i < len(key); i++ {
		if !strings.ContainsRune(pinOrderDigits, rune(key[i])) {
			return false
		}
	}
	return key[len(key)-1] != pinOrderDigits[0]
}

func pinOrderMidpoint(a, b string) string {
	if b != "" {
		n := 0
		for n < len(b) {
			ca := pinOrderDigits[0]
			if n < len(a) {
				ca = a[n]
			}
			if ca != b[n] {
				break
			}
			n++
		}
		if n > 0 {
			restA := ""
			if n < len(a) {
				restA = a[n:]
			}
			return b[:n] + pinOrderMidpoint(restA, b[n:])
		}
	}
	digitA := 0
	if a != "" {
		digitA = strings.IndexByte(pinOrderDigits, a[0])
		if digitA < 0 {
			digitA = 0
		}
	}
	digitB := len(pinOrderDigits)
	if b != "" {
		digitB = strings.IndexByte(pinOrderDigits, b[0])
		if digitB < 0 {
			digitB = len(pinOrderDigits)
		}
	}
	if digitB-digitA > 1 {
		mid := (digitA + digitB + 1) / 2
		return pinOrderDigits[mid : mid+1]
	}
	if len(b) > 1 {
		return b[:1]
	}
	restA := ""
	if len(a) > 1 {
		restA = a[1:]
	}
	return pinOrderDigits[digitA:digitA+1] + pinOrderMidpoint(restA, "")
}

// PinOrderKeyBetween returns a lexicographic fractional key sorting strictly between prev and next.
func PinOrderKeyBetween(prev, next string) string {
	if prev != "" && !isValidPinOrderKey(prev) {
		return ""
	}
	if next != "" && !isValidPinOrderKey(next) {
		return ""
	}
	if next != "" && prev >= next {
		return ""
	}
	return pinOrderMidpoint(prev, next)
}

func generateSpreadPinOrderKeys(count int) []string {
	if count <= 0 {
		return nil
	}
	base := len(pinOrderDigits)
	width := 2
	space := base * base
	for space <= (count+1)*2 {
		width++
		space *= base
	}
	step := float64(space) / float64(count+1)
	keys := make([]string, 0, count)
	for i := 0; i < count; i++ {
		val := int(step*float64(i+1) + 0.5)
		if val%base == 0 {
			val++
		}
		buf := make([]byte, width)
		for d := width - 1; d >= 0; d-- {
			buf[d] = pinOrderDigits[val%base]
			val /= base
		}
		keys = append(keys, string(buf))
	}
	return keys
}

func (s *Store) activePinnedSessionsLocked() []agentproto.Session {
	activeProj := make(map[string]struct{}, len(s.projects))
	for _, p := range s.projects {
		if p.ArchivedAt == nil {
			activeProj[p.ID] = struct{}{}
		}
	}
	var pinned []agentproto.Session
	for _, sess := range s.sessions {
		if sess.ArchivedAt != nil || sess.PinnedAt == nil {
			continue
		}
		if _, ok := activeProj[sess.ProjectID]; !ok {
			continue
		}
		pinned = append(pinned, sess) // Only read under the store lock.
	}
	sort.SliceStable(pinned, func(i, j int) bool {
		return agentproto.ComparePinnedSessions(pinned[i], pinned[j]) < 0
	})
	return pinned
}

// SetSessionPinned pins or unpins an active session and persists the fractional order key.
func (s *Store) SetSessionPinned(sessionID string, pinned bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}

	next := s.sessions[idx]
	nowMs := s.now().UnixMilli()
	var prevSessions []agentproto.Session
	if pinned {
		if next.PinnedAt != nil {
			return agentproto.CloneSession(next), s.snapshotLocked(), nil
		}
		curPinned := s.activePinnedSessionsLocked()
		lastKey := ""
		if len(curPinned) > 0 {
			lastKey = curPinned[len(curPinned)-1].PinOrderKey
		}
		next.PinOrderKey = PinOrderKeyBetween(lastKey, "")
		if next.PinOrderKey == "" {
			// Legacy keys may require rebalancing multiple sessions together.
			prevSessions = slices.Clone(s.sessions)
			keys := generateSpreadPinOrderKeys(len(curPinned) + 1)
			s.replacePinOrderKeysLocked(curPinned, keys)
			next.PinOrderKey = keys[len(keys)-1]
		}
		next.PinnedAt = &nowMs
		next.SettledAt = nil
		if s.mayShowInListLocked(&next) == nil {
			next.ShowInSessions = true // who pins a helper wants it in the list
		}
	} else {
		if next.PinnedAt == nil && next.PinOrderKey == "" {
			return agentproto.CloneSession(next), s.snapshotLocked(), nil
		}
		next.PinnedAt = nil
		next.PinOrderKey = ""
	}
	next.UpdatedAt = nowMs

	if err := s.savePinnedSessionLocked(idx, next, prevSessions); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(next), s.snapshotLocked(), nil
}

// mayShowInListLocked says why the user cannot take a chat into their list, if
// they cannot: it is theirs already, it is part of another one, or it has no
// project of theirs.
func (s *Store) mayShowInListLocked(sess *agentproto.Session) error {
	if !agentproto.MayShowInList(sess) {
		return errors.New("only a chat that works for another chat, a schedule, a Workflow or a Bot can be taken into the list or out of it")
	}
	for i := range s.projects {
		if s.projects[i].ID == sess.ProjectID && s.projects[i].IsBotWorkspace() {
			return errors.New("sessions in the Bots workspace stay in the Bot's background")
		}
	}
	return nil
}

// SetSessionShowInSessions takes a chat that something else owns into the user's
// list, or back out of it (docs/specs/session-list.md 3). In the list it is open
// again.
func (s *Store) SetSessionShowInSessions(sessionID string, show bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}

	next := agentproto.CloneSession(s.sessions[idx])
	if err := s.mayShowInListLocked(&next); err != nil && (show || !agentproto.MayShowInList(&next)) {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if next.ShowInSessions == show && !(show && next.SettledAt != nil) && !(!show && next.PinnedAt != nil) {
		return agentproto.CloneSession(next), s.snapshotLocked(), nil
	}
	next.ShowInSessions = show
	if show {
		next.SettledAt = nil
	} else {
		next.PinnedAt = nil
		next.PinOrderKey = ""
	}
	next.UpdatedAt = s.now().UnixMilli()

	if err := s.replaceSessionLocked(idx, next); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(next), s.snapshotLocked(), nil
}

func (s *Store) savePinnedSessionLocked(idx int, next agentproto.Session, prevSessions []agentproto.Session) error {
	if prevSessions == nil {
		return s.replaceSessionLocked(idx, next)
	}
	s.sessions[idx] = next
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.sessions = prevSessions
		s.revision--
		return err
	}
	return nil
}

func (s *Store) replacePinOrderKeysLocked(ordered []agentproto.Session, keys []string) {
	byID := make(map[string]string, len(ordered))
	for i, sess := range ordered {
		byID[sess.ID] = keys[i]
	}
	for i := range s.sessions {
		if key, ok := byID[s.sessions[i].ID]; ok {
			s.sessions[i].PinOrderKey = key
		}
	}
}

// SetSessionSettled marks or clears the lightweight settled state of an active session.
func (s *Store) SetSessionSettled(sessionID string, settled bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sessions, snap, err := s.SetSessionsSettled([]string{sessionID}, settled)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return sessions[0], snap, nil
}

type sessionMutationUndo struct {
	idx  int
	prev agentproto.Session
	next agentproto.Session
}

func dedupeNonEmptyIDs(sessionIDs []string) []string {
	uniqueIDs := make([]string, 0, len(sessionIDs))
	for _, rawID := range sessionIDs {
		if id := strings.TrimSpace(rawID); id != "" && !slices.Contains(uniqueIDs, id) {
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	return uniqueIDs
}

func (s *Store) findActiveSessionIndicesLocked(uniqueIDs []string) (map[string]int, bool) {
	posByID := make(map[string]int, len(uniqueIDs))
	for _, id := range uniqueIDs {
		posByID[id] = -1
	}
	for i := range s.sessions {
		if s.sessions[i].ArchivedAt != nil {
			continue
		}
		if _, want := posByID[s.sessions[i].ID]; want {
			posByID[s.sessions[i].ID] = i
		}
	}
	return posByID, len(uniqueIDs) > 0 && posByID[uniqueIDs[0]] >= 0
}

func (s *Store) commitSessionMutationsLocked(changed []sessionMutationUndo) error {
	switch len(changed) {
	case 0:
		return nil
	case 1:
		return s.replaceSessionLocked(changed[0].idx, changed[0].next)
	default:
		for _, ch := range changed {
			s.sessions[ch.idx] = ch.next
		}
		s.revision++
		if err := s.saveLocked(); err != nil {
			for _, ch := range changed {
				s.sessions[ch.idx] = ch.prev
			}
			s.revision--
			return err
		}
		return nil
	}
}

// SetSessionsSettled atomically marks or clears settled state across all matching active sessions.
// The first session ID is required and must refer to an active session; missing or archived
// secondary IDs are skipped cleanly.
func (s *Store) SetSessionsSettled(sessionIDs []string, settled bool) ([]agentproto.Session, agentproto.IndexSnapshot, error) {
	uniqueIDs := dedupeNonEmptyIDs(sessionIDs)
	if len(uniqueIDs) == 0 {
		return nil, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	posByID, ok := s.findActiveSessionIndicesLocked(uniqueIDs)
	if !ok {
		return nil, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}

	nowMs := s.now().UnixMilli()
	matchedIndices := make([]int, 0, len(uniqueIDs))
	var changed []sessionMutationUndo
	for _, id := range uniqueIDs {
		idx := posByID[id]
		if idx < 0 {
			continue
		}
		matchedIndices = append(matchedIndices, idx)
		prev := s.sessions[idx]
		next := prev
		if settled {
			hadRecovery := next.UsageLimitRecovery != nil
			hadRestart := next.InterruptedByRestart || next.RestartRecovery != nil
			alreadySettled := next.SettledAt != nil && next.PinnedAt == nil && !next.HasUnread && !hadRecovery && (!next.ShowInSessions || next.BotID != "") &&
				(!hadRestart || (next.RestartRecovery != nil && next.RestartRecovery.SettledOverride == "settled"))
			if alreadySettled {
				continue
			}
			settledMs := nowMs
			lastSettledMs := nowMs
			next.SettledAt = &settledMs
			next.LastSettledAt = &lastSettledMs
			next.PinnedAt = nil
			next.PinOrderKey = ""
			if next.BotID == "" {
				// The user is done with a helper they had in their list. Work of
				// a Bot stays moved until they move it back (docs/specs/bots.md 5).
				next.ShowInSessions = false
			}
			next.UsageLimitRecovery = nil
			if hadRestart {
				if next.RestartRecovery == nil {
					next.RestartRecovery = &agentproto.RestartRecoveryState{}
				}
				next.RestartRecovery.SettledOverride = "settled"
			}
			next.ClearUnread()
		} else {
			if next.SettledAt == nil {
				continue
			}
			next.SettledAt = nil
			if next.BotID == "" && settlesItself(&next) && s.mayShowInListLocked(&next) == nil {
				next.ShowInSessions = true // else it would settle again
			}
			if next.RestartRecovery != nil && next.RestartRecovery.SettledOverride == "settled" {
				next.RestartRecovery.SettledOverride = ""
			}
		}
		next.UpdatedAt = nowMs
		changed = append(changed, sessionMutationUndo{idx: idx, prev: prev, next: next})
	}

	if err := s.commitSessionMutationsLocked(changed); err != nil {
		return nil, agentproto.IndexSnapshot{}, err
	}

	out := make([]agentproto.Session, 0, len(matchedIndices))
	for _, idx := range matchedIndices {
		out = append(out, agentproto.CloneSession(s.sessions[idx]))
	}
	return out, s.snapshotLocked(), nil
}

// ClearSessionsUnread atomically clears unread state across all matching active sessions.
// The first session ID is required and must refer to an active session; missing or archived
// secondary IDs are skipped cleanly.
func (s *Store) ClearSessionsUnread(sessionIDs []string) ([]agentproto.Session, agentproto.IndexSnapshot, error) {
	sessions, snap, _, err := s.clearSessionsUnread(sessionIDs)
	return sessions, snap, err
}

func (s *Store) clearSessionsUnread(sessionIDs []string) ([]agentproto.Session, agentproto.IndexSnapshot, bool, error) {
	uniqueIDs := dedupeNonEmptyIDs(sessionIDs)
	if len(uniqueIDs) == 0 {
		return nil, agentproto.IndexSnapshot{}, false, ErrSessionNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	posByID, ok := s.findActiveSessionIndicesLocked(uniqueIDs)
	if !ok {
		return nil, agentproto.IndexSnapshot{}, false, ErrSessionNotFound
	}

	matchedIndices := make([]int, 0, len(uniqueIDs))
	var changed []sessionMutationUndo
	for _, id := range uniqueIDs {
		idx := posByID[id]
		if idx < 0 {
			continue
		}
		matchedIndices = append(matchedIndices, idx)
		prev := s.sessions[idx]
		next := prev
		if !next.ClearUnread() {
			continue
		}
		changed = append(changed, sessionMutationUndo{idx: idx, prev: prev, next: next})
	}

	if err := s.commitSessionMutationsLocked(changed); err != nil {
		return nil, agentproto.IndexSnapshot{}, false, err
	}

	out := make([]agentproto.Session, 0, len(matchedIndices))
	for _, idx := range matchedIndices {
		out = append(out, agentproto.CloneSession(s.sessions[idx]))
	}
	return out, s.snapshotLocked(), len(changed) > 0, nil
}

// SetSessionScheduledTaskID marks an active session with the originating scheduled task ID.
func (s *Store) SetSessionScheduledTaskID(sessionID, taskID string) (agentproto.IndexSnapshot, bool, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return agentproto.IndexSnapshot{}, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.IndexSnapshot{}, false, ErrSessionNotFound
	}
	if s.sessions[idx].ScheduledTaskID == taskID {
		return s.snapshotLocked(), false, nil
	}
	next := s.sessions[idx]
	next.ScheduledTaskID = taskID
	if err := s.replaceSessionLocked(idx, next); err != nil {
		return agentproto.IndexSnapshot{}, false, err
	}
	return s.snapshotLocked(), true, nil
}

// MovePinnedSession moves a pinned session up (delta < 0) or down (delta > 0) within the pinned list.
func (s *Store) MovePinnedSession(sessionID string, delta int) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.sessions {
		if s.sessions[i].ID == sessionID && s.sessions[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if s.sessions[idx].PinnedAt == nil || delta == 0 {
		return agentproto.CloneSession(s.sessions[idx]), s.snapshotLocked(), nil
	}

	curPinned := s.activePinnedSessionsLocked()
	pos := -1
	for i, ps := range curPinned {
		if ps.ID == sessionID {
			pos = i
			break
		}
	}
	if pos < 0 {
		return agentproto.CloneSession(s.sessions[idx]), s.snapshotLocked(), nil
	}
	target := pos + delta
	if target < 0 {
		target = 0
	}
	if target >= len(curPinned) {
		target = len(curPinned) - 1
	}
	if target == pos {
		return agentproto.CloneSession(s.sessions[idx]), s.snapshotLocked(), nil
	}

	moved := curPinned[pos]
	without := append(append([]agentproto.Session(nil), curPinned[:pos]...), curPinned[pos+1:]...)
	reordered := make([]agentproto.Session, 0, len(curPinned))
	reordered = append(reordered, without[:target]...)
	reordered = append(reordered, moved)
	reordered = append(reordered, without[target:]...)

	beforeKey := ""
	if target > 0 {
		beforeKey = reordered[target-1].PinOrderKey
	}
	afterKey := ""
	if target < len(reordered)-1 {
		afterKey = reordered[target+1].PinOrderKey
	}
	canUseNeighbors := (target == 0 || beforeKey != "") && (target == len(reordered)-1 || afterKey != "")
	newKey := ""
	if canUseNeighbors {
		newKey = PinOrderKeyBetween(beforeKey, afterKey)
	}
	var prevSessions []agentproto.Session
	if newKey == "" {
		prevSessions = slices.Clone(s.sessions)
		keys := generateSpreadPinOrderKeys(len(reordered))
		s.replacePinOrderKeysLocked(reordered, keys)
		newKey = keys[target]
	}
	next := s.sessions[idx]
	next.PinOrderKey = newKey
	next.UpdatedAt = s.now().UnixMilli()
	if err := s.savePinnedSessionLocked(idx, next, prevSessions); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(next), s.snapshotLocked(), nil
}

// FailSessions marks the given sessions as error (e.g. if their provider process exits unexpectedly).
func (s *Store) FailSessions(sessionIDs []string, errText string) (agentproto.IndexSnapshot, []agentproto.Session) {
	if len(sessionIDs) == 0 {
		return s.Snapshot(), nil
	}
	wanted := make(map[string]struct{}, len(sessionIDs))
	for _, id := range sessionIDs {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return s.Snapshot(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	var changed []agentproto.Session
	for i := range s.sessions {
		if s.sessions[i].ArchivedAt != nil {
			continue
		}
		if _, ok := wanted[s.sessions[i].ID]; !ok {
			continue
		}
		s.sessions[i].Status = "error"
		s.sessions[i].TurnStartedAt = nil
		s.sessions[i].LastError = errText
		s.sessions[i].LastErrorClass = ""
		s.sessions[i].LastErrorResetAt = ""
		s.sessions[i].LastErrorActionURL = ""
		if sub := s.sessions[i].ProviderSubagent; sub != nil && agentproto.IsSubagentActiveStatus(sub.Status) {
			sub.Status = agentproto.SubagentStatusFailed
			sub.CompletedAt = &nowMs
			if sub.Result == "" {
				sub.Result = errText
			}
		}
		if !s.sessions[i].IsHiddenChild() {
			s.sessions[i].HasUnread = true
		}
		s.sessions[i].UpdatedAt = nowMs
		changed = append(changed, agentproto.CloneSession(s.sessions[i]))
	}
	if len(changed) == 0 {
		return s.snapshotLocked(), nil
	}
	s.revision++
	s.fullSavePending = s.saveLocked() != nil
	return s.snapshotLocked(), changed
}

// setBackgroundSessionIDs persists the sorted IDs of sessions with unfinished background work.
// This recovery metadata does not change the public index revision or session timestamps.
func (s *Store) setBackgroundSessionIDs(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(s.backgroundSessionIDs, ids) {
		return nil
	}
	prev := s.backgroundSessionIDs
	s.backgroundSessionIDs = slices.Clone(ids)
	if err := s.saveBackgroundSessionIDsLocked(prev); err != nil {
		s.backgroundSessionIDs = prev
		return err
	}
	return nil
}

func (s *Store) saveBackgroundSessionIDsLocked(prev []string) error {
	if s.closed || s.fullSavePending {
		return s.saveLocked()
	}
	if s.db == nil {
		return nil
	}
	var started, finished []string
	for _, id := range s.backgroundSessionIDs {
		if _, found := slices.BinarySearch(prev, id); !found {
			started = append(started, id)
		}
	}
	for _, id := range prev {
		if _, found := slices.BinarySearch(s.backgroundSessionIDs, id); !found {
			finished = append(finished, id)
		}
	}
	return s.db.SaveAgentStoreBackground(s.agentStoreMetaLocked(), s.now().UnixMilli(), started, finished)
}

// errTurnStartLostToRestart is recorded on a session whose message never reached the agent before a restart.
const errTurnStartLostToRestart = "Kong Server restarted before the agent received your message. Send it again."

// RecoverRunningSessions interrupts foreground turns and unfinished background work from the previous process.
// A turn the provider never accepted fails instead, so nothing auto-continues work that never began.
func (s *Store) RecoverRunningSessions() ([]agentproto.Session, agentproto.IndexSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	var changed []agentproto.Session
	for i := range s.sessions {
		sess := &s.sessions[i]
		_, background := slices.BinarySearch(s.backgroundSessionIDs, sess.ID)
		hadRecoveryWork := sess.RestartRecovery != nil && (sess.RestartRecovery.ActiveAtShutdown || len(sess.RestartRecovery.AwaitedBackgroundTasks) > 0)
		wasWorking := sess.Status == "running" || (sess.Status == "idle" && background) || hadRecoveryWork
		if sess.ArchivedAt != nil || !wasWorking {
			continue
		}
		if sess.TurnStartPending && !sess.ResourcePaused() {
			// The provider never accepted this turn, so there is no work to continue.
			sess.Status = "error"
			sess.InterruptedByRestart = false
			sess.LastError = errTurnStartLostToRestart
			sess.LastErrorActionURL = ""
			sess.HasUnread = !sess.IsSideChat()
		} else {
			settledOverride := sess.RestartRecovery != nil && sess.RestartRecovery.SettledOverride == "settled"
			wasActive := sess.Status == "running" || (sess.RestartRecovery != nil && sess.RestartRecovery.ActiveAtShutdown)
			var awaited []agentproto.PersistedBackgroundTask
			if sess.RestartRecovery != nil && len(sess.RestartRecovery.AwaitedBackgroundTasks) > 0 {
				awaited = sess.RestartRecovery.AwaitedBackgroundTasks
			}
			rec := sess.RestartRecovery
			if rec == nil {
				rec = &agentproto.RestartRecoveryState{}
			}
			if !settledOverride {
				rec.ContinuationChain++
			}
			if strings.TrimSpace(rec.PendingRestartNote) == "" {
				rec.PendingRestartNote = buildShutdownRestartNote(wasActive, awaited, "Server restarted")
			}
			rec.ActiveAtShutdown = false
			rec.AwaitedBackgroundTasks = nil
			rec.LastRestartAtMs = nowMs
			sess.RestartRecovery = rec

			sess.Status = "interrupted"
			if settledOverride || rec.ContinuationChain > MaxRestartContinuationChain {
				sess.InterruptedByRestart = false
			} else {
				sess.InterruptedByRestart = !sess.AwaitingInput
			}
			sess.HasUnread = false
		}
		sess.TurnStartPending = false
		sess.AwaitingInput = false
		sess.TurnStartedAt = nil
		sess.SettledAt = nil
		if sub := sess.ProviderSubagent; sub != nil && agentproto.IsSubagentActiveStatus(sub.Status) {
			sub.Status = agentproto.SubagentStatusInterrupted
			sub.CompletedAt = &nowMs
		}
		if g := sess.Schedulers.Goal; g != nil && agentproto.NormalizeThreadGoalStatus(g.Status) == "active" {
			g.Status = "paused"
			g.UpdatedAt = nowMs / 1000
		}
		sess.UpdatedAt = nowMs
		changed = append(changed, agentproto.CloneSession(*sess))
	}
	if len(changed) == 0 && len(s.backgroundSessionIDs) == 0 {
		return nil, s.snapshotLocked()
	}
	s.backgroundSessionIDs = nil
	s.revision++
	s.fullSavePending = s.saveLocked() != nil
	return changed, s.snapshotLocked()
}

func normalizeProjectPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrInvalidRootPath
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", ErrInvalidRootPath
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", ErrInvalidRootPath
	}
	return filepath.Clean(abs), nil
}

func canonicalPathKeyForOS(raw, goos string) string {
	clean := filepath.Clean(strings.TrimSpace(raw))
	if clean == "" || clean == "." {
		return ""
	}
	if goos == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func canonicalPathKey(raw string) string {
	return canonicalPathKeyForOS(raw, runtime.GOOS)
}

func equalCleanPathsForOS(a, b, goos string) bool {
	if goos == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func equalCleanPaths(a, b string) bool {
	return equalCleanPathsForOS(a, b, runtime.GOOS)
}

func sameCleanPath(a, b string) bool {
	ca := filepath.Clean(a)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	cb := filepath.Clean(b)
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return equalCleanPaths(ca, cb)
}

func newID(prefix string) string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(raw[:])
}

func cloneProject(p agentproto.Project) agentproto.Project {
	if len(p.Meta) == 0 {
		p.Meta = nil
	} else {
		m := make(map[string]string, len(p.Meta))
		for k, v := range p.Meta {
			m[k] = v
		}
		p.Meta = m
	}
	if p.PinnedAt != nil {
		v := *p.PinnedAt
		p.PinnedAt = &v
	}
	if p.ArchivedAt != nil {
		v := *p.ArchivedAt
		p.ArchivedAt = &v
	}
	if len(p.Scripts) == 0 {
		p.Scripts = nil
	} else {
		p.Scripts = append([]agentproto.ProjectScript(nil), p.Scripts...)
	}
	p.ApprovalRules = agentproto.CloneProjectApprovalRules(p.ApprovalRules)
	p.TrackedRepos = slices.Clone(p.TrackedRepos)
	p.ExtraRoots = slices.Clone(p.ExtraRoots)
	p.IssueStages = slices.Clone(p.IssueStages)
	p.Host = p.Host.Clone()
	return p
}

// FindSessionAny looks up an active or archived session whose parent project is active.
func (s *Store) FindSessionAny(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := &s.sessions[i] // in place: a chat is large and most are not the one
		if sess.ID != sessionID {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return agentproto.CloneSession(*sess), projectSeenBy(sess, s.projects[j]), true
			}
		}
	}
	return agentproto.Session{}, agentproto.Project{}, false
}

// FindSessionByThreadIDAny looks up an active or archived session by native provider thread ID.
func (s *Store) FindSessionByThreadIDAny(threadID string) (agentproto.Session, agentproto.Project, bool) {
	if strings.TrimSpace(threadID) == "" {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.sessions {
		sess := &s.sessions[i] // in place: a chat is large and most are not the one
		if !sess.HasNativeThreadID(threadID) {
			continue
		}
		for j := range s.projects {
			if s.projects[j].ID == sess.ProjectID && s.projects[j].ArchivedAt == nil {
				return agentproto.CloneSession(*sess), projectSeenBy(sess, s.projects[j]), true
			}
		}
	}
	return agentproto.Session{}, agentproto.Project{}, false
}

// CreateSideChatSession persists a hidden fleeting side chat beside parent.
func (s *Store) CreateSideChatSession(parent agentproto.Session, title string, sel agentproto.ExecutionProfile, runtimeMode string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	hasProj := false
	for i := range s.projects {
		if s.projects[i].ID == parent.ProjectID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			break
		}
	}
	if !hasProj {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	mode := parent.RuntimeMode
	if strings.TrimSpace(runtimeMode) != "" {
		mode = runtimeMode
	}

	sideChat := agentproto.Session{
		ID:        newID("sess"),
		ProjectID: parent.ProjectID,
		Title:     strings.TrimSpace(title),
		Lineage: agentproto.SessionLineage{
			ParentSessionID: parent.ID,
			Kind:            agentproto.LineageKindSideChatFleeting,
			Role:            parent.Lineage.Role,
		},
		SideChat: &agentproto.SideChatState{
			ForkPending: true,
		},
		UserSelection:   sel,
		RuntimeMode:     agentproto.NormalizeRuntimeMode(mode),
		ProviderThreads: []agentproto.ProviderThreadBinding{},
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
	}
	if err := s.appendSessionLocked(&sideChat); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(sideChat), s.snapshotLocked(), nil
}
