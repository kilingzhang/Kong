package settings

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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
	Selected        map[string]bool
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

func (s *Controller) historyImportSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	tx := s.host.Tx(c)
	target := s.EffectiveSettingsTarget()
	st := s.HistoryImportStateFor(target)
	s.historyImportEnsureSelectionFor(target)
	if st.Selected == nil {
		st.Selected = map[string]bool{}
	}

	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	kit.SettingsHeading(c, p, tx.HistoryImportHeading(), first)
	ready := s.historyImportReady(st.ProjectID)
	projectOptions := s.HistoryImportProjectOptions(tx)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.HistoryImportAgentTitle(), tx.HistoryImportAgentDesc(), func() {
			sel := kit.SettingsSelect(c, &st.Agent, historyImportAgentOptions(tx))
			sel.Disabled(st.Pending)
			sel.OnChange(func() { s.historyImportSelectionChangedFor(target) })
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.HistoryImportProjectTitle(), tx.HistoryImportProjectDesc(), func() {
			if len(projectOptions) == 0 {
				kit.SettingsUnavailable(c, tx.HistoryImportNoProject())
				return
			}
			sel := kit.SettingsSelect(c, &st.ProjectID, projectOptions)
			sel.Disabled(st.Pending)
			sel.OnChange(func() { s.historyImportSelectionChangedFor(target) })
		})
	})

	if st.ProjectID != "" && ready {
		sid, _ := kit.SplitServerEntityID(st.ProjectID)
		gen := s.host.ServerGenFor(sid)
		if !st.Loading && !st.Pending &&
			(!st.Loaded || st.LoadedAgent != st.Agent || st.LoadedProjectID != st.ProjectID || st.LoadedGen != gen) {
			s.historyImportLoadFor(target)
		}
	}

	if st.ProjectID == "" && len(projectOptions) == 0 {
		// Without a project there is nothing to list: keep the explanation
		// under the card instead of an empty "Importable sessions" section.
		kit.SettingsFootnote(c, p, tx.HistoryImportFootnote())
		return
	}
	kit.SettingsHeading(c, p, tx.HistoryImportSessionsHeading(), false)
	if st.ProjectID == "" || !ready {
		msg := tx.HistoryImportFootnote()
		if st.ProjectID != "" && !ready {
			msg = s.historyImportUnavailableTextFor(tx, st.ProjectID)
		}
		kit.SettingsFootnote(c, p, msg)
		return
	}

	filtered := historyImportFilteredCandidates(st.Candidates, st.Query)
	if len(st.Selected) > 0 {
		visible := make(map[string]bool, len(filtered))
		for _, cand := range filtered {
			visible[cand.ThreadID] = true
		}
		for id := range st.Selected {
			if !visible[id] {
				delete(st.Selected, id)
			}
		}
	}
	selectedIDs := historyImportSelectedIDs(filtered, st.Selected)

	if len(st.Candidates) > 0 {
		ui.Row(c.Key("history-import-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).
			Margin(0, 0, 10, 0).Children(func() {
			kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
			kit.SettingsTextField(c, "history-import-search", &st.Query,
				tx.HistoryImportSearchLabel(), tx.HistoryImportSearchPlaceholder(), 0).Grow(1)
			if st.Query != "" {
				clear := kit.SettingsIconButton(c, "history-import-search-clear", p, tx.HistoryImportClearSearch(), kit.CloseIcon)
				clear.OnClick(func() {
					st.Query = ""
					st.Selected = map[string]bool{}
					s.host.InvalidateAllWindows()
				})
			}
		})
	}

	s.historyImportActionsBar(c, historyImportActionsArgs{
		p: p, tx: tx, target: target, st: st, filtered: filtered, selectedIDs: selectedIDs, ready: ready,
	})
	s.historyImportCandidateList(c, p, card, tx, st, filtered)

	now := c.Now()
	if st.Completed && !now.Before(st.DoneUntil) {
		st.Completed = false
		st.Imported = 0
	}
	switch {
	case st.ErrText != "":
		ui.Text(c, tx.HistoryImportFailed(pathfmt.ShortenHomeInText(st.ErrText))).
			FontSize(kit.FontLabel).TextColor(p.Danger).Margin(8, 0, 0, 0).Selectable()
	case st.Pending:
		kit.SettingsFootnote(c, p, tx.HistoryImportFootnote())
	case st.Completed:
		c.After(st.DoneUntil.Sub(now))
		kit.SettingsFootnote(c, p, tx.HistoryImportDone(st.Imported))
	default:
		kit.SettingsFootnote(c, p, tx.HistoryImportFootnote())
	}
}

type historyImportActionsArgs struct {
	p           kit.Palette
	tx          locales.Messages
	target      string
	st          *HistoryImportState
	filtered    []agentproto.ExternalThreadCandidate
	selectedIDs []string
	ready       bool
}

func (s *Controller) historyImportActionsBar(c *ui.Context, args historyImportActionsArgs) {
	p, tx, target, st, filtered, selectedIDs, ready :=
		args.p, args.tx, args.target, args.st, args.filtered, args.selectedIDs, args.ready
	allSelected := len(filtered) > 0 && len(selectedIDs) == len(filtered)
	checked := allSelected
	ui.Row(c.Key("history-import-actions")).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
		switch {
		case len(filtered) > 0:
			selectAll := kit.SettingsCheckbox(c, "history-import-select-all", &checked, tx.HistoryImportSelectAll(), p)
			if st.Pending {
				selectAll.Disabled(true).Opacity(0.5)
			} else if selectAll.Changed() {
				if checked {
					for _, cand := range filtered {
						st.Selected[cand.ThreadID] = true
					}
				} else {
					for _, cand := range filtered {
						delete(st.Selected, cand.ThreadID)
					}
				}
			}
			ui.Text(c, tx.HistoryImportSelectionSummary(len(selectedIDs), len(filtered))).
				FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
		case st.Loading:
			ui.Text(c, tx.HistoryImportLoading()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
		}
		ui.Box(c).Grow(1)
		if len(selectedIDs) > 0 && !st.Pending {
			kit.SettingsButton(c, "history-import-clear-selection", p, tx.HistoryImportClearSelection()).
				OnClick(func() {
					st.Selected = map[string]bool{}
					s.host.InvalidateAllWindows()
				})
		}
		refBtn := kit.SettingsIconButton(c, "history-import-refresh", p, tx.HistoryImportRefresh(), kit.RefreshIcon).
			Tooltip(tx.HistoryImportRefresh())
		if st.Loading || st.Pending {
			refBtn.Disabled(true).Opacity(0.5)
		} else {
			refBtn.OnClick(func() { s.historyImportLoadFor(target) })
		}
		label := tx.HistoryImportAction()
		if st.Pending {
			label = tx.HistoryImporting()
		} else if len(selectedIDs) > 0 {
			label = tx.HistoryImportActionSelected(len(selectedIDs))
		}
		btn := kit.SettingsPrimaryButton(c, "history-import-run", p, label)
		if st.Pending || st.Loading || !ready || len(selectedIDs) == 0 {
			btn.Disabled(true).Opacity(0.5)
			return
		}
		btn.OnClick(func() { s.HistoryImportRunFor(target) })
	})
}

func (s *Controller) historyImportCandidateList(
	c *ui.Context,
	p kit.Palette,
	card ui.Color,
	tx locales.Messages,
	st *HistoryImportState,
	filtered []agentproto.ExternalThreadCandidate,
) {
	switch {
	case st.Loading && len(st.Candidates) == 0:
		kit.SettingsCard(c, card, func() {
			ui.Row(c.Key("history-import-loading")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.HistoryImportLoading()).FontSize(kit.FontBody).TextColor(p.Muted)
			})
		})
		return
	case st.LoadErr != "":
		kit.SettingsCard(c, card, func() {
			ui.Row(c.Key("history-import-load-error")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.HistoryImportLoadFailed(pathfmt.ShortenHomeInText(st.LoadErr))).
					FontSize(kit.FontBody).TextColor(p.Danger).Grow(1).MinWidth(0).Selectable()
				kit.SettingsButton(c, "history-import-retry", p, tx.HistoryImportRetry()).
					OnClick(func() { s.historyImportLoadFor(s.EffectiveSettingsTarget()) })
			})
		})
		return
	case len(st.Candidates) == 0:
		kit.SettingsCard(c, card, func() {
			ui.Row(c.Key("history-import-empty")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.HistoryImportEmptyTitle()).FontSize(kit.FontBody).TextColor(p.Text)
					ui.Text(c, tx.HistoryImportEmptyHint(historyImportAgentLabel(tx, st.Agent))).
						FontSize(kit.FontLabel).TextColor(p.Muted)
				})
			})
		})
		return
	case len(filtered) == 0:
		kit.SettingsCard(c, card, func() {
			ui.Row(c.Key("history-import-no-matches")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.HistoryImportNoMatchesTitle()).FontSize(kit.FontBody).TextColor(p.Text)
					ui.Text(c, tx.HistoryImportNoMatchesHint()).FontSize(kit.FontLabel).TextColor(p.Muted)
				})
			})
		})
		return
	}

	scrollY := s.Nav.DetailScroll.Y
	viewH := float32(680)
	if wh := s.host.Viewport().WindowH; wh > 0 {
		viewH = wh
	}
	const rowsTopY = float32(230)
	const rowH = float32(52)
	const ruleH = float32(1)
	first, last, topH, botH, virtual := kit.VirtualRowRange(scrollY, viewH, rowsTopY, rowH, ruleH, len(filtered), max(float32(280), viewH*0.5))
	kit.SettingsCard(c, card, func() {
		if !virtual {
			for i, cand := range filtered {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				s.historyImportCandidateRow(c, p, tx, st, cand)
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
				kit.SettingsRule(c, p)
			}
			s.historyImportCandidateRow(c, p, tx, st, filtered[i])
		}
		if botH > 0 {
			ui.Box(c.Key("history-import-vpad-bot")).FillWidth().Height(botH).Shrink(0)
		}
	})
}

func (s *Controller) historyImportCandidateRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	st *HistoryImportState,
	cand agentproto.ExternalThreadCandidate,
) {
	t := c.Theme()
	title := citation.PromptDisplayText(cand.Title)
	agentTitle := title != ""
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	titleLabel := cleanAgentLabel(title)
	meta := historyImportCandidateMeta(c, tx, cand)
	checked := st.Selected[cand.ThreadID]
	toggle := func() {
		if st.Pending {
			return
		}
		if st.Selected[cand.ThreadID] {
			delete(st.Selected, cand.ThreadID)
		} else {
			st.Selected[cand.ThreadID] = true
		}
		s.host.InvalidateAllWindows()
	}

	ui.Row(c.Key("history-import-row-"+cand.ThreadID)).FillWidth().MinHeight(52).
		Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		box := kit.SettingsCheckbox(c, "history-import-check-"+cand.ThreadID, &checked, tx.HistoryImportSelectSession(titleLabel), p)
		if st.Pending {
			box.Disabled(true).Opacity(0.5)
		} else if box.Changed() {
			if checked {
				st.Selected[cand.ThreadID] = true
			} else {
				delete(st.Selected, cand.ThreadID)
			}
		}

		body := ui.ButtonBase(c.Key("history-import-toggle-"+cand.ThreadID)).Label(titleLabel).
			Grow(1).MinWidth(0).Radius(6).Padding(2, 4)
		if !st.Pending && kit.TouchHover(c, body) {
			body.Background(t.Text.Alpha(.035))
		}
		if st.Pending {
			body.Disabled(true)
		} else {
			body.OnClick(toggle)
		}
		body.Children(func() {
			ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
				if agentTitle {
					if md, ok := s.renderAgentMarkdown(c, AgentMarkdownOpts{
						Source: title, Title: true, FontSize: kit.FontBody, FontWeight: kit.WeightRegular,
						MaxLines: 1, Tone: p.Text, ToneOverride: true,
					}); ok {
						md.MinWidth(0)
					} else {
						ui.Text(c, titleLabel).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().
							Ellipsis("…").FillWidth().MinWidth(0)
					}
				} else {
					ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
				}
				if meta != "" {
					ui.Text(c, meta).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
				}
			})
		})

		if cand.AlreadyImported {
			ui.Row(c.Key("history-import-badge-"+cand.ThreadID)).Shrink(0).
				Padding(2, 7).Radius(6).Background(t.Text.Alpha(.06)).Children(func() {
				ui.Text(c, tx.HistoryImportAlreadyInKong()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			})
		}
	})
}

func historyImportCandidateMeta(c *ui.Context, tx locales.Messages, cand agentproto.ExternalThreadCandidate) string {
	var parts []string
	ts := cand.UpdatedAtMs
	if ts <= 0 {
		ts = cand.CreatedAtMs
	}
	if ts > 0 {
		parts = append(parts, kit.FormatRelativeAge(tx, c.Now(), ts))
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

func historyImportSelectedIDs(candidates []agentproto.ExternalThreadCandidate, selected map[string]bool) []string {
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

func historyImportImportable(proj agentproto.Project) bool {
	return !proj.IsSystem() && proj.ArchivedAt == nil
}

func (s *Controller) HistoryImportProjectOptions(tx locales.Messages) []kit.SelectOption {
	target := s.EffectiveSettingsTarget()
	projects := s.host.ProjectsOnServer(target)
	opts := make([]kit.SelectOption, 0, len(projects))
	for _, proj := range projects {
		if !historyImportImportable(proj) {
			continue
		}
		opts = append(opts, kit.SelectOption{Value: proj.ID, Label: s.host.ProjectDisplayName(tx, proj)})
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
	st.Selected = map[string]bool{}
	st.Query = ""
	s.host.InvalidateAllWindows()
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
	s.host.InvalidateAllWindows()

	onLoaded := func(threads []agentproto.ExternalThreadCandidate, err error) {
		if st.LoadSeq != seq {
			return
		}
		st.Loading = false
		st.Loaded = true
		st.LoadedAgent = agent
		st.LoadedProjectID = projectID
		st.LoadedGen = gen
		if err != nil {
			st.LoadErr = err.Error()
			st.Candidates = nil
			st.Selected = map[string]bool{}
		} else {
			st.LoadErr = ""
			st.Candidates = threads
			if st.Selected == nil {
				st.Selected = map[string]bool{}
			} else if len(st.Selected) > 0 {
				valid := make(map[string]bool, len(threads))
				for _, cand := range threads {
					valid[cand.ThreadID] = true
				}
				for id := range st.Selected {
					if !valid[id] {
						delete(st.Selected, id)
					}
				}
			}
		}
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
		s.host.InvalidateAllWindows()
		return
	}
	filtered := historyImportFilteredCandidates(st.Candidates, st.Query)
	selectedIDs := historyImportSelectedIDs(filtered, st.Selected)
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
	s.host.InvalidateAllWindows()
	onDone := func(imported int, err error) {
		st.Pending = false
		if err != nil {
			st.ErrText = err.Error()
		} else {
			st.Imported = imported
			st.Completed = true
			st.DoneUntil = time.Now().Add(historyImportResultTTL)
			if st.Agent == agent && st.ProjectID == projectID {
				doneSet := make(map[string]bool, len(selectedIDs))
				for _, id := range selectedIDs {
					doneSet[id] = true
					delete(st.Selected, id)
				}
				for i := range st.Candidates {
					if doneSet[st.Candidates[i].ThreadID] {
						st.Candidates[i].AlreadyImported = true
					}
				}
			}
		}
		s.host.InvalidateAllWindows()
	}
	s.host.ProviderSyncExternalThreads(agent, projectID, selectedIDs, onDone)
}
