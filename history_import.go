package main

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

// historyImportResultTTL keeps a finished import's result visible long enough
// to read, then lets the page fall back to its normal explanation.
const historyImportResultTTL = 6 * time.Second

// historyImportState is the Sessions > Import History panel's draft selection.
// It stays in memory: the panel is an action surface, not a preference.
type historyImportState struct {
	agent     string
	projectID string
	pending   bool
	imported  int
	completed bool
	doneUntil time.Time
	errText   string

	loading         bool
	loaded          bool
	loadedAgent     string
	loadedProjectID string
	loadedGen       uint64
	loadSeq         uint64
	loadErr         string
	candidates      []agentsvc.ExternalThreadCandidate
	selected        map[string]bool
	query           string
}

type historyImportAgent struct {
	id    string
	label func(locales.Messages) string
}

// historyImportAgents lists the sources the importer can read. Adding an agent
// here also requires matching branches in historyImportLoadFor and historyImportRunFor.
var historyImportAgents = []historyImportAgent{
	{id: "codex", label: func(tx locales.Messages) string { return tx.HistoryImportAgentCodex() }},
	{id: "claude", label: func(tx locales.Messages) string { return tx.HistoryImportAgentClaude() }},
	{id: "antigravity", label: func(tx locales.Messages) string { return tx.HistoryImportAgentAntigravity() }},
}

func historyImportAgentOptions(tx locales.Messages) []selectOption {
	opts := make([]selectOption, 0, len(historyImportAgents))
	for _, agent := range historyImportAgents {
		opts = append(opts, selectOption{Value: agent.id, Label: agent.label(tx)})
	}
	return opts
}

func historyImportAgentLabel(tx locales.Messages, agentID string) string {
	for _, agent := range historyImportAgents {
		if agent.id == agentID {
			return agent.label(tx)
		}
	}
	return agentID
}

func (a *app) historyImportStateFor(serverID string) *historyImportState {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return &a.historyImport
	}
	if r := a.remoteDeviceSettings(sid); r != nil {
		return &r.historyImport
	}
	return &a.historyImport
}

// historyImportSection renders the import panel on the Sessions -> Import History subpage.
func (a *app) historyImportSection(c *ui.Context, p uiPalette, card ui.Color, firstArg ...bool) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	st := a.historyImportStateFor(target)
	a.historyImportEnsureSelectionFor(target)
	if st.selected == nil {
		st.selected = map[string]bool{}
	}

	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	settingsHeading(c, p, tx.HistoryImportHeading(), first)
	ready := a.historyImportReady(st.projectID)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.HistoryImportAgentTitle(), tx.HistoryImportAgentDesc(), func() {
			sel := settingsSelect(c, &st.agent, historyImportAgentOptions(tx))
			sel.Disabled(st.pending)
			sel.OnChange(func() { a.historyImportSelectionChangedFor(target) })
		})
		settingsRule(c, p)
		projectOptions := a.historyImportProjectOptions(tx)
		settingsRow(c, p, tx.HistoryImportProjectTitle(), tx.HistoryImportProjectDesc(), func() {
			if len(projectOptions) == 0 {
				settingsUnavailable(c, tx.HistoryImportNoProject())
				return
			}
			sel := settingsSelect(c, &st.projectID, projectOptions)
			sel.Disabled(st.pending)
			sel.OnChange(func() { a.historyImportSelectionChangedFor(target) })
		})
	})

	if st.projectID != "" && ready {
		sid, _ := splitServerEntityID(st.projectID)
		gen := a.serverGenFor(sid)
		if !st.loading && !st.pending &&
			(!st.loaded || st.loadedAgent != st.agent || st.loadedProjectID != st.projectID || st.loadedGen != gen) {
			a.historyImportLoadFor(target)
		}
	}

	settingsHeading(c, p, tx.HistoryImportSessionsHeading(), false)
	if st.projectID == "" || !ready {
		msg := tx.HistoryImportFootnote()
		if st.projectID != "" && !ready {
			msg = a.historyImportUnavailableTextFor(tx, st.projectID)
		}
		settingsFootnote(c, p, msg)
		return
	}

	filtered := historyImportFilteredCandidates(st.candidates, st.query)
	if len(st.selected) > 0 {
		visible := make(map[string]bool, len(filtered))
		for _, cand := range filtered {
			visible[cand.ThreadID] = true
		}
		for id := range st.selected {
			if !visible[id] {
				delete(st.selected, id)
			}
		}
	}
	selectedIDs := historyImportSelectedIDs(filtered, st.selected)

	if len(st.candidates) > 0 {
		ui.Row(c.Key("history-import-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).
			Margin(0, 0, 10, 0).Children(func() {
			searchIcon.standardView(c, p.Muted).Shrink(0)
			settingsTextField(c, "history-import-search", &st.query,
				tx.HistoryImportSearchLabel(), tx.HistoryImportSearchPlaceholder(), 0).Grow(1)
			if st.query != "" {
				clear := settingsIconButton(c, "history-import-search-clear", p, tx.HistoryImportClearSearch(), closeIcon)
				clear.OnClick(func() {
					st.query = ""
					st.selected = map[string]bool{}
					a.invalidateAllWindows()
				})
			}
		})
	}

	a.historyImportActionsBar(c, p, tx, target, st, filtered, selectedIDs, ready)
	a.historyImportCandidateList(c, p, card, tx, st, filtered)

	now := c.Now()
	if st.completed && !now.Before(st.doneUntil) {
		st.completed = false
		st.imported = 0
	}
	switch {
	case st.errText != "":
		ui.Text(c, tx.HistoryImportFailed(displayHomeText(st.errText))).
			FontSize(11.5).TextColor(p.Danger).Margin(8, 0, 0, 0).Selectable()
	case st.pending:
		settingsFootnote(c, p, tx.HistoryImportFootnote())
	case st.completed:
		c.After(st.doneUntil.Sub(now))
		settingsFootnote(c, p, tx.HistoryImportDone(st.imported))
	default:
		settingsFootnote(c, p, tx.HistoryImportFootnote())
	}
}

func (a *app) historyImportActionsBar(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	target string,
	st *historyImportState,
	filtered []agentsvc.ExternalThreadCandidate,
	selectedIDs []string,
	ready bool,
) {
	allSelected := len(filtered) > 0 && len(selectedIDs) == len(filtered)
	checked := allSelected
	ui.Row(c.Key("history-import-actions")).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
		switch {
		case len(filtered) > 0:
			selectAll := archiveSettingsCheckbox(c, "history-import-select-all", &checked,
				tx.HistoryImportSelectAll(), p)
			if st.pending {
				selectAll.Disabled(true).Opacity(0.5)
			} else if selectAll.Changed() {
				if checked {
					for _, cand := range filtered {
						st.selected[cand.ThreadID] = true
					}
				} else {
					for _, cand := range filtered {
						delete(st.selected, cand.ThreadID)
					}
				}
			}
			ui.Text(c, tx.HistoryImportSelectionSummary(len(selectedIDs), len(filtered))).
				FontSize(11.5).TextColor(p.Muted).SingleLine()
		case st.loading:
			ui.Text(c, tx.HistoryImportLoading()).FontSize(11.5).TextColor(p.Muted).SingleLine()
		}
		ui.Box(c).Grow(1)
		if len(selectedIDs) > 0 && !st.pending {
			settingsButton(c, "history-import-clear-selection", p, tx.HistoryImportClearSelection()).
				OnClick(func() {
					st.selected = map[string]bool{}
					a.invalidateAllWindows()
				})
		}
		refBtn := settingsIconButton(c, "history-import-refresh", p, tx.HistoryImportRefresh(), refreshIcon).
			Tooltip(tx.HistoryImportRefresh())
		if st.loading || st.pending {
			refBtn.Disabled(true).Opacity(0.5)
		} else {
			refBtn.OnClick(func() { a.historyImportLoadFor(target) })
		}
		label := tx.HistoryImportAction()
		if st.pending {
			label = tx.HistoryImporting()
		} else if len(selectedIDs) > 0 {
			label = tx.HistoryImportActionSelected(len(selectedIDs))
		}
		btn := settingsPrimaryButton(c, "history-import-run", p, label)
		if st.pending || st.loading || !ready || len(selectedIDs) == 0 {
			btn.Disabled(true).Opacity(0.5)
			return
		}
		btn.OnClick(func() { a.historyImportRunFor(target) })
	})
}

func (a *app) historyImportCandidateList(
	c *ui.Context,
	p uiPalette,
	card ui.Color,
	tx locales.Messages,
	st *historyImportState,
	filtered []agentsvc.ExternalThreadCandidate,
) {
	switch {
	case st.loading && len(st.candidates) == 0:
		settingsCard(c, card, func() {
			ui.Row(c.Key("history-import-loading")).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.HistoryImportLoading()).FontSize(13).TextColor(p.Muted)
			})
		})
		return
	case st.loadErr != "":
		settingsCard(c, card, func() {
			ui.Row(c.Key("history-import-load-error")).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.HistoryImportLoadFailed(displayHomeText(st.loadErr))).
					FontSize(12.5).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				settingsButton(c, "history-import-retry", p, tx.HistoryImportRetry()).
					OnClick(func() { a.historyImportLoadFor(a.effectiveSettingsTarget()) })
			})
		})
		return
	case len(st.candidates) == 0:
		settingsCard(c, card, func() {
			ui.Row(c.Key("history-import-empty")).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.HistoryImportEmptyTitle()).FontSize(13).TextColor(p.Text)
					ui.Text(c, tx.HistoryImportEmptyHint(historyImportAgentLabel(tx, st.agent))).
						FontSize(11.5).TextColor(p.Muted)
				})
			})
		})
		return
	case len(filtered) == 0:
		settingsCard(c, card, func() {
			ui.Row(c.Key("history-import-no-matches")).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.HistoryImportNoMatchesTitle()).FontSize(13).TextColor(p.Text)
					ui.Text(c, tx.HistoryImportNoMatchesHint()).FontSize(11.5).TextColor(p.Muted)
				})
			})
		})
		return
	}

	scrollY := a.settings.detailScroll.Y
	viewH := float32(680)
	if a.viewport.WindowH > 0 {
		viewH = a.viewport.WindowH
	}
	const rowsTopY = float32(230)
	const rowH = float32(52)
	const ruleH = float32(1)
	first, last, topH, botH, virtual := virtualRowRange(scrollY, viewH, rowsTopY, rowH, ruleH, len(filtered), max(float32(280), viewH*0.5))
	settingsCard(c, card, func() {
		if !virtual {
			for i, cand := range filtered {
				if i > 0 {
					settingsRule(c, p)
				}
				a.historyImportCandidateRow(c, p, tx, st, cand)
			}
			return
		}
		if first == last {
			if topH > 0 {
				ui.Box(c.Key("history-import-vpad-all")).FillWidth().Height(topH).Shrink(0)
			}
			return
		}
		if topH > 0 {
			ui.Box(c.Key("history-import-vpad-top")).FillWidth().Height(topH).Shrink(0)
		}
		for i := first; i < last; i++ {
			if i > first {
				settingsRule(c, p)
			}
			a.historyImportCandidateRow(c, p, tx, st, filtered[i])
		}
		if botH > 0 {
			ui.Box(c.Key("history-import-vpad-bot")).FillWidth().Height(botH).Shrink(0)
		}
	})
}

func (a *app) historyImportCandidateRow(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	st *historyImportState,
	cand agentsvc.ExternalThreadCandidate,
) {
	t := c.Theme()
	title := strings.TrimSpace(cand.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	meta := historyImportCandidateMeta(c, tx, cand)
	checked := st.selected[cand.ThreadID]
	toggle := func() {
		if st.pending {
			return
		}
		if st.selected[cand.ThreadID] {
			delete(st.selected, cand.ThreadID)
		} else {
			st.selected[cand.ThreadID] = true
		}
		a.invalidateAllWindows()
	}

	ui.Row(c.Key("history-import-row-"+cand.ThreadID)).FillWidth().MinHeight(52).
		Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		box := archiveSettingsCheckbox(c, "history-import-check-"+cand.ThreadID, &checked,
			tx.HistoryImportSelectSession(title), p)
		if st.pending {
			box.Disabled(true).Opacity(0.5)
		} else if box.Changed() {
			if checked {
				st.selected[cand.ThreadID] = true
			} else {
				delete(st.selected, cand.ThreadID)
			}
		}

		body := ui.ButtonBase(c.Key("history-import-toggle-" + cand.ThreadID)).Label(title).
			Grow(1).MinWidth(0).Radius(6).Padding(2, 4)
		if !st.pending && touchHover(c, body) {
			body.Background(t.Text.Alpha(.035))
		}
		if st.pending {
			body.Disabled(true)
		} else {
			body.OnClick(toggle)
		}
		body.Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().
					Ellipsis("…").FillWidth().MinWidth(0)
				if meta != "" {
					ui.Text(c, meta).FontSize(11.5).TextColor(p.Muted).SingleLine().
						Ellipsis("…").FillWidth().MinWidth(0)
				}
			})
		})

		if cand.AlreadyImported {
			ui.Row(c.Key("history-import-badge-"+cand.ThreadID)).Shrink(0).
				Padding(2, 7).Radius(6).Background(t.Text.Alpha(.06)).Children(func() {
				ui.Text(c, tx.HistoryImportAlreadyInKong()).FontSize(11).TextColor(p.Muted).SingleLine()
			})
		}
	})
}

func historyImportCandidateMeta(c *ui.Context, tx locales.Messages, cand agentsvc.ExternalThreadCandidate) string {
	var parts []string
	ts := cand.UpdatedAtMs
	if ts <= 0 {
		ts = cand.CreatedAtMs
	}
	if ts > 0 {
		parts = append(parts, formatSidebarRelativeAge(tx, c.Now(), ts))
	}
	if m := strings.TrimSpace(cand.Model); m != "" {
		parts = append(parts, m)
	}
	if cand.Archived {
		parts = append(parts, tx.HistoryImportArchivedBadge())
	}
	return strings.Join(parts, " · ")
}

func historyImportFilteredCandidates(candidates []agentsvc.ExternalThreadCandidate, query string) []agentsvc.ExternalThreadCandidate {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return candidates
	}
	out := make([]agentsvc.ExternalThreadCandidate, 0, len(candidates))
	for _, cand := range candidates {
		haystack := strings.Join([]string{cand.Title, cand.Preview, cand.Model, cand.ThreadID}, " ")
		if strings.Contains(strings.ToLower(haystack), q) {
			out = append(out, cand)
		}
	}
	return out
}

func historyImportSelectedIDs(candidates []agentsvc.ExternalThreadCandidate, selected map[string]bool) []string {
	if len(selected) == 0 || len(candidates) == 0 {
		return nil
	}
	out := make([]string, 0, len(selected))
	for _, cand := range candidates {
		if selected[cand.ThreadID] {
			out = append(out, cand.ThreadID)
		}
	}
	return out
}

// historyImportProjectOptions lists the projects a history import can target,
// qualified by host when remote servers are configured.
func historyImportImportable(proj agentsvc.Project) bool {
	return !proj.IsCreation() && proj.ArchivedAt == nil
}

func (a *app) historyImportProjectOptions(tx locales.Messages) []selectOption {
	target := a.effectiveSettingsTarget()
	projects := a.projectsOnServer(target)
	opts := make([]selectOption, 0, len(projects))
	for _, proj := range projects {
		if !historyImportImportable(proj) {
			continue
		}
		opts = append(opts, selectOption{Value: proj.ID, Label: a.projectDisplayName(tx, proj)})
	}
	return opts
}

// historyImportEnsureSelection keeps a valid project on the selected Settings
// target device without overriding a valid choice the user already made.
func (a *app) historyImportEnsureSelection() {
	a.historyImportEnsureSelectionFor(a.effectiveSettingsTarget())
}

func (a *app) historyImportEnsureSelectionFor(target string) {
	target = normalizeServerID(target)
	st := a.historyImportStateFor(target)
	if st.agent == "" && len(historyImportAgents) > 0 {
		st.agent = historyImportAgents[0].id
	}
	onTarget := func(projectID string) bool {
		owner, _ := splitServerEntityID(projectID)
		return normalizeServerID(owner) == target
	}
	if st.projectID != "" {
		if onTarget(st.projectID) {
			if proj, ok := a.agentFindProject(st.projectID); ok && historyImportImportable(proj) {
				return
			}
		}
		st.projectID = ""
	}
	if a.agent.selectedProjectID != "" && onTarget(a.agent.selectedProjectID) {
		if proj, ok := a.agentFindProject(a.agent.selectedProjectID); ok && historyImportImportable(proj) {
			st.projectID = a.agent.selectedProjectID
			return
		}
	}
	for _, proj := range a.projectsOnServer(target) {
		if !historyImportImportable(proj) {
			continue
		}
		st.projectID = proj.ID
		return
	}
}

// historyImportReady reports whether the selected project's server can take
// the import right now, without creating a local service just to render.
func (a *app) historyImportReady(projectID string) bool {
	if projectID == "" {
		return false
	}
	sid, _ := splitServerEntityID(projectID)
	return a.hasControlBackendFor(sid)
}

func (a *app) historyImportUnavailableText(tx locales.Messages) string {
	return a.historyImportUnavailableTextFor(tx, a.historyImportStateFor(a.effectiveSettingsTarget()).projectID)
}

func (a *app) historyImportUnavailableTextFor(tx locales.Messages, projectID string) string {
	sid, _ := splitServerEntityID(projectID)
	if normalizeServerID(sid) != localServerID && !a.hasControlBackendFor(sid) {
		return tx.HistoryImportHostOffline()
	}
	return tx.HistoryImportServiceUnavailable()
}

func (a *app) historyImportResetResult() {
	a.historyImportResetResultFor(a.effectiveSettingsTarget())
}

func (a *app) historyImportResetResultFor(serverID string) {
	st := a.historyImportStateFor(serverID)
	if st.pending {
		return
	}
	st.errText = ""
	st.completed = false
	st.imported = 0
	a.invalidateAllWindows()
}

func (a *app) historyImportSelectionChangedFor(serverID string) {
	st := a.historyImportStateFor(serverID)
	if st.pending {
		return
	}
	st.errText = ""
	st.completed = false
	st.imported = 0
	st.loadSeq++
	st.loading = false
	st.loaded = false
	st.loadErr = ""
	st.candidates = nil
	st.selected = map[string]bool{}
	st.query = ""
	a.invalidateAllWindows()
}

func (a *app) historyImportLoadFor(serverID string) {
	st := a.historyImportStateFor(serverID)
	if st.pending || st.projectID == "" || (st.agent != "codex" && st.agent != "claude" && st.agent != "antigravity") {
		return
	}
	if !a.historyImportReady(st.projectID) {
		return
	}
	sid, _ := splitServerEntityID(st.projectID)
	gen := a.serverGenFor(sid)
	agent := st.agent
	projectID := st.projectID
	st.loadSeq++
	seq := st.loadSeq
	st.loading = true
	st.loadErr = ""
	a.invalidateAllWindows()

	onLoaded := func(threads []agentsvc.ExternalThreadCandidate, err error) {
		if st.loadSeq != seq {
			return
		}
		st.loading = false
		st.loaded = true
		st.loadedAgent = agent
		st.loadedProjectID = projectID
		st.loadedGen = gen
		if err != nil {
			st.loadErr = err.Error()
			st.candidates = nil
			st.selected = map[string]bool{}
		} else {
			st.loadErr = ""
			st.candidates = threads
			if st.selected == nil {
				st.selected = map[string]bool{}
			} else if len(st.selected) > 0 {
				valid := make(map[string]bool, len(threads))
				for _, cand := range threads {
					valid[cand.ThreadID] = true
				}
				for id := range st.selected {
					if !valid[id] {
						delete(st.selected, id)
					}
				}
			}
		}
		a.invalidateAllWindows()
	}

	switch agent {
	case "antigravity":
		a.antigravityListExternalThreads(projectID, onLoaded)
	case "claude":
		a.claudeListExternalThreads(projectID, onLoaded)
	default:
		a.agentListExternalThreads(projectID, onLoaded)
	}
}

// historyImportRun starts one import for the selected agent, project, and checked sessions.
// The shared pending-op record keeps the sidebar header's spinner in sync, and the
// result stays on the page instead of raising a window-level toast.
func (a *app) historyImportRun() {
	a.historyImportRunFor(a.effectiveSettingsTarget())
}

func (a *app) historyImportRunFor(serverID string) {
	st := a.historyImportStateFor(serverID)
	if st.pending || st.projectID == "" || (st.agent != "codex" && st.agent != "claude" && st.agent != "antigravity") {
		return
	}
	if !a.historyImportReady(st.projectID) {
		st.errText = a.historyImportUnavailableTextFor(a.msg(), st.projectID)
		a.invalidateAllWindows()
		return
	}
	filtered := historyImportFilteredCandidates(st.candidates, st.query)
	selectedIDs := historyImportSelectedIDs(filtered, st.selected)
	if len(selectedIDs) == 0 {
		return
	}
	if a.agentPendingOpActive(nil, agentPendingOpKey(agentPendingSync, st.projectID)) {
		return
	}
	agent := st.agent
	projectID := st.projectID
	st.pending = true
	st.completed = false
	st.imported = 0
	st.errText = ""
	a.invalidateAllWindows()
	onDone := func(imported int, err error) {
		st.pending = false
		if err != nil {
			st.errText = err.Error()
		} else {
			st.imported = imported
			st.completed = true
			st.doneUntil = time.Now().Add(historyImportResultTTL)
			if st.agent == agent && st.projectID == projectID {
				doneSet := make(map[string]bool, len(selectedIDs))
				for _, id := range selectedIDs {
					doneSet[id] = true
					delete(st.selected, id)
				}
				for i := range st.candidates {
					if doneSet[st.candidates[i].ThreadID] {
						st.candidates[i].AlreadyImported = true
					}
				}
			}
		}
		a.invalidateAllWindows()
	}
	switch agent {
	case "antigravity":
		a.antigravitySyncExternalThreads(projectID, selectedIDs, onDone)
	case "claude":
		a.claudeSyncExternalThreads(projectID, selectedIDs, onDone)
	default:
		a.agentSyncExternalThreads(projectID, selectedIDs, onDone)
	}
}
