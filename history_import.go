package main

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

// historyImportResultTTL keeps a finished import's result visible long enough
// to read, then lets the page fall back to its normal explanation.
const historyImportResultTTL = 6 * time.Second

// historyImportState is the Advanced > Import History panel's draft selection.
// It stays in memory: the panel is an action surface, not a preference.
type historyImportState struct {
	agent     string
	projectID string
	pending   bool
	imported  int
	completed bool
	doneUntil time.Time
	errText   string
}

type historyImportAgent struct {
	id    string
	label func(locales.Messages) string
}

// historyImportAgents lists the sources the importer can read. Only Codex is
// wired to a history pipeline today; adding an agent here also means adding a
// matching branch in historyImportRun.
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

// historyImportSection renders the import panel on the Integrations settings page.
func (a *app) historyImportSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	st := a.historyImportStateFor(target)
	a.historyImportEnsureSelectionFor(target)

	settingsHeading(c, p, tx.HistoryImportHeading())
	ready := a.historyImportReady(st.projectID)
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.HistoryImportAgentTitle(), tx.HistoryImportAgentDesc(), func() {
			sel := settingsSelect(c, &st.agent, historyImportAgentOptions(tx))
			sel.Disabled(st.pending)
			sel.OnChange(func() { a.historyImportResetResultFor(target) })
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
			sel.OnChange(func() { a.historyImportResetResultFor(target) })
		})
		settingsRule(c, p)
		label := tx.HistoryImportAction()
		if st.pending {
			label = tx.HistoryImporting()
		}
		settingsRow(c, p, tx.HistoryImportTitle(), tx.HistoryImportDesc(), func() {
			btn := settingsPrimaryButton(c, "history-import-run", p, label)
			if st.pending || !ready {
				btn.Disabled(true).Opacity(0.5)
				return
			}
			btn.OnClick(func() { a.historyImportRunFor(target) })
		})
	})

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
	case st.projectID != "" && !ready:
		settingsFootnote(c, p, a.historyImportUnavailableTextFor(tx, st.projectID))
	default:
		settingsFootnote(c, p, tx.HistoryImportFootnote())
	}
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
	if normalizeServerID(sid) == localServerID {
		return a.serverClientFor(localServerID) != nil || a.agent.localSvc != nil
	}
	return a.serverClientFor(sid) != nil
}

func (a *app) historyImportUnavailableText(tx locales.Messages) string {
	return a.historyImportUnavailableTextFor(tx, a.historyImportStateFor(a.effectiveSettingsTarget()).projectID)
}

func (a *app) historyImportUnavailableTextFor(tx locales.Messages, projectID string) string {
	sid, _ := splitServerEntityID(projectID)
	if normalizeServerID(sid) != localServerID && a.serverClientFor(sid) == nil {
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

// historyImportRun starts one import for the selected agent and project. The
// shared pending-op record keeps the sidebar header's spinner in sync, and the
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
	if a.agentPendingOpActive(nil, agentPendingOpKey(agentPendingSync, st.projectID)) {
		return
	}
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
		}
		a.invalidateAllWindows()
	}
	switch st.agent {
	case "antigravity":
		a.antigravitySyncExternalThreads(st.projectID, onDone)
	case "claude":
		a.claudeSyncExternalThreads(st.projectID, onDone)
	default:
		a.agentSyncExternalThreads(st.projectID, onDone)
	}
}
