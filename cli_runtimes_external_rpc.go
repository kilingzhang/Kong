package main

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/locales"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)

func (a *app) ensureExtCLIMaps() {
	if a.agent.binExtB.extBinaries == nil {
		a.agent.binExtB.extBinaries = make(map[string]agentproto.ProviderBinaryState)
	}
	if a.agent.binExtB.extBinaryLoaded == nil {
		a.agent.binExtB.extBinaryLoaded = make(map[string]bool)
	}
	if a.agent.binExtB.extBinaryReqBusy == nil {
		a.agent.binExtB.extBinaryReqBusy = make(map[string]bool)
	}
	if a.agent.binExtB.extBinariesByServer == nil {
		a.agent.binExtB.extBinariesByServer = make(map[string]map[string]agentproto.ProviderBinaryState)
	}
	if a.agent.binExtB.extBinariesServerLoaded == nil {
		a.agent.binExtB.extBinariesServerLoaded = make(map[string]bool)
	}
	if a.agent.binExtB.extBinariesServerLoading == nil {
		a.agent.binExtB.extBinariesServerLoading = make(map[string]bool)
	}
	if a.agent.binExtB.extBinariesServerFailedAt == nil {
		a.agent.binExtB.extBinariesServerFailedAt = make(map[string]time.Time)
	}
	if a.agent.binExtB.extModels == nil {
		a.agent.binExtB.extModels = make(map[string][]agentproto.ModelOption)
	}
	if a.agent.binExtB.extModelsLoaded == nil {
		a.agent.binExtB.extModelsLoaded = make(map[string]bool)
	}
	if a.agent.binExtB.extModelsLoading == nil {
		a.agent.binExtB.extModelsLoading = make(map[string]bool)
	}
	if a.agent.binExtB.extModelsFailedAt == nil {
		a.agent.binExtB.extModelsFailedAt = make(map[string]time.Time)
	}
}

func (a *app) customPathPrefForExtDriver(driver string) string {
	switch driver {
	case agentproto.EngineClaude:
		return a.prefs.Integrations.ClaudeBinaryPath
	case agentproto.EngineCursor:
		return a.prefs.Integrations.CursorBinaryPath
	case agentproto.EngineOpenCode:
		return a.prefs.Integrations.OpenCodeBinaryPath
	case agentproto.EngineGrok:
		return a.prefs.Integrations.GrokBinaryPath
	case agentproto.EnginePi:
		return a.prefs.Integrations.PiBinaryPath
	case agentproto.EngineKimi:
		return a.prefs.Integrations.KimiBinaryPath
	default:
		return ""
	}
}

func (a *app) currentExternalCLIBinaryState(driver string) agentproto.ProviderBinaryState {
	a.ensureExtCLIMaps()
	if a.agent.binExtB.extBinaryLoaded[driver] {
		return a.agent.binExtB.extBinaries[driver]
	}
	customPath := a.customPathPrefForExtDriver(driver)
	mode := agentproto.BinaryModeAuto
	if customPath != "" {
		mode = agentproto.BinaryModeCustom
	}
	return agentproto.ProviderBinaryState{
		Driver: driver,
		Config: agentproto.ProviderBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   customPath,
			Channel:            agentproto.BinaryChannelStable,
			AutoUpdateEngines:  a.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       a.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: a.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentproto.BinaryPhaseIdle,
	}
}

func (a *app) applyExternalCLIBinaryState(st agentproto.ProviderBinaryState) {
	if st.Driver == "" {
		return
	}
	a.ensureExtCLIMaps()
	a.agent.binExtB.extBinaries[st.Driver] = st
	a.agent.binExtB.extBinaryLoaded[st.Driver] = true
}

func (a *app) applyCLIRuntimeBinaryState(st agentproto.ProviderBinaryState) {
	switch st.Driver {
	case agentproto.EngineCodex:
		a.applyCodexBinaryState(st)
	case agentproto.EngineAntigravity:
		a.applyAntigravityBinaryState(st)
	default:
		a.applyExternalCLIBinaryState(st)
	}
}

func (a *app) currentCLIRuntimeBinaryState(driver string) agentproto.ProviderBinaryState {
	switch driver {
	case agentproto.EngineCodex:
		return a.currentCodexBinaryState()
	case agentproto.EngineAntigravity:
		return a.currentAntigravityBinaryState()
	default:
		a.ensureExtCLIMaps()
		return a.agent.binExtB.extBinaries[driver]
	}
}

func (a *app) setCLIRuntimeReqBusy(driver string, busy bool) {
	switch driver {
	case agentproto.EngineCodex:
		a.agent.binCodex.binaryReqBusy = busy
	case agentproto.EngineAntigravity:
		a.agent.binExtA.agyBinaryReqBusy = busy
	default:
		a.ensureExtCLIMaps()
		a.agent.binExtB.extBinaryReqBusy[driver] = busy
	}
}

const extBinariesRetryCooldown = 5 * time.Second

func (a *app) externalCLIBinaryStateForServer(serverID, driver string) (agentproto.ProviderBinaryState, bool) {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	drv := agentproto.NormalizeEngine(driver)
	if sid == localServerID {
		return a.currentExternalCLIBinaryState(drv), a.agent.binExtB.extBinaryLoaded[drv]
	}
	if byDrv := a.agent.binExtB.extBinariesByServer[sid]; byDrv != nil {
		if st, ok := byDrv[drv]; ok {
			return st, true
		}
	}
	failedRecently := false
	if failedAt, ok := a.agent.binExtB.extBinariesServerFailedAt[sid]; ok && time.Since(failedAt) < extBinariesRetryCooldown {
		failedRecently = true
	}
	if !a.agent.binExtB.extBinariesServerLoaded[sid] && !a.agent.binExtB.extBinariesServerLoading[sid] && !failedRecently {
		a.refreshExternalCLIBinariesForServerAsync(sid)
	}
	return agentproto.ProviderBinaryState{Driver: drv, Phase: agentproto.BinaryPhaseIdle}, a.agent.binExtB.extBinariesServerLoaded[sid]
}

func (a *app) refreshExternalCLIBinariesForServerAsync(serverID string) {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.refreshExternalCLIBinariesAsync()
		return
	}
	if a.agent.binExtB.extBinariesServerLoading[sid] {
		return
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	a.agent.binExtB.extBinariesServerLoading[sid] = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentproto.ProviderBinaryState
		_, err := a.callServerNode(ctx, sid, "provider.binary.list", nil, &m)
		a.runOnCodexBinaryMain(func() {
			a.ensureExtCLIMaps()
			a.agent.binExtB.extBinariesServerLoading[sid] = false
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.agent.binExtB.extBinariesServerFailedAt[sid] = time.Now()
				return
			}
			delete(a.agent.binExtB.extBinariesServerFailedAt, sid)
			a.agent.binExtB.extBinariesServerLoaded[sid] = true
			prev := a.agent.binExtB.extBinariesByServer[sid]
			changed := len(prev) != len(m)
			if !changed {
				for k, v := range m {
					pv, ok := prev[k]
					if !ok || pv.Installed != v.Installed || pv.ExecutablePath != v.ExecutablePath ||
						pv.InstalledVersion != v.InstalledVersion || pv.AuthStatus != v.AuthStatus ||
						pv.Phase != v.Phase {
						changed = true
						break
					}
				}
			}
			a.agent.binExtB.extBinariesByServer[sid] = m
			if changed {
				a.invalidateAllWindows()
			}
		})
	})
}

func (a *app) externalEngineModelsKey(serverID, engine string) string {
	return normalizeServerID(serverID) + "::" + agentproto.NormalizeEngine(engine)
}

const extModelsRetryCooldown = 15 * time.Second

func (a *app) externalEngineModelsLoadingForServer(serverID, engine string) bool {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	return a.agent.binExtB.extModelsLoading[a.externalEngineModelsKey(sid, eng)]
}

func (a *app) externalEngineModelsForServer(serverID, engine string) []agentproto.ModelOption {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	key := a.externalEngineModelsKey(sid, eng)
	if models, ok := a.agent.binExtB.extModels[key]; ok && len(models) > 0 {
		return models
	}
	failedRecently := false
	if failedAt, ok := a.agent.binExtB.extModelsFailedAt[key]; ok && time.Since(failedAt) < extModelsRetryCooldown {
		failedRecently = true
	}
	if !a.agent.binExtB.extModelsLoaded[key] && !a.agent.binExtB.extModelsLoading[key] && !failedRecently {
		st, _ := a.externalCLIBinaryStateForServer(sid, eng)
		if st.Installed {
			a.refreshExternalEngineModelsAsync(sid, eng, false)
		}
	}
	return a.agent.binExtB.extModels[key]
}

func (a *app) refreshExternalEngineModelsAsync(serverID, engine string, refresh bool) {
	a.ensureExtCLIMaps()
	sid := normalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	if !isSecondaryOptionalCLIDriver(eng) {
		return
	}
	key := a.externalEngineModelsKey(sid, eng)
	if a.agent.binExtB.extModelsLoading[key] {
		return
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	a.agent.binExtB.extModelsLoading[key] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var resp struct {
			Driver string                   `json:"driver"`
			Models []agentproto.ModelOption `json:"models"`
		}
		_, err := a.callServerNode(ctx, sid, "provider.models.list", map[string]any{
			"driver":  eng,
			"refresh": refresh,
		}, &resp)
		a.runOnCodexBinaryMain(func() {
			a.ensureExtCLIMaps()
			a.agent.binExtB.extModelsLoading[key] = false
			if a.serverGenFor(sid) != gen {
				return
			}
			if err == nil {
				a.agent.binExtB.extModelsLoaded[key] = true
				delete(a.agent.binExtB.extModelsFailedAt, key)
				a.agent.binExtB.extModels[key] = resp.Models
				a.invalidateAllWindows()
			} else {
				a.agent.binExtB.extModelsFailedAt[key] = time.Now()
				a.invalidateAllWindows()
			}
		})
	}()
}

func (a *app) applyExternalCLIRuntimesMap(m map[string]agentproto.ProviderBinaryState) {
	if st, ok := m[agentproto.EngineCodex]; ok {
		a.applyCodexBinaryState(st)
	}
	if st, ok := m[agentproto.EngineAntigravity]; ok {
		a.applyAntigravityBinaryState(st)
	}
	for _, drv := range agentproto.ExternalCLIDrivers {
		if st, ok := m[drv]; ok {
			a.applyExternalCLIBinaryState(st)
		}
	}
}

func (a *app) refreshExternalCLIBinariesAsync() {
	a.ensureExtCLIMaps()
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.agent.binExtA.extBinaryLoading = true
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentproto.ProviderBinaryState
		_, err := a.callServerNode(ctx, localServerID, "provider.binary.list", nil, &m)
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			a.agent.binExtA.extBinaryLoading = false
			if err == nil {
				a.applyExternalCLIRuntimesMap(m)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) configureExternalCLISharedPolicy(policy string, intervalHours float64) {
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	payload := map[string]any{
		"driver":               "*",
		"update_policy":        policy,
		"check_interval_hours": intervalHours,
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var m map[string]agentproto.ProviderBinaryState
		_, err := a.callServerNode(ctx, localServerID, "provider.binary.configure", payload, &m)
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			if err == nil {
				a.applyExternalCLIRuntimesMap(m)
				a.invalidateAllWindows()
			}
		})
	})
}

func (a *app) runExternalCLIBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	a.ensureExtCLIMaps()
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	gen := a.server.gen
	a.setCLIRuntimeReqBusy(driver, true)
	a.invalidateAllWindows()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentproto.ProviderBinaryState
		_, err := a.callServerNode(ctx, localServerID, method, payload, &st)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.callServerNode(refCtx, localServerID, "provider.binary.status", map[string]any{"driver": driver}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.server.gen != gen {
				return
			}
			a.setCLIRuntimeReqBusy(driver, false)
			if err == nil && shouldApplyBinaryRPCState(a.currentCLIRuntimeBinaryState(driver), st) {
				a.applyCLIRuntimeBinaryState(st)
			} else if err != nil {
				next := a.currentCLIRuntimeBinaryState(driver)
				if refreshedOK && shouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.Driver == "" {
					next.Driver = driver
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				a.applyCLIRuntimeBinaryState(next)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) installExternalCLIBinaryAsync(driver string) {
	a.runExternalCLIBinaryRPC(driver, "provider.binary.install", map[string]any{"driver": driver}, 15*time.Second)
}

func (a *app) confirmExternalCLIUninstall(driver string) {
	a.agent.binExtA.extConfirmDriver = driver
	a.agent.binExtA.extConfirmOpen = true
	a.invalidateAllWindows()
}

func apiErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && strings.TrimSpace(apiErr.Message) != "" {
		return strings.TrimSpace(apiErr.Message)
	}
	return err.Error()
}

func kongCLIErrorMessage(tx locales.Messages, st agentproto.KongCLICommandState, fallback string) string {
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

func (a *app) applyKongCLIState(st agentproto.KongCLICommandState) {
	a.applyKongCLIStateForServer(localServerID, st)
}

func (a *app) applyKongCLIStateForServer(serverID string, st agentproto.KongCLICommandState) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agent.kongCLI = st
		a.agent.kongCLILoaded = true
		if st.ErrorKind == "" && st.InstalledPath != "" {
			a.agent.kongCLIErrFallback = ""
		}
		return
	}
	r := a.remoteDeviceSettings(sid)
	if r == nil {
		return
	}
	r.extKongBins.kongCLI = st
	r.extKongBins.kongCLILoaded = true
	if st.ErrorKind == "" && st.InstalledPath != "" {
		r.extKongBins.kongCLIErrFallback = ""
	}
}

func (a *app) kongCLIStateForServer(serverID string) (st agentproto.KongCLICommandState, loaded, loading, reqBusy bool, errFallback string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.kongCLI, a.agent.kongCLILoaded, a.agent.kongCLILoading, a.agent.kongCLIReqBusy, a.agent.kongCLIErrFallback
	}
	if r := a.remoteDeviceSettings(sid); r != nil {
		return r.extKongBins.kongCLI, r.extKongBins.kongCLILoaded, r.extKongBins.kongCLILoading, r.extKongBins.kongCLIReqBusy, r.extKongBins.kongCLIErrFallback
	}
	return agentproto.KongCLICommandState{}, false, false, false, ""
}

func (a *app) refreshKongCLIStatusAsync() {
	a.refreshKongCLIStatusForServerAsync(localServerID, true)
}

func (a *app) refreshKongCLIStatusForServerAsync(serverID string, force bool) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if sid == localServerID {
		a.agent.kongCLILoading = true
	} else {
		r := a.remoteDeviceSettings(sid)
		if r == nil || r.extKongBins.kongCLILoading || (r.extKongBins.kongCLILoaded && !force) {
			return
		}
		r.extKongBins.kongCLILoading = true
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentproto.KongCLICommandState
		_, err := a.callServerNode(ctx, sid, "kong.cli.status", nil, &st)
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					if r := a.remoteDeviceSettings(sid); r != nil {
						r.extKongBins.kongCLILoading = false
					}
				}
				return
			}
			if sid == localServerID {
				a.agent.kongCLILoading = false
			} else if r := a.remoteDeviceSettings(sid); r != nil {
				r.extKongBins.kongCLILoading = false
			}
			if err == nil {
				a.applyKongCLIStateForServer(sid, st)
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) runKongCLIRPCForServer(serverID, method string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		a.agent.kongCLIErrFallback = ""
		a.agent.kongCLI.ErrorKind = ""
		a.agent.kongCLI.ErrorPath = ""
		a.agent.kongCLI.ErrorDetail = ""
	} else if r := a.remoteDeviceSettings(sid); r != nil {
		r.extKongBins.kongCLIErrFallback = ""
		r.extKongBins.kongCLI.ErrorKind = ""
		r.extKongBins.kongCLI.ErrorPath = ""
		r.extKongBins.kongCLI.ErrorDetail = ""
	}
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	if sid == localServerID {
		a.agent.kongCLIReqBusy = true
	} else if r := a.remoteDeviceSettings(sid); r != nil {
		r.extKongBins.kongCLIReqBusy = true
	}
	a.invalidateAllWindows()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentproto.KongCLICommandState
		_, err := a.callServerNode(ctx, sid, method, nil, &st)
		var refreshed agentproto.KongCLICommandState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := a.callServerNode(refCtx, sid, "kong.cli.status", nil, &refreshed); rErr == nil {
				refreshedOK = true
			}
			refCancel()
		}
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					if r := a.remoteDeviceSettings(sid); r != nil {
						r.extKongBins.kongCLIReqBusy = false
					}
				}
				return
			}
			if sid == localServerID {
				a.agent.kongCLIReqBusy = false
			} else if r := a.remoteDeviceSettings(sid); r != nil {
				r.extKongBins.kongCLIReqBusy = false
			}
			if err == nil {
				if sid == localServerID {
					a.agent.kongCLIErrFallback = ""
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.extKongBins.kongCLIErrFallback = ""
				}
				a.applyKongCLIStateForServer(sid, st)
			} else {
				if refreshedOK {
					a.applyKongCLIStateForServer(sid, refreshed)
				}
				cur, _, _, _, _ := a.kongCLIStateForServer(sid)
				fallback := ""
				if cur.ErrorKind == "" {
					fallback = apiErrorMessage(err)
				}
				if sid == localServerID {
					a.agent.kongCLIErrFallback = fallback
				} else if r := a.remoteDeviceSettings(sid); r != nil {
					r.extKongBins.kongCLIErrFallback = fallback
				}
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) installAntigravityBinaryAsync(reinstall bool) {
	a.runAntigravityBinaryRPC("provider.binary.install", map[string]any{"driver": agentproto.EngineAntigravity, "reinstall": reinstall}, 10*time.Second)
}

func (a *app) cancelAntigravityBinaryInstallAsync() {
	a.runAntigravityBinaryRPC("provider.binary.cancel", map[string]any{"driver": agentproto.EngineAntigravity, "operation_id": a.agent.agyBinary.OperationID}, 10*time.Second)
}

func (a *app) confirmAntigravityBinaryUninstall() {
	var st agentproto.ProviderBinaryState
	if previewSID := a.settingsPreviewServerID(); previewSID != localServerID {
		if r := a.remoteDeviceSettings(previewSID); r != nil {
			st = r.codexAgyBins.agyBinary
		}
	} else {
		st = a.currentAntigravityBinaryState()
	}
	if st.CanRemove && st.Source != agentproto.BinarySourceManaged {
		a.confirmExternalCLIUninstall(agentproto.EngineAntigravity)
		return
	}
	a.agent.binExtA.agyConfirmOpen = true
	a.invalidateAllWindows()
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
