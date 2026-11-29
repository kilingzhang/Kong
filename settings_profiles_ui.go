package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type executionProfilesSettingsState struct {
	requestedInitial    bool
	statusErrorByServer map[string]string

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

func defaultClientExecutionProfiles() []agentproto.ExecutionProfile {
	return []agentproto.ExecutionProfile{
		{
			ID:                 agentproto.ProfileSlotInherit,
			ProviderInstanceID: "",
			Driver:             "",
		},
		{
			ID:                 agentproto.ProfileSlotPlanner,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-opus-4-6",
			Effort:             "high",
			FailoverChain:      []string{agentproto.ProfileSlotExecutor},
		},
		{
			ID:                 agentproto.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
			Model:              "gpt-5.3-codex-spark",
			Effort:             "low",
			ServiceTier:        "fast",
			FailoverChain:      []string{agentproto.ProfileSlotPlanner},
		},
		{
			ID:                 agentproto.ProfileSlotVerifier,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-sonnet-4-6",
			Effort:             "high",
			PreferHeteroAuthor: true,
			FailoverChain:      []string{agentproto.ProfileSlotExecutor, agentproto.ProfileSlotPlanner},
		},
		{
			ID:                 agentproto.ProfileSlotResearcher,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-haiku-4-5",
			Effort:             "low",
			FailoverChain:      []string{agentproto.ProfileSlotExecutor},
		},
	}
}

func (a *app) executionProfilesList() []agentproto.ExecutionProfile {
	previewSID := a.settingsPreviewServerID()
	var existing []agentproto.ExecutionProfile
	if previewSID == localServerID {
		existing = a.agentProfiles()
	} else if r := a.remoteDeviceSettings(previewSID); r != nil && len(r.profiles) > 0 {
		existing = r.profiles
	} else if conn, ok := a.remoteConnSnapshot(previewSID); ok && len(conn.agentIndex.Profiles) > 0 {
		existing = conn.agentIndex.Profiles
	}
	byID := make(map[string]agentproto.ExecutionProfile, len(existing)+len(agentproto.BuiltInProfileSlotIDs))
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
		if !agentproto.IsBuiltInProfileSlot(id) && !slices.Contains(customIDs, id) {
			customIDs = append(customIDs, id)
		}
	}
	slices.Sort(customIDs)
	out := make([]agentproto.ExecutionProfile, 0, len(agentproto.BuiltInProfileSlotIDs)+len(customIDs))
	for _, slot := range agentproto.BuiltInProfileSlotIDs {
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

func (s *executionProfilesSettingsState) closePicker() {
	s.pickerOpenID = ""
	s.pickerListOpen = false
	s.pickerQuery = ""
	s.pickerExpanded = false
	s.pickerOpenedAt = time.Time{}
	s.pickerStageChangedAt = time.Time{}
}

func executionProfileSlotTitle(tx locales.Messages, id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case agentproto.ProfileSlotInherit:
		return tx.SchedProfilesSlotInherit()
	case agentproto.ProfileSlotPlanner:
		return tx.SchedProfilesSlotPlanner()
	case agentproto.ProfileSlotExecutor:
		return tx.SchedProfilesSlotExecutor()
	case agentproto.ProfileSlotVerifier:
		return tx.SchedProfilesSlotVerifier()
	case agentproto.ProfileSlotResearcher:
		return tx.SchedProfilesSlotResearcher()
	default:
		return id
	}
}

func executionProfileSlotDesc(tx locales.Messages, id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case agentproto.ProfileSlotInherit:
		return tx.SchedProfilesSlotInheritDesc()
	case agentproto.ProfileSlotPlanner:
		return tx.SchedProfilesSlotPlannerDesc()
	case agentproto.ProfileSlotExecutor:
		return tx.SchedProfilesSlotExecutorDesc()
	case agentproto.ProfileSlotVerifier:
		return tx.SchedProfilesSlotVerifierDesc()
	case agentproto.ProfileSlotResearcher:
		return tx.SchedProfilesSlotResearcherDesc()
	default:
		return ""
	}
}

func profileEngineIconKey(driver, providerInstance string) string {
	return agentproto.EngineForProfile(agentproto.ExecutionProfile{
		Driver:             driver,
		ProviderInstanceID: providerInstance,
	})
}

func profileScopeForDriver(driver, providerInstance string) string {
	if strings.EqualFold(strings.TrimSpace(driver), agentproto.DriverRemote) {
		return agentproto.DriverRemote
	}
	return profileEngineIconKey(driver, providerInstance)
}

var fallbackProfileModelLabels = map[string]string{
	"gpt-5.4":             "GPT-5.4",
	"gpt-5.3-codex-spark": "GPT-5.3 Codex Spark",
	"claude-opus-4-6":     "Claude Opus 4.6",
	"claude-sonnet-4-6":   "Claude Sonnet 4.6",
	"claude-haiku-4-5":    "Claude Haiku 4.5",
}

func (a *app) profileModelDisplayName(tx locales.Messages, driver, providerInstance, model string) string {
	cur := strings.TrimSpace(model)
	eng := profileEngineIconKey(driver, providerInstance)
	sid := a.settingsPreviewServerID()
	if cur != "" {
		for _, opt := range a.modelSelectOptionsForEngine(tx, sid, eng) {
			if opt.Value == cur {
				return opt.Label
			}
		}
		if lbl, ok := fallbackProfileModelLabels[cur]; ok {
			return lbl
		}
		return cur
	}
	return tx.AgentModelDefault()
}

func (a *app) profileEffortOptions(tx locales.Messages, driver, providerInstance, model string) []kit.SelectOption {
	eng := profileEngineIconKey(driver, providerInstance)
	sid := a.settingsPreviewServerID()
	if opts := a.effortSelectOptionsForEngine(tx, sid, eng, model); len(opts) > 0 {
		return opts
	}
	if a.providerCapabilitiesForServer(sid, eng).SupportsPromptUltrathink {
		return []kit.SelectOption{
			{Value: "low", Label: agentEffortLabel(tx, "low")},
			{Value: "medium", Label: agentEffortLabel(tx, "medium")},
			{Value: "high", Label: agentEffortLabel(tx, "high")},
			{Value: "max", Label: agentEffortLabel(tx, "max")},
		}
	}
	return []kit.SelectOption{
		{Value: "low", Label: agentEffortLabel(tx, "low")},
		{Value: "medium", Label: agentEffortLabel(tx, "medium")},
		{Value: "high", Label: agentEffortLabel(tx, "high")},
	}
}

func (a *app) profileRecommendedEffort(driver, providerInstance, model string) string {
	eng := profileEngineIconKey(driver, providerInstance)
	sid := a.settingsPreviewServerID()
	if def := a.defaultEffortForEngineModel(sid, eng, model); def != "" {
		return def
	}
	if a.providerCapabilitiesForServer(sid, eng).SupportsPromptUltrathink {
		return "high"
	}
	return "medium"
}

func (a *app) profileSupportsFast(driver, model string) bool {
	sid := a.settingsPreviewServerID()
	return a.modelSupportsFastForEngine(sid, profileEngineIconKey(driver, ""), model)
}

func profileDriverProviderForEngine(engine string) (driver, providerID string) {
	return agentproto.DriverAndInstanceForEngine(engine)
}

func (a *app) setProfileStatusError(serverID, msg string) {
	sid := normalizeServerID(serverID)
	if a.settingsDeferred.profiles.statusErrorByServer == nil {
		a.settingsDeferred.profiles.statusErrorByServer = make(map[string]string)
	}
	if msg == "" {
		delete(a.settingsDeferred.profiles.statusErrorByServer, sid)
	} else {
		a.settingsDeferred.profiles.statusErrorByServer[sid] = msg
	}
}

func (a *app) profileStatusErrorFor(serverID string) string {
	if a.settingsDeferred.profiles.statusErrorByServer == nil {
		return ""
	}
	return a.settingsDeferred.profiles.statusErrorByServer[normalizeServerID(serverID)]
}

func (a *app) upsertProfileImmediateFor(serverID string, prof agentproto.ExecutionProfile) {
	if prof.ProviderInstanceID == "" && prof.Driver != "" {
		prof.ProviderInstanceID = prof.Driver + ":default"
	}
	sid := normalizeServerID(serverID)
	a.setProfileStatusError(sid, "")
	a.agentUpsertProfile(sid, prof, func(_ agentproto.ExecutionProfile, err error) {
		if err != nil {
			a.setProfileStatusError(sid, err.Error())
			a.invalidateAllWindows()
			return
		}
		if sid != localServerID {
			a.agentListProfiles(sid, func(list []agentproto.ExecutionProfile, lErr error) {
				if lErr == nil {
					if r := a.remoteDeviceSettings(sid); r != nil {
						r.profiles = list
						r.extCatalogState.profilesLoaded = true
					}
					a.invalidateAllWindows()
				}
			})
		}
	})
}

func (a *app) applyProfileModelSelectionFor(tx locales.Messages, serverID string, prof agentproto.ExecutionProfile, driver, providerID, model string) {
	sid := normalizeServerID(serverID)
	next := prof.Clone()
	next.Driver = driver
	if providerID != "" {
		next.ProviderInstanceID = providerID
	} else if next.ProviderInstanceID == "" || strings.HasSuffix(next.ProviderInstanceID, ":default") {
		next.ProviderInstanceID = driver + ":default"
	}
	next.Model = model

	// Link effort to the newly selected model's real supported efforts.
	effortOpts := a.profileEffortOptions(tx, next.Driver, next.ProviderInstanceID, next.Model)
	effortValid := false
	for _, opt := range effortOpts {
		if strings.EqualFold(opt.Value, next.Effort) {
			effortValid = true
			break
		}
	}
	if !effortValid {
		next.Effort = a.profileRecommendedEffort(next.Driver, next.ProviderInstanceID, next.Model)
	}
	// Link fast mode to model capability.
	if strings.EqualFold(next.ServiceTier, "fast") && !a.profileSupportsFast(next.Driver, next.Model) {
		next.ServiceTier = "standard"
	}
	if !strings.EqualFold(next.Driver, agentproto.DriverClaude) {
		next.ContextWindow = ""
		next.AlwaysThinking = nil
		next.Ultracode = false
	} else {
		if modOpt, ok := a.modelOptionForEngine(sid, agentproto.EngineClaude, next.Model); ok {
			if next.ContextWindow != "" && !slices.Contains(modOpt.ContextWindows, "1m") {
				next.ContextWindow = ""
			}
			if next.AlwaysThinking != nil && !modOpt.SupportsThinkingToggle {
				next.AlwaysThinking = nil
			}
			if next.Ultracode && !modOpt.SupportsUltracodeMode() {
				next.Ultracode = false
			}
		}
	}

	a.upsertProfileImmediateFor(sid, next)
}

func (a *app) executionProfilesSettingsSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	tx := a.tx(c)
	ps := &a.settingsDeferred.profiles
	previewSID := a.settingsPreviewServerID()
	if previewSID == localServerID && !ps.requestedInitial && len(a.agent.profiles) == 0 && len(a.agent.index.Profiles) == 0 {
		ps.requestedInitial = true
		a.agentListProfiles(localServerID, nil)
	}

	allProfiles := a.executionProfilesList()
	var builtIn []agentproto.ExecutionProfile
	for _, prof := range allProfiles {
		if agentproto.IsBuiltInProfileSlot(prof.ID) && !strings.EqualFold(prof.ID, agentproto.ProfileSlotInherit) {
			builtIn = append(builtIn, prof)
		}
	}

	first := false
	if len(firstArg) > 0 {
		first = firstArg[0]
	}
	// Built-in slots card.
	kit.SettingsHeading(c, p, tx.SchedProfilesBuiltInHeading(), first)
	kit.SettingsCard(c, card, func() {
		for i, prof := range builtIn {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			a.renderExecutionProfileRow(c, p, tx, prof)
		}
	})
	kit.SettingsFootnote(c, p, tx.SchedProfilesPermissionNote())

	if errText := a.profileStatusErrorFor(previewSID); errText != "" {
		ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Padding(6, 4, 0, 4).Selectable()
	}
}

func (a *app) renderProfileModelEffortPill(
	c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages,
	keyID string, prof agentproto.ExecutionProfile,
) {
	ps := &a.settingsDeferred.profiles
	tones := a.agentChatTones(t, p)
	isOpen := ps.pickerOpenID == keyID

	modelName := a.profileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
	shownEffort := strings.TrimSpace(prof.Effort)
	if shownEffort == "" {
		shownEffort = a.profileRecommendedEffort(prof.Driver, prof.ProviderInstanceID, prof.Model)
	}
	effortLbl := agentEffortLabel(tx, shownEffort)
	isFast := strings.EqualFold(prof.ServiceTier, "fast") && a.profileSupportsFast(prof.Driver, prof.Model)
	eng := profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)
	supportsUltrathink := a.providerCapabilitiesForServer(a.settingsPreviewServerID(), eng).SupportsPromptUltrathink
	is1M := supportsUltrathink && strings.EqualFold(strings.TrimSpace(prof.ContextWindow), "1m")
	isUltra := supportsUltrathink && prof.Ultracode

	pill := kit.RenderSettingsModelEffortPill(c, t, p, tones.Tertiary, tones.Secondary, tx, kit.SettingsModelEffortPillOpts{
		Key:         "profile-me-pill-" + keyID,
		Engine:      profileEngineIconKey(prof.Driver, prof.ProviderInstanceID),
		ModelName:   modelName,
		EffortLabel: effortLbl,
		IsFast:      isFast,
		Is1M:        is1M,
		IsUltra:     isUltra,
		IsOpen:      isOpen,
		MinWidth:    180,
		MaxWidth:    380,
	})

	pill.OnClick(func() {
		if isOpen {
			ps.closePicker()
		} else {
			ps.pickerOpenID = keyID
			ps.pickerOpenedAt = c.Now()
			ps.pickerListOpen = false
			ps.pickerQuery = ""
			ps.pickerScope = profileScopeForDriver(prof.Driver, prof.ProviderInstanceID)
			a.ensureScheduledTaskModelCatalogsAsync(a.settingsPreviewServerID())
		}
	})

	if isOpen {
		a.renderProfileModelEffortPopover(c, pill, profileModelEffortPopoverArgs{t: t, p: p, tones: tones, tx: tx, keyID: keyID, prof: prof})
	}
}

// renderProfileModelEffortPopover directly reuses Kong's shared composer Model·Effort·Agent
// popover component (vertical agent rail, Favorites, search, Cmd+1..9 shortcuts, pixel-art
// effort slider, and Fast toggle) so Settings and Composer share one exact UI and linked behavior.
func (a *app) renderProfileModelEffortPopover(c *ui.Context, anchor ui.Element, args profileModelEffortPopoverArgs) {
	t, p, tones, tx, keyID, prof := args.t, args.p, args.tones, args.tx, args.keyID, args.prof
	ps := &a.settingsDeferred.profiles
	open := ps.pickerOpenID == keyID
	if !open {
		return
	}

	effEngine := profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)
	shownEffort := strings.TrimSpace(prof.Effort)
	recEffort := a.profileRecommendedEffort(prof.Driver, prof.ProviderInstanceID, prof.Model)
	if shownEffort == "" {
		shownEffort = recEffort
	}
	isFast := a.profileSupportsFast(prof.Driver, prof.Model) && strings.EqualFold(prof.ServiceTier, "fast")

	previewSID := a.settingsPreviewServerID()
	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:              "profile-" + keyID,
		attachFrom:         ui.AnchorBottomEnd,
		attachTo:           ui.AnchorTopEnd,
		serverID:           previewSID,
		engine:             effEngine,
		canSwitchEngine:    true,
		model:              prof.Model,
		shownEffort:        shownEffort,
		fastMode:           isFast,
		contextWindow:      prof.ContextWindow,
		alwaysThinking:     prof.AlwaysThinking,
		ultracode:          prof.Ultracode,
		providerInstanceID: prof.ProviderInstanceID,
		hasOverride:        !strings.EqualFold(shownEffort, recEffort) || prof.ContextWindow != "" || prof.AlwaysThinking != nil || prof.Ultracode,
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
		agentModelsFn: func(engine string) []composerModelRowItem {
			if !a.providerCapabilitiesForServer(previewSID, engine).SupportsPromptUltrathink || engine == agentproto.EngineFake {
				return nil
			}
			if live := a.modelsForEngine(previewSID, engine); len(live) > 0 {
				return nil
			}
			lbl := a.engineDisplayLabel(tx, engine)
			ic := kit.EngineBrandIcon(engine)
			builtIn := agentproto.BuiltInClaudeModels()
			out := make([]composerModelRowItem, 0, len(builtIn))
			for _, m := range builtIn {
				out = append(out, composerModelRowItem{
					Engine:     engine,
					AgentLabel: lbl,
					AgentIcon:  ic,
					Value:      m.Model,
					Label:      m.DisplayName,
				})
			}
			return out
		},
		effortOptionsFn: func(engine, model string) []kit.SelectOption {
			drv, provID := profileDriverProviderForEngine(engine)
			return a.profileEffortOptions(tx, drv, provID, model)
		},
		recEffortFn: func(engine, model string) string {
			drv, provID := profileDriverProviderForEngine(engine)
			return a.profileRecommendedEffort(drv, provID, model)
		},
		supportsFastFn: func(engine, model string) bool {
			drv, _ := profileDriverProviderForEngine(engine)
			return a.profileSupportsFast(drv, model)
		},
		modelDisplayFn: func(engine, model string) string {
			drv, provID := profileDriverProviderForEngine(engine)
			return a.profileModelDisplayName(tx, drv, provID, model)
		},
		onSelectModel: func(engine, model string, closePopover bool) {
			drv, provID := profileDriverProviderForEngine(engine)
			a.applyProfileModelSelectionFor(tx, previewSID, prof, drv, provID, model)
			ps.pickerListOpen = false
			ps.pickerQuery = ""
			if closePopover {
				open = false
			}
		},
		onSelectEffort: func(val string) {
			next := prof.Clone()
			next.Effort = val
			a.upsertProfileImmediateFor(previewSID, next)
		},
		onToggleFast: func(nextFast bool) {
			nextTier := "standard"
			if nextFast {
				nextTier = "fast"
			}
			next := prof.Clone()
			next.ServiceTier = nextTier
			a.upsertProfileImmediateFor(previewSID, next)
		},
		onToggleContextWindow: func(nextWin string) {
			next := prof.Clone()
			next.ContextWindow = strings.TrimSpace(nextWin)
			a.upsertProfileImmediateFor(previewSID, next)
		},
		onToggleAlwaysThinking: func(nextThink *bool) {
			next := prof.Clone()
			next.AlwaysThinking = prefs.CloneBoolPtr(nextThink)
			a.upsertProfileImmediateFor(previewSID, next)
		},
		onToggleUltracode: func(nextUltra bool) {
			next := prof.Clone()
			next.Ultracode = nextUltra
			a.upsertProfileImmediateFor(previewSID, next)
		},
		onSelectProviderInstance: func(instID string) {
			next := prof.Clone()
			next.ProviderInstanceID = strings.TrimSpace(instID)
			a.upsertProfileImmediateFor(previewSID, next)
		},
		onReset: func() {
			next := prof.Clone()
			next.Effort = recEffort
			next.ContextWindow = ""
			next.AlwaysThinking = nil
			next.Ultracode = false
			a.upsertProfileImmediateFor(previewSID, next)
		},
	})
	if !open {
		ps.closePicker()
	}
}

func (a *app) renderExecutionProfileRow(c *ui.Context, p kit.Palette, tx locales.Messages, prof agentproto.ExecutionProfile) {
	t := c.Theme()
	title := executionProfileSlotTitle(tx, prof.ID)
	desc := executionProfileSlotDesc(tx, prof.ID)
	isInherit := strings.EqualFold(prof.ID, agentproto.ProfileSlotInherit)

	ui.Row(c.Key("profile-row-"+prof.ID)).FillWidth().Padding(11, 0).Gap(12).AlignItems(ui.Center).MinWidth(0).Children(func() {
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

		// Right side: Inherit calm badge OR Kong's shared Model·Effort pill.
		if isInherit {
			ui.Box(c.Key("profile-inherit-pill")).Padding(4, 10).Radius(6).Shrink(0).
				Background(p.Text.Alpha(0.045)).Children(func() {
				ui.Text(c, tx.SchedProfilesInheritFollows()).FontSize(12).TextColor(p.Muted).SingleLine()
			})
			return
		}

		a.renderProfileModelEffortPill(c, t, p, tx, prof.ID, prof)
	})
}
