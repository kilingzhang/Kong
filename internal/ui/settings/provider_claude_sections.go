package settings

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) syncClaudeSettingsForm(previewSID string) (agentproto.ClaudeStatus, bool, *agentchat.ClaudeSettingsFormState, bool, bool, *agentchat.ClaudeStatusQuery) {
	st, loaded := s.ClaudeStatusForServer(previewSID)
	form := s.claudeFormForServer(previewSID)

	if !form.Inited || !claudeConfigEqual(form.LastSynced, st.Config) {
		form.Inited = true
		form.LastSynced = st.Config
		form.ActiveInstanceID = strings.TrimSpace(st.Config.ActiveInstanceID)
		if form.ActiveInstanceID == "" {
			form.ActiveInstanceID = agentproto.DefaultClaudeInstanceID
		}
		form.ConfigDir = st.Config.ConfigDir
		if st.Config.AutoCompactWindow > 0 {
			form.AutoCompactStr = strconv.FormatInt(st.Config.AutoCompactWindow, 10)
		} else {
			form.AutoCompactStr = ""
		}
		form.DefaultEffort = strings.TrimSpace(st.Config.DefaultEffort)
		form.IdleCompactMode = st.Config.IdleCompactionMode
		if form.IdleCompactMode == "" {
			form.IdleCompactMode = agentproto.ClaudeIdleCompactionReturn
		}
		form.LaunchArgs = st.Config.LaunchArgs
		form.CustomModels = strings.Join(st.Config.CustomModels, ", ")
		form.EnvText = formatClaudeEnvText(st.Config.Env)
	}

	hasControlBackend := s.host.HasControlBackendFor(previewSID)
	query := form.StatusQuery
	if !query.Matches(s.host.ServerGenFor(previewSID), false) {
		query = nil
	}
	if hasControlBackend && !loaded && query == nil {
		s.RefreshClaudeStatusForServerAsync(previewSID, false)
		query = form.StatusQuery
	}
	busy := form.Busy || (query != nil && query.Err == nil)
	return st, loaded, form, hasControlBackend, busy, query
}

type claudeAccountSectionProps struct {
	p                 kit.Palette
	tx                locales.Messages
	previewSID        string
	form              *agentchat.ClaudeSettingsFormState
	busy              bool
	hasControlBackend bool
}

func claudeInstanceSelectOptions(tx locales.Messages, st agentproto.ClaudeStatus) []kit.SelectOption {
	opts := make([]kit.SelectOption, 0, max(1, len(st.Config.Instances)))
	if len(st.Config.Instances) == 0 {
		return append(opts, kit.SelectOption{
			Value: agentproto.DefaultClaudeInstanceID,
			Label: tx.ClaudeAccountProfileDefaultName(),
		})
	}
	for _, inst := range st.Config.Instances {
		label := strings.TrimSpace(inst.Name)
		if label == "" || (inst.ID == agentproto.DefaultClaudeInstanceID && strings.EqualFold(label, "Default")) {
			label = tx.ClaudeAccountProfileDefaultName()
		}
		opts = append(opts, kit.SelectOption{Value: inst.ID, Label: label})
	}
	return opts
}

func claudeAccountStatusSummary(tx locales.Messages, st agentproto.ClaudeStatus, loaded bool) string {
	if !st.Installed {
		if loaded {
			return tx.ClaudeStatusMissingBinary()
		}
		return tx.ClaudeAccountStatusUnknown()
	}
	switch st.AuthStatus {
	case agentproto.ClaudeAuthStatusAuthenticated:
		parts := []string{tx.ClaudeAccountStatusSignedIn()}
		if st.Account.AccountLabel != "" {
			parts = append(parts, st.Account.AccountLabel)
		}
		if st.PlanLabel != "" {
			parts = append(parts, st.PlanLabel)
		}
		if st.APIProvider != "" && st.APIProvider != "firstParty" {
			parts = append(parts, tx.ClaudeAccountProviderMetaFmt(st.APIProvider))
		}
		if st.CustomEndpoint != "" {
			parts = append(parts, tx.ClaudeAccountEndpointMetaFmt(st.CustomEndpoint))
		}
		if st.TokenSource != "" && st.TokenSource != "none" {
			parts = append(parts, tx.ClaudeAccountTokenSourceMetaFmt(st.TokenSource))
		}
		if len(st.Models) > 0 {
			parts = append(parts, tx.ClaudeAccountModelsFmt(strconv.Itoa(len(st.Models))))
		}
		return strings.Join(parts, " · ")
	case agentproto.ClaudeAuthStatusUnauthenticated:
		return tx.ClaudeAccountStatusSignedOut()
	default:
		return tx.ClaudeAccountStatusUnknown()
	}
}

func (s *Controller) renderClaudeAddInstanceRow(c *ui.Context, props claudeAccountSectionProps) {
	p, tx, form := props.p, props.tx, props.form
	t := c.Theme()
	kit.SettingsRule(c, p)
	createInstance := func() {
		name := strings.TrimSpace(form.NewInstanceName)
		dir := strings.TrimSpace(form.NewInstanceDir)
		if name == "" && dir == "" {
			return
		}
		form.AddingInstance = false
		form.NewInstanceName = ""
		form.NewInstanceDir = ""
		s.RunClaudeRPCForServer(props.previewSID, "provider.instances.upsert", map[string]any{
			"driver":   agentproto.EngineClaude,
			"instance": agentproto.ClaudeAccountInstance{Name: name, ConfigDir: dir},
		}, 25*time.Second)
	}
	ui.Row(c).Padding(8, 0).Gap(6).AlignItems(ui.Center).Children(func() {
		nameIn := ui.TextInputBase(c.Key("claude-settings-instance-new-name"), &form.NewInstanceName).
			Width(180).Height(28).Padding(0, 8).Radius(7).
			FontSize(kit.FontLabel).TextColor(p.Text).PlaceholderColor(p.Muted).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Placeholder(tx.ClaudeAccountProfileNamePlaceholder()).
			Label(tx.ClaudeAccountProfileNamePlaceholder())
		nameIn.OnSubmit(createInstance)

		dirIn := ui.TextInputBase(c.Key("claude-settings-instance-new-dir"), &form.NewInstanceDir).
			Grow(1).MinWidth(160).Height(28).Padding(0, 8).Radius(7).
			FontSize(kit.FontLabel).TextColor(p.Text).PlaceholderColor(p.Muted).
			Background(p.SurfaceSubtle).Border(0.5, p.Border).
			Placeholder(tx.ClaudeAccountProfileDirPlaceholder()).
			Label(tx.ClaudeAccountProfileDirPlaceholder())
		dirIn.OnSubmit(createInstance)

		createBtn := ui.ButtonBase(c.Key("claude-settings-instance-create")).
			Height(28).Padding(0, 10).Radius(7).Center().
			Background(p.Accent).
			Disabled(props.busy || !props.hasControlBackend || (strings.TrimSpace(form.NewInstanceName) == "" && strings.TrimSpace(form.NewInstanceDir) == "")).
			Label(tx.ClaudeAccountProfileCreateAction())
		createBtn.Children(func() {
			ui.Text(c, tx.ClaudeAccountProfileCreateAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.AccentOnSolid).SingleLine()
		})
		createBtn.OnClick(createInstance)

		cancelBtn := ui.ButtonBase(c.Key("claude-settings-instance-cancel")).
			Height(28).Padding(0, 10).Radius(7).Center().
			Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
			Label(tx.ClaudeAccountProfileCancelAction())
		cancelBtn.Children(func() {
			ui.Text(c, tx.ClaudeAccountProfileCancelAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
		})
		cancelBtn.OnClick(func() {
			form.AddingInstance = false
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *Controller) renderClaudeAccountStatusRow(c *ui.Context, props claudeAccountSectionProps, st agentproto.ClaudeStatus, loaded bool, query *agentchat.ClaudeStatusQuery) {
	p, tx := props.p, props.tx
	t := c.Theme()
	statusSummary := claudeAccountStatusSummary(tx, st, loaded)
	kit.SettingsRow(c, p, tx.ClaudeAccountStatusTitle(), statusSummary, func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if st.Installed && st.AuthStatus != agentproto.ClaudeAuthStatusAuthenticated {
				signBtn := ui.ButtonBase(c.Key("claude-settings-signin")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(p.Accent).Disabled(props.busy || !props.hasControlBackend).
					Label(tx.ClaudeBannerSignInAction())
				signBtn.Children(func() {
					ui.Text(c, tx.ClaudeBannerSignInAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.AccentOnSolid).SingleLine()
				})
				signBtn.OnClick(func() {
					s.RunClaudeRPCForServer(props.previewSID, "provider.auth.login", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
				})
			}
			retryInitial := !loaded && query != nil && query.Err != nil
			if st.Installed || retryInitial {
				refBtn := ui.ButtonBase(c.Key("claude-settings-refresh")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(props.busy || !props.hasControlBackend).
					Label(tx.ClaudeAccountRefreshAction())
				refBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountRefreshAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				refBtn.OnClick(func() {
					if retryInitial {
						s.RefreshClaudeStatusForServerAsync(props.previewSID, true)
						return
					}
					s.RunClaudeRPCForServer(props.previewSID, "provider.refresh", map[string]any{"driver": agentproto.EngineClaude, "refresh_models": true}, 25*time.Second)
				})
			}
			if st.Installed && st.AuthStatus == agentproto.ClaudeAuthStatusAuthenticated && st.CustomEndpoint == "" && (st.APIProvider == "" || st.APIProvider == "firstParty") {
				outBtn := ui.ButtonBase(c.Key("claude-settings-signout")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(props.busy || !props.hasControlBackend).
					Label(tx.ClaudeAccountSignOutAction())
				outBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountSignOutAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine()
				})
				outBtn.OnClick(func() {
					s.RunClaudeRPCForServer(props.previewSID, "provider.auth.logout", map[string]any{"driver": agentproto.EngineClaude}, 20*time.Second)
				})
			}
		})
	})
}

func (s *Controller) claudeAccountMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	t := c.Theme()
	previewSID := s.SettingsPreviewServerID()
	st, loaded, form, hasControlBackend, busy, query := s.syncClaudeSettingsForm(previewSID)
	props := claudeAccountSectionProps{
		p: p, tx: tx, previewSID: previewSID, form: form,
		busy: busy, hasControlBackend: hasControlBackend,
	}
	instanceOpts := claudeInstanceSelectOptions(tx, st)
	activeInstID := strings.TrimSpace(form.ActiveInstanceID)
	if activeInstID == "" {
		activeInstID = agentproto.DefaultClaudeInstanceID
	}

	kit.SettingsHeading(c, p, tx.ClaudeAccountHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.ClaudeAccountProfileTitle(), tx.ClaudeAccountProfileDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsSelect(c.Key("claude-settings-instance"), &form.ActiveInstanceID, instanceOpts).
					MinWidth(160).Label(tx.ClaudeAccountProfileTitle()).
					Disabled(busy || !hasControlBackend).
					OnChange(func() {
						s.RunClaudeRPCForServer(previewSID, "provider.instances.select", map[string]any{
							"driver": agentproto.EngineClaude,
							"id":     form.ActiveInstanceID,
						}, 25*time.Second)
					})
				addBtn := ui.ButtonBase(c.Key("claude-settings-instance-add")).
					Height(28).Padding(0, 10).Radius(7).Center().
					Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
					Disabled(busy || !hasControlBackend).
					Label(tx.ClaudeAccountProfileAddAction())
				addBtn.Children(func() {
					ui.Text(c, tx.ClaudeAccountProfileAddAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
				addBtn.OnClick(func() {
					form.AddingInstance = !form.AddingInstance
					s.host.InvalidateAllWindows()
				})
				if activeInstID != agentproto.DefaultClaudeInstanceID {
					remBtn := ui.ButtonBase(c.Key("claude-settings-instance-remove")).
						Height(28).Padding(0, 10).Radius(7).Center().
						Background(t.Text.Alpha(0.06)).Border(0.5, p.Border).
						Disabled(busy || !hasControlBackend).
						Label(tx.ClaudeAccountProfileRemoveAction())
					remBtn.Children(func() {
						ui.Text(c, tx.ClaudeAccountProfileRemoveAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Danger).SingleLine()
					})
					remBtn.OnClick(func() {
						s.RunClaudeRPCForServer(previewSID, "provider.instances.remove", map[string]any{
							"driver": agentproto.EngineClaude,
							"id":     activeInstID,
						}, 25*time.Second)
					})
				}
			})
		})

		if form.AddingInstance {
			s.renderClaudeAddInstanceRow(c, props)
		}

		kit.SettingsRule(c, p)
		s.renderClaudeAccountStatusRow(c, props, st, loaded, query)

		if msg := strings.TrimSpace(st.VersionUpgradeMessage); msg != "" {
			kit.SettingsRule(c, p)
			ui.Row(c.Key("claude-settings-upgrade-advisory")).FillWidth().Padding(8, 10).Margin(8, 0, 8, 0).Radius(8).
				Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
				ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
			})
		} else if len(st.UpdateRequiredModels) > 0 {
			names := make([]string, 0, len(st.UpdateRequiredModels))
			for _, um := range st.UpdateRequiredModels {
				if lbl := strings.TrimSpace(um.Name); lbl != "" {
					names = append(names, lbl)
				} else if um.Slug != "" {
					names = append(names, um.Slug)
				}
			}
			if len(names) > 0 {
				kit.SettingsRule(c, p)
				ui.Row(c.Key("claude-settings-update-models-advisory")).FillWidth().Padding(8, 10).Margin(8, 0, 8, 0).Radius(8).
					Background(p.WarningContainer).Border(0.5, p.Warning.Alpha(0.35)).Children(func() {
					ui.Text(c, tx.ClaudeAccountUpdateRequiredFmt(strings.Join(names, ", "))).FontSize(kit.FontLabel).TextColor(p.WarningOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}
		}

		feedback := form.FeedbackErr
		if feedback == "" && query != nil && query.Err != nil && !loaded {
			feedback = query.Err.Error()
		}
		if feedback != "" {
			kit.SettingsRule(c, p)
			ui.Row(c).Padding(8, 0).Children(func() {
				ui.Text(c, pathfmt.ShortenHomeInText(feedback)).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
			})
		}
	})
}

func (s *Controller) claudeAccountAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	previewSID := s.SettingsPreviewServerID()
	st, _, form, hasControlBackend, busy, _ := s.syncClaudeSettingsForm(previewSID)
	runTargetClaude := func(method string, payload any, timeout time.Duration, _ bool) {
		s.RunClaudeRPCForServer(previewSID, method, payload, timeout)
	}
	saveCfg := func() {
		next := st.Config
		next.ConfigDir = strings.TrimSpace(form.ConfigDir)
		next.IdleCompactionMode = strings.TrimSpace(form.IdleCompactMode)
		next.LaunchArgs = strings.TrimSpace(form.LaunchArgs)
		next.CustomModels = parseClaudeCustomModelsText(form.CustomModels)
		next.Env = parseClaudeEnvText(form.EnvText)
		if rawWin := strings.TrimSpace(form.AutoCompactStr); rawWin != "" {
			n, err := strconv.ParseInt(rawWin, 10, 64)
			if err != nil || n <= 0 {
				form.FeedbackErr = tx.ClaudeAccountAutoCompactTitle() + ": " + rawWin
				s.host.QueueToast("error", form.FeedbackErr, "")
				s.host.InvalidateAllWindows()
				return
			}
			next.AutoCompactWindow = n
		} else {
			next.AutoCompactWindow = 0
		}
		runTargetClaude("provider.configure", map[string]any{
			"driver": agentproto.EngineClaude,
			"config": next,
		}, 25*time.Second, true)
	}

	kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-config-dir", &form.ConfigDir,
				tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		idleOpts := []kit.SelectOption{
			{Value: agentproto.ClaudeIdleCompactionReturn, Label: tx.ClaudeAccountIdleCompactReturn()},
			{Value: agentproto.ClaudeIdleCompactionBeforeExpiry, Label: tx.ClaudeAccountIdleCompactBeforeExpiry()},
			{Value: agentproto.ClaudeIdleCompactionAfterIdle, Label: tx.ClaudeAccountIdleCompactAfterIdle()},
			{Value: agentproto.ClaudeIdleCompactionNever, Label: tx.ClaudeAccountIdleCompactNever()},
		}
		kit.SettingsRow(c, p, tx.ClaudeAccountIdleCompactTitle(), tx.ClaudeAccountIdleCompactDesc(), func() {
			kit.SettingsSelect(c.Key("claude-settings-idle-compact"), &form.IdleCompactMode, idleOpts).
				Width(220).Label(tx.ClaudeAccountIdleCompactTitle()).
				Disabled(busy || !hasControlBackend).
				OnChange(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-auto-compact", &form.AutoCompactStr,
				tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-launch-args", &form.LaunchArgs,
				tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-custom-models", &form.CustomModels,
				tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvDesc(), func() {
			kit.SettingsTextField(c, "claude-settings-env", &form.EnvText,
				tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		ui.Row(c).FillWidth().Padding(9, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if form.FeedbackErr != "" {
				ui.Text(c, form.FeedbackErr).FontSize(kit.FontLabel).TextColor(p.Danger).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			} else if form.FeedbackMsg != "" {
				ui.Text(c, form.FeedbackMsg).FontSize(kit.FontLabel).TextColor(p.Success).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
			kit.SettingsPrimaryButton(c, "claude-settings-advanced-save", p, tx.ClaudeAccountSaveAction()).
				Disabled(busy || !hasControlBackend).
				OnClick(saveCfg)
		})
		s.renderAgentRuntimeRestartRow(c, p, agentproto.EngineClaude)
	})
}
