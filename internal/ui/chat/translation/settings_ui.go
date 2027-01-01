package translation

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// EngineDisplayLabel returns the human-readable engine label for translation UI.
func EngineDisplayLabel(engine string) string {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineClaude:
		return "Claude"
	case agentproto.EngineCodex:
		return "Codex"
	case agentproto.EngineAntigravity:
		return "Antigravity"
	case agentproto.EngineOpenCode:
		return "OpenCode"
	case agentproto.EnginePi:
		return "Pi"
	case agentproto.EngineGrok:
		return "Grok"
	case agentproto.EngineKimi:
		return "Kimi"
	case agentproto.EngineCursor:
		return "Cursor"
	default:
		return engine
	}
}

// ReadingModeLabel returns the localized label for mode.
func ReadingModeLabel(tx locales.Messages, mode string) string {
	switch mode {
	case prefs.TranslationModeChinese:
		return tx.ExtTransModeChinese()
	case prefs.TranslationModeEnglish:
		return tx.ExtTransModeEnglish()
	default:
		return tx.ExtTransModeBilingual()
	}
}

// RenderSummaryRow renders a single compact row for Phrase Translate in Tools.
func (c *Controller) RenderSummaryRow(p kit.Palette) {
	v := c.settingsView(p)
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(kit.Metrics(false).SettingsRowHeight), s.Padding(9, 0), s.Gap(16)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(v.tx.ExtTransName()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true))
			ui.Text(v.tx.ExtTransSummary()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.MaxLines(2))
		})
		ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
			v.enableSwitch("tools-translation-enable", func(now settingsState) bool { return now.target == localServerID })
			kit.SettingsButton("tools-translation-configure", p, v.tx.ToolsConfigureAction()).OnClick(func() { c.host.NavigateSubpage("translation") })
		})
	})
}

// settingsState is what the settings show of the device they are for.
type settingsState struct {
	target   string
	prefs    prefs.TranslationPluginPreferences
	node     kongproto.NodeConfig
	resolved kongproto.ResolvedTranslationBackend
	online   bool
	hasKey   bool
	keyErr   string
	auto     string // the model found by itself
	probe    TestProbeState
}

func (c *Controller) settingsNow() settingsState {
	target := c.host.EffectiveSettingsTarget()
	nc, _ := c.host.NodeConfigFor(target)
	st := settingsState{target: target, prefs: c.PrefsForServer(target), node: nc, resolved: kongproto.ResolveTranslationBackend(nc), online: c.host.HasControlBackendFor(target)}
	c.Mu.Lock()
	defer c.Mu.Unlock()
	st.hasKey, st.keyErr = c.HasAPIKey || nc.Translation.HasAPIKey, c.APIKeyErr
	st.auto, st.probe = c.AutoResolvedModel, c.TestProbe
	return st
}

// ready reports whether the device can translate.
func (st settingsState) ready() bool {
	r := st.resolved
	if strings.TrimSpace(r.BaseURL) == "" || r.MissingProvider {
		return false
	}
	if r.UsingProvider {
		return r.Enabled && (st.probe.TestOK || r.HasAPIKey)
	}
	return st.probe.TestOK || st.hasKey
}

// settingsView draws the settings.
type settingsView struct {
	ctrl *Controller
	p    kit.Palette
	tx   locales.Messages
	now  func() settingsState
}

func (c *Controller) settingsView(p kit.Palette) settingsView {
	live.Sync(func() { c.EnsureSettingsDrafts(c.host.EffectiveSettingsTarget()) })
	return settingsView{ctrl: c, p: p, tx: c.host.Tx(), now: live.Memo(c.settingsNow)}
}

// RenderSettingsMainCard renders the primary connection & model controls for Phrase Translate.
func (c *Controller) RenderSettingsMainCard(p kit.Palette) {
	v := c.settingsView(p)
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text(v.tx.ExtTransName()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
				v.detail(v.tx.ExtTransSummary())
			})
			v.enableSwitch("translation-main-enable", func(now settingsState) bool { return now.online })
		})
		ui.Show(func() bool { return v.now().prefs.Enabled }, func() {
			hairline(kit.Theme().Text.Alpha(.08))
			v.backend()
			v.test()
		})
	})
}

// enableSwitch turns the translation of the device on and off. It looks for
// models as it is turned on where looks says so.
func (v settingsView) enableSwitch(key string, looks func(settingsState) bool) {
	kit.SettingsSwitch(live.Via(func() bool { return v.now().prefs.Enabled }, func(on bool) {
		now := v.now()
		v.ctrl.CommitPluginConfig(now.target, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.Enabled = on })
		if on && len(now.probe.Models) == 0 && v.ctrl.host.RuntimeReady() && looks(now) {
			v.ctrl.RefreshModelsAsync()
		}
	})).Key(key).Label(v.tx.ExtTransName())
}

func (v settingsView) detail(text string) {
	ui.Text(text).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Muted))
}

// problem says what went wrong, nothing for "".
func (v settingsView) problem(text func() string) {
	ui.Show(func() bool { return text() != "" }, func() {
		ui.Text(text).Selectable().Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Danger))
	})
}

// settingsLine is a line of the settings: what it is about, and its controls.
type settingsLine struct {
	title, about string
	// badge stands behind the title, if given.
	badge func()
	// wraps is how narrow the words may get before the controls go below them,
	// 0 to keep them beside.
	wraps float32
}

func (v settingsView) line(l settingsLine, controls func()) {
	row := ui.Row().Style(s.Width(s.Fill), s.MinHeight(34), s.Gap(12), s.Justify(s.SpaceBetween), s.Wrap(l.wraps > 0))
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(l.wraps), s.Gap(2)).Children(func() {
			title := func() {
				ui.Text(l.title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true))
			}
			if l.badge == nil {
				title()
			} else {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(6)).Children(func() {
					title()
					l.badge()
				})
			}
			v.detail(l.about)
		})
		controls()
	})
}

// controls are several controls of a line beside each other.
func controls(gap float32, content func()) {
	ui.Row().Style(s.Gap(gap), s.Wrap(true)).Children(content)
}

// badge is a short word on a tint of tone.
func badge(label string, tone s.Color, strength float32) {
	ui.Box().Style(s.Padding(1, 6), s.Radius(5), s.Background(tone.Alpha(strength)), s.NoShrink(true)).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
	})
}

// backend is where the device has its translations made.
func (v settingsView) backend() {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text(live.Of(func() string {
			return v.tx.ExtTransNodeBackendHeadingFmt(v.ctrl.host.SettingsTargetLabel(v.tx, v.now().target))
		})).
			Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(v.p.Text), s.Grow(1), s.MinWidth(0))
		ui.Show(func() bool { return v.now().ready() }, func() { badge(v.tx.ExtTransNodeReadyBadge(), v.p.Success, .14) })
	})
	v.provider()
	bound := func() bool { return v.now().resolved.UsingProvider }
	ui.Show(bound, v.boundProvider, v.address)
	v.model()
	ui.Show(func() bool { return !bound() }, v.apiKey)
	v.line(settingsLine{title: v.tx.ExtTransAllowMeshBorrowLabel(), about: v.tx.ExtTransAllowMeshBorrowDesc()}, func() {
		kit.SettingsSwitch(live.Via(func() bool { return v.now().node.Translation.AllowMeshBorrow }, func(on bool) {
			v.commit(func(nt *kongproto.NodeTranslationServiceConfig) { nt.AllowMeshBorrow = on })
		})).Key("ext-trans-allow-borrow-sw").Label(v.tx.ExtTransAllowMeshBorrowLabel())
	})
}

func (v settingsView) commit(change func(*kongproto.NodeTranslationServiceConfig)) {
	v.ctrl.CommitNodeConfig(v.now().target, change)
}

// forgetBackend drops what was found out about the backend used so far.
func (c *Controller) forgetBackend() {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	c.AutoResolvedBase, c.AutoResolvedModel = "", ""
	c.TestProbe.Models, c.TestProbe.ModelsErr = nil, ""
}

func (v settingsView) address() {
	v.line(settingsLine{title: v.tx.ExtTransBaseURLLabel(), about: v.tx.ExtTransBaseURLDesc(), wraps: 180}, func() {
		draft := live.Field(func() *string { return &v.ctrl.BaseURLDraft })
		kit.SettingsTextField("ext-trans-baseurl-in", draft, v.tx.ExtTransBaseURLLabel(), translate.DefaultBaseURL, 260).OnChange(func() {
			next := strings.TrimSpace(draft.Peek())
			if next == "" {
				next = translate.DefaultBaseURL
			}
			if next == v.now().node.Translation.BaseURL {
				return
			}
			v.ctrl.forgetBackend()
			v.commit(func(nt *kongproto.NodeTranslationServiceConfig) { nt.BaseURL, nt.Enabled = next, true })
		})
	})
}

// providers are the backends to choose from: one's own address, the device's
// default provider, or one of its providers.
func (v settingsView) providers() []kit.SelectOption {
	now := v.now()
	opts := []kit.SelectOption{{Value: kongproto.TranslationProviderCustom, Label: v.tx.ExtTransBackendCustomOption()}}
	if ai := now.node.AI; len(ai.Providers) > 0 {
		label := v.tx.ExtTransBackendDefaultNone()
		if def, ok := kongproto.ResolveAIProvider(ai, kongproto.TranslationProviderDefault); ok && strings.TrimSpace(def.Name) != "" {
			label = v.tx.ExtTransBackendDefaultFmt(def.Name)
		}
		opts = append(opts, kit.SelectOption{Value: kongproto.TranslationProviderDefault, Label: label})
		for _, prov := range ai.Providers {
			name := strings.TrimSpace(prov.Name)
			if name == "" {
				name = prov.ID
			}
			opts = append(opts, kit.SelectOption{Value: prov.ID, Label: name})
		}
	}
	if chosen := strings.TrimSpace(now.node.Translation.ProviderID); chosen != "" && chosen != kongproto.TranslationProviderDefault && now.resolved.MissingProvider {
		opts = append(opts, kit.SelectOption{Value: chosen, Label: chosen})
	}
	return opts
}

func (v settingsView) provider() {
	v.line(settingsLine{title: v.tx.ExtTransBackendSourceLabel(), about: v.tx.ExtTransBackendSourceDesc(), wraps: 180}, func() {
		controls(8, func() {
			kit.SettingsSelect(live.Via(func() string { return strings.TrimSpace(v.now().node.Translation.ProviderID) }, func(chosen string) {
				chosen = strings.TrimSpace(chosen)
				v.ctrl.forgetBackend()
				v.ctrl.Mu.Lock()
				v.ctrl.TestProbe.TestOK, v.ctrl.TestProbe.TestMsg = false, ""
				v.ctrl.Mu.Unlock()
				v.commit(func(nt *kongproto.NodeTranslationServiceConfig) { nt.ProviderID = chosen })
				if now := v.now(); now.prefs.Enabled && now.online && v.ctrl.host.RuntimeReady() {
					v.ctrl.RefreshModelsAsync()
				}
			}), v.providers).Key("ext-trans-provider-sel").Label(v.tx.ExtTransBackendSourceLabel())
			kit.SettingsButton("ext-trans-manage-providers", v.p, v.tx.ExtTransBackendManageAction()).
				OnClick(func() { v.ctrl.host.OpenDeviceSettingsSubpage(v.now().target, "agents", "agent_ai_providers") })
		})
	})
}

// boundProvider tells of the provider chosen what the user would otherwise
// enter here.
func (v settingsView) boundProvider() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		live.From(func() kongproto.ResolvedTranslationBackend { return v.now().resolved }, func(r kongproto.ResolvedTranslationBackend) {
			if r.BaseURL != "" {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Text(r.BaseURL).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Muted), s.SingleLine(true), s.MinWidth(0))
					if r.HasAPIKey {
						kit.SettingsTagBadge(v.p, v.tx.ExtTransAPIKeySaved())
					}
				})
			}
			switch {
			case r.MissingProvider:
				ui.Text(v.tx.ExtTransBackendMissingWarn()).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Danger))
			case !r.Enabled:
				ui.Text(v.tx.ExtTransBackendDisabledWarn()).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Warning))
			}
		})
	})
}

func (v settingsView) test() {
	busy := func() bool { return v.now().probe.TestBusy }
	ui.Row().Style(s.Width(s.Fill), s.PaddingTop(4), s.Gap(8), s.Wrap(true)).Children(func() {
		kit.SettingsButton("ext-trans-test-btn", v.p, func() string {
			if busy() {
				return v.tx.ExtTransTesting()
			}
			return v.tx.ExtTransTestConnection()
		}).Disabled(func() bool { return busy() || !v.now().online }).OnClick(v.ctrl.TestConnectionAsync)
		type result struct {
			said string
			good bool
		}
		live.From(func() result {
			if busy() {
				return result{}
			}
			return result{v.now().probe.TestMsg, v.now().probe.TestOK}
		}, func(r result) {
			switch {
			case r.said == "":
			case r.good:
				ui.Text(v.tx.ExtTransTestOKFmt(r.said)).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Accent), s.SingleLine(true))
			default:
				ui.Text(r.said).Selectable().Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Danger), s.MinWidth(0))
			}
		})
	})
}

// models are the models to choose from, with the one that is taken when the
// user chooses none first.
func (v settingsView) models() []kit.SelectOption {
	now := v.now()
	auto := v.tx.ExtTransModelAutoOption()
	if now.auto != "" {
		auto = v.tx.ExtTransModelAutoResolvedFmt(now.auto)
	}
	if now.resolved.UsingProvider {
		if prov, ok := kongproto.ResolveAIProvider(now.node.AI, now.node.Translation.ProviderID); ok && strings.TrimSpace(prov.DefaultModel) != "" {
			auto = v.tx.ExtTransModelFollowProviderFmt(strings.TrimSpace(prov.DefaultModel))
		}
	}
	opts := []kit.SelectOption{{Label: auto}}
	chosen := now.node.Translation.Model
	listed := chosen == ""
	for _, m := range now.probe.Models {
		opts = append(opts, kit.SelectOption{Value: m, Label: m})
		listed = listed || m == chosen
	}
	if !listed {
		opts = append(opts, kit.SelectOption{Value: chosen, Label: chosen})
	}
	return opts
}

func (v settingsView) model() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		v.line(settingsLine{title: v.tx.ExtTransModelLabel(), about: v.tx.ExtTransModelDesc(), wraps: 180}, func() {
			controls(8, func() {
				kit.SettingsSelect(live.Via(func() string { return v.now().node.Translation.Model }, func(chosen string) {
					chosen = strings.TrimSpace(chosen)
					v.ctrl.ModelDraft = chosen
					own := !v.now().resolved.UsingProvider
					v.commit(func(nt *kongproto.NodeTranslationServiceConfig) {
						nt.Model = chosen
						nt.Enabled = nt.Enabled || own
					})
				}), v.models).Key("ext-trans-model-sel").Label(v.tx.ExtTransModelLabel())
				kit.SettingsButton("ext-trans-model-refresh", v.p, v.tx.ExtTransModelRefresh()).
					Disabled(func() bool { return v.now().probe.ModelsLoading || !v.now().online }).OnClick(v.ctrl.RefreshModelsAsync)
			})
		})
		v.problem(func() string { return v.now().probe.ModelsErr })
	})
}

func (v settingsView) apiKey() {
	saved := func() bool { return v.now().hasKey }
	offline := func() bool { return !v.now().online }
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		v.line(settingsLine{title: v.tx.ExtTransAPIKeyLabel(), about: v.tx.ExtTransAPIKeyDesc(), wraps: 160, badge: func() {
			ui.Show(saved, func() { badge(v.tx.ExtTransAPIKeySaved(), v.p.Accent, .12) })
		}}, func() {
			controls(6, func() {
				draft := live.Field(func() *string { return &v.ctrl.APIKeyDraft })
				kit.SettingsTextField("ext-trans-apikey-in", draft, v.tx.ExtTransAPIKeyLabel(), "", 180).Password(true).Placeholder(func() string {
					if saved() {
						return "••••••••"
					}
					return "sk-..."
				})
				kit.SettingsButton("ext-trans-apikey-save", v.p, v.tx.ExtTransAPIKeySave()).
					Disabled(func() bool { return strings.TrimSpace(draft.Get()) == "" || offline() }).
					OnClick(func() { v.ctrl.SaveAPIKeyAsync(draft.Peek()) })
				ui.Show(saved, func() {
					kit.SettingsButton("ext-trans-apikey-clear", v.p, v.tx.ExtTransAPIKeyClear()).Disabled(offline).
						OnClick(func() { v.ctrl.SaveAPIKeyAsync("") })
				})
			})
		})
		v.problem(func() string { return v.now().keyErr })
	})
}

// RenderSettingsAdvancedCard renders reading mode, learning mode, agent filters, and cache stats.
func (c *Controller) RenderSettingsAdvancedCard(p kit.Palette) {
	v := c.settingsView(p)
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(10)).Children(func() {
		ui.Text(v.tx.ExtTransName()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
		v.line(settingsLine{title: v.tx.ExtTransAgentsLabel(), about: v.tx.ExtTransAgentsDesc(), wraps: 180}, v.agents)
		v.line(settingsLine{title: v.tx.ExtTransReadingModeLabel(), about: v.tx.ExtTransReadingModeDesc()}, func() {
			kit.SettingsSelect(live.Via(func() string { return v.now().prefs.ReadingMode }, func(mode string) {
				c.CommitPluginConfig(v.now().target, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.ReadingMode = mode })
			}), func() []kit.SelectOption {
				return []kit.SelectOption{
					{Value: prefs.TranslationModeBilingual, Label: v.tx.ExtTransModeBilingual()},
					{Value: prefs.TranslationModeChinese, Label: v.tx.ExtTransModeChinese()},
					{Value: prefs.TranslationModeEnglish, Label: v.tx.ExtTransModeEnglish()},
				}
			}).Key("ext-trans-mode-sel").Label(v.tx.ExtTransReadingModeLabel())
		})
		v.line(settingsLine{title: v.tx.ExtTransLearningLabel(), about: v.tx.ExtTransLearningDesc()}, func() {
			kit.SettingsSwitch(live.Via(func() bool { return v.now().prefs.LearningEnabled }, func(on bool) {
				c.CommitPluginConfig(v.now().target, func(tr *kongproto.NodeTranslationServiceConfig) { tr.Plugin.LearningEnabled = on })
			})).Key("ext-trans-learn-sw").Label(v.tx.ExtTransLearningLabel())
		})
		v.cache()
	})
}

// cache is the translations the device keeps.
func (v settingsView) cache() {
	c := v.ctrl
	live.Sync(func() {
		target := c.host.EffectiveSettingsTarget()
		c.Mu.Lock()
		st := c.CacheState
		c.Mu.Unlock()
		if c.host.RuntimeReady() && c.host.HasControlBackendFor(target) && (st.TargetID != target || (!st.Loaded && !st.Loading && st.Err == "")) {
			c.RefreshCacheStatsAsync()
		}
	})
	now := live.Memo(func() CacheUIState {
		c.Mu.Lock()
		defer c.Mu.Unlock()
		return c.CacheState
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		v.line(settingsLine{title: v.tx.ExtTransCacheLabel(), about: v.tx.ExtTransCacheDesc(), wraps: 180}, func() {
			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.Show(func() bool { return now().Loaded }, func() {
					ui.Text(func() string {
						if n := now().Entries; n > 0 {
							return v.tx.ExtTransCacheCountFmt(strconv.FormatInt(n, 10))
						}
						return v.tx.ExtTransCacheEmpty()
					}).Style(s.FontSize(kit.FontLabel), s.TextColor(v.p.Muted), s.SingleLine(true))
				})
				kit.SettingsButton("ext-trans-cache-clear-btn", v.p, func() string {
					if now().Clearing {
						return v.tx.ExtTransCacheClearing()
					}
					return v.tx.ExtTransCacheClear()
				}).Disabled(func() bool {
					return now().Clearing || !v.now().online || (now().Loaded && now().Entries == 0)
				}).OnClick(c.ClearCacheAsync)
			})
		})
		v.problem(func() string { return now().Err })
	})
}

func agentsSummaryLabel(tx locales.Messages, tp *prefs.TranslationPluginPreferences) (string, int) {
	enabledNames := make([]string, 0, len(AgentEngines))
	for _, eng := range AgentEngines {
		if agentActiveInPrefs(tp, eng) {
			enabledNames = append(enabledNames, EngineDisplayLabel(eng))
		}
	}
	n := len(enabledNames)
	switch {
	case n == 0:
		return tx.ExtTransAgentsNone(), 0
	case n == len(AgentEngines):
		return tx.ExtTransAgentsAllFmt(strconv.Itoa(n)), n
	case n <= 2:
		return strings.Join(enabledNames, ", "), n
	default:
		return tx.ExtTransAgentsCountFmt(strconv.Itoa(n)), n
	}
}

// agents chooses the agents whose chats are translated, in a list that stays
// open.
func (v settingsView) agents() {
	_, _, _, _, _, _, _, popup := kit.SettingsSurfacesFor(kit.Theme())
	text, label := kit.Theme().Text, v.tx.ExtTransAgentsLabel()
	height, radius, font := kit.WorkspaceControlSize(26), float32(7), kit.FontBody
	if kit.UsesTouchControls() {
		height, radius, font = max(height, 40), 9, kit.FontReading
	}
	open := live.Field(func() *bool { return &v.ctrl.AgentsMenuOpen })
	summary := func() string {
		tp := v.now().prefs
		says, _ := agentsSummaryLabel(v.tx, &tp)
		return says
	}
	btn := ui.ButtonBase().Key("ext-trans-agents-sel").Role(ui.RolePopUpButton).Label(summary).Tooltip(label).
		Style(s.Height(height), s.MinWidth(156), s.Padding(0, 8, 0, 11), s.Gap(8), s.Radius(radius), s.Justify(s.SpaceBetween), s.Align(s.Center), s.BorderWidth(1), s.BorderColor(text.Alpha(.12)))
	kit.SettingsControlFill(btn)
	kit.ApplyTouchPressScale(btn, 0.97, kit.MotionContextDisabled())
	btn.Children(func() {
		ui.Text(summary).Style(s.FontSize(font), s.TextColor(text), s.SingleLine(true), s.Shrink(1))
		ui.Box().Style(s.Width(18), s.Height(18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(text.Alpha(.06))).Children(func() {
			kit.ChevronUpDown.StandardView(kit.Theme().TextMuted)
		})
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Update(func(on bool) bool { return !on })
	})
	kit.PhonePopoverOrSheet(btn, kit.PhonePopoverSheetOpts{Key: "ext-trans-agents-sheet", Open: open, Title: label, SheetBg: popup, BorderCol: text.Alpha(.14),
		Place: ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 4, EdgeMargin: 8},
	}, func(panel ui.Element, sheet bool) {
		if sheet {
			ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(4, 0, 10, 0), s.Gap(2)).Children(func() { v.agentList(true) })
			})
			return
		}
		panel.Style(s.MinWidth(210), s.Padding(4), s.Radius(9), s.Gap(1), s.Background(popup), s.BorderWidth(1), s.BorderColor(text.Alpha(.12)),
			s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, .22)}))
		v.agentList(false)
	})
}

func (v settingsView) agentList(sheet bool) {
	_, _, _, _, selected, _, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	text := kit.Theme().Text
	pointed := s.Of(kit.Hovered(s.Background(selected)), s.Pressed(s.Background(text.Alpha(.10))))
	height, padY, padX, font := kit.WorkspaceControlSize(26), float32(0), float32(8), kit.FontBody
	if sheet {
		height, padY, padX, font = 44, 6, 12, kit.FontReading
	}
	for _, engine := range AgentEngines {
		on := func() bool {
			tp := v.now().prefs
			return agentActiveInPrefs(&tp, engine)
		}
		name := EngineDisplayLabel(engine)
		ui.ButtonBase().Key("ext-trans-agent-"+engine).Role(ui.RoleCheckBox).Checked(on).Label(name).
			Style(s.Width(s.Fill), s.MinHeight(height), s.Padding(padY, padX), s.Gap(8), s.Radius(6), s.Align(s.Center), s.Justify(s.Start), pointed).Children(func() {
			ui.Box().Style(s.Width(15), s.Height(15), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(text.Alpha(.04)), s.BorderWidth(1), s.BorderColor(text.Alpha(.24)),
				s.When(on, s.Background(v.p.Accent), s.BorderWidth(0.5), s.BorderColor(v.p.Accent))).Children(func() {
				ui.Show(on, func() { kit.CheckIcon.StandardView(s.RGB(255, 255, 255)) })
			})
			ui.Text(name).Style(s.FontSize(font), s.TextColor(text), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.When(on, s.FontWeight(kit.WeightMedium)))
		}).OnClick(func() {
			kit.PlayTouchHapticSelection()
			v.ctrl.SetAgentOverride(v.now().target, engine, !on())
		})
	}
	ui.Box().Style(s.Height(0.5), s.Margin(3, 4), s.NoShrink(true), s.Background(text.Alpha(.10)))
	count := func() int {
		tp := v.now().prefs
		_, n := agentsSummaryLabel(v.tx, &tp)
		return n
	}
	bulk := func(key, label string, tone s.Color, faint float32, off func() bool, on bool) {
		ui.ButtonBase().Key(key).Label(label).Disabled(off).
			Style(s.Grow(1), s.Height(kit.WorkspaceControlSize(24)), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.TextColor(tone), pointed, s.Disabled(s.TextColor(v.p.Muted.Alpha(faint)))).Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
		}).OnClick(func() { v.ctrl.SetAllAgentOverrides(v.now().target, on) })
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Padding(2, 4)).Children(func() {
		bulk("ext-trans-agents-all", v.tx.ExtTransAgentsSelectAll(), v.p.Accent, .55, func() bool { return count() == len(AgentEngines) }, true)
		bulk("ext-trans-agents-clear", v.tx.ExtTransAgentsClearAll(), v.p.Muted, .45, func() bool { return count() == 0 }, false)
	})
}
