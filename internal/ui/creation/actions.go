package creation

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/hostsys"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
)

func (u *Controller) adaptMigration(featureID string, autoSend bool) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.InvalidateAllWindows()
		return
	}
	gen := u.host.ServerGen()
	u.LastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Project agentproto.Project        `json:"project"`
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
			Feature kongproto.FeaturePatch    `json:"feature"`
			Prompt  string                    `json:"prompt"`
		}
		err := u.host.CallLocalNode(ctx, "creation.migration.adapt", map[string]any{
			"feature_id": featureID,
			"auto_send":  autoSend,
		}, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
				u.host.InvalidateAllWindows()
				return
			}
			u.host.RecordLocalMutationAgentIndex(out.Index)
			draft := ""
			if !autoSend && out.Prompt != "" {
				draft = out.Prompt
			}
			u.host.SwitchToWorkspaceSession(out.Session.ID, draft)
			if u.host.RuntimeReady() {
				u.host.OpenMainWindow()
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) defaultVersionName() (string, bool) {
	if custom := strings.TrimSpace(u.Modals.PendingVersionName); custom != "" {
		return custom, false
	}
	if title := strings.TrimSpace(u.host.FirstCreationSessionTitle()); title != "" {
		switch title {
		case "创造模式", "Creation Mode", agentproto.CreationProjectName:
		default:
			return title, true
		}
	}
	return u.host.Msg().CreationDefaultVersionName(time.Now().Format("01-02 15:04")), true
}

func (u *Controller) runPromoteAndSwitch(meta BundleMeta, stateDir, fixedVersionID, saveName string, nameIsDefault, autoSave bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()

		hostKey, extraEnv, err := LoadOrCreateHostKey(meta.BundleID)
		var targetSlot string
		var receipt *kongproto.GateReceipt
		if err == nil {
			promoteOpts := workshopslot.PromoteOptions{
				StateDir:      stateDir,
				HostKey:       hostKey,
				HostBinary:    meta.HostBinary,
				ActiveSlot:    meta.ActiveSlot,
				BundleVersion: meta.BundleVersion,
				BundleSrcSHA:  meta.BundleSrcSHA256,
				BundleID:      meta.BundleID,
				TeamID:        meta.TeamID,
				ExtraHostEnv:  extraEnv,
			}
			targetSlot, receipt, err = workshopslot.PromotePendingWithCanary(ctx, promoteOpts)
			if err != nil && strings.Contains(err.Error(), "verify_failed_host_key") && len(extraEnv) == 0 {
				if rbErr := RebindHostKey(meta.BundleID, hostKey); rbErr == nil {
					targetSlot, receipt, err = workshopslot.PromotePendingWithCanary(ctx, promoteOpts)
				}
			}
		}

		versionID := strings.TrimSpace(fixedVersionID)
		if err == nil && receipt != nil && (autoSave || versionID == "") {
			if saved, sErr := workshopslot.SaveVersion(stateDir, kongproto.SaveVersionRequest{
				Name:          saveName,
				SourceSlot:    targetSlot,
				NameIsDefault: nameIsDefault,
				SetWorking:    true,
			}); sErr == nil && saved != nil {
				versionID = saved.ID
			}
		}

		u.runOnMain(func() {
			if err != nil {
				u.Applying = false
				u.ApplyErr = err.Error()
				u.host.OpenCreationPopoverOnFocusedPane()
				u.host.InvalidateAllWindows()
				return
			}
			u.Modals.PendingVersionName = ""
			u.Modals.SavingCurrentOpen = false
			u.Modals.SavingCurrentDraft = ""
			if swErr := u.switchSlotWithVersion(targetSlot, receipt.BuildID, versionID, "creation", receipt.ServerChanged); swErr != nil {
				u.Applying = false
				u.ApplyErr = swErr.Error()
				u.host.OpenCreationPopoverOnFocusedPane()
				u.host.InvalidateAllWindows()
			}
		})
	}()
}

func (u *Controller) applyPendingBuild() {
	if u.Applying {
		return
	}
	stateDir := u.host.StateDir()
	meta := u.CurrentBundleMeta()
	if meta.HostBinary == "" {
		u.ApplyErr = u.host.Msg().CreationErrorNoBundleHost()
		u.host.InvalidateAllWindows()
		return
	}
	saveName, nameIsDefault := u.defaultVersionName()
	u.Applying = true
	u.ApplyErr = ""
	u.host.InvalidateAllWindows()
	u.runPromoteAndSwitch(meta, stateDir, "", saveName, nameIsDefault, true)
}

func (u *Controller) saveVersion(sourceSlot, name string, forceNew bool) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.InvalidateAllWindows()
		return
	}
	cleanName := strings.TrimSpace(name)
	nameIsDefault := false
	if cleanName == "" {
		cleanName = u.host.Msg().CreationDefaultVersionName(time.Now().Format("01-02 15:04"))
		nameIsDefault = true
	}
	gen := u.host.ServerGen()
	u.LastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Version *kongproto.SavedVersion  `json:"version"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.version.save", map[string]any{
			"source_slot":     strings.TrimSpace(sourceSlot),
			"name":            cleanName,
			"name_is_default": nameIsDefault,
			"force_new":       forceNew,
		}, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
			} else {
				u.Status = out.Status
				u.Loaded = true
				u.Modals.SavingCurrentOpen = false
				u.Modals.SavingCurrentDraft = ""
				u.Modals.SavingCurrentSlot = ""
				if strings.TrimSpace(sourceSlot) == kongproto.SlotPending {
					u.Modals.PendingVersionName = ""
				}
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) renameVersion(versionID, newName string) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.InvalidateAllWindows()
		return
	}
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" {
		return
	}
	gen := u.host.ServerGen()
	u.LastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Version *kongproto.SavedVersion  `json:"version"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.version.rename", map[string]any{
			"version_id": versionID,
			"name":       trimmed,
		}, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
			} else {
				u.Status = out.Status
				u.Loaded = true
				u.Modals.RenamingVersionID = ""
				u.Modals.RenamingDraft = ""
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) deleteVersion(versionID string) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.InvalidateAllWindows()
		return
	}
	gen := u.host.ServerGen()
	u.LastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Status kongproto.StatusSnapshot `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.version.delete", map[string]any{
			"version_id": versionID,
		}, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
			} else {
				u.Status = out.Status
				u.Loaded = true
				u.Modals.ConfirmDeleteVersionID = ""
				if u.Modals.RenamingVersionID == versionID {
					u.Modals.RenamingVersionID = ""
					u.Modals.RenamingDraft = ""
				}
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) developFromVersion(versionID string) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.InvalidateAllWindows()
		return
	}
	gen := u.host.ServerGen()
	payload := u.bundlePayload(false)
	payload["version_id"] = strings.TrimSpace(versionID)
	payload["open_session"] = true
	u.LastErr = ""
	u.ApplyErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
			Status  kongproto.StatusSnapshot  `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.version.checkout", payload, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
				u.host.InvalidateAllWindows()
				return
			}
			u.Status = out.Status
			u.Loaded = true
			u.Modals.PendingVersionName = ""
			u.Modals.SavingCurrentOpen = false
			u.Modals.RenamingVersionID = ""
			u.Modals.ConfirmDeleteVersionID = ""
			u.host.RecordLocalMutationAgentIndex(out.Index)
			if out.Session.ID != "" {
				u.host.SwitchToWorkspaceSession(out.Session.ID, "")
			}
			u.host.CloseCreationPopoverOnFocusedPane()
			u.host.CloseSettingsSubpageAndWindow()
			if u.host.RuntimeReady() {
				u.host.OpenMainWindow()
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) switchToSavedVersion(v kongproto.SavedVersion) {
	if u.Applying {
		return
	}
	if !u.host.GatewayAvailable() {
		u.ApplyErr = u.host.Msg().SidebarNotConnected()
		u.host.InvalidateAllWindows()
		return
	}
	stateDir := u.host.StateDir()
	meta := u.CurrentBundleMeta()
	if meta.HostBinary == "" && !v.NeedsRebuild {
		u.ApplyErr = u.host.Msg().CreationErrorNoBundleHost()
		u.host.InvalidateAllWindows()
		return
	}
	gen := u.host.ServerGen()
	payload := u.bundlePayload(false)
	payload["version_id"] = v.ID
	u.Applying = true
	u.ApplyErr = ""
	u.LastErr = ""
	u.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out struct {
			ReadyForHotswap bool                     `json:"ready_for_hotswap"`
			Rebuilding      bool                     `json:"rebuilding"`
			VersionID       string                   `json:"version_id"`
			Status          kongproto.StatusSnapshot `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.version.stage_activate", payload, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				u.Applying = false
				return
			}
			if err != nil {
				u.Applying = false
				u.ApplyErr = err.Error()
				u.host.OpenCreationPopoverOnFocusedPane()
				u.host.InvalidateAllWindows()
				return
			}
			u.Status = out.Status
			u.Loaded = true
			if out.Rebuilding || !out.ReadyForHotswap {
				u.Applying = false
				if strings.TrimSpace(v.Name) != "" {
					u.Modals.PendingVersionName = v.Name
				}
				u.host.InvalidateAllWindows()
				return
			}
			if meta.HostBinary == "" {
				u.Applying = false
				u.ApplyErr = u.host.Msg().CreationErrorNoBundleHost()
				u.host.OpenCreationPopoverOnFocusedPane()
				u.host.InvalidateAllWindows()
				return
			}
			u.runPromoteAndSwitch(meta, stateDir, v.ID, v.Name, false, false)
		})
	}()
}

func (u *Controller) RevertToFactory() {
	if u.Applying {
		return
	}
	u.Applying = true
	u.ApplyErr = ""
	u.host.InvalidateAllWindows()
	if err := u.SwitchSlot(kongproto.SlotFactory, "factory", "user_revert", true); err != nil {
		u.Applying = false
		u.ApplyErr = err.Error()
		u.host.OpenCreationPopoverOnFocusedPane()
		u.host.InvalidateAllWindows()
	}
}

func (u *Controller) SwitchSlot(targetSlot, buildID, reason string, serverChanged bool) error {
	return u.switchSlotWithVersion(targetSlot, buildID, "", reason, serverChanged)
}

func (u *Controller) switchSlotWithVersion(targetSlot, buildID, versionID, reason string, serverChanged bool) error {
	stateDir := u.host.StateDir()
	snapPath := workshopslot.UISnapshotPath(stateDir)
	if err := u.host.SaveUISnapshot(snapPath); err != nil {
		return fmt.Errorf("save ui snapshot: %w", err)
	}
	if err := workshopslot.SetActiveSlotWithVersion(stateDir, targetSlot, reason, buildID, versionID); err != nil {
		return fmt.Errorf("activate slot %s: %w", targetSlot, err)
	}
	u.SwitchingToSlot = targetSlot

	meta := u.CurrentBundleMeta()
	args := []string{
		"--slot=" + targetSlot,
		"--restore-snapshot=" + snapPath,
	}
	env := u.host.WithMetalHUDLaunchEnv(respawnEnv(stateDir, targetSlot))

	u.host.DisconnectServerClient()
	serverStopped := false
	if serverChanged {
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		// Switching builds is an explicit user action that restarts the
		// server into the new slot, so the interruption is already confirmed.
		u.host.StopLocalServerForce(ctx)
		cancel()
		serverStopped = true
	}

	plan := SwitchPlan{
		TargetSlot:    targetSlot,
		BuildID:       buildID,
		Reason:        reason,
		ServerChanged: serverChanged,
		ServerStopped: serverStopped,
		HostBinary:    meta.HostBinary,
		SnapshotPath:  snapPath,
		Args:          args,
		Env:           env,
	}
	if u.SlotSwitchHook != nil {
		return u.SlotSwitchHook(plan)
	}
	if meta.HostBinary == "" {
		return fmt.Errorf("%s", u.host.Msg().CreationErrorNoBundleHost())
	}
	if err := hostsys.SpawnCreationRespawn(os.Getpid(), meta.HostBinary, args, env); err != nil {
		return err
	}
	u.host.AllowQuitAndExit()
	return nil
}

func respawnEnv(stateDir, targetSlot string) []string {
	drop := map[string]bool{
		"KONG_ACTIVE_SLOT":          true,
		"KONG_BOOT_FALLBACK_REASON": true,
		"KONG_UPGRADED_FROM_SLOT":   true,
		"KONG_SERVER_BIN":           true,
		"MTL_HUD_ENABLED":           true,
		"MTL_HUD_DISABLE_MENU_BAR":  true,
		"MTL_HUD_ELEMENTS":          true,
	}
	var env []string
	for _, entry := range os.Environ() {
		k, _, ok := strings.Cut(entry, "=")
		if !ok || drop[k] {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "KONG_ACTIVE_SLOT="+targetSlot)
	if strings.TrimSpace(os.Getenv("KONG_STATE_DIR")) == "" && stateDir != "" {
		env = append(env, "KONG_STATE_DIR="+stateDir)
	}
	return env
}

func formatClipboardLog(buildLog, errText string) string {
	logStr := strings.TrimSpace(buildLog)
	errStr := strings.TrimSpace(errText)
	switch {
	case errStr != "" && logStr != "":
		if strings.Contains(logStr, errStr) {
			return logStr
		}
		return errStr + "\n\n" + logStr
	case logStr != "":
		return logStr
	default:
		return errStr
	}
}
