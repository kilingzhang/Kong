package shell

import (
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// LogsSummaryRows renders compact local logs and pending crash rows inside
// the System & Creation main Logs & System card.
func (ctl *Controller) LogsSummaryRows(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Messages(c)
	now := c.Now()
	usageBytes, usageFiles := diagnosticsUsage(ctl.DiagnosticsStateDir())
	logsCleared := !ctl.Diag.logsClearedUntil.IsZero() && now.Before(ctl.Diag.logsClearedUntil)
	if logsCleared {
		c.After(ctl.Diag.logsClearedUntil.Sub(now))
	}
	clearLabel := tx.LogsClearAction()
	if logsCleared {
		clearLabel = "✓ " + tx.LogsClearedAction()
	}
	kit.SettingsRow(c, p, tx.LogsStorageTitle(), tx.LogsUsageFmt(formatDiagnosticSize(usageBytes), usageFiles), func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if ctl.host.IsDesktopPlatform() {
				kit.SettingsButton(c, "logs-reveal-folder", p, tx.LogsRevealAction()).
					OnClick(func() { ctl.revealDiagnosticsFolder() })
			}
			kit.SettingsButton(c, "logs-clear", p, clearLabel).
				OnClick(func() { ctl.clearDiagnosticLogs() })
		})
	})
	kit.SettingsRule(c, p)
	if ctl.Feedback.Capture.PendingCrash != nil {
		kit.SettingsRow(c, p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsCrashReadyDesc(), func() {
			kit.SettingsPrimaryButton(c, "logs-report-crash", p, tx.FeedbackSettingsReportCrashAction()).
				OnClick(func() {
					ctl.OpenFeedbackDialog(true, true)
				})
		})
	} else {
		kit.SettingsRow(c, p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsDesc(), func() {
			kit.SettingsButton(c, "logs-send-feedback", p, tx.SidebarSendFeedback()).
				OnClick(func() {
					ctl.OpenFeedbackDialog(false, true)
				})
		})
	}
}

// SystemDebugAdvancedSection renders low-frequency diagnostics & developer
// inspection tools inside System & Creation -> Advanced.
func (ctl *Controller) SystemDebugAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := ctl.host.Messages(c)
	isLocal := ctl.host.EffectiveSettingsTargetIsLocal()
	prefs := ctl.host.Prefs()
	hudLayoutSeg := &ctl.MetalHUD.LayoutSeg
	onChange := ctl.host.PreferencesChanged
	motion := *ctl.host.MotionPtr()

	if isLocal {
		ctl.renderDeveloperSandboxSection(c, p, card)
	}
	kit.SettingsHeading(c, p, tx.SystemDebugAdvancedHeading(), !isLocal)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.DeveloperModeTitle(), tx.DeveloperModeDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("logs-collection-switch"), &prefs.Developer.Enabled).
				Label(tx.DeveloperModeTitle()).
				OnChange(func() {
					onChange()
					if ctl.host.EffectiveSettingsTargetIsLocal() {
						ctl.SyncDiagnosticsCollection()
					}
				})
		})
		if isLocal {
			kit.SettingsRule(c, p)
			bundleDesc := tx.DeveloperBundleDisabledDesc()
			switch {
			case ctl.Diag.exporting:
				bundleDesc = tx.DeveloperBundleExportingDesc()
			case prefs.Developer.Enabled && ctl.Diag.LastExportPath != "":
				bundleDesc = tx.DeveloperBundleSavedFmt(filepath.Base(ctl.Diag.LastExportPath))
			case prefs.Developer.Enabled:
				bundleDesc = tx.DeveloperBundleReadyDesc()
			}
			exportLabel := tx.DeveloperExportBundleAction()
			if ctl.Diag.exporting {
				exportLabel = tx.DeveloperExportingAction()
			}
			kit.SettingsRow(c, p, tx.DeveloperBundleTitle(), bundleDesc, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if ctl.host.IsDesktopPlatform() && prefs.Developer.Enabled && !ctl.Diag.exporting && ctl.Diag.LastExportPath != "" {
						kit.SettingsButton(c, "logs-reveal-bundle", p, tx.FilePreviewRevealInFinder()).
							OnClick(func() {
								ctl.revealLastDiagnosticBundle()
							})
					}
					kit.SettingsButton(c, "logs-export-bundle", p, exportLabel).
						Disabled(!prefs.Developer.Enabled || ctl.Diag.exporting).
						OnClick(func() {
							ctl.exportDiagnosticsInteractive()
						})
				})
			})
			kit.SettingsRule(c, p)
			services := c.Services()
			now := c.Now()
			debugCopied := !ctl.Diag.debugCopiedUntil.IsZero() && now.Before(ctl.Diag.debugCopiedUntil)
			if debugCopied {
				c.After(ctl.Diag.debugCopiedUntil.Sub(now))
			}
			copyLabel := tx.ShortcutActionClientDebugCopy()
			if debugCopied {
				copyLabel = "✓ " + tx.ServerCopied()
			}
			kit.SettingsRow(c, p, tx.DeveloperDebugSummaryTitle(), tx.DeveloperDebugSummaryDesc(), func() {
				kit.SettingsButton(c, "logs-copy-debug", p, copyLabel).
					OnClick(func() {
						services.WriteClipboard(ctl.DebugSummaryClipboardText())
						ctl.Diag.debugCopiedUntil = now.Add(1400 * time.Millisecond)
					})
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.LayoutGuidesTitle(), tx.LayoutGuidesDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-layout-guides"), &prefs.Developer.LayoutGuides).
				Label(tx.LayoutGuidesTitle()).
				OnChange(onChange)
		})
		if MetalHUDSupported() && kit.PlatformDesktop {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.MetalHudTitle(), tx.MetalHudDesc(), func() {
				kit.SettingsSwitchKeyed(c.Key("labs-metal-hud"), &prefs.Developer.MetalHUD).
					Label(tx.MetalHudTitle()).
					OnChange(func() {
						ctl.MetalHUDSettingChanged()
					})
			})
			if prefs.Developer.MetalHUD {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, tx.MetalHudLayoutTitle(), "", func() {
					*hudLayoutSeg = MetalHUDLayoutSegment(prefs.Developer.MetalHUDLayout)
					kit.SettingsSegmented(c, "labs-hud-layout", kit.MotionMode(motion), hudLayoutSeg, tx.MetalHudLayoutFPS(), tx.MetalHudLayoutFull()).
						Label(tx.MetalHudLayoutTitle()).
						MinWidth(176).
						OnChange(func() {
							prefs.Developer.MetalHUDLayout = MetalHUDLayoutFromSegment(*hudLayoutSeg)
							onChange()
						})
				})
			}
		}
	})
}
