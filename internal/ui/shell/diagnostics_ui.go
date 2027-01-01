package shell

import (
	"path/filepath"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// LogsSummaryRows are the rows on this device's logs and on feedback in the card
// of logs and system.
func (ctl *Controller) LogsSummaryRows(p kit.Palette) {
	tx := ctl.host.Tx()
	// The logs are counted as the rows appear and once they were cleared: a look
	// at the disk each time something changes would be too many.
	used := func() string {
		bytes, files := diagnosticsUsage(ctl.DiagnosticsStateDir())
		return tx.LogsUsageFmt(formatDiagnosticSize(bytes), files)
	}
	usage := ui.NewSignal(used())
	kit.SettingsRow(p, tx.LogsStorageTitle(), usage.Get, func() {
		ui.Row().Style(s.Gap(6)).Children(func() {
			if ctl.host.IsDesktopPlatform() {
				kit.SettingsButton("logs-reveal-folder", p, tx.LogsRevealAction()).OnClick(ctl.revealDiagnosticsFolder)
			}
			cleared, say := kit.SaysBriefly(1400 * time.Millisecond)
			kit.SettingsButton("logs-clear", p, doneLabel(cleared, tx.LogsClearAction(), tx.LogsClearedAction())).OnClick(func() {
				ctl.clearDiagnosticLogs()
				usage.Set(used())
				say()
			})
		})
	})
	kit.SettingsRule(p)
	live.From(func() bool { return ctl.Feedback.Capture.PendingCrash != nil }, func(crash bool) {
		if crash {
			kit.SettingsRow(p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsCrashReadyDesc(), func() {
				kit.SettingsPrimaryButton("logs-report-crash", p, tx.FeedbackSettingsReportCrashAction()).
					OnClick(func() { ctl.OpenFeedbackDialog(true, true) })
			})
			return
		}
		kit.SettingsRow(p, tx.FeedbackSettingsTitle(), tx.FeedbackSettingsDesc(), func() {
			kit.SettingsButton("logs-send-feedback", p, tx.SidebarSendFeedback()).
				OnClick(func() { ctl.OpenFeedbackDialog(false, true) })
		})
	})
}

// doneLabel is what a button says: label, and for a moment after it did its work
// done with a check mark.
func doneLabel(did func() bool, label, done string) func() string {
	return func() string {
		if did() {
			return "✓ " + done
		}
		return label
	}
}

// SystemDebugAdvancedSection is what is rarely needed: collecting diagnostics, and
// the tools for looking into the app itself.
func (ctl *Controller) SystemDebugAdvancedSection(p kit.Palette, card s.Color) {
	live.From(ctl.host.EffectiveSettingsTargetIsLocal, func(local bool) {
		if local {
			ctl.renderDeveloperSandboxSection(p, card)
		}
		kit.SettingsHeading(p, ctl.host.Tx().SystemDebugAdvancedHeading(), !local)
		kit.SettingsCard(card, func() { ctl.debugRows(p, local) })
	})
}

func (ctl *Controller) debugRows(p kit.Palette, local bool) {
	tx, changed := ctl.host.Tx(), ctl.host.PreferencesChanged
	switchRow := func(key, title, detail string, of func() *bool, changed func()) {
		kit.SettingsRow(p, title, detail, func() {
			kit.SettingsSwitch(live.Field(of)).Key(key).Label(title).OnChange(changed)
		})
	}
	switchRow("logs-collection-switch", tx.DeveloperModeTitle(), tx.DeveloperModeDesc(), func() *bool { return &ctl.host.Prefs().Developer.Enabled }, func() {
		changed()
		if ctl.host.EffectiveSettingsTargetIsLocal() {
			ctl.SyncDiagnosticsCollection()
		}
	})
	if local {
		kit.SettingsRule(p)
		ctl.diagnosticsBundleRow(p)
		kit.SettingsRule(p)
		copied, copy := kit.CopySays()
		kit.SettingsRow(p, tx.DeveloperDebugSummaryTitle(), tx.DeveloperDebugSummaryDesc(), func() {
			kit.SettingsButton("logs-copy-debug", p, doneLabel(copied, tx.ShortcutActionClientDebugCopy(), tx.ServerCopied())).
				OnClick(func() { copy(ctl.DebugSummaryClipboardText()) })
		})
	}
	kit.SettingsRule(p)
	switchRow("labs-layout-guides", tx.LayoutGuidesTitle(), tx.LayoutGuidesDesc(), func() *bool { return &ctl.host.Prefs().Developer.LayoutGuides }, changed)
	if !MetalHUDSupported() || !kit.PlatformDesktop {
		return
	}
	kit.SettingsRule(p)
	switchRow("labs-metal-hud", tx.MetalHudTitle(), tx.MetalHudDesc(), func() *bool { return &ctl.host.Prefs().Developer.MetalHUD }, ctl.MetalHUDSettingChanged)
	live.Show(func() bool { return ctl.host.Prefs().Developer.MetalHUD }, func() {
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.MetalHudLayoutTitle(), "", func() {
			layout := live.Via(
				func() int { return MetalHUDLayoutSegment(ctl.host.Prefs().Developer.MetalHUDLayout) },
				func(segment int) { ctl.host.Prefs().Developer.MetalHUDLayout = MetalHUDLayoutFromSegment(segment) },
			)
			kit.SettingsSegmented("labs-hud-layout", layout, tx.MetalHudLayoutFPS(), tx.MetalHudLayoutFull()).
				Label(tx.MetalHudLayoutTitle()).Style(s.MinWidth(176)).OnChange(changed)
		})
	})
}

// diagnosticsBundleRow makes a file of the diagnostics, and shows where it is.
func (ctl *Controller) diagnosticsBundleRow(p kit.Palette) {
	tx := ctl.host.Tx()
	collects := func() bool { return ctl.host.Prefs().Developer.Enabled }
	detail := live.Of(func() string {
		switch {
		case ctl.Diag.exporting:
			return tx.DeveloperBundleExportingDesc()
		case !collects():
			return tx.DeveloperBundleDisabledDesc()
		case ctl.Diag.LastExportPath != "":
			return tx.DeveloperBundleSavedFmt(filepath.Base(ctl.Diag.LastExportPath))
		}
		return tx.DeveloperBundleReadyDesc()
	})
	kit.SettingsRow(p, tx.DeveloperBundleTitle(), detail, func() {
		ui.Row().Style(s.Gap(6)).Children(func() {
			made := func() bool {
				return ctl.host.IsDesktopPlatform() && collects() && !ctl.Diag.exporting && ctl.Diag.LastExportPath != ""
			}
			live.Show(made, func() {
				kit.SettingsButton("logs-reveal-bundle", p, tx.FilePreviewRevealInFinder()).OnClick(ctl.revealLastDiagnosticBundle)
			})
			label := live.Of(func() string {
				if ctl.Diag.exporting {
					return tx.DeveloperExportingAction()
				}
				return tx.DeveloperExportBundleAction()
			})
			kit.SettingsButton("logs-export-bundle", p, label).
				Disabled(live.Of(func() bool { return !collects() || ctl.Diag.exporting })).OnClick(ctl.exportDiagnosticsInteractive)
		})
	})
}
