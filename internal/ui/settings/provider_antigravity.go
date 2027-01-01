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

// agyPage is the part of Antigravity's page about its account.
type agyPage struct {
	*page
	p       kit.Palette
	tx      locales.Messages
	stopped func() bool // nothing can be changed at the moment
}

func (s *page) agyPage(p kit.Palette) agyPage {
	return agyPage{page: s, p: p, tx: s.host.Tx(), stopped: live.Of(func() bool {
		return s.agyFormForServer(s.target).Busy || s.host.AntigravityLoadingForServer(s.target) || !s.host.HasControlBackendFor(s.target)
	})}
}

func (s agyPage) status() agentproto.AntigravityStatus {
	st, _ := s.host.AntigravityStatusForServer(s.target)
	return st
}

func (s agyPage) form() *agentchat.AntigravitySettingsFormState { return s.agyFormForServer(s.target) }

// field is where the form keeps one of its texts.
func (s agyPage) field(of func(form *agentchat.AntigravitySettingsFormState) *string) *ui.Signal[string] {
	return live.Field(func() *string { return of(s.form()) })
}

// run asks the device to do something with Antigravity, more being pairs of a
// name and a value that go along.
func (s agyPage) run(method string, timeout time.Duration, more ...any) {
	params := map[string]any{"driver": agentproto.EngineAntigravity}
	for i := 0; i+1 < len(more); i += 2 {
		params[more[i].(string)] = more[i+1]
	}
	s.RunAntigravityAuthRPCForServer(s.target, method, params, timeout)
}

// save keeps the way to sign in on the device, and what key says of the API key.
func (s agyPage) save(key func(next *agentproto.AntigravityAuthConfig)) {
	form := s.form()
	next := agentproto.AntigravityAuthConfig{
		Method: form.AuthMethod, GCPProject: strings.TrimSpace(form.GCPProject), GCPLocation: strings.TrimSpace(form.GCPLocation),
		AutoCompactWindow: s.status().AuthConfig.AutoCompactWindow,
	}
	if key != nil {
		key(&next)
	}
	s.run("provider.auth.configure", 10*time.Second, "config", next)
}

// follow fills the form with what the device keeps, asks the device when it has
// not told yet, and opens the page to sign in on once.
func (s agyPage) follow() {
	form, st := s.form(), s.status()
	if !form.Inited || form.LastSynced != st.AuthConfig {
		form.Inited, form.LastSynced = true, st.AuthConfig
		form.AuthMethod = agentproto.NormalizeAntigravityAuthMethod(st.AuthConfig.Method)
		form.GCPProject, form.GCPLocation = st.AuthConfig.GCPProject, st.AuthConfig.GCPLocation
		form.AutoCompactStr = antigravityAutoCompactInputFromSaved(st.AuthConfig.AutoCompactWindow)
	}
	if form.AuthMethod == "" {
		form.AuthMethod = agentproto.AntigravityAuthOAuthPersonal
	}
	if _, loaded := s.host.AntigravityStatusForServer(s.target); !loaded && s.host.HasControlBackendFor(s.target) && !s.host.AntigravityLoadingForServer(s.target) {
		s.host.RefreshAntigravityStatusForServerAsync(s.target)
	}
	rt, url := s.host.ProviderRuntime(), s.authURL()
	if antigravitySigningIn(st) && url != "" && rt.RuntimeReady && rt.ProviderStat != nil && rt.ProviderStat.AntigravityAutoOpened != url {
		rt.ProviderStat.AntigravityAutoOpened = url
		s.host.OpenInternalBrowserURL(s.target, url)
	}
}

func (s agyPage) authURL() string { return strings.TrimSpace(s.status().AuthState.AuthorizationURL) }

// byKey reports whether the way to sign in that is chosen takes an API key, and
// byCloud whether it takes a cloud project.
func (s agyPage) byKey() bool {
	method := s.form().AuthMethod
	return method == agentproto.AntigravityAuthGeminiAPIKey || method == agentproto.AntigravityAuthAgentPlatform
}

func (s agyPage) byCloud() bool {
	method := s.form().AuthMethod
	return method == agentproto.AntigravityAuthOAuthBusiness || method == agentproto.AntigravityAuthAgentPlatform
}

// credentials are the fields for the key and the cloud project, where the way
// to sign in needs them or something is kept in them.
func (s agyPage) credentials() {
	p, tx := s.p, s.tx
	saved := func() agentproto.AntigravityAuthConfig { return s.status().AuthConfig }
	filled := func(texts ...string) bool { return strings.TrimSpace(strings.Join(texts, "")) != "" }
	located := live.Of(func() bool { return s.byCloud() || filled(saved().GCPLocation, s.form().GCPLocation) })
	line := func(title, detail string, controls func()) {
		kit.SettingsRule(p)
		kit.SettingsRow(p, title, detail, func() { ui.Row().Style(style.Gap(6)).Children(controls) })
	}

	live.Show(func() bool { return s.byKey() || saved().HasAPIKey || filled(s.form().APIKeyDraft) }, func() {
		line(tx.AgyAccountApiKeyTitle(), tx.AgyAccountApiKeyDesc(), func() {
			draft := s.field(func(f *agentchat.AntigravitySettingsFormState) *string { return &f.APIKeyDraft })
			kit.SettingsTextField("agy-account-api-key", draft, tx.AgyAccountApiKeyTitle(), "", 200).Password(true).Placeholder(live.Of(func() string {
				if saved().HasAPIKey {
					return tx.AgyAccountApiKeySavedPlaceholder()
				}
				return tx.AgyAccountApiKeyPlaceholder()
			}))
			kit.SettingsPrimaryButton("agy-account-save-key", p, tx.AgyAccountSaveAction()).
				Disabled(func() bool { return s.stopped() || strings.TrimSpace(draft.Get()) == "" }).
				OnClick(func() {
					s.save(func(next *agentproto.AntigravityAuthConfig) { next.APIKey = strings.TrimSpace(draft.Peek()) })
				})
			live.Show(func() bool { return saved().HasAPIKey }, func() {
				kit.SettingsButton("agy-account-clear-key", p, tx.AgyAccountClearKeyAction()).Disabled(s.stopped).OnClick(func() {
					s.form().APIKeyDraft = ""
					s.save(func(next *agentproto.AntigravityAuthConfig) { next.ClearAPIKey = true })
				})
			})
		})
	})
	live.Show(func() bool { return s.byCloud() || filled(saved().GCPProject, s.form().GCPProject) }, func() {
		line(tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectDesc(), func() {
			kit.SettingsTextField("agy-account-gcp-proj", s.field(func(f *agentchat.AntigravitySettingsFormState) *string { return &f.GCPProject }),
				tx.AgyAccountGcpProjectTitle(), tx.AgyAccountGcpProjectPlaceholder(), 180)
			ui.Show(func() bool { return !located() }, func() {
				kit.SettingsButton("agy-account-save-gcp", p, tx.AgyAccountSaveAction()).Disabled(s.stopped).OnClick(func() { s.save(nil) })
			})
		})
	})
	ui.Show(located, func() {
		line(tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationDesc(), func() {
			kit.SettingsTextField("agy-account-gcp-loc", s.field(func(f *agentchat.AntigravitySettingsFormState) *string { return &f.GCPLocation }),
				tx.AgyAccountGcpLocationTitle(), tx.AgyAccountGcpLocationPlaceholder(), 150)
			kit.SettingsButton("agy-account-save-loc", p, tx.AgyAccountSaveAction()).Disabled(s.stopped).OnClick(func() { s.save(nil) })
		})
	})
}

func antigravitySigningIn(st agentproto.AntigravityStatus) bool {
	phase := st.AuthState.Phase
	return phase == agentproto.AntigravityAuthPhaseStarting || phase == agentproto.AntigravityAuthPhaseWaiting || phase == agentproto.AntigravityAuthPhaseVerifying
}

// antigravityAccountSays sums up the account in a line, with the color of its dot.
func antigravityAccountSays(tx locales.Messages, p kit.Palette, st agentproto.AntigravityStatus) (string, style.Color) {
	switch {
	case st.AuthState.Phase == agentproto.AntigravityAuthPhaseStarting:
		return tx.AgyStatusStartingAuth(), p.Info
	case st.AuthState.Phase == agentproto.AntigravityAuthPhaseWaiting:
		return tx.AgyStatusWaitingAuth(), p.Info
	case st.AuthState.Phase == agentproto.AntigravityAuthPhaseVerifying:
		return tx.AgyStatusVerifyingAuth(), p.Info
	case st.Account.SignedIn:
		return tx.AgyAccountSignedInFmt(kit.FirstNonEmptyString(strings.TrimSpace(st.Account.AccountLabel), "Antigravity")), p.Success
	}
	return tx.AgyAccountSignedOut(), p.Muted.Alpha(0.55)
}

// statusRow says which account Antigravity works with, and signs in and out.
func (s agyPage) statusRow() {
	p, tx, still := s.p, s.tx, kit.MotionContextDisabled()
	text, dot := live.Two(func() (string, style.Color) { return antigravityAccountSays(tx, p, s.status()) })
	ui.Row().Key("agy-account-status-row").Style(style.Padding(10, 0), style.Gap(10)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(tx.AgyAccountStatusTitle()).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
			ui.Row().Style(style.Gap(6)).Children(func() {
				live.Show(func() bool { return antigravitySigningIn(s.status()) }, func() { kit.RenderPixelOrbitSpinner(11, kit.IsDark(), p, still) }, func() {
					ui.DynamicOn(dot, func(col style.Color) {
						kit.RenderPixelStateDot(8, col, col.Mix(style.Hex("#ffffff"), 0.28), false, still)
					})
				})
				ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Shrink(1))
			})
		})
		ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(s.statusActions)
	})
}

func (s agyPage) statusActions() {
	c, p, tx := ui.Current(), s.p, s.tx
	missing := live.Of(func() bool { return s.stopped() || !s.status().Installed })
	live.Show(func() bool { return antigravitySigningIn(s.status()) }, func() {
		live.Show(func() bool { return s.authURL() != "" }, func() {
			kit.SettingsPrimaryButton("agy-acct-open-url", p, tx.AgyBannerOpenLinkAction()).OnClick(func() { s.host.OpenInternalBrowserURL(s.target, s.authURL()) })
			kit.SettingsButton("agy-acct-copy-url", p, tx.AgyBannerCopyLinkAction()).OnClick(func() {
				c.WriteClipboard(s.authURL())
				s.host.QueueToast("success", tx.ServerCopied(), "")
			})
		})
		kit.SettingsButton("agy-acct-cancel-login", p, tx.CodexBinCancelAction()).OnClick(func() { s.run("provider.auth.cancel", 10*time.Second) })
	}, func() {
		live.Show(func() bool { return s.status().Account.SignedIn }, func() {
			kit.SettingsButton("agy-acct-refresh-models", p, tx.AgyAccountRefreshModelsAction()).Disabled(missing).
				OnClick(func() { s.run("provider.refresh", 30*time.Second, "refresh_models", true) })
			kit.SettingsButton("agy-acct-signout", p, tx.AgyAccountSignOutAction()).Disabled(s.stopped).OnClick(func() { s.run("provider.auth.logout", 10*time.Second) })
		}, func() {
			kit.SettingsPrimaryButton("agy-acct-signin", p, func() string {
				if s.byKey() {
					return tx.AgyAccountVerifyAction()
				}
				return tx.AgyAccountSignInAction()
			}).Disabled(missing).OnClick(func() { s.run("provider.auth.login", 20*time.Second) })
		})
	})
}

func (s *page) antigravityAccountSettingsSection(p kit.Palette, card style.Color) {
	s.agyPage(p).account(card)
}

func (s agyPage) account(card style.Color) {
	p, tx := s.p, s.tx
	live.Sync(s.follow)
	kit.SettingsHeading(p, tx.AgyAccountHeading())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.AgyAccountMethodTitle(), tx.AgyAccountMethodDesc(), func() {
			kit.SettingsSelect(s.field(func(f *agentchat.AntigravitySettingsFormState) *string { return &f.AuthMethod }), live.Just([]kit.SelectOption{
				{Value: agentproto.AntigravityAuthOAuthPersonal, Label: tx.AgyAccountMethodPersonal()},
				{Value: agentproto.AntigravityAuthOAuthBusiness, Label: tx.AgyAccountMethodBusiness()},
				{Value: agentproto.AntigravityAuthGeminiAPIKey, Label: tx.AgyAccountMethodApiKey()},
				{Value: agentproto.AntigravityAuthAgentPlatform, Label: tx.AgyAccountMethodVertex()},
			})).Key("agy-account-method").Style(style.MinWidth(210)).Label(tx.AgyAccountMethodTitle()).Disabled(s.stopped).OnChange(func() { s.save(nil) })
		})
		s.credentials()
		kit.SettingsRule(p)
		s.statusRow()

		live.Show(func() bool { return s.status().AuthState.Phase == agentproto.AntigravityAuthPhaseWaiting }, func() {
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.AgyAccountCallbackTitle(), tx.AgyAccountCallbackDesc(), func() {
				ui.Row().Style(style.Gap(6)).Children(func() {
					url := s.field(func(f *agentchat.AntigravitySettingsFormState) *string { return &f.CallbackURL })
					submit := func() {
						if back := strings.TrimSpace(url.Peek()); back != "" {
							s.run("provider.auth.callback", 15*time.Second, "callback_url", back)
						}
					}
					kit.SettingsTextField("agy-acct-callback-url", url, tx.AgyAccountCallbackTitle(), tx.AgyBannerCallbackPlaceholder(), 220).OnSubmit(submit)
					kit.SettingsPrimaryButton("agy-acct-submit-cb", p, tx.AgyBannerSubmitCallbackAction()).
						Disabled(live.Of(func() bool {
							return s.form().Busy || s.host.AntigravityLoadingForServer(s.target) || strings.TrimSpace(s.form().CallbackURL) == ""
						})).OnClick(submit)
				})
			})
		})

		problem := func() string {
			form, st := s.form(), s.status()
			if form.FeedbackErr == "" && st.AuthState.Phase != agentproto.AntigravityAuthPhaseFailed && st.Error == "" {
				return ""
			}
			for _, text := range []string{form.FeedbackErr, st.AuthState.Message, st.Error} {
				if strings.TrimSpace(text) != "" {
					return pathfmt.ShortenHomeInText(text)
				}
			}
			return ""
		}
		live.Show(func() bool { return problem() != "" }, func() {
			ui.Text(live.Of(problem)).Key("agy-account-err").Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.MarginBottom(8)).Selectable()
		})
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

func (s *page) antigravityAccountAdvancedSection(p kit.Palette, card style.Color) {
	s.agyPage(p).advanced(card)
}

func (s agyPage) advanced(card style.Color) {
	p, tx := s.p, s.tx
	save := func() {
		next, bad := antigravityAutoCompactConfigFromDraft(s.status().AuthConfig, s.form().AutoCompactStr)
		if bad != "" {
			s.form().FeedbackErr = tx.AgyAccountAutoCompactTitle() + ": " + bad
			s.host.QueueToast("error", s.form().FeedbackErr, "")
			return
		}
		s.run("provider.auth.configure", 10*time.Second, "config", next)
	}
	kit.SettingsHeading(p, tx.SettingsAdvancedOptions())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.AgyAccountAutoCompactTitle(), tx.AgyAccountAutoCompactDesc(), func() {
			kit.SettingsTextField("agy-settings-auto-compact", s.field(func(f *agentchat.AntigravitySettingsFormState) *string { return &f.AutoCompactStr }),
				tx.AgyAccountAutoCompactTitle(), tx.AgyAccountAutoCompactPlaceholder(), 220).OnSubmit(save)
		})
		kit.SettingsRule(p)
		saveRow(p, func() (string, style.Color) {
			switch st := s.status(); {
			case st.AutoCompactPending:
				return tx.AgyAccountAutoCompactPending(), p.Muted
			case st.AuthConfig.AutoCompactWindow > 0:
				return tx.AgyAccountAutoCompactAppliedFmt(strconv.FormatInt(st.AuthConfig.AutoCompactWindow, 10)), p.Success
			}
			return "", p.Muted
		}, func() {
			kit.SettingsPrimaryButton("agy-settings-advanced-save", p, tx.AgyAccountSaveAction()).Disabled(s.stopped).OnClick(save)
		})
		s.renderAgentRuntimeRestartRow(p, agentproto.EngineAntigravity)
	})
}
