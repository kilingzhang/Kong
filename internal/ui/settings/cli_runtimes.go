package settings

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/locales"
)

type CLIRuntimesUIState struct {
	MoreExpanded       bool
	CodexConfirmOpen   bool
	CodexConfirmCancel ui.Handle
	AgyConfirmOpen     bool
	AgyConfirmCancel   ui.Handle
	ExtConfirmOpen     bool
	ExtConfirmCancel   ui.Handle
	ExtConfirmDriver   string
}

type cliRuntimeRowSpec struct {
	keyPrefix          string
	icon               kit.IconRef
	title              string
	state              agentproto.ProviderBinaryState
	reqBusy            bool
	loading            bool
	installLabel       string
	retryAriaLabel     string
	checkAriaLabel     string
	updateAriaLabelFn  func(ver string) string
	cancelAriaLabel    string
	uninstallAriaLabel string
	statusSummary      string
	errorText          string
	onInstall          func()
	onUpdate           func()
	onCheck            func()
	onCancel           func()
	onConfirmUninstall func()
}

type cliRuntimeRowRenderOpts struct {
	summaryMode bool
	subpage     string
	accountHint string
}

type runtimeUninstallDialogArgs struct {
	keyPrefix        string
	open             *bool
	title            string
	detail           string
	command          string
	confirmLabel     string
	confirmAriaLabel string
	onConfirm        func()
}

func (s *Controller) ConfirmCodexBinaryUninstall() {
	previewSID := s.SettingsPreviewServerID()
	st := s.cliRuntimeBinarySnapshotForServer(previewSID, agentproto.EngineCodex).State
	if st.CanRemove && st.Source != agentproto.BinarySourceManaged {
		s.ConfirmExternalCLIUninstall(agentproto.EngineCodex)
		return
	}
	s.CLIRuntimes.CodexConfirmOpen = true
	s.host.InvalidateAllWindows()
}

func (s *Controller) ConfirmAntigravityBinaryUninstall() {
	previewSID := s.SettingsPreviewServerID()
	st := s.cliRuntimeBinarySnapshotForServer(previewSID, agentproto.EngineAntigravity).State
	if st.CanRemove && st.Source != agentproto.BinarySourceManaged {
		s.ConfirmExternalCLIUninstall(agentproto.EngineAntigravity)
		return
	}
	s.CLIRuntimes.AgyConfirmOpen = true
	s.host.InvalidateAllWindows()
}

func (s *Controller) ConfirmExternalCLIUninstall(driver string) {
	s.CLIRuntimes.ExtConfirmDriver = driver
	s.CLIRuntimes.ExtConfirmOpen = true
	s.host.InvalidateAllWindows()
}

func (s *Controller) kongCLISettingsRow(c *ui.Context, p kit.Palette) bool {
	previewSID := s.SettingsPreviewServerID()
	snap := s.host.KongCLIStatusForServer(previewSID)
	if !snap.SupportedTarget {
		return false
	}
	if !snap.Loaded {
		if !snap.Loading && s.host.HasControlBackendFor(previewSID) {
			s.host.RefreshKongCLIStatusAsync(previewSID, false)
		}
		return false
	}
	st := snap.State
	if !st.Supported {
		return false
	}
	tx := s.host.Tx(c)
	busy := snap.Loading || snap.ReqBusy
	hasControlBackend := s.host.HasControlBackendFor(previewSID)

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

	ui.Row(c.Key("kong-cli-row-"+previewSID)).MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(16).AlignItems(ui.Center).Children(func() {
		infoCol := ui.Column(c).Grow(1).MinWidth(0).Gap(2)
		if st.InstalledPath != "" {
			infoCol.Tooltip(pathfmt.ShortenHome(st.InstalledPath))
		} else if st.LauncherPath != "" {
			infoCol.Tooltip(pathfmt.ShortenHome(st.LauncherPath))
		}
		infoCol.Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.KongCliTitle()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine()
				if installed && st.OnPath {
					kit.SettingsTagBadge(c, p, "PATH")
				}
			})
			ui.Text(c, desc).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if installed && !st.OnPath && st.ShadowedBy == "" && st.PathSetup != nil && !st.PathSetup.Added {
				kit.SettingsButton(c, "kong-cli-add-path-"+previewSID, p, tx.KongCliAddToPathAction()).
					Disabled(busy || !hasControlBackend).
					OnClick(func() { s.host.RunKongCLIRPC(previewSID, "kong.cli.add_to_path") })
			}
			if installed {
				kit.SettingsButton(c, "kong-cli-uninstall-"+previewSID, p, tx.KongCliRemoveAction()).
					Disabled(busy || !hasControlBackend).
					OnClick(func() { s.host.RunKongCLIRPC(previewSID, "kong.cli.uninstall") })
			} else {
				kit.SettingsPrimaryButton(c, "kong-cli-install-"+previewSID, p, tx.KongCliInstallAction()).
					Disabled(busy || !hasControlBackend || st.ShadowedBy != "").
					OnClick(func() { s.host.RunKongCLIRPC(previewSID, "kong.cli.install") })
			}
		})
	})
	if errText := kit.KongCLIErrorMessage(tx, st, snap.ErrFallback); errText != "" {
		ui.Column(c.Key("kong-cli-feedback-"+previewSID)).FillWidth().Padding(0, 0, 8, 0).Children(func() {
			ui.Text(c, errText).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable()
		})
	}
	return true
}

func (s *Controller) externalCLIRowSpec(tx locales.Messages, driver string) cliRuntimeRowSpec {
	previewSID := s.SettingsPreviewServerID()
	snap := s.cliRuntimeBinarySnapshotForServer(previewSID, driver)
	st := snap.State
	if st.Driver == "" {
		st.Driver = driver
		st.Phase = agentproto.BinaryPhaseIdle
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
	if driver == agentproto.EnginePi {
		if pi := s.piProviderStateFor(previewSID); pi.Loaded && pi.Status.Installed {
			st.Installed = true
			if st.ExecutablePath == "" {
				st.ExecutablePath = pi.Status.BinaryPath
			}
			if st.InstalledVersion == "" {
				st.InstalledVersion = pi.Status.Version
			}
			if st.AuthStatus == "" {
				st.AuthStatus = pi.Status.AuthStatus
			}
		}
	}
	return cliRuntimeRowSpec{
		keyPrefix:      keyPrefix,
		icon:           icon,
		title:          title,
		state:          st,
		reqBusy:        snap.ReqBusy,
		loading:        snap.Loading,
		installLabel:   installLabel,
		retryAriaLabel: tx.ExtCliRetryActionAriaFmt(title),
		checkAriaLabel: tx.ExtCliCheckUpdatesAriaFmt(title),
		updateAriaLabelFn: func(ver string) string {
			return tx.ExtCliUpdateActionAriaFmt(title, ver)
		},
		cancelAriaLabel:    tx.ExtCliCancelActionAriaFmt(title),
		uninstallAriaLabel: tx.ExtCliUninstallActionAriaFmt(title),
		statusSummary:      kit.ExtCliStatusSummary(tx, title, st),
		errorText:          kit.ExtCliErrorMessage(tx, title, st),
		onInstall: func() {
			s.RunTargetBinaryRPC(drv, "provider.binary.install", map[string]any{"driver": drv}, 15*time.Second)
		},
		onUpdate: func() {
			s.RunTargetBinaryRPC(drv, "provider.binary.update", map[string]any{"driver": drv}, 15*time.Second)
		},
		onCheck: func() {
			s.RunTargetBinaryRPC(drv, "provider.binary.check_updates", map[string]any{"driver": drv}, 25*time.Second)
		},
		onCancel: func() {
			s.RunTargetBinaryRPC(drv, "provider.binary.cancel", map[string]any{"driver": drv, "operation_id": opID}, 10*time.Second)
		},
		onConfirmUninstall: func() { s.ConfirmExternalCLIUninstall(drv) },
	}
}

func shouldAutoShowSecondaryCLI(st agentproto.ProviderBinaryState) bool {
	return st.Installed || kit.BinaryPhaseActive(st.Phase) || st.ErrorKind != ""
}

func (s *Controller) codexCLIRowSpec(tx locales.Messages) cliRuntimeRowSpec {
	previewSID := s.SettingsPreviewServerID()
	snap := s.cliRuntimeBinarySnapshotForServer(previewSID, agentproto.EngineCodex)
	agentSt := snap.State
	if agentSt.Driver == "" {
		agentSt.Driver = agentproto.EngineCodex
		agentSt.Phase = agentproto.BinaryPhaseIdle
	}
	return cliRuntimeRowSpec{
		keyPrefix:     "codex-bin",
		icon:          kit.CodexBrandIcon,
		title:         tx.CodexBinTitle(),
		state:         agentSt,
		reqBusy:       snap.ReqBusy,
		loading:       snap.Loading,
		installLabel:  tx.CodexBinInstallAction(),
		statusSummary: kit.CodexBinStatusSummary(tx, agentSt),
		errorText:     kit.CodexBinErrorMessage(tx, agentSt),
		onInstall: func() {
			s.RunTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.install", map[string]any{"driver": agentproto.EngineCodex}, 15*time.Second)
		},
		onUpdate: func() {
			s.RunTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.update", map[string]any{"driver": agentproto.EngineCodex}, 15*time.Second)
		},
		onCheck: func() {
			s.RunTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.check_updates", map[string]any{"driver": agentproto.EngineCodex}, 25*time.Second)
		},
		onCancel: func() {
			s.RunTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.cancel", map[string]any{"driver": agentproto.EngineCodex, "operation_id": agentSt.OperationID}, 10*time.Second)
		},
		onConfirmUninstall: s.ConfirmCodexBinaryUninstall,
	}
}

func (s *Controller) agyCLIRowSpec(tx locales.Messages) cliRuntimeRowSpec {
	previewSID := s.SettingsPreviewServerID()
	snap := s.cliRuntimeBinarySnapshotForServer(previewSID, agentproto.EngineAntigravity)
	agySt := snap.State
	if agySt.Driver == "" {
		agySt.Driver = agentproto.EngineAntigravity
		agySt.Phase = agentproto.BinaryPhaseIdle
	}
	return cliRuntimeRowSpec{
		keyPrefix:          "agy-bin",
		icon:               kit.AntigravityBrandIcon,
		title:              tx.AgyBinTitle(),
		state:              agySt,
		reqBusy:            snap.ReqBusy,
		loading:            snap.Loading,
		installLabel:       tx.AgyBinInstallAction(),
		retryAriaLabel:     tx.AgyBinRetryActionAria(),
		checkAriaLabel:     tx.AgyBinCheckUpdatesAria(),
		updateAriaLabelFn:  tx.AgyBinUpdateActionAriaFmt,
		cancelAriaLabel:    tx.AgyBinCancelActionAria(),
		uninstallAriaLabel: tx.AgyBinUninstallActionAria(),
		statusSummary:      kit.AgyBinStatusSummary(tx, agySt),
		errorText:          kit.AgyBinErrorMessage(tx, agySt),
		onInstall: func() {
			s.RunTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.install", map[string]any{"driver": agentproto.EngineAntigravity}, 15*time.Second)
		},
		onUpdate: func() {
			s.RunTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.update", map[string]any{"driver": agentproto.EngineAntigravity}, 15*time.Second)
		},
		onCheck: func() {
			s.RunTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.check_updates", map[string]any{"driver": agentproto.EngineAntigravity}, 25*time.Second)
		},
		onCancel: func() {
			s.RunTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.cancel", map[string]any{"driver": agentproto.EngineAntigravity, "operation_id": agySt.OperationID}, 10*time.Second)
		},
		onConfirmUninstall: s.ConfirmAntigravityBinaryUninstall,
	}
}

func (s *Controller) cliRuntimeSingleSubpage(c *ui.Context, p kit.Palette, card ui.Color, driver string) {
	tx := s.host.Tx(c)
	var spec cliRuntimeRowSpec
	switch driver {
	case agentproto.EngineCodex:
		spec = s.codexCLIRowSpec(tx)
	case agentproto.EngineAntigravity:
		spec = s.agyCLIRowSpec(tx)
	default:
		spec = s.externalCLIRowSpec(tx, driver)
	}
	kit.SettingsCard(c, card, func() {
		s.renderCLIRuntimeRow(c, p, spec)
	})
}

func (s *Controller) renderCLIRuntimeSummaryRow(
	c *ui.Context, p kit.Palette, spec cliRuntimeRowSpec,
	subpage, accountHint string,
) {
	s.renderCLIRuntimeRowCore(c, p, spec, cliRuntimeRowRenderOpts{
		summaryMode: true,
		subpage:     subpage,
		accountHint: accountHint,
	})
}

func (s *Controller) renderCLIRuntimeRowCore(c *ui.Context, p kit.Palette, spec cliRuntimeRowSpec, opts cliRuntimeRowRenderOpts) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := spec.state

	active := kit.BinaryPhaseActive(st.Phase)
	busy := active || spec.reqBusy || spec.loading
	disableMotion := s.host.MotionDisabled(c)
	previewSID := s.SettingsPreviewServerID()
	hasControlBackend := s.host.HasControlBackendFor(previewSID)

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
				ui.Text(c, spec.title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				if st.Installed {
					if srcLabel := kit.CodexBinSourceLabel(tx, st.Source); srcLabel != "" {
						kit.SettingsTagBadge(c, p, srcLabel)
					}
					if st.Compatibility == "legacy" {
						kit.CodexBinBadge(c, p, tx.CodexBinCompatLegacyBadge(), p.WarningContainer, p.WarningOnContainer)
					}
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if active {
					kit.RenderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
				} else {
					dotColor := kit.CodexBinStatusDotColor(p, st)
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
						OnClick(func() { s.NavigateSubpage(opts.subpage) })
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
				ui.Text(c, pathfmt.ShortenHomeInText(st.ProgressLine)).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine()
			} else if errText != "" && !active {
				col := p.Danger
				if st.ErrorKind == "cancelled" {
					col = p.Muted
				}
				ui.Text(c, pathfmt.ShortenHomeInText(errText)).FontSize(kit.FontLabel).TextColor(col).Selectable()
			}
		})
	}
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (s *Controller) cliRuntimesMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	previewSID := s.SettingsPreviewServerID()
	s.ensurePiProviderStatusFor(previewSID)
	hints := s.cliRuntimeAccountHintsForServer(tx, previewSID)

	kit.SettingsHeadingRow(c, p, tx.AgentsMainHeading(), nil, true)

	kit.SettingsCard(c, card, func() {
		s.renderCLIRuntimeSummaryRow(c, p, s.codexCLIRowSpec(tx), "agent_codex", "")
		kit.SettingsRule(c, p)
		s.renderCLIRuntimeSummaryRow(c, p, s.externalCLIRowSpec(tx, agentproto.EngineClaude), "agent_claude", hints.ClaudeHint)
		kit.SettingsRule(c, p)
		s.renderCLIRuntimeSummaryRow(c, p, s.agyCLIRowSpec(tx), "agent_antigravity", hints.AgyHint)

		hiddenOptionalCount := 0
		for _, drv := range []string{agentproto.EnginePi, agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EngineCursor, agentproto.EngineKimi} {
			spec := s.externalCLIRowSpec(tx, drv)
			if drv == agentproto.EnginePi {
				hiddenOptionalCount++
				if s.CLIRuntimes.MoreExpanded {
					kit.SettingsRule(c, p)
					s.renderCLIRuntimeSummaryRow(c, p, spec, "agent_pi", hints.PiHint)
				}
				continue
			}
			if shouldAutoShowSecondaryCLI(spec.state) {
				kit.SettingsRule(c, p)
				s.renderCLIRuntimeRow(c, p, spec)
			} else {
				hiddenOptionalCount++
				if s.CLIRuntimes.MoreExpanded {
					kit.SettingsRule(c, p)
					s.renderCLIRuntimeRow(c, p, spec)
				}
			}
		}

		if hiddenOptionalCount > 0 {
			kit.SettingsRule(c, p)
			toggleLabel := tx.CliRuntimesMoreShowFmt(hiddenOptionalCount)
			if s.CLIRuntimes.MoreExpanded {
				toggleLabel = tx.CliRuntimesMoreHide()
			}
			moreBtn := ui.ButtonBase(c.Key("cli-runtimes-more-toggle")).
				AlignSelf(ui.Stretch).MinHeight(30).Margin(3, -10).Padding(5, 10).Radius(8).Gap(6).
				AlignItems(ui.Center).Justify(ui.Start).
				Label(toggleLabel).
				OnClick(func() {
					s.CLIRuntimes.MoreExpanded = !s.CLIRuntimes.MoreExpanded
					s.host.InvalidateAllWindows()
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

func (s *Controller) cliRuntimesUpdatePolicyRow(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	previewSID := s.SettingsPreviewServerID()
	policyVal, intervalVal := s.cliRuntimeUpdatePolicyForServer(previewSID)
	if policyVal == "" {
		policyVal = agentproto.BinaryUpdatePolicyCheck
	}
	if intervalVal <= 0 {
		intervalVal = agentproto.DefaultBinaryCheckIntervalHours
	}
	kit.SettingsRow(c, p, tx.CliRuntimesAutoLabel(), tx.CliRuntimesAutoDesc(), func() {
		kit.SettingsSelect(c.Key("cli-runtimes-update-policy"), &policyVal, kit.CLIRuntimeUpdatePolicyOptions(tx)).
			MinWidth(190).Label(tx.CliRuntimesAutoLabel()).OnChange(func() {
			s.ConfigureRuntimeUpdatePolicyForTargets(policyVal, intervalVal)
		})
	})
}

func (s *Controller) renderCLIRuntimeRow(c *ui.Context, p kit.Palette, spec cliRuntimeRowSpec) {
	s.renderCLIRuntimeRowCore(c, p, spec, cliRuntimeRowRenderOpts{})
}

func (s *Controller) codexBinaryConfirmation(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	s.renderRuntimeUninstallDialog(c, p, &s.CLIRuntimes.CodexConfirmCancel, runtimeUninstallDialogArgs{
		keyPrefix: "codex-bin", open: &s.CLIRuntimes.CodexConfirmOpen,
		title: tx.CodexBinUninstallConfirmTitle(), detail: tx.CodexBinUninstallConfirmDetail(), confirmLabel: tx.CodexBinUninstallConfirmBtn(),
		onConfirm: func() {
			s.RunTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.uninstall", map[string]any{"driver": agentproto.EngineCodex}, 2*time.Minute)
		},
	})
}

func (s *Controller) antigravityBinaryConfirmation(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	s.renderRuntimeUninstallDialog(c, p, &s.CLIRuntimes.AgyConfirmCancel, runtimeUninstallDialogArgs{
		keyPrefix: "agy-bin", open: &s.CLIRuntimes.AgyConfirmOpen,
		title: tx.AgyBinUninstallConfirmTitle(), detail: tx.AgyBinUninstallConfirmDetail(), confirmLabel: tx.CodexBinUninstallConfirmBtn(),
		onConfirm: func() {
			s.RunTargetBinaryRPC(agentproto.EngineAntigravity, "provider.binary.uninstall", map[string]any{"driver": agentproto.EngineAntigravity}, 2*time.Minute)
		},
	})
}

func (s *Controller) externalCLIUninstallConfirmation(c *ui.Context, p kit.Palette) {
	if !s.CLIRuntimes.ExtConfirmOpen || s.CLIRuntimes.ExtConfirmDriver == "" {
		return
	}
	tx := s.host.Tx(c)
	driver := s.CLIRuntimes.ExtConfirmDriver
	previewSID := s.SettingsPreviewServerID()
	st := s.externalCLIRowSpec(tx, driver).state
	if driver == agentproto.EngineCodex || driver == agentproto.EngineAntigravity {
		direct := s.cliRuntimeBinarySnapshotForServer(previewSID, driver).State
		if direct.Installed || direct.RemoveCommand != "" || st.RemoveCommand == "" {
			st = direct
		}
	}
	name := kit.ExternalCLIRuntimeName(tx, driver)
	s.renderRuntimeUninstallDialog(c, p, &s.CLIRuntimes.ExtConfirmCancel, runtimeUninstallDialogArgs{
		keyPrefix: "ext-cli-" + driver, open: &s.CLIRuntimes.ExtConfirmOpen,
		title: tx.ExtCliUninstallConfirmTitleFmt(name), detail: tx.ExtCliUninstallConfirmDetailFmt(name), command: st.RemoveCommand,
		confirmLabel: tx.ExtCliUninstallConfirmBtn(), confirmAriaLabel: tx.ExtCliUninstallConfirmActionAriaFmt(name),
		onConfirm: func() {
			s.RunTargetBinaryRPC(driver, "provider.binary.uninstall", map[string]any{"driver": driver}, 2*time.Minute)
		},
	})
}

func (s *Controller) renderRuntimeUninstallDialog(c *ui.Context, p kit.Palette, cancelHandle *ui.Handle, args runtimeUninstallDialogArgs) {
	keyPrefix, open, title, detail, command, confirmLabel, confirmAriaLabel, onConfirm :=
		args.keyPrefix, args.open, args.title, args.detail, args.command, args.confirmLabel, args.confirmAriaLabel, args.onConfirm
	tx := s.host.Tx(c)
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
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{Key: keyPrefix + "-uninstall-confirm", Sheet: sheet, Open: open, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := s.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, title).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, detail).FontSize(kit.FontBody).TextColor(p.Muted)
				if strings.TrimSpace(command) != "" {
					ui.Column(c).FillWidth().Padding(10, 8).Radius(8).Gap(4).
						Background(trackColor).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Text(c, command).Font(s.host.MonoFontFamily()).FontSize(kit.FontLabel).TextColor(p.Text).FillWidth()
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
