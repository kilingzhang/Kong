package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

const newCustomProfileSentinel = "__new__"

var (
	profileDisclosureClosedIcon = iconRef{symbol: "chevron.right", weight: sfsymbols.Medium}
	profileDisclosureOpenIcon   = iconRef{symbol: "chevron.down", weight: sfsymbols.Medium}
)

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
	draftEffortSeg     int
	draftTierSeg       int
	statusError        string
}

func defaultClientExecutionProfiles() []agentsvc.ExecutionProfile {
	return []agentsvc.ExecutionProfile{
		{
			ID:                 agentsvc.ProfileSlotInherit,
			ProviderInstanceID: "",
			Driver:             "",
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

func profileEngineIconKey(prof agentsvc.ExecutionProfile) string {
	switch strings.ToLower(strings.TrimSpace(prof.Driver)) {
	case agentsvc.DriverClaude:
		return "claude"
	case agentsvc.DriverACP:
		if strings.Contains(strings.ToLower(prof.ProviderInstanceID), "antigravity") {
			return agentsvc.EngineAntigravity
		}
		return agentsvc.EngineAntigravity
	default:
		return agentsvc.EngineCodex
	}
}

func profileDriverOptions(tx locales.Messages) []selectOption {
	return []selectOption{
		{Value: agentsvc.DriverCodex, Label: tx.SchedProfilesDriverCodex()},
		{Value: agentsvc.DriverClaude, Label: tx.SchedProfilesDriverClaude()},
		{Value: agentsvc.DriverACP, Label: tx.SchedProfilesDriverACP()},
		{Value: agentsvc.DriverRemote, Label: tx.SchedProfilesDriverRemote()},
	}
}

func defaultModelForProfileDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverClaude:
		return "claude-sonnet-4-6"
	case agentsvc.DriverCodex:
		return "gpt-5.4"
	case agentsvc.DriverACP:
		return ""
	default:
		return ""
	}
}

func (a *app) profileModelOptions(tx locales.Messages, driver, currentModel string) []selectOption {
	seen := make(map[string]bool)
	opts := make([]selectOption, 0, 8)
	add := func(val, label string) {
		v := strings.TrimSpace(val)
		if seen[v] {
			return
		}
		seen[v] = true
		if label == "" {
			label = v
		}
		opts = append(opts, selectOption{Value: v, Label: label})
	}

	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverCodex:
		for _, opt := range a.agentModelSelectOptions(tx) {
			add(opt.Value, opt.Label)
		}
		add("gpt-5.4", "GPT-5.4")
		add("gpt-5.3-codex-spark", "GPT-5.3 Codex Spark")
	case agentsvc.DriverClaude:
		add("", tx.AgentModelDefault())
		add("claude-opus-4-6", "Claude Opus 4.6")
		add("claude-sonnet-4-6", "Claude Sonnet 4.6")
		add("claude-haiku-4-5", "Claude Haiku 4.5")
	case agentsvc.DriverACP:
		for _, opt := range a.modelSelectOptionsForEngine(tx, localServerID, agentsvc.EngineAntigravity) {
			add(opt.Value, opt.Label)
		}
	default:
		add("", tx.AgentModelDefault())
	}

	cur := strings.TrimSpace(currentModel)
	if cur != "" && !seen[cur] {
		add(cur, cur)
	}
	return opts
}

func (a *app) upsertProfileImmediate(prof agentsvc.ExecutionProfile) {
	if prof.ProviderInstanceID == "" && prof.Driver != "" {
		prof.ProviderInstanceID = prof.Driver + ":default"
	}
	a.settings.profiles.statusError = ""
	a.agentUpsertProfile(localServerID, prof, func(_ agentsvc.ExecutionProfile, err error) {
		if err != nil {
			a.settings.profiles.statusError = err.Error()
			a.invalidateAllWindows()
		}
	})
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
				settingsRule(c, p)
			}
			a.renderExecutionProfileRow(c, p, tx, prof, allProfiles, false)
		}
	})
	settingsFootnote(c, p, tx.SchedProfilesPermissionNote())

	// Custom profiles card with right-aligned Add Profile action.
	ui.Row(c.Key("sched-profiles-custom-hdr")).FillWidth().AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(20, 0, 8, 0).Children(func() {
		ui.Text(c, tx.SchedProfilesCustomHeading()).FontSize(13).FontWeight(600).TextColor(p.Text)
		settingsButton(c, "profile-add-custom", p, tx.SchedProfilesAddAction()).OnClick(func() {
			if ps.editingID == newCustomProfileSentinel {
				ps.cancelEdit()
			} else {
				ps.beginCreate()
			}
		})
	})
	settingsCard(c, card, func() {
		if len(custom) == 0 && ps.editingID != newCustomProfileSentinel {
			ui.Row(c.Key("sched-profiles-custom-empty")).FillWidth().Padding(14, 16).Children(func() {
				ui.Text(c, tx.SchedProfilesCustomEmpty()).FontSize(12.5).TextColor(p.Muted)
			})
		}
		for i, prof := range custom {
			if i > 0 {
				settingsRule(c, p)
			}
			a.renderExecutionProfileRow(c, p, tx, prof, allProfiles, true)
		}
		if ps.editingID == newCustomProfileSentinel {
			if len(custom) > 0 {
				settingsRule(c, p)
			}
			a.renderExecutionProfileEditor(c, p, tx, allProfiles, true, false)
		}
	})
	if ps.statusError != "" {
		ui.Text(c, ps.statusError).FontSize(12).TextColor(p.Danger).Padding(6, 4, 0, 4)
	}
}

func (a *app) renderExecutionProfileRow(c *ui.Context, p uiPalette, tx locales.Messages, prof agentsvc.ExecutionProfile, allProfiles []agentsvc.ExecutionProfile, deletable bool) {
	ps := &a.settings.profiles
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	title := executionProfileSlotTitle(tx, prof.ID)
	desc := executionProfileSlotDesc(tx, prof.ID)
	isInherit := strings.EqualFold(prof.ID, agentsvc.ProfileSlotInherit)
	expanded := ps.editingID == prof.ID

	if desc == "" {
		var meta []string
		if prof.Effort != "" {
			meta = append(meta, agentEffortLabel(tx, prof.Effort))
		}
		if len(prof.FailoverChain) > 0 {
			names := make([]string, 0, len(prof.FailoverChain))
			for _, id := range prof.FailoverChain {
				names = append(names, executionProfileSlotTitle(tx, id))
			}
			meta = append(meta, "→ "+strings.Join(names, ", "))
		}
		desc = strings.Join(meta, " · ")
	}

	ui.Row(c.Key("profile-row-"+prof.ID)).FillWidth().Padding(11, 14).Gap(10).AlignItems(ui.Center).MinWidth(0).Children(func() {
		// Engine / role icon tile.
		ui.Box(c.Key("profile-icon-"+prof.ID)).Size(26, 26).Radius(7).Shrink(0).Center().
			Background(p.Text.Alpha(0.055)).Children(func() {
			if isInherit {
				agentForkIcon.standardView(c, p.Muted)
			} else {
				engineBrandIcon(profileEngineIconKey(prof)).standardView(c, p.Text)
			}
		})

		// Title + compact badges + clean role description.
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).MinWidth(0).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				if prof.PreferHeteroAuthor {
					ui.Box(c.Key("profile-hetero-badge-"+prof.ID)).Padding(1.5, 6).Radius(4).Shrink(0).
						Background(p.Accent.Alpha(0.12)).Children(func() {
						ui.Text(c, tx.SchedProfilesHeteroBadge()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
				}
				if strings.EqualFold(prof.ServiceTier, "fast") {
					ui.Box(c.Key("profile-fast-badge-"+prof.ID)).Padding(1.5, 5.5).Radius(4).Shrink(0).
						Background(p.Text.Alpha(0.06)).Children(func() {
						ui.Text(c, tx.SchedProfilesTierFast()).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
					})
				}
			})
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})

		// Right-side direct controls.
		if isInherit {
			ui.Box(c.Key("profile-inherit-pill")).Padding(4, 10).Radius(6).Shrink(0).
				Background(p.Text.Alpha(0.045)).Children(func() {
				ui.Text(c, tx.SchedProfilesInheritFollows()).FontSize(12).TextColor(p.Muted).SingleLine()
			})
			return
		}

		ui.Row(c.Key("profile-actions-"+prof.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			// Inline Engine selector (saves immediately on change).
			driverVal := prof.Driver
			if driverVal == "" {
				driverVal = agentsvc.DriverCodex
			}
			driverOpts := profileDriverOptions(tx)
			profCopyForDriver := prof.Clone()
			settingsSelect(c.Key("profile-inline-driver-"+prof.ID), &driverVal, driverOpts).
				Width(92).Label(title + " " + tx.SchedProfilesFieldDriver()).
				OnChange(func() {
					if strings.EqualFold(driverVal, profCopyForDriver.Driver) {
						return
					}
					next := profCopyForDriver.Clone()
					next.Driver = driverVal
					if next.ProviderInstanceID == "" || strings.HasSuffix(next.ProviderInstanceID, ":default") {
						next.ProviderInstanceID = driverVal + ":default"
					}
					next.Model = defaultModelForProfileDriver(driverVal)
					if ps.editingID == next.ID {
						ps.draftDriver = next.Driver
						ps.draftProvider = next.ProviderInstanceID
						ps.draftModel = next.Model
					}
					a.upsertProfileImmediate(next)
				})

			// Inline Model selector (saves immediately on change).
			modelVal := prof.Model
			modelOpts := a.profileModelOptions(tx, driverVal, modelVal)
			profCopyForModel := prof.Clone()
			settingsSelect(c.Key("profile-inline-model-"+prof.ID), &modelVal, modelOpts).
				Width(182).Label(title + " " + tx.SchedProfilesFieldModel()).
				OnChange(func() {
					if modelVal == profCopyForModel.Model {
						return
					}
					next := profCopyForModel.Clone()
					next.Model = modelVal
					if ps.editingID == next.ID {
						ps.draftModel = next.Model
					}
					a.upsertProfileImmediate(next)
				})

			// Disclosure chevron button for advanced details (effort, tier, failover, hetero, server).
			toggle := ui.ButtonBase(c.Key("profile-edit-"+prof.ID)).
				Size(26, 26).Radius(7).Center().Shrink(0).
				Label(tx.SchedProfilesEditAction()).Tooltip(tx.SchedProfilesEditAction()).
				AccessSelected(expanded)
			toggleFill := settingsButtonFill(t, segmentColor, toggle.Hovered(), toggle.Pressed())
			if expanded {
				toggleFill = p.Accent.Alpha(0.14)
				toggle.Border(1, p.Accent.Alpha(0.35))
			} else {
				toggle.Border(1, t.Text.Alpha(0.12))
			}
			toggle.Background(toggleFill).Children(func() {
				if expanded {
					profileDisclosureOpenIcon.standardView(c, p.Accent)
				} else {
					profileDisclosureClosedIcon.standardView(c, p.Muted)
				}
			}).OnClick(func() {
				if expanded {
					ps.cancelEdit()
				} else {
					ps.beginEdit(prof)
				}
			})
		})
	})

	if expanded {
		a.renderExecutionProfileEditor(c, p, tx, allProfiles, false, deletable)
	}
}

func (a *app) renderExecutionProfileEditor(c *ui.Context, p uiPalette, tx locales.Messages, allProfiles []agentsvc.ExecutionProfile, isNew, deletable bool) {
	ps := &a.settings.profiles
	settingsRule(c, p)
	ui.Column(c.Key("profile-editor-"+ps.editingID)).FillWidth().Padding(12, 16, 14, 16).Gap(10).
		Background(p.Text.Alpha(0.025)).Children(func() {
		if isNew {
			// Profile ID.
			ui.Row(c.Key("profile-edit-id-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldID()).FontSize(12).TextColor(p.Muted).Width(116)
				ui.TextInput(c.Key("profile-edit-id-input"), &ps.draftID).
					Placeholder(tx.SchedProfilesFieldIDPlaceholder()).
					Height(28).Grow(1).FontSize(12.5).Radius(6)
			})

			// Engine & Model pickers for new profile.
			ui.Row(c.Key("profile-edit-driver-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldDriver()).FontSize(12).TextColor(p.Muted).Width(116)
				ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Children(func() {
					driverOpts := profileDriverOptions(tx)
					settingsSelect(c.Key("profile-new-driver-select"), &ps.draftDriver, driverOpts).
						MinWidth(108).Label(tx.SchedProfilesFieldDriver()).
						OnChange(func() {
							if ps.draftProvider == "" || strings.HasSuffix(ps.draftProvider, ":default") {
								ps.draftProvider = ps.draftDriver + ":default"
							}
							ps.draftModel = defaultModelForProfileDriver(ps.draftDriver)
						})
					modelOpts := a.profileModelOptions(tx, ps.draftDriver, ps.draftModel)
					settingsSelect(c.Key("profile-new-model-select"), &ps.draftModel, modelOpts).
						MinWidth(180).Grow(1).Label(tx.SchedProfilesFieldModel())
				})
			})
		}

		// Reasoning Effort native segmented control (use compact "XHigh" label so all 6 segments never clip).
		effortVals := []string{"", "low", "medium", "high", "xhigh", "max"}
		xhighLabel := agentEffortLabel(tx, "xhigh")
		if strings.EqualFold(xhighLabel, "Extra High") {
			xhighLabel = "XHigh"
		}
		effortLabels := []string{
			tx.SchedProfilesEffortAuto(),
			agentEffortLabel(tx, "low"),
			agentEffortLabel(tx, "medium"),
			agentEffortLabel(tx, "high"),
			xhighLabel,
			agentEffortLabel(tx, "max"),
		}
		ps.draftEffortSeg = 0
		for i, v := range effortVals {
			if strings.EqualFold(ps.draftEffort, v) {
				ps.draftEffortSeg = i
				break
			}
		}
		ui.Row(c.Key("profile-edit-effort-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldEffort()).FontSize(12).TextColor(p.Muted).Width(116)
			a.segmented(c.Key("profile-effort-seg"), &ps.draftEffortSeg, effortLabels...).
				Grow(1).Label(tx.SchedProfilesFieldEffort()).
				OnChange(func() {
					if ps.draftEffortSeg >= 0 && ps.draftEffortSeg < len(effortVals) {
						ps.draftEffort = effortVals[ps.draftEffortSeg]
					}
				})
		})

		// Service Tier native segmented control.
		ps.draftTierSeg = 0
		if strings.EqualFold(ps.draftServiceTier, "fast") {
			ps.draftTierSeg = 1
		}
		ui.Row(c.Key("profile-edit-tier-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldServiceTier()).FontSize(12).TextColor(p.Muted).Width(116)
			a.segmented(c.Key("profile-tier-seg"), &ps.draftTierSeg, tx.SchedProfilesTierStandard(), tx.SchedProfilesTierFast()).
				Width(200).Label(tx.SchedProfilesFieldServiceTier()).
				OnChange(func() {
					if ps.draftTierSeg == 1 {
						ps.draftServiceTier = "fast"
					} else {
						ps.draftServiceTier = "standard"
					}
				})
		})

		// Interactive Failover Chain chips (ordered: active sequence 1, 2, ... first, then remaining candidates).
		activeFailover := parseFailoverChainInput(ps.draftFailover)
		orderedCands := make([]string, 0, len(allProfiles))
		for _, id := range activeFailover {
			if !strings.EqualFold(id, ps.editingID) && !strings.EqualFold(id, agentsvc.ProfileSlotInherit) {
				orderedCands = append(orderedCands, id)
			}
		}
		for _, cand := range allProfiles {
			if strings.EqualFold(cand.ID, ps.editingID) || strings.EqualFold(cand.ID, agentsvc.ProfileSlotInherit) {
				continue
			}
			if !slices.Contains(orderedCands, cand.ID) {
				orderedCands = append(orderedCands, cand.ID)
			}
		}
		ui.Row(c.Key("profile-edit-failover-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesFieldFailover()).FontSize(12).TextColor(p.Muted).Width(116)
			ui.Row(c.Key("profile-failover-chips")).Gap(6).Wrap().Grow(1).MinWidth(0).Children(func() {
				for _, cid := range orderedCands {
					pos := slices.Index(activeFailover, cid)
					selected := pos >= 0
					chipLabel := executionProfileSlotTitle(tx, cid)
					if selected {
						chipLabel = fmt.Sprintf("%d · %s", pos+1, chipLabel)
					}
					chip := ui.ButtonBase(c.Key("profile-failover-"+cid)).
						Height(24).Padding(0, 9).Radius(6).Center().
						Label(chipLabel).AccessSelected(selected)
					if selected {
						chip.Background(p.Accent.Alpha(0.14)).Border(1, p.Accent.Alpha(0.45))
					} else if chip.Hovered() {
						chip.Background(p.Hover).Border(1, p.Border)
					} else {
						chip.Border(1, p.Border)
					}
					chip.Children(func() {
						col := p.Muted
						if selected {
							col = p.Accent
						}
						ui.Text(c, chipLabel).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
					}).OnClick(func() {
						cur := parseFailoverChainInput(ps.draftFailover)
						if idx := slices.Index(cur, cid); idx >= 0 {
							cur = append(cur[:idx], cur[idx+1:]...)
						} else {
							cur = append(cur, cid)
						}
						ps.draftFailover = strings.Join(cur, ", ")
					})
				}
			})
		})

		// Custom Model ID & Provider Instance (compact advanced inputs).
		ui.Row(c.Key("profile-edit-model-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SchedProfilesCustomModelField()).FontSize(12).TextColor(p.Muted).Width(116)
			ui.TextInput(c.Key("profile-edit-model-input"), &ps.draftModel).
				Placeholder(tx.SchedProfilesFieldModelPlaceholder()).
				Height(26).Grow(1).FontSize(12).Radius(6)
			ui.Text(c, tx.SchedProfilesFieldProvider()).FontSize(12).TextColor(p.Muted).Shrink(0)
			ui.TextInput(c.Key("profile-edit-provider-input"), &ps.draftProvider).
				Height(26).Width(140).FontSize(12).Radius(6)
		})

		// Remote ServerID (shown when Remote engine is selected or ServerID is configured).
		if strings.EqualFold(ps.draftDriver, agentsvc.DriverRemote) || strings.TrimSpace(ps.draftServerID) != "" {
			ui.Row(c.Key("profile-edit-server-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldServerID()).FontSize(12).TextColor(p.Muted).Width(116)
				ui.TextInput(c.Key("profile-edit-server-input"), &ps.draftServerID).
					Placeholder(tx.SchedProfilesFieldServerIDPlaceholder()).
					Height(26).Grow(1).FontSize(12).Radius(6)
			})
		}

		// PreferHeteroAuthor switch.
		ui.Row(c.Key("profile-edit-hetero-row")).FillWidth().Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(2, 0, 0, 0).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldHetero()).FontSize(12.5).TextColor(p.Text)
				ui.Text(c, tx.SchedProfilesFieldHeteroDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			settingsSwitch(c.Key("profile-edit-hetero-switch"), &ps.draftHetero).Label(tx.SchedProfilesFieldHetero())
		})

		// Footer: Delete (left, if custom) + Cancel & Save (right).
		ui.Row(c.Key("profile-edit-footer")).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(4, 0, 0, 0).Children(func() {
			if deletable && !isNew {
				delID := ps.editingID
				settingsDangerButton(c, "profile-delete-"+delID, p, tx.SchedProfilesDeleteAction()).OnClick(func() {
					ps.cancelEdit()
					a.agentDeleteProfile(localServerID, delID, func(err error) {
						if err != nil {
							a.settings.profiles.statusError = err.Error()
							a.invalidateAllWindows()
						}
					})
				})
			} else {
				ui.Box(c).Size(1, 1)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				settingsButton(c, "profile-edit-cancel", p, tx.SchedProfilesCancelAction()).OnClick(func() {
					ps.cancelEdit()
				})
				settingsPrimaryButton(c, "profile-edit-save", p, tx.SchedProfilesSaveAction()).OnClick(func() {
					a.commitExecutionProfileDraft()
				})
			})
		})
	})
}
