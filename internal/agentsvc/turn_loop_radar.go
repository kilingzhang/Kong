//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/locales"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	loopRepeatCmdConsecLimit   = 3
	loopRepeatCmdTotalLimit    = 4
	loopRepeatFileWithFailMin  = 4
	loopRepeatFileFailToolsMin = 2
	loopRepeatFilePureLimit    = 6
	loopScopeDriftLimit        = 2
)

type loopRadarTriggerRecord struct {
	turnID string
	alert  agentproto.SessionLoopAlert
}

type trackedTurnLoop struct {
	turnID          string
	seenItemIDs     map[string]bool
	lastFailedCmd   string
	consecFailedCmd int
	totalCmdFails   map[string]int
	failedTools     int
	fileEditCounts  map[string]int
	lastEditedFile  string
	consecSameFile  int
	outOfScopeCount int
	triggered       bool
}

type turnLoopRadar struct {
	mu        sync.Mutex
	svc       *Service
	turns     map[string]*trackedTurnLoop
	triggered map[string]loopRadarTriggerRecord
}

func newTurnLoopRadar(svc *Service) *turnLoopRadar {
	return &turnLoopRadar{
		svc:       svc,
		turns:     make(map[string]*trackedTurnLoop),
		triggered: make(map[string]loopRadarTriggerRecord),
	}
}

func (r *turnLoopRadar) currentTime() time.Time {
	if r != nil && r.svc != nil && r.svc.now != nil {
		return r.svc.now()
	}
	return time.Now()
}

func (r *turnLoopRadar) noteTurnStarted(sessionID, turnID string) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	r.mu.Lock()
	r.turns[sessionID] = &trackedTurnLoop{
		turnID:         turnID,
		seenItemIDs:    make(map[string]bool),
		totalCmdFails:  make(map[string]int),
		fileEditCounts: make(map[string]int),
	}
	delete(r.triggered, sessionID)
	r.mu.Unlock()
	if r.svc != nil {
		r.svc.clearSessionLoopAlert(sessionID)
	}
}

func (r *turnLoopRadar) noteTurnEnded(sessionID, turnID string) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	r.mu.Lock()
	if cur := r.turns[sessionID]; cur != nil && (turnID == "" || cur.turnID == "" || cur.turnID == turnID) {
		delete(r.turns, sessionID)
	}
	r.mu.Unlock()
}

func (r *turnLoopRadar) consumeTriggeredAlert(sessionID, turnID string) (agentproto.SessionLoopAlert, bool) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return agentproto.SessionLoopAlert{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.triggered[sessionID]
	if !ok {
		return agentproto.SessionLoopAlert{}, false
	}
	if turnID != "" && rec.turnID != "" && turnID != rec.turnID {
		return agentproto.SessionLoopAlert{}, false
	}
	delete(r.triggered, sessionID)
	return rec.alert, true
}

func (r *turnLoopRadar) noteItemCompleted(sessionID, turnID string, item *agentproto.TurnItem) {
	if r == nil || item == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	switch item.Kind {
	case "command", "commandExecution":
		failed := strings.EqualFold(strings.TrimSpace(item.Status), "failed") || (item.ExitCode != nil && *item.ExitCode != 0)
		succeeded := strings.EqualFold(strings.TrimSpace(item.Status), "completed") && (item.ExitCode == nil || *item.ExitCode == 0)
		r.observeCommand(sessionID, turnID, item.ID, item.Command, failed, succeeded)
	case "file_change", "fileChange":
		r.observeFileChanges(sessionID, turnID, item.ID, item.Changes)
	case "mcp_tool", "dynamic_tool":
		if strings.EqualFold(strings.TrimSpace(item.Status), "failed") {
			r.observeToolFailure(sessionID, turnID, item.ID)
		}
	}
}

func (r *turnLoopRadar) noteStep(sessionID string, step StepEvent) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	switch step.Kind {
	case StepKindCommand:
		if step.ExitCode == nil {
			return
		}
		failed := *step.ExitCode != 0
		r.observeCommand(sessionID, step.TurnID, step.ItemID, step.Command, failed, !failed)
	case StepKindFileChange:
		if len(step.Changes) > 0 {
			r.observeFileChanges(sessionID, step.TurnID, step.ItemID, step.Changes)
		}
	}
}

func (r *turnLoopRadar) ensureTrackerLocked(sessionID, turnID string) *trackedTurnLoop {
	cur := r.turns[sessionID]
	if cur == nil || (turnID != "" && cur.turnID != "" && cur.turnID != turnID) {
		cur = &trackedTurnLoop{
			turnID:         turnID,
			seenItemIDs:    make(map[string]bool),
			totalCmdFails:  make(map[string]int),
			fileEditCounts: make(map[string]int),
		}
		r.turns[sessionID] = cur
	}
	if cur.turnID == "" && turnID != "" {
		cur.turnID = turnID
	}
	return cur
}

func (r *turnLoopRadar) claimStepLocked(cur *trackedTurnLoop, itemID string) bool {
	if cur.triggered {
		return false
	}
	if itemID != "" {
		if cur.seenItemIDs[itemID] {
			return false
		}
		cur.seenItemIDs[itemID] = true
	}
	return true
}

func (r *turnLoopRadar) observeToolFailure(sessionID, turnID, itemID string) {
	r.mu.Lock()
	cur := r.ensureTrackerLocked(sessionID, turnID)
	if !r.claimStepLocked(cur, itemID) {
		r.mu.Unlock()
		return
	}
	cur.failedTools++
	r.mu.Unlock()
}

func (r *turnLoopRadar) observeCommand(sessionID, turnID, itemID, rawCmd string, failed, succeeded bool) {
	cmd := strings.Join(strings.Fields(strings.TrimSpace(rawCmd)), " ")
	if cmd == "" {
		return
	}
	var triggeredAlert *agentproto.SessionLoopAlert
	r.mu.Lock()
	cur := r.ensureTrackerLocked(sessionID, turnID)
	if !r.claimStepLocked(cur, itemID) {
		r.mu.Unlock()
		return
	}
	if failed {
		cur.failedTools++
		if cur.lastFailedCmd == cmd {
			cur.consecFailedCmd++
		} else {
			cur.lastFailedCmd = cmd
			cur.consecFailedCmd = 1
		}
		cur.totalCmdFails[cmd]++
		total := cur.totalCmdFails[cmd]
		if cur.consecFailedCmd >= loopRepeatCmdConsecLimit || total >= loopRepeatCmdTotalLimit {
			cnt := max(cur.consecFailedCmd, total)
			alert := r.buildLoopAlert(agentproto.LoopAlertRepeatCommandFail, cnt, cmd)
			cur.triggered = true
			r.triggered[sessionID] = loopRadarTriggerRecord{turnID: cur.turnID, alert: alert}
			triggeredAlert = &alert
		}
	} else if succeeded {
		cur.lastFailedCmd = ""
		cur.consecFailedCmd = 0
	}
	r.mu.Unlock()
	if triggeredAlert != nil {
		r.dispatchLoopTrigger(sessionID, turnID, *triggeredAlert)
	}
}

func (r *turnLoopRadar) observeFileChanges(sessionID, turnID, itemID string, changes []agentproto.FileChangeMeta) {
	if len(changes) == 0 {
		return
	}
	var allowedRoots []string
	if r.svc != nil && r.svc.store != nil {
		if sess, proj, ok := r.svc.store.FindSession(sessionID); ok {
			allowedRoots = sessionAllowedRoots(sess, proj, r.svc.stateDir)
		}
	}
	var triggeredAlert *agentproto.SessionLoopAlert
	r.mu.Lock()
	cur := r.ensureTrackerLocked(sessionID, turnID)
	if !r.claimStepLocked(cur, itemID) {
		r.mu.Unlock()
		return
	}
	for _, ch := range changes {
		p := strings.TrimSpace(ch.Path)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if len(allowedRoots) > 0 && filepath.IsAbs(clean) && !pathWithinAnyRoot(clean, allowedRoots) {
			cur.outOfScopeCount++
			if cur.outOfScopeCount >= loopScopeDriftLimit {
				alert := r.buildLoopAlert(agentproto.LoopAlertScopeDrift, cur.outOfScopeCount, clean)
				cur.triggered = true
				r.triggered[sessionID] = loopRadarTriggerRecord{turnID: cur.turnID, alert: alert}
				triggeredAlert = &alert
				break
			}
		}
		cur.fileEditCounts[clean]++
		if cur.lastEditedFile == clean {
			cur.consecSameFile++
		} else {
			cur.lastEditedFile = clean
			cur.consecSameFile = 1
		}
		editCount := cur.fileEditCounts[clean]
		if (editCount >= loopRepeatFileWithFailMin && cur.failedTools >= loopRepeatFileFailToolsMin) ||
			cur.consecSameFile >= loopRepeatFilePureLimit {
			cnt := max(editCount, cur.consecSameFile)
			alert := r.buildLoopAlert(agentproto.LoopAlertRepeatFileEdit, cnt, filepath.Base(clean))
			cur.triggered = true
			r.triggered[sessionID] = loopRadarTriggerRecord{turnID: cur.turnID, alert: alert}
			triggeredAlert = &alert
			break
		}
	}
	r.mu.Unlock()
	if triggeredAlert != nil {
		r.dispatchLoopTrigger(sessionID, turnID, *triggeredAlert)
	}
}

func (r *turnLoopRadar) buildLoopAlert(kind string, count int, target string) agentproto.SessionLoopAlert {
	tx := locales.In("en")
	if r != nil && r.svc != nil && r.svc.locale != nil {
		if loc := strings.TrimSpace(r.svc.locale()); loc != "" {
			tx = locales.In(loc)
		}
	}
	trimmedTarget := strings.TrimSpace(target)
	var reason string
	switch kind {
	case agentproto.LoopAlertRepeatCommandFail:
		reason = tx.SidebarLoopReasonCommand(count, trimmedTarget)
	case agentproto.LoopAlertScopeDrift:
		reason = tx.SidebarLoopReasonScope(count, trimmedTarget)
	default:
		reason = tx.SidebarLoopReasonFile(count, trimmedTarget)
	}
	return agentproto.SessionLoopAlert{
		Kind:         kind,
		Count:        count,
		Target:       trimmedTarget,
		Reason:       reason,
		PausedTurn:   true,
		DetectedAtMs: r.currentTime().UnixMilli(),
	}
}

func (r *turnLoopRadar) dispatchLoopTrigger(sessionID, turnID string, alert agentproto.SessionLoopAlert) {
	s := r.svc
	if s == nil {
		return
	}
	tx := locales.In("en")
	if s.locale != nil {
		if loc := strings.TrimSpace(s.locale()); loc != "" {
			tx = locales.In(loc)
		}
	}
	if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		triage := agentproto.CloneSessionTriageState(st.Triage)
		if triage == nil {
			triage = &agentproto.SessionTriageState{}
		}
		la := alert
		triage.Tier = agentproto.TriageTierDecision
		triage.Summary = alert.Reason
		triage.UpdatedAtMs = alert.DetectedAtMs
		triage.TurnID = firstNonEmptyString(turnID, triage.TurnID)
		triage.LoopAlert = &la
		st.Triage = triage
		st.HasUnread = true
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	s.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
		Module:       "kernel",
		EventKind:    "loop_radar",
		Title:        tx.SidebarLoopPausedTitle(),
		Detail:       alert.Reason,
		TargetTurnID: turnID,
		CreatedAtMs:  alert.DetectedAtMs,
	})
	go s.interruptLoopingTurn(sessionID)
}

func (s *Service) interruptLoopingTurn(sessionID string) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = s.interruptLiveProviderSession(ctx, sessionID)
}

func (s *Service) clearSessionLoopAlert(sessionID string) {
	if s == nil || s.store == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.Triage == nil || sess.Triage.LoopAlert == nil {
		return
	}
	if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		if st.Triage != nil && st.Triage.LoopAlert != nil {
			cp := agentproto.CloneSessionTriageState(st.Triage)
			cp.LoopAlert = nil
			st.Triage = cp
		}
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

func sessionAllowedRoots(sess agentproto.Session, proj agentproto.Project, stateDir string) []string {
	var roots []string
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
			roots = append(roots, resolved)
		}
		roots = append(roots, clean)
	}
	add(proj.RootPath)
	add(sess.WorktreePath)
	add(sess.TaskFolderRoot)
	add(stateDir)
	for _, repo := range proj.TrackedRepos {
		add(repo)
	}
	return roots
}

func resolvePathWithParentSymlinks(raw string) string {
	clean := filepath.Clean(raw)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return resolved
	}
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if dir != "" && dir != clean {
		if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil && resolvedDir != "" {
			return filepath.Join(resolvedDir, base)
		}
	}
	return clean
}

func pathWithinAnyRoot(path string, roots []string) bool {
	target := resolvePathWithParentSymlinks(path)
	for _, root := range roots {
		rel, err := filepath.Rel(root, target)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..") {
			return true
		}
	}
	return false
}
