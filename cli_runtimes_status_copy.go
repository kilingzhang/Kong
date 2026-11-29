package main

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

func codexBinBadge(c *ui.Context, p uiPalette, label string, bg, fg ui.Color) {
	_ = p
	ui.Row(c).Height(18).Padding(0, 6).Radius(5).AlignItems(ui.Center).Shrink(0).
		Background(bg).Children(func() {
		ui.Text(c, label).FontSize(10.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func codexBinSourceLabel(tx locales.Messages, source string) string {
	switch source {
	case agentsvc.BinarySourceManaged:
		return tx.CodexBinSourceManaged()
	case agentsvc.BinarySourceHomebrew:
		return tx.CodexBinSourceHomebrew()
	case agentsvc.BinarySourceNpm:
		return tx.CodexBinSourceNpm()
	case agentsvc.BinarySourcePnpm:
		return tx.CodexBinSourcePnpm()
	case agentsvc.BinarySourceBun:
		return tx.CodexBinSourceBun()
	case agentsvc.BinarySourceYarn:
		return tx.CodexBinSourceYarn()
	case agentsvc.BinarySourceVolta:
		return tx.CodexBinSourceVolta()
	case agentsvc.BinarySourceMise:
		return tx.CodexBinSourceMise()
	case agentsvc.BinarySourceNative:
		return tx.CodexBinSourceNative()
	case agentsvc.BinarySourceVitePlus:
		return tx.CodexBinSourceVitePlus()
	case agentsvc.BinarySourceCustom:
		return tx.CodexBinSourceCustom()
	case agentsvc.BinarySourceSystem:
		return tx.CodexBinSourceSystem()
	default:
		return ""
	}
}

func codexBinStatusDotColor(p uiPalette, st agentsvc.ProviderBinaryState) ui.Color {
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

func codexBinStatusSummary(tx locales.Messages, st agentsvc.ProviderBinaryState) string {
	switch st.Phase {
	case agentsvc.BinaryPhaseChecking:
		return tx.CodexBinStatusChecking()
	case agentsvc.BinaryPhaseDownloading:
		dl := formatBinaryMegabytes(st.DownloadedBytes)
		tot := "?"
		if st.TotalBytes > 0 {
			tot = formatBinaryMegabytes(st.TotalBytes)
		}
		return tx.CodexBinStatusDownloadingFmt(dl, tot)
	case agentsvc.BinaryPhaseExtracting:
		return tx.CodexBinStatusExtracting()
	case agentsvc.BinaryPhaseVerifying:
		return tx.CodexBinStatusVerifying()
	case agentsvc.BinaryPhaseUpdating:
		return tx.CodexBinStatusUpdating()
	case agentsvc.BinaryPhaseRemoving:
		return tx.CodexBinStatusRemoving()
	case agentsvc.BinaryPhaseCancelled:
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

func codexBinErrorMessage(tx locales.Messages, st agentsvc.ProviderBinaryState) string {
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

func extCliStatusSummary(tx locales.Messages, title string, st agentsvc.ProviderBinaryState) string {
	switch st.Phase {
	case agentsvc.BinaryPhaseChecking:
		return tx.ExtCliStatusCheckingFmt(title)
	case agentsvc.BinaryPhaseUpdating, agentsvc.BinaryPhaseDownloading, agentsvc.BinaryPhaseExtracting, agentsvc.BinaryPhaseVerifying:
		return tx.ExtCliStatusUpdatingFmt(title)
	case agentsvc.BinaryPhaseRemoving:
		return tx.ExtCliStatusRemovingFmt(title)
	case agentsvc.BinaryPhaseCancelled:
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

func extCliErrorMessage(tx locales.Messages, title string, st agentsvc.ProviderBinaryState) string {
	switch st.ErrorKind {
	case "install_unavailable":
		return tx.ExtCliErrInstallUnavailFmt(st.ErrorDetail)
	case "custom_path_invalid":
		return tx.ExtCliErrCustomPathInvalidFmt(title)
	default:
		return codexBinErrorMessage(tx, st)
	}
}

func agyBinStatusSummary(tx locales.Messages, st agentsvc.ProviderBinaryState) string {
	switch st.Phase {
	case agentsvc.BinaryPhaseChecking:
		return tx.AgyBinStatusChecking()
	case agentsvc.BinaryPhaseDownloading:
		dl := formatBinaryMegabytes(st.DownloadedBytes)
		tot := "?"
		if st.TotalBytes > 0 {
			tot = formatBinaryMegabytes(st.TotalBytes)
		}
		return tx.AgyBinStatusDownloadingFmt(dl, tot)
	case agentsvc.BinaryPhaseExtracting:
		return tx.AgyBinStatusExtracting()
	case agentsvc.BinaryPhaseVerifying:
		return tx.AgyBinStatusVerifying()
	case agentsvc.BinaryPhaseUpdating:
		return tx.AgyBinStatusUpdating()
	case agentsvc.BinaryPhaseRemoving:
		return tx.AgyBinStatusRemoving()
	case agentsvc.BinaryPhaseCancelled:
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

func agyBinErrorMessage(tx locales.Messages, st agentsvc.ProviderBinaryState) string {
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
