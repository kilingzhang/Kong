package main

import (
	"fmt"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/daemonctl"
	shellui "kong/internal/ui/shell"
)

// agentSessionCopyID returns the canonical Session ID copied from session context menus.
// When an upstream native thread ID is assigned, it matches `codex resume <id>`;
// before the first turn starts, it falls back to Kong's local session ID.
func agentSessionCopyID(sess agentproto.Session) string {
	if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
		return tid
	}
	return strings.TrimSpace(sess.ID)
}

func (a *app) captureDiagWindowsSummary() ([]shellui.DiagnosticWindowSummary, map[string]*chat.PaneView) {
	paneBySession := make(map[string]*chat.PaneView)
	var winSummaries []shellui.DiagnosticWindowSummary
	wl := a.layout
	if wl == nil {
		return winSummaries, paneBySession
	}
	for _, w := range wl.Windows {
		ws := shellui.DiagnosticWindowSummary{
			ID:             w.ID,
			Active:         w.ID == wl.ActiveWindowID,
			FocusedBlockID: w.FocusedBlockID,
			ZoomedBlockID:  w.ZoomedBlockID,
		}
		for _, l := range w.Layers {
			ls := shellui.DiagnosticLayerSummary{
				ID:        l.ID,
				Kind:      l.Kind,
				Minimized: l.Minimized,
				Bounds:    l.Bounds,
			}
			var leafIDs []string
			kit.CollectLeafBlockIDs(l.Layout, &leafIDs)
			for _, bid := range leafIDs {
				blk := wl.Blocks[bid]
				if blk == nil {
					continue
				}
				var threadID string
				if blk.SessionID != "" {
					if sess, ok := a.chatCtrl().AgentFindSession(blk.SessionID); ok {
						threadID = sess.ActiveNativeThreadID()
					}
				}
				ps := shellui.DiagnosticPaneSummary{
					BlockID:        blk.ID,
					Kind:           blk.Kind,
					SessionID:      blk.SessionID,
					ThreadID:       threadID,
					AgentSessionID: blk.AgentSessionID,
					ProjectID:      blk.ProjectID,
					HasFilePreview: blk.FilePath != "",
					TerminalID:     blk.TerminalID,
					Width:          blk.LastBounds.W,
					Height:         blk.LastBounds.H,
				}
				if pv := a.chatCtrl().State.Panes[blk.ID]; pv != nil {
					ps.ScrollY = pv.Scroll.Y
					ps.ScrollMaxY = pv.Scroll.MaxY
					ps.Scrolling = pv.Scroll.Scrolling()
					ps.PinnedBottom = pv.Creating.PinnedBottom
					if blk.SessionID != "" {
						paneBySession[blk.SessionID] = pv
					}
				}
				ls.Panes = append(ls.Panes, ps)
			}
			ws.Layers = append(ws.Layers, ls)
		}
		winSummaries = append(winSummaries, ws)
	}
	return winSummaries, paneBySession
}

func (a *app) appendDiagSessionSummary(list *[]shellui.DiagnosticSessionSummary, s agentproto.Session, archived bool, home string, projRoots []shellui.ProjectRedaction) {
	sum := shellui.DiagnosticSessionSummary{
		SessionID:       s.ID,
		ThreadID:        s.ActiveNativeThreadID(),
		CopyID:          agentSessionCopyID(s),
		ProjectID:       s.ProjectID,
		Engine:          s.EffectiveEngine(),
		Role:            s.Lineage.Role,
		Model:           s.UserSelection.Model,
		ReasoningEffort: s.UserSelection.Effort,
		SandboxMode:     s.RuntimeMode,
		Status:          s.Status,
		CreatedAt:       s.CreatedAt,
		UpdatedAt:       s.UpdatedAt,
		Pinned:          s.PinnedAt != nil,
		Settled:         s.SettledAt != nil,
		Archived:        archived || s.ArchivedAt != nil,
		LastError:       shellui.RedactDiagnosticPaths(s.LastError, home, projRoots),
	}
	if sv := a.chatCtrl().State.Sessions[s.ID]; sv != nil {
		sum.Hydrated = sv.Hydration.Hydrated
		sum.Truncated = sv.Truncated
		sum.Interrupted = sv.Interrupted
		sum.ItemCount = len(sv.Items)
		sum.PendingRequests = len(sv.PendingRequests)
		sum.WarningCount = len(sv.Warnings)
		if sum.LastError == "" && sv.TurnError != "" {
			sum.LastError = shellui.RedactDiagnosticPaths(sv.TurnError, home, projRoots)
		}
		if sv.Hydration.RetryNotice != "" {
			sum.RetryNotice = shellui.RedactDiagnosticPaths(sv.Hydration.RetryNotice, home, projRoots)
		}
		if len(sv.Items) > 0 {
			sum.ItemKindCounts = chat.DiagAgentItemKinds(sv.Items)
			if last := sv.Items[len(sv.Items)-1]; last != nil {
				sum.LastItemKind = last.Kind
				sum.LastItemStatus = last.Status
			}
			sum.ActiveTurnID = sv.ActiveTurnID
			sum.LatestTurnID = sv.LatestTurnID
			turnIDs := chat.DiagAgentTurnIDs(sv.Items)
			sum.TurnCount = len(turnIDs)
			for _, it := range sv.Items {
				if it == nil || it.Kind != "assistant" || it.Phase == "commentary" {
					continue
				}
				sum.AnswerCount++
				if strings.TrimSpace(it.Text) == "" {
					sum.EmptyAnswer++
				}
			}
			tailStart := max(0, len(sv.Items)-12)
			tail := make([]string, 0, len(sv.Items)-tailStart)
			for _, it := range sv.Items[tailStart:] {
				if it != nil {
					tail = append(tail, fmt.Sprintf("%s/%s", it.Kind, it.Status))
				}
			}
			sum.ItemTail = strings.Join(tail, " ")
			if len(turnIDs) > 8 {
				turnIDs = turnIDs[len(turnIDs)-8:]
			}
			for _, id := range turnIDs {
				count, kinds, hasAnswer, answerLen, emptyAnswers, lastKind, _ := chat.DiagAgentTurnStats(sv.Items, id)
				ts := shellui.DiagnosticTurnSummary{
					TurnID:         id,
					Items:          count,
					ItemKindCounts: kinds,
					HasAnswer:      hasAnswer,
					EmptyAnswers:   emptyAnswers,
					LastItemKind:   lastKind,
					DurationMs:     sv.Disclosures.TurnDurationMs[id],
				}
				if hasAnswer {
					ts.AnswerLen = answerLen
				}
				sum.Turns = append(sum.Turns, ts)
			}
		}
	}
	*list = append(*list, sum)
}

func (a *app) captureDiagnosticSnapshot() shellui.DiagnosticAppSnapshot {
	home, _ := os.UserHomeDir()
	cfg, _ := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.Cfg.StateDir})
	stateDir := cfg.StateDir
	if stateDir == "" {
		stateDir = a.shell().DiagnosticsStateDir()
	}
	slot := a.subsystems.launchOpts.Slot
	if slot == "" {
		slot = "factory"
	}
	matName := "glass"
	if a.material == 1 {
		matName = "classic"
	}

	var projRoots []shellui.ProjectRedaction
	for _, p := range a.chatCtrl().State.Index.Projects {
		if rp := strings.TrimSpace(p.RootPath); rp != "" {
			projRoots = append(projRoots, shellui.ProjectRedaction{ID: p.ID, RootPath: filepath.Clean(rp)})
		}
	}
	slices.SortFunc(projRoots, func(a, b shellui.ProjectRedaction) int {
		return len(b.RootPath) - len(a.RootPath)
	})

	prefsCopy := a.prefs
	prefsCopy.Terminal.CustomShell = shellui.RedactDiagnosticPaths(prefsCopy.Terminal.CustomShell, home, projRoots)
	prefsCopy.Integrations.CodexBinaryPath = shellui.RedactDiagnosticPaths(prefsCopy.Integrations.CodexBinaryPath, home, projRoots)
	prefsCopy.Server.ClientLabel = shellui.RedactDiagnosticPaths(prefsCopy.Server.ClientLabel, home, projRoots)
	if prefsCopy.Composer.LastProjectID != "" {
		prefsCopy.Composer.LastProjectID = shellui.RedactUserPaths(prefsCopy.Composer.LastProjectID, home)
	}
	if len(prefsCopy.Composer.Projects) > 0 {
		cleanMap := make(map[string]prefs.ComposerProjectSelection, len(prefsCopy.Composer.Projects))
		for k, v := range prefsCopy.Composer.Projects {
			cleanMap[shellui.RedactUserPaths(k, home)] = v
		}
		prefsCopy.Composer.Projects = cleanMap
	}
	if len(prefsCopy.Themes.Custom) > 0 {
		prefsCopy.Themes.Custom = slices.Clone(prefsCopy.Themes.Custom)
	}

	winSummaries, _ := a.captureDiagWindowsSummary()
	var sessSummaries []shellui.DiagnosticSessionSummary
	for _, s := range a.chatCtrl().State.Index.Sessions {
		a.appendDiagSessionSummary(&sessSummaries, s, false, home, projRoots)
	}
	for _, s := range a.chatCtrl().State.Index.ArchivedSessions {
		a.appendDiagSessionSummary(&sessSummaries, s, true, home, projRoots)
	}

	crashDir := a.shell().Diag.CrashDir
	if crashDir == "" && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}

	return shellui.DiagnosticAppSnapshot{
		CapturedAt:    time.Now().UTC(),
		AppVersion:    a.shell().AppVersion(),
		CoreBuildID:   CoreBuildID,
		Slot:          slot,
		Fallback:      a.subsystems.launchOpts.BootFallbackReason,
		UpgradedFrom:  a.subsystems.launchOpts.UpgradedFromSlot,
		StateDir:      stateDir,
		ServerLogPath: cfg.LogPath(),
		CrashDir:      crashDir,
		ProjectRoots:  projRoots,
		Prefs:         prefsCopy,
		Appearance: map[string]any{
			"material":         matName,
			"scheme":           a.prefs.Interface.Scheme,
			"applied_vibrancy": string(a.winLifecycle.appliedVibrancy),
			"tint":             a.prefs.Interface.Tint,
			"glass_panes":      a.prefs.Interface.GlassPanes,
			"light_theme_id":   a.prefs.Themes.LightID,
			"dark_theme_id":    a.prefs.Themes.DarkID,
			"density":          a.density,
			"motion":           a.motion,
			"ui_scale":         a.prefs.Interface.UIScale,
			"font_family":      a.prefs.Interface.FontFamily,
			"mono_font_family": a.prefs.Interface.MonoFontFamily,
			"font_size":        a.prefs.Interface.FontSize,
			"line_height":      a.prefs.Interface.LineHeight,
			"content_width":    a.prefs.Interface.ContentMaxWidth,
			"sidebar_width":    a.sidebarWidth,
			"collapsed":        a.collapsed,
			"fullscreen":       a.winLifecycle.fullScreen,
			"minimized":        a.winLifecycle.windowMinimized,
		},
		Server: map[string]any{
			"connected":    a.server.Connected,
			"connecting":   a.server.Connecting,
			"running":      a.server.Status.Running,
			"version":      a.server.Status.Version,
			"api_revision": a.server.Status.APIRevision,
			"pid":          a.server.Status.PID,
			"adopted":      a.server.ConnLife.Adopted,
			"resumed":      a.server.ConnLife.Resumed,
			"endpoint":     shellui.RedactUserPaths(cfg.Endpoint, home),
			"last_error":   shellui.RedactUserPaths(a.server.LastErr, home),
		},
		Workspace: winSummaries,
		Sessions:  sessSummaries,
	}
}
