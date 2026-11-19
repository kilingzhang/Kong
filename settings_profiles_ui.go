package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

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
	newDrawerOpen      bool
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

	// Shared Model·Effort·Fast·Agent popover state (one open at a time across rows).
	pickerOpenID         string
	pickerOpenedAt       time.Time
	pickerStageChangedAt time.Time
	pickerListOpen       bool
	pickerQuery          string
	pickerScope          string
	pickerFavOnly        bool
	pickerExpanded       bool
	pickerSlider         agentEffortSliderState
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
	s.newDrawerOpen = false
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
	s.newDrawerOpen = false
	s.statusError = ""
}

func (s *executionProfilesSettingsState) closePicker() {
	s.pickerOpenID = ""
	s.pickerListOpen = false
	s.pickerQuery = ""
	s.pickerExpanded = false
	s.pickerOpenedAt = time.Time{}
	s.pickerStageChangedAt = time.Time{}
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

func profileEngineIconKey(driver, providerInstance string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverClaude:
		return "claude"
	case agentsvc.DriverACP:
		return agentsvc.EngineAntigravity
	default:
		return agentsvc.EngineCodex
	}
}

func profileScopeForDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverClaude:
		return agentsvc.DriverClaude
	case agentsvc.DriverACP:
		return agentsvc.EngineAntigravity
	case agentsvc.DriverRemote:
		return agentsvc.DriverRemote
	default:
		return agentsvc.DriverCodex
	}
}

func (a *app) profileModelDisplayName(tx locales.Messages, driver, model string) string {
	cur := strings.TrimSpace(model)
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverCodex:
		for _, opt := range a.agentModelSelectOptions(tx) {
			if opt.Value == cur && cur != "" {
				return opt.Label
			}
		}
		switch cur {
		case "gpt-5.4":
			return "GPT-5.4"
		case "gpt-5.3-codex-spark":
			return "GPT-5.3 Codex Spark"
		}
	case agentsvc.DriverClaude:
		switch cur {
		case "claude-opus-4-6":
			return "Claude Opus 4.6"
		case "claude-sonnet-4-6":
			return "Claude Sonnet 4.6"
		case "claude-haiku-4-5":
			return "Claude Haiku 4.5"
		}
	case agentsvc.DriverACP:
		for _, opt := range a.modelSelectOptionsForEngine(tx, localServerID, agentsvc.EngineAntigravity) {
			if opt.Value == cur && cur != "" {
				return opt.Label
			}
		}
	}
	if cur != "" {
		return cur
	}
	return tx.AgentModelDefault()
}

func (a *app) profileEffortOptions(tx locales.Messages, driver, model string) []selectOption {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverCodex:
		if opts := a.effortSelectOptionsForEngine(tx, localServerID, agentsvc.EngineCodex, model); len(opts) > 0 {
			return opts
		}
	case agentsvc.DriverACP:
		if opts := a.effortSelectOptionsForEngine(tx, localServerID, agentsvc.EngineAntigravity, model); len(opts) > 0 {
			return opts
		}
	case agentsvc.DriverClaude:
		return []selectOption{
			{Value: "low", Label: agentEffortLabel(tx, "low")},
			{Value: "medium", Label: agentEffortLabel(tx, "medium")},
			{Value: "high", Label: agentEffortLabel(tx, "high")},
			{Value: "max", Label: agentEffortLabel(tx, "max")},
		}
	}
	return []selectOption{
		{Value: "low", Label: agentEffortLabel(tx, "low")},
		{Value: "medium", Label: agentEffortLabel(tx, "medium")},
		{Value: "high", Label: agentEffortLabel(tx, "high")},
	}
}

func (a *app) profileRecommendedEffort(driver, model string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case agentsvc.DriverCodex:
		if def := a.defaultEffortForEngineModel(localServerID, agentsvc.EngineCodex, model); def != "" {
			return def
		}
		return "medium"
	case agentsvc.DriverACP:
		if def := a.defaultEffortForEngineModel(localServerID, agentsvc.EngineAntigravity, model); def != "" {
			return def
		}
		return "medium"
	case agentsvc.DriverClaude:
		return "high"
	default:
		return "medium"
	}
}

func (a *app) profileSupportsFast(driver, model string) bool {
	if !strings.EqualFold(strings.TrimSpace(driver), agentsvc.DriverCodex) {
		return false
	}
	return a.modelSupportsFastForEngine(localServerID, agentsvc.EngineCodex, model)
}

func profileDriverProviderForEngine(engine string) (driver, providerID string) {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case agentsvc.DriverClaude:
		return agentsvc.DriverClaude, "claude:default"
	case agentsvc.EngineAntigravity, agentsvc.DriverACP:
		return agentsvc.DriverACP, "acp:antigravity"
	default:
		return agentsvc.DriverCodex, "codex:default"
	}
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

func (a *app) applyProfileModelSelection(tx locales.Messages, prof agentsvc.ExecutionProfile, driver, providerID, model string, isDraft bool) {
	ps := &a.settings.profiles
	next := prof.Clone()
	next.Driver = driver
	if providerID != "" {
		next.ProviderInstanceID = providerID
	} else if next.ProviderInstanceID == "" || strings.HasSuffix(next.ProviderInstanceID, ":default") {
		next.ProviderInstanceID = driver + ":default"
	}
	next.Model = model

	// Link effort to the newly selected model's real supported efforts.
	effortOpts := a.profileEffortOptions(tx, next.Driver, next.Model)
	effortValid := false
	for _, opt := range effortOpts {
		if strings.EqualFold(opt.Value, next.Effort) {
			effortValid = true
			break
		}
	}
	if !effortValid {
		next.Effort = a.profileRecommendedEffort(next.Driver, next.Model)
	}
	// Link fast mode to model capability.
	if strings.EqualFold(next.ServiceTier, "fast") && !a.profileSupportsFast(next.Driver, next.Model) {
		next.ServiceTier = "standard"
	}

	if isDraft {
		ps.draftDriver = next.Driver
		ps.draftProvider = next.ProviderInstanceID
		ps.draftModel = next.Model
		ps.draftEffort = next.Effort
		ps.draftServiceTier = next.ServiceTier
		return
	}
	if ps.editingID == next.ID {
		ps.draftDriver = next.Driver
		ps.draftProvider = next.ProviderInstanceID
		ps.draftModel = next.Model
		ps.draftEffort = next.Effort
		ps.draftServiceTier = next.ServiceTier
	}
	a.upsertProfileImmediate(next)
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
	ps.newDrawerOpen = false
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
			a.renderNewExecutionProfileRow(c, p, tx, allProfiles)
		}
	})
	if ps.statusError != "" {
		ui.Text(c, ps.statusError).FontSize(12).TextColor(p.Danger).Padding(6, 4, 0, 4)
	}
}

func (a *app) renderProfileModelEffortPill(
	c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages,
	keyID string, prof agentsvc.ExecutionProfile, isDraft bool,
) {
	ps := &a.settings.profiles
	tones := a.agentChatTones(t, p)
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	isOpen := ps.pickerOpenID == keyID

	modelName := a.profileModelDisplayName(tx, prof.Driver, prof.Model)
	shownEffort := strings.TrimSpace(prof.Effort)
	if shownEffort == "" {
		shownEffort = a.profileRecommendedEffort(prof.Driver, prof.Model)
	}
	effortLbl := agentEffortLabel(tx, shownEffort)
	isFast := strings.EqualFold(prof.ServiceTier, "fast") && a.profileSupportsFast(prof.Driver, prof.Model)

	combinedLabel := modelName
	if effortLbl != "" {
		combinedLabel = modelName + " · " + effortLbl
	}

	pill := ui.ButtonBase(c.Key("profile-me-pill-"+keyID)).
		Height(28).Padding(0, 8, 0, 10).Radius(8).Gap(6).
		MinWidth(210).MaxWidth(286).Shrink(0).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).
		Label(combinedLabel).AccessSelected(isOpen)
	fill := settingsButtonFill(t, segmentColor, pill.Hovered(), pill.Pressed())
	if isOpen {
		fill = p.Accent.Alpha(0.10)
		pill.Border(1, p.Accent.Alpha(0.40))
	} else {
		pill.Border(1, t.Text.Alpha(0.12))
	}
	pill.Background(fill).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Grow(1).Children(func() {
			engineBrandIcon(profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)).standardView(c, p.Text).Shrink(0)
			ui.Text(c, modelName).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if effortLbl != "" {
				ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).Shrink(0)
				ui.Text(c, effortLbl).FontSize(12).TextColor(tones.Secondary).SingleLine().Shrink(0)
			}
			if isFast {
				agentBoltIcon.standardView(c, p.Accent).Shrink(0)
			}
		})
		ui.Box(c).Size(16, 16).Radius(4).Shrink(0).Center().Background(t.Text.Alpha(0.06)).Children(func() {
			chevronUpDown.standardView(c, t.TextMuted)
		})
	})

	pill.OnClick(func() {
		if isOpen {
			ps.closePicker()
		} else {
			ps.pickerOpenID = keyID
			ps.pickerOpenedAt = c.Now()
			ps.pickerListOpen = false
			ps.pickerQuery = ""
			ps.pickerScope = profileScopeForDriver(prof.Driver)
		}
	})

	if isOpen {
		a.renderProfileModelEffortPopover(c, t, p, tones, tx, keyID, prof, pill, isDraft)
	}
}

// renderProfileModelEffortPopover directly reuses Kong's shared composer Model·Effort·Agent
// popover component (vertical agent rail, Favorites, search, Cmd+1..9 shortcuts, pixel-art
// effort slider, and Fast toggle) so Settings and Composer share one exact UI and linked behavior.
func (a *app) renderProfileModelEffortPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	keyID string, prof agentsvc.ExecutionProfile, anchor ui.Element, isDraft bool,
) {
	ps := &a.settings.profiles
	open := ps.pickerOpenID == keyID
	if !open {
		return
	}

	effEngine := profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)
	shownEffort := strings.TrimSpace(prof.Effort)
	recEffort := a.profileRecommendedEffort(prof.Driver, prof.Model)
	if shownEffort == "" {
		shownEffort = recEffort
	}
	isFast := a.profileSupportsFast(prof.Driver, prof.Model) && strings.EqualFold(prof.ServiceTier, "fast")

	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:           "profile-" + keyID,
		attachFrom:      ui.AnchorBottomEnd,
		attachTo:        ui.AnchorTopEnd,
		serverID:        localServerID,
		engine:          effEngine,
		canSwitchEngine: true,
		model:           prof.Model,
		shownEffort:     shownEffort,
		fastMode:        isFast,
		hasOverride:     !strings.EqualFold(shownEffort, recEffort),
		state: modelEffortPickerState{
			open:           &open,
			listOpen:       &ps.pickerListOpen,
			query:          &ps.pickerQuery,
			scope:          &ps.pickerScope,
			favOnly:        &ps.pickerFavOnly,
			expanded:       &ps.pickerExpanded,
			openedAt:       &ps.pickerOpenedAt,
			stageChangedAt: &ps.pickerStageChangedAt,
			effortSlider:   &ps.pickerSlider,
		},
		extraAgents: []composerAgentSpec{
			{
				ID:        agentsvc.DriverClaude,
				Label:     tx.SchedProfilesDriverClaude(),
				Icon:      engineBrandIcon("claude"),
				Installed: true,
			},
		},
		agentModelsFn: func(engine string) []composerModelRowItem {
			if engine != agentsvc.DriverClaude {
				return nil
			}
			lbl := tx.SchedProfilesDriverClaude()
			ic := engineBrandIcon("claude")
			return []composerModelRowItem{
				{Engine: agentsvc.DriverClaude, AgentLabel: lbl, AgentIcon: ic, Value: "claude-opus-4-6", Label: "Claude Opus 4.6"},
				{Engine: agentsvc.DriverClaude, AgentLabel: lbl, AgentIcon: ic, Value: "claude-sonnet-4-6", Label: "Claude Sonnet 4.6"},
				{Engine: agentsvc.DriverClaude, AgentLabel: lbl, AgentIcon: ic, Value: "claude-haiku-4-5", Label: "Claude Haiku 4.5"},
			}
		},
		effortOptionsFn: func(engine, model string) []selectOption {
			drv, _ := profileDriverProviderForEngine(engine)
			return a.profileEffortOptions(tx, drv, model)
		},
		recEffortFn: func(engine, model string) string {
			drv, _ := profileDriverProviderForEngine(engine)
			return a.profileRecommendedEffort(drv, model)
		},
		supportsFastFn: func(engine, model string) bool {
			drv, _ := profileDriverProviderForEngine(engine)
			return a.profileSupportsFast(drv, model)
		},
		modelDisplayFn: func(engine, model string) string {
			drv, _ := profileDriverProviderForEngine(engine)
			return a.profileModelDisplayName(tx, drv, model)
		},
		onSelectModel: func(engine, model string, closePopover bool) {
			drv, provID := profileDriverProviderForEngine(engine)
			a.applyProfileModelSelection(tx, prof, drv, provID, model, isDraft)
			ps.pickerListOpen = false
			ps.pickerQuery = ""
			if closePopover {
				open = false
			}
		},
		onSelectEffort: func(val string) {
			if isDraft {
				ps.draftEffort = val
				return
			}
			next := prof.Clone()
			next.Effort = val
			if ps.editingID == next.ID {
				ps.draftEffort = val
			}
			a.upsertProfileImmediate(next)
		},
		onToggleFast: func(nextFast bool) {
			nextTier := "standard"
			if nextFast {
				nextTier = "fast"
			}
			if isDraft {
				ps.draftServiceTier = nextTier
				return
			}
			next := prof.Clone()
			next.ServiceTier = nextTier
			if ps.editingID == next.ID {
				ps.draftServiceTier = nextTier
			}
			a.upsertProfileImmediate(next)
		},
		onReset: func() {
			if isDraft {
				ps.draftEffort = recEffort
				return
			}
			next := prof.Clone()
			next.Effort = recEffort
			if ps.editingID == next.ID {
				ps.draftEffort = recEffort
			}
			a.upsertProfileImmediate(next)
		},
	})
	if !open {
		ps.closePicker()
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

	if desc == "" && len(prof.FailoverChain) > 0 {
		names := make([]string, 0, len(prof.FailoverChain))
		for _, id := range prof.FailoverChain {
			names = append(names, executionProfileSlotTitle(tx, id))
		}
		desc = "→ " + strings.Join(names, ", ")
	}

	ui.Row(c.Key("profile-row-"+prof.ID)).FillWidth().Padding(11, 14).Gap(12).AlignItems(ui.Center).MinWidth(0).Children(func() {
		// Title + compact badge + clean 1-line role description.
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).MinWidth(0).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				if prof.PreferHeteroAuthor {
					ui.Box(c.Key("profile-hetero-badge-"+prof.ID)).Padding(1.5, 6).Radius(4).Shrink(0).
						Background(p.Accent.Alpha(0.12)).Children(func() {
						ui.Text(c, tx.SchedProfilesHeteroBadge()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
					})
				}
			})
			if desc != "" {
				ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})

		// Right side: Inherit calm badge OR Kong's signature Model·Effort pill + disclosure chevron.
		if isInherit {
			ui.Box(c.Key("profile-inherit-pill")).Padding(4, 10).Radius(6).Shrink(0).
				Background(p.Text.Alpha(0.045)).Children(func() {
				ui.Text(c, tx.SchedProfilesInheritFollows()).FontSize(12).TextColor(p.Muted).SingleLine()
			})
			return
		}

		ui.Row(c.Key("profile-actions-"+prof.ID)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			a.renderProfileModelEffortPill(c, t, p, tx, prof.ID, prof, false)

			toggle := ui.ButtonBase(c.Key("profile-edit-"+prof.ID)).
				Size(28, 28).Radius(7).Center().Shrink(0).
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

func (a *app) renderNewExecutionProfileRow(c *ui.Context, p uiPalette, tx locales.Messages, allProfiles []agentsvc.ExecutionProfile) {
	ps := &a.settings.profiles
	t := c.Theme()
	_, _, _, _, _, _, segmentColor, _ := settingsSurfacesFor(t)
	draftProf := agentsvc.ExecutionProfile{
		ID:                 newCustomProfileSentinel,
		Driver:             ps.draftDriver,
		ProviderInstanceID: ps.draftProvider,
		Model:              ps.draftModel,
		Effort:             ps.draftEffort,
		ServiceTier:        ps.draftServiceTier,
	}

	ui.Row(c.Key("profile-row-"+newCustomProfileSentinel)).FillWidth().Padding(11, 14).Gap(10).AlignItems(ui.Center).MinWidth(0).Children(func() {
		// Left: inline Profile ID input (same slot position as built-in title).
		ui.TextInput(c.Key("profile-edit-id-input"), &ps.draftID).
			Placeholder(tx.SchedProfilesFieldIDPlaceholder()).
			Height(28).Grow(1).MinWidth(110).MaxWidth(210).FontSize(12.5).Radius(7)

		ui.Box(c).Grow(1).MinWidth(0)

		// Right: exact same shared Model·Effort pill + disclosure chevron + Save action.
		ui.Row(c.Key("profile-actions-"+newCustomProfileSentinel)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			a.renderProfileModelEffortPill(c, t, p, tx, newCustomProfileSentinel, draftProf, true)

			expanded := ps.newDrawerOpen
			toggle := ui.ButtonBase(c.Key("profile-edit-"+newCustomProfileSentinel)).
				Size(28, 28).Radius(7).Center().Shrink(0).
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
				ps.newDrawerOpen = !ps.newDrawerOpen
			})

			settingsPrimaryButton(c, "profile-new-save", p, tx.SchedProfilesSaveAction()).OnClick(func() {
				a.commitExecutionProfileDraft()
			})
		})
	})

	if ps.newDrawerOpen {
		a.renderExecutionProfileEditor(c, p, tx, allProfiles, true, false)
	}
}

func (a *app) renderExecutionProfileEditor(c *ui.Context, p uiPalette, tx locales.Messages, allProfiles []agentsvc.ExecutionProfile, isNew, deletable bool) {
	ps := &a.settings.profiles
	settingsRule(c, p)
	ui.Column(c.Key("profile-editor-"+ps.editingID)).FillWidth().Padding(12, 16, 14, 16).Gap(10).
		Background(p.Text.Alpha(0.025)).Children(func() {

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

		// PreferHeteroAuthor switch: only relevant for Verifier and custom profiles (not Planner/Executor/Researcher).
		showHetero := isNew || deletable || strings.EqualFold(ps.editingID, agentsvc.ProfileSlotVerifier) || ps.draftHetero
		if showHetero {
			ui.Row(c.Key("profile-edit-hetero-row")).FillWidth().Gap(10).AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(2, 0, 0, 0).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.SchedProfilesFieldHetero()).FontSize(12.5).TextColor(p.Text)
					ui.Text(c, tx.SchedProfilesFieldHeteroDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				settingsSwitch(c.Key("profile-edit-hetero-switch"), &ps.draftHetero).Label(tx.SchedProfilesFieldHetero())
			})
		}

		// Remote host ID: only shown when editing a Remote profile.
		if strings.EqualFold(ps.draftDriver, agentsvc.DriverRemote) || strings.TrimSpace(ps.draftServerID) != "" {
			ui.Row(c.Key("profile-edit-server-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldServerID()).FontSize(12).TextColor(p.Muted).Width(116)
				ui.TextInput(c.Key("profile-edit-server-input"), &ps.draftServerID).
					Placeholder(tx.SchedProfilesFieldServerIDPlaceholder()).
					Height(26).Grow(1).FontSize(12).Radius(6)
			})
		}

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
