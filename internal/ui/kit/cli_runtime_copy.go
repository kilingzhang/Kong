package kit

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/locales"
)

func AgentEffortLabel(tx locales.Messages, effort string) string {
	switch effort {
	case "none":
		return tx.AgentEffortNone()
	case "minimal":
		return tx.AgentEffortMinimal()
	case "low":
		return tx.AgentEffortLow()
	case "medium":
		return tx.AgentEffortMedium()
	case "high":
		return tx.AgentEffortHigh()
	case "xhigh":
		return tx.AgentEffortXHigh()
	case "max":
		return tx.AgentEffortMax()
	case "ultra":
		return tx.AgentEffortUltra()
	case "ultrathink":
		return tx.AgentEffortUltrathink()
	case "ultracode":
		return tx.AgentEffortUltracode()
	default:
		return effort
	}
}

func BinaryPhaseActive(phase string) bool {
	switch phase {
	case agentproto.BinaryPhaseChecking,
		agentproto.BinaryPhaseDownloading,
		agentproto.BinaryPhaseExtracting,
		agentproto.BinaryPhaseVerifying,
		agentproto.BinaryPhaseUpdating,
		agentproto.BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func IsSecondaryOptionalCLIDriver(driver string) bool {
	switch driver {
	case agentproto.EnginePi, agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EngineCursor, agentproto.EngineKimi:
		return true
	default:
		return false
	}
}

func ExternalCLIRuntimeName(tx locales.Messages, driver string) string {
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

func CLIRuntimeUpdatePolicyOptions(tx locales.Messages) []SelectOption {
	return []SelectOption{
		{Value: agentproto.BinaryUpdatePolicyCheck, Label: tx.CliRuntimesPolicyCheck()},
		{Value: agentproto.BinaryUpdatePolicyAuto, Label: tx.CliRuntimesPolicyAuto()},
		{Value: agentproto.BinaryUpdatePolicyManual, Label: tx.CliRuntimesPolicyManual()},
	}
}

func KongCLIErrorMessage(tx locales.Messages, st agentproto.KongCLICommandState, fallback string) string {
	path := pathfmt.ShortenHomeInText(st.ErrorPath)
	launcher := pathfmt.ShortenHome(st.LauncherPath)
	switch st.ErrorKind {
	case "":
		return pathfmt.ShortenHomeInText(fallback)
	case "cli_unsupported":
		return tx.KongCliErrUnsupported()
	case "cli_shadowed":
		shadowPath := path
		if shadowPath == "" {
			shadowPath = pathfmt.ShortenHome(st.ShadowedBy)
		}
		return tx.KongCliErrShadowedFmt(shadowPath)
	case "cli_install_occupied":
		if launcher != "" {
			return tx.KongCliErrOccupiedWithLauncherFmt(path, launcher)
		}
		return tx.KongCliErrOccupiedFmt(path)
	case "cli_install_not_writable":
		if launcher != "" {
			return tx.KongCliErrNotWritableWithLauncherFmt(path, launcher)
		}
		return tx.KongCliErrNotWritableFmt(path)
	case "cli_launcher_failed", "cli_install_failed":
		return tx.KongCliErrInstallFailedFmt(pathfmt.ShortenHomeInText(st.ErrorDetail))
	case "cli_remove_failed":
		return tx.KongCliErrRemoveFailedFmt(path)
	case "cli_not_installed":
		return tx.KongCliErrNotInstalled()
	case "cli_path_unsupported":
		return tx.KongCliErrPathUnsupported()
	case "cli_path_failed":
		return tx.KongCliErrPathFailedFmt(path)
	default:
		if st.ErrorDetail != "" {
			return pathfmt.ShortenHomeInText(st.ErrorDetail)
		}
		return pathfmt.ShortenHomeInText(fallback)
	}
}

func CodexBinBadge(c *ui.Context, _ Palette, label string, bg, fg ui.Color) {
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
		Background(bg).Children(func() {
		ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func CodexBinSourceLabel(tx locales.Messages, source string) string {
	switch source {
	case agentproto.BinarySourceManaged:
		return tx.CodexBinSourceManaged()
	case agentproto.BinarySourceHomebrew:
		return tx.CodexBinSourceHomebrew()
	case agentproto.BinarySourceNpm:
		return tx.CodexBinSourceNpm()
	case agentproto.BinarySourcePnpm:
		return tx.CodexBinSourcePnpm()
	case agentproto.BinarySourceBun:
		return tx.CodexBinSourceBun()
	case agentproto.BinarySourceYarn:
		return tx.CodexBinSourceYarn()
	case agentproto.BinarySourceVolta:
		return tx.CodexBinSourceVolta()
	case agentproto.BinarySourceMise:
		return tx.CodexBinSourceMise()
	case agentproto.BinarySourceNative:
		return tx.CodexBinSourceNative()
	case agentproto.BinarySourceVitePlus:
		return tx.CodexBinSourceVitePlus()
	case agentproto.BinarySourceCustom:
		return tx.CodexBinSourceCustom()
	case agentproto.BinarySourceSystem:
		return tx.CodexBinSourceSystem()
	default:
		return ""
	}
}

func CodexBinStatusDotColor(p Palette, st agentproto.ProviderBinaryState) ui.Color {
	switch {
	case st.ErrorKind != "" && st.ErrorKind != "cancelled" && !st.Installed:
		return p.Danger
	case st.RestartRequired:
		return p.Warning
	case st.Installed && st.Compatibility == "legacy":
		return p.Warning
	case st.Installed:
		return p.Success
	default:
		return p.Muted.Alpha(.5)
	}
}

func CodexBinStatusSummary(tx locales.Messages, st agentproto.ProviderBinaryState) string {
	switch st.Phase {
	case agentproto.BinaryPhaseChecking:
		return tx.CodexBinStatusChecking()
	case agentproto.BinaryPhaseDownloading:
		dl := formatBinaryMegabytes(st.DownloadedBytes)
		tot := "?"
		if st.TotalBytes > 0 {
			tot = formatBinaryMegabytes(st.TotalBytes)
		}
		return tx.CodexBinStatusDownloadingFmt(dl, tot)
	case agentproto.BinaryPhaseExtracting:
		return tx.CodexBinStatusExtracting()
	case agentproto.BinaryPhaseVerifying:
		return tx.CodexBinStatusVerifying()
	case agentproto.BinaryPhaseUpdating:
		return tx.CodexBinStatusUpdating()
	case agentproto.BinaryPhaseRemoving:
		return tx.CodexBinStatusRemoving()
	case agentproto.BinaryPhaseCancelled:
		if !st.Installed {
			return tx.CodexBinStatusCancelled()
		}
	}
	if st.RestartRequired {
		return tx.CodexBinStatusRestartPending()
	}
	if !st.Installed {
		return tx.CodexBinStatusNotInstalled()
	}
	if st.UpdateAvailable && st.LatestVersion != "" {
		return tx.CodexBinStatusUpdateAvailFmt(st.InstalledVersion, st.LatestVersion)
	}
	return tx.CodexBinStatusReadyFmt(st.InstalledVersion)
}

func CodexBinErrorMessage(tx locales.Messages, st agentproto.ProviderBinaryState) string {
	switch st.ErrorKind {
	case "":
		return ""
	case "cancelled":
		if st.Installed {
			return tx.CodexBinStatusCancelled()
		}
		return ""
	case "unsupported_platform":
		return tx.CodexBinErrUnsupportedPlatform()
	case "download_failed":
		return tx.CodexBinErrDownloadFmt(st.ErrorDetail)
	case "checksum_mismatch":
		return tx.CodexBinErrChecksum()
	case "extract_failed":
		return tx.CodexBinErrExtract()
	case "verify_failed":
		return tx.CodexBinErrVerifyFmt(st.ErrorDetail)
	case "active_sessions":
		return tx.CodexBinErrActiveSessions()
	case "custom_path_in_managed":
		return tx.CodexBinErrCustomPathInManaged()
	case "custom_path_invalid":
		return tx.CodexBinErrCustomPathInvalid()
	case "update_command_failed":
		return tx.CodexBinErrUpdateCmdFmt(st.ErrorDetail)
	case "remove_failed", "remove_busy":
		return tx.CodexBinErrRemoveFmt(st.ErrorDetail)
	case "check_failed":
		return tx.CodexBinErrCheckFmt(st.ErrorDetail)
	default:
		return st.ErrorDetail
	}
}

func ExtCliStatusSummary(tx locales.Messages, title string, st agentproto.ProviderBinaryState) string {
	switch st.Phase {
	case agentproto.BinaryPhaseChecking:
		return tx.ExtCliStatusCheckingFmt(title)
	case agentproto.BinaryPhaseUpdating, agentproto.BinaryPhaseDownloading, agentproto.BinaryPhaseExtracting, agentproto.BinaryPhaseVerifying:
		return tx.ExtCliStatusUpdatingFmt(title)
	case agentproto.BinaryPhaseRemoving:
		return tx.ExtCliStatusRemovingFmt(title)
	case agentproto.BinaryPhaseCancelled:
		if !st.Installed {
			return tx.CodexBinStatusCancelled()
		}
	}
	if !st.Installed {
		return tx.CodexBinStatusNotInstalled()
	}
	if st.UpdateAvailable && st.LatestVersion != "" {
		return tx.CodexBinStatusUpdateAvailFmt(st.InstalledVersion, st.LatestVersion)
	}
	return tx.CodexBinStatusReadyFmt(st.InstalledVersion)
}

func ExtCliErrorMessage(tx locales.Messages, title string, st agentproto.ProviderBinaryState) string {
	switch st.ErrorKind {
	case "install_unavailable":
		return tx.ExtCliErrInstallUnavailFmt(st.ErrorDetail)
	case "custom_path_invalid":
		return tx.ExtCliErrCustomPathInvalidFmt(title)
	default:
		return CodexBinErrorMessage(tx, st)
	}
}

func AgyBinStatusSummary(tx locales.Messages, st agentproto.ProviderBinaryState) string {
	switch st.Phase {
	case agentproto.BinaryPhaseChecking:
		return tx.AgyBinStatusChecking()
	case agentproto.BinaryPhaseDownloading:
		dl := formatBinaryMegabytes(st.DownloadedBytes)
		tot := "?"
		if st.TotalBytes > 0 {
			tot = formatBinaryMegabytes(st.TotalBytes)
		}
		return tx.AgyBinStatusDownloadingFmt(dl, tot)
	case agentproto.BinaryPhaseExtracting:
		return tx.AgyBinStatusExtracting()
	case agentproto.BinaryPhaseVerifying:
		return tx.AgyBinStatusVerifying()
	case agentproto.BinaryPhaseUpdating:
		return tx.AgyBinStatusUpdating()
	case agentproto.BinaryPhaseRemoving:
		return tx.AgyBinStatusRemoving()
	case agentproto.BinaryPhaseCancelled:
		if !st.Installed {
			return tx.CodexBinStatusCancelled()
		}
	}
	if !st.Installed {
		return tx.CodexBinStatusNotInstalled()
	}
	if st.UpdateAvailable && st.LatestVersion != "" {
		return tx.CodexBinStatusUpdateAvailFmt(st.InstalledVersion, st.LatestVersion)
	}
	return tx.CodexBinStatusReadyFmt(st.InstalledVersion)
}

func AgyBinErrorMessage(tx locales.Messages, st agentproto.ProviderBinaryState) string {
	switch st.ErrorKind {
	case "":
		return ""
	case "cancelled":
		if st.Installed {
			return tx.CodexBinStatusCancelled()
		}
		return ""
	case "unsupported_platform":
		return tx.AgyBinErrUnsupportedPlatform()
	case "download_failed":
		return tx.CodexBinErrDownloadFmt(st.ErrorDetail)
	case "checksum_mismatch":
		return tx.CodexBinErrChecksum()
	case "extract_failed":
		return tx.AgyBinErrExtract()
	case "verify_failed":
		return tx.CodexBinErrVerifyFmt(st.ErrorDetail)
	case "active_sessions":
		return tx.AgyBinErrActiveSessions()
	case "custom_path_in_managed":
		return tx.AgyBinErrCustomPathInManaged()
	case "custom_path_invalid":
		return tx.AgyBinErrCustomPathInvalid()
	case "ipv6_required":
		return tx.AgyBinErrIPv6Required()
	case "large_page_kernel":
		return tx.AgyBinErrLargePageKernel()
	case "update_command_failed":
		return tx.CodexBinErrUpdateCmdFmt(st.ErrorDetail)
	case "remove_failed", "remove_busy":
		return tx.CodexBinErrRemoveFmt(st.ErrorDetail)
	case "check_failed":
		return tx.CodexBinErrCheckFmt(st.ErrorDetail)
	default:
		return st.ErrorDetail
	}
}

func formatBinaryMegabytes(bytes int64) string {
	if bytes <= 0 {
		return "0 MB"
	}
	mb := float64(bytes) / 1_000_000.0
	if mb < 0.1 {
		return fmt.Sprintf("%.0f KB", float64(bytes)/1_000.0)
	}
	return fmt.Sprintf("%.1f MB", mb)
}
