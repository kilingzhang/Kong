package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/locales"
	"strings"
	"time"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) kongCLISettingsRow(c *ui.Context, p kit.Palette) bool {
	previewSID := a.settingsPreviewServerID()
	if !a.targetSupportsKongCLI(previewSID) {
		return false
	}
	st, loaded, loading, reqBusy, errFallback := a.kongCLIStateForServer(previewSID)
	if !loaded {
		if !loading && a.hasControlBackendFor(previewSID) {
			a.refreshKongCLIStatusForServerAsync(previewSID, false)
		}
		return false
	}
	if !st.Supported {
		return false
	}
	tx := a.tx(c)
	busy := loading || reqBusy
	hasControlBackend := a.hasControlBackendFor(previewSID)

	installed := st.InstalledPath != ""
	var desc string
	switch {
	case st.ShadowedBy != "":
		desc = tx.KongCliDescShadowedFmt(pathfmt.ShortenHome(st.ShadowedBy))
	case !installed:
		desc = tx.KongCliDescNotInstalled()
	case st.OnPath:
		desc = tx.KongCliDescReadyFmt(pathfmt.ShortenHome(st.InstalledPath))
	case st.PathSetup != nil && st.PathSetup.Added:
		desc = tx.KongCliDescPathAddedFmt(pathfmt.ShortenHome(st.InstalledPath), st.PathSetup.File)
	default:
		desc = tx.KongCliDescNeedsPathFmt(pathfmt.ShortenHome(st.InstalledPath))
	}

	// Match standard settingsRow rhythm: regular 13pt title + unified badge,
	// single muted detail line below, and trailing actions on the right.
	ui.Row(c.Key("kong-cli-row-"+previewSID)).MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		infoCol := ui.Column(c).Grow(1).MinWidth(0).Gap(2)
		if st.InstalledPath != "" {
			infoCol.Tooltip(pathfmt.ShortenHome(st.InstalledPath))
		} else if st.LauncherPath != "" {
			infoCol.Tooltip(pathfmt.ShortenHome(st.LauncherPath))
		}
		infoCol.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.KongCliTitle()).FontSize(13).TextColor(p.Text).SingleLine()
				if installed && st.OnPath {
					kit.SettingsTagBadge(c, p, "PATH")
				}
			})
			ui.Text(c, desc).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if installed && !st.OnPath && st.ShadowedBy == "" && st.PathSetup != nil && !st.PathSetup.Added {
				kit.SettingsButton(c, "kong-cli-add-path-"+previewSID, p, tx.KongCliAddToPathAction()).
					Disabled(busy || !hasControlBackend).
					OnClick(func() { a.runKongCLIRPCForServer(previewSID, "kong.cli.add_to_path") })
			}
			if installed {
				kit.SettingsButton(c, "kong-cli-uninstall-"+previewSID, p, tx.KongCliRemoveAction()).
					Disabled(busy || !hasControlBackend).
					OnClick(func() { a.runKongCLIRPCForServer(previewSID, "kong.cli.uninstall") })
			} else {
				kit.SettingsPrimaryButton(c, "kong-cli-install-"+previewSID, p, tx.KongCliInstallAction()).
					Disabled(busy || !hasControlBackend || st.ShadowedBy != "").
					OnClick(func() { a.runKongCLIRPCForServer(previewSID, "kong.cli.install") })
			}
		})
	})
	if errText := kongCLIErrorMessage(tx, st, errFallback); errText != "" {
		ui.Column(c.Key("kong-cli-feedback-"+previewSID)).FillWidth().Padding(0, 0, 8, 0).Children(func() {
			ui.Text(c, errText).FontSize(11.5).TextColor(p.Danger).Selectable()
		})
	}
	return true
}

func (a *app) externalCLIRowSpec(tx locales.Messages, driver string) cliRuntimeRowSpec {
	a.ensureExtCLIMaps()
	previewSID := a.settingsPreviewServerID()
	var st agentproto.ProviderBinaryState
	var reqBusy, loading bool
	if previewSID == localServerID {
		st = a.currentExternalCLIBinaryState(driver)
		reqBusy = a.agent.binExtB.extBinaryReqBusy[driver]
		loading = a.agent.binExtA.extBinaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		st = r.extKongBins.extCLIs[driver]
		if st.Driver == "" {
			st.Driver = driver
			st.Phase = agentproto.BinaryPhaseIdle
		}
		reqBusy = r.extKongBins.extCLIBusy[driver]
		loading = r.extKongBins.extCLILoading
	}
	var (
		keyPrefix    string
		icon         kit.IconRef
		title        string
		installLabel string
	)
	switch driver {
	case agentproto.EngineClaude:
		keyPrefix = "claude-bin"
		icon = kit.ClaudeCodeBrandIcon
		title = tx.ClaudeBinTitle()
		installLabel = tx.ClaudeBinInstallAction()
	case agentproto.EngineOpenCode:
		keyPrefix = "opencode-bin"
		icon = kit.OpenCodeBrandIcon
		title = tx.OpenCodeBinTitle()
		installLabel = tx.OpenCodeBinInstallAction()
	case agentproto.EngineGrok:
		keyPrefix = "grok-bin"
		icon = kit.GrokBrandIcon
		title = tx.GrokBinTitle()
		installLabel = tx.GrokBinInstallAction()
	case agentproto.EnginePi:
		keyPrefix = "pi-bin"
		icon = kit.PiBrandIcon
		title = tx.PiBinTitle()
		installLabel = tx.PiBinInstallAction()
	case agentproto.EngineCursor:
		keyPrefix = "cursor-bin"
		icon = kit.CursorBrandIcon
		title = tx.CursorBinTitle()
		installLabel = tx.CursorBinInstallAction()
	case agentproto.EngineKimi:
		keyPrefix = "kimi-bin"
		icon = kit.KimiBrandIcon
		title = tx.KimiBinTitle()
		installLabel = tx.KimiBinInstallAction()
	}
	drv := driver
	opID := st.OperationID
	return cliRuntimeRowSpec{
		keyPrefix:      keyPrefix,
		icon:           icon,
		title:          title,
		state:          st,
		reqBusy:        reqBusy,
		loading:        loading,
		installLabel:   installLabel,
		retryAriaLabel: tx.ExtCliRetryActionAriaFmt(title),
		checkAriaLabel: tx.ExtCliCheckUpdatesAriaFmt(title),
		updateAriaLabelFn: func(ver string) string {
			return tx.ExtCliUpdateActionAriaFmt(title, ver)
		},
		cancelAriaLabel:    tx.ExtCliCancelActionAriaFmt(title),
		uninstallAriaLabel: tx.ExtCliUninstallActionAriaFmt(title),
		statusSummary:      extCliStatusSummary(tx, title, st),
		errorText:          extCliErrorMessage(tx, title, st),
		onInstall: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.install", map[string]any{"driver": drv}, 15*time.Second)
		},
		onUpdate: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.update", map[string]any{"driver": drv}, 15*time.Second)
		},
		onCheck: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.check_updates", map[string]any{"driver": drv}, 25*time.Second)
		},
		onCancel: func() {
			a.runTargetBinaryRPC(drv, "provider.binary.cancel", map[string]any{"driver": drv, "operation_id": opID}, 10*time.Second)
		},
		onConfirmUninstall: func() { a.confirmExternalCLIUninstall(drv) },
	}
}

func isSecondaryOptionalCLIDriver(driver string) bool {
	switch driver {
	case agentproto.EnginePi, agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EngineCursor, agentproto.EngineKimi:
		return true
	default:
		return false
	}
}

func shouldAutoShowSecondaryCLI(st agentproto.ProviderBinaryState) bool {
	return st.Installed || codexBinaryPhaseActive(st.Phase) || st.ErrorKind != ""
}

func (a *app) codexCLIRowSpec(tx locales.Messages) cliRuntimeRowSpec {
	previewSID := a.settingsPreviewServerID()
	var agentSt agentproto.ProviderBinaryState
	var agentBusy, agentLoading bool
	if previewSID == localServerID {
		agentSt = a.currentCodexBinaryState()
		agentBusy, agentLoading = a.agent.binCodex.binaryReqBusy, a.agent.binCodex.binaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		agentSt = r.codexAgyBins.codexBinary
		if agentSt.Driver == "" {
			agentSt.Driver = agentproto.EngineCodex
			agentSt.Phase = agentproto.BinaryPhaseIdle
		}
		agentBusy, agentLoading = r.codexAgyBins.codexBinaryBusy, r.codexAgyBins.codexBinaryLoading
	}
	return cliRuntimeRowSpec{
		keyPrefix:     "codex-bin",
		icon:          kit.CodexBrandIcon,
		title:         tx.CodexBinTitle(),
		state:         agentSt,
		reqBusy:       agentBusy,
		loading:       agentLoading,
		installLabel:  tx.CodexBinInstallAction(),
		statusSummary: codexBinStatusSummary(tx, agentSt),
		errorText:     codexBinErrorMessage(tx, agentSt),
		onInstall: func() {
			a.runTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.install", map[string]any{"driver": agentproto.EngineCodex}, 15*time.Second)
		},
		onUpdate: func() {
			a.runTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.update", map[string]any{"driver": agentproto.EngineCodex}, 15*time.Second)
		},
		onCheck: func() {
			a.runTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.check_updates", map[string]any{"driver": agentproto.EngineCodex}, 25*time.Second)
		},
		onCancel: func() {
			a.runTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.cancel", map[string]any{"driver": agentproto.EngineCodex, "operation_id": agentSt.OperationID}, 10*time.Second)
		},
		onConfirmUninstall: a.confirmCodexBinaryUninstall,
	}
}

func (a *app) agyCLIRowSpec(tx locales.Messages) cliRuntimeRowSpec {
	previewSID := a.settingsPreviewServerID()
	var agySt agentproto.ProviderBinaryState
	var agyBusy, agyLoading bool
	if previewSID == localServerID {
		agySt = a.currentAntigravityBinaryState()
		agyBusy, agyLoading = a.agent.binExtA.agyBinaryReqBusy, a.agent.binExtA.agyBinaryLoading
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		agySt = r.codexAgyBins.agyBinary
		if agySt.Driver == "" {
			agySt.Driver = agentproto.EngineAntigravity
			agySt.Phase = agentproto.BinaryPhaseIdle
		}
		agyBusy, agyLoading = r.codexAgyBins.agyBinaryBusy, r.codexAgyBins.agyBinaryLoading
	}
	return cliRuntimeRowSpec{
		keyPrefix:          "agy-bin",
		icon:               kit.AntigravityBrandIcon,
		title:              tx.AgyBinTitle(),
		state:              agySt,
		reqBusy:            agyBusy,
		loading:            agyLoading,
		installLabel:       tx.AgyBinInstallAction(),
		retryAriaLabel:     tx.AgyBinRetryActionAria(),
		checkAriaLabel:     tx.AgyBinCheckUpdatesAria(),
		updateAriaLabelFn:  tx.AgyBinUpdateActionAriaFmt,
		cancelAriaLabel:    tx.AgyBinCancelActionAria(),
		uninstallAriaLabel: tx.AgyBinUninstallActionAria(),
		statusSummary:      agyBinStatusSummary(tx, agySt),
		errorText:          agyBinErrorMessage(tx, agySt),
		onInstall: func() {
			a.runTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.install", map[string]any{"driver": agentproto.EngineAntigravity}, 15*time.Second)
		},
		onUpdate: func() {
			a.runTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.update", map[string]any{"driver": agentproto.EngineAntigravity}, 15*time.Second)
		},
		onCheck: func() {
			a.runTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.check_updates", map[string]any{"driver": agentproto.EngineAntigravity}, 25*time.Second)
		},
		onCancel: func() {
			a.runTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.cancel", map[string]any{"driver": agentproto.EngineAntigravity, "operation_id": agySt.OperationID}, 10*time.Second)
		},
		onConfirmUninstall: a.confirmAntigravityBinaryUninstall,
	}
}

func (a *app) cliRuntimeSingleSubpage(c *ui.Context, p kit.Palette, card ui.Color, driver string) {
	tx := a.tx(c)
	var spec cliRuntimeRowSpec
	switch driver {
	case agentproto.EngineCodex:
		spec = a.codexCLIRowSpec(tx)
	case agentproto.EngineAntigravity:
		spec = a.agyCLIRowSpec(tx)
	default:
		spec = a.externalCLIRowSpec(tx, driver)
	}
	kit.SettingsCard(c, card, func() {
		a.renderCLIRuntimeRow(c, p, spec)
	})
}

type cliRuntimeRowRenderOpts struct {
	summaryMode                bool
	subpage                    string
	accountHint                string
	allowManageWhenUninstalled bool
}

func (a *app) renderCLIRuntimeSummaryRow(
	c *ui.Context, p kit.Palette, spec cliRuntimeRowSpec,
	subpage, accountHint string, allowManageWhenUninstalled bool,
) {
	a.renderCLIRuntimeRowCore(c, p, spec, cliRuntimeRowRenderOpts{
		summaryMode:                true,
		subpage:                    subpage,
		accountHint:                accountHint,
		allowManageWhenUninstalled: allowManageWhenUninstalled,
	})
}

func (a *app) renderCLIRuntimeRowCore(c *ui.Context, p kit.Palette, spec cliRuntimeRowSpec, opts cliRuntimeRowRenderOpts) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := spec.state

	active := codexBinaryPhaseActive(st.Phase)
	busy := active || spec.reqBusy || spec.loading
	disableMotion := a.agentMotionDisabled(c)
	previewSID := a.settingsPreviewServerID()
	hasControlBackend := a.hasControlBackendFor(previewSID)

	summaryText := spec.statusSummary
	if opts.summaryMode && st.Installed && strings.TrimSpace(opts.accountHint) != "" {
		summaryText += " · " + strings.TrimSpace(opts.accountHint)
	}

	ui.Row(c.Key(spec.keyPrefix+"-row")).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(30, 30).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.08)).Shrink(0).Center().Children(func() {
			spec.icon.StandardView(c, p.Text)
		})
		infoCol := ui.Column(c).Grow(1).MinWidth(0).Gap(3)
		if st.ExecutablePath != "" {
			infoCol.Tooltip(pathfmt.ShortenHome(st.ExecutablePath))
		}
		infoCol.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, spec.title).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine()
				if st.Installed {
					if srcLabel := codexBinSourceLabel(tx, st.Source); srcLabel != "" {
						kit.SettingsTagBadge(c, p, srcLabel)
					}
					if st.Compatibility == "legacy" {
						codexBinBadge(c, p, tx.CodexBinCompatLegacyBadge(), p.WarningContainer, p.WarningOnContainer)
					}
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if active {
					kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
				} else {
					dotColor := codexBinStatusDotColor(p, st)
					kit.RenderPixelStateDot(c, 8, dotColor, dotColor.Mix(ui.Hex("#ffffff"), 0.28), false, disableMotion)
				}
				ui.Text(c, summaryText).FontSize(11.5).TextColor(p.Muted).SingleLine().Shrink(1)
			})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if active {
				if st.Phase == agentproto.BinaryPhaseDownloading || st.Phase == agentproto.BinaryPhaseUpdating {
					btn := kit.SettingsButton(c, spec.keyPrefix+"-cancel", p, tx.CodexBinCancelAction()).
						Disabled(spec.reqBusy || !hasControlBackend).
						OnClick(spec.onCancel)
					if spec.cancelAriaLabel != "" {
						btn.Label(spec.cancelAriaLabel)
					}
				}
				return
			}

			if !st.Installed {
				label := spec.installLabel
				isRetry := st.Phase == agentproto.BinaryPhaseFailed || st.Phase == agentproto.BinaryPhaseCancelled
				if isRetry {
					label = tx.CodexBinRetryAction()
				}
				btn := kit.SettingsPrimaryButton(c, spec.keyPrefix+"-install", p, label).
					Disabled(busy || !hasControlBackend || !st.CanInstallManaged).
					OnClick(spec.onInstall)
				if isRetry && spec.retryAriaLabel != "" {
					btn.Label(spec.retryAriaLabel)
				}
				if opts.summaryMode && opts.allowManageWhenUninstalled && opts.subpage != "" {
					kit.SettingsButton(c, spec.keyPrefix+"-manage", p, tx.AgentsManageAction()).
						OnClick(func() { a.settings.navigateSubpage(opts.subpage) })
				}
				return
			}

			if st.UpdateAvailable && st.CanUpdate {
				ver := st.LatestVersion
				if ver == "" {
					ver = "latest"
				}
				btn := kit.SettingsPrimaryButton(c, spec.keyPrefix+"-update", p, tx.CodexBinUpdateActionFmt(ver)).
					Disabled(busy || !hasControlBackend).
					OnClick(spec.onUpdate)
				if spec.updateAriaLabelFn != nil {
					btn.Label(spec.updateAriaLabelFn(ver))
				}
			} else if !opts.summaryMode && hasControlBackend {
				btn := kit.SettingsButton(c, spec.keyPrefix+"-check", p, tx.CodexBinCheckUpdates()).
					Disabled(busy).
					OnClick(spec.onCheck)
				if spec.checkAriaLabel != "" {
					btn.Label(spec.checkAriaLabel)
				}
			}

			if opts.summaryMode {
				if opts.subpage != "" {
					kit.SettingsButton(c, spec.keyPrefix+"-manage", p, tx.AgentsManageAction()).
						OnClick(func() { a.settings.navigateSubpage(opts.subpage) })
				}
			} else if st.CanRemoveManaged || st.CanRemove {
				btn := kit.SettingsDangerButton(c, spec.keyPrefix+"-uninstall", p, tx.CodexBinUninstallAction()).
					Disabled(busy || st.ActiveSessionCount > 0 || !hasControlBackend).
					OnClick(spec.onConfirmUninstall)
				if spec.uninstallAriaLabel != "" {
					btn.Label(spec.uninstallAriaLabel)
				}
			}
		})
	})

	showProgressBar := st.Phase == agentproto.BinaryPhaseDownloading && st.TotalBytes > 0
	errText := spec.errorText
	if showProgressBar || (active && st.ProgressLine != "") || (errText != "" && !active) {
		ui.Column(c.Key(spec.keyPrefix+"-feedback")).FillWidth().Padding(0, 0, 8, 0).Gap(4).Children(func() {
			if showProgressBar {
				frac := float32(st.DownloadedBytes) / float32(st.TotalBytes)
				kit.RenderHD2DDitherProgressBar(c, spec.keyPrefix+"-progress-bar", p, pixelart.DitherProgressBarSpec{Height: 7, Frac: clamp01(frac), Dark: t.Dark, DisableMotion: disableMotion})
			}
			if active && st.ProgressLine != "" {
				ui.Text(c, pathfmt.ShortenHomeInText(st.ProgressLine)).FontSize(11).TextColor(p.Muted).SingleLine()
			} else if errText != "" && !active {
				col := p.Danger
				if st.ErrorKind == "cancelled" {
					col = p.Muted
				}
				ui.Text(c, pathfmt.ShortenHomeInText(errText)).FontSize(11.5).TextColor(col).Selectable()
			}
		})
	}
}

func (a *app) cliRuntimesMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()

	claudeHint := ""
	claudeAllowManage := false
	if cst, cloaded := a.claudeStatusForServer(previewSID); cloaded {
		if cst.AuthStatus == agentproto.ClaudeAuthStatusAuthenticated {
			claudeHint = strings.TrimSpace(cst.Account.AccountLabel)
			if claudeHint == "" {
				claudeHint = tx.ClaudeAccountStatusSignedIn()
			}
		}
		claudeAllowManage = strings.TrimSpace(cst.Config.ConfigDir) != "" ||
			len(cst.Config.Env) > 0 ||
			len(cst.Config.Instances) > 1
	}

	agyHint := ""
	agyAllowManage := false
	if ast, aloaded := a.antigravityStatusForServer(previewSID); aloaded {
		if ast.Account.SignedIn {
			agyHint = strings.TrimSpace(ast.Account.AccountLabel)
			if agyHint == "" {
				agyHint = tx.ServerSignedIn()
			}
		}
		agyAllowManage = ast.AuthConfig.HasAPIKey || strings.TrimSpace(ast.AuthConfig.GCPProject) != ""
	}

	kit.SettingsHeadingRow(c, p, tx.AgentsMainHeading(), nil, true)

	kit.SettingsCard(c, card, func() {
		// Primary always-visible CLIs in fixed order: Codex -> Claude Code -> Antigravity
		a.renderCLIRuntimeSummaryRow(c, p, a.codexCLIRowSpec(tx), "agent_codex", "", false)
		kit.SettingsRule(c, p)
		a.renderCLIRuntimeSummaryRow(c, p, a.externalCLIRowSpec(tx, agentproto.EngineClaude), "agent_claude", claudeHint, claudeAllowManage)
		kit.SettingsRule(c, p)
		a.renderCLIRuntimeSummaryRow(c, p, a.agyCLIRowSpec(tx), "agent_antigravity", agyHint, agyAllowManage)

		// Secondary optional CLIs in fixed order: Pi -> OpenCode -> Grok CLI -> Cursor CLI -> Kimi CLI
		hiddenOptionalCount := 0
		for _, drv := range []string{agentproto.EnginePi, agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EngineCursor, agentproto.EngineKimi} {
			spec := a.externalCLIRowSpec(tx, drv)
			if shouldAutoShowSecondaryCLI(spec.state) {
				kit.SettingsRule(c, p)
				a.renderCLIRuntimeRow(c, p, spec)
			} else {
				hiddenOptionalCount++
				if a.agent.binExtB.extMoreExpanded {
					kit.SettingsRule(c, p)
					a.renderCLIRuntimeRow(c, p, spec)
				}
			}
		}

		if hiddenOptionalCount > 0 {
			kit.SettingsRule(c, p)
			toggleLabel := tx.CliRuntimesMoreShowFmt(hiddenOptionalCount)
			if a.agent.binExtB.extMoreExpanded {
				toggleLabel = tx.CliRuntimesMoreHide()
			}
			moreBtn := ui.ButtonBase(c.Key("cli-runtimes-more-toggle")).
				AlignSelf(ui.Stretch).MinHeight(30).Margin(3, -10).Padding(5, 10).Radius(8).Gap(6).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(toggleLabel).
				OnClick(func() {
					a.agent.binExtB.extMoreExpanded = !a.agent.binExtB.extMoreExpanded
					a.invalidateAllWindows()
				})
			if moreBtn.Pressed() {
				moreBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, moreBtn) {
				moreBtn.Background(p.Hover)
			}
			moreBtn.Children(func() {
				kit.ChevronUpDown.StandardView(c, p.Muted)
				ui.Text(c, toggleLabel).FontSize(12).FontWeight(500).TextColor(p.Muted).SingleLine()
			})
		}
	})
}

func (a *app) cliRuntimesUpdatePolicyRow(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	previewSID := a.settingsPreviewServerID()
	policyVal := a.prefs.Integrations.RuntimeUpdatePolicy
	intervalVal := a.prefs.Integrations.RuntimeCheckIntervalHours
	if previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			if r.codexAgyBins.codexBinary.Config.UpdatePolicy != "" {
				policyVal = r.codexAgyBins.codexBinary.Config.UpdatePolicy
			}
			if r.codexAgyBins.codexBinary.Config.CheckIntervalHours > 0 {
				intervalVal = r.codexAgyBins.codexBinary.Config.CheckIntervalHours
			}
		}
	}
	if policyVal == "" {
		policyVal = agentproto.BinaryUpdatePolicyCheck
	}
	if intervalVal <= 0 {
		intervalVal = agentproto.DefaultBinaryCheckIntervalHours
	}
	kit.SettingsRow(c, p, tx.CliRuntimesAutoLabel(), tx.CliRuntimesAutoDesc(), func() {
		kit.SettingsSelect(c.Key("cli-runtimes-update-policy"), &policyVal, cliRuntimeUpdatePolicyOptions(tx)).
			MinWidth(190).Label(tx.CliRuntimesAutoLabel()).OnChange(func() {
			a.configureRuntimeUpdatePolicyForTargets(policyVal, intervalVal)
		})
	})
}

func (a *app) renderCLIRuntimeRow(c *ui.Context, p kit.Palette, spec cliRuntimeRowSpec) {
	a.renderCLIRuntimeRowCore(c, p, spec, cliRuntimeRowRenderOpts{})
}

func (a *app) codexBinaryConfirmation(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	a.renderRuntimeUninstallDialog(c, p, &a.agent.binCodex.binaryConfirmCancel, runtimeUninstallDialogArgs{
		keyPrefix: "codex-bin", open: &a.agent.binCodex.binaryConfirmOpen,
		title: tx.CodexBinUninstallConfirmTitle(), detail: tx.CodexBinUninstallConfirmDetail(), confirmLabel: tx.CodexBinUninstallConfirmBtn(),
		onConfirm: func() {
			a.runTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.uninstall", map[string]any{"driver": agentproto.EngineCodex}, 2*time.Minute)
		},
	})
}

func (a *app) antigravityBinaryConfirmation(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	a.renderRuntimeUninstallDialog(c, p, &a.agent.binExtA.agyConfirmCancel, runtimeUninstallDialogArgs{
		keyPrefix: "agy-bin", open: &a.agent.binExtA.agyConfirmOpen,
		title: tx.AgyBinUninstallConfirmTitle(), detail: tx.AgyBinUninstallConfirmDetail(), confirmLabel: tx.CodexBinUninstallConfirmBtn(),
		onConfirm: func() {
			a.runTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.uninstall", map[string]any{"driver": agentproto.EngineAntigravity}, 2*time.Minute)
		},
	})
}

func (a *app) externalCLIUninstallConfirmation(c *ui.Context, p kit.Palette) {
	if !a.agent.binExtA.extConfirmOpen || a.agent.binExtA.extConfirmDriver == "" {
		return
	}
	tx := a.tx(c)
	driver := a.agent.binExtA.extConfirmDriver
	previewSID := a.settingsPreviewServerID()
	st := a.externalCLIRowSpec(tx, driver).state
	if previewSID == localServerID {
		switch driver {
		case agentproto.EngineCodex:
			if local := a.currentCodexBinaryState(); local.Installed || local.RemoveCommand != "" || st.RemoveCommand == "" {
				st = local
			}
		case agentproto.EngineAntigravity:
			if local := a.currentAntigravityBinaryState(); local.Installed || local.RemoveCommand != "" || st.RemoveCommand == "" {
				st = local
			}
		}
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		switch driver {
		case agentproto.EngineCodex:
			if r.codexAgyBins.codexBinary.Installed || r.codexAgyBins.codexBinary.RemoveCommand != "" || st.RemoveCommand == "" {
				st = r.codexAgyBins.codexBinary
			}
		case agentproto.EngineAntigravity:
			if r.codexAgyBins.agyBinary.Installed || r.codexAgyBins.agyBinary.RemoveCommand != "" || st.RemoveCommand == "" {
				st = r.codexAgyBins.agyBinary
			}
		}
	}
	name := externalCLIRuntimeName(tx, driver)
	a.renderRuntimeUninstallDialog(c, p, &a.agent.binExtA.extConfirmCancel, runtimeUninstallDialogArgs{
		keyPrefix: "ext-cli-" + driver, open: &a.agent.binExtA.extConfirmOpen,
		title: tx.ExtCliUninstallConfirmTitleFmt(name), detail: tx.ExtCliUninstallConfirmDetailFmt(name), command: st.RemoveCommand,
		confirmLabel: tx.ExtCliUninstallConfirmBtn(), confirmAriaLabel: tx.ExtCliUninstallConfirmActionAriaFmt(name),
		onConfirm: func() {
			a.runTargetBinaryRPC(driver, "provider.binary.uninstall", map[string]any{"driver": driver}, 2*time.Minute)
		},
	})
}

func externalCLIRuntimeName(tx locales.Messages, driver string) string {
	switch driver {
	case agentproto.EngineCodex:
		return tx.CodexBinTitle()
	case agentproto.EngineClaude:
		return tx.ClaudeBinTitle()
	case agentproto.EngineAntigravity:
		return tx.AgyBinTitle()
	case agentproto.EngineOpenCode:
		return tx.OpenCodeBinTitle()
	case agentproto.EngineGrok:
		return tx.GrokBinTitle()
	case agentproto.EnginePi:
		return tx.PiBinTitle()
	case agentproto.EngineCursor:
		return tx.CursorBinTitle()
	case agentproto.EngineKimi:
		return tx.KimiBinTitle()
	default:
		return driver
	}
}

func (a *app) renderRuntimeUninstallDialog(c *ui.Context, p kit.Palette, cancelHandle *ui.Handle, args runtimeUninstallDialogArgs) {
	keyPrefix, open, title, detail, command, confirmLabel, confirmAriaLabel, onConfirm :=
		args.keyPrefix, args.open, args.title, args.detail, args.command, args.confirmLabel, args.confirmAriaLabel, args.onConfirm
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)
	cancel := func() { *open = false }
	ui.DialogBase(c.Key(keyPrefix+"-uninstall-confirm"), open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: keyPrefix + "-uninstall-confirm", sheet: sheet, open: open, onDismiss: cancel, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, detail).FontSize(12.5).TextColor(p.Muted)
				if strings.TrimSpace(command) != "" {
					ui.Column(c).FillWidth().Padding(10, 8).Radius(8).Gap(4).
						Background(trackColor).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Text(c, command).Font(a.monoFontFamily()).FontSize(11.5).TextColor(p.Text).FillWidth()
					})
				}
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, keyPrefix+"-confirm-cancel", p, tx.CodexBinCancelAction()).
					Bind(cancelHandle).Grow(1).MinHeight(btnH).OnClick(cancel)
				btn := kit.SettingsDangerButton(c, keyPrefix+"-confirm-uninstall", p, confirmLabel).
					Grow(1).MinHeight(btnH).OnClick(func() {
					cancel()
					onConfirm()
				})
				if confirmAriaLabel != "" {
					btn.Label(confirmAriaLabel)
				}
			})
		})
	})
}
