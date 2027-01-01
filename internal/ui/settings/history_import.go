package settings

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const historyImportResultTTL = 6 * time.Second

// HistoryImportState is the Sessions > Import History panel's draft selection.
type HistoryImportState struct {
	Agent     string
	ProjectID string
	Pending   bool
	Imported  int
	Completed bool
	DoneUntil time.Time
	ErrText   string

	Loading         bool
	Loaded          bool
	LoadedAgent     string
	LoadedProjectID string
	LoadedGen       uint64
	LoadSeq         uint64
	LoadErr         string
	Candidates      []agentproto.ExternalThreadCandidate
	Selected        threadPicks
	Query           string
}

type historyImportAgent struct {
	id    string
	label func(locales.Messages) string
}

var historyImportAgents = []historyImportAgent{
	{id: "codex", label: func(tx locales.Messages) string { return tx.HistoryImportAgentCodex() }},
	{id: "claude", label: func(tx locales.Messages) string { return tx.HistoryImportAgentClaude() }},
	{id: "antigravity", label: func(tx locales.Messages) string { return tx.HistoryImportAgentAntigravity() }},
}

func isSupportedHistoryImportAgent(agentID string) bool {
	for _, agent := range historyImportAgents {
		if agent.id == agentID {
			return true
		}
	}
	return false
}

func historyImportAgentOptions(tx locales.Messages) []kit.SelectOption {
	opts := make([]kit.SelectOption, 0, len(historyImportAgents))
	for _, agent := range historyImportAgents {
		opts = append(opts, kit.SelectOption{Value: agent.id, Label: agent.label(tx)})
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

func (s *Controller) HistoryImportStateFor(serverID string) *HistoryImportState {
	sid := kit.NormalizeServerID(serverID)
	if sid == kit.LocalServerID {
		return &s.HistoryImport
	}
	if s.HistoryImportsByServer == nil {
		s.HistoryImportsByServer = map[string]*HistoryImportState{}
	}
	st := s.HistoryImportsByServer[sid]
	if st == nil {
		st = &HistoryImportState{}
		s.HistoryImportsByServer[sid] = st
	}
	return st
}

// historyImportSection brings the chats of the agents' own programs into a
// project.
func (s *page) historyImportSection(p kit.Palette, card style.Color) {
	tx, c := s.host.Tx(), ui.Current()
	h := &historyImport{page: s, HistoryImportState: s.HistoryImportStateFor(s.target)}
	live.Sync(func() {
		s.historyImportEnsureSelectionFor(s.target)
		h.loadWhenDue()
		if h.Completed {
			if left := h.DoneUntil.Sub(c.Now()); left > 0 {
				live.Again(left)
			} else {
				h.Completed, h.Imported = false, 0
			}
		}
	})
	projects := live.Memo(func() []kit.SelectOption { return s.historyImportProjects(tx, s.target) })
	changed := func() { s.historyImportSelectionChangedFor(s.target) }
	pending := live.Of(func() bool { return h.Pending })

	kit.SettingsHeading(p, tx.HistoryImportHeading(), true)
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.HistoryImportAgentTitle(), tx.HistoryImportAgentDesc(), func() {
			kit.SettingsSelect(live.Field(func() *string { return &h.Agent }), func() []kit.SelectOption { return historyImportAgentOptions(tx) }).
				Label(tx.HistoryImportAgentTitle()).Disabled(pending).OnChange(changed)
		})
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.HistoryImportProjectTitle(), tx.HistoryImportProjectDesc(), func() {
			ui.Show(func() bool { return len(projects()) > 0 }, func() {
				kit.SettingsSelect(live.Field(func() *string { return &h.ProjectID }), projects).
					Label(tx.HistoryImportProjectTitle()).Disabled(pending).OnChange(changed)
			}, func() { kit.SettingsUnavailable(tx.HistoryImportNoProject()) })
		})
	})
	live.Show(func() bool { return h.ProjectID != "" || len(projects()) > 0 }, func() {
		kit.SettingsHeading(p, tx.HistoryImportSessionsHeading())
		live.Show(h.ready, func() { h.threads(p, card) }, func() {
			kit.SettingsFootnote(p, func() string {
				if h.ProjectID == "" {
					return tx.HistoryImportFootnote()
				}
				return s.historyImportUnavailableTextFor(tx, h.ProjectID)
			})
		})
	}, func() {
		// Without a project there is nothing to list: keep the explanation
		// under the card instead of an empty "Importable sessions" section.
		kit.SettingsFootnote(p, tx.HistoryImportFootnote())
	})
}

// historyImport is the import on a page.
type historyImport struct {
	*page
	*HistoryImportState
}

func (h *historyImport) ready() bool { return h.historyImportReady(h.ProjectID) }

func (h *historyImport) load() { h.historyImportLoadFor(h.target) }

// loadWhenDue reads the chats once an agent and a project are chosen, and again
// when the project's server came anew.
func (h *historyImport) loadWhenDue() {
	if !h.ready() || h.Loading || h.Pending {
		return
	}
	sid, _ := kit.SplitServerEntityID(h.ProjectID)
	if !h.Loaded || h.LoadedAgent != h.Agent || h.LoadedProjectID != h.ProjectID || h.LoadedGen != h.host.ServerGenFor(sid) {
		h.load()
	}
}

func (h *historyImport) matching() []agentproto.ExternalThreadCandidate {
	return historyImportFilteredCandidates(h.Candidates, h.Query)
}

func (h *historyImport) threads(p kit.Palette, card style.Color) {
	tx := h.host.Tx()
	matching := live.Memo(h.matching)
	ids := live.Memo(func() []string { return historyImportIDs(matching()) })
	live.Show(func() bool { return len(h.Candidates) > 0 }, func() {
		threadSearch{
			key: "history-import-search", label: tx.HistoryImportSearchLabel(), hint: tx.HistoryImportSearchPlaceholder(), clear: tx.HistoryImportClearSearch(),
			query: &h.Query, changed: func() { h.Selected.keep(historyImportIDs(h.matching())) },
		}.show(p)
	})
	h.actions(p, ids)
	h.list(p, card, matching)
	live.From(func() string { return h.ErrText }, func(wrong string) {
		if wrong != "" {
			ui.Text(tx.HistoryImportFailed(pathfmt.ShortenHomeInText(wrong))).
				Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.MarginTop(8)).Selectable()
			return
		}
		kit.SettingsFootnote(p, func() string {
			if h.Completed && !h.Pending {
				return tx.HistoryImportDone(h.Imported)
			}
			return tx.HistoryImportFootnote()
		})
	})
}

func (h *historyImport) actions(p kit.Palette, ids func() []string) {
	tx := h.host.Tx()
	count := live.Memo(func() int { return len(h.Selected.of(ids())) })
	busy := live.Of(func() bool { return h.Loading || h.Pending })
	faint := style.Disabled(style.Opacity(.25))
	ui.Row().Key("history-import-actions").Style(style.Width(style.Fill), style.MinHeight(30), style.Gap(8), style.Margin(0, 0, 10, 0)).Children(func() {
		note := style.Of(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		ui.Show(func() bool { return len(ids()) > 0 }, func() {
			h.Selected.all("history-import-select-all", tx.HistoryImportSelectAll(), p, ids).Disabled(live.Of(func() bool { return h.Pending })).Style(faint)
			ui.Text(func() string { return tx.HistoryImportSelectionSummary(count(), len(ids())) }).Style(note)
		}, func() {
			live.Show(func() bool { return h.Loading }, func() { ui.Text(tx.HistoryImportLoading()).Style(note) })
		})
		ui.Box().Style(style.Grow(1))
		live.Show(func() bool { return count() > 0 && !h.Pending }, func() {
			kit.SettingsButton("history-import-clear-selection", p, tx.HistoryImportClearSelection()).OnClick(func() { h.Selected = nil })
		})
		kit.SettingsIconButton("history-import-refresh", p, tx.HistoryImportRefresh(), kit.RefreshIcon).
			Tooltip(tx.HistoryImportRefresh()).Disabled(busy).Style(faint).OnClick(h.load)
		kit.SettingsPrimaryButton("history-import-run", p, func() string {
			switch {
			case h.Pending:
				return tx.HistoryImporting()
			case count() > 0:
				return tx.HistoryImportActionSelected(count())
			}
			return tx.HistoryImportAction()
		}).Disabled(func() bool { return busy() || count() == 0 }).Style(faint).OnClick(func() { h.HistoryImportRunFor(h.target) })
	})
}

// list has the chats to choose from, or says why there are none.
func (h *historyImport) list(p kit.Palette, card style.Color, matching func() []agentproto.ExternalThreadCandidate) {
	const (
		listed = iota
		loading
		failed
		none
		noMatch
	)
	tx := h.host.Tx()
	kit.SettingsCard(card, func() {
		live.From(func() int {
			switch {
			case h.Loading && len(h.Candidates) == 0:
				return loading
			case h.LoadErr != "":
				return failed
			case len(h.Candidates) == 0:
				return none
			case len(matching()) == 0:
				return noMatch
			}
			return listed
		}, func(state int) {
			switch state {
			case loading:
				emptyNote(p, tx.HistoryImportLoading())
			case failed:
				failedRow(p, func() string { return tx.HistoryImportLoadFailed(pathfmt.ShortenHomeInText(h.LoadErr)) },
					"history-import-retry", tx.HistoryImportRetry(), func() bool { return h.Loading }, h.load)
			case none:
				kit.SettingsRow(p, tx.HistoryImportEmptyTitle(), func() string { return tx.HistoryImportEmptyHint(historyImportAgentLabel(tx, h.Agent)) }, nil)
			case noMatch:
				kit.SettingsRow(p, tx.HistoryImportNoMatchesTitle(), tx.HistoryImportNoMatchesHint(), nil)
			default:
				threadRows(p, matching, func(cand agentproto.ExternalThreadCandidate) string { return cand.ThreadID }, func(id string, cand func() agentproto.ExternalThreadCandidate) {
					h.row(p, id, cand)
				})
			}
		})
	})
}

func (h *historyImport) row(p kit.Palette, id string, cand func() agentproto.ExternalThreadCandidate) {
	tx, c := h.host.Tx(), ui.Current()
	pending := live.Of(func() bool { return h.Pending })
	live.From(func() string { return cand().Title }, func(title string) {
		name := h.threadName(title)
		ui.Row().Key("history-import-row-"+id).Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(9, 0), style.Gap(10)).Children(func() {
			h.Selected.tick("history-import-check-"+id, tx.HistoryImportSelectSession(name), p, id).Disabled(pending).Style(style.Disabled(style.Opacity(.25)))
			ui.ButtonBase().Key("history-import-toggle-"+id).Label(name).Disabled(pending).
				Style(style.Grow(1), style.MinWidth(0), style.Radius(6), style.Padding(2, 4), kit.Hovered(style.Background(style.Palette.Text.Alpha(.035)))).
				OnClick(func() { h.Selected.set(id, !h.Selected[id]) }).
				Children(func() {
					h.threadLines(p, title, func() string { return historyImportCandidateMeta(tx, c.Now(), cand()) }).Style(style.Width(style.Fill))
				})
			live.Show(func() bool { return cand().AlreadyImported }, func() {
				ui.Row().Style(style.NoShrink(true), style.Padding(2, 7), style.Radius(6), style.Background(style.Palette.Text.Alpha(.06))).Children(func() {
					ui.Text(tx.HistoryImportAlreadyInKong()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.SingleLine(true))
				})
			})
		})
	})
}

func historyImportCandidateMeta(tx locales.Messages, now time.Time, cand agentproto.ExternalThreadCandidate) string {
	var parts []string
	ts := cand.UpdatedAtMs
	if ts <= 0 {
		ts = cand.CreatedAtMs
	}
	if ts > 0 {
		parts = append(parts, kit.FormatRelativeAge(tx, now, ts))
	}
	if m := strings.TrimSpace(cand.Model); m != "" {
		parts = append(parts, m)
	}
	if cand.Archived {
		parts = append(parts, tx.HistoryImportArchivedBadge())
	}
	return strings.Join(parts, " · ")
}

func historyImportFilteredCandidates(candidates []agentproto.ExternalThreadCandidate, query string) []agentproto.ExternalThreadCandidate {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return candidates
	}
	out := make([]agentproto.ExternalThreadCandidate, 0, len(candidates))
	for _, cand := range candidates {
		haystack := strings.Join([]string{cand.Title, cand.Preview, cand.Model, cand.ThreadID}, " ")
		if strings.Contains(strings.ToLower(haystack), q) {
			out = append(out, cand)
		}
	}
	return out
}

func historyImportIDs(candidates []agentproto.ExternalThreadCandidate) []string {
	ids := make([]string, len(candidates))
	for i, cand := range candidates {
		ids[i] = cand.ThreadID
	}
	return ids
}

func historyImportImportable(proj agentproto.Project) bool {
	return !proj.IsSystem() && proj.ArchivedAt == nil
}

func (s *Controller) historyImportProjects(tx locales.Messages, target string) []kit.SelectOption {
	projects := s.host.ProjectsOnServer(target)
	opts := make([]kit.SelectOption, 0, len(projects))
	for _, proj := range projects {
		if !historyImportImportable(proj) {
			continue
		}
		opts = append(opts, kit.SelectOption{Value: proj.ID, Label: kit.ProjectDisplayName(tx, proj)})
	}
	return opts
}

func (s *Controller) historyImportEnsureSelectionFor(target string) {
	target = kit.NormalizeServerID(target)
	st := s.HistoryImportStateFor(target)
	if st.Agent == "" && len(historyImportAgents) > 0 {
		st.Agent = historyImportAgents[0].id
	}
	onTarget := func(projectID string) bool {
		owner, _ := kit.SplitServerEntityID(projectID)
		return kit.NormalizeServerID(owner) == target
	}
	if st.ProjectID != "" {
		if onTarget(st.ProjectID) {
			if proj, ok := s.host.FindProject(st.ProjectID); ok && historyImportImportable(proj) {
				return
			}
		}
		st.ProjectID = ""
	}
	if selPID := s.host.SelectedProjectID(); selPID != "" && onTarget(selPID) {
		if proj, ok := s.host.FindProject(selPID); ok && historyImportImportable(proj) {
			st.ProjectID = selPID
			return
		}
	}
	for _, proj := range s.host.ProjectsOnServer(target) {
		if !historyImportImportable(proj) {
			continue
		}
		st.ProjectID = proj.ID
		return
	}
}

func (s *Controller) historyImportReady(projectID string) bool {
	if projectID == "" {
		return false
	}
	sid, _ := kit.SplitServerEntityID(projectID)
	return s.host.HasControlBackendFor(sid)
}

func (s *Controller) historyImportUnavailableTextFor(tx locales.Messages, projectID string) string {
	sid, _ := kit.SplitServerEntityID(projectID)
	if kit.NormalizeServerID(sid) != kit.LocalServerID && !s.host.HasControlBackendFor(sid) {
		return tx.HistoryImportHostOffline()
	}
	return tx.HistoryImportServiceUnavailable()
}

func (s *Controller) historyImportSelectionChangedFor(serverID string) {
	st := s.HistoryImportStateFor(serverID)
	if st.Pending {
		return
	}
	st.ErrText = ""
	st.Completed = false
	st.Imported = 0
	st.LoadSeq++
	st.Loading = false
	st.Loaded = false
	st.LoadErr = ""
	st.Candidates = nil
	st.Selected = nil
	st.Query = ""
}

func (s *Controller) historyImportLoadFor(serverID string) {
	st := s.HistoryImportStateFor(serverID)
	if st.Pending || st.ProjectID == "" || !isSupportedHistoryImportAgent(st.Agent) {
		return
	}
	if !s.historyImportReady(st.ProjectID) {
		return
	}
	sid, _ := kit.SplitServerEntityID(st.ProjectID)
	gen := s.host.ServerGenFor(sid)
	agent := st.Agent
	projectID := st.ProjectID
	st.LoadSeq++
	seq := st.LoadSeq
	st.Loading = true
	st.LoadErr = ""

	onLoaded := func(threads []agentproto.ExternalThreadCandidate, err error) {
		if st.LoadSeq != seq {
			return
		}
		st.Loading = false
		st.Loaded = true
		st.LoadedAgent = agent
		st.LoadedProjectID = projectID
		st.LoadedGen = gen
		st.LoadErr, st.Candidates = "", threads
		if err != nil {
			st.LoadErr, st.Candidates = err.Error(), nil
		}
		st.Selected.keep(historyImportIDs(st.Candidates))
		s.host.InvalidateAllWindows()
	}

	s.host.ProviderListExternalThreads(agent, projectID, onLoaded)
}

func (s *Controller) HistoryImportRunFor(serverID string) {
	st := s.HistoryImportStateFor(serverID)
	if st.Pending || st.ProjectID == "" || !isSupportedHistoryImportAgent(st.Agent) {
		return
	}
	if !s.historyImportReady(st.ProjectID) {
		st.ErrText = s.historyImportUnavailableTextFor(locales.In(s.host.Prefs().Interface.Language), st.ProjectID)
		return
	}
	filtered := historyImportFilteredCandidates(st.Candidates, st.Query)
	selectedIDs := st.Selected.of(historyImportIDs(filtered))
	if len(selectedIDs) == 0 {
		return
	}
	if s.host.IsSyncExternalThreadsActive(st.ProjectID) {
		return
	}
	agent := st.Agent
	projectID := st.ProjectID
	st.Pending = true
	st.Completed = false
	st.Imported = 0
	st.ErrText = ""
	onDone := func(imported int, err error) {
		st.Pending = false
		if err != nil {
			st.ErrText = err.Error()
		} else {
			st.Imported = imported
			st.Completed = true
			st.DoneUntil = time.Now().Add(historyImportResultTTL)
			if st.Agent == agent && st.ProjectID == projectID {
				st.Selected.drop(selectedIDs...)
				st.Candidates = slices.Clone(st.Candidates)
				for i := range st.Candidates {
					if slices.Contains(selectedIDs, st.Candidates[i].ThreadID) {
						st.Candidates[i].AlreadyImported = true
					}
				}
			}
		}
		s.host.InvalidateAllWindows()
	}
	s.host.ProviderSyncExternalThreads(agent, projectID, selectedIDs, onDone)
}
