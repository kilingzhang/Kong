//go:build !ios && !android

package antigravity

import (
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"maps"
	"os"
	"strings"
	"time"
)

func (d *Driver) ExtendDetachedTools(sessionID string, now time.Time, dur time.Duration) bool {
	if d == nil {
		return false
	}
	extended := false
	d.agy.rt.mu.Lock()
	for _, byTool := range d.agy.rt.detachedTools {
		for _, ref := range byTool {
			if ref != nil && !ref.isDaemon && ref.sessionID == sessionID {
				ref.extendedUntil = now.Add(dur)
				ref.lastOutputAt = now
				ref.stalledSinceMs = 0
				ref.stallState = nil
				extended = true
			}
		}
	}
	d.agy.rt.mu.Unlock()
	return extended
}

func (d *Driver) antigravityActiveTurnForSession(sessionID string) *agyActiveTurnState {
	if d == nil {
		return nil
	}
	d.agy.rt.mu.Lock()
	defer d.agy.rt.mu.Unlock()
	for _, ts := range d.agy.rt.activeTurns {
		if ts != nil && ts.sessionID == sessionID {
			return ts
		}
	}
	return nil
}

func (d *Driver) ProbeActiveTurnActivity(
	sessionID string,
	cachedPaths map[string]string,
	cachedStats map[string]agentsvc.TurnStallTaskLogStat,
	cachedChildren map[string]int64,
	now time.Time,
) agentsvc.TurnStallProbeResult {
	ts := d.antigravityActiveTurnForSession(sessionID)
	if ts == nil {
		return agentsvc.TurnStallProbeResult{}
	}
	var openCmdIDs []string
	var childThreadIDs []string
	ts.mu.Lock()
	hasOpenNonDaemon := ts.hasOpenForegroundToolsLocked()
	dbPath := ts.dbPath
	preStepIdx := ts.preStepIdx
	activeCmd := ""
	for _, it := range ts.items {
		if it.Status != "running" && it.Status != "inProgress" && it.Status != "pending" && it.Status != agentproto.SubagentStatusWaiting {
			continue
		}
		if ts.toolIsDaemonByID[it.ID] {
			continue
		}
		if it.Kind == "command" {
			hasOpenNonDaemon = true
			openCmdIDs = append(openCmdIDs, it.ID)
			if cmd := strings.TrimSpace(agentsvc.FirstNonEmptyString(it.Command, it.Text)); cmd != "" {
				activeCmd = cmd
			}
		} else if it.Kind == "subagent" && hasAntigravityAsyncChildThreads(it) {
			hasOpenNonDaemon = true
			for _, sub := range it.Subagents {
				if cid := strings.TrimSpace(sub.ThreadID); cid != "" {
					childThreadIDs = append(childThreadIDs, cid)
				}
			}
		}
	}
	ts.mu.Unlock()

	res := agentsvc.TurnStallProbeResult{
		IsAntigravity:         true,
		HasOpenNonDaemonTools: hasOpenNonDaemon,
		ActiveCommand:         activeCmd,
		LogPaths:              maps.Clone(cachedPaths),
		LogStats:              make(map[string]agentsvc.TurnStallTaskLogStat, len(openCmdIDs)),
		ChildSteps:            make(map[string]int64, len(childThreadIDs)),
	}
	if res.LogPaths == nil && len(openCmdIDs) > 0 {
		res.LogPaths = make(map[string]string, len(openCmdIDs))
	}
	if len(openCmdIDs) > 0 && dbPath != "" {
		needLookup := false
		for _, id := range openCmdIDs {
			if res.LogPaths[id] == "" {
				needLookup = true
				break
			}
		}
		if needLookup {
			if logs, err := inspectAntigravityBackgroundTaskLogsFn(dbPath, preStepIdx); err == nil {
				for _, id := range openCmdIDs {
					if p := strings.TrimSpace(logs[id]); p != "" {
						res.LogPaths[id] = p
					}
				}
			}
		}
	}

	for _, id := range openCmdIDs {
		p := res.LogPaths[id]
		if p == "" {
			continue
		}
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		cur := agentsvc.TurnStallTaskLogStat{Size: fi.Size(), ModTimeNano: fi.ModTime().UnixNano()}
		res.LogStats[id] = cur
		if prev, seen := cachedStats[id]; seen {
			if cur.Size != prev.Size || cur.ModTimeNano != prev.ModTimeNano {
				res.Grew = true
			}
		} else if mod := fi.ModTime(); !mod.IsZero() && !mod.After(now) {
			if res.InitialModTime.IsZero() || mod.After(res.InitialModTime) {
				res.InitialModTime = mod
			}
		}
	}

	if dbPath != "" {
		for _, cid := range childThreadIDs {
			childDB := antigravitySiblingDBPath(dbPath, cid)
			if childDB == "" {
				continue
			}
			st := inspectAntigravityConversationStateFn(childDB, -1)
			if !st.Known {
				continue
			}
			res.ChildSteps[cid] = st.MaxStepIdx
			if prevStep, seen := cachedChildren[cid]; seen && st.MaxStepIdx > prevStep {
				res.Grew = true
			}
		}
	}
	return res
}

// promptSilenceLimit is how long a prompt may be silent before it is stopped,
// 0 for no limit.
func (d *Driver) promptSilenceLimit(sessionID string) time.Duration {
	if d.svc.NeverTimesOut(sessionID) {
		return 0
	}
	return agyPromptInactivityTimeout
}

// detachedRunLimit limits the whole run of a background command or subagent, 0
// for no limit.
func (d *Driver) detachedRunLimit(sessionID string) time.Duration {
	if d.svc.NeverTimesOut(sessionID) {
		return 0
	}
	return agyDetachedCommandMaxDuration
}

// detachedStallPolicy says when silent background work is warned about and
// when it is stopped, 0 for never.
func (d *Driver) detachedStallPolicy(sessionID string, act resourcediag.SessionActivity, actOK bool) (warnAfter, stallTimeout time.Duration, kind string) {
	warnAfter, stallTimeout, kind = agyDetachedStallPolicyFn(act, actOK)
	if d.svc.NeverTimesOut(sessionID) {
		stallTimeout = 0
	}
	return warnAfter, stallTimeout, kind
}

func (d *Driver) TimeoutActiveTurn(sessionID, turnID, kind, reason string) bool {
	ts := d.antigravityActiveTurnForSession(sessionID)
	if ts == nil {
		return false
	}
	if d.svc != nil {
		d.svc.SetStallTimeoutReason(sessionID, agentsvc.FirstNonEmptyString(ts.turnID, turnID), kind, reason)
	}
	ts.inactivityTimedOut.Store(true)
	if ts.client != nil && ts.threadID != "" {
		_ = ts.client.SessionCancel(ts.threadID)
	}
	if ts.cancelPrompt != nil {
		ts.cancelPrompt()
	}
	return true
}
