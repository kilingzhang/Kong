package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

type agentSidebarSessionRowSpec struct {
	t                 *ui.Theme
	p                 kit.Palette
	m                 kit.UIMetrics
	tx                locales.Messages
	sess              agentproto.Session
	active            bool
	keyPrefix         string
	searchHighlighted bool
	recentPosition    int
	previews          *agentSidebarPreviewRequests
}

func (a *app) renderAgentSessionRow(c *ui.Context, spec agentSidebarSessionRowSpec) {
	t, p, m, tx := spec.t, spec.p, spec.m, spec.tx
	sess, active, keyPrefix := spec.sess, spec.active, spec.keyPrefix
	searchHighlighted, recentPosition, previews := spec.searchHighlighted, spec.recentPosition, spec.previews
	phoneRoot := a.usesPhoneSessionRoot()
	sessRowH, monogramSize, monogramRadius := agentSessionCardHeight(m), float32(14), float32(3.5)
	if phoneRoot {
		sessRowH = max(58, m.FontSize*2+28)
		monogramSize = 16
		monogramRadius = 4.5
	}
	compact := keyPrefix == "settled-sess-"
	if compact {
		sessRowH, monogramSize, monogramRadius = agentSettledRowHeight(c, m), 14, 3.5
		if phoneRoot {
			sessRowH = max(48, sessRowH)
			monogramSize = 16
			monogramRadius = 4.5
		}
	}
	renameSource := a.agent.sidebarSearch.renamingSessionSource
	showRename := a.agent.sidebarSearch.renamingSessionID == sess.ID && (renameSource == "" && keyPrefix == "sess-" || renameSource == keyPrefix)
	if showRename {
		a.renderSidebarSessionRenameRow(c, m, tx, sess, keyPrefix, renameSource, sessRowH)
		return
	}

	title := agentSessionTitleText(sess.Title)
	glass := a.material == 0
	sessRadius := float32(6)
	if phoneRoot {
		sessRadius = 12
		if compact {
			sessRadius = 10
		}
	}
	sideTones := a.agentSidebarTextTones(t, p)
	statusColors := sidebarSessionStatusColors(t.Dark)
	pendingCount := a.sidebarSessionPendingCount(sess)
	priority := sidebarPriority(sess, pendingCount)
	statusLabel, statusTip := "", ""
	statusTone := statusColors.completed
	switch priority {
	case sidebarUnreadFailure:
		statusLabel = tx.SidebarUnreadFailure()
		statusTip = tx.AgentUnreadErrorBadgeTooltip()
		statusTone = statusColors.failed
	case sidebarUnreadResult:
		statusLabel = tx.SidebarUnreadResult()
		statusTip = tx.AgentUnreadBadgeTooltip()
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	projLabel := tx.AgentProjectFolder()
	if hasProj && strings.TrimSpace(proj.Name) != "" {
		projLabel = strings.TrimSpace(proj.Name)
	}
	projText := projLabel
	if hasProj {
		projText = a.projectDisplayName(tx, proj)
	}
	sid := agentSessionServerID(sess)
	hostLabel := ""
	if sid != localServerID {
		hostLabel = a.serverLabel(sid)
	}
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	singleProjFiltered := hasProj && len(a.agent.sidebarSearch.projectFilterIDs) == 1 && a.agent.sidebarSearch.projectFilterIDs[proj.ID]
	stalledBackground := sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0
	stalledTurn := sessionHasActiveTurnStall(sess)
	activelyRunning := !stalledBackground && !stalledTurn && sess.HasActiveWork()
	waitingBackground := stalledBackground
	turnRunning := activelyRunning || waitingBackground || stalledTurn
	a.scheduleSidebarRowTimer(c, sess, activelyRunning, waitingBackground)

	titleLineH := max(float32(18), m.FontSize+5)
	metaLineH := max(float32(15), m.FontSize+2)
	pinH := min(kit.WorkspaceControlSize(c, 16), titleLineH)
	actionLabel := tx.AgentSettleSession()
	actionIcon := agentSettleCheckIcon
	if sess.SettledAt != nil {
		actionLabel = tx.AgentReopenSession()
		actionIcon = kit.AgentResetIcon
	}
	rc := &sidebarRowRenderCtx{
		t: t, p: p, m: m, tx: tx,
		surf: a.agentSurfaces(t, p), sideTones: sideTones, statusColors: statusColors,
		sess: sess, proj: proj, previews: previews,
		keyPrefix: keyPrefix, title: title, projLabel: projLabel, projText: projText,
		hostLabel: hostLabel, statusLabel: statusLabel, statusTip: statusTip,
		actionLabel: actionLabel, actionIcon: actionIcon, statusTone: statusTone,
		sessRowH: sessRowH, sessRadius: sessRadius, monogramSize: monogramSize, monogramRadius: monogramRadius,
		titleLineH: titleLineH, metaLineH: metaLineH, pinW: pinH, pinH: pinH,
		reopenSize:   min(sessRowH, kit.WorkspaceControlSize(c, 20)),
		pendingCount: pendingCount, recentPosition: recentPosition,
		flags: sidebarRowFlags{
			active: active, phoneRoot: phoneRoot, compact: compact,
			glass: glass, searchHighlighted: searchHighlighted, hasProj: hasProj,
		},
		work: sidebarRowWorkFlags{
			singleProjFiltered: singleProjFiltered, activelyRunning: activelyRunning,
			waitingBackground: waitingBackground, turnRunning: turnRunning,
			hasPin: sess.PinnedAt != nil, hasFork: sess.Lineage.ForkedFromID != "",
		},
	}
	buildSessionRow := func(fgBacking ui.Color, suppressClick func() bool) ui.Element {
		return a.buildSidebarSessionRowElement(c, rc, fgBacking, suppressClick)
	}
	if a.useTouchUI(c) {
		a.mobileSwipeRowWrap(c, t, p, tx, mobileSwipeRowSpec{
			rowKey:      keyPrefix + sess.ID,
			sess:        sess,
			turnRunning: turnRunning,
			sessRowH:    sessRowH,
			sessRadius:  sessRadius,
			actionLabel: actionLabel,
			actionIcon:  actionIcon,
		}, func(_ ui.Element, fgBacking ui.Color, suppressClick func() bool) ui.Element {
			return buildSessionRow(fgBacking, suppressClick)
		})
		return
	}
	buildSessionRow(ui.Color{}, nil)
}

func (a *app) scheduleSidebarRowTimer(c *ui.Context, sess agentproto.Session, activelyRunning, waitingBackground bool) {
	if c.WindowHidden() {
		return
	}
	if activelyRunning {
		startMs := max(sess.UpdatedAt, sess.CreatedAt)
		if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			startMs = *sess.TurnStartedAt
		}
		var elapsed time.Duration
		if startMs > 0 {
			elapsed = max(0, c.Now().Sub(time.UnixMilli(startMs)))
		}
		if elapsed < time.Minute {
			c.After(time.Second)
		} else {
			rem := time.Minute - (elapsed % time.Minute)
			if rem < time.Second {
				rem = time.Second
			}
			c.After(rem)
		}
	} else if (waitingBackground && sess.BackgroundTaskStalledSinceMs > 0) || sessionHasActiveTurnStall(sess) {
		c.After(time.Minute)
	}
}

func sessionHasActiveTurnStall(sess agentproto.Session) bool {
	return !(sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) &&
		sess.HasActiveWork() &&
		sess.TurnStall != nil &&
		sess.TurnStall.SinceMs > 0
}
