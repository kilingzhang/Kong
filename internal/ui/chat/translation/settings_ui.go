package translation

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/translate"
	"kong/internal/ui/kit"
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
func (c *Controller) RenderSummaryRow(ctx *ui.Context, p kit.Palette) {
	tx := c.host.Tx(ctx)
	target := c.host.EffectiveSettingsTarget()
	tp := c.PrefsForServer(target)
	isLocal := target == localServerID
	c.EnsureSettingsDrafts(target)

	c.Mu.Lock()
	modelsLen := len(c.TestProbe.Models)
	c.Mu.Unlock()

	ui.Row(ctx.Key("tools-translation-row")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(ctx, tx.ExtTransName()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine()
			ui.Text(ctx, tx.ExtTransSummary()).FontSize(kit.FontLabel).TextColor(p.Muted).MaxLines(2).Ellipsis("…")
		})
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			enabledVal := tp.Enabled
			sw := kit.SettingsSwitchKeyed(ctx.Key("tools-translation-enable"), &enabledVal).Label(tx.ExtTransName())
			sw.OnChange(func() {
				c.CommitPluginConfig(target, func(tr *kongproto.NodeTranslationServiceConfig) {
					tr.Plugin.Enabled = enabledVal
				})
				if isLocal && enabledVal && modelsLen == 0 && c.host.RuntimeReady() {
					c.RefreshModelsAsync()
				}
				c.host.InvalidateAllWindows()
			})
			cfgBtn := kit.SettingsButton(ctx, "tools-translation-configure", p, tx.ToolsConfigureAction())
			cfgBtn.OnClick(func() {
				c.host.NavigateSubpage("translation")
			})
		})
	})
}

type settingsCardState struct {
	target        string
	nodeCfg       kongproto.NodeConfig
	nodeTrans     kongproto.NodeTranslationServiceConfig
	resolved      kongproto.ResolvedTranslationBackend
	hasKey        bool
	keyErr        string
	models        []string
	modelsLoading bool
	modelsErr     string
	autoModel     string
	nodeOnline    bool
}

// RenderSettingsMainCard renders the primary connection & model controls for Phrase Translate.
func (c *Controller) RenderSettingsMainCard(ctx *ui.Context, p kit.Palette, _ ui.Color) {
	tx := c.host.Tx(ctx)
	t := ctx.Theme()
	target := c.host.EffectiveSettingsTarget()
	tp := c.PrefsForServer(target)
	nc, _ := c.host.NodeConfigFor(target)
	nodeTrans := nc.Translation
	c.EnsureSettingsDrafts(target)

	c.Mu.Lock()
	st := settingsCardState{
		target:        target,
		nodeCfg:       nc,
		nodeTrans:     nodeTrans,
		resolved:      kongproto.ResolveTranslationBackend(nc),
		hasKey:        c.HasAPIKey || nodeTrans.HasAPIKey,
		keyErr:        c.APIKeyErr,
		models:        append([]string(nil), c.TestProbe.Models...),
		modelsLoading: c.TestProbe.ModelsLoading,
		modelsErr:     c.TestProbe.ModelsErr,
		autoModel:     c.AutoResolvedModel,
		nodeOnline:    c.host.HasControlBackendFor(target),
	}
	testBusy := c.TestProbe.TestBusy
	testOK := c.TestProbe.TestOK
	testMsg := c.TestProbe.TestMsg
	c.Mu.Unlock()

	ui.Column(ctx.Key("translation-main-card")).FillWidth().Padding(10, 0).Gap(10).Children(func() {
		c.renderMainCardHeader(ctx, p, tx, tp, st)
		if !tp.Enabled {
			return
		}
		ui.Box(ctx).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))
		c.renderNodeBackendSection(ctx, p, tx, st, testOK)
		c.renderMainCardTestRow(ctx, p, tx, st, testBusy, testOK, testMsg)
	})
}

func (c *Controller) renderMainCardHeader(ctx *ui.Context, p kit.Palette, tx locales.Messages, tp prefs.TranslationPluginPreferences, st settingsCardState) {
	ui.Row(ctx.Key("translation-main-header")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(ctx).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(ctx, tx.ExtTransName()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
			ui.Text(ctx, tx.ExtTransSummary()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		enabledVal := tp.Enabled
		sw := kit.SettingsSwitchKeyed(ctx.Key("translation-main-enable"), &enabledVal).Label(tx.ExtTransName())
		sw.OnChange(func() {
			c.CommitPluginConfig(st.target, func(tr *kongproto.NodeTranslationServiceConfig) {
				tr.Plugin.Enabled = enabledVal
			})
			if enabledVal && len(st.models) == 0 && c.host.RuntimeReady() && st.nodeOnline {
				c.RefreshModelsAsync()
			}
			c.host.InvalidateAllWindows()
		})
	})
}

func (c *Controller) renderNodeBackendSection(ctx *ui.Context, p kit.Palette, tx locales.Messages, st settingsCardState, testOK bool) {
	nodeTrans := st.nodeTrans
	resolved := st.resolved
	ui.Row(ctx.Key("ext-trans-node-hdr")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(ctx, tx.ExtTransNodeBackendHeadingFmt(c.host.SettingsTargetLabel(tx, st.target))).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0)
		ready := strings.TrimSpace(resolved.BaseURL) != "" && !resolved.MissingProvider
		if resolved.UsingProvider {
			ready = ready && resolved.Enabled && (testOK || resolved.HasAPIKey)
		} else {
			ready = ready && (testOK || st.hasKey)
		}
		if ready {
			ui.Box(ctx).Padding(1, 6).Radius(5).Background(p.Success.Alpha(.14)).Shrink(0).Children(func() {
				ui.Text(ctx, tx.ExtTransNodeReadyBadge()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Success).SingleLine()
			})
		}
	})

	c.renderTranslationProviderSelectorRow(ctx, p, tx, st)

	if resolved.UsingProvider {
		c.renderBoundProviderSummaryRows(ctx, p, tx, resolved)
	} else {
		ui.Row(ctx.Key("ext-trans-baseurl-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(ctx, tx.ExtTransBaseURLLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(ctx, tx.ExtTransBaseURLDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			urlField := kit.SettingsTextField(ctx, "ext-trans-baseurl-in", &c.BaseURLDraft, tx.ExtTransBaseURLLabel(), translate.DefaultBaseURL, 260)
			urlField.OnChange(func() {
				next := strings.TrimSpace(c.BaseURLDraft)
				if next == "" {
					next = translate.DefaultBaseURL
				}
				if next != nodeTrans.BaseURL {
					c.Mu.Lock()
					c.AutoResolvedBase = ""
					c.AutoResolvedModel = ""
					c.TestProbe.Models = nil
					c.TestProbe.ModelsErr = ""
					c.Mu.Unlock()
					c.CommitNodeConfig(st.target, func(nt *kongproto.NodeTranslationServiceConfig) {
						nt.BaseURL = next
						nt.Enabled = true
					})
				}
			})
		})
	}

	c.renderSettingsModelRow(ctx, p, tx, st)
	if !resolved.UsingProvider {
		c.renderSettingsAPIKeyRow(ctx, p, tx, st)
	}

	ui.Row(ctx.Key("ext-trans-allow-borrow-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(ctx, tx.ExtTransAllowMeshBorrowLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			ui.Text(ctx, tx.ExtTransAllowMeshBorrowDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		borrowVal := nodeTrans.AllowMeshBorrow
		sw := kit.SettingsSwitchKeyed(ctx.Key("ext-trans-allow-borrow-sw"), &borrowVal).Label(tx.ExtTransAllowMeshBorrowLabel())
		sw.OnChange(func() {
			c.CommitNodeConfig(st.target, func(nt *kongproto.NodeTranslationServiceConfig) {
				nt.AllowMeshBorrow = borrowVal
			})
			c.host.InvalidateAllWindows()
		})
	})
}

func (c *Controller) renderTranslationProviderSelectorRow(ctx *ui.Context, p kit.Palette, tx locales.Messages, st settingsCardState) {
	opts := []kit.SelectOption{{Value: kongproto.TranslationProviderCustom, Label: tx.ExtTransBackendCustomOption()}}
	if len(st.nodeCfg.AI.Providers) > 0 {
		defLabel := tx.ExtTransBackendDefaultNone()
		if defProv, ok := kongproto.ResolveAIProvider(st.nodeCfg.AI, kongproto.TranslationProviderDefault); ok && strings.TrimSpace(defProv.Name) != "" {
			defLabel = tx.ExtTransBackendDefaultFmt(defProv.Name)
		}
		opts = append(opts, kit.SelectOption{Value: kongproto.TranslationProviderDefault, Label: defLabel})
		for _, prov := range st.nodeCfg.AI.Providers {
			lbl := strings.TrimSpace(prov.Name)
			if lbl == "" {
				lbl = prov.ID
			}
			opts = append(opts, kit.SelectOption{Value: prov.ID, Label: lbl})
		}
	}
	curProv := strings.TrimSpace(st.nodeTrans.ProviderID)
	if curProv != "" && curProv != kongproto.TranslationProviderDefault && st.resolved.MissingProvider {
		opts = append(opts, kit.SelectOption{Value: curProv, Label: curProv})
	}

	ui.Row(ctx.Key("ext-trans-provider-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
		ui.Column(ctx).Grow(1).MinWidth(180).Gap(2).Children(func() {
			ui.Text(ctx, tx.ExtTransBackendSourceLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			ui.Text(ctx, tx.ExtTransBackendSourceDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
		ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			selVal := curProv
			kit.SettingsSelect(ctx.Key("ext-trans-provider-sel"), &selVal, opts).
				Label(tx.ExtTransBackendSourceLabel()).
				OnChange(func() {
					chosen := strings.TrimSpace(selVal)
					c.Mu.Lock()
					c.AutoResolvedBase = ""
					c.AutoResolvedModel = ""
					c.TestProbe.Models = nil
					c.TestProbe.ModelsErr = ""
					c.TestProbe.TestOK = false
					c.TestProbe.TestMsg = ""
					c.Mu.Unlock()
					c.CommitNodeConfig(st.target, func(nt *kongproto.NodeTranslationServiceConfig) {
						nt.ProviderID = chosen
					})
					if c.host.TranslationPrefs(st.target).Enabled && st.nodeOnline && c.host.RuntimeReady() {
						c.RefreshModelsAsync()
					}
					c.host.InvalidateAllWindows()
				})
			kit.SettingsButton(ctx, "ext-trans-manage-providers", p, tx.ExtTransBackendManageAction()).
				OnClick(func() {
					c.host.OpenSettingsCategory("agents")
					c.host.NavigateSubpage("agent_ai_providers")
				})
		})
	})
}

func (c *Controller) renderBoundProviderSummaryRows(ctx *ui.Context, p kit.Palette, tx locales.Messages, resolved kongproto.ResolvedTranslationBackend) {
	ui.Column(ctx.Key("ext-trans-bound-summary")).FillWidth().Gap(4).Children(func() {
		if resolved.BaseURL != "" {
			ui.Row(ctx).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(ctx, resolved.BaseURL).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
				if resolved.HasAPIKey {
					kit.SettingsTagBadge(ctx, p, tx.ExtTransAPIKeySaved())
				}
			})
		}
		if resolved.MissingProvider {
			ui.Text(ctx, tx.ExtTransBackendMissingWarn()).FontSize(kit.FontLabel).TextColor(p.Danger)
		} else if !resolved.Enabled {
			ui.Text(ctx, tx.ExtTransBackendDisabledWarn()).FontSize(kit.FontLabel).TextColor(p.Warning)
		}
	})
}

func (c *Controller) renderMainCardTestRow(ctx *ui.Context, p kit.Palette, tx locales.Messages, st settingsCardState, testBusy, testOK bool, testMsg string) {
	ui.Row(ctx.Key("ext-trans-actions")).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		testLabel := tx.ExtTransTestConnection()
		if testBusy {
			testLabel = tx.ExtTransTesting()
		}
		testBtn := kit.SettingsButton(ctx, "ext-trans-test-btn", p, testLabel).Disabled(testBusy || !st.nodeOnline)
		testBtn.OnClick(func() {
			c.TestConnectionAsync()
		})
		if testMsg != "" && !testBusy {
			if testOK {
				ui.Text(ctx, tx.ExtTransTestOKFmt(testMsg)).FontSize(kit.FontLabel).TextColor(p.Accent).SingleLine()
			} else {
				ui.Text(ctx, testMsg).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
			}
		}
	})
}

func (c *Controller) renderSettingsModelRow(ctx *ui.Context, p kit.Palette, tx locales.Messages, st settingsCardState) {
	ui.Column(ctx.Key("ext-trans-model-sec")).FillWidth().Gap(6).Children(func() {
		ui.Row(ctx).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(ctx, tx.ExtTransModelLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(ctx, tx.ExtTransModelDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				autoLabel := tx.ExtTransModelAutoOption()
				if st.resolved.UsingProvider {
					if prov, ok := kongproto.ResolveAIProvider(st.nodeCfg.AI, st.nodeTrans.ProviderID); ok && strings.TrimSpace(prov.DefaultModel) != "" {
						autoLabel = tx.ExtTransModelFollowProviderFmt(strings.TrimSpace(prov.DefaultModel))
					} else if st.autoModel != "" {
						autoLabel = tx.ExtTransModelAutoResolvedFmt(st.autoModel)
					}
				} else if st.autoModel != "" {
					autoLabel = tx.ExtTransModelAutoResolvedFmt(st.autoModel)
				}
				opts := []kit.SelectOption{{Value: "", Label: autoLabel}}
				curModel := st.nodeTrans.Model
				inList := curModel == ""
				for _, m := range st.models {
					opts = append(opts, kit.SelectOption{Value: m, Label: m})
					if m == curModel {
						inList = true
					}
				}
				if !inList && curModel != "" {
					opts = append(opts, kit.SelectOption{Value: curModel, Label: curModel})
				}
				selVal := curModel
				sel := kit.SettingsSelect(ctx.Key("ext-trans-model-sel"), &selVal, opts)
				sel.OnChange(func() {
					chosen := strings.TrimSpace(selVal)
					c.ModelDraft = chosen
					c.CommitNodeConfig(st.target, func(nt *kongproto.NodeTranslationServiceConfig) {
						nt.Model = chosen
						if !st.resolved.UsingProvider {
							nt.Enabled = true
						}
					})
					c.host.InvalidateAllWindows()
				})

				refBtn := kit.SettingsButton(ctx, "ext-trans-model-refresh", p, tx.ExtTransModelRefresh()).Disabled(st.modelsLoading || !st.nodeOnline)
				refBtn.OnClick(func() {
					c.RefreshModelsAsync()
				})
			})
		})
		if st.modelsErr != "" {
			ui.Text(ctx, st.modelsErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		}
	})
}

func (c *Controller) renderSettingsAPIKeyRow(ctx *ui.Context, p kit.Palette, tx locales.Messages, st settingsCardState) {
	ui.Column(ctx.Key("ext-trans-apikey-sec")).FillWidth().Gap(6).Children(func() {
		ui.Row(ctx).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(160).Gap(2).Children(func() {
				ui.Row(ctx).FillWidth().MinWidth(0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(ctx, tx.ExtTransAPIKeyLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
					if st.hasKey {
						ui.Box(ctx).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.12)).Shrink(0).Children(func() {
							ui.Text(ctx, tx.ExtTransAPIKeySaved()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
						})
					}
				})
				ui.Text(ctx, tx.ExtTransAPIKeyDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				placeholder := "sk-..."
				if st.hasKey {
					placeholder = "••••••••"
				}
				_ = kit.SettingsTextField(ctx, "ext-trans-apikey-in", &c.APIKeyDraft, tx.ExtTransAPIKeyLabel(), placeholder, 180).Password()
				saveBtn := kit.SettingsButton(ctx, "ext-trans-apikey-save", p, tx.ExtTransAPIKeySave()).Disabled(strings.TrimSpace(c.APIKeyDraft) == "" || !st.nodeOnline)
				saveBtn.OnClick(func() {
					c.SaveAPIKeyAsync(c.APIKeyDraft)
				})
				if st.hasKey {
					clrBtn := kit.SettingsButton(ctx, "ext-trans-apikey-clear", p, tx.ExtTransAPIKeyClear()).Disabled(!st.nodeOnline)
					clrBtn.OnClick(func() {
						c.SaveAPIKeyAsync("")
					})
				}
			})
		})
		if st.keyErr != "" {
			ui.Text(ctx, st.keyErr).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		}
	})
}

// RenderSettingsAdvancedCard renders reading mode, learning mode, agent filters, and cache stats.
func (c *Controller) RenderSettingsAdvancedCard(ctx *ui.Context, p kit.Palette, _ ui.Color) {
	tx := c.host.Tx(ctx)
	t := ctx.Theme()
	target := c.host.EffectiveSettingsTarget()
	tp := c.PrefsForServer(target)
	nodeOnline := c.host.HasControlBackendFor(target)
	c.Mu.Lock()
	cacheState := c.CacheState
	shouldLoadCache := c.host.RuntimeReady() && nodeOnline &&
		(cacheState.TargetID != target || (!cacheState.Loaded && !cacheState.Loading && cacheState.Err == ""))
	c.Mu.Unlock()
	if shouldLoadCache {
		c.RefreshCacheStatsAsync()
	}

	ui.Column(ctx.Key("ext-adv-card-translation")).FillWidth().Padding(10, 0).Gap(10).Children(func() {
		ui.Text(ctx, tx.ExtTransName()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()

		ui.Row(ctx.Key("ext-trans-agents-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(ctx, tx.ExtTransAgentsLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(ctx, tx.ExtTransAgentsDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			c.RenderAgentsMultiSelect(ctx, t, p, tx, tp, target)
		})

		ui.Row(ctx.Key("ext-trans-mode-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(ctx, tx.ExtTransReadingModeLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(ctx, tx.ExtTransReadingModeDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			modeSel := tp.ReadingMode
			sel := kit.SettingsSelect(ctx.Key("ext-trans-mode-sel"), &modeSel, []kit.SelectOption{
				{Value: prefs.TranslationModeBilingual, Label: tx.ExtTransModeBilingual()},
				{Value: prefs.TranslationModeChinese, Label: tx.ExtTransModeChinese()},
				{Value: prefs.TranslationModeEnglish, Label: tx.ExtTransModeEnglish()},
			})
			sel.OnChange(func() {
				c.CommitPluginConfig(target, func(tr *kongproto.NodeTranslationServiceConfig) {
					tr.Plugin.ReadingMode = modeSel
				})
				c.host.InvalidateAllWindows()
			})
		})

		ui.Row(ctx.Key("ext-trans-learn-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(ctx, tx.ExtTransLearningLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(ctx, tx.ExtTransLearningDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			learnVal := tp.LearningEnabled
			sw := kit.SettingsSwitchKeyed(ctx.Key("ext-trans-learn-sw"), &learnVal).Label(tx.ExtTransLearningLabel())
			sw.OnChange(func() {
				c.CommitPluginConfig(target, func(tr *kongproto.NodeTranslationServiceConfig) {
					tr.Plugin.LearningEnabled = learnVal
				})
				c.host.InvalidateAllWindows()
			})
		})

		c.renderCacheSection(ctx, p, tx, cacheState, nodeOnline)
	})
}

func (c *Controller) renderCacheSection(ctx *ui.Context, p kit.Palette, tx locales.Messages, cacheState CacheUIState, nodeOnline bool) {
	ui.Column(ctx.Key("ext-trans-cache-sec")).FillWidth().Gap(6).Children(func() {
		ui.Row(ctx.Key("ext-trans-cache-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(ctx).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(ctx, tx.ExtTransCacheLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Text(ctx, tx.ExtTransCacheDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
			ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
				if cacheState.Loaded {
					statusLbl := tx.ExtTransCacheEmpty()
					if cacheState.Entries > 0 {
						statusLbl = tx.ExtTransCacheCountFmt(strconv.FormatInt(cacheState.Entries, 10))
					}
					ui.Text(ctx, statusLbl).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
				}
				clearLbl := tx.ExtTransCacheClear()
				if cacheState.Clearing {
					clearLbl = tx.ExtTransCacheClearing()
				}
				clrBtn := kit.SettingsButton(ctx, "ext-trans-cache-clear-btn", p, clearLbl).
					Disabled(cacheState.Clearing || !nodeOnline || (cacheState.Loaded && cacheState.Entries == 0))
				clrBtn.OnClick(func() {
					c.ClearCacheAsync()
				})
			})
		})
		if cacheState.Err != "" {
			ui.Text(ctx, cacheState.Err).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		}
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

// RenderAgentsMultiSelect renders the agent-filter multi-select button and popup/sheet.
func (c *Controller) RenderAgentsMultiSelect(ctx *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, tp prefs.TranslationPluginPreferences, serverID string) {
	_, _, _, _, selectedColor, _, segmentColor, popupColor := kit.SettingsSurfacesFor(t)
	summary, enabledCount := agentsSummaryLabel(tx, &tp)

	ctrlH := kit.WorkspaceControlSize(ctx, 26)
	radius := float32(7)
	fontSize := float32(12.5)
	if kit.UsesTouchControls(ctx) {
		ctrlH = max(ctrlH, 40)
		radius = 9
		fontSize = kit.FontReading
	}

	trigger := ui.ButtonBase(ctx.Key("ext-trans-agents-sel")).
		Role(ui.RolePopUpButton).Label(summary).Tooltip(tx.ExtTransAgentsLabel()).
		Height(ctrlH).Padding(0, 8, 0, 11).Gap(8).Radius(radius).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(156)
	fill := kit.SettingsButtonFill(t, segmentColor, kit.TouchHover(ctx, trigger), trigger.Pressed())
	trigger.Background(fill).Border(1, t.Text.Alpha(.12))
	kit.ApplyTouchPressScale(ctx, trigger, 0.97, ctx.Preferences().ReduceMotion)
	trigger.Children(func() {
		ui.Text(ctx, summary).FontSize(fontSize).SingleLine().Ellipsis("…").TextColor(t.Text).Shrink(1)
		ui.Box(ctx).Size(18, 18).Radius(5).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
			kit.ChevronUpDown.StandardView(ctx, t.TextMuted)
		})
	})
	trigger.OnClick(func() {
		kit.PlayTouchHapticSelection(ctx)
		c.AgentsMenuOpen = !c.AgentsMenuOpen
		c.host.InvalidateAllWindows()
	})

	renderItems := func(touch bool) {
		c.renderAgentsMultiSelectItems(ctx, agentsMultiSelectItemsOpts{
			t:             t,
			p:             p,
			tx:            tx,
			tp:            tp,
			serverID:      serverID,
			selectedColor: selectedColor,
			enabledCount:  enabledCount,
			touch:         touch,
		})
	}

	if kit.IsPhoneWorkspace(ctx) {
		kit.PhonePopoverOrSheet(ctx, trigger, kit.PhonePopoverSheetOpts{Key: "ext-trans-agents-sheet", Open: &c.AgentsMenuOpen, Title: tx.ExtTransAgentsLabel(), SheetBg: popupColor, BorderCol: t.Text.Alpha(.14)}, func(_ ui.Element, _ bool) {
			ui.Scroll(ctx.Key("ext-trans-agents-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(ctx).FillWidth().Padding(4, 0, 10, 0).Gap(2).Children(func() {
					renderItems(true)
				})
			})
		})
		return
	}

	if !c.AgentsMenuOpen {
		return
	}

	ui.Overlay(ctx, func() {
		panel := ui.Column(ctx.Key("ext-trans-agents-popover")).
			Role(ui.RolePopup).Label(tx.ExtTransAgentsLabel()).
			MinWidth(210).Padding(4).Radius(9).Gap(1).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22)).
			AttachTo(trigger, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(4, 0, 0, 0).AttachEdgeMargin(8)
		kit.ApplyAttachedPopoverMotion(ctx, panel)
		panel.Children(func() {
			renderItems(false)
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) || (panel.PressedOutside() && !trigger.Hovered() && !trigger.Pressed()) {
			c.AgentsMenuOpen = false
			c.host.InvalidateAllWindows()
		}
	})
}

type agentsMultiSelectItemsOpts struct {
	t             *ui.Theme
	p             kit.Palette
	tx            locales.Messages
	tp            prefs.TranslationPluginPreferences
	serverID      string
	selectedColor ui.Color
	enabledCount  int
	touch         bool
}

func (c *Controller) renderAgentsMultiSelectItems(ctx *ui.Context, o agentsMultiSelectItemsOpts) {
	t, p, tx, tp, serverID, selectedColor, enabledCount, touch := o.t, o.p, o.tx, o.tp, o.serverID, o.selectedColor, o.enabledCount, o.touch
	rowH, rowPadV, rowPadH, itemFont := kit.WorkspaceControlSize(ctx, 26), float32(0), float32(8), float32(12.5)
	if touch {
		rowH, rowPadV, rowPadH, itemFont = 44, 6, 12, kit.FontReading
	}
	for _, eng := range AgentEngines {
		engineID := eng
		active := agentActiveInPrefs(&tp, engineID)
		label := EngineDisplayLabel(engineID)
		row := ui.ButtonBase(ctx.Key("ext-trans-agent-"+engineID)).
			FillWidth().MinHeight(rowH).Padding(rowPadV, rowPadH).Gap(8).Radius(6).
			AlignItems(ui.Center).Justify(ui.Start).Label(label)
		switch {
		case row.Pressed():
			row.Background(t.Text.Alpha(.10))
		case kit.TouchHover(ctx, row):
			row.Background(selectedColor)
		}
		row.Children(func() {
			box := ui.Box(ctx).Size(15, 15).Radius(4).Shrink(0).Center()
			if active {
				box.Background(p.Accent).Border(0.5, p.Accent)
				box.Children(func() { kit.CheckIcon.StandardView(ctx, ui.RGB(255, 255, 255)) })
			} else {
				box.Background(t.Text.Alpha(.04)).Border(1, t.Text.Alpha(.24))
			}
			txt := ui.Text(ctx, label).FontSize(itemFont).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(t.Text)
			if active {
				txt.FontWeight(kit.WeightMedium)
			}
		})
		row.OnClick(func() {
			kit.PlayTouchHapticSelection(ctx)
			c.SetAgentOverride(serverID, engineID, !active)
		})
	}
	ui.Box(ctx).FillWidth().Height(0.5).Margin(3, 4).Background(t.Text.Alpha(.10))
	ui.Row(ctx.Key("ext-trans-agents-bulk")).FillWidth().Gap(4).Padding(2, 4, 2, 4).Children(func() {
		allDisabled := enabledCount == len(AgentEngines)
		selAll := ui.ButtonBase(ctx.Key("ext-trans-agents-all")).
			Grow(1).Height(kit.WorkspaceControlSize(ctx, 24)).Radius(6).Center().
			Label(tx.ExtTransAgentsSelectAll()).Disabled(allDisabled)
		if !allDisabled {
			if selAll.Pressed() {
				selAll.Background(t.Text.Alpha(.10))
			} else if kit.TouchHover(ctx, selAll) {
				selAll.Background(selectedColor)
			}
		}
		selAll.Children(func() {
			col := p.Accent
			if allDisabled {
				col = p.Muted.Alpha(.55)
			}
			ui.Text(ctx, tx.ExtTransAgentsSelectAll()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
		})
		selAll.OnClick(func() { c.SetAllAgentOverrides(serverID, true) })

		noneDisabled := enabledCount == 0
		clrAll := ui.ButtonBase(ctx.Key("ext-trans-agents-clear")).
			Grow(1).Height(kit.WorkspaceControlSize(ctx, 24)).Radius(6).Center().
			Label(tx.ExtTransAgentsClearAll()).Disabled(noneDisabled)
		if !noneDisabled {
			if clrAll.Pressed() {
				clrAll.Background(t.Text.Alpha(.10))
			} else if kit.TouchHover(ctx, clrAll) {
				clrAll.Background(selectedColor)
			}
		}
		clrAll.Children(func() {
			col := p.Muted
			if noneDisabled {
				col = p.Muted.Alpha(.45)
			}
			ui.Text(ctx, tx.ExtTransAgentsClearAll()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
		})
		clrAll.OnClick(func() { c.SetAllAgentOverrides(serverID, false) })
	})
}

// ComposerErrorBarOpts configures RenderComposerErrorBar.
type ComposerErrorBarOpts struct {
	Palette    kit.Palette
	Secondary  ui.Color
	CardBorder ui.Color
	Tx         locales.Messages
	BlockID    string
	SessionID  string
	Draft      string
	Pane       *PaneState
}

// RenderComposerErrorBar renders the fail-closed inline banner above the composer when send translation fails.
func (c *Controller) RenderComposerErrorBar(ctx *ui.Context, opts ComposerErrorBarOpts) {
	p, secondary, cardBorder, tx := opts.Palette, opts.Secondary, opts.CardBorder, opts.Tx
	blockID, sessionID, draft, ps := opts.BlockID, opts.SessionID, opts.Draft, opts.Pane
	if c == nil || c.host == nil || ps == nil || ps.Err == "" {
		return
	}
	tp := c.PrefsForSession(sessionID)
	if !tp.Enabled {
		return
	}
	if sessionID != "" && c.host.IsSubagentSession(sessionID) {
		return
	}
	disableMotion := c.host.MotionDisabled(ctx)
	stacked := kit.NoticeCompactStack(ctx, 0)
	var banner ui.Element
	if stacked {
		banner = ui.Column(ctx.Key("trans-input-err-"+blockID)).FillWidth().Padding(6, 8, 7, 12).Gap(6)
	} else {
		banner = ui.Row(ctx.Key("trans-input-err-"+blockID)).FillWidth().MinHeight(kit.NoticeRowHeight(ctx)).Padding(6, 8, 6, 12).Gap(8).AlignItems(ui.Center)
	}
	style := kit.ApplyNoticeSurface(banner, ctx, kit.NoticeSurfaceOpts{
		Palette:    p,
		CardBorder: cardBorder,
		BaseBg:     p.SurfaceRaised,
		Tone:       kit.NoticeToneDanger,
		Radius:     16,
	})
	renderActions := func() {
		kit.NoticeActionButton(ctx, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    cardBorder,
			Key:           "trans-input-retry-" + blockID,
			Label:         tx.ChatTransRetry(),
			Variant:       kit.NoticeActionDangerTint,
			DisableMotion: disableMotion,
			OnClick: func() {
				d := draft
				if strings.TrimSpace(d) == "" {
					d = ps.FailedDraft
				}
				c.host.SubmitOrSteer(blockID, d, ps.FailedSteer, false)
			},
		})
		kit.NoticeActionButton(ctx, kit.NoticeActionButtonOpts{
			Palette:       p,
			CardBorder:    cardBorder,
			Key:           "trans-input-skip-" + blockID,
			Label:         tx.ChatTransSkipAndSend(),
			Variant:       kit.NoticeActionNeutral,
			DisableMotion: disableMotion,
			OnClick: func() {
				d := draft
				if strings.TrimSpace(d) == "" {
					d = ps.FailedDraft
				}
				ps.Err = ""
				ps.FailedDraft = ""
				c.host.SubmitOrSteer(blockID, d, ps.FailedSteer, true)
			},
		})
	}
	renderClose := func() {
		kit.NoticeCloseButton(ctx, p, tx.AgentDismissNotice(), secondary, func() {
			ps.Err = ""
		})
	}
	banner.Children(func() {
		if !stacked {
			kit.StatusErrorIcon.StandardView(ctx, p.Danger).Shrink(0)
			ui.Text(ctx, tx.ChatTransInputFailedFmt(ps.Err)).FontSize(kit.FontLabel).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
			renderActions()
			renderClose()
			return
		}
		ui.Row(ctx).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			kit.StatusErrorIcon.StandardView(ctx, p.Danger).Shrink(0)
			ui.Text(ctx, tx.ChatTransInputFailedFmt(ps.Err)).FontSize(kit.FontLabel).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
			renderClose()
		})
		ui.Row(ctx).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(renderActions)
	})
}
