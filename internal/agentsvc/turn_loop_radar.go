//go:build !ios && !android

package agentsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/locales"
)

const (
	loopRepeatFileFailToolsMin = 2
	loopScopeDriftLimit        = 2
)

type loopGuardThresholds struct {
	mode         string
	repeatCount  int
	cmdTotal     int
	fileWithFail int
	filePure     int
}

func loopGuardThresholdsFor(cfg kongproto.LoopGuardConfig) loopGuardThresholds {
	cfg = kongproto.NormalizeLoopGuardConfig(cfg)
	n := cfg.RepeatCount
	return loopGuardThresholds{
		mode:         cfg.Mode,
		repeatCount:  n,
		cmdTotal:     max(2, n),
		fileWithFail: max(2, n),
		filePure:     max(2, n) + 2,
	}
}

type loopRadarTriggerRecord struct {
	turnID string
	alert  agentproto.SessionLoopAlert
}

type trackedTurnLoop struct {
	turnID          string
	seenItemIDs     map[string]bool
	totalCmdFails   map[string]int
	failedTools     int
	fileEditCounts  map[string]int
	lastEditedFile  string
	consecSameFile  int
	outOfScopePaths map[string]struct{}
	triggered       bool
	activeAlert     *agentproto.SessionLoopAlert
}

type turnLoopRadar struct {
	mu        sync.Mutex
	svc       *Service
	turns     map[string]*trackedTurnLoop
	triggered map[string]loopRadarTriggerRecord
	settings  atomic.Pointer[loopGuardThresholds]
}

func newTurnLoopRadar(svc *Service) *turnLoopRadar {
	r := &turnLoopRadar{
		svc:       svc,
		turns:     make(map[string]*trackedTurnLoop),
		triggered: make(map[string]loopRadarTriggerRecord),
	}
	r.configure(kongproto.LoopGuardConfig{})
	return r
}

func (r *turnLoopRadar) configure(cfg kongproto.LoopGuardConfig) {
	if r == nil {
		return
	}
	th := loopGuardThresholdsFor(cfg)
	r.settings.Store(&th)
}

func (r *turnLoopRadar) currentThresholds() loopGuardThresholds {
	if r != nil {
		if th := r.settings.Load(); th != nil {
			return *th
		}
	}
	return loopGuardThresholdsFor(kongproto.LoopGuardConfig{})
}

func (r *turnLoopRadar) config() kongproto.LoopGuardConfig {
	th := r.currentThresholds()
	return kongproto.NormalizeLoopGuardConfig(kongproto.LoopGuardConfig{
		Mode:        th.mode,
		RepeatCount: th.repeatCount,
	})
}

func (r *turnLoopRadar) currentTime() time.Time {
	if r != nil && r.svc != nil && r.svc.now != nil {
		return r.svc.now()
	}
	return time.Now()
}

func newTrackedTurnLoop(turnID string) *trackedTurnLoop {
	return &trackedTurnLoop{
		turnID:          turnID,
		seenItemIDs:     make(map[string]bool),
		totalCmdFails:   make(map[string]int),
		fileEditCounts:  make(map[string]int),
		outOfScopePaths: make(map[string]struct{}),
	}
}

func (r *turnLoopRadar) noteTurnStarted(sessionID, turnID string) {
	if r == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	r.mu.Lock()
	r.turns[sessionID] = newTrackedTurnLoop(turnID)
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
		status := strings.ToLower(strings.TrimSpace(item.Status))
		failed := status == "failed" || (item.ExitCode != nil && *item.ExitCode != 0)
		succeeded := !failed && (status == "" || status == "completed") && (item.ExitCode == nil || *item.ExitCode == 0)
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
		cur = newTrackedTurnLoop(turnID)
		r.turns[sessionID] = cur
	}
	if cur.turnID == "" && turnID != "" {
		cur.turnID = turnID
	}
	return cur
}

func (r *turnLoopRadar) claimStepLocked(cur *trackedTurnLoop, itemID string, allowAfterTrigger bool) bool {
	if cur.triggered && !allowAfterTrigger {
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
	if !r.claimStepLocked(cur, itemID, false) {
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
	var (
		triggeredAlert *agentproto.SessionLoopAlert
		clearedAlert   bool
	)
	r.mu.Lock()
	cur := r.ensureTrackerLocked(sessionID, turnID)
	if !r.claimStepLocked(cur, itemID, succeeded) {
		r.mu.Unlock()
		return
	}
	if failed {
		if !isLoopReadOnlyCommand(cmd) {
			cur.failedTools++
			cur.totalCmdFails[cmd]++
			total := cur.totalCmdFails[cmd]
			th := r.currentThresholds()
			if total >= th.cmdTotal {
				alert := r.buildLoopAlert(agentproto.LoopAlertRepeatCommandFail, total, cmd)
				cur.triggered = true
				al := alert
				cur.activeAlert = &al
				r.triggered[sessionID] = loopRadarTriggerRecord{turnID: cur.turnID, alert: alert}
				triggeredAlert = &alert
			}
		}
	} else if succeeded {
		if prev := cur.totalCmdFails[cmd]; prev > 0 {
			delete(cur.totalCmdFails, cmd)
			cur.failedTools = max(0, cur.failedTools-prev)
		}
		if segs, ok := splitAndChainSegments(unwrapLoopShellWrapper(cmd)); ok {
			passedKeys := make(map[string]bool, len(segs))
			for _, seg := range segs {
				if key := canonicalCommandSegmentKey(seg); key != "" {
					passedKeys[key] = true
				}
			}
			if len(passedKeys) > 0 {
				for failCmd, prev := range cur.totalCmdFails {
					if key := canonicalCommandSegmentKey(failCmd); key != "" && passedKeys[key] {
						delete(cur.totalCmdFails, failCmd)
						cur.failedTools = max(0, cur.failedTools-prev)
					}
				}
			}
		}
		if isLoopVerificationCommand(cmd) {
			clear(cur.fileEditCounts)
			cur.lastEditedFile = ""
			cur.consecSameFile = 0
			if len(cur.totalCmdFails) == 0 {
				cur.failedTools = 0
			}
		}
		if cur.triggered && cur.activeAlert != nil {
			recovered := false
			switch cur.activeAlert.Kind {
			case agentproto.LoopAlertRepeatFileEdit:
				recovered = isLoopVerificationCommand(cmd) && len(cur.totalCmdFails) == 0
			case agentproto.LoopAlertRepeatCommandFail:
				recovered = len(cur.totalCmdFails) == 0
			}
			if recovered {
				cur.triggered = false
				cur.activeAlert = nil
				delete(r.triggered, sessionID)
				clearedAlert = true
			}
		}
	}
	r.mu.Unlock()
	if triggeredAlert != nil {
		r.dispatchLoopTrigger(sessionID, turnID, *triggeredAlert)
	} else if clearedAlert && r.svc != nil {
		r.svc.clearSessionLoopAlert(sessionID)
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
	if !r.claimStepLocked(cur, itemID, false) {
		r.mu.Unlock()
		return
	}
	seenInItem := make(map[string]bool, len(changes))
	for _, ch := range changes {
		p := strings.TrimSpace(ch.Path)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if seenInItem[clean] {
			continue
		}
		seenInItem[clean] = true
		if len(allowedRoots) > 0 && filepath.IsAbs(clean) && !pathWithinAnyRoot(clean, allowedRoots) {
			canonical := resolvePathWithParentSymlinks(clean)
			if _, counted := cur.outOfScopePaths[canonical]; !counted {
				cur.outOfScopePaths[canonical] = struct{}{}
			}
			if len(cur.outOfScopePaths) >= loopScopeDriftLimit {
				alert := r.buildLoopAlert(agentproto.LoopAlertScopeDrift, len(cur.outOfScopePaths), clean)
				cur.triggered = true
				al := alert
				cur.activeAlert = &al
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
		th := r.currentThresholds()
		if (editCount >= th.fileWithFail && cur.failedTools >= loopRepeatFileFailToolsMin) ||
			cur.consecSameFile >= th.filePure {
			cnt := max(editCount, cur.consecSameFile)
			alert := r.buildLoopAlert(agentproto.LoopAlertRepeatFileEdit, cnt, filepath.Base(clean))
			cur.triggered = true
			al := alert
			cur.activeAlert = &al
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
		PausedTurn:   r.currentThresholds().mode == kongproto.LoopGuardModeBlock,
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
		triage.Summary = alert.Reason
		triage.UpdatedAtMs = alert.DetectedAtMs
		triage.TurnID = firstNonEmptyString(turnID, triage.TurnID)
		triage.LoopAlert = &la
		st.Triage = triage
		st.HasUnread = true
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	title := tx.SidebarLoopObservedTitle()
	if alert.PausedTurn {
		title = tx.SidebarLoopPausedTitle()
	}
	s.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{
		Module:       "kernel",
		EventKind:    "loop_radar",
		Title:        title,
		Detail:       alert.Reason,
		TargetTurnID: turnID,
		CreatedAtMs:  alert.DetectedAtMs,
	})
	if alert.PausedTurn {
		go s.interruptLoopingTurn(sessionID)
	}
}

func (s *Service) ConfigureLoopGuard(cfg kongproto.LoopGuardConfig) {
	if s == nil {
		return
	}
	s.sched.loopRadar.configure(cfg)
}

func (s *Service) LoopGuard() kongproto.LoopGuardConfig {
	if s == nil || s.sched.loopRadar == nil {
		return kongproto.NormalizeLoopGuardConfig(kongproto.LoopGuardConfig{})
	}
	return s.sched.loopRadar.config()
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
			reason := st.Triage.LoopAlert.Reason
			cp := agentproto.CloneSessionTriageState(st.Triage)
			cp.LoopAlert = nil
			if reason != "" && cp.Summary == reason {
				cp.Summary = ""
			}
			st.Triage = cp
			if st.HasActiveWork() {
				st.HasUnread = false
			}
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
	// Verification scripts and downloaded attachments commonly live in the
	// system temporary directories. They are scratch space, not workspace drift.
	add(os.TempDir())
	add("/tmp")
	add("/private/tmp")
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
