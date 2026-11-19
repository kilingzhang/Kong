package main

import (
	"fmt"
	"slices"
	"strconv"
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
	advancedOpen       bool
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

	// Signature Model·Effort·Fast·Engine popover state (shared across rows; one open at a time).
	pickerOpenID   string
	pickerOpenedAt time.Time
	pickerListOpen bool
	pickerQuery    string
	pickerScope    string
	pickerSlider   agentEffortSliderState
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
	s.advancedOpen = strings.EqualFold(prof.Driver, agentsvc.DriverRemote) || strings.TrimSpace(prof.ServerID) != ""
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
	s.advancedOpen = false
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
	s.advancedOpen = false
	s.statusError = ""
}

func (s *executionProfilesSettingsState) closePicker() {
	s.pickerOpenID = ""
	s.pickerListOpen = false
	s.pickerQuery = ""
	s.pickerOpenedAt = time.Time{}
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

type profilePickerModelRow struct {
	Driver     string
	ProviderID string
	Model      string
	Label      string
	IconKey    string
	EngineName string
}

func (a *app) profilePickerModelRows(tx locales.Messages, scope, query string) []profilePickerModelRow {
	q := strings.ToLower(strings.TrimSpace(query))
	all := make([]profilePickerModelRow, 0, 20)
	add := func(driver, providerID, model, label, iconKey, engName string) {
		if q != "" {
			hay := strings.ToLower(label + " " + model + " " + engName + " " + driver)
			if !strings.Contains(hay, q) {
				return
			}
		}
		all = append(all, profilePickerModelRow{
			Driver:     driver,
			ProviderID: providerID,
			Model:      model,
			Label:      label,
			IconKey:    iconKey,
			EngineName: engName,
		})
	}

	includeScope := func(target string) bool {
		return q != "" || strings.EqualFold(scope, target)
	}

	if includeScope(agentsvc.DriverCodex) {
		codexOpts := a.agentModelSelectOptions(tx)
		seenCodex := make(map[string]bool)
		for _, opt := range codexOpts {
			if seenCodex[opt.Value] {
				continue
			}
			seenCodex[opt.Value] = true
			add(agentsvc.DriverCodex, "codex:default", opt.Value, opt.Label, agentsvc.EngineCodex, tx.SchedProfilesDriverCodex())
		}
		if !seenCodex["gpt-5.4"] {
			add(agentsvc.DriverCodex, "codex:default", "gpt-5.4", "GPT-5.4", agentsvc.EngineCodex, tx.SchedProfilesDriverCodex())
		}
		if !seenCodex["gpt-5.3-codex-spark"] {
			add(agentsvc.DriverCodex, "codex:default", "gpt-5.3-codex-spark", "GPT-5.3 Codex Spark", agentsvc.EngineCodex, tx.SchedProfilesDriverCodex())
		}
	}

	if includeScope(agentsvc.DriverClaude) {
		add(agentsvc.DriverClaude, "claude:default", "claude-opus-4-6", "Claude Opus 4.6", "claude", tx.SchedProfilesDriverClaude())
		add(agentsvc.DriverClaude, "claude:default", "claude-sonnet-4-6", "Claude Sonnet 4.6", "claude", tx.SchedProfilesDriverClaude())
		add(agentsvc.DriverClaude, "claude:default", "claude-haiku-4-5", "Claude Haiku 4.5", "claude", tx.SchedProfilesDriverClaude())
	}

	if includeScope(agentsvc.EngineAntigravity) {
		agyOpts := a.modelSelectOptionsForEngine(tx, localServerID, agentsvc.EngineAntigravity)
		for _, opt := range agyOpts {
			add(agentsvc.DriverACP, "acp:antigravity", opt.Value, opt.Label, agentsvc.EngineAntigravity, tx.ComposerEngineAntigravity())
		}
	}

	return all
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
	ps.advancedOpen = false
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

// renderProfileModelEffortPopover reuses Kong's signature pixel-art effort slider,
// fast-mode toggle, and cross-engine model picker so Engine, Model, Effort, and
// Fast mode stay 100% linked just like the chat composer.
func (a *app) renderProfileModelEffortPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	keyID string, prof agentsvc.ExecutionProfile, anchor ui.Element, isDraft bool,
) {
	ps := &a.settings.profiles
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
	open := ps.pickerOpenID == keyID
	if !open {
		return
	}

	synthBlk := &UIBlock{ID: "profile-" + keyID}
	effortOpts := a.profileEffortOptions(tx, prof.Driver, prof.Model)
	shownEffort := strings.TrimSpace(prof.Effort)
	if shownEffort == "" {
		shownEffort = a.profileRecommendedEffort(prof.Driver, prof.Model)
	}
	maxIdx := max(0, len(effortOpts)-1)
	activeIdx := 0
	for i, opt := range effortOpts {
		if strings.EqualFold(opt.Value, shownEffort) {
			activeIdx = i
			break
		}
	}
	recEffort := a.profileRecommendedEffort(prof.Driver, prof.Model)
	recIdx := 0
	for i, opt := range effortOpts {
		if strings.EqualFold(opt.Value, recEffort) {
			recIdx = i
			break
		}
	}
	modelName := a.profileModelDisplayName(tx, prof.Driver, prof.Model)
	canFast := a.profileSupportsFast(prof.Driver, prof.Model)
	isFast := canFast && strings.EqualFold(prof.ServiceTier, "fast")
	now := c.Now()

	pop := ui.PopoverBase(c.Key("profile-me-popover-"+keyID), anchor, &open, func(panel ui.Element) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			ps.closePicker()
		})

		if !ps.pickerListOpen {
			// Stage 1: Signature pixel-art Effort slider + Fast bolt + Model drill-down.
			modelKey := prof.Driver + "|" + prof.Model + "|" + strconv.Itoa(len(effortOpts))
			if len(effortOpts) > 0 {
				ps.pickerSlider.sync(modelKey, activeIdx, maxIdx, effortOpts, now, disableMotion)
			}
			dx, dy := ps.pickerSlider.shakeAt(now, disableMotion)
			if dx != 0 || dy != 0 {
				c.AnimationFrame()
			}

			panel.Column().Width(effortCardWidth).MaxWidthPercent(94).
				Margin(6, 0, 6, 0).Padding(12, effortCardPadX, 14, effortCardPadX).Gap(10).Radius(16).
				Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
				Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
				AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).
				Label(tx.AgentModelPickerLabel())
			enterOp, enterSc, enterY, entering := agentPopoverEntrance(now, ps.pickerOpenedAt, disableMotion)
			if entering {
				panel.Opacity(enterOp).Scale(enterSc, enterSc)
				c.AnimationFrame()
			}
			if dx != 0 || dy != 0 || enterY != 0 {
				panel.Translate(dx, dy+enterY)
			}

			btnSize := float32(26)
			ui.Row(c.Key("profile-effort-hdr-"+keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if !canFast {
					ui.ButtonBase(c.Key("profile-fast-btn-"+keyID)).
						Size(btnSize, btnSize).Radius(7).Center().Shrink(0).Opacity(0.35).Disabled(true).
						Label(tx.AgentFastMode()).Tooltip(tx.AgentFastModeUnsupported()).
						Children(func() {
							agentBoltOutlineIcon.standardView(c, tones.Tertiary)
						})
				} else {
					fastBtn := ui.ButtonBase(c.Key("profile-fast-btn-"+keyID)).
						Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
						Label(tx.AgentFastMode()).Tooltip(tx.AgentFastMode()).AccessSelected(isFast)
					fastCol := tones.Tertiary
					boltIcon := agentBoltOutlineIcon
					if fastBtn.Pressed() {
						fastBtn.Background(p.Pressed)
					} else if isFast {
						fastBtn.Background(p.AccentContainer)
						fastCol = p.Accent
						boltIcon = agentBoltIcon
					} else if fastBtn.Hovered() {
						fastBtn.Background(surf.RowHover)
						fastCol = tones.Secondary
					}
					fastBtn.Children(func() {
						boltIcon.standardView(c, fastCol)
					}).OnClick(func() {
						nextTier := "fast"
						if isFast {
							nextTier = "standard"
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
					})
				}

				ui.Column(c.Key("profile-effort-title-"+keyID)).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(2).Children(func() {
					activeLabel := agentEffortLabel(tx, shownEffort)
					if activeIdx >= 0 && activeIdx < len(effortOpts) {
						activeLabel = effortOpts[activeIdx].Label
					}
					if activeLabel == "" {
						activeLabel = modelName
					}
					a.renderEffortAnimatedTitle(c, t, p, &ps.pickerSlider, activeLabel, now, disableMotion)

					drillBtn := ui.ButtonBase(c.Key("profile-model-drill-"+keyID)).
						Height(22).Padding(0, 7).Radius(6).Gap(4).
						AlignItems(ui.Center).Justify(ui.Center).MinWidth(0).MaxWidthPercent(100).
						Label(modelName)
					if drillBtn.Pressed() {
						drillBtn.Background(p.Pressed)
					} else if drillBtn.Hovered() {
						drillBtn.Background(surf.RowHover)
					}
					drillBtn.Children(func() {
						engineBrandIcon(profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)).standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, modelName).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
						agentChevronRight.standardView(c, tones.Tertiary).Shrink(0)
					}).OnClick(func() {
						ps.pickerListOpen = true
						ps.pickerQuery = ""
						ps.pickerScope = profileScopeForDriver(prof.Driver)
					})
				})

				// Reset effort to recommended default.
				isRec := strings.EqualFold(shownEffort, recEffort)
				resetBtn := ui.ButtonBase(c.Key("profile-effort-reset-"+keyID)).
					Size(btnSize, btnSize).Radius(7).Center().Shrink(0).
					Label(tx.AgentResetModelEffort()).Tooltip(tx.AgentResetModelEffort()).
					Disabled(isRec)
				resetCol := tones.Tertiary
				if isRec {
					resetBtn.Opacity(0.32)
				} else if resetBtn.Pressed() {
					resetBtn.Background(p.Pressed)
					resetCol = p.Text
				} else if resetBtn.Hovered() {
					resetBtn.Background(surf.RowHover)
					resetCol = tones.Secondary
				}
				resetBtn.Children(func() {
					agentResetIcon.standardView(c, resetCol)
				}).OnClick(func() {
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
				})
			})

			if len(effortOpts) > 1 {
				a.renderAgentPixelEffortSlider(c, t, p, tones, surf, tx, synthBlk, &ps.pickerSlider, effortOpts, recIdx, maxIdx, disableMotion, func(val string) {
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
				})
			} else {
				ui.Row(c).FillWidth().Justify(ui.Center).Padding(2, 4, 0, 4).Children(func() {
					ui.Text(c, tx.ComposerPickerEffortAuto()).FontSize(11).TextColor(tones.Tertiary).SingleLine()
				})
			}
			return
		}

		// Stage 2: Cross-engine model picker with Search + Engine tabs + real discovered models.
		panel.Column().Width(316).MaxWidthPercent(94).
			Margin(6, 0, 6, 0).Padding(8).Gap(6).Radius(14).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 8, 26, 0, ui.RGBA(0, 0, 0, 0.24)).AttachEdgeMargin(10).
			AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).
			Label(tx.AgentModelPickerLabel())

		// Top bar: Back to Effort slider + Search box.
		ui.Row(c.Key("profile-picker-top-"+keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			backBtn := ui.ButtonBase(c.Key("profile-picker-back-"+keyID)).
				Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.SchedProfilesCancelAction())
			if backBtn.Hovered() {
				backBtn.Background(surf.RowHover)
			}
			backBtn.Children(func() {
				backIcon.standardView(c, tones.Secondary)
			}).OnClick(func() {
				ps.pickerListOpen = false
				ps.pickerQuery = ""
			})
			ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 6).Gap(5).AlignItems(ui.Center).
				Radius(6).Background(p.Text.Alpha(0.05)).Children(func() {
				agentSearchIcon.standardView(c, tones.Tertiary).Shrink(0)
				ui.TextInputBase(c.Key("profile-picker-search-"+keyID), &ps.pickerQuery).
					Grow(1).MinWidth(0).Height(22).FontSize(12).TextColor(p.Text).
					PlaceholderColor(tones.Tertiary).Placeholder(tx.ComposerPickerSearchAllPlaceholder())
			})
		})

		// Engine scope tabs (Codex / Claude / Antigravity).
		scopes := []struct {
			id      string
			label   string
			iconKey string
		}{
			{agentsvc.DriverCodex, tx.SchedProfilesDriverCodex(), agentsvc.EngineCodex},
			{agentsvc.DriverClaude, tx.SchedProfilesDriverClaude(), "claude"},
			{agentsvc.EngineAntigravity, tx.ComposerEngineAntigravity(), agentsvc.EngineAntigravity},
		}
		ui.Row(c.Key("profile-picker-scopes-"+keyID)).FillWidth().Gap(4).Children(func() {
			for _, sc := range scopes {
				active := strings.EqualFold(ps.pickerScope, sc.id) && strings.TrimSpace(ps.pickerQuery) == ""
				tab := ui.ButtonBase(c.Key("profile-picker-tab-"+keyID+"-"+sc.id)).
					Height(24).Padding(0, 8).Radius(6).Gap(5).Grow(1).Center().
					Label(sc.label).AccessSelected(active)
				if active {
					tab.Background(p.Accent.Alpha(0.14)).Border(1, p.Accent.Alpha(0.35))
				} else if tab.Hovered() {
					tab.Background(surf.RowHover)
				}
				scID := sc.id
				tab.Children(func() {
					col := tones.Secondary
					if active {
						col = p.Accent
					}
					engineBrandIcon(sc.iconKey).standardView(c, col).Shrink(0)
					ui.Text(c, sc.label).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
				}).OnClick(func() {
					ps.pickerScope = scID
					ps.pickerQuery = ""
				})
			}
		})

		// Scrollable model list.
		rows := a.profilePickerModelRows(tx, ps.pickerScope, ps.pickerQuery)
		ui.Scroll(c.Key("profile-picker-scroll-"+keyID)).FillWidth().MaxHeight(220).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				if len(rows) == 0 {
					ui.Text(c, tx.AgentModelNoMatches()).FontSize(12).TextColor(tones.Tertiary).Padding(10, 8)
					return
				}
				for i, r := range rows {
					row := r
					isActive := strings.EqualFold(prof.Driver, row.Driver) && prof.Model == row.Model
					item := ui.ButtonBase(c.Key(fmt.Sprintf("profile-picker-opt-%s-%d", keyID, i))).
						FillWidth().Height(28).Radius(6).Padding(0, 8).Gap(6).
						AlignItems(ui.Center).Justify(ui.Start).
						Role(ui.RoleOption).Label(row.Label).AccessSelected(isActive)
					if item.Pressed() {
						item.Background(p.Pressed)
					} else if item.Hovered() || isActive {
						item.Background(surf.RowSelected)
					}
					item.Children(func() {
						iconCol := tones.Secondary
						if isActive {
							iconCol = p.Accent
						}
						engineBrandIcon(row.IconKey).standardView(c, iconCol).Shrink(0)
						lbl := ui.Text(c, row.Label).FontSize(12).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						if isActive {
							lbl.FontWeight(600)
							agentCheckIcon.standardView(c, p.Accent).Shrink(0)
						}
						if strings.TrimSpace(ps.pickerQuery) != "" {
							ui.Text(c, row.EngineName).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Shrink(0)
						}
					}).OnClick(func() {
						a.applyProfileModelSelection(tx, prof, row.Driver, row.ProviderID, row.Model, isDraft)
						ps.pickerListOpen = false
					})
				}
			})
		})
	})
	_ = pop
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

func (a *app) renderExecutionProfileEditor(c *ui.Context, p uiPalette, tx locales.Messages, allProfiles []agentsvc.ExecutionProfile, isNew, deletable bool) {
	ps := &a.settings.profiles
	t := c.Theme()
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

			// Reuse the exact same signature Model·Effort pill for new profile creation!
			draftProf := agentsvc.ExecutionProfile{
				ID:                 newCustomProfileSentinel,
				Driver:             ps.draftDriver,
				ProviderInstanceID: ps.draftProvider,
				Model:              ps.draftModel,
				Effort:             ps.draftEffort,
				ServiceTier:        ps.draftServiceTier,
			}
			ui.Row(c.Key("profile-edit-model-pill-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SchedProfilesFieldModel()).FontSize(12).TextColor(p.Muted).Width(116)
				a.renderProfileModelEffortPill(c, t, p, tx, newCustomProfileSentinel, draftProf, true)
			})
		}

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

		// Advanced technical fields (Custom model ID, Provider instance, Remote host ID) neatly collapsed by default.
		showAdvanced := ps.advancedOpen || strings.EqualFold(ps.draftDriver, agentsvc.DriverRemote) || strings.TrimSpace(ps.draftServerID) != ""
		ui.Row(c.Key("profile-edit-adv-toggle-row")).FillWidth().AlignItems(ui.Center).Children(func() {
			advBtn := ui.ButtonBase(c.Key("profile-edit-adv-toggle")).
				Height(22).Padding(0, 6).Radius(5).Gap(4).AlignItems(ui.Center).
				Label(tx.CatAdvanced())
			if advBtn.Hovered() {
				advBtn.Background(p.Hover)
			}
			advBtn.Children(func() {
				if showAdvanced {
					profileDisclosureOpenIcon.standardView(c, p.Muted)
				} else {
					profileDisclosureClosedIcon.standardView(c, p.Muted)
				}
				ui.Text(c, tx.CatAdvanced()).FontSize(11.5).FontWeight(500).TextColor(p.Muted).SingleLine()
			}).OnClick(func() {
				ps.advancedOpen = !ps.advancedOpen
			})
		})

		if showAdvanced {
			ui.Column(c.Key("profile-edit-adv-body")).FillWidth().Gap(8).Padding(2, 0, 0, 0).Children(func() {
				ui.Row(c.Key("profile-edit-model-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.SchedProfilesCustomModelField()).FontSize(12).TextColor(p.Muted).Width(116)
					ui.TextInput(c.Key("profile-edit-model-input"), &ps.draftModel).
						Placeholder(tx.SchedProfilesFieldModelPlaceholder()).
						Height(26).Grow(1).FontSize(12).Radius(6)
					ui.Text(c, tx.SchedProfilesFieldProvider()).FontSize(12).TextColor(p.Muted).Shrink(0)
					ui.TextInput(c.Key("profile-edit-provider-input"), &ps.draftProvider).
						Height(26).Width(140).FontSize(12).Radius(6)
				})

				if strings.EqualFold(ps.draftDriver, agentsvc.DriverRemote) || strings.TrimSpace(ps.draftServerID) != "" {
					ui.Row(c.Key("profile-edit-server-row")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.SchedProfilesFieldServerID()).FontSize(12).TextColor(p.Muted).Width(116)
						ui.TextInput(c.Key("profile-edit-server-input"), &ps.draftServerID).
							Placeholder(tx.SchedProfilesFieldServerIDPlaceholder()).
							Height(26).Grow(1).FontSize(12).Radius(6)
					})
				}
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
