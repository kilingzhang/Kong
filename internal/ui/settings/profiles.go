package settings

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type ExecutionProfilesState struct {
	RequestedInitial    bool
	StatusErrorByServer map[string]string

	// Shared Model·Effort·Fast·Agent popover state (one open at a time across rows).
	PickerOpenID         string
	PickerOpen           bool // cleared by the popover; PickerOpenID follows
	PickerOpenedAt       time.Time
	PickerStageChangedAt time.Time
	PickerListOpen       bool
	PickerQuery          string
	PickerScope          string
	PickerFavOnly        bool
	PickerExpanded       bool
}

func (ps *ExecutionProfilesState) ClosePicker() {
	ps.PickerOpenID = ""
	ps.PickerOpen = false
	ps.PickerListOpen = false
	ps.PickerQuery = ""
	ps.PickerExpanded = false
	ps.PickerOpenedAt = time.Time{}
	ps.PickerStageChangedAt = time.Time{}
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

func (s *Controller) ExecutionProfilesList() []agentproto.ExecutionProfile {
	previewSID := s.SettingsPreviewServerID()
	existing, _ := s.host.ExecutionProfilesRaw(previewSID)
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

func (s *Controller) ProfileModelDisplayName(tx locales.Messages, driver, providerInstance, model string) string {
	cur := strings.TrimSpace(model)
	eng := profileEngineIconKey(driver, providerInstance)
	sid := s.SettingsPreviewServerID()
	if cur != "" {
		for _, opt := range s.ModelSelectOptionsForEngine(tx, sid, eng) {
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

func (s *Controller) profileEffortOptions(tx locales.Messages, driver, providerInstance, model string) []kit.SelectOption {
	eng := profileEngineIconKey(driver, providerInstance)
	sid := s.SettingsPreviewServerID()
	if opts := s.EffortSelectOptionsForEngine(tx, sid, eng, model); len(opts) > 0 {
		return opts
	}
	if s.ProviderCapabilitiesForServer(sid, eng).SupportsPromptUltrathink {
		return []kit.SelectOption{
			{Value: "low", Label: kit.AgentEffortLabel(tx, "low")},
			{Value: "medium", Label: kit.AgentEffortLabel(tx, "medium")},
			{Value: "high", Label: kit.AgentEffortLabel(tx, "high")},
			{Value: "max", Label: kit.AgentEffortLabel(tx, "max")},
		}
	}
	return []kit.SelectOption{
		{Value: "low", Label: kit.AgentEffortLabel(tx, "low")},
		{Value: "medium", Label: kit.AgentEffortLabel(tx, "medium")},
		{Value: "high", Label: kit.AgentEffortLabel(tx, "high")},
	}
}

func (s *Controller) profileRecommendedEffort(driver, providerInstance, model string) string {
	eng := profileEngineIconKey(driver, providerInstance)
	sid := s.SettingsPreviewServerID()
	if def := s.DefaultEffortForEngineModel(sid, eng, model); def != "" {
		return def
	}
	if s.ProviderCapabilitiesForServer(sid, eng).SupportsPromptUltrathink {
		return "high"
	}
	return "medium"
}

func (s *Controller) profileSupportsFast(driver, model string) bool {
	sid := s.SettingsPreviewServerID()
	return s.ModelSupportsFastForEngine(sid, profileEngineIconKey(driver, ""), model)
}

func (s *Controller) setProfileStatusError(serverID, msg string) {
	sid := kit.NormalizeServerID(serverID)
	if s.Profiles.StatusErrorByServer == nil {
		s.Profiles.StatusErrorByServer = make(map[string]string)
	}
	if msg == "" {
		delete(s.Profiles.StatusErrorByServer, sid)
	} else {
		s.Profiles.StatusErrorByServer[sid] = msg
	}
}

func (s *Controller) profileStatusErrorFor(serverID string) string {
	if s.Profiles.StatusErrorByServer == nil {
		return ""
	}
	return s.Profiles.StatusErrorByServer[kit.NormalizeServerID(serverID)]
}

func (s *Controller) upsertProfileImmediateFor(serverID string, prof agentproto.ExecutionProfile) {
	if prof.ProviderInstanceID == "" && prof.Driver != "" {
		prof.ProviderInstanceID = prof.Driver + ":default"
	}
	sid := kit.NormalizeServerID(serverID)
	s.setProfileStatusError(sid, "")
	s.host.UpsertProfileAsync(sid, prof, func(_ agentproto.ExecutionProfile, err error) {
		if err != nil {
			s.setProfileStatusError(sid, err.Error())
			s.host.InvalidateAllWindows()
			return
		}
		if sid != kit.LocalServerID {
			s.host.ListProfilesAsync(sid, func(list []agentproto.ExecutionProfile, lErr error) {
				if lErr == nil {
					s.StoreRemoteProfiles(sid, list)
					s.host.InvalidateAllWindows()
				}
			})
		}
	})
}

func (s *Controller) applyProfileModelSelectionFor(tx locales.Messages, serverID string, prof agentproto.ExecutionProfile, driver, providerID, model string) {
	sid := kit.NormalizeServerID(serverID)
	next := prof.Clone()
	next.Driver = driver
	if providerID != "" {
		next.ProviderInstanceID = providerID
	} else if next.ProviderInstanceID == "" || strings.HasSuffix(next.ProviderInstanceID, ":default") {
		next.ProviderInstanceID = driver + ":default"
	}
	next.Model = model

	// Link effort to the newly selected model's real supported efforts.
	effortOpts := s.profileEffortOptions(tx, next.Driver, next.ProviderInstanceID, next.Model)
	effortValid := false
	for _, opt := range effortOpts {
		if strings.EqualFold(opt.Value, next.Effort) {
			effortValid = true
			break
		}
	}
	if !effortValid {
		next.Effort = s.profileRecommendedEffort(next.Driver, next.ProviderInstanceID, next.Model)
	}
	// Link fast mode to model capability.
	if strings.EqualFold(next.ServiceTier, "fast") && !s.profileSupportsFast(next.Driver, next.Model) {
		next.ServiceTier = "standard"
	}
	if !strings.EqualFold(next.Driver, agentproto.DriverClaude) {
		next.ContextWindow = ""
		next.AlwaysThinking = nil
		next.Ultracode = false
	} else {
		if modOpt, ok := s.ModelOptionForEngine(sid, agentproto.EngineClaude, next.Model); ok {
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

	s.upsertProfileImmediateFor(sid, next)
}

func (s *Controller) executionProfilesSettingsSection(c *ui.Context, p kit.Palette, card ui.Color, firstArg ...bool) {
	tx := s.host.Tx(c)
	ps := &s.Profiles
	previewSID := s.SettingsPreviewServerID()
	_, localEmpty := s.host.ExecutionProfilesRaw(previewSID)
	if previewSID == kit.LocalServerID && !ps.RequestedInitial && localEmpty {
		ps.RequestedInitial = true
		s.host.ListProfilesAsync(kit.LocalServerID, nil)
	}

	allProfiles := s.ExecutionProfilesList()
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
	kit.SettingsHeading(c, p, tx.SchedProfilesBuiltInHeading(), first)
	kit.SettingsCard(c, card, func() {
		for i, prof := range builtIn {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			s.renderExecutionProfileRow(c, p, tx, prof)
		}
	})
	kit.SettingsFootnote(c, p, tx.SchedProfilesPermissionNote())

	if errText := s.profileStatusErrorFor(previewSID); errText != "" {
		ui.Text(c, errText).FontSize(12).TextColor(p.Danger).Padding(6, 4, 0, 4).Selectable()
	}
}

func (s *Controller) renderProfileModelEffortPill(
	c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages,
	keyID string, prof agentproto.ExecutionProfile,
) {
	ps := &s.Profiles
	secondary, tertiary := s.host.AgentChatTones(t, p)
	isOpen := ps.PickerOpenID == keyID

	modelName := s.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
	shownEffort := strings.TrimSpace(prof.Effort)
	if shownEffort == "" {
		shownEffort = s.profileRecommendedEffort(prof.Driver, prof.ProviderInstanceID, prof.Model)
	}
	effortLbl := kit.AgentEffortLabel(tx, shownEffort)
	isFast := strings.EqualFold(prof.ServiceTier, "fast") && s.profileSupportsFast(prof.Driver, prof.Model)
	eng := profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)
	supportsUltrathink := s.ProviderCapabilitiesForServer(s.SettingsPreviewServerID(), eng).SupportsPromptUltrathink
	is1M := supportsUltrathink && strings.EqualFold(strings.TrimSpace(prof.ContextWindow), "1m")
	isUltra := supportsUltrathink && prof.Ultracode

	pill := kit.RenderSettingsModelEffortPill(c, t, p, tertiary, secondary, tx, kit.SettingsModelEffortPillOpts{
		Key:         "profile-me-pill-" + keyID,
		Engine:      eng,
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
			ps.ClosePicker()
		} else {
			ps.PickerOpenID = keyID
			ps.PickerOpen = true
			ps.PickerOpenedAt = c.Now()
			ps.PickerListOpen = false
			ps.PickerQuery = ""
			ps.PickerScope = profileScopeForDriver(prof.Driver, prof.ProviderInstanceID)
			s.host.EnsureScheduledTaskModelCatalogsAsync(s.SettingsPreviewServerID())
		}
	})

	if isOpen {
		s.renderProfileModelEffortPopover(c, pill, tx, keyID, prof)
	}
}

func (s *Controller) renderProfileModelEffortPopover(
	c *ui.Context, anchor ui.Element, tx locales.Messages,
	keyID string, prof agentproto.ExecutionProfile,
) {
	ps := &s.Profiles
	if ps.PickerOpenID != keyID {
		return
	}
	if !ps.PickerOpen {
		ps.ClosePicker()
		return
	}

	effEngine := profileEngineIconKey(prof.Driver, prof.ProviderInstanceID)
	shownEffort := strings.TrimSpace(prof.Effort)
	recEffort := s.profileRecommendedEffort(prof.Driver, prof.ProviderInstanceID, prof.Model)
	if shownEffort == "" {
		shownEffort = recEffort
	}
	isFast := s.profileSupportsFast(prof.Driver, prof.Model) && strings.EqualFold(prof.ServiceTier, "fast")

	previewSID := s.SettingsPreviewServerID()
	s.host.RenderModelEffortPopover(c, anchor, ModelEffortPopoverOpts{
		KeyID:                       "profile-" + keyID,
		AttachFrom:                  ui.AnchorBottomEnd,
		AttachTo:                    ui.AnchorTopEnd,
		ServerID:                    previewSID,
		Engine:                      effEngine,
		CanSwitchEngine:             true,
		Model:                       prof.Model,
		ShownEffort:                 shownEffort,
		FastMode:                    isFast,
		ContextWindow:               prof.ContextWindow,
		AlwaysThinking:              prof.AlwaysThinking,
		Ultracode:                   prof.Ultracode,
		ProviderInstanceID:          prof.ProviderInstanceID,
		HasOverride:                 !strings.EqualFold(shownEffort, recEffort) || prof.ContextWindow != "" || prof.AlwaysThinking != nil || prof.Ultracode,
		State: ModelEffortPickerState{
			Open:           &ps.PickerOpen,
			ListOpen:       &ps.PickerListOpen,
			Query:          &ps.PickerQuery,
			Scope:          &ps.PickerScope,
			FavOnly:        &ps.PickerFavOnly,
			Expanded:       &ps.PickerExpanded,
			OpenedAt:       &ps.PickerOpenedAt,
			StageChangedAt: &ps.PickerStageChangedAt,
		},
		EffortOptionsFn: func(engine, model string) []kit.SelectOption {
			drv, provID := agentproto.DriverAndInstanceForEngine(engine)
			return s.profileEffortOptions(tx, drv, provID, model)
		},
		RecEffortFn: func(engine, model string) string {
			drv, provID := agentproto.DriverAndInstanceForEngine(engine)
			return s.profileRecommendedEffort(drv, provID, model)
		},
		SupportsFastFn: func(engine, model string) bool {
			drv, _ := agentproto.DriverAndInstanceForEngine(engine)
			return s.profileSupportsFast(drv, model)
		},
		ModelDisplayFn: func(engine, model string) string {
			drv, provID := agentproto.DriverAndInstanceForEngine(engine)
			return s.ProfileModelDisplayName(tx, drv, provID, model)
		},
		OnSelectModel: func(engine, model string, closePopover bool) {
			drv, provID := agentproto.DriverAndInstanceForEngine(engine)
			s.applyProfileModelSelectionFor(tx, previewSID, prof, drv, provID, model)
			ps.PickerListOpen = false
			ps.PickerQuery = ""
			if closePopover {
				ps.PickerOpen = false
			}
		},
		OnSelectEffort: func(val string) {
			next := prof.Clone()
			next.Effort = val
			s.upsertProfileImmediateFor(previewSID, next)
		},
		OnToggleFast: func(nextFast bool) {
			nextTier := "standard"
			if nextFast {
				nextTier = "fast"
			}
			next := prof.Clone()
			next.ServiceTier = nextTier
			s.upsertProfileImmediateFor(previewSID, next)
		},
		OnToggleContextWindow: func(nextWin string) {
			next := prof.Clone()
			next.ContextWindow = strings.TrimSpace(nextWin)
			s.upsertProfileImmediateFor(previewSID, next)
		},
		OnToggleAlwaysThinking: func(nextThink *bool) {
			next := prof.Clone()
			next.AlwaysThinking = prefs.CloneBoolPtr(nextThink)
			s.upsertProfileImmediateFor(previewSID, next)
		},
		OnToggleUltracode: func(nextUltra bool) {
			next := prof.Clone()
			next.Ultracode = nextUltra
			s.upsertProfileImmediateFor(previewSID, next)
		},
		OnSelectProviderInstance: func(instID string) {
			next := prof.Clone()
			next.ProviderInstanceID = strings.TrimSpace(instID)
			s.upsertProfileImmediateFor(previewSID, next)
		},
		OnReset: func() {
			next := prof.Clone()
			next.Effort = recEffort
			next.ContextWindow = ""
			next.AlwaysThinking = nil
			next.Ultracode = false
			s.upsertProfileImmediateFor(previewSID, next)
		},
	})
	if !ps.PickerOpen {
		ps.ClosePicker()
	}
}

func (s *Controller) renderExecutionProfileRow(c *ui.Context, p kit.Palette, tx locales.Messages, prof agentproto.ExecutionProfile) {
	t := c.Theme()
	title := kit.ExecutionProfileSlotTitle(tx, prof.ID)
	desc := executionProfileSlotDesc(tx, prof.ID)
	isInherit := strings.EqualFold(prof.ID, agentproto.ProfileSlotInherit)

	ui.Row(c.Key("profile-row-"+prof.ID)).FillWidth().Padding(11, 0).Gap(12).AlignItems(ui.Center).MinWidth(0).Children(func() {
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

		if isInherit {
			ui.Box(c.Key("profile-inherit-pill")).Padding(4, 10).Radius(6).Shrink(0).
				Background(p.Text.Alpha(0.045)).Children(func() {
				ui.Text(c, tx.SchedProfilesInheritFollows()).FontSize(12).TextColor(p.Muted).SingleLine()
			})
			return
		}

		s.renderProfileModelEffortPill(c, t, p, tx, prof.ID, prof)
	})
}
