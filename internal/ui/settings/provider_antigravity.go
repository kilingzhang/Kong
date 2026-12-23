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

type antigravityAuthFieldsProps struct {
	st                agentproto.AntigravityStatus
	form              *agentchat.AntigravitySettingsFormState
	needsKey          bool
	needsGCP          bool
	needsLoc          bool
	busy              bool
	hasControlBackend bool
	runTargetAgy      func(string, any, time.Duration, bool)
}

func renderAntigravityAuthCredentialFields(
	c *ui.Context, p kit.Palette, tx locales.Messages, props antigravityAuthFieldsProps,
) {
	st, form := props.st, props.form
	needsKey, needsGCP, needsLoc := props.needsKey, props.needsGCP, props.needsLoc
	busy, hasControlBackend, runTargetAgy := props.busy, props.hasControlBackend, props.runTargetAgy
	configureAuth := func(next agentproto.AntigravityAuthConfig) {
		next.AutoCompactWindow = st.AuthConfig.AutoCompactWindow
		runTargetAgy("provider.auth.configure", map[string]any{
			"driver": agentproto.EngineAntigravity,
			"config": next,
		}, 10*time.Second, true)
	}
	showKey := needsKey || st.AuthConfig.HasAPIKey || strings.TrimSpace(form.APIKeyDraft) != ""
	showGCP := needsGCP || strings.TrimSpace(st.AuthConfig.GCPProject) != "" || strings.TrimSpace(form.GCPProject) != ""
	showLoc := needsLoc || strings.TrimSpace(st.AuthConfig.GCPLocation) != "" || strings.TrimSpace(form.GCPLocation) != ""

	if showKey {
		kit.SettingsRule(c, p)
		placeholder := tx.AgyAccountApiKeyPlaceholder()
		if st.AuthConfig.HasAPIKey {
			placeholder = tx.AgyAccountApiKeySavedPlaceholder()
		}
		kit.SettingsRow(c, p, tx.AgyAccountApiKeyTitle(), tx.AgyAccountApiKeyDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "agy-account-api-key", &form.APIKeyDraft, tx.AgyAccountApiKeyTitle(), placeholder, 200).Password()
				saveKeyBtn := kit.SettingsPrimaryButton(c, "agy-account-save-key", p, tx.AgyAccountSaveAction()).
					Disabled(busy || !hasControlBackend || strings.TrimSpace(form.APIKeyDraft) == "")
				saveKeyBtn.OnClick(func() {
					key := strings.TrimSpace(form.APIKeyDraft)
					configureAuth(agentproto.AntigravityAuthConfig{
						Method:      form.AuthMethod,
						APIKey:      key,
						GCPProject:  form.GCPProject,
						GCPLocation: form.GCPLocation,
					})
				})
				if st.AuthConfig.HasAPIKey {
					clearBtn := kit.SettingsButton(c, "agy-account-clear-key", p, tx.AgyAccountClearKeyAction()).
						Disabled(busy || !hasControlBackend)
					clearBtn.OnClick(func() {
						form.APIKeyDraft = ""
						configureAuth(agentproto.AntigravityAuthConfig{
							Method:      form.AuthMethod,
							ClearAPIKey: true,
							GCPProject:  form.GCPProject,
							GCPLocation: form.GCPLocation,
						})
					})
				}
			})
		})
	}

	if showGCP {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "agy-account-gcp-proj", &form.GCPProject, tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectPlaceholder(), 180)
				if !showLoc {
					saveGCP := kit.SettingsButton(c, "agy-account-save-gcp", p, tx.AgyAccountSaveAction()).
						Disabled(busy || !hasControlBackend)
					saveGCP.OnClick(func() {
						configureAuth(agentproto.AntigravityAuthConfig{
							Method:      form.AuthMethod,
							GCPProject:  strings.TrimSpace(form.GCPProject),
							GCPLocation: strings.TrimSpace(form.GCPLocation),
						})
					})
				}
			})
		})
	}

	if showLoc {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.SettingsTextField(c, "agy-account-gcp-loc", &form.GCPLocation, tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationPlaceholder(), 150)
				saveLoc := kit.SettingsButton(c, "agy-account-save-loc", p, tx.AgyAccountSaveAction()).
					Disabled(busy || !hasControlBackend)
				saveLoc.OnClick(func() {
					configureAuth(agentproto.AntigravityAuthConfig{
						Method:      form.AuthMethod,
						GCPProject:  strings.TrimSpace(form.GCPProject),
						GCPLocation: strings.TrimSpace(form.GCPLocation),
					})
				})
			})
		})
	}
}

type antigravityAccountActionProps struct {
	st                agentproto.AntigravityStatus
	authURL           string
	waiting           bool
	needsKey          bool
	busy              bool
	hasControlBackend bool
	openAuthURL       func(string)
	runTargetAgy      func(method string, payload any, timeout time.Duration, invalidate bool)
	onCopied          func()
}

func antigravityAccountStatusDisplay(tx locales.Messages, p kit.Palette, st agentproto.AntigravityStatus) (string, ui.Color, bool) {
	phase := st.AuthState.Phase
	waiting := phase == agentproto.AntigravityAuthPhaseStarting || phase == agentproto.AntigravityAuthPhaseWaiting || phase == agentproto.AntigravityAuthPhaseVerifying
	switch {
	case waiting:
		statusText := tx.AgyStatusWaitingAuth()
		switch phase {
		case agentproto.AntigravityAuthPhaseStarting:
			statusText = tx.AgyStatusStartingAuth()
		case agentproto.AntigravityAuthPhaseVerifying:
			statusText = tx.AgyStatusVerifyingAuth()
		}
		return statusText, p.Info, true
	case st.Account.SignedIn:
		lbl := strings.TrimSpace(st.Account.AccountLabel)
		if lbl == "" {
			lbl = "Antigravity"
		}
		return tx.AgyAccountSignedInFmt(lbl), p.Success, false
	default:
		return tx.AgyAccountSignedOut(), p.Muted.Alpha(0.55), false
	}
}

func renderAntigravityAccountStatusActions(c *ui.Context, p kit.Palette, tx locales.Messages, props antigravityAccountActionProps) {
	services := c.Services()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		if props.waiting {
			if props.authURL != "" {
				kit.SettingsPrimaryButton(c, "agy-acct-open-url", p, tx.AgyBannerOpenLinkAction()).
					OnClick(func() {
						if props.openAuthURL != nil {
							props.openAuthURL(props.authURL)
						}
					})
				kit.SettingsButton(c, "agy-acct-copy-url", p, tx.AgyBannerCopyLinkAction()).
					OnClick(func() {
						services.WriteClipboard(props.authURL)
						if props.onCopied != nil {
							props.onCopied()
						}
					})
			}
			kit.SettingsButton(c, "agy-acct-cancel-login", p, tx.CodexBinCancelAction()).
				OnClick(func() {
					props.runTargetAgy("provider.auth.cancel", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second, false)
				})
			return
		}

		if props.st.Account.SignedIn {
			kit.SettingsButton(c, "agy-acct-refresh-models", p, tx.AgyAccountRefreshModelsAction()).
				Disabled(props.busy || !props.hasControlBackend || !props.st.Installed).
				OnClick(func() {
					props.runTargetAgy("provider.refresh", map[string]any{"driver": agentproto.EngineAntigravity, "refresh_models": true}, 30*time.Second, true)
				})
			kit.SettingsButton(c, "agy-acct-signout", p, tx.AgyAccountSignOutAction()).
				Disabled(props.busy || !props.hasControlBackend).
				OnClick(func() {
					props.runTargetAgy("provider.auth.logout", map[string]any{"driver": agentproto.EngineAntigravity}, 10*time.Second, false)
				})
			return
		}

		signInLbl := tx.AgyAccountSignInAction()
		if props.needsKey {
			signInLbl = tx.AgyAccountVerifyAction()
		}
		kit.SettingsPrimaryButton(c, "agy-acct-signin", p, signInLbl).
			Disabled(props.busy || !props.hasControlBackend || !props.st.Installed).
			OnClick(func() {
				props.runTargetAgy("provider.auth.login", map[string]any{"driver": agentproto.EngineAntigravity}, 20*time.Second, false)
			})
	})
}

func (s *Controller) antigravityAccountSettingsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	disableMotion := s.host.MotionDisabled(c)
	previewSID := s.SettingsPreviewServerID()
	st, loaded := s.host.AntigravityStatusForServer(previewSID)
	form := s.agyFormForServer(previewSID)
	runTargetAgy := func(method string, payload any, timeout time.Duration, _ bool) {
		s.RunAntigravityAuthRPCForServer(previewSID, method, payload, timeout)
	}

	if !form.Inited || form.LastSynced != st.AuthConfig {
		form.Inited = true
		form.LastSynced = st.AuthConfig
		form.AuthMethod = agentproto.NormalizeAntigravityAuthMethod(st.AuthConfig.Method)
		form.GCPProject = st.AuthConfig.GCPProject
		form.GCPLocation = st.AuthConfig.GCPLocation
		form.AutoCompactStr = antigravityAutoCompactInputFromSaved(st.AuthConfig.AutoCompactWindow)
	}
	if form.AuthMethod == "" {
		form.AuthMethod = agentproto.AntigravityAuthOAuthPersonal
	}

	methodOpts := []kit.SelectOption{
		{Value: agentproto.AntigravityAuthOAuthPersonal, Label: tx.AgyAccountMethodPersonal()},
		{Value: agentproto.AntigravityAuthOAuthBusiness, Label: tx.AgyAccountMethodBusiness()},
		{Value: agentproto.AntigravityAuthGeminiAPIKey, Label: tx.AgyAccountMethodApiKey()},
		{Value: agentproto.AntigravityAuthAgentPlatform, Label: tx.AgyAccountMethodVertex()},
	}

	hasControlBackend := s.host.HasControlBackendFor(previewSID)
	agyLoading := s.host.AntigravityLoadingForServer(previewSID)
	if hasControlBackend && !loaded && !agyLoading {
		s.host.RefreshAntigravityStatusForServerAsync(previewSID)
	}
	busy := form.Busy || agyLoading

	kit.SettingsHeading(c, p, tx.AgyAccountHeading())
	kit.SettingsCard(c, card, func() {
		configureAuth := func(next agentproto.AntigravityAuthConfig) {
			next.AutoCompactWindow = st.AuthConfig.AutoCompactWindow
			runTargetAgy("provider.auth.configure", map[string]any{
				"driver": agentproto.EngineAntigravity,
				"config": next,
			}, 10*time.Second, true)
		}
		kit.SettingsRow(c, p, tx.AgyAccountMethodTitle(), tx.AgyAccountMethodDesc(), func() {
			sel := kit.SettingsSelect(c.Key("agy-account-method"), &form.AuthMethod, methodOpts).
				MinWidth(210).Label(tx.AgyAccountMethodTitle()).Disabled(busy || !hasControlBackend)
			sel.OnChange(func() {
				configureAuth(agentproto.AntigravityAuthConfig{
					Method:      form.AuthMethod,
					GCPProject:  form.GCPProject,
					GCPLocation: form.GCPLocation,
				})
			})
		})

		needsKey := form.AuthMethod == agentproto.AntigravityAuthGeminiAPIKey || form.AuthMethod == agentproto.AntigravityAuthAgentPlatform
		needsGCP := form.AuthMethod == agentproto.AntigravityAuthOAuthBusiness || form.AuthMethod == agentproto.AntigravityAuthAgentPlatform
		renderAntigravityAuthCredentialFields(c, p, tx, antigravityAuthFieldsProps{
			st:                st,
			form:              form,
			needsKey:          needsKey,
			needsGCP:          needsGCP,
			needsLoc:          needsGCP,
			busy:              busy,
			hasControlBackend: hasControlBackend,
			runTargetAgy:      runTargetAgy,
		})

		kit.SettingsRule(c, p)
		phase := st.AuthState.Phase
		statusText, dotColor, waiting := antigravityAccountStatusDisplay(tx, p, st)
		authURL := strings.TrimSpace(st.AuthState.AuthorizationURL)
		rt := s.host.ProviderRuntime()
		if waiting && authURL != "" && rt.RuntimeReady && rt.ProviderStat != nil && rt.ProviderStat.AntigravityAutoOpened != authURL {
			rt.ProviderStat.AntigravityAutoOpened = authURL
			s.host.OpenInternalBrowserURL(previewSID, authURL)
		}

		ui.Row(c.Key("agy-account-status-row")).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tx.AgyAccountStatusTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if waiting {
						kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, p, disableMotion)
					} else {
						kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
					}
					ui.Text(c, statusText).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(1)
				})
			})
			renderAntigravityAccountStatusActions(c, p, tx, antigravityAccountActionProps{
				st: st, authURL: authURL, waiting: waiting, needsKey: needsKey,
				busy: busy, hasControlBackend: hasControlBackend,
				openAuthURL:  func(u string) { s.host.OpenInternalBrowserURL(previewSID, u) },
				runTargetAgy: runTargetAgy,
				onCopied:     func() { s.host.QueueToast("success", tx.ServerCopied(), "") },
			})
		})

		if phase == agentproto.AntigravityAuthPhaseWaiting {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.AgyAccountCallbackTitle(), tx.AgyAccountCallbackDesc(), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					in := kit.SettingsTextField(c, "agy-acct-callback-url", &form.CallbackURL, tx.AgyAccountCallbackTitle(), tx.AgyBannerCallbackPlaceholder(), 220)
					submitCB := func() {
						cb := strings.TrimSpace(form.CallbackURL)
						if cb == "" {
							return
						}
						runTargetAgy("provider.auth.callback", map[string]any{"driver": agentproto.EngineAntigravity, "callback_url": cb}, 15*time.Second, false)
					}
					in.OnSubmit(submitCB)
					kit.SettingsPrimaryButton(c, "agy-acct-submit-cb", p, tx.AgyBannerSubmitCallbackAction()).
						Disabled(busy || strings.TrimSpace(form.CallbackURL) == "").
						OnClick(submitCB)
				})
			})
		}

		errText := firstNonEmptyUIString(form.FeedbackErr, st.AuthState.Message, st.Error)
		if errText != "" && (form.FeedbackErr != "" || st.AuthState.Phase == agentproto.AntigravityAuthPhaseFailed || st.Error != "") {
			ui.Column(c.Key("agy-account-err")).FillWidth().Padding(0, 0, 8, 0).Children(func() {
				ui.Text(c, pathfmt.ShortenHomeInText(errText)).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
			})
		}
	})
}

// antigravityAutoCompactInputFromSaved renders a saved window as text field input.
// Zero means "use agy default" and shows as an empty field.
func antigravityAutoCompactInputFromSaved(window int64) string {
	if window <= 0 {
		return ""
	}
	return strconv.FormatInt(window, 10)
}

// antigravityAutoCompactConfigFromDraft builds the next auth config from a saved
// config and the advanced section draft. The second return value is the rejected
// raw input when it is not a positive integer.
func antigravityAutoCompactConfigFromDraft(saved agentproto.AntigravityAuthConfig, rawWindow string) (agentproto.AntigravityAuthConfig, string) {
	next := saved
	if raw := strings.TrimSpace(rawWindow); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return next, raw
		}
		next.AutoCompactWindow = n
	} else {
		next.AutoCompactWindow = 0
	}
	return next, ""
}

func (s *Controller) antigravityAccountAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	previewSID := s.SettingsPreviewServerID()
	st, _ := s.host.AntigravityStatusForServer(previewSID)
	form := s.agyFormForServer(previewSID)
	runTargetAgy := func(method string, payload any, timeout time.Duration, _ bool) {
		s.RunAntigravityAuthRPCForServer(previewSID, method, payload, timeout)
	}
	hasControlBackend := s.host.HasControlBackendFor(previewSID)
	busy := form.Busy || s.host.AntigravityLoadingForServer(previewSID)

	saveCfg := func() {
		next, badInput := antigravityAutoCompactConfigFromDraft(st.AuthConfig, form.AutoCompactStr)
		if badInput != "" {
			form.FeedbackErr = tx.AgyAccountAutoCompactTitle() + ": " + badInput
			s.host.QueueToast("error", form.FeedbackErr, "")
			s.host.InvalidateAllWindows()
			return
		}
		runTargetAgy("provider.auth.configure", map[string]any{
			"driver": agentproto.EngineAntigravity,
			"config": next,
		}, 10*time.Second, true)
	}

	kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.AgyAccountAutoCompactTitle(), tx.AgyAccountAutoCompactDesc(), func() {
			kit.SettingsTextField(c, "agy-settings-auto-compact", &form.AutoCompactStr,
				tx.AgyAccountAutoCompactTitle(), tx.AgyAccountAutoCompactPlaceholder(), 220).
				OnSubmit(saveCfg)
		})

		kit.SettingsRule(c, p)
		ui.Row(c).FillWidth().Padding(9, 0).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			if st.AutoCompactPending {
				ui.Text(c, tx.AgyAccountAutoCompactPending()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			} else if st.AuthConfig.AutoCompactWindow > 0 {
				ui.Text(c, tx.AgyAccountAutoCompactAppliedFmt(strconv.FormatInt(st.AuthConfig.AutoCompactWindow, 10))).FontSize(kit.FontLabel).TextColor(p.Success).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
			kit.SettingsPrimaryButton(c, "agy-settings-advanced-save", p, tx.AgyAccountSaveAction()).
				Disabled(busy || !hasControlBackend).
				OnClick(saveCfg)
		})
		s.renderAgentRuntimeRestartRow(c, p, agentproto.EngineAntigravity)
	})
}

func firstNonEmptyUIString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
