package settings

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// followClaude fills the form for Claude with what a device keeps, and asks the
// device when it has not told yet.
func (s *Controller) followClaude(sid string) {
	st, loaded := s.ClaudeStatusForServer(sid)
	form := s.claudeFormForServer(sid)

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

	if !loaded && s.host.HasControlBackendFor(sid) && !form.StatusQuery.Matches(s.host.ServerGenFor(sid), false) {
		s.RefreshClaudeStatusForServerAsync(sid, false)
	}
}

// claudeQueryError is why a device could not tell about Claude when it was
// first asked.
func (s *Controller) claudeQueryError(sid string) string {
	q := s.claudeFormForServer(sid).StatusQuery
	if _, loaded := s.ClaudeStatusForServer(sid); loaded || !q.Matches(s.host.ServerGenFor(sid), false) || q.Err == nil {
		return ""
	}
	return q.Err.Error()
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

// claudePage is the part of Claude's page about its account.
type claudePage struct {
	*page
	p  kit.Palette
	tx locales.Messages
	// stopped says that nothing can be changed at the moment.
	stopped func() bool
}

func (s claudePage) status() agentproto.ClaudeStatus {
	st, _ := s.ClaudeStatusForServer(s.target)
	return st
}

func (s claudePage) form() *agentchat.ClaudeSettingsFormState { return s.claudeFormForServer(s.target) }

// field is where the form keeps one of its texts.
func (s claudePage) field(of func(form *agentchat.ClaudeSettingsFormState) *string) *ui.Signal[string] {
	return live.Field(func() *string { return of(s.form()) })
}

// run asks the device to do something with Claude, more being pairs of a name
// and a value that go along.
func (s claudePage) run(method string, timeout time.Duration, more ...any) {
	params := map[string]any{"driver": agentproto.EngineClaude}
	for i := 0; i+1 < len(more); i += 2 {
		params[more[i].(string)] = more[i+1]
	}
	s.RunClaudeRPCForServer(s.target, method, params, timeout)
}

func (s *page) claudePage(p kit.Palette) claudePage {
	live.Sync(func() { s.followClaude(s.target) })
	return claudePage{page: s, p: p, tx: s.host.Tx(), stopped: live.Of(func() bool {
		return s.ClaudeLoadingForServer(s.target) || !s.host.HasControlBackendFor(s.target)
	})}
}

func (s *page) claudeAccountMainSection(p kit.Palette, card style.Color) {
	s.claudePage(p).account(card)
}

func (s claudePage) account(card style.Color) {
	p, tx := s.p, s.tx
	chosen := func() string {
		return kit.FirstNonEmptyString(strings.TrimSpace(s.form().ActiveInstanceID), agentproto.DefaultClaudeInstanceID)
	}
	kit.SettingsHeading(p, tx.ClaudeAccountHeading())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.ClaudeAccountProfileTitle(), tx.ClaudeAccountProfileDesc(), func() {
			ui.Row().Style(style.Gap(6)).Children(func() {
				id := s.field(func(f *agentchat.ClaudeSettingsFormState) *string { return &f.ActiveInstanceID })
				kit.SettingsSelect(id, func() []kit.SelectOption { return claudeInstanceSelectOptions(tx, s.status()) }).Key("claude-settings-instance").
					Style(style.MinWidth(160)).Label(tx.ClaudeAccountProfileTitle()).Disabled(s.stopped).
					OnChange(func() { s.run("provider.instances.select", 25*time.Second, "id", id.Peek()) })
				kit.SettingsButton("claude-settings-instance-add", p, tx.ClaudeAccountProfileAddAction()).Disabled(s.stopped).
					OnClick(func() { s.form().AddingInstance = !s.form().AddingInstance })
				live.Show(func() bool { return chosen() != agentproto.DefaultClaudeInstanceID }, func() {
					kit.SettingsButton("claude-settings-instance-remove", p, tx.ClaudeAccountProfileRemoveAction()).Style(style.TextColor(p.Danger)).Disabled(s.stopped).
						OnClick(func() { s.run("provider.instances.remove", 25*time.Second, "id", chosen()) })
				})
			})
		})
		live.Show(func() bool { return s.form().AddingInstance }, s.addInstanceRow)

		kit.SettingsRule(p)
		s.statusRow()
		live.Show(func() bool { return s.advice() != "" }, func() {
			kit.SettingsRule(p)
			ui.Box().Key("claude-settings-advice").Style(style.Width(style.Fill), style.Padding(8, 10), style.Margin(8, 0), style.Radius(8), style.Background(p.WarningContainer),
				style.BorderWidth(0.5), style.BorderColor(p.Warning.Alpha(0.35))).Children(func() {
				ui.Text(live.Of(s.advice)).Style(style.FontSize(kit.FontLabel), style.TextColor(p.WarningOnContainer)).Selectable()
			})
		})
		problem := func() string {
			return pathfmt.ShortenHomeInText(kit.FirstNonEmptyString(s.form().FeedbackErr, s.claudeQueryError(s.target)))
		}
		live.Show(func() bool { return problem() != "" }, func() {
			kit.SettingsRule(p)
			ui.Text(live.Of(problem)).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.Margin(8, 0)).Selectable()
		})
	})
}

// addInstanceRow asks for the name and the folder of another account.
func (s claudePage) addInstanceRow() {
	p, tx := s.p, s.tx
	name := s.field(func(f *agentchat.ClaudeSettingsFormState) *string { return &f.NewInstanceName })
	dir := s.field(func(f *agentchat.ClaudeSettingsFormState) *string { return &f.NewInstanceDir })
	empty := func() bool { return strings.TrimSpace(name.Get()) == "" && strings.TrimSpace(dir.Get()) == "" }
	create := func() {
		if empty() {
			return
		}
		next := agentproto.ClaudeAccountInstance{Name: strings.TrimSpace(name.Peek()), ConfigDir: strings.TrimSpace(dir.Peek())}
		form := s.form()
		form.AddingInstance, form.NewInstanceName, form.NewInstanceDir = false, "", ""
		s.run("provider.instances.upsert", 25*time.Second, "instance", next)
	}
	kit.SettingsRule(p)
	ui.Row().Style(style.Padding(8, 0), style.Gap(6)).Children(func() {
		kit.SettingsTextField("claude-settings-instance-new-name", name, tx.ClaudeAccountProfileNamePlaceholder(), tx.ClaudeAccountProfileNamePlaceholder(), 180).OnSubmit(create)
		kit.SettingsTextField("claude-settings-instance-new-dir", dir, tx.ClaudeAccountProfileDirPlaceholder(), tx.ClaudeAccountProfileDirPlaceholder(), 0).
			OnSubmit(create).Style(style.Grow(1), style.MinWidth(160))
		kit.SettingsPrimaryButton("claude-settings-instance-create", p, tx.ClaudeAccountProfileCreateAction()).
			Disabled(func() bool { return s.stopped() || empty() }).OnClick(create)
		kit.SettingsButton("claude-settings-instance-cancel", p, tx.ClaudeAccountProfileCancelAction()).OnClick(func() { s.form().AddingInstance = false })
	})
}

// statusRow says which account Claude works with, and signs in and out.
func (s claudePage) statusRow() {
	p, tx := s.p, s.tx
	kit.SettingsRow(p, tx.ClaudeAccountStatusTitle(), func() string {
		st, loaded := s.ClaudeStatusForServer(s.target)
		return claudeAccountStatusSummary(tx, st, loaded)
	}, func() {
		ui.Row().Style(style.Gap(6)).Children(func() {
			signedIn := func() bool { return s.status().AuthStatus == agentproto.ClaudeAuthStatusAuthenticated }
			live.Show(func() bool { return s.status().Installed && !signedIn() }, func() {
				kit.SettingsPrimaryButton("claude-settings-signin", p, tx.ClaudeBannerSignInAction()).Disabled(s.stopped).
					OnClick(func() { s.run("provider.auth.login", 20*time.Second) })
			})
			live.Show(func() bool { return s.status().Installed || s.claudeQueryError(s.target) != "" }, func() {
				kit.SettingsButton("claude-settings-refresh", p, tx.ClaudeAccountRefreshAction()).Disabled(s.stopped).OnClick(func() {
					if s.claudeQueryError(s.target) != "" {
						s.RefreshClaudeStatusForServerAsync(s.target, true)
						return
					}
					s.run("provider.refresh", 25*time.Second, "refresh_models", true)
				})
			})
			live.Show(func() bool {
				st := s.status()
				return st.Installed && signedIn() && st.CustomEndpoint == "" && (st.APIProvider == "" || st.APIProvider == "firstParty")
			}, func() {
				kit.SettingsButton("claude-settings-signout", p, tx.ClaudeAccountSignOutAction()).Style(style.TextColor(p.Danger)).Disabled(s.stopped).
					OnClick(func() { s.run("provider.auth.logout", 20*time.Second) })
			})
		})
	})
}

// advice is what Claude asks to be updated for.
func (s claudePage) advice() string {
	st := s.status()
	if msg := strings.TrimSpace(st.VersionUpgradeMessage); msg != "" {
		return msg
	}
	var names []string
	for _, model := range st.UpdateRequiredModels {
		if name := kit.FirstNonEmptyString(strings.TrimSpace(model.Name), model.Slug); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return s.tx.ClaudeAccountUpdateRequiredFmt(strings.Join(names, ", "))
}

func (s *page) claudeAccountAdvancedSection(p kit.Palette, card style.Color) {
	s.claudePage(p).advanced(card)
}

// save keeps the form's advanced options on the device.
func (s claudePage) save() {
	form, next := s.form(), s.status().Config
	next.ConfigDir = strings.TrimSpace(form.ConfigDir)
	next.IdleCompactionMode = strings.TrimSpace(form.IdleCompactMode)
	next.LaunchArgs = strings.TrimSpace(form.LaunchArgs)
	next.CustomModels = parseClaudeCustomModelsText(form.CustomModels)
	next.Env = parseClaudeEnvText(form.EnvText)
	next.AutoCompactWindow = 0
	if window := strings.TrimSpace(form.AutoCompactStr); window != "" {
		n, err := strconv.ParseInt(window, 10, 64)
		if err != nil || n <= 0 {
			form.FeedbackErr = s.tx.ClaudeAccountAutoCompactTitle() + ": " + window
			s.host.QueueToast("error", form.FeedbackErr, "")
			return
		}
		next.AutoCompactWindow = n
	}
	s.run("provider.configure", 25*time.Second, "config", next)
}

func (s claudePage) advanced(card style.Color) {
	p, tx := s.p, s.tx
	text := func(key, title, detail, placeholder string, of func(f *agentchat.ClaudeSettingsFormState) *string) {
		kit.SettingsRow(p, title, detail, func() {
			kit.SettingsTextField(key, s.field(of), title, placeholder, 220).OnSubmit(s.save)
		})
		kit.SettingsRule(p)
	}
	kit.SettingsHeading(p, tx.SettingsAdvancedOptions())
	kit.SettingsCard(card, func() {
		text("claude-settings-config-dir", tx.ClaudeAccountConfigDirTitle(), tx.ClaudeAccountConfigDirDesc(), tx.ClaudeAccountConfigDirPlaceholder(),
			func(f *agentchat.ClaudeSettingsFormState) *string { return &f.ConfigDir })
		kit.SettingsRow(p, tx.ClaudeAccountIdleCompactTitle(), tx.ClaudeAccountIdleCompactDesc(), func() {
			kit.SettingsSelect(s.field(func(f *agentchat.ClaudeSettingsFormState) *string { return &f.IdleCompactMode }), live.Just([]kit.SelectOption{
				{Value: agentproto.ClaudeIdleCompactionReturn, Label: tx.ClaudeAccountIdleCompactReturn()},
				{Value: agentproto.ClaudeIdleCompactionBeforeExpiry, Label: tx.ClaudeAccountIdleCompactBeforeExpiry()},
				{Value: agentproto.ClaudeIdleCompactionAfterIdle, Label: tx.ClaudeAccountIdleCompactAfterIdle()},
				{Value: agentproto.ClaudeIdleCompactionNever, Label: tx.ClaudeAccountIdleCompactNever()},
			})).Key("claude-settings-idle-compact").Style(style.Width(220)).Label(tx.ClaudeAccountIdleCompactTitle()).Disabled(s.stopped).OnChange(s.save)
		})
		kit.SettingsRule(p)
		text("claude-settings-auto-compact", tx.ClaudeAccountAutoCompactTitle(), tx.ClaudeAccountAutoCompactDesc(), tx.ClaudeAccountAutoCompactPlaceholder(),
			func(f *agentchat.ClaudeSettingsFormState) *string { return &f.AutoCompactStr })
		text("claude-settings-launch-args", tx.ClaudeAccountLaunchArgsTitle(), tx.ClaudeAccountLaunchArgsDesc(), tx.ClaudeAccountLaunchArgsPlaceholder(),
			func(f *agentchat.ClaudeSettingsFormState) *string { return &f.LaunchArgs })
		text("claude-settings-custom-models", tx.ClaudeAccountCustomModelsTitle(), tx.ClaudeAccountCustomModelsDesc(), tx.ClaudeAccountCustomModelsPlaceholder(),
			func(f *agentchat.ClaudeSettingsFormState) *string { return &f.CustomModels })
		text("claude-settings-env", tx.ClaudeAccountEnvTitle(), tx.ClaudeAccountEnvDesc(), tx.ClaudeAccountEnvPlaceholder(),
			func(f *agentchat.ClaudeSettingsFormState) *string { return &f.EnvText })
		saveRow(p, func() (string, style.Color) {
			if err := s.form().FeedbackErr; err != "" {
				return err, p.Danger
			}
			return s.form().FeedbackMsg, p.Success
		}, func() {
			kit.SettingsPrimaryButton("claude-settings-advanced-save", p, tx.ClaudeAccountSaveAction()).Disabled(s.stopped).OnClick(s.save)
		})
		s.renderAgentRuntimeRestartRow(p, agentproto.EngineClaude)
	})
}
