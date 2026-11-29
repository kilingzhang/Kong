package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/hostsys"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	settingsui "kong/internal/ui/settings"
	"kong/internal/workshopslot"
	"os"
	"strconv"
	"strings"
	"time"
)

func (a *app) adaptCreationMigration(featureID string, autoSend bool) {
	gw := a.gateway()
	if gw == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	a.creation.lastErr = ""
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
		_, err := gw.CallNode(ctx, "", "creation.migration.adapt", map[string]any{
			"feature_id": featureID,
			"auto_send":  autoSend,
		}, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.recordLocalMutationAgentIndex(out.Index)
			a.section = sectionWorkspace
			a.bindActivePaneToSession(out.Session.ID)
			if !autoSend && out.Prompt != "" {
				if wl := a.ensureLayout(); wl != nil {
					if win := wl.activeWindow(); win != nil && win.FocusedBlockID != "" {
						pv := a.agent.ensurePaneView(win.FocusedBlockID)
						pv.draft = out.Prompt
					}
				}
			}
			if a.winLifecycle.runtimeReady {
				a.openMainWindow()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) defaultCreationVersionName() (string, bool) {
	if custom := strings.TrimSpace(a.creation.modals.pendingVersionName); custom != "" {
		return custom, false
	}
	for _, sess := range a.agent.index.Sessions {
		if sess.IsCreation() {
			title := strings.TrimSpace(sess.Title)
			switch title {
			case "", "创造模式", "Creation Mode", agentproto.CreationProjectName:
			default:
				return title, true
			}
			break
		}
	}
	return a.msg().CreationDefaultVersionName(time.Now().Format("01-02 15:04")), true
}

func (a *app) runCreationPromoteAndSwitch(meta creationBundleMeta, stateDir, fixedVersionID, saveName string, nameIsDefault, autoSave bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()

		hostKey, extraEnv, err := loadOrCreateCreationHostKey(meta.BundleID)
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
				if rbErr := rebindCreationHostKey(meta.BundleID, hostKey); rbErr == nil {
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

		a.runOnCreationMain(func() {
			if err != nil {
				a.creation.applying = false
				a.creation.applyErr = err.Error()
				a.openCreationPopoverOnFocusedPane()
				a.invalidateAllWindows()
				return
			}
			a.creation.modals.pendingVersionName = ""
			a.creation.modals.savingCurrentOpen = false
			a.creation.modals.savingCurrentDraft = ""
			if swErr := a.switchCreationSlotWithVersion(targetSlot, receipt.BuildID, versionID, "creation", receipt.ServerChanged); swErr != nil {
				a.creation.applying = false
				a.creation.applyErr = swErr.Error()
				a.openCreationPopoverOnFocusedPane()
				a.invalidateAllWindows()
			}
		})
	}()
}

func (a *app) applyPendingCreationBuild() {
	if a.creation.applying {
		return
	}
	stateDir := a.agentStateDir()
	meta := currentCreationBundleMeta(a)
	if meta.HostBinary == "" {
		a.creation.applyErr = a.msg().CreationErrorNoBundleHost()
		a.invalidateAllWindows()
		return
	}
	saveName, nameIsDefault := a.defaultCreationVersionName()
	a.creation.applying = true
	a.creation.applyErr = ""
	a.invalidateAllWindows()
	a.runCreationPromoteAndSwitch(meta, stateDir, "", saveName, nameIsDefault, true)
}

func (a *app) saveCreationVersion(sourceSlot, name string, forceNew bool) {
	gw := a.gateway()
	if gw == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	cleanName := strings.TrimSpace(name)
	nameIsDefault := false
	if cleanName == "" {
		cleanName = a.msg().CreationDefaultVersionName(time.Now().Format("01-02 15:04"))
		nameIsDefault = true
	}
	gen := a.server.gen
	a.creation.lastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Version *kongproto.SavedVersion  `json:"version"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.version.save", map[string]any{
			"source_slot":     strings.TrimSpace(sourceSlot),
			"name":            cleanName,
			"name_is_default": nameIsDefault,
			"force_new":       forceNew,
		}, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
			} else {
				a.creation.status = out.Status
				a.creation.loaded = true
				a.creation.modals.savingCurrentOpen = false
				a.creation.modals.savingCurrentDraft = ""
				a.creation.modals.savingCurrentSlot = ""
				if strings.TrimSpace(sourceSlot) == kongproto.SlotPending {
					a.creation.modals.pendingVersionName = ""
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) renameCreationVersion(versionID, newName string) {
	gw := a.gateway()
	if gw == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" {
		return
	}
	gen := a.server.gen
	a.creation.lastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Version *kongproto.SavedVersion  `json:"version"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.version.rename", map[string]any{
			"version_id": versionID,
			"name":       trimmed,
		}, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
			} else {
				a.creation.status = out.Status
				a.creation.loaded = true
				a.creation.modals.renamingVersionID = ""
				a.creation.modals.renamingDraft = ""
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) deleteCreationVersion(versionID string) {
	gw := a.gateway()
	if gw == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	a.creation.lastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Status kongproto.StatusSnapshot `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.version.delete", map[string]any{
			"version_id": versionID,
		}, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
			} else {
				a.creation.status = out.Status
				a.creation.loaded = true
				a.creation.modals.confirmDeleteVersionID = ""
				if a.creation.modals.renamingVersionID == versionID {
					a.creation.modals.renamingVersionID = ""
					a.creation.modals.renamingDraft = ""
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) developFromCreationVersion(versionID string) {
	gw := a.gateway()
	if gw == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	payload := a.creationBundlePayload(false)
	payload["version_id"] = strings.TrimSpace(versionID)
	payload["open_session"] = true
	a.creation.lastErr = ""
	a.creation.applyErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
			Status  kongproto.StatusSnapshot  `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.version.checkout", payload, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			a.creation.status = out.Status
			a.creation.loaded = true
			a.creation.modals.pendingVersionName = ""
			a.creation.modals.savingCurrentOpen = false
			a.creation.modals.renamingVersionID = ""
			a.creation.modals.confirmDeleteVersionID = ""
			a.recordLocalMutationAgentIndex(out.Index)
			if out.Session.ID != "" {
				a.section = sectionWorkspace
				a.bindActivePaneToSession(out.Session.ID)
			}
			if wl := a.ensureLayout(); wl != nil {
				if win := wl.activeWindow(); win != nil && win.FocusedBlockID != "" {
					if pv := a.agent.panes[win.FocusedBlockID]; pv != nil {
						pv.reqDeck.creationPopoverOpen = false
					}
				}
			}
			a.settings.NavigateSubpage("")
			if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
				a.winLifecycle.settingsWin.Close()
			}
			if a.winLifecycle.runtimeReady {
				a.openMainWindow()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) switchToSavedCreationVersion(v kongproto.SavedVersion) {
	if a.creation.applying {
		return
	}
	gw := a.gateway()
	if gw == nil {
		a.creation.applyErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	stateDir := a.agentStateDir()
	meta := currentCreationBundleMeta(a)
	if meta.HostBinary == "" && !v.NeedsRebuild {
		a.creation.applyErr = a.msg().CreationErrorNoBundleHost()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	payload := a.creationBundlePayload(false)
	payload["version_id"] = v.ID
	a.creation.applying = true
	a.creation.applyErr = ""
	a.creation.lastErr = ""
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out struct {
			ReadyForHotswap bool                     `json:"ready_for_hotswap"`
			Rebuilding      bool                     `json:"rebuilding"`
			VersionID       string                   `json:"version_id"`
			Status          kongproto.StatusSnapshot `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.version.stage_activate", payload, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				a.creation.applying = false
				return
			}
			if err != nil {
				a.creation.applying = false
				a.creation.applyErr = err.Error()
				a.openCreationPopoverOnFocusedPane()
				a.invalidateAllWindows()
				return
			}
			a.creation.status = out.Status
			a.creation.loaded = true
			if out.Rebuilding || !out.ReadyForHotswap {
				a.creation.applying = false
				if strings.TrimSpace(v.Name) != "" {
					a.creation.modals.pendingVersionName = v.Name
				}
				a.invalidateAllWindows()
				return
			}
			if meta.HostBinary == "" {
				a.creation.applying = false
				a.creation.applyErr = a.msg().CreationErrorNoBundleHost()
				a.openCreationPopoverOnFocusedPane()
				a.invalidateAllWindows()
				return
			}
			a.runCreationPromoteAndSwitch(meta, stateDir, v.ID, v.Name, false, false)
		})
	}()
}

func (a *app) revertToFactoryBuild() {
	if a.creation.applying {
		return
	}
	a.creation.applying = true
	a.creation.applyErr = ""
	a.invalidateAllWindows()
	if err := a.switchCreationSlot(kongproto.SlotFactory, "factory", "user_revert", true); err != nil {
		a.creation.applying = false
		a.creation.applyErr = err.Error()
		a.openCreationPopoverOnFocusedPane()
		a.invalidateAllWindows()
	}
}

type creationSwitchPlan struct {
	TargetSlot    string
	BuildID       string
	Reason        string
	ServerChanged bool
	ServerStopped bool
	HostBinary    string
	SnapshotPath  string
	Args          []string
	Env           []string
}

var creationSlotSwitchHook func(plan creationSwitchPlan) error

func (a *app) switchCreationSlot(targetSlot, buildID, reason string, serverChanged bool) error {
	return a.switchCreationSlotWithVersion(targetSlot, buildID, "", reason, serverChanged)
}

func (a *app) switchCreationSlotWithVersion(targetSlot, buildID, versionID, reason string, serverChanged bool) error {
	stateDir := a.agentStateDir()
	snapPath := workshopslot.UISnapshotPath(stateDir)
	if err := a.saveCreationUISnapshot(snapPath); err != nil {
		return fmt.Errorf("save ui snapshot: %w", err)
	}
	if err := workshopslot.SetActiveSlotWithVersion(stateDir, targetSlot, reason, buildID, versionID); err != nil {
		return fmt.Errorf("activate slot %s: %w", targetSlot, err)
	}
	a.creation.switchingToSlot = targetSlot

	meta := currentCreationBundleMeta(a)
	args := []string{
		"--slot=" + targetSlot,
		"--restore-snapshot=" + snapPath,
	}
	env := creationRespawnEnv(stateDir, targetSlot)
	env = withMetalHUDLaunchEnv(env, false)

	a.disconnectServerClient()
	serverStopped := false
	if serverChanged {
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		// Switching builds is an explicit user action that restarts the
		// server into the new slot, so the interruption is already confirmed.
		_ = daemonctl.Stop(ctx, a.server.cfg, daemonctl.StopOptions{Force: true})
		cancel()
		serverStopped = true
	}

	plan := creationSwitchPlan{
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
	if creationSlotSwitchHook != nil {
		return creationSlotSwitchHook(plan)
	}
	if meta.HostBinary == "" {
		return a.msgErrorNoBundleHost()
	}
	if err := hostsys.SpawnCreationRespawn(os.Getpid(), meta.HostBinary, args, env); err != nil {
		return err
	}
	a.allowQuit = true
	if a.winLifecycle.runtimeReady {
		mygo.App.Quit()
	}
	return nil
}

// clientRelaunchPlan is the isolated client restart used by settings that
// need a fresh process but must keep the running kongd and its sessions.
type clientRelaunchPlan struct {
	Reason       string
	SnapshotPath string
	HostBinary   string
	Args         []string
	Env          []string
}

var clientRelaunchHook func(plan clientRelaunchPlan) error

func (a *app) msgErrorNoBundleHost() error {
	return fmt.Errorf("%s", a.msg().CreationErrorNoBundleHost())
}

func creationRespawnEnv(stateDir, targetSlot string) []string {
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

type uiContinuityPaneDraft struct {
	SessionID       string `json:"session_id,omitempty"`
	Draft           string `json:"draft,omitempty"`
	ModelOverride   string `json:"model_override,omitempty"`
	EffortOverride  string `json:"effort_override,omitempty"`
	SandboxOverride string `json:"sandbox_override,omitempty"`
	TargetProjectID string `json:"target_project_id,omitempty"`
}

type uiContinuitySnapshot struct {
	V                int                              `json:"v"`
	SavedAt          string                           `json:"saved_at"`
	Section          string                           `json:"section,omitempty"`
	Collapsed        bool                             `json:"collapsed,omitempty"`
	ActiveWindowID   string                           `json:"active_window_id,omitempty"`
	Windows          []*WorkspaceWindow               `json:"windows,omitempty"`
	Blocks           map[string]*UIBlock              `json:"blocks,omitempty"`
	PaneDrafts       map[string]uiContinuityPaneDraft `json:"pane_drafts,omitempty"`
	SelectedProject  string                           `json:"selected_project,omitempty"`
	SettingsOpen     bool                             `json:"settings_open,omitempty"`
	SettingsSelected int                              `json:"settings_selected,omitempty"`
	SettingsSubpage  string                           `json:"settings_subpage,omitempty"`
}

func (a *app) saveCreationUISnapshot(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	a.flushComposerDraftsNow()
	wl := a.ensureLayout()
	drafts := make(map[string]uiContinuityPaneDraft)
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		if pv.draft == "" && pv.pickerUI.modelOverride == "" && pv.pickerUI.effortOverride == "" && pv.pickerUI.sandboxOverride == "" && pv.targetProjectID == "" {
			continue
		}
		var sessID string
		if blk := wl.Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
		}
		drafts[blockID] = uiContinuityPaneDraft{
			SessionID:       sessID,
			Draft:           pv.draft,
			ModelOverride:   pv.pickerUI.modelOverride,
			EffortOverride:  pv.pickerUI.effortOverride,
			SandboxOverride: pv.pickerUI.sandboxOverride,
			TargetProjectID: pv.targetProjectID,
		}
	}
	snap := uiContinuitySnapshot{
		V:                1,
		SavedAt:          time.Now().UTC().Format(time.RFC3339),
		Section:          a.section,
		Collapsed:        a.collapsed,
		ActiveWindowID:   wl.ActiveWindowID,
		Windows:          wl.Windows,
		Blocks:           wl.Blocks,
		PaneDrafts:       drafts,
		SelectedProject:  a.agent.sidebarSearch.selectedProjectID,
		SettingsOpen:     a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed(),
		SettingsSelected: a.settings.Nav.Selected,
		SettingsSubpage:  a.settings.Nav.Subpage,
	}
	return workshopslot.WriteJSONAtomic(path, snap)
}

func (a *app) restoreCreationUISnapshot(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	var snap uiContinuitySnapshot
	if err := workshopslot.ReadJSONFile(path, &snap); err != nil {
		return
	}
	_ = os.Remove(path)
	if snap.V != 1 {
		return
	}
	if snap.Section != "" {
		a.section = snap.Section
	}
	a.collapsed = snap.Collapsed
	if snap.SelectedProject != "" {
		a.agent.sidebarSearch.selectedProjectID = snap.SelectedProject
	}
	if len(snap.Windows) > 0 && len(snap.Blocks) > 0 {
		maxSuffix := 0
		bump := func(id string) {
			if idx := strings.LastIndexByte(id, '-'); idx >= 0 {
				if n, err := strconv.Atoi(id[idx+1:]); err == nil && n > maxSuffix {
					maxSuffix = n
				}
			}
		}
		for _, w := range snap.Windows {
			bump(w.ID)
			for _, l := range w.Layers {
				bump(l.ID)
				var walk func(n *SplitNode)
				walk = func(n *SplitNode) {
					if n == nil {
						return
					}
					bump(n.ID)
					walk(n.First)
					walk(n.Second)
				}
				walk(l.Layout)
			}
		}
		for bid := range snap.Blocks {
			bump(bid)
		}
		a.layout = &workspaceLayout{
			Windows:        snap.Windows,
			ActiveWindowID: snap.ActiveWindowID,
			Blocks:         snap.Blocks,
			nextID:         maxSuffix + 1,
			onDeleteBlock: func(blockID string) {
				a.explorer().DestroyFilePreviewPane(blockID)
				a.explorer().DestroyExplorerPane(blockID)
				a.destroyGitChangesPane(blockID)
				a.destroyRightPanelPane(blockID)
				delete(a.agent.panes, blockID)
			},
		}
		if a.layout.activeWindow() == nil && len(a.layout.Windows) > 0 {
			a.layout.ActiveWindowID = a.layout.Windows[0].ID
		}
	}
	for blockID, d := range snap.PaneDrafts {
		pv := a.agent.ensurePaneView(blockID)
		pv.scrollAnchor.lastSessionID = d.SessionID
		pv.draft = d.Draft
		pv.pickerUI.modelOverride = d.ModelOverride
		pv.pickerUI.effortOverride = d.EffortOverride
		pv.pickerUI.sandboxOverride = d.SandboxOverride
		pv.targetProjectID = d.TargetProjectID
		if d.SessionID == "" {
			pv.composerSelProject = d.TargetProjectID
			if pv.composerSelProject == "" {
				if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
					if proj, ok := a.agentPaneProject(blk); ok {
						pv.composerSelProject = proj.ID
					}
				}
			}
		}
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil {
			a.restoreComposerDraftMissingFieldsForPane(blk, pv)
		}
	}
	if snap.SettingsSelected >= 0 && snap.SettingsSelected < len(settingsui.Categories) {
		a.settings.Nav.Selected = snap.SettingsSelected
	}
	a.settings.Nav.Subpage = snap.SettingsSubpage
}

func formatCreationClipboardLog(buildLog, errText string) string {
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
