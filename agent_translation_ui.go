package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/translate"
	"kong/internal/workbench"
	"kong/locales"
)

func translationEngineDisplayLabel(engine string) string {
	switch agentsvc.NormalizeEngine(engine) {
	case agentsvc.EngineClaude:
		return "Claude"
	case agentsvc.EngineCodex:
		return "Codex"
	case agentsvc.EngineAntigravity:
		return "Antigravity"
	case agentsvc.EngineOpenCode:
		return "OpenCode"
	case agentsvc.EnginePi:
		return "Pi"
	case agentsvc.EngineGrok:
		return "Grok"
	case agentsvc.EngineKimi:
		return "Kimi"
	case agentsvc.EngineCursor:
		return "Cursor"
	default:
		return engine
	}
}

func translationReadingModeLabel(tx locales.Messages, mode string) string {
	switch mode {
	case translationModeChinese:
		return tx.ExtTransModeChinese()
	case translationModeEnglish:
		return tx.ExtTransModeEnglish()
	default:
		return tx.ExtTransModeBilingual()
	}
}

func (a *app) ensureTranslationSettingsDrafts(target string, prefs *Preferences) {
	if prefs == nil {
		prefs = &a.prefs
	}
	nc, ncLoaded := a.nodeConfigFor(target)
	wantBase := strings.TrimSpace(nc.Translation.BaseURL)
	if wantBase == "" {
		wantBase = strings.TrimSpace(prefs.Translation.BaseURL)
	}
	if wantBase == "" {
		wantBase = translate.DefaultBaseURL
	}
	wantModel := strings.TrimSpace(nc.Translation.Model)
	if wantModel == "" && !ncLoaded {
		wantModel = strings.TrimSpace(prefs.Translation.Model)
	}

	a.translation.mu.Lock()
	targetChanged := !a.translation.draftsInitialized || a.translation.draftsTargetID != target
	becameLoaded := ncLoaded && !a.translation.draftsPrefsLoaded
	baseSyncedExternally := wantBase != a.translation.draftsSyncedBaseURL && a.translation.baseURLDraft == a.translation.draftsSyncedBaseURL
	modelSyncedExternally := wantModel != a.translation.draftsSyncedModel && a.translation.modelDraft == a.translation.draftsSyncedModel
	if targetChanged || becameLoaded {
		a.translation.draftsInitialized = true
		a.translation.draftsTargetID = target
		a.translation.draftsPrefsLoaded = ncLoaded
		a.translation.baseURLDraft = wantBase
		a.translation.modelDraft = wantModel
		a.translation.draftsSyncedBaseURL = wantBase
		a.translation.draftsSyncedModel = wantModel
		a.translation.hasAPIKey = nc.Translation.HasAPIKey
		if targetChanged {
			a.translation.models = nil
			a.translation.modelsErr = ""
			a.translation.autoResolvedBase = ""
			a.translation.autoResolvedModel = ""
			a.translation.testOK = false
			a.translation.testMsg = ""
			a.translation.apiKeyDraft = ""
			a.translation.apiKeyErr = ""
		}
	} else {
		if baseSyncedExternally {
			a.translation.baseURLDraft = wantBase
			a.translation.draftsSyncedBaseURL = wantBase
		}
		if modelSyncedExternally {
			a.translation.modelDraft = wantModel
			a.translation.draftsSyncedModel = wantModel
		}
		if ncLoaded {
			a.translation.hasAPIKey = nc.Translation.HasAPIKey
		}
	}
	shouldLoadModels := prefs.Translation.Enabled && len(a.translation.models) == 0 && !a.translation.modelsLoading && a.translation.modelsErr == "" && a.runtimeReady && a.hasControlBackendFor(target)
	a.translation.mu.Unlock()
	if !ncLoaded && a.runtimeReady && a.hasControlBackendFor(target) {
		a.loadTranslationAPIKeyAsync()
	}
	if shouldLoadModels {
		a.refreshTranslationModelsAsync()
	}
}

// renderTranslationSummaryRow renders a single compact row for Phrase Translate
// on the Plugins & Tools main page, drilling down into plugin_translation.
func (a *app) renderTranslationSummaryRow(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	tp := &prefs.Translation
	isLocal := target == localServerID
	commitTrans := func() {
		a.preferencesChanged()
	}
	a.ensureTranslationSettingsDrafts(target, prefs)

	a.translation.mu.Lock()
	modelsLen := len(a.translation.models)
	a.translation.mu.Unlock()

	ui.Row(c.Key("ext-bundle-card-translation")).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, tx.ExtTransName()).FontSize(13).TextColor(p.Text).SingleLine()
				settingsTagBadge(c, p, tx.ExtTransBuiltinBadge())
			})
			ui.Text(c, tx.ExtTransSummary()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			enabledVal := tp.Enabled
			sw := settingsSwitchKeyed(c.Key("ext-enable-sw-translation"), &enabledVal).Label(tx.ExtPluginEnable())
			sw.OnChange(func() {
				tp.Enabled = enabledVal
				tp.normalize()
				commitTrans()
				if isLocal && enabledVal && modelsLen == 0 && a.runtimeReady {
					a.refreshTranslationModelsAsync()
				}
				a.invalidateAllWindows()
			})
			cfgBtn := settingsButton(c, "ext-config-btn-translation", p, tx.ToolsConfigureAction())
			cfgBtn.OnClick(func() {
				a.settings.navigateSubpage("plugin_translation")
			})
		})
	})
}

// renderTranslationSettingsMainCard renders the essential connection & activation
// controls for Kong's built-in Phrase Translate plugin inside Plugins & Tools.
// Master enablement writes to MeshProfile; local gateway URL, model, API key,
// and AllowMeshBorrow bind directly to the selected mesh node's NodeConfig.
func (a *app) renderTranslationSettingsMainCard(c *ui.Context, p uiPalette, _ ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	tp := &prefs.Translation
	nc, _ := a.nodeConfigFor(target)
	nodeTrans := nc.Translation
	commitMeshTrans := func() {
		a.preferencesChanged()
	}
	a.ensureTranslationSettingsDrafts(target, prefs)

	a.translation.mu.Lock()
	hasKey := a.translation.hasAPIKey || nodeTrans.HasAPIKey
	keyErr := a.translation.apiKeyErr
	models := append([]string(nil), a.translation.models...)
	modelsLoading := a.translation.modelsLoading
	modelsErr := a.translation.modelsErr
	autoModel := a.translation.autoResolvedModel
	testBusy := a.translation.testBusy
	testOK := a.translation.testOK
	testMsg := a.translation.testMsg
	a.translation.mu.Unlock()
	nodeOnline := a.hasControlBackendFor(target)

	ui.Column(c.Key("ext-bundle-card-translation")).FillWidth().Padding(12, 16).Gap(10).Children(func() {
		ui.Row(c.Key("ext-bundle-hdr-translation")).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, tx.ExtTransName()).FontSize(13.5).FontWeight(600).TextColor(p.Text).SingleLine()
					ui.Box(c).Padding(2, 6).Radius(5).Background(p.SurfaceSubtle).Border(0.5, t.Text.Alpha(.10)).Children(func() {
						ui.Text(c, tx.ExtTransBuiltinBadge()).FontSize(11).TextColor(p.Muted).SingleLine()
					})
				})
				ui.Text(c, tx.ExtTransSummary()).FontSize(12).TextColor(p.Muted)
			})

			enabledVal := tp.Enabled
			sw := settingsSwitchKeyed(c.Key("ext-enable-sw-translation"), &enabledVal).Label(tx.ExtPluginEnable())
			sw.OnChange(func() {
				tp.Enabled = enabledVal
				tp.normalize()
				commitMeshTrans()
				if enabledVal && len(models) == 0 && a.runtimeReady && nodeOnline {
					a.refreshTranslationModelsAsync()
				}
				a.invalidateAllWindows()
			})
		})

		if !tp.Enabled {
			return
		}

		ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))

		ui.Row(c.Key("ext-trans-node-hdr")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ExtTransNodeBackendHeadingFmt(a.settingsTargetLabel(tx, target))).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
			if strings.TrimSpace(nodeTrans.BaseURL) != "" && (testOK || hasKey) {
				ui.Box(c).Padding(1, 6).Radius(5).Background(p.Success.Alpha(.14)).Shrink(0).Children(func() {
					ui.Text(c, tx.ExtTransNodeReadyBadge()).FontSize(10.5).FontWeight(500).TextColor(p.Success).SingleLine()
				})
			}
		})

		ui.Row(c.Key("ext-trans-baseurl-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransBaseURLLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransBaseURLDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			urlField := settingsTextField(c, "ext-trans-baseurl-in", &a.translation.baseURLDraft, tx.ExtTransBaseURLLabel(), translate.DefaultBaseURL, 260)
			urlField.OnChange(func() {
				next := strings.TrimSpace(a.translation.baseURLDraft)
				if next == "" {
					next = translate.DefaultBaseURL
				}
				if next != nodeTrans.BaseURL {
					a.translation.mu.Lock()
					a.translation.autoResolvedBase = ""
					a.translation.autoResolvedModel = ""
					a.translation.models = nil
					a.translation.modelsErr = ""
					a.translation.mu.Unlock()
					a.commitNodeTranslationConfig(target, func(nt *kongd.NodeTranslationServiceConfig) {
						nt.BaseURL = next
						nt.Enabled = true
					})
				}
			})
		})

		ui.Column(c.Key("ext-trans-model-sec")).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
					ui.Text(c, tx.ExtTransModelLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtTransModelDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					autoLabel := tx.ExtTransModelAutoOption()
					if autoModel != "" {
						autoLabel = tx.ExtTransModelAutoResolvedFmt(autoModel)
					}
					opts := []selectOption{{Value: "", Label: autoLabel}}
					curModel := nodeTrans.Model
					inList := curModel == ""
					for _, m := range models {
						opts = append(opts, selectOption{Value: m, Label: m})
						if m == curModel {
							inList = true
						}
					}
					if !inList && curModel != "" {
						opts = append(opts, selectOption{Value: curModel, Label: curModel})
					}
					selVal := curModel
					sel := settingsSelect(c.Key("ext-trans-model-sel"), &selVal, opts)
					sel.OnChange(func() {
						chosen := strings.TrimSpace(selVal)
						a.translation.modelDraft = chosen
						a.commitNodeTranslationConfig(target, func(nt *kongd.NodeTranslationServiceConfig) {
							nt.Model = chosen
							nt.Enabled = true
						})
						a.invalidateAllWindows()
					})

					refBtn := settingsButton(c, "ext-trans-model-refresh", p, tx.ExtTransModelRefresh()).Disabled(modelsLoading || !nodeOnline)
					refBtn.OnClick(func() {
						a.refreshTranslationModelsAsync()
					})
				})
			})
			if modelsErr != "" {
				ui.Text(c, modelsErr).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})

		ui.Column(c.Key("ext-trans-apikey-sec")).FillWidth().Gap(6).Children(func() {
			ui.Row(c).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.ExtTransAPIKeyLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
						if hasKey {
							ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.12)).Shrink(0).Children(func() {
								ui.Text(c, tx.ExtTransAPIKeySaved()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
							})
						}
					})
					ui.Text(c, tx.ExtTransAPIKeyDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					placeholder := "sk-..."
					if hasKey {
						placeholder = "••••••••"
					}
					keyIn := settingsTextField(c, "ext-trans-apikey-in", &a.translation.apiKeyDraft, tx.ExtTransAPIKeyLabel(), placeholder, 180).Password()
					_ = keyIn
					saveBtn := settingsButton(c, "ext-trans-apikey-save", p, tx.ExtTransAPIKeySave()).Disabled(strings.TrimSpace(a.translation.apiKeyDraft) == "" || !nodeOnline)
					saveBtn.OnClick(func() {
						a.saveTranslationAPIKeyAsync(a.translation.apiKeyDraft)
					})
					if hasKey {
						clrBtn := settingsButton(c, "ext-trans-apikey-clear", p, tx.ExtTransAPIKeyClear()).Disabled(!nodeOnline)
						clrBtn.OnClick(func() {
							a.saveTranslationAPIKeyAsync("")
						})
					}
				})
			})
			if keyErr != "" {
				ui.Text(c, keyErr).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})

		ui.Row(c.Key("ext-trans-allow-borrow-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransAllowMeshBorrowLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransAllowMeshBorrowDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			borrowVal := nodeTrans.AllowMeshBorrow
			sw := settingsSwitchKeyed(c.Key("ext-trans-allow-borrow-sw"), &borrowVal).Label(tx.ExtTransAllowMeshBorrowLabel())
			sw.OnChange(func() {
				a.commitNodeTranslationConfig(target, func(nt *kongd.NodeTranslationServiceConfig) {
					nt.AllowMeshBorrow = borrowVal
				})
				a.invalidateAllWindows()
			})
		})

		ui.Row(c.Key("ext-trans-actions")).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			testLabel := tx.ExtTransTestConnection()
			if testBusy {
				testLabel = tx.ExtTransTesting()
			}
			testBtn := settingsButton(c, "ext-trans-test-btn", p, testLabel).Disabled(testBusy || !nodeOnline)
			testBtn.OnClick(func() {
				a.testTranslationConnectionAsync()
			})
			if testMsg != "" && !testBusy {
				if testOK {
					ui.Text(c, tx.ExtTransTestOKFmt(testMsg)).FontSize(11.5).TextColor(p.Accent).SingleLine()
				} else {
					ui.Text(c, testMsg).FontSize(11.5).TextColor(p.Danger).Selectable()
				}
			}
		})
	})
}

// renderTranslationSettingsAdvancedCard renders low-frequency Phrase Translate
// options inside Settings -> Plugins & Tools -> Advanced.
func (a *app) renderTranslationSettingsAdvancedCard(c *ui.Context, p uiPalette, _ ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	tp := &prefs.Translation
	commitTrans := func() {
		a.preferencesChanged()
	}
	ui.Column(c.Key("ext-adv-card-translation")).FillWidth().Padding(10, 0).Gap(10).Children(func() {
		ui.Text(c, tx.ExtTransName()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()

		ui.Row(c.Key("ext-trans-agents-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransAgentsLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransAgentsDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			a.renderTranslationAgentsMultiSelect(c, t, p, tx, target, tp)
		})

		ui.Row(c.Key("ext-trans-mode-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransReadingModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransReadingModeDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			modeSel := tp.ReadingMode
			sel := settingsSelect(c.Key("ext-trans-mode-sel"), &modeSel, []selectOption{
				{Value: translationModeBilingual, Label: tx.ExtTransModeBilingual()},
				{Value: translationModeChinese, Label: tx.ExtTransModeChinese()},
				{Value: translationModeEnglish, Label: tx.ExtTransModeEnglish()},
			})
			sel.OnChange(func() {
				tp.ReadingMode = modeSel
				tp.normalize()
				commitTrans()
				a.invalidateAllWindows()
			})
		})

		ui.Row(c.Key("ext-trans-learn-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransLearningLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransLearningDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			learnVal := tp.LearningEnabled
			sw := settingsSwitchKeyed(c.Key("ext-trans-learn-sw"), &learnVal).Label(tx.ExtTransLearningLabel())
			sw.OnChange(func() {
				tp.LearningEnabled = learnVal
				commitTrans()
				a.invalidateAllWindows()
			})
		})
	})
}

// renderTranslationSettingsCard renders Kong's built-in Phrase Translate plugin card
// inside Settings -> Plugins & Tools -> Phrase Translate subpage.
func (a *app) renderTranslationSettingsCard(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	tp := &prefs.Translation
	commitTrans := func() {
		a.preferencesChanged()
	}
	a.renderTranslationSettingsMainCard(c, p, card)
	if !tp.Enabled {
		return
	}
	ui.Column(c.Key("ext-bundle-card-translation-prefs")).FillWidth().Padding(0, 16, 12, 16).Gap(10).Children(func() {
		ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))

		// Per-Agent (engine) default enablement multi-select dropdown
		ui.Row(c.Key("ext-trans-agents-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransAgentsLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransAgentsDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			a.renderTranslationAgentsMultiSelect(c, t, p, tx, target, tp)
		})

		// Reading Mode & Expression Learning toggles
		ui.Row(c.Key("ext-trans-mode-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransReadingModeLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransReadingModeDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			modeSel := tp.ReadingMode
			sel := settingsSelect(c.Key("ext-trans-mode-sel"), &modeSel, []selectOption{
				{Value: translationModeBilingual, Label: tx.ExtTransModeBilingual()},
				{Value: translationModeChinese, Label: tx.ExtTransModeChinese()},
				{Value: translationModeEnglish, Label: tx.ExtTransModeEnglish()},
			})
			sel.OnChange(func() {
				tp.ReadingMode = modeSel
				tp.normalize()
				commitTrans()
				a.invalidateAllWindows()
			})
		})

		ui.Row(c.Key("ext-trans-learn-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransLearningLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransLearningDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			learnVal := tp.LearningEnabled
			sw := settingsSwitchKeyed(c.Key("ext-trans-learn-sw"), &learnVal).Label(tx.ExtTransLearningLabel())
			sw.OnChange(func() {
				tp.LearningEnabled = learnVal
				commitTrans()
				a.invalidateAllWindows()
			})
		})

		if tp.LearningEnabled {
			ui.Row(c.Key("ext-trans-learn-exp-row")).FillWidth().MinHeight(32).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, tx.ExtTransLearningExpandedLabel()).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0)
				expVal := tp.LearningExpanded
				sw := settingsSwitchKeyed(c.Key("ext-trans-learn-exp-sw"), &expVal).Label(tx.ExtTransLearningExpandedLabel())
				sw.OnChange(func() {
					tp.LearningExpanded = expVal
					commitTrans()
					a.invalidateAllWindows()
				})
			})
		}

		// Upstream reference
		ui.Row(c.Key("ext-trans-ref-row")).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			srcBtn := settingsButton(c, "ext-trans-src-btn", p, tx.ExtTransReferenceRepo())
			srcBtn.OnClick(func() {
				if a.runtimeReady {
					go func() { _ = mygo.Shell.OpenExternal("https://github.com/kilingzhang/phrase") }()
				}
			})
		})
	})
}

func translationAgentActiveInPrefs(tp *TranslationPluginPreferences, engineID string) bool {
	if tp == nil {
		return true
	}
	active := tp.DefaultEnabled
	if len(tp.AgentOverrides) > 0 {
		if v, ok := tp.AgentOverrides[engineID]; ok {
			active = v
		}
	}
	return active
}

func translationAgentsSummaryLabel(tx locales.Messages, tp *TranslationPluginPreferences) (string, int) {
	enabledNames := make([]string, 0, len(translationAgentEngines))
	for _, eng := range translationAgentEngines {
		if translationAgentActiveInPrefs(tp, eng) {
			enabledNames = append(enabledNames, translationEngineDisplayLabel(eng))
		}
	}
	n := len(enabledNames)
	switch {
	case n == 0:
		return tx.ExtTransAgentsNone(), 0
	case n == len(translationAgentEngines):
		return tx.ExtTransAgentsAllFmt(strconv.Itoa(n)), n
	case n <= 2:
		return strings.Join(enabledNames, ", "), n
	default:
		return tx.ExtTransAgentsCountFmt(strconv.Itoa(n)), n
	}
}

func (a *app) renderTranslationAgentsMultiSelect(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, target string, tp *TranslationPluginPreferences) {
	_, _, _, _, selectedColor, _, segmentColor, popupColor := settingsSurfacesFor(t)
	summary, enabledCount := translationAgentsSummaryLabel(tx, tp)

	ctrlH := workspaceControlSize(c, 26)
	radius := float32(7)
	fontSize := float32(12.5)
	if usesTouchControls(c) {
		ctrlH = max(ctrlH, 40)
		radius = 9
		fontSize = 13.5
	}

	trigger := ui.ButtonBase(c.Key("ext-trans-agents-sel")).
		Role(ui.RolePopUpButton).Label(summary).Tooltip(tx.ExtTransAgentsLabel()).
		Height(ctrlH).Padding(0, 8, 0, 11).Gap(8).Radius(radius).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(156)
	fill := settingsButtonFill(t, segmentColor, touchHover(c, trigger), trigger.Pressed())
	trigger.Background(fill).Border(1, t.Text.Alpha(.12))
	applyTouchPressScale(c, trigger, 0.97, c.Preferences().ReduceMotion)
	trigger.Children(func() {
		ui.Text(c, summary).FontSize(fontSize).SingleLine().Ellipsis("…").TextColor(t.Text).Shrink(1)
		ui.Box(c).Size(18, 18).Radius(5).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
			chevronUpDown.standardView(c, t.TextMuted)
		})
	})
	trigger.OnClick(func() {
		playTouchHapticSelection(c)
		a.translation.agentsMenuOpen = !a.translation.agentsMenuOpen
		a.invalidateAllWindows()
	})

	renderItems := func(touch bool) {
		rowH := workspaceControlSize(c, 26)
		rowPadV := float32(0)
		rowPadH := float32(8)
		itemFont := float32(12.5)
		if touch {
			rowH = 44
			rowPadV = 6
			rowPadH = 12
			itemFont = 14
		}
		for _, eng := range translationAgentEngines {
			engineID := eng
			active := translationAgentActiveInPrefs(tp, engineID)
			label := translationEngineDisplayLabel(engineID)
			row := ui.ButtonBase(c.Key("ext-trans-agent-"+engineID)).
				FillWidth().MinHeight(rowH).Padding(rowPadV, rowPadH).Gap(8).Radius(6).
				AlignItems(ui.Center).Justify(ui.Start).Label(label)
			switch {
			case row.Pressed():
				row.Background(t.Text.Alpha(.10))
			case touchHover(c, row):
				row.Background(selectedColor)
			}
			row.Children(func() {
				box := ui.Box(c).Size(15, 15).Radius(4).Shrink(0).Center()
				if active {
					box.Background(p.Accent).Border(0.5, p.Accent)
					box.Children(func() {
						checkIcon.standardView(c, ui.RGB(255, 255, 255))
					})
				} else {
					box.Background(t.Text.Alpha(.04)).Border(1, t.Text.Alpha(.24))
				}
				txt := ui.Text(c, label).FontSize(itemFont).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(t.Text)
				if active {
					txt.FontWeight(500)
				}
			})
			row.OnClick(func() {
				playTouchHapticSelection(c)
				a.setTranslationAgentOverride(engineID, !active)
			})
		}
		ui.Box(c).FillWidth().Height(0.5).Margin(3, 4).Background(t.Text.Alpha(.10))
		ui.Row(c.Key("ext-trans-agents-bulk")).FillWidth().Gap(4).Padding(2, 4, 2, 4).Children(func() {
			allDisabled := enabledCount == len(translationAgentEngines)
			selAll := ui.ButtonBase(c.Key("ext-trans-agents-all")).
				Grow(1).Height(workspaceControlSize(c, 24)).Radius(6).Center().
				Label(tx.ExtTransAgentsSelectAll()).Disabled(allDisabled)
			if !allDisabled {
				if selAll.Pressed() {
					selAll.Background(t.Text.Alpha(.10))
				} else if touchHover(c, selAll) {
					selAll.Background(selectedColor)
				}
			}
			selAll.Children(func() {
				col := p.Accent
				if allDisabled {
					col = p.Muted.Alpha(.55)
				}
				ui.Text(c, tx.ExtTransAgentsSelectAll()).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
			})
			selAll.OnClick(func() {
				a.setTranslationAllAgentOverrides(true)
			})

			noneDisabled := enabledCount == 0
			clrAll := ui.ButtonBase(c.Key("ext-trans-agents-clear")).
				Grow(1).Height(workspaceControlSize(c, 24)).Radius(6).Center().
				Label(tx.ExtTransAgentsClearAll()).Disabled(noneDisabled)
			if !noneDisabled {
				if clrAll.Pressed() {
					clrAll.Background(t.Text.Alpha(.10))
				} else if touchHover(c, clrAll) {
					clrAll.Background(selectedColor)
				}
			}
			clrAll.Children(func() {
				col := p.Muted
				if noneDisabled {
					col = p.Muted.Alpha(.45)
				}
				ui.Text(c, tx.ExtTransAgentsClearAll()).FontSize(11.5).FontWeight(500).TextColor(col).SingleLine()
			})
			clrAll.OnClick(func() {
				a.setTranslationAllAgentOverrides(false)
			})
		})
	}

	if isPhoneWorkspace(c) {
		phonePopoverOrSheet(c, "ext-trans-agents-sheet", trigger, &a.translation.agentsMenuOpen, tx.ExtTransAgentsLabel(), popupColor, t.Text.Alpha(.14), nil, func(_ ui.Element, _ bool) {
			ui.Scroll(c.Key("ext-trans-agents-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(2).Children(func() {
					renderItems(true)
				})
			})
		})
		return
	}

	if !a.translation.agentsMenuOpen {
		return
	}

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("ext-trans-agents-popover")).
			Role(ui.RolePopup).Label(tx.ExtTransAgentsLabel()).
			MinWidth(210).Padding(4).Radius(9).Gap(1).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22)).
			AttachTo(trigger, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(4, 0, 0, 0).AttachEdgeMargin(8)
		applyAttachedPopoverMotion(c, panel)
		panel.Children(func() {
			renderItems(false)
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) || (panel.PressedOutside() && !trigger.Hovered() && !trigger.Pressed()) {
			a.translation.agentsMenuOpen = false
			a.invalidateAllWindows()
		}
	})
}

// renderComposerTranslationErrorBar renders ONLY the inline fail-closed error bar
// directly above the chat composer when an input translation fails, keeping resting
// composer height completely clean (the controls live in renderTranslationSideOrb).
func (a *app) renderComposerTranslationErrorBar(c *ui.Context, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || !a.prefs.Translation.Enabled || pv.transErr == "" {
		return
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild()) {
			return
		}
	}
	ui.Row(c.Key("trans-input-err-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).
		Background(p.Danger.Alpha(0.10)).Border(0.5, p.Danger.Alpha(0.30)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, tx.ChatTransInputFailedFmt(pv.transErr)).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(140).Selectable()
		retryBtn := ui.ButtonBase(c.Key("trans-input-retry-"+blk.ID)).Height(24).Padding(0, 9).Radius(6).Center().
			Background(p.SurfaceRaised).Border(0.5, p.Danger.Alpha(0.35)).Label(tx.ChatTransRetry())
		retryBtn.Children(func() {
			ui.Text(c, tx.ChatTransRetry()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		retryBtn.OnClick(func() {
			draft := pv.draft
			if strings.TrimSpace(draft) == "" {
				draft = pv.transFailedDraft
			}
			a.agentSubmitOrSteerMode(blk.ID, draft, pv.transFailedSteer)
		})

		skipBtn := ui.ButtonBase(c.Key("trans-input-skip-"+blk.ID)).Height(24).Padding(0, 9).Radius(6).Center().
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(tx.ChatTransSkipAndSend())
		skipBtn.Children(func() {
			ui.Text(c, tx.ChatTransSkipAndSend()).FontSize(11).TextColor(tones.Secondary).SingleLine()
		})
		skipBtn.OnClick(func() {
			draft := pv.draft
			if strings.TrimSpace(draft) == "" {
				draft = pv.transFailedDraft
			}
			pv.transErr = ""
			pv.transFailedDraft = ""
			a.agentSubmitOrSteerSkipTranslation(blk.ID, draft, pv.transFailedSteer)
		})
	})
}

// renderTranslationSideOrb renders the floating circular translation orb docked along
// the right edge of the chat pane, expanding a compact popover panel on click so no
// permanent toolbar clutter sits above the composer.
func (a *app) renderTranslationSideOrb(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView, effEngine string, bottomOffset float32) {
	if a == nil || blk == nil || pv == nil || !a.prefs.Translation.Enabled {
		return
	}
	sessID := blk.SessionID
	if sessID != "" {
		if sess, ok := a.agentFindSession(sessID); ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild()) {
			return
		}
	}
	active := a.translationEnabledFor(sessID, effEngine)
	scopeSrc := a.translationScopeSource(sessID, effEngine)
	agentLabel := translationEngineDisplayLabel(effEngine)
	modeLbl := translationReadingModeLabel(tx, a.prefs.Translation.ReadingMode)
	disableMotion := a.agentMotionDisabled(c)

	orbSize := float32(36)
	if usesTouchControls(c) {
		orbSize = 42
	}
	if bottomOffset < 16 {
		bottomOffset = 16
	}
	rightInset := float32(18)

	stateWord := tx.ChatTransOff()
	if active {
		stateWord = tx.ChatTransOn()
	}
	scopeTag := agentLabel
	if scopeSrc == "session" {
		scopeTag = tx.ChatTransScopeSession()
	}
	orbTip := tx.ChatTransLabel() + ": " + stateWord + " · " + scopeTag + " · " + modeLbl

	// Expanded floating popover card right above the side orb
	if pv.transScopeMenuOpen {
		// Transparent click-outside scrim inside the chat pane so tapping anywhere outside dismisses the popover.
		scrim := ui.ButtonBase(c.Key("trans-orb-scrim-" + blk.ID)).
			Absolute().Top(0).Right(0).Bottom(0).Left(0).ZIndex(26).
			Cursor(ui.CursorDefault)
		scrim.KeepFocus()
		scrim.OnClick(func() {
			pv.transScopeMenuOpen = false
			a.invalidateAllWindows()
		})

		pop := ui.Column(c.Key("trans-orb-popover-"+blk.ID)).
			Absolute().Right(rightInset).Bottom(bottomOffset+orbSize+10).ZIndex(28).
			Width(276).Padding(12, 14).Radius(14).Gap(10)
		a.applyPillSurfaceSolid(pop, c, p, 14, false, false)
		pop.Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.38, 0.14)))
		pop.Children(func() {
			// Header: plugin name + unambiguous current-session status
			ui.Column(c.Key("trans-pop-hdr-" + blk.ID)).FillWidth().Gap(3).Children(func() {
				ui.Text(c, tx.ExtTransName()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				statusDotCol := tones.Tertiary.Alpha(0.55)
				statusTextCol := tones.Tertiary
				statusText := tx.ChatTransStatusSessionOff()
				if active {
					statusDotCol = p.Accent
					statusTextCol = tones.Secondary
					statusText = tx.ChatTransStatusSessionOnFmt(modeLbl)
				}
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(statusDotCol).Shrink(0)
					ui.Text(c, statusText).FontSize(11).FontWeight(mapBoolInt(active, 500, 400)).TextColor(statusTextCol).SingleLine().Ellipsis("…")
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.75))

			// Reading Mode 3-way segmented selector (softly dimmed when current session is off)
			modeBar := ui.Row(c.Key("trans-pop-modes-"+blk.ID)).FillWidth().Padding(2).Radius(8).
				Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder.Alpha(0.6)).Gap(2)
			if !active {
				modeBar.Opacity(0.45)
			}
			modeBar.Children(func() {
				modes := []struct {
					val   string
					label string
				}{
					{translationModeBilingual, tx.ExtTransModeBilingual()},
					{translationModeChinese, tx.ExtTransModeChinese()},
					{translationModeEnglish, tx.ExtTransModeEnglish()},
				}
				for _, m := range modes {
					modeVal := m.val
					selected := a.prefs.Translation.ReadingMode == modeVal
					seg := ui.ButtonBase(c.Key("trans-mode-" + modeVal + "-" + blk.ID)).
						Grow(1).Height(24).Radius(6).Center().Label(m.label)
					fg := tones.Secondary
					if selected {
						seg.Background(p.SurfaceRaised).Border(0.5, tones.CardBorder)
						fg = p.Text
					}
					seg.Children(func() {
						ui.Text(c, m.label).FontSize(11).FontWeight(mapBoolInt(selected, 600, 400)).TextColor(fg).SingleLine()
					})
					seg.OnClick(func() {
						a.prefs.Translation.ReadingMode = modeVal
						a.prefs.Translation.normalize()
						a.preferencesChanged()
						a.invalidateAllWindows()
					})
				}
			})

			// Toggle switch rows: each switch states its exact scope explicitly.
			ui.Column(c.Key("trans-pop-switches-" + blk.ID)).FillWidth().Gap(9).Children(func() {
				agentOnVal := a.translationAgentEnabled(effEngine)
				if sessID != "" {
					activeVal := active
					sessLbl := tx.ChatTransSessionToggleLabel()
					ui.Row(c.Key("trans-session-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
						AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
						ui.Text(c, sessLbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						toggleSw := settingsSwitchKeyed(c.Key("trans-toggle-"+blk.ID), &activeVal).
							Label(sessLbl).Shrink(0)
						toggleSw.OnChange(func() {
							if activeVal == a.translationAgentEnabled(effEngine) {
								a.clearTranslationSessionOverride(sessID)
							} else {
								a.setTranslationSessionOverride(sessID, activeVal)
							}
						})
					})
				}

				agLbl := tx.ChatTransScopeAgentDefaultFmt(agentLabel)
				ui.Row(c.Key("trans-scope-agent-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, agLbl).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					agSw := settingsSwitchKeyed(c.Key("trans-scope-agent-"+blk.ID), &agentOnVal).
						Label(agLbl).Shrink(0)
					agSw.OnChange(func() {
						a.setTranslationAgentOverride(effEngine, agentOnVal)
						if sessID != "" && a.translationScopeSource(sessID, effEngine) == "session" && a.translationEnabledFor(sessID, effEngine) == agentOnVal {
							a.clearTranslationSessionOverride(sessID)
						}
					})
				})

				learnVal := a.prefs.Translation.LearningEnabled
				ui.Row(c.Key("trans-learn-row-" + blk.ID)).FillWidth().MinHeight(24).Gap(10).
					AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
					ui.Text(c, tx.ExtTransLearningLabel()).FontSize(12).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					learnSw := settingsSwitchKeyed(c.Key("trans-learn-"+blk.ID), &learnVal).
						Label(tx.ExtTransLearningLabel()).Shrink(0)
					learnSw.OnChange(func() {
						a.prefs.Translation.LearningEnabled = learnVal
						a.preferencesChanged()
						a.invalidateAllWindows()
					})
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.65))

			// Footer: quiet Settings shortcut row
			setBtn := ui.ButtonBase(c.Key("trans-settings-"+blk.ID)).
				FillWidth().Height(26).Padding(0, 4).Radius(7).
				Justify(ui.Start).AlignItems(ui.Center).Gap(6).Label(tx.ChatTransSettings())
			setFg := tones.Secondary
			if touchHover(c, setBtn) || setBtn.Pressed() {
				setBtn.Background(p.SurfaceSubtle)
				setFg = p.Text
			}
			setBtn.Children(func() {
				settingsIcon.standardView(c, setFg)
				ui.Text(c, tx.ChatTransSettings()).FontSize(12).TextColor(setFg).SingleLine()
			})
			setBtn.OnClick(func() {
				pv.transScopeMenuOpen = false
				a.openSettingsCategory("tools")
			})
		})
	}

	// Floating circular side orb button
	orb := ui.ButtonBase(c.Key("trans-orb-"+blk.ID)).
		Absolute().Right(rightInset).Bottom(bottomOffset).ZIndex(27).
		Size(orbSize, orbSize).Radius(orbSize / 2).Center().
		Label(orbTip).Tooltip(orbTip)
	orb.KeepFocus()
	a.applyPillSurfaceSolid(orb, c, p, orbSize/2, orb.Hovered(), orb.Pressed())
	if pv.transErr != "" {
		orb.Border(1, p.Danger.Alpha(0.65))
	} else if active {
		orb.Border(0.75, p.Accent.Alpha(mapBoolFloat(t.Dark, 0.50, 0.42)))
	}
	orb.Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.34, 0.12)))
	if orb.Pressed() && !disableMotion {
		orb.Scale(0.93, 0.93)
	}
	orb.Children(func() {
		if pv.transBusy {
			renderPixelOrbitSpinner(c, 15, t.Dark, p, disableMotion)
		} else {
			fg := tones.Secondary
			if active {
				fg = p.Accent
			}
			globeIcon.standardView(c, fg)
		}
		// Compact status indicator dot on top-right edge of the orb
		if pv.transErr != "" || active {
			dotCol := p.Accent
			if pv.transErr != "" {
				dotCol = p.Danger
			}
			ui.Box(c).Absolute().Top(3).Right(3).Size(7, 7).Radius(3.5).
				Background(dotCol).Border(1, p.SurfaceRaised).IgnoreInput(true)
		}
	})
	orb.OnClick(func() {
		a.touchHapticLight(c)
		pv.transScopeMenuOpen = !pv.transScopeMenuOpen
		a.invalidateAllWindows()
	})
}

func mapBoolInt(b bool, tVal, fVal int) int {
	if b {
		return tVal
	}
	return fVal
}

func (a *app) itemTranslationOverlay(item *agentRenderItem) *agentsvc.TurnItemOverlay {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || item.ExtensionOverlays == nil {
		return nil
	}
	return item.ExtensionOverlays[translationPluginID]
}

// persistedUserTranslationOverlay returns a stored user_translation overlay even when
// the translation plugin is currently disabled or MeshProfile has not finished loading,
// so historical user bubbles never hide what the user actually wrote behind English text.
func persistedUserTranslationOverlay(item *agentRenderItem) *agentsvc.TurnItemOverlay {
	if item == nil || item.ExtensionOverlays == nil {
		return nil
	}
	ov := item.ExtensionOverlays[translationPluginID]
	if ov == nil || ov.OriginalText == "" {
		return nil
	}
	return ov
}

// userBubbleDisplayText returns the primary text to show in a user bubble:
// original Chinese in Bilingual/Chinese mode (or whenever translation is disabled),
// or translated English when translation is enabled in English-only mode.
func (a *app) userBubbleDisplayText(item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	ov := persistedUserTranslationOverlay(item)
	if ov == nil {
		return restoreAssistantCitationsInPrompt(item.Text)
	}
	if a != nil && a.prefs.Translation.Enabled && a.prefs.Translation.ReadingMode == translationModeEnglish {
		return restoreAssistantCitationsInPrompt(item.Text)
	}
	return restoreAssistantCitationsInPrompt(ov.OriginalText)
}

func isListMarkerOnlyLine(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	switch trimmed {
	case "-", "*", "+":
		return true
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c >= '0' && c <= '9' {
			continue
		}
		return i > 0 && (c == '.' || c == ')') && i == len(trimmed)-1
	}
	return false
}

// stripPromptReferencesForSubtext removes embedded citation cards and session
// reference chips (already rendered as rich cards above) so the plain-text
// translation subtext never dumps raw kong-citation:// or <session_reference> payloads.
func stripPromptReferencesForSubtext(raw string) string {
	text := restoreAssistantCitationsInPrompt(raw)
	if open := strings.LastIndex(text, "\n\n<"+assistantCitationProviderTag+">"); open >= 0 {
		text = text[:open]
	}
	refs := collectAgentPromptReferences(text)
	if len(refs) == 0 {
		return strings.TrimSpace(text)
	}
	hadRefOnLine := make(map[int]bool)
	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	lineIdx := 0
	for _, ref := range refs {
		seg := text[cursor:ref.start]
		lineIdx += strings.Count(seg, "\n")
		b.WriteString(seg)
		hadRefOnLine[lineIdx] = true
		cursor = ref.end
	}
	b.WriteString(text[cursor:])

	lines := strings.Split(b.String(), "\n")
	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		if hadRefOnLine[i] && isListMarkerOnlyLine(line) {
			continue
		}
		kept = append(kept, strings.TrimRight(line, " \t\r"))
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return out
}

// renderUserTranslationSubtext renders the dimmed English prompt line beneath a
// translated user message when reading in Bilingual or Chinese mode.
func (a *app) renderUserTranslationSubtext(c *ui.Context, tones agentTones, tx locales.Messages, item *agentRenderItem, sidebarPreview bool) {
	if sidebarPreview || item == nil {
		return
	}
	ov := a.itemTranslationOverlay(item)
	if ov == nil || ov.OriginalText == "" || a.prefs.Translation.ReadingMode == translationModeEnglish {
		return
	}
	sent := stripPromptReferencesForSubtext(item.Text)
	orig := stripPromptReferencesForSubtext(ov.OriginalText)
	if sent == "" || sent == orig {
		return
	}
	ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+sent).FontSize(11.5).LineHeight(1.45).TextColor(tones.Tertiary)
}

// assistantDisplayTextForRender computes the primary Markdown text for an assistant or
// commentary item according to the active reading mode and optional expression highlighting.
func (a *app) assistantDisplayTextForRender(item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	ov := a.itemTranslationOverlay(item)
	if ov == nil {
		return item.Text
	}
	mode := a.prefs.Translation.ReadingMode
	if mode == translationModeChinese && (ov.Status == "ready" || ov.Status == "translating") && strings.TrimSpace(ov.Translated) != "" {
		return ov.Translated
	}
	if a.prefs.Translation.LearningEnabled && len(ov.Phrases) > 0 && mode != translationModeChinese {
		cacheKey := agentItemKey(item)
		a.translation.mu.Lock()
		if ent, ok := a.translation.highlightCache[cacheKey]; ok &&
			ent.textLen == len(item.Text) && ent.updatedAtMs == ov.UpdatedAtMs && ent.phraseCount == len(ov.Phrases) {
			a.translation.mu.Unlock()
			return ent.highlighted
		}
		a.translation.mu.Unlock()

		phrases := make([]translate.Phrase, 0, len(ov.Phrases))
		for _, p := range ov.Phrases {
			phrases = append(phrases, translate.Phrase{
				Expression: p.Expression,
				Meaning:    p.Meaning,
				Example:    p.Example,
			})
		}
		highlighted := translate.HighlightExpressions(item.Text, phrases)
		a.translation.mu.Lock()
		if a.translation.highlightCache == nil {
			a.translation.highlightCache = make(map[string]translationHighlightCacheEntry)
		}
		if len(a.translation.highlightCache) > 256 {
			a.translation.highlightCache = make(map[string]translationHighlightCacheEntry)
		}
		a.translation.highlightCache[cacheKey] = translationHighlightCacheEntry{
			textLen:     len(item.Text),
			updatedAtMs: ov.UpdatedAtMs,
			phraseCount: len(ov.Phrases),
			highlighted: highlighted,
		}
		a.translation.mu.Unlock()
		return highlighted
	}
	return item.Text
}

// renderHoverTranslateActionButton renders an on-demand Translate ghost action inside
// the message hover action bar for untranslated historical assistant/commentary items.
func (a *app) renderHoverTranslateActionButton(
	c *ui.Context,
	tones agentTones,
	p uiPalette,
	tx locales.Messages,
	sessID, engine string,
	sv *agentSessionView,
	item *agentRenderItem,
	disableMotion bool,
) {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || !item.Completed || item.Status == "running" {
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	if a.itemTranslationOverlay(item) != nil {
		return
	}
	if sessID == "" || !a.translationEnabledFor(sessID, engine) || !translate.ShouldTranslateReply(item.Text) {
		return
	}
	itemKey := agentItemKey(item)
	_, btnH := turnFooterActionSize(c)
	btn := ui.ButtonBase(c.Key("tr-hist-btn-"+itemKey)).Height(btnH).Padding(0, 7).Radius(btnH / 2).Center().
		Label(tx.ChatTransActionTranslate()).Tooltip(tx.ChatTransActionTranslate())
	styleTurnGhostAction(c, btn, p, false, disableMotion)
	fg := tones.Secondary
	if touchHover(c, btn) || btn.Pressed() {
		fg = p.Text
	}
	btn.Children(func() {
		ui.Text(c, tx.ChatTransActionTranslate()).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
	})
	btn.OnClick(func() {
		a.requestItemTranslation(sessID, engine, sv, item, true)
	})
}

// renderAssistantTranslationOverlay renders the non-polluting translation section,
// loading/error retry controls, and collapsible expressions card beneath an assistant
// or commentary message.
func (a *app) renderAssistantTranslationOverlay(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	pv *agentPaneView,
	blockID string,
	sv *agentSessionView,
	item *agentRenderItem,
	mdOpts *markdown.Options,
) {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || !item.Completed || item.Status == "running" {
		return
	}
	if item.Kind != "assistant" && item.Kind != "commentary" {
		return
	}
	sessID := ""
	engine := ""
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
		sessID = blk.SessionID
		engine = a.effectivePaneEngine(blk, pv)
	}
	itemKey := agentItemKey(item)
	ov := a.itemTranslationOverlay(item)
	mode := a.prefs.Translation.ReadingMode

	if ov == nil {
		return
	}

	if ov.Status == "translating" {
		if mode != translationModeEnglish {
			streamText := strings.TrimSpace(ov.ReadingText)
			if streamText == "" {
				streamText = strings.TrimSpace(ov.Translated)
			}
			if streamText != "" && mode == translationModeBilingual {
				ui.Column(c.Key("tr-stream-"+itemKey)).FillWidth().MinWidth(0).Padding(8, 0, 2, 0).Gap(6).Children(func() {
					ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
					ui.Text(c, tx.ChatTransTranslationHeading()).FontSize(11.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
					workbench.RenderMarkdown(c, streamText, mdOpts, true)
				})
			}
			ui.Row(c.Key("tr-loading-"+itemKey)).Padding(6, 0, 2, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				renderPixelOrbitSpinner(c, 11, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
				ui.Text(c, tx.ChatTransTranslating()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
			})
		}
		return
	}

	if ov.Status == "error" {
		ui.Row(c.Key("tr-err-"+itemKey)).FillWidth().Margin(6, 0, 4, 0).Padding(8, 10).Radius(10).
			Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.25)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, tx.ChatTransInputFailedFmt(ov.Error)).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(120).Selectable()
			retryBtn := ui.ButtonBase(c.Key("tr-retry-"+itemKey)).Height(24).Padding(0, 9).Radius(6).Center().
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Label(tx.ChatTransRetry())
			retryBtn.Children(func() {
				ui.Text(c, tx.ChatTransRetry()).FontSize(11).TextColor(p.Text).SingleLine()
			})
			retryBtn.OnClick(func() {
				a.requestItemTranslation(sessID, engine, sv, item, true)
			})
		})
		return
	}

	if ov.Status == "ready" && mode == translationModeBilingual {
		bodyText := strings.TrimSpace(ov.ReadingText)
		if bodyText == "" {
			bodyText = strings.TrimSpace(ov.Translated)
		}
		if bodyText != "" {
			trCol := ui.Column(c.Key("tr-bilingual-"+itemKey)).FillWidth().MinWidth(0).Padding(8, 0, 2, 0).Gap(6)
			trCol.Children(func() {
				ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
				ui.Text(c, tx.ChatTransTranslationHeading()).FontSize(11.5).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
				trMdEl := workbench.RenderMarkdown(c, bodyText, mdOpts, false)
				if pv != nil && item.Kind == "assistant" {
					if pv.citationMessageIDs == nil {
						pv.citationMessageIDs = make(map[uint64]string)
					}
					pv.citationMessageIDs[trMdEl.ID()] = item.ID
					if pv.citationMessageElementIDs == nil {
						pv.citationMessageElementIDs = make(map[string][]uint64)
					}
					pv.citationMessageElementIDs[item.ID] = append(pv.citationMessageElementIDs[item.ID], trMdEl.ID())
					a.renderAgentCitationHighlight(c, p, pv, item.ID, trMdEl.ID(), trCol)
				}
			})
		}
	}

	if ov.Status == "ready" && a.prefs.Translation.LearningEnabled && len(ov.Phrases) > 0 {
		a.renderTranslationExpressionsCard(c, t, p, tones, tx, pv, itemKey, ov.Phrases)
	}
}

func (a *app) renderTranslationExpressionsCard(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	pv *agentPaneView,
	itemKey string,
	phrases []agentsvc.TranslationPhrase,
) {
	expanded := a.prefs.Translation.LearningExpanded
	if pv != nil && pv.transExprExpanded != nil {
		if v, ok := pv.transExprExpanded[itemKey]; ok {
			expanded = v
		}
	}
	hdr := tx.ChatTransExpressionsFmt(strconv.Itoa(len(phrases)))
	cardBg := tones.CardBg.Alpha(mapBoolFloat(t.Dark, 0.72, 0.56))
	ui.Column(c.Key("tr-expr-"+itemKey)).FillWidth().MinWidth(0).Padding(10, 0, 6, 0).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			toggleBtn := ui.ButtonBase(c.Key("tr-expr-toggle-"+itemKey)).
				Height(22).Padding(0, 6, 0, 0).Radius(6).Gap(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Label(hdr)
			hdrCol := tones.Secondary
			if toggleBtn.Pressed() {
				toggleBtn.Background(p.Pressed)
				hdrCol = p.Text
			} else if touchHover(c, toggleBtn) {
				toggleBtn.Background(p.Hover)
				hdrCol = p.Text
			}
			rot := float32(0)
			if expanded {
				rot = 90
			}
			toggleBtn.Children(func() {
				ui.Text(c, hdr).FontSize(12).FontWeight(500).TextColor(hdrCol).SingleLine()
				renderAgentDisclosureChevron(c, 10, 0.78, rot, hdrCol)
			})
			toggleBtn.OnClick(func() {
				if pv != nil {
					if pv.transExprExpanded == nil {
						pv.transExprExpanded = make(map[string]bool)
					}
					pv.transExprExpanded[itemKey] = !expanded
				}
				a.invalidateAllWindows()
			})
		})

		if !expanded {
			ui.Row(c.Key("tr-expr-summary-" + itemKey)).FillWidth().MinWidth(0).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
				for idx, ph := range phrases {
					if idx > 0 {
						ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine()
					}
					ui.Text(c, ph.Expression).FontSize(12).FontWeight(500).LineHeight(1.45).TextColor(p.Accent)
				}
			})
		} else {
			ui.Column(c.Key("tr-expr-list-"+itemKey)).FillWidth().MinWidth(0).Padding(10, 14).Radius(10).
				Background(cardBg).Border(0.5, tones.CardBorder.Alpha(0.75)).Gap(9).Children(func() {
				for idx, ph := range phrases {
					if idx > 0 {
						ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
					}
					ui.Column(c.Key("tr-expr-row-" + itemKey + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(3).Children(func() {
						ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, ph.Expression).FontSize(12.5).FontWeight(600).LineHeight(1.4).TextColor(p.Accent)
							ui.Text(c, "·").FontSize(12).TextColor(tones.Tertiary).SingleLine()
							ui.Text(c, ph.Meaning).FontSize(12).LineHeight(1.45).TextColor(tones.Secondary)
						})
						ui.Text(c, ph.Example).FontSize(12).LineHeight(1.48).TextColor(tones.Tertiary).Selectable()
					})
				}
			})
		}
	})
}

// builtInTranslateSelectionAction registers the Phrase Translate plugin's
// on-demand "Translate" action into Kong's floating chat text-selection card.
func builtInTranslateSelectionAction(a *app, tx locales.Messages, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
	if a == nil || !a.prefs.Translation.Enabled || strings.TrimSpace(sel.Text) == "" {
		return nil
	}
	label := tx.ChatTransActionTranslate()
	return &chatSelectionAction{
		ID:       "translate",
		PluginID: translationPluginID,
		Label:    label,
		Tooltip:  label,
		Icon:     &globeIcon,
		Accent:   false,
		Order:    20,
		OnInvoke: func(c *ui.Context, blk *UIBlock, pv *agentPaneView, sel chatSelectionContext) {
			anchor := sel.Bounds
			if pv != nil {
				chatCol := c.Resolve(pv.chatColHandle)
				if (anchor.W <= 0 || anchor.H <= 0) && chatCol.Valid() {
					if b, ok := chatCol.SelectionBounds(); ok {
						anchor = b
					}
				}
				a.clearCitationSelectionFor(pv)
				if chatCol.Valid() {
					chatCol.ClearSelection()
				}
				targetNodeID := a.selectionTranslationTargetNode(blk, pv, sel.SessionID)
				a.startSelectionTranslationForNode(targetNodeID, pv, sel.Text, anchor)
				c.Invalidate()
				return
			}
			if sel.Clear != nil {
				sel.Clear()
			}
			targetBlk := blk
			if targetBlk == nil {
				targetBlk = sel.OwnerChat
			}
			if targetBlk == nil && sel.BlockID != "" {
				targetBlk = a.ensureLayout().Blocks[sel.BlockID]
			}
			targetNodeID := a.selectionTranslationTargetNode(targetBlk, nil, sel.SessionID)
			a.startPanelSelectionTranslationForNode(targetNodeID, sel.BlockID, sel.Text, anchor)
			c.Invalidate()
		},
	}
}

func (a *app) renderSelectionTranslationPopup(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	blk *UIBlock,
	pv *agentPaneView,
	host ui.Element,
) {
	if pv == nil || pv.transSelectionPopup == nil {
		return
	}
	pop := pv.transSelectionPopup
	a.renderSelectionTranslationPopupWith(
		c, t, p, tones, tx, blk.ID, pop, host,
		func() {
			pop.cancelStream()
			pv.transSelectionPopup = nil
			c.Invalidate()
		},
		func() {
			targetNodeID := pop.targetNodeID
			if targetNodeID == "" {
				targetNodeID = a.selectionTranslationTargetNode(blk, pv, "")
			}
			a.startSelectionTranslationForNode(targetNodeID, pv, pop.sourceText, pop.anchor)
		},
	)
}

func (a *app) renderSelectionTranslationPopupWith(
	c *ui.Context,
	t *ui.Theme,
	p uiPalette,
	tones agentTones,
	tx locales.Messages,
	keyID string,
	pop *agentTranslationSelectionPopup,
	host ui.Element,
	dismiss func(),
	retry func(),
) {
	if pop == nil {
		return
	}
	surf := a.agentSurfaces(t, p)
	bg := p.SurfaceRaised
	bg.A = 255
	disableMotion := a.agentMotionDisabled(c)
	dirBadge := "EN → 中文"
	if pop.direction == "zh_to_en" {
		dirBadge = "中文 → EN"
	}

	renderBody := func() {
		// Header: globe + plugin name + direction pill + Copy + Close
		ui.Row(c.Key("sel-tr-hdr-" + keyID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			globeIcon.standardView(c, p.Accent)
			ui.Text(c, tx.ExtTransName()).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
			ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, dirBadge).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
			})
			ui.Box(c).Grow(1)
			if !pop.loading && pop.translation != "" {
				copied := !pop.copiedUntil.IsZero() && c.Now().Before(pop.copiedUntil)
				copyLbl := tx.ServerCopy()
				if copied {
					copyLbl = tx.ServerCopied()
				}
				copyBtn := ui.ButtonBase(c.Key("sel-tr-copy-"+keyID)).
					Height(24).Padding(0, 8).Radius(6).Gap(4).Center().Shrink(0).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
					Label(copyLbl).Tooltip(copyLbl)
				copyBtn.Children(func() {
					if copied {
						checkIcon.standardView(c, p.Accent)
					} else {
						copyIcon.standardView(c, tones.Secondary)
					}
					ui.Text(c, copyLbl).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
				copyBtn.OnClick(func() {
					c.Services().WriteClipboard(pop.translation)
					pop.copiedUntil = c.Now().Add(1800 * time.Millisecond)
					a.invalidateAllWindows()
				})
			}
			closeBtn := ui.ButtonBase(c.Key("sel-tr-close-"+keyID)).
				Size(24, 24).Radius(6).Center().Shrink(0).
				Label(tx.UsageClose()).Tooltip(tx.UsageClose())
			if closeBtn.Pressed() {
				closeBtn.Background(p.Pressed)
			} else if closeBtn.Hovered() {
				closeBtn.Background(p.Hover)
			}
			closeBtn.Children(func() {
				closeIcon.standardView(c, tones.Secondary)
			})
			closeBtn.OnClick(dismiss)
		})

		// Selected source excerpt
		ui.Row(c.Key("sel-tr-src-"+keyID)).FillWidth().Padding(6, 8).Radius(7).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder.Alpha(0.75)).Gap(7).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(2).Radius(1).Background(p.Accent.Alpha(0.45)).Shrink(0)
			ui.Text(c, pop.sourceText).FontSize(12).LineHeight(1.4).TextColor(tones.Secondary).
				MaxLines(3).Ellipsis("…").Grow(1).MinWidth(0)
		})

		// Translation result / live streaming / error (scrollable for long selections)
		if pop.errText != "" && !pop.loading {
			ui.Row(c.Key("sel-tr-err-" + keyID)).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, pop.errText).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(120).Selectable()
				retryBtn := ui.ButtonBase(c.Key("sel-tr-retry-"+keyID)).
					Height(24).Padding(0, 9).Radius(6).Center().Shrink(0).
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(tx.ChatTransRetry())
				retryBtn.Children(func() {
					ui.Text(c, tx.ChatTransRetry()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
				})
				retryBtn.OnClick(retry)
			})
		} else {
			if pop.translation != "" {
				ui.Scroll(c.Key("sel-tr-scroll-" + keyID)).FillWidth().MinWidth(0).MaxHeight(320).Children(func() {
					ui.Column(c).FillWidth().MinWidth(0).Gap(8).Children(func() {
						ui.Text(c, pop.translation).
							FontSize(a.contentFontSize()).LineHeight(a.proseLineHeight()).
							TextColor(p.Text).FillWidth().MinWidth(0).Selectable()
						if !pop.loading && len(pop.phrases) > 0 {
							cardBg := tones.CardBg.Alpha(mapBoolFloat(t.Dark, 0.72, 0.56))
							ui.Column(c.Key("sel-tr-phrases-"+keyID)).FillWidth().MinWidth(0).Margin(4, 0, 0, 0).Padding(9, 11).Radius(9).
								Background(cardBg).Border(0.5, tones.CardBorder.Alpha(0.75)).Gap(7).Children(func() {
								ui.Text(c, tx.ChatTransExpressionsFmt(strconv.Itoa(len(pop.phrases)))).
									FontSize(11.5).FontWeight(500).TextColor(tones.Secondary)
								for idx, ph := range pop.phrases {
									if idx > 0 {
										ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.55))
									}
									ui.Column(c.Key("sel-tr-ph-" + keyID + "-" + strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(2).Children(func() {
										ui.Row(c).FillWidth().Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
											ui.Text(c, ph.Expression).FontSize(12).FontWeight(600).LineHeight(1.4).TextColor(p.Accent)
											if strings.TrimSpace(ph.Meaning) != "" {
												ui.Text(c, "·").FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
												ui.Text(c, ph.Meaning).FontSize(11.5).LineHeight(1.45).TextColor(tones.Secondary)
											}
										})
										if strings.TrimSpace(ph.Example) != "" {
											ui.Text(c, ph.Example).FontSize(11.5).LineHeight(1.45).TextColor(tones.Tertiary).Selectable()
										}
									})
								}
							})
						}
					})
				})
			}
			if pop.loading {
				ui.Row(c.Key("sel-tr-loading-"+keyID)).FillWidth().Padding(2, 0).Gap(8).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 13, t.Dark, p, disableMotion)
					ui.Text(c, tx.ChatTransTranslating()).FontSize(12).TextColor(tones.Secondary).SingleLine()
				})
			}
		}
	}

	if a.viewport.IsCompactOrShort() || a.viewport.KeyboardOpen {
		dialogOpen := true
		ui.DialogBase(c.Key("sel-tr-dialog-"+keyID), &dialogOpen, func(backdrop, panel ui.Element) {
			backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
			sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 420)
			card := panel.Column().
				Role(ui.RolePopup).Label(tx.ExtTransName()).
				Gap(8).Background(bg).
				Shadow(0, 5, 18, 0, ui.RGBA(0, 0, 0, 0.22)).Clip()
			a.styleAdaptiveDialogPanel(c, card, sheet, surf.PopoverBorder, 12, 12, 12, 12)
			if a.bindAdaptiveSheetGesture(c, "sel-tr-dialog-"+keyID, sheet, nil, dismiss, backdrop, card, 0.36, surf.PopoverBorder) {
				return
			}
			card.Children(renderBody)
			c.OnWindowShortcut(0, ui.KeyEscape, dismiss)
		})
		if !dialogOpen {
			dismiss()
		}
		return
	}

	bounds := host.Bounds()
	anchor := pop.anchor
	if anchor.W <= 0 || anchor.H <= 0 {
		anchor = bounds
	}
	marker := ui.Box(c.Key("sel-tr-anchor-"+keyID)).
		Size(max(1, anchor.W), max(1, anchor.H)).Absolute().
		Left(anchor.X - bounds.X).Top(anchor.Y - bounds.Y).IgnoreInput(true)

	ui.Overlay(c, func() {
		card := ui.Column(c.Key("sel-tr-popover-"+keyID)).
			Role(ui.RolePopup).Label(tx.ExtTransName()).
			Width(400).MaxWidthPercent(92).
			Padding(12).Radius(12).Gap(8).
			Background(bg).Border(0.5, surf.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, mapBoolFloat(t.Dark, 0.38, 0.16))).
			AttachTo(marker, ui.AnchorBottomStart, ui.AnchorTopStart).Margin(6, 0).AttachEdgeMargin(10)
		card.Children(renderBody)
		if card.OverlayShortcut(0, ui.KeyEscape) || card.PressedOutside() {
			dismiss()
		}
	})
}
