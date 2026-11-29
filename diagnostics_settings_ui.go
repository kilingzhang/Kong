package main

import (
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

// logsSummaryRows renders compact local logs and pending crash rows inside
// the System & Creation main Logs & System card.
func (a *app) logsSummaryRows(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	now := c.Now()
	usageBytes, usageFiles := diagnosticsUsage(a.diagnosticsStateDir())
	logsCleared := !a.diag.logsClearedUntil.IsZero() && now.Before(a.diag.logsClearedUntil)
	if logsCleared {
		c.After(a.diag.logsClearedUntil.Sub(now))
	}
	clearLabel := tx.LogsClearAction()
	if logsCleared {
		clearLabel = "✓ " + tx.LogsClearedAction()
	}
	kit.SettingsRow(c, p, tx.LogsStorageTitle(), tx.LogsUsageFmt(formatDiagnosticSize(usageBytes), usageFiles), func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			kit.SettingsButton(c, "logs-reveal-folder", p, tx.LogsRevealAction()).
				OnClick(func() { a.revealDiagnosticsFolder() })
			kit.SettingsButton(c, "logs-clear", p, clearLabel).
				OnClick(func() { a.clearDiagnosticLogs() })
		})
	})
	if a.shell().Feedback.Capture.PendingCrash != nil {
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsCrashReadyDesc(), func() {
			kit.SettingsPrimaryButton(c, "logs-report-crash", p, tx.FeedbackSettingsReportCrashAction()).
				OnClick(func() {
					a.shell().OpenFeedbackDialog(true, true)
				})
		})
	}
}

// systemDebugAdvancedSection renders low-frequency diagnostics & developer
// inspection tools inside System & Creation -> Advanced.
func (a *app) systemDebugAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	prefs := &a.prefs
	isLocal := target == localServerID
	hudLayoutSeg := &a.shell().MetalHUD.LayoutSeg
	onChange := a.preferencesChanged

	if isLocal {
		a.renderDeveloperSandboxSection(c, p, card)
	}
	kit.SettingsHeading(c, p, tx.SystemDebugAdvancedHeading(), !isLocal)
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.DeveloperModeTitle(), tx.DeveloperModeDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("logs-collection-switch"), &prefs.Developer.Enabled).
				Label(tx.DeveloperModeTitle()).
				OnChange(func() {
					onChange()
					if target == localServerID {
						a.syncDiagnosticsCollection()
					}
				})
		})
		if isLocal {
			kit.SettingsRule(c, p)
			bundleDesc := tx.DeveloperBundleDisabledDesc()
			switch {
			case a.diag.exporting:
				bundleDesc = tx.DeveloperBundleExportingDesc()
			case a.prefs.Developer.Enabled && a.diag.lastExportPath != "":
				bundleDesc = tx.DeveloperBundleSavedFmt(filepath.Base(a.diag.lastExportPath))
			case a.prefs.Developer.Enabled:
				bundleDesc = tx.DeveloperBundleReadyDesc()
			}
			exportLabel := tx.DeveloperExportBundleAction()
			if a.diag.exporting {
				exportLabel = tx.DeveloperExportingAction()
			}
			kit.SettingsRow(c, p, tx.DeveloperBundleTitle(), bundleDesc, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if a.prefs.Developer.Enabled && !a.diag.exporting && a.diag.lastExportPath != "" {
						kit.SettingsButton(c, "logs-reveal-bundle", p, tx.FilePreviewRevealInFinder()).
							OnClick(func() {
								a.revealLastDiagnosticBundle()
							})
					}
					kit.SettingsButton(c, "logs-export-bundle", p, exportLabel).
						Disabled(!a.prefs.Developer.Enabled || a.diag.exporting).
						OnClick(func() {
							a.exportDiagnosticsInteractive()
						})
				})
			})
			kit.SettingsRule(c, p)
			services := c.Services()
			now := c.Now()
			debugCopied := !a.diag.debugCopiedUntil.IsZero() && now.Before(a.diag.debugCopiedUntil)
			if debugCopied {
				c.After(a.diag.debugCopiedUntil.Sub(now))
			}
			copyLabel := tx.ShortcutActionClientDebugCopy()
			if debugCopied {
				copyLabel = "✓ " + tx.ServerCopied()
			}
			kit.SettingsRow(c, p, tx.DeveloperDebugSummaryTitle(), tx.DeveloperDebugSummaryDesc(), func() {
				kit.SettingsButton(c, "logs-copy-debug", p, copyLabel).
					OnClick(func() {
						services.WriteClipboard(a.debugSummaryClipboardText())
						a.diag.debugCopiedUntil = now.Add(1400 * time.Millisecond)
					})
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.LayoutGuidesTitle(), tx.LayoutGuidesDesc(), func() {
			kit.SettingsSwitchKeyed(c.Key("labs-layout-guides"), &prefs.Developer.LayoutGuides).
				Label(tx.LayoutGuidesTitle()).
				OnChange(onChange)
		})
		if shellui.MetalHUDSupported() && kit.PlatformDesktop {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.MetalHudTitle(), tx.MetalHudDesc(), func() {
				kit.SettingsSwitchKeyed(c.Key("labs-metal-hud"), &prefs.Developer.MetalHUD).
					Label(tx.MetalHudTitle()).
					OnChange(func() {
						a.shell().MetalHUDSettingChanged()
					})
			})
			if prefs.Developer.MetalHUD {
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, tx.MetalHudLayoutTitle(), "", func() {
					*hudLayoutSeg = shellui.MetalHUDLayoutSegment(prefs.Developer.MetalHUDLayout)
					kit.SettingsSegmented(c, "labs-hud-layout", kit.MotionMode(a.motion), hudLayoutSeg, tx.MetalHudLayoutFPS(), tx.MetalHudLayoutFull()).
						Label(tx.MetalHudLayoutTitle()).
						MinWidth(176).
						OnChange(func() {
							prefs.Developer.MetalHUDLayout = shellui.MetalHUDLayoutFromSegment(*hudLayoutSeg)
							onChange()
						})
				})
			}
		}
	})
}
