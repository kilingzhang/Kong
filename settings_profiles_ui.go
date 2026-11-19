package main

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

const newCustomProfileSentinel = "__new__"

type executionProfilesSettingsState struct {
	requestedInitial   bool
	editingID          string
	draftID            string
	draftDriver        string
	draftProvider      string
	draftServerID      string
	draftModel         string
	draftEffort        string
	draftServiceTier   string
	draftDefaultSkills []string
	draftAppendPrompt  string
	draftHetero        bool
	draftFailover      string
	statusError        string
}

func defaultClientExecutionProfiles() []agentsvc.ExecutionProfile {
	return []agentsvc.ExecutionProfile{
		{
			ID:                 agentsvc.ProfileSlotInherit,
			ProviderInstanceID: "codex:default",
			Driver:             agentsvc.DriverCodex,
		},
		{
			ID:                 agentsvc.ProfileSlotPlanner,
			ProviderInstanceID: "claude:default",
			Driver:             agentsvc.DriverClaude,
			Model:              "claude-opus-4-6",
			Effort:             "high",
			FailoverChain:      []string{agentsvc.ProfileSlotExecutor},
		},
		{
			ID:                 agentsvc.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentsvc.DriverCodex,
			Model:              "gpt-5.3-codex-spark",
			Effort:             "low",
			ServiceTier:        "fast",
			FailoverChain:      []string{agentsvc.ProfileSlotPlanner},
		},
		{
			ID:                 agentsvc.ProfileSlotVerifier,
			ProviderInstanceID: "claude:default",
			Driver:             agentsvc.DriverClaude,
			Model:              "claude-sonnet-4-6",
			Effort:             "high",
			PreferHeteroAuthor: true,
			FailoverChain:      []string{agentsvc.ProfileSlotExecutor, agentsvc.ProfileSlotPlanner},
		},
		{
			ID:                 agentsvc.ProfileSlotResearcher,
			ProviderInstanceID: "claude:default",
			Driver:             agentsvc.DriverClaude,
			Model:              "claude-haiku-4-5",
			Effort:             "low",
			FailoverChain:      []string{agentsvc.ProfileSlotExecutor},
		},
	}
}

func (a *app) executionProfilesList() []agentsvc.ExecutionProfile {
	existing := a.agentProfiles()
	byID := make(map[string]agentsvc.ExecutionProfile, len(existing)+len(agentsvc.BuiltInProfileSlotIDs))
	for _, p := range defaultClientExecutionProfiles() {
		byID[p.ID] = p.Clone()
	}
	var customIDs []string
	for _, p := range existing {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		byID[id] = p.Clone()
		if !agentsvc.IsBuiltInProfileSlot(id) && !slices.Contains(customIDs, id) {
			customIDs = append(customIDs, id)
		}
	}
	slices.Sort(customIDs)
	out := make([]agentsvc.ExecutionProfile, 0, len(agentsvc.BuiltInProfileSlotIDs)+len(customIDs))
	for _, slot := range agentsvc.BuiltInProfileSlotIDs {
		if p, ok := byID[slot]; ok {
			out = append(out, p)
		}
	}
	for _, id := range customIDs {
		if p, ok := byID[id]; ok {
			out = append(out, p)
		}
	}
	return out
}

func (s *executionProfilesSettingsState) beginEdit(prof agentsvc.ExecutionProfile) {
	s.editingID = prof.ID
	s.draftID = prof.ID
	s.draftDriver = prof.Driver
	if s.draftDriver == "" {
		s.draftDriver = agentsvc.DriverCodex
	}
	s.draftProvider = prof.ProviderInstanceID
	s.draftServerID = prof.ServerID
	s.draftModel = prof.Model
	s.draftEffort = prof.Effort
	s.draftServiceTier = prof.ServiceTier
	if s.draftServiceTier == "" {
		s.draftServiceTier = "standard"
	}
	s.draftDefaultSkills = slices.Clone(prof.DefaultSkills)
	s.draftAppendPrompt = prof.AppendPrompt
	s.draftHetero = prof.PreferHeteroAuthor
	s.draftFailover = strings.Join(prof.FailoverChain, ", ")
	s.statusError = ""
}

func (s *executionProfilesSettingsState) beginCreate() {
	s.editingID = newCustomProfileSentinel
	s.draftID = ""
	s.draftDriver = agentsvc.DriverClaude
	s.draftProvider = "claude:default"
	s.draftServerID = ""
	s.draftModel = "claude-sonnet-4-6"
	s.draftEffort = "medium"
	s.draftServiceTier = "standard"
	s.draftDefaultSkills = nil
	s.draftAppendPrompt = ""
	s.draftHetero = false
	s.draftFailover = agentsvc.ProfileSlotExecutor
	s.statusError = ""
}

func (s *executionProfilesSettingsState) cancelEdit() {
	s.editingID = ""
	s.statusError = ""
}

func parseFailoverChainInput(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		if id == "" || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

func executionProfileSlotTitle(tx locales.Messages, id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case agentsvc.ProfileSlotInherit:
		return tx.SchedProfilesSlotInherit()
	case agentsvc.ProfileSlotPlanner:
		return tx.SchedProfilesSlotPlanner()
	case agentsvc.ProfileSlotExecutor:
		return tx.SchedProfilesSlotExecutor()
	case agentsvc.ProfileSlotVerifier:
		return tx.SchedProfilesSlotVerifier()
	case agentsvc.ProfileSlotResearcher:
		return tx.SchedProfilesSlotResearcher()
	default:
		return id
	}
}

func executionProfileSlotDesc(tx locales.Messages, id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case agentsvc.ProfileSlotInherit:
		return tx.SchedProfilesSlotInheritDesc()
	case agentsvc.ProfileSlotPlanner:
		return tx.SchedProfilesSlotPlannerDesc()
	case agentsvc.ProfileSlotExecutor:
		return tx.SchedProfilesSlotExecutorDesc()
	case agentsvc.ProfileSlotVerifier:
		return tx.SchedProfilesSlotVerifierDesc()
	case agentsvc.ProfileSlotResearcher:
		return tx.SchedProfilesSlotResearcherDesc()
	default:
		return ""
	}
}

func executionProfileSummary(prof agentsvc.ExecutionProfile) string {
	parts := make([]string, 0, 5)
	if prof.Driver != "" {
		parts = append(parts, prof.Driver)
	}
	if prof.Model != "" {
		parts = append(parts, prof.Model)
	}
	if prof.Effort != "" {
		parts = append(parts, prof.Effort)
	}
	if strings.EqualFold(prof.ServiceTier, "fast") {
		parts = append(parts, "fast")
	}
	if len(prof.FailoverChain) > 0 {
		parts = append(parts, "→ "+strings.Join(prof.FailoverChain, ", "))
	}
	return strings.Join(parts, " · ")
}

func (a *app) commitExecutionProfileDraft() {
	ps := &a.settings.profiles
	id := strings.TrimSpace(ps.draftID)
	if ps.editingID != newCustomProfileSentinel {
		id = ps.editingID
	}
	if id == "" {
		ps.statusError = a.msg().SchedProfilesErrorIDRequired()
		return
	}
	prof := agentsvc.ExecutionProfile{
		ID:                 id,
		ProviderInstanceID: strings.TrimSpace(ps.draftProvider),
		Driver:             strings.TrimSpace(ps.draftDriver),
		ServerID:           strings.TrimSpace(ps.draftServerID),
		Model:              strings.TrimSpace(ps.draftModel),
		Effort:             strings.TrimSpace(ps.draftEffort),
		ServiceTier:        strings.TrimSpace(ps.draftServiceTier),
		DefaultSkills:      slices.Clone(ps.draftDefaultSkills),
		AppendPrompt:       ps.draftAppendPrompt,
		PreferHeteroAuthor: ps.draftHetero,
		FailoverChain:      parseFailoverChainInput(ps.draftFailover),
	}
	if prof.ProviderInstanceID == "" && prof.Driver != "" {
		prof.ProviderInstanceID = prof.Driver + ":default"
	}
	ps.editingID = ""
	ps.statusError = ""
	a.agentUpsertProfile(localServerID, prof, func(_ agentsvc.ExecutionProfile, err error) {
		if err != nil {
			a.settings.profiles.statusError = err.Error()
			a.invalidateAllWindows()
		}
	})
}

func (a *app) executionProfilesSettingsSection(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	ps := &a.settings.profiles
	if !ps.requestedInitial && len(a.agent.profiles) == 0 && len(a.agent.index.Profiles) == 0 {
		ps.requestedInitial = true
		a.agentListProfiles(localServerID, nil)
	}

	allProfiles := a.executionProfilesList()
	var builtIn, custom []agentsvc.ExecutionProfile
	for _, prof := range allProfiles {
		if agentsvc.IsBuiltInProfileSlot(prof.ID) {
			builtIn = append(builtIn, prof)
		} else {
			custom = append(custom, prof)
		}
	}

	settingsHeading(c, p, tx.SchedProfilesHeading(), false)
	settingsFootnote(c, p, tx.SchedProfilesDesc())

	// Built-in 5 slots card.
	settingsHeading(c, p, tx.SchedProfilesBuiltInHeading())
	settingsCard(c, card, func() {
		for i, prof := range builtIn {
			if i > 0 {
				ui.Box(c).FillWidth().Height(1).Background(p.Border)
			}
			a.renderExecutionProfileRow(c, p, tx, prof, false)
		}
	})
	settingsFootnote(c, p, tx.SchedProfilesPermissionNote())

	// Custom profiles card.
	ui.Row(c.Key("sched-profiles-custom-hdr")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(16, 0, 6, 0).Children(func() {
		ui.Text(c, tx.SchedProfilesCustomHeading()).FontSize(13).FontWeight(600).TextColor(p.Text)
		addBtn := ui.Button(c.Key("profile-add-custom"), tx.SchedProfilesAddAction()).
			Height(26).Padding(0, 10).Radius(6).FontSize(12)
		addBtn.OnClick(func() {
			ps.beginCreate()
		})
	})
	settingsCard(c, card, func() {
		if len(custom) == 0 && ps.editingID != newCustomProfileSentinel {
			ui.Row(c.Key("sched-profiles-custom-empty")).FillWidth().Padding(12, 14).Children(func() {
				ui.Text(c, tx.SchedProfilesCustomEmpty()).FontSize(12.5).TextColor(p.Muted)
			})
		}
		for i, prof := range custom {
			if i > 0 {
				ui.Box(c).FillWidth().Height(1).Background(p.Border)
			}
			a.renderExecutionProfileRow(c, p, tx, prof, true)
		}
		if ps.editingID == newCustomProfileSentinel {
			if len(custom) > 0 {
				ui.Box(c).FillWidth().Height(1).Background(p.Border)
			}
			a.renderExecutionProfileEditor(c, p, tx, true)
		}
	})
	if ps.statusError != "" {
		ui.Text(c, ps.statusError).FontSize(12).TextColor(p.Danger).Padding(6, 4, 0, 4)
	}
}

func (a *app) renderExecutionProfileRow(c *ui.Context, p uiPalette, tx locales.Messages, prof agentsvc.ExecutionProfile, deletable bool) {
	ps := &a.settings.profiles
	title := executionProfileSlotTitle(tx, prof.ID)
	desc := executionProfileSlotDesc(tx, prof.ID)
	summary := executionProfileSummary(prof)
	if desc != "" && summary != "" {
		desc = desc + " · " + summary
	} else if desc == "" {
		desc = summary
	}

	settingsRow(c.Key("profile-row-"+prof.ID), p, title, desc, func() {
		ui.Row(c.Key("profile-actions-"+prof.ID)).Gap(6).AlignItems(ui.Center).Children(func() {
			if prof.PreferHeteroAuthor {
				ui.Box(c.Key("profile-hetero-badge-"+prof.ID)).Padding(2, 6).Radius(4).
					Background(p.Accent.Alpha(0.14)).Children(func() {
					ui.Text(c, tx.SchedProfilesHeteroBadge()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
			}
			editBtn := ui.Button(c.Key("profile-edit-"+prof.ID), tx.SchedProfilesEditAction()).
				Height(24).Padding(0, 9).Radius(6).FontSize(12)
			editBtn.OnClick(func() {
				if ps.editingID == prof.ID {
					ps.cancelEdit()
				} else {
					ps.beginEdit(prof)
				}
			})
			if deletable {
				delBtn := ui.Button(c.Key("profile-delete-"+prof.ID), tx.SchedProfilesDeleteAction()).
					Height(24).Padding(0, 9).Radius(6).FontSize(12)
				delBtn.OnClick(func() {
					if ps.editingID == prof.ID {
						ps.cancelEdit()
					}
					a.agentDeleteProfile(localServerID, prof.ID, func(err error) {
						if err != nil {
							a.settings.profiles.statusError = err.Error()
							a.invalidateAllWindows()
						}
					})
				})
			}
		})
	})
	if ps.editingID == prof.ID {
		a.renderExecutionProfileEditor(c, p, tx, false)
	}
}

func (a *app) renderExecutionProfileEditor(c *ui.Context, p uiPalette, tx locales.Messages, isNew bool) {
	ps := &a.settings.profiles
	ui.Column(c.Key("profile-editor-"+ps.editingID)).FillWidth().Padding(10, 14, 14, 14).Gap(8).
		Background(p.SurfaceSubtle.Mix(p.Text, 0.03)).Children(func() {
		if isNew {
			ui.Row(c.Key("profile-edit-id-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldID()).FontSize(12).TextColor(p.Muted).Width(116)
				ui.TextInput(c.Key("profile-edit-id-input"), &ps.draftID).
					Placeholder(tx.SchedProfilesFieldIDPlaceholder()).
					Height(28).Grow(1).FontSize(12.5).Radius(6)
			})
		}

		// Driver / Engine selector.
		ui.Row(c.Key("profile-edit-driver-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldDriver()).FontSize(12).TextColor(p.Muted).Width(116)
			drivers := []struct {
				id    string
				label string
			}{
				{agentsvc.DriverCodex, tx.SchedProfilesDriverCodex()},
				{agentsvc.DriverClaude, tx.SchedProfilesDriverClaude()},
				{agentsvc.DriverACP, tx.SchedProfilesDriverACP()},
				{agentsvc.DriverRemote, tx.SchedProfilesDriverRemote()},
			}
			ui.Row(c.Key("profile-edit-driver-opts")).Gap(4).Children(func() {
				for _, d := range drivers {
					active := strings.EqualFold(ps.draftDriver, d.id)
					btn := ui.ButtonBase(c.Key("profile-driver-"+d.id)).
						Height(26).Padding(0, 10).Radius(6).Center().Label(d.label).AccessSelected(active)
					if active {
						btn.Background(p.Accent.Alpha(0.18)).Border(1, p.Accent.Alpha(0.5))
					} else if btn.Hovered() {
						btn.Background(p.Hover)
					} else {
						btn.Border(1, p.Border)
					}
					btn.Children(func() {
						col := p.Text
						if active {
							col = p.Accent
						}
						ui.Text(c, d.label).FontSize(12).FontWeight(500).TextColor(col).SingleLine()
					})
					driverID := d.id
					btn.OnClick(func() {
						ps.draftDriver = driverID
						if ps.draftProvider == "" || strings.HasSuffix(ps.draftProvider, ":default") {
							ps.draftProvider = driverID + ":default"
						}
					})
				}
			})
		})

		// Provider instance.
		ui.Row(c.Key("profile-edit-provider-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldProvider()).FontSize(12).TextColor(p.Muted).Width(116)
			ui.TextInput(c.Key("profile-edit-provider-input"), &ps.draftProvider).
				Height(28).Grow(1).FontSize(12.5).Radius(6)
		})

		// Remote ServerID (shown when Remote engine is selected or ServerID is configured).
		if strings.EqualFold(ps.draftDriver, agentsvc.DriverRemote) || strings.TrimSpace(ps.draftServerID) != "" {
			ui.Row(c.Key("profile-edit-server-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldServerID()).FontSize(12).TextColor(p.Muted).Width(116)
				ui.TextInput(c.Key("profile-edit-server-input"), &ps.draftServerID).
					Placeholder(tx.SchedProfilesFieldServerIDPlaceholder()).
					Height(28).Grow(1).FontSize(12.5).Radius(6)
			})
		}

		// Model.
		ui.Row(c.Key("profile-edit-model-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldModel()).FontSize(12).TextColor(p.Muted).Width(116)
			ui.TextInput(c.Key("profile-edit-model-input"), &ps.draftModel).
				Placeholder(tx.SchedProfilesFieldModelPlaceholder()).
				Height(28).Grow(1).FontSize(12.5).Radius(6)
		})

		// Effort + Service Tier.
		ui.Row(c.Key("profile-edit-effort-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldEffort()).FontSize(12).TextColor(p.Muted).Width(116)
			efforts := []string{"", "low", "medium", "high", "xhigh", "max"}
			ui.Row(c.Key("profile-edit-effort-opts")).Gap(4).Children(func() {
				for _, ef := range efforts {
					keyName := ef
					label := ef
					if label == "" {
						keyName = "auto"
						label = tx.SchedProfilesEffortAuto()
					}
					active := strings.EqualFold(ps.draftEffort, ef)
					btn := ui.ButtonBase(c.Key("profile-effort-"+keyName)).
						Height(24).Padding(0, 8).Radius(5).Center().Label(label).AccessSelected(active)
					if active {
						btn.Background(p.Accent.Alpha(0.18)).Border(1, p.Accent.Alpha(0.5))
					} else {
						btn.Border(1, p.Border)
					}
					btn.Children(func() {
						ui.Text(c, label).FontSize(11.5).TextColor(p.Text).SingleLine()
					})
					val := ef
					btn.OnClick(func() {
						ps.draftEffort = val
					})
				}
			})
		})

		ui.Row(c.Key("profile-edit-tier-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldServiceTier()).FontSize(12).TextColor(p.Muted).Width(116)
			tiers := []struct {
				id    string
				label string
			}{
				{"standard", tx.SchedProfilesTierStandard()},
				{"fast", tx.SchedProfilesTierFast()},
			}
			ui.Row(c.Key("profile-edit-tier-opts")).Gap(4).Children(func() {
				for _, tr := range tiers {
					active := strings.EqualFold(ps.draftServiceTier, tr.id) || (ps.draftServiceTier == "" && tr.id == "standard")
					btn := ui.ButtonBase(c.Key("profile-tier-"+tr.id)).
						Height(24).Padding(0, 10).Radius(5).Center().Label(tr.label).AccessSelected(active)
					if active {
						btn.Background(p.Accent.Alpha(0.18)).Border(1, p.Accent.Alpha(0.5))
					} else {
						btn.Border(1, p.Border)
					}
					btn.Children(func() {
						ui.Text(c, tr.label).FontSize(11.5).TextColor(p.Text).SingleLine()
					})
					tierID := tr.id
					btn.OnClick(func() {
						ps.draftServiceTier = tierID
					})
				}
			})
		})

		// PreferHeteroAuthor toggle.
		ui.Row(c.Key("profile-edit-hetero-row")).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldHetero()).FontSize(12.5).TextColor(p.Text)
				ui.Text(c, tx.SchedProfilesFieldHeteroDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			settingsSwitch(c.Key("profile-edit-hetero-switch"), &ps.draftHetero).Label(tx.SchedProfilesFieldHetero())
		})

		// FailoverChain list.
		ui.Row(c.Key("profile-edit-failover-row")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldFailover()).FontSize(12).TextColor(p.Muted).Width(116)
			ui.TextInput(c.Key("profile-edit-failover-input"), &ps.draftFailover).
				Placeholder(tx.SchedProfilesFieldFailoverPlaceholder()).
				Height(28).Grow(1).FontSize(12.5).Radius(6)
		})

		// Save / Cancel.
		ui.Row(c.Key("profile-edit-footer")).FillWidth().Gap(8).Justify(ui.End).Children(func() {
			cancelBtn := ui.Button(c.Key("profile-edit-cancel"), tx.SchedProfilesCancelAction()).
				Height(26).Padding(0, 12).Radius(6).FontSize(12)
			cancelBtn.OnClick(func() {
				ps.cancelEdit()
			})
			saveBtn := ui.Button(c.Key("profile-edit-save"), tx.SchedProfilesSaveAction()).
				Height(26).Padding(0, 12).Radius(6).FontSize(12)
			saveBtn.OnClick(func() {
				a.commitExecutionProfileDraft()
			})
		})
	})
}
