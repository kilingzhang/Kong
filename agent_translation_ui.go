package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
	"time"
)

func translationEngineDisplayLabel(engine string) string {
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

func translationReadingModeLabel(tx locales.Messages, mode string) string {
	switch mode {
	case prefs.TranslationModeChinese:
		return tx.ExtTransModeChinese()
	case prefs.TranslationModeEnglish:
		return tx.ExtTransModeEnglish()
	default:
		return tx.ExtTransModeBilingual()
	}
}

func (a *app) ensureTranslationSettingsDrafts(target string, prefs *prefs.Preferences) {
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

	a.subsystems.translation.mu.Lock()
	targetChanged := !a.subsystems.translation.draftsInitialized || a.subsystems.translation.draftsTargetID != target
	becameLoaded := ncLoaded && !a.subsystems.translation.draftsPrefsLoaded
	baseSyncedExternally := wantBase != a.subsystems.translation.draftsSyncedBaseURL && a.subsystems.translation.baseURLDraft == a.subsystems.translation.draftsSyncedBaseURL
	modelSyncedExternally := wantModel != a.subsystems.translation.draftsSyncedModel && a.subsystems.translation.modelDraft == a.subsystems.translation.draftsSyncedModel
	if targetChanged || becameLoaded {
		a.subsystems.translation.draftsInitialized = true
		a.subsystems.translation.draftsTargetID = target
		a.subsystems.translation.draftsPrefsLoaded = ncLoaded
		a.subsystems.translation.baseURLDraft = wantBase
		a.subsystems.translation.modelDraft = wantModel
		a.subsystems.translation.draftsSyncedBaseURL = wantBase
		a.subsystems.translation.draftsSyncedModel = wantModel
		a.subsystems.translation.hasAPIKey = nc.Translation.HasAPIKey
		if targetChanged {
			a.subsystems.translation.testProbe.models = nil
			a.subsystems.translation.testProbe.modelsErr = ""
			a.subsystems.translation.autoResolvedBase = ""
			a.subsystems.translation.autoResolvedModel = ""
			a.subsystems.translation.testProbe.testOK = false
			a.subsystems.translation.testProbe.testMsg = ""
			a.subsystems.translation.apiKeyDraft = ""
			a.subsystems.translation.apiKeyErr = ""
			a.subsystems.translation.cacheState = translationCacheUIState{targetID: target}
		}
	} else {
		if baseSyncedExternally {
			a.subsystems.translation.baseURLDraft = wantBase
			a.subsystems.translation.draftsSyncedBaseURL = wantBase
		}
		if modelSyncedExternally {
			a.subsystems.translation.modelDraft = wantModel
			a.subsystems.translation.draftsSyncedModel = wantModel
		}
		if ncLoaded {
			a.subsystems.translation.hasAPIKey = nc.Translation.HasAPIKey
		}
	}
	shouldLoadModels := prefs.Translation.Enabled && len(a.subsystems.translation.testProbe.models) == 0 && !a.subsystems.translation.testProbe.modelsLoading && a.subsystems.translation.testProbe.modelsErr == "" && a.winLifecycle.runtimeReady && a.hasControlBackendFor(target)
	a.subsystems.translation.mu.Unlock()
	if !ncLoaded && a.winLifecycle.runtimeReady && a.hasControlBackendFor(target) {
		a.loadTranslationAPIKeyAsync()
	}
	if shouldLoadModels {
		a.refreshTranslationModelsAsync()
	}
}

// renderTranslationSummaryRow renders a single compact row for Phrase Translate
// on the Plugins & Tools main page, drilling down into plugin_translation.
func (a *app) renderTranslationSummaryRow(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefDoc := &a.prefs
	tp := &prefDoc.Translation
	isLocal := target == localServerID
	commitTrans := func() {
		a.preferencesChanged()
	}
	a.ensureTranslationSettingsDrafts(target, prefDoc)

	a.subsystems.translation.mu.Lock()
	modelsLen := len(a.subsystems.translation.testProbe.models)
	a.subsystems.translation.mu.Unlock()

	ui.Row(c.Key("ext-bundle-card-translation")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, tx.ExtTransName()).FontSize(13).TextColor(p.Text).SingleLine()
				kit.SettingsTagBadge(c, p, tx.ExtTransBuiltinBadge())
			})
			ui.Text(c, tx.ExtTransSummary()).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			enabledVal := tp.Enabled
			sw := kit.SettingsSwitchKeyed(c.Key("ext-enable-sw-translation"), &enabledVal).Label(tx.ExtPluginEnable())
			sw.OnChange(func() {
				tp.Enabled = enabledVal
				tp.Normalize()
				commitTrans()
				if isLocal && enabledVal && modelsLen == 0 && a.winLifecycle.runtimeReady {
					a.refreshTranslationModelsAsync()
				}
				a.invalidateAllWindows()
			})
			cfgBtn := kit.SettingsButton(c, "ext-config-btn-translation", p, tx.ToolsConfigureAction())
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
type translationSettingsCardState struct {
	target        string
	nodeTrans     kongproto.NodeTranslationServiceConfig
	hasKey        bool
	keyErr        string
	models        []string
	modelsLoading bool
	modelsErr     string
	autoModel     string
	nodeOnline    bool
}

func (a *app) renderTranslationSettingsMainCard(c *ui.Context, p kit.Palette, _ ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	target := a.effectiveSettingsTarget()
	prefDoc := &a.prefs
	tp := &prefDoc.Translation
	nc, _ := a.nodeConfigFor(target)
	nodeTrans := nc.Translation
	a.ensureTranslationSettingsDrafts(target, prefDoc)

	a.subsystems.translation.mu.Lock()
	st := translationSettingsCardState{
		target:        target,
		nodeTrans:     nodeTrans,
		hasKey:        a.subsystems.translation.hasAPIKey || nodeTrans.HasAPIKey,
		keyErr:        a.subsystems.translation.apiKeyErr,
		models:        append([]string(nil), a.subsystems.translation.testProbe.models...),
		modelsLoading: a.subsystems.translation.testProbe.modelsLoading,
		modelsErr:     a.subsystems.translation.testProbe.modelsErr,
		autoModel:     a.subsystems.translation.autoResolvedModel,
		nodeOnline:    a.hasControlBackendFor(target),
	}
	testBusy := a.subsystems.translation.testProbe.testBusy
	testOK := a.subsystems.translation.testProbe.testOK
	testMsg := a.subsystems.translation.testProbe.testMsg
	a.subsystems.translation.mu.Unlock()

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
			sw := kit.SettingsSwitchKeyed(c.Key("ext-enable-sw-translation"), &enabledVal).Label(tx.ExtPluginEnable())
			sw.OnChange(func() {
				tp.Enabled = enabledVal
				tp.Normalize()
				a.preferencesChanged()
				if enabledVal && len(st.models) == 0 && a.winLifecycle.runtimeReady && st.nodeOnline {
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
			if strings.TrimSpace(nodeTrans.BaseURL) != "" && (testOK || st.hasKey) {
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
			urlField := kit.SettingsTextField(c, "ext-trans-baseurl-in", &a.subsystems.translation.baseURLDraft, tx.ExtTransBaseURLLabel(), translate.DefaultBaseURL, 260)
			urlField.OnChange(func() {
				next := strings.TrimSpace(a.subsystems.translation.baseURLDraft)
				if next == "" {
					next = translate.DefaultBaseURL
				}
				if next != nodeTrans.BaseURL {
					a.subsystems.translation.mu.Lock()
					a.subsystems.translation.autoResolvedBase = ""
					a.subsystems.translation.autoResolvedModel = ""
					a.subsystems.translation.testProbe.models = nil
					a.subsystems.translation.testProbe.modelsErr = ""
					a.subsystems.translation.mu.Unlock()
					a.commitNodeTranslationConfig(target, func(nt *kongproto.NodeTranslationServiceConfig) {
						nt.BaseURL = next
						nt.Enabled = true
					})
				}
			})
		})

		a.renderTranslationSettingsModelRow(c, p, tx, st)
		a.renderTranslationSettingsAPIKeyRow(c, p, tx, st)

		ui.Row(c.Key("ext-trans-allow-borrow-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransAllowMeshBorrowLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransAllowMeshBorrowDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			borrowVal := nodeTrans.AllowMeshBorrow
			sw := kit.SettingsSwitchKeyed(c.Key("ext-trans-allow-borrow-sw"), &borrowVal).Label(tx.ExtTransAllowMeshBorrowLabel())
			sw.OnChange(func() {
				a.commitNodeTranslationConfig(target, func(nt *kongproto.NodeTranslationServiceConfig) {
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
			testBtn := kit.SettingsButton(c, "ext-trans-test-btn", p, testLabel).Disabled(testBusy || !st.nodeOnline)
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

func (a *app) renderTranslationSettingsModelRow(c *ui.Context, p kit.Palette, tx locales.Messages, st translationSettingsCardState) {
	ui.Column(c.Key("ext-trans-model-sec")).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
				ui.Text(c, tx.ExtTransModelLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
				ui.Text(c, tx.ExtTransModelDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				autoLabel := tx.ExtTransModelAutoOption()
				if st.autoModel != "" {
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
				sel := kit.SettingsSelect(c.Key("ext-trans-model-sel"), &selVal, opts)
				sel.OnChange(func() {
					chosen := strings.TrimSpace(selVal)
					a.subsystems.translation.modelDraft = chosen
					a.commitNodeTranslationConfig(st.target, func(nt *kongproto.NodeTranslationServiceConfig) {
						nt.Model = chosen
						nt.Enabled = true
					})
					a.invalidateAllWindows()
				})

				refBtn := kit.SettingsButton(c, "ext-trans-model-refresh", p, tx.ExtTransModelRefresh()).Disabled(st.modelsLoading || !st.nodeOnline)
				refBtn.OnClick(func() {
					a.refreshTranslationModelsAsync()
				})
			})
		})
		if st.modelsErr != "" {
			ui.Text(c, st.modelsErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
	})
}

func (a *app) renderTranslationSettingsAPIKeyRow(c *ui.Context, p kit.Palette, tx locales.Messages, st translationSettingsCardState) {
	ui.Column(c.Key("ext-trans-apikey-sec")).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
			ui.Column(c).Grow(1).MinWidth(160).Gap(2).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.ExtTransAPIKeyLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					if st.hasKey {
						ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.12)).Shrink(0).Children(func() {
							ui.Text(c, tx.ExtTransAPIKeySaved()).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
						})
					}
				})
				ui.Text(c, tx.ExtTransAPIKeyDesc()).FontSize(11.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				placeholder := "sk-..."
				if st.hasKey {
					placeholder = "••••••••"
				}
				_ = kit.SettingsTextField(c, "ext-trans-apikey-in", &a.subsystems.translation.apiKeyDraft, tx.ExtTransAPIKeyLabel(), placeholder, 180).Password()
				saveBtn := kit.SettingsButton(c, "ext-trans-apikey-save", p, tx.ExtTransAPIKeySave()).Disabled(strings.TrimSpace(a.subsystems.translation.apiKeyDraft) == "" || !st.nodeOnline)
				saveBtn.OnClick(func() {
					a.saveTranslationAPIKeyAsync(a.subsystems.translation.apiKeyDraft)
				})
				if st.hasKey {
					clrBtn := kit.SettingsButton(c, "ext-trans-apikey-clear", p, tx.ExtTransAPIKeyClear()).Disabled(!st.nodeOnline)
					clrBtn.OnClick(func() {
						a.saveTranslationAPIKeyAsync("")
					})
				}
			})
		})
		if st.keyErr != "" {
			ui.Text(c, st.keyErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
	})
}

// renderTranslationSettingsAdvancedCard renders low-frequency Phrase Translate
// options inside Settings -> Plugins & Tools -> Advanced.
func (a *app) renderTranslationSettingsAdvancedCard(c *ui.Context, p kit.Palette, _ ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	target := a.effectiveSettingsTarget()
	prefDoc := &a.prefs
	tp := &prefDoc.Translation
	commitTrans := func() {
		a.preferencesChanged()
	}
	nodeOnline := a.hasControlBackendFor(target)
	a.subsystems.translation.mu.Lock()
	cacheState := a.subsystems.translation.cacheState
	shouldLoadCache := a.winLifecycle.runtimeReady && nodeOnline &&
		(cacheState.targetID != target || (!cacheState.loaded && !cacheState.loading && cacheState.err == ""))
	a.subsystems.translation.mu.Unlock()
	if shouldLoadCache {
		a.refreshTranslationCacheStatsAsync()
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
			sel := kit.SettingsSelect(c.Key("ext-trans-mode-sel"), &modeSel, []kit.SelectOption{
				{Value: prefs.TranslationModeBilingual, Label: tx.ExtTransModeBilingual()},
				{Value: prefs.TranslationModeChinese, Label: tx.ExtTransModeChinese()},
				{Value: prefs.TranslationModeEnglish, Label: tx.ExtTransModeEnglish()},
			})
			sel.OnChange(func() {
				tp.ReadingMode = modeSel
				tp.Normalize()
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
			sw := kit.SettingsSwitchKeyed(c.Key("ext-trans-learn-sw"), &learnVal).Label(tx.ExtTransLearningLabel())
			sw.OnChange(func() {
				tp.LearningEnabled = learnVal
				commitTrans()
				a.invalidateAllWindows()
			})
		})

		ui.Column(c.Key("ext-trans-cache-sec")).FillWidth().Gap(6).Children(func() {
			ui.Row(c.Key("ext-trans-cache-row")).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
				ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
					ui.Text(c, tx.ExtTransCacheLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
					ui.Text(c, tx.ExtTransCacheDesc()).FontSize(11.5).TextColor(p.Muted)
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					if cacheState.loaded {
						statusLbl := tx.ExtTransCacheEmpty()
						if cacheState.entries > 0 {
							statusLbl = tx.ExtTransCacheCountFmt(strconv.FormatInt(cacheState.entries, 10))
						}
						ui.Text(c, statusLbl).FontSize(11.5).TextColor(p.Muted).SingleLine()
					}
					clearLbl := tx.ExtTransCacheClear()
					if cacheState.clearing {
						clearLbl = tx.ExtTransCacheClearing()
					}
					clrBtn := kit.SettingsButton(c, "ext-trans-cache-clear-btn", p, clearLbl).
						Disabled(cacheState.clearing || !nodeOnline || (cacheState.loaded && cacheState.entries == 0))
					clrBtn.OnClick(func() {
						a.clearTranslationCacheAsync()
					})
				})
			})
			if cacheState.err != "" {
				ui.Text(c, cacheState.err).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})
	})
}

func (a *app) refreshTranslationCacheStatsAsync() {
	if a == nil {
		return
	}
	target := a.effectiveSettingsTarget()
	a.subsystems.translation.mu.Lock()
	st := &a.subsystems.translation.cacheState
	if st.targetID != target {
		*st = translationCacheUIState{targetID: target}
	}
	if st.loading || st.clearing {
		a.subsystems.translation.mu.Unlock()
		return
	}
	st.loading = true
	st.err = ""
	a.subsystems.translation.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.TranslationCacheStatsOutput
		_, err := a.callNode(ctx, target, "plugin.translation.cache.stats", nil, &out)
		a.postTranslationUIUpdate(func() {
			a.subsystems.translation.mu.Lock()
			cur := &a.subsystems.translation.cacheState
			if cur.targetID == target {
				cur.loading = false
				if err != nil {
					cur.err = err.Error()
				} else {
					cur.entries = out.Entries
					cur.loaded = true
					cur.err = ""
				}
			}
			a.subsystems.translation.mu.Unlock()
			a.invalidateSettingsViews()
		})
	}()
}

func (a *app) clearTranslationCacheAsync() {
	if a == nil {
		return
	}
	target := a.effectiveSettingsTarget()
	a.subsystems.translation.mu.Lock()
	st := &a.subsystems.translation.cacheState
	if st.targetID != target {
		*st = translationCacheUIState{targetID: target}
	}
	if st.clearing {
		a.subsystems.translation.mu.Unlock()
		return
	}
	st.clearing = true
	st.err = ""
	a.subsystems.translation.mu.Unlock()
	a.invalidateSettingsViews()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongrpc.TranslationCacheClearOutput
		_, err := a.callNode(ctx, target, "plugin.translation.cache.clear", nil, &out)
		a.postTranslationUIUpdate(func() {
			a.subsystems.translation.mu.Lock()
			cur := &a.subsystems.translation.cacheState
			if cur.targetID == target {
				cur.clearing = false
				if err != nil {
					cur.err = err.Error()
				} else {
					cur.entries = 0
					cur.loaded = true
					cur.err = ""
				}
			}
			a.subsystems.translation.mu.Unlock()
			a.invalidateSettingsViews()
		})
	}()
}

func translationAgentActiveInPrefs(tp *prefs.TranslationPluginPreferences, engineID string) bool {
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

func translationAgentsSummaryLabel(tx locales.Messages, tp *prefs.TranslationPluginPreferences) (string, int) {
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

func (a *app) renderTranslationAgentsMultiSelect(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, target string, tp *prefs.TranslationPluginPreferences) {
	_, _, _, _, selectedColor, _, segmentColor, popupColor := kit.SettingsSurfacesFor(t)
	summary, enabledCount := translationAgentsSummaryLabel(tx, tp)

	ctrlH := kit.WorkspaceControlSize(c, 26)
	radius := float32(7)
	fontSize := float32(12.5)
	if kit.UsesTouchControls(c) {
		ctrlH = max(ctrlH, 40)
		radius = 9
		fontSize = 13.5
	}

	trigger := ui.ButtonBase(c.Key("ext-trans-agents-sel")).
		Role(ui.RolePopUpButton).Label(summary).Tooltip(tx.ExtTransAgentsLabel()).
		Height(ctrlH).Padding(0, 8, 0, 11).Gap(8).Radius(radius).
		Justify(ui.SpaceBetween).AlignItems(ui.Center).MinWidth(156)
	fill := kit.SettingsButtonFill(t, segmentColor, kit.TouchHover(c, trigger), trigger.Pressed())
	trigger.Background(fill).Border(1, t.Text.Alpha(.12))
	kit.ApplyTouchPressScale(c, trigger, 0.97, c.Preferences().ReduceMotion)
	trigger.Children(func() {
		ui.Text(c, summary).FontSize(fontSize).SingleLine().Ellipsis("…").TextColor(t.Text).Shrink(1)
		ui.Box(c).Size(18, 18).Radius(5).Shrink(0).Center().Background(t.Text.Alpha(.06)).Children(func() {
			kit.ChevronUpDown.StandardView(c, t.TextMuted)
		})
	})
	trigger.OnClick(func() {
		kit.PlayTouchHapticSelection(c)
		a.subsystems.translation.agentsMenuOpen = !a.subsystems.translation.agentsMenuOpen
		a.invalidateAllWindows()
	})

	renderItems := func(touch bool) {
		rowH := kit.WorkspaceControlSize(c, 26)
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
			case kit.TouchHover(c, row):
				row.Background(selectedColor)
			}
			row.Children(func() {
				box := ui.Box(c).Size(15, 15).Radius(4).Shrink(0).Center()
				if active {
					box.Background(p.Accent).Border(0.5, p.Accent)
					box.Children(func() {
						kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255))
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
				kit.PlayTouchHapticSelection(c)
				a.setTranslationAgentOverride(engineID, !active)
			})
		}
		ui.Box(c).FillWidth().Height(0.5).Margin(3, 4).Background(t.Text.Alpha(.10))
		ui.Row(c.Key("ext-trans-agents-bulk")).FillWidth().Gap(4).Padding(2, 4, 2, 4).Children(func() {
			allDisabled := enabledCount == len(translationAgentEngines)
			selAll := ui.ButtonBase(c.Key("ext-trans-agents-all")).
				Grow(1).Height(kit.WorkspaceControlSize(c, 24)).Radius(6).Center().
				Label(tx.ExtTransAgentsSelectAll()).Disabled(allDisabled)
			if !allDisabled {
				if selAll.Pressed() {
					selAll.Background(t.Text.Alpha(.10))
				} else if kit.TouchHover(c, selAll) {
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
				Grow(1).Height(kit.WorkspaceControlSize(c, 24)).Radius(6).Center().
				Label(tx.ExtTransAgentsClearAll()).Disabled(noneDisabled)
			if !noneDisabled {
				if clrAll.Pressed() {
					clrAll.Background(t.Text.Alpha(.10))
				} else if kit.TouchHover(c, clrAll) {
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

	if kit.IsPhoneWorkspace(c) {
		kit.PhonePopoverOrSheet(c, trigger, kit.PhonePopoverSheetOpts{Key: "ext-trans-agents-sheet", Open: &a.subsystems.translation.agentsMenuOpen, Title: tx.ExtTransAgentsLabel(), SheetBg: popupColor, BorderCol: t.Text.Alpha(.14)}, func(_ ui.Element, _ bool) {
			ui.Scroll(c.Key("ext-trans-agents-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(4, 0, 10, 0).Gap(2).Children(func() {
					renderItems(true)
				})
			})
		})
		return
	}

	if !a.subsystems.translation.agentsMenuOpen {
		return
	}

	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("ext-trans-agents-popover")).
			Role(ui.RolePopup).Label(tx.ExtTransAgentsLabel()).
			MinWidth(210).Padding(4).Radius(9).Gap(1).
			Background(popupColor).Border(1, t.Text.Alpha(.12)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22)).
			AttachTo(trigger, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(4, 0, 0, 0).AttachEdgeMargin(8)
		kit.ApplyAttachedPopoverMotion(c, panel)
		panel.Children(func() {
			renderItems(false)
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) || (panel.PressedOutside() && !trigger.Hovered() && !trigger.Pressed()) {
			a.subsystems.translation.agentsMenuOpen = false
			a.invalidateAllWindows()
		}
	})
}

// renderComposerTranslationErrorBar renders ONLY the inline fail-closed error bar
// directly above the chat composer when an input translation fails, keeping resting
// composer height completely clean (the controls live in renderTranslationSideOrb).
func (a *app) recordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string) {
	if a == nil || blockID == "" {
		return
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.transUI.transErr = strings.TrimSpace(errMsg)
	pv.transUI.transFailedDraft = prompt
	pv.transUI.transFailedSteer = steerNow
}

func (a *app) recordFollowUpSendError(sv *agentSessionView, blockID, prompt string, steerNow bool, err error) {
	if msg, isTransErr := translationSendErrorMessage(err); isTransErr {
		if sv != nil {
			sv.clearTurnError()
			sv.contentSeq++
		}
		a.recordComposerTranslationSendFailure(blockID, prompt, steerNow, msg)
		return
	}
	if sv != nil {
		sv.setTurnError(a.formatAppError(err), "", "")
		sv.contentSeq++
	}
}

func (a *app) renderComposerTranslationErrorBar(c *ui.Context, p kit.Palette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView) {
	if a == nil || blk == nil || pv == nil || !a.prefs.Translation.Enabled || pv.transUI.transErr == "" {
		return
	}
	if blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok && (sess.IsProviderNativeSubagent() || sess.IsSwarmChild()) {
			return
		}
	}
	ui.Row(c.Key("trans-input-err-"+blk.ID)).FillWidth().Padding(7, 10).Radius(8).
		Background(p.Danger.Alpha(0.10)).Border(0.5, p.Danger.Alpha(0.30)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, tx.ChatTransInputFailedFmt(pv.transUI.transErr)).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(140).Selectable()
		retryBtn := ui.ButtonBase(c.Key("trans-input-retry-"+blk.ID)).Height(24).Padding(0, 9).Radius(6).Center().
			Background(p.SurfaceRaised).Border(0.5, p.Danger.Alpha(0.35)).Label(tx.ChatTransRetry())
		retryBtn.Children(func() {
			ui.Text(c, tx.ChatTransRetry()).FontSize(11).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		retryBtn.OnClick(func() {
			draft := pv.draft
			if strings.TrimSpace(draft) == "" {
				draft = pv.transUI.transFailedDraft
			}
			a.agentSubmitOrSteerMode(blk.ID, draft, pv.transUI.transFailedSteer)
		})

		skipBtn := ui.ButtonBase(c.Key("trans-input-skip-"+blk.ID)).Height(24).Padding(0, 9).Radius(6).Center().
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(tx.ChatTransSkipAndSend())
		skipBtn.Children(func() {
			ui.Text(c, tx.ChatTransSkipAndSend()).FontSize(11).TextColor(tones.Secondary).SingleLine()
		})
		skipBtn.OnClick(func() {
			draft := pv.draft
			if strings.TrimSpace(draft) == "" {
				draft = pv.transUI.transFailedDraft
			}
			pv.transUI.transErr = ""
			pv.transUI.transFailedDraft = ""
			a.agentSubmitOrSteerSkipTranslation(blk.ID, draft, pv.transUI.transFailedSteer)
		})
	})
}
