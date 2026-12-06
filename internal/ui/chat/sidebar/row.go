package sidebar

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
	previews          *sidebarPreviewRequests
	rowRole           sidebarRowRole
	familyRootID      string
	drag              *sidebarDragFrame
	hideProjectMeta   bool
}

func (s *Controller) renderAgentSessionRow(c *ui.Context, spec agentSidebarSessionRowSpec) {
	t, p, m, tx := spec.t, spec.p, spec.m, spec.tx
	sess, active, keyPrefix := spec.sess, spec.active, spec.keyPrefix
	searchHighlighted, recentPosition, previews := spec.searchHighlighted, spec.recentPosition, spec.previews
	if previews != nil {
		previews.ensureFrame(s, c, t, p)
	}
	phoneRoot := s.h.UsesPhoneSessionRoot()
	glass := s.h.Material() == 0
	var surf kit.AgentSurfaceSpec
	var sideTones kit.AgentSidebarTones
	var statusColors kit.SidebarSessionColors
	if previews != nil && previews.frameReady {
		phoneRoot = previews.phoneRoot
		glass = previews.glass
		surf = previews.surf
		sideTones = previews.sideTones
		statusColors = previews.statusColors
	} else {
		surf = s.h.AgentSurfaces(t, p)
		sideTones = kit.AgentSidebarTextTones(t, p)
		statusColors = kit.SidebarSessionStatusColors(t.Dark)
	}
	density := s.activeRowDensity()
	if strings.HasPrefix(keyPrefix, "settled-sess-") {
		density = rowDensityCompactSettled
	}
	compact := density == rowDensityCompactSettled
	sessRowH := s.sidebarSessionRowHeightForDensity(c, m, density)
	monogramSize, monogramRadius := float32(14), float32(3.5)
	if phoneRoot {
		monogramSize = 16
		monogramRadius = 4.5
	}
	renameSource := s.search.RenamingSessionSource
	showRename := s.search.RenamingSessionID == sess.ID && (renameSource == "" && keyPrefix == "sess-" || renameSource == keyPrefix)
	if showRename {
		s.renderSidebarSessionRenameRow(c, m, tx, sess, keyPrefix, renameSource, sessRowH)
		return
	}

	title := s.h.SessionTitleText(sess.Title)
	sessRadius := float32(6)
	if phoneRoot {
		sessRadius = 12
		if compact {
			sessRadius = 10
		}
	}
	pendingCount := s.SessionPendingCount(sess)
	priority := sidebarPriority(sess, pendingCount)
	statusLabel, statusTip := "", ""
	statusTone := statusColors.Completed
	if sess.Triage != nil && sess.Triage.LoopAlert != nil && !sess.HasActiveWork() {
		loopTitle := tx.SidebarLoopObservedTitle()
		if sess.Triage.LoopAlert.PausedTurn {
			loopTitle = tx.SidebarLoopPausedTitle()
		}
		statusLabel = tx.SidebarStatusLoopAlert()
		statusTip = kit.FirstNonEmptyString(sess.Triage.LoopAlert.Reason, loopTitle)
		statusTone = statusColors.Pending
	} else {
		switch priority {
		case sidebarUnreadFailure:
			statusLabel = tx.SidebarUnreadFailure()
			statusTip = tx.AgentUnreadErrorBadgeTooltip()
			statusTone = statusColors.Failed
		case sidebarUnreadResult:
			statusTip = tx.AgentUnreadBadgeTooltip()
			if sess.Triage != nil {
				switch sess.Triage.Tier {
				case agentproto.TriageTierDecision:
					statusLabel = tx.SidebarStatusDecision()
					statusTone = statusColors.Pending
				case agentproto.TriageTierReview:
					statusLabel = tx.SidebarStatusReview()
				case agentproto.TriageTierFYI:
					statusLabel = tx.SidebarStatusFyi()
					statusTone = sideTones.Meta
				default:
					statusLabel = tx.SidebarUnreadResult()
				}
			} else {
				statusLabel = tx.SidebarUnreadResult()
			}
		}
	}
	proj, hasProj := s.h.FindProject(sess.ProjectID)
	projLabel := tx.AgentProjectFolder()
	if hasProj && strings.TrimSpace(proj.Name) != "" {
		projLabel = strings.TrimSpace(proj.Name)
	}
	projText := projLabel
	if hasProj {
		projText = kit.ProjectDisplayName(tx, proj)
	}
	sid := kit.AgentSessionServerID(sess)
	hostLabel := ""
	if sid != kit.LocalServerID {
		hostLabel = s.h.ServerLabel(sid)
	}
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	singleProjFiltered := hasProj && len(s.search.ProjectFilterIDs) == 1 && s.search.ProjectFilterIDs[proj.ID]
	stalledBackground := sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0
	stalledTurn := kit.SessionHasActiveTurnStall(sess)
	activelyRunning := !stalledBackground && !stalledTurn && sess.HasActiveWork()
	waitingBackground := stalledBackground
	turnRunning := activelyRunning || waitingBackground || stalledTurn
	s.scheduleSidebarRowTimer(c, previews, sess, activelyRunning, waitingBackground)

	titleLineH := max(float32(18), m.FontSize+5)
	metaLineH := max(float32(15), m.FontSize+2)
	pinH := min(kit.WorkspaceControlSize(c, 16), titleLineH)
	actionLabel := tx.AgentSettleSession()
	actionIcon := kit.AgentSettleCheckIcon
	if sess.SettledAt != nil {
		actionLabel = tx.AgentReopenSession()
		actionIcon = kit.AgentResetIcon
	}
	rc := &sidebarRowRenderCtx{
		t: t, p: p, m: m, tx: tx,
		surf: surf, sideTones: sideTones, statusColors: statusColors,
		sess: sess, proj: proj, previews: previews,
		keyPrefix: keyPrefix, title: title, projLabel: projLabel, projText: projText,
		hostLabel: hostLabel, statusLabel: statusLabel, statusTip: statusTip,
		actionLabel: actionLabel, actionIcon: actionIcon, statusTone: statusTone,
		sessRowH: sessRowH, sessRadius: sessRadius, monogramSize: monogramSize, monogramRadius: monogramRadius,
		titleLineH: titleLineH, metaLineH: metaLineH, pinW: pinH, pinH: pinH,
		reopenSize:   min(sessRowH, kit.WorkspaceControlSize(c, 20)),
		pendingCount: pendingCount, recentPosition: recentPosition,
		rowRole: spec.rowRole, density: density, familyRootID: spec.familyRootID, drag: spec.drag,
		flags: sidebarRowFlags{
			active: active, phoneRoot: phoneRoot,
			glass: glass, searchHighlighted: searchHighlighted, hasProj: hasProj,
			hideProjectMeta: spec.hideProjectMeta,
		},
		work: sidebarRowWorkFlags{
			singleProjFiltered: singleProjFiltered, activelyRunning: activelyRunning,
			waitingBackground: waitingBackground, turnRunning: turnRunning,
			hasPin: sess.PinnedAt != nil, hasFork: sess.Lineage.ForkedFromID != "",
		},
	}
	buildSessionRow := func(fgBacking ui.Color, suppressClick func() bool) (ui.Element, ui.Element) {
		return s.buildSidebarSessionRowElement(c, rc, fgBacking, suppressClick)
	}
	if s.h.UseTouchUI(c) {
		swipeSpec := kit.MobileSwipeRowSpec{
			RowKey:      keyPrefix + sess.ID,
			Sess:        sess,
			TurnRunning: turnRunning,
			SessRowH:    sessRowH,
			SessRadius:  sessRadius,
			ActionLabel: actionLabel,
			ActionIcon:  actionIcon,
		}
		if previews != nil && previews.swipeGate != 0 {
			swipeSpec.ScrollGateReady = true
			swipeSpec.ScrollGate = previews.swipeGate == 2
		}
		s.mobileSwipeRowWrap(c, t, p, tx, swipeSpec, func(_ ui.Element, fgBacking ui.Color, suppressClick func() bool) (ui.Element, ui.Element) {
			return buildSessionRow(fgBacking, suppressClick)
		})
		return
	}
	buildSessionRow(ui.Color{}, nil)
}

func (s *Controller) scheduleSidebarRowTimer(c *ui.Context, previews *sidebarPreviewRequests, sess agentproto.Session, activelyRunning, waitingBackground bool) {
	if c.WindowHidden() {
		return
	}
	schedule := func(d time.Duration) {
		if previews != nil && previews.swipeGate != 0 {
			previews.observeTimer(d)
			return
		}
		if !kit.MobileBackdropFrozen(c) {
			c.After(d)
		}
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
			schedule(time.Second)
		} else {
			rem := time.Minute - (elapsed % time.Minute)
			if rem < time.Second {
				rem = time.Second
			}
			schedule(rem)
		}
	} else if (waitingBackground && sess.BackgroundTaskStalledSinceMs > 0) || kit.SessionHasActiveTurnStall(sess) {
		schedule(time.Minute)
	}
}
