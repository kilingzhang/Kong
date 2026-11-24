package main

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentsvc"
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
	a.translation.mu.Lock()
	if !a.translation.draftsInitialized || a.translation.draftsTargetID != target {
		a.translation.draftsInitialized = true
		a.translation.draftsTargetID = target
		a.translation.baseURLDraft = prefs.Translation.BaseURL
		if a.translation.baseURLDraft == "" {
			a.translation.baseURLDraft = translate.DefaultBaseURL
		}
		a.translation.modelDraft = prefs.Translation.Model
	}
	shouldLoadModels := target == localServerID && prefs.Translation.Enabled && len(a.translation.models) == 0 && !a.translation.modelsLoading && a.translation.modelsErr == "" && a.runtimeReady
	a.translation.mu.Unlock()
	if target == localServerID && a.runtimeReady {
		a.loadTranslationAPIKeyAsync()
	}
	if shouldLoadModels {
		a.refreshTranslationModelsAsync()
	}
}

// renderTranslationSettingsCard renders Kong's built-in Phrase Translate plugin card
// inside Settings -> Integrations -> Plugins.
func (a *app) renderTranslationSettingsCard(c *ui.Context, p uiPalette, _ ui.Color) {
	tx := a.tx(c)
	t := c.Theme()
	target, prefs := a.targetSettingsPrefs()
	tp := &prefs.Translation
	isLocal := target == localServerID
	commitTrans := func() {
		a.commitSettingsPrefsForTarget(target)
	}
	a.ensureTranslationSettingsDrafts(target, prefs)

	a.translation.mu.Lock()
	hasKey := a.translation.hasAPIKey
	keyErr := a.translation.apiKeyErr
	models := append([]string(nil), a.translation.models...)
	modelsLoading := a.translation.modelsLoading
	modelsErr := a.translation.modelsErr
	autoModel := a.translation.autoResolvedModel
	testBusy := a.translation.testBusy
	testOK := a.translation.testOK
	testMsg := a.translation.testMsg
	a.translation.mu.Unlock()
	if !isLocal {
		models = nil
		modelsLoading = false
		modelsErr = ""
		autoModel = ""
	}

	ui.Column(c.Key("ext-bundle-card-translation")).FillWidth().Padding(12, 16).Gap(10).Children(func() {
		// Header row: Name + Built-in badge + Master enable switch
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
				commitTrans()
				if isLocal && enabledVal && len(models) == 0 && a.runtimeReady {
					a.refreshTranslationModelsAsync()
				}
				a.invalidateAllWindows()
			})
		})

		if !tp.Enabled {
			return
		}

		ui.Box(c).FillWidth().Height(0.5).Background(t.Text.Alpha(.08))

		// Base URL row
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
				if next != tp.BaseURL {
					tp.BaseURL = next
					if isLocal {
						a.translation.mu.Lock()
						a.translation.autoResolvedBase = ""
						a.translation.autoResolvedModel = ""
						a.translation.models = nil
						a.translation.modelsErr = ""
						a.translation.mu.Unlock()
					}
					commitTrans()
				}
			})
		})

		// Model selector (auto-loaded from GET /models, first model picked automatically when empty) + custom override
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
					inList := tp.Model == ""
					for _, m := range models {
						opts = append(opts, selectOption{Value: m, Label: m})
						if m == tp.Model {
							inList = true
						}
					}
					if !inList && tp.Model != "" {
						opts = append(opts, selectOption{Value: tp.Model, Label: tp.Model})
					}
					selVal := tp.Model
					sel := settingsSelect(c.Key("ext-trans-model-sel"), &selVal, opts)
					sel.OnChange(func() {
						tp.Model = strings.TrimSpace(selVal)
						a.translation.modelDraft = tp.Model
						commitTrans()
						a.invalidateAllWindows()
					})

					if isLocal {
						refBtn := settingsButton(c, "ext-trans-model-refresh", p, tx.ExtTransModelRefresh()).Disabled(modelsLoading)
						refBtn.OnClick(func() {
							a.refreshTranslationModelsAsync()
						})
					}
				})
			})
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				customField := settingsTextField(c, "ext-trans-model-custom", &a.translation.modelDraft, tx.ExtTransModelLabel(), tx.ExtTransModelAutoOption(), 260)
				customField.OnChange(func() {
					next := strings.TrimSpace(a.translation.modelDraft)
					if next != tp.Model {
						tp.Model = next
						commitTrans()
					}
				})
			})
			if modelsErr != "" {
				ui.Text(c, modelsErr).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		})

		// API Key (OS Keychain via mygo.Secrets — local machine only)
		if isLocal {
			ui.Column(c.Key("ext-trans-apikey-sec")).FillWidth().Gap(6).Children(func() {
				ui.Row(c).FillWidth().MinHeight(34).Gap(12).AlignItems(ui.Center).Justify(ui.SpaceBetween).Wrap().Children(func() {
					ui.Column(c).Grow(1).MinWidth(180).Gap(2).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.ExtTransAPIKeyLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
							if hasKey {
								ui.Box(c).Padding(1, 6).Radius(5).Background(p.Accent.Alpha(.12)).Children(func() {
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
						saveBtn := settingsButton(c, "ext-trans-apikey-save", p, tx.ExtTransAPIKeySave()).Disabled(strings.TrimSpace(a.translation.apiKeyDraft) == "")
						saveBtn.OnClick(func() {
							a.saveTranslationAPIKeyAsync(a.translation.apiKeyDraft)
						})
						if hasKey {
							clrBtn := settingsButton(c, "ext-trans-apikey-clear", p, tx.ExtTransAPIKeyClear())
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
		}

		// Per-Agent (engine) default enablement matrix
		ui.Column(c.Key("ext-trans-agents-sec")).FillWidth().Gap(6).Children(func() {
			ui.Text(c, tx.ExtTransAgentsLabel()).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine()
			ui.Text(c, tx.ExtTransAgentsDesc()).FontSize(11.5).TextColor(p.Muted)
			ui.Row(c.Key("ext-trans-agents-grid")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				for _, eng := range translationAgentEngines {
					engineID := eng
					active := tp.DefaultEnabled
					if len(tp.AgentOverrides) > 0 {
						if v, ok := tp.AgentOverrides[engineID]; ok {
							active = v
						}
					}
					label := translationEngineDisplayLabel(engineID)
					bg := p.SurfaceSubtle
					border := t.Text.Alpha(.10)
					fg := p.Muted
					if active {
						bg = p.Accent.Alpha(.14)
						border = p.Accent.Alpha(.36)
						fg = p.Accent
					}
					chip := ui.ButtonBase(c.Key("ext-trans-agent-"+engineID)).
						Height(26).Padding(0, 10).Radius(8).Center().
						Background(bg).Border(0.5, border).Label(label)
					chip.Children(func() {
						ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
					})
					chip.OnClick(func() {
						a.withTargetSettingsAction(target, func() {
							a.setTranslationAgentOverride(engineID, !active)
						})
					})
				}
			})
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

		// Footer actions: Test Connection (local only) + Upstream reference
		ui.Row(c.Key("ext-trans-actions")).FillWidth().Padding(4, 0, 0, 0).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			if isLocal {
				testLabel := tx.ExtTransTestConnection()
				if testBusy {
					testLabel = tx.ExtTransTesting()
				}
				testBtn := settingsButton(c, "ext-trans-test-btn", p, testLabel).Disabled(testBusy)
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
			}
			srcBtn := settingsButton(c, "ext-trans-src-btn", p, tx.ExtTransReferenceRepo())
			srcBtn.OnClick(func() {
				if a.runtimeReady {
					go func() { _ = mygo.Shell.OpenExternal("https://github.com/kilingzhang/phrase") }()
				}
			})
		})
	})
}

// renderComposerTranslationStrip renders the compact translation control strip and
// fail-closed error bar directly above the chat composer when the plugin is globally enabled.
func (a *app) renderComposerTranslationStrip(c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages, blk *UIBlock, pv *agentPaneView, effEngine string) {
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
	btnH := float32(24)
	if usesTouchControls(c) {
		btnH = 34
	}

	ui.Column(c.Key("composer-trans-wrap-"+blk.ID)).FillWidth().Gap(5).MinWidth(0).Children(func() {
		ui.Row(c.Key("composer-trans-strip-"+blk.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			stateWord := tx.ChatTransOff()
			pillBg := tones.CardBg
			pillBorder := tones.CardBorder
			pillFg := tones.Secondary
			if active {
				stateWord = tx.ChatTransOn()
				pillBg = p.Accent.Alpha(0.12)
				pillBorder = p.Accent.Alpha(0.32)
				pillFg = p.Accent
			}
			scopeTag := agentLabel
			if scopeSrc == "session" {
				scopeTag = tx.ChatTransScopeSession()
			}
			toggleLabel := tx.ChatTransLabel() + ": " + stateWord + " · " + scopeTag
			toggleBtn := ui.ButtonBase(c.Key("trans-toggle-"+blk.ID)).
				Height(btnH).Padding(0, 8).Radius(8).Center().
				Background(pillBg).Border(0.5, pillBorder).Label(toggleLabel)
			toggleBtn.Children(func() {
				ui.Text(c, toggleLabel).FontSize(11).FontWeight(500).TextColor(pillFg).SingleLine()
			})
			toggleBtn.OnClick(func() {
				if sessID != "" {
					a.setTranslationSessionOverride(sessID, !active)
				} else {
					a.setTranslationAgentOverride(effEngine, !active)
				}
			})

			// Scope menu toggle button (Session vs Agent default)
			scopeMenuBtn := ui.ButtonBase(c.Key("trans-scope-menu-"+blk.ID)).
				Height(btnH).Padding(0, 6).Radius(8).Center().
				Background(tones.CardBg).Border(0.5, tones.CardBorder).Label("▾")
			scopeMenuBtn.Children(func() {
				caret := "▾"
				if pv.transScopeMenuOpen {
					caret = "▴"
				}
				ui.Text(c, caret).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
			})
			scopeMenuBtn.OnClick(func() {
				pv.transScopeMenuOpen = !pv.transScopeMenuOpen
				a.invalidateAllWindows()
			})

			// Reading mode cycle pill
			modeLbl := translationReadingModeLabel(tx, a.prefs.Translation.ReadingMode)
			modeBtn := ui.ButtonBase(c.Key("trans-mode-"+blk.ID)).
				Height(btnH).Padding(0, 8).Radius(8).Center().
				Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(modeLbl)
			modeBtn.Children(func() {
				ui.Text(c, modeLbl).FontSize(11).TextColor(tones.Secondary).SingleLine()
			})
			modeBtn.OnClick(func() {
				a.cycleTranslationReadingMode()
			})

			// Learning toggle pill
			learnLbl := tx.ChatTransLearn() + " ▸"
			learnFg := tones.Secondary
			if a.prefs.Translation.LearningEnabled {
				learnFg = p.Accent
				if a.prefs.Translation.LearningExpanded {
					learnLbl = tx.ChatTransLearn() + " ▾"
				}
			}
			learnBtn := ui.ButtonBase(c.Key("trans-learn-"+blk.ID)).
				Height(btnH).Padding(0, 8).Radius(8).Center().
				Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(learnLbl)
			learnBtn.Children(func() {
				ui.Text(c, learnLbl).FontSize(11).TextColor(learnFg).SingleLine()
			})
			learnBtn.OnClick(func() {
				a.toggleTranslationLearning()
			})

			// Settings shortcut button
			setBtn := ui.ButtonBase(c.Key("trans-settings-"+blk.ID)).
				Height(btnH).Padding(0, 8).Radius(8).Center().
				Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(tx.ChatTransSettings())
			setBtn.Children(func() {
				ui.Text(c, tx.ChatTransSettings()).FontSize(11).TextColor(tones.Secondary).SingleLine()
			})
			setBtn.OnClick(func() {
				a.openSettingsCategory("integrations")
			})

			if pv.transBusy {
				ui.Row(c.Key("trans-busy-"+blk.ID)).Gap(5).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 12, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
					ui.Text(c, tx.ChatTransTranslating()).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
			}
		})

		// Inline expandable scope picker (Session override vs Agent default)
		if pv.transScopeMenuOpen {
			ui.Row(c.Key("trans-scope-bar-"+blk.ID)).FillWidth().Padding(6, 8).Radius(8).
				Background(tones.CardBg).Border(0.5, tones.CardBorder).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				if sessID != "" {
					sessBtnLbl := tx.ChatTransScopeEnableSession()
					if active {
						sessBtnLbl = tx.ChatTransScopeDisableSession()
					}
					sBtn := ui.ButtonBase(c.Key("trans-scope-sess-"+blk.ID)).Height(22).Padding(0, 8).Radius(6).Center().
						Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(sessBtnLbl)
					sBtn.Children(func() {
						ui.Text(c, sessBtnLbl).FontSize(11).TextColor(p.Text).SingleLine()
					})
					sBtn.OnClick(func() {
						a.setTranslationSessionOverride(sessID, !active)
						pv.transScopeMenuOpen = false
					})

					if scopeSrc == "session" {
						rstLbl := tx.ChatTransScopeResetSessionFmt(agentLabel)
						rBtn := ui.ButtonBase(c.Key("trans-scope-reset-"+blk.ID)).Height(22).Padding(0, 8).Radius(6).Center().
							Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(rstLbl)
						rBtn.Children(func() {
							ui.Text(c, rstLbl).FontSize(11).TextColor(tones.Secondary).SingleLine()
						})
						rBtn.OnClick(func() {
							a.clearTranslationSessionOverride(sessID)
							pv.transScopeMenuOpen = false
						})
					}
				}
				agentOn := a.translationAgentEnabled(effEngine)
				agLbl := tx.ChatTransScopeToggleAgentOnFmt(agentLabel)
				if agentOn {
					agLbl = tx.ChatTransScopeToggleAgentOffFmt(agentLabel)
				}
				aBtn := ui.ButtonBase(c.Key("trans-scope-agent-"+blk.ID)).Height(22).Padding(0, 8).Radius(6).Center().
					Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).Label(agLbl)
				aBtn.Children(func() {
					ui.Text(c, agLbl).FontSize(11).TextColor(p.Text).SingleLine()
				})
				aBtn.OnClick(func() {
					a.setTranslationAgentOverride(effEngine, !agentOn)
					pv.transScopeMenuOpen = false
				})
			})
		}

		// Fail-closed input translation error bar (preserves draft in composer)
		if pv.transErr != "" {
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
	})
}

func (a *app) itemTranslationOverlay(item *agentRenderItem) *agentsvc.TurnItemOverlay {
	if a == nil || item == nil || !a.prefs.Translation.Enabled || item.ExtensionOverlays == nil {
		return nil
	}
	return item.ExtensionOverlays[translationPluginID]
}

// userBubbleDisplayText returns the primary text to show in a user bubble:
// original Chinese in Bilingual/Chinese mode, or translated English in English mode.
func (a *app) userBubbleDisplayText(item *agentRenderItem) string {
	if item == nil {
		return ""
	}
	ov := a.itemTranslationOverlay(item)
	if ov == nil || ov.OriginalText == "" {
		return item.Text
	}
	if a.prefs.Translation.ReadingMode == translationModeEnglish {
		return item.Text
	}
	return ov.OriginalText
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
	sent := strings.TrimSpace(item.Text)
	if sent == "" || sent == strings.TrimSpace(ov.OriginalText) {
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
	if mode == translationModeChinese && ov.Status == "ready" && strings.TrimSpace(ov.Translated) != "" {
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
			ui.Row(c.Key("tr-loading-"+itemKey)).Padding(4, 0, 0, 0).Gap(6).AlignItems(ui.Center).Children(func() {
				renderPixelOrbitSpinner(c, 11, t.Dark, p, a.motion == int(motionOff) || c.Preferences().ReduceMotion)
				ui.Text(c, tx.ChatTransTranslating()).FontSize(11.5).TextColor(tones.Tertiary).SingleLine()
			})
		}
		return
	}

	if ov.Status == "error" {
		ui.Row(c.Key("tr-err-"+itemKey)).FillWidth().Padding(6, 8).Radius(8).
			Background(p.Danger.Alpha(0.08)).Border(0.5, p.Danger.Alpha(0.25)).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, tx.ChatTransInputFailedFmt(ov.Error)).FontSize(11.5).TextColor(p.Danger).Grow(1).MinWidth(120).Selectable()
			retryBtn := ui.ButtonBase(c.Key("tr-retry-"+itemKey)).Height(22).Padding(0, 8).Radius(6).Center().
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
			ui.Column(c.Key("tr-bilingual-"+itemKey)).FillWidth().MinWidth(0).Padding(6, 0, 0, 0).Gap(4).Children(func() {
				ui.Box(c).FillWidth().Height(0.5).Background(tones.CardBorder.Alpha(0.65))
				ui.Text(c, tx.ChatTransTranslationHeading()).FontSize(11).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
				workbench.RenderMarkdown(c, bodyText, mdOpts, false)
			})
		}
	}

	if ov.Status == "ready" && a.prefs.Translation.LearningEnabled && len(ov.Phrases) > 0 {
		a.renderTranslationExpressionsCard(c, p, tones, tx, pv, itemKey, ov.Phrases)
	}
}

func (a *app) renderTranslationExpressionsCard(
	c *ui.Context,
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
	caret := " ▸"
	if expanded {
		caret = " ▾"
	}
	hdr := tx.ChatTransExpressionsFmt(strconv.Itoa(len(phrases))) + caret
	ui.Column(c.Key("tr-expr-"+itemKey)).FillWidth().MinWidth(0).Padding(4, 0, 0, 0).Gap(4).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			toggleBtn := ui.ButtonBase(c.Key("tr-expr-toggle-"+itemKey)).Height(20).Padding(0, 2).Radius(5).Label(hdr)
			toggleBtn.Children(func() {
				ui.Text(c, hdr).FontSize(11).FontWeight(500).TextColor(tones.Tertiary).SingleLine()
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
			names := make([]string, 0, len(phrases))
			for _, ph := range phrases {
				names = append(names, ph.Expression)
			}
			ui.Text(c, strings.Join(names, " · ")).FontSize(11.5).TextColor(p.Accent)
		} else {
			ui.Column(c.Key("tr-expr-list-"+itemKey)).FillWidth().MinWidth(0).Padding(4, 8).Radius(8).
				Background(tones.CardBg).Border(0.5, tones.CardBorder).Gap(6).Children(func() {
				for idx, ph := range phrases {
					ui.Column(c.Key("tr-expr-row-"+itemKey+"-"+strconv.Itoa(idx))).FillWidth().MinWidth(0).Gap(2).Children(func() {
						ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, ph.Expression).FontSize(12).FontWeight(600).TextColor(p.Accent)
							ui.Text(c, "· "+ph.Meaning).FontSize(11.5).TextColor(tones.Secondary)
						})
						ui.Text(c, ph.Example).FontSize(11.5).TextColor(tones.Tertiary)
					})
				}
			})
		}
	})
}
