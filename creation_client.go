package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/creation"
	"kong/internal/kongd"
)

func init() {
	restoreCreationUISnapshotFn = func(a *app, path string) {
		a.restoreCreationUISnapshot(path)
	}
	handleCreationBootNoticesFn = func(a *app) {
		a.handleCreationBootNotices()
	}
}

type creationFrontendState struct {
	status                  creation.StatusSnapshot
	loaded                  bool
	loading                 bool
	statusReqSeq            uint64
	opening                 bool
	lastErr                 string
	applying                bool
	applyErr                string
	switchingToSlot         string
	copiedExportID          string
	copiedExportPath        string
	copiedExportUntil       time.Time
	copiedLogUntil          time.Time
	ritualBurstAt           time.Time
	expandedDiffs           map[string]bool
	expandedVersionIDs      map[string]bool
	expandedCollectionItems map[string]bool
	bannerLogExpanded       bool
	pendingVersionName      string
	pendingNameHandle       ui.Handle
	savingCurrentOpen       bool
	savingCurrentDraft      string
	savingCurrentSlot       string
	savingCurrentFocus      bool
	savingNameHandle        ui.Handle
	renamingVersionID       string
	renamingDraft           string
	renamingFocus           bool
	renameHandle            ui.Handle
	confirmDeleteVersionID  string
	pendingAdaptPrompt      string
	bootFallbackReason      string
	upgradedFromSlot        string
	timelineScroll          ui.ScrollState
	settingsScroll          ui.ScrollState
	mainMu                  sync.Mutex
	pendingMain             []func()
}

func (a *app) runOnCreationMain(fn func()) {
	if a.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	a.creation.mainMu.Lock()
	a.creation.pendingMain = append(a.creation.pendingMain, fn)
	a.creation.mainMu.Unlock()
}

func (a *app) drainCreationMain() {
	if a.runtimeReady {
		return
	}
	a.creation.mainMu.Lock()
	fns := a.creation.pendingMain
	a.creation.pendingMain = nil
	a.creation.mainMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func newCreationFrontendState() creationFrontendState {
	return creationFrontendState{
		expandedDiffs:           make(map[string]bool),
		expandedVersionIDs:      make(map[string]bool),
		expandedCollectionItems: make(map[string]bool),
	}
}

func (a *app) ensureCreationState() *creationFrontendState {
	if a.creation.expandedDiffs == nil {
		a.creation.expandedDiffs = make(map[string]bool)
	}
	if a.creation.expandedVersionIDs == nil {
		a.creation.expandedVersionIDs = make(map[string]bool)
	}
	if a.creation.expandedCollectionItems == nil {
		a.creation.expandedCollectionItems = make(map[string]bool)
	}
	return &a.creation
}

func (a *app) effectiveCreationStatus() creation.StatusSnapshot {
	a.drainCreationMain()
	st := a.creation.status
	meta := currentCreationBundleMeta(a)
	if st.ActiveSlot == "" {
		st.ActiveSlot = meta.ActiveSlot
	}
	if st.CoreBuildID == "" {
		st.CoreBuildID = meta.CoreBuildID
	}
	if st.BundleVersion == "" {
		st.BundleVersion = meta.BundleVersion
	}
	if st.BundleSrcSHA256 == "" {
		st.BundleSrcSHA256 = meta.BundleSrcSHA256
	}
	if st.BundleArchiveSHA256 == "" {
		st.BundleArchiveSHA256 = meta.BundleArchiveSHA256
	}
	if st.SourceURL == "" {
		st.SourceURL = meta.SourceURL
	}
	if st.UpgradeFallbackReason == "" && a.creation.bootFallbackReason != "" {
		st.UpgradeFallbackReason = a.creation.bootFallbackReason
	}
	if st.UpgradedFromSlot == "" && a.creation.upgradedFromSlot != "" {
		st.UpgradedFromSlot = a.creation.upgradedFromSlot
	}
	return st
}

type creationBundleMeta struct {
	HostBinary          string
	BundleContentsDir   string
	ArchivePath         string
	HelpersDir          string
	BundleVersion       string
	BundleSrcSHA256     string
	BundleArchiveSHA256 string
	SourceURL           string
	BundleID            string
	TeamID              string
	ActiveSlot          string
	CoreBuildID         string
	WithE2E             bool
	ReleaseBuild        bool
}

func currentCreationBundleMeta(a *app) creationBundleMeta {
	meta := creationBundleMeta{
		ActiveSlot:    strings.TrimSpace(os.Getenv("KONG_ACTIVE_SLOT")),
		CoreBuildID:   strings.TrimSpace(CoreBuildID),
		BundleVersion: kongd.Version,
		BundleID:      "app.kong",
		WithE2E:       creationWithE2E,
	}
	if a != nil && strings.TrimSpace(a.launchOpts.Slot) != "" {
		meta.ActiveSlot = strings.TrimSpace(a.launchOpts.Slot)
	}
	if meta.ActiveSlot == "" {
		meta.ActiveSlot = creation.SlotFactory
	}
	if meta.CoreBuildID == "" {
		meta.CoreBuildID = "factory"
	}

	if exePath, err := os.Executable(); err == nil && exePath != "" {
		if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil && resolved != "" {
			exePath = resolved
		}
		meta.HostBinary = exePath
		if filepath.Base(filepath.Dir(exePath)) == "MacOS" {
			contentsDir := filepath.Dir(filepath.Dir(exePath))
			meta.BundleContentsDir = contentsDir
			plistPath := filepath.Join(contentsDir, "Info.plist")
			if raw, pErr := os.ReadFile(plistPath); pErr == nil {
				dict := parseXMLPlistDict(raw)
				if v := strings.TrimSpace(dict["CFBundleIdentifier"]); v != "" {
					meta.BundleID = v
				}
				if v := strings.TrimSpace(dict["CFBundleShortVersionString"]); v != "" {
					meta.BundleVersion = v
				}
				if v := strings.TrimSpace(dict["KongSourceSHA256"]); v != "" {
					meta.BundleSrcSHA256 = v
				}
				if v := strings.TrimSpace(dict["KongSourceArchiveSHA256"]); v != "" {
					meta.BundleArchiveSHA256 = v
				}
				if v := strings.TrimSpace(dict["KongSourceURL"]); v != "" {
					meta.SourceURL = v
				}
				if v := strings.TrimSpace(dict["KongTeamID"]); v != "" {
					meta.TeamID = v
				}
				if strings.EqualFold(dict["KongWithE2E"], "true") {
					meta.WithE2E = true
				}
				meta.ReleaseBuild = dict["KongReleaseBuild"] == "true"
			}
			arc := filepath.Join(contentsDir, "Resources", "src.tar.zst")
			if _, sErr := os.Stat(arc); sErr == nil {
				meta.ArchivePath = arc
			}
			helpers := filepath.Join(contentsDir, "Helpers")
			if st, sErr := os.Stat(helpers); sErr == nil && st.IsDir() {
				meta.HelpersDir = helpers
			}
		}
	}

	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_ARCHIVE_PATH")); v != "" {
		meta.ArchivePath = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_HELPERS_DIR")); v != "" {
		meta.HelpersDir = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_VERSION")); v != "" {
		meta.BundleVersion = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_SRC_SHA")); v != "" {
		meta.BundleSrcSHA256 = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_ARCHIVE_SHA")); v != "" {
		meta.BundleArchiveSHA256 = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_SOURCE_URL")); v != "" {
		meta.SourceURL = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_ID")); v != "" {
		meta.BundleID = v
	}
	return meta
}

// parseXMLPlistDict extracts top-level string/bool/int entries from an XML Info.plist in pure Go.
func parseXMLPlistDict(raw []byte) map[string]string {
	out := make(map[string]string)
	dec := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	inRootDict := false
	pendingKey := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return out
		}
		switch el := tok.(type) {
		case xml.StartElement:
			name := el.Name.Local
			if name == "dict" {
				depth++
				if depth == 1 {
					inRootDict = true
				}
				continue
			}
			if !inRootDict || depth != 1 {
				continue
			}
			switch name {
			case "key":
				var k string
				if dec.DecodeElement(&k, &el) == nil {
					pendingKey = strings.TrimSpace(k)
				}
			case "string", "integer":
				if pendingKey != "" {
					var v string
					if dec.DecodeElement(&v, &el) == nil {
						out[pendingKey] = strings.TrimSpace(v)
					}
					pendingKey = ""
				}
			case "true":
				if pendingKey != "" {
					out[pendingKey] = "true"
					pendingKey = ""
				}
			case "false":
				if pendingKey != "" {
					out[pendingKey] = "false"
					pendingKey = ""
				}
			default:
				if pendingKey != "" {
					_ = dec.Skip()
					pendingKey = ""
				}
			}
		case xml.EndElement:
			if el.Name.Local == "dict" && depth > 0 {
				depth--
				if depth == 0 {
					inRootDict = false
				}
			}
		}
	}
	return out
}

func (a *app) handleCreationBootNotices() {
	if reason := strings.TrimSpace(a.launchOpts.BootFallbackReason); reason != "" {
		a.creation.bootFallbackReason = reason
	}
	if prevSlot := strings.TrimSpace(a.launchOpts.UpgradedFromSlot); prevSlot != "" {
		a.creation.upgradedFromSlot = prevSlot
	}
	if a.creation.bootFallbackReason != "" {
		tx := a.msg()
		a.HandleActivity(ActivityEvent{
			ID:     "creation-fallback",
			Title:  tx.CreationBannerTitle(),
			Body:   tx.CreationFallbackNotice(a.creation.bootFallbackReason),
			Status: "error",
		})
	} else if a.creation.upgradedFromSlot != "" {
		tx := a.msg()
		a.HandleActivity(ActivityEvent{
			ID:     "creation-upgrade",
			Title:  tx.CreationBannerTitle(),
			Body:   tx.CreationUpgradeToast(a.creation.upgradedFromSlot),
			Status: "done",
		})
	}
}

func (a *app) openCreationPopoverOnFocusedPane() {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	proj, _ := a.agentPaneProject(blk)
	sess, hasSess := a.agentFindSession(blk.SessionID)
	if !proj.IsCreation() && !(hasSess && sess.IsCreation()) {
		return
	}
	if pv := a.agent.ensurePaneView(blk.ID); pv != nil {
		pv.creationPopoverOpen = true
	}
}

func (a *app) handleCreationEvent(raw json.RawMessage) {
	var snap creation.StatusSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return
	}
	prev := a.creation.status
	a.creation.statusReqSeq++
	a.creation.loading = false
	a.creation.status = snap
	a.creation.loaded = true
	a.creation.lastErr = ""
	if strings.TrimSpace(snap.BuildError) != "" && strings.TrimSpace(prev.BuildError) == "" {
		a.creation.bannerLogExpanded = true
		a.openCreationPopoverOnFocusedPane()
	} else if (strings.TrimSpace(snap.SourceError) != "" && strings.TrimSpace(prev.SourceError) == "") ||
		(strings.TrimSpace(snap.ToolchainError) != "" && strings.TrimSpace(prev.ToolchainError) == "") {
		a.openCreationPopoverOnFocusedPane()
	}
	a.invalidateAllWindows()
}

func (a *app) creationBundlePayload(includeBootReasons bool) map[string]any {
	meta := currentCreationBundleMeta(a)
	payload := map[string]any{
		"active_slot":           meta.ActiveSlot,
		"core_build_id":         meta.CoreBuildID,
		"bundle_contents_dir":   meta.BundleContentsDir,
		"archive_path":          meta.ArchivePath,
		"helpers_dir":           meta.HelpersDir,
		"bundle_version":        meta.BundleVersion,
		"bundle_src_sha256":     meta.BundleSrcSHA256,
		"bundle_archive_sha256": meta.BundleArchiveSHA256,
		"source_url":            meta.SourceURL,
		"bundle_id":             meta.BundleID,
		"team_id":               meta.TeamID,
		"with_e2e":              meta.WithE2E,
	}
	if includeBootReasons {
		payload["upgrade_fallback_reason"] = strings.TrimSpace(a.launchOpts.BootFallbackReason)
		payload["upgraded_from_slot"] = strings.TrimSpace(a.launchOpts.UpgradedFromSlot)
	}
	return payload
}

func (a *app) refreshCreationStatus() {
	client := a.server.client
	if client == nil {
		return
	}
	gen := a.server.gen
	a.creation.statusReqSeq++
	reqSeq := a.creation.statusReqSeq
	payload := a.creationBundlePayload(true)
	a.creation.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var snap creation.StatusSnapshot
		_, err := client.Call(ctx, "creation.status", payload, &snap)
		a.runOnCreationMain(func() {
			if a.server.gen != gen || a.creation.statusReqSeq != reqSeq {
				return
			}
			a.creation.loading = false
			if err != nil {
				a.creation.lastErr = err.Error()
			} else {
				a.creation.status = snap
				a.creation.loaded = true
				a.creation.lastErr = ""
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) revealCreationError(errMsg string) {
	errMsg = strings.TrimSpace(errMsg)
	if errMsg == "" {
		return
	}
	a.creation.lastErr = errMsg
	tx := a.msg()
	a.HandleActivity(ActivityEvent{
		ID:     "creation-open-error",
		Title:  tx.CreationBannerTitle(),
		Body:   errMsg,
		Status: "danger",
	})
	a.settings.navigate(creationCategoryIndex())
	if a.runtimeReady {
		a.openSettings()
	}
	a.invalidateAllWindows()
}

func (a *app) openCreationSession(createNew bool) {
	if a.creation.opening {
		return
	}
	client := a.server.client
	if client == nil {
		if !a.server.connecting && a.runtimeReady {
			a.connectServerAsync()
		}
		a.revealCreationError(a.msg().SidebarNotConnected())
		return
	}
	gen := a.server.gen
	payload := a.creationBundlePayload(false)
	payload["new_session"] = createNew
	a.creation.opening = true
	a.creation.lastErr = ""
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var out struct {
			Project agentsvc.Project        `json:"project"`
			Session agentsvc.Session        `json:"session"`
			Index   agentsvc.IndexSnapshot  `json:"index"`
			Status  creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.open_session", payload, &out)
		a.runOnCreationMain(func() {
			a.creation.opening = false
			if a.server.gen != gen {
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.revealCreationError(err.Error())
				return
			}
			a.ClearActivity("creation-open-error")
			a.creation.status = out.Status
			a.creation.loaded = true
			a.creation.lastErr = ""
			a.recordLocalAgentIndex(out.Index)
			a.section = sectionWorkspace
			a.bindActivePaneToSession(out.Session.ID)
			if a.creation.pendingAdaptPrompt != "" {
				if wl := a.ensureLayout(); wl != nil {
					if win := wl.activeWindow(); win != nil && win.FocusedBlockID != "" {
						pv := a.agent.ensurePaneView(win.FocusedBlockID)
						pv.draft = a.creation.pendingAdaptPrompt
					}
				}
				a.creation.pendingAdaptPrompt = ""
			}
			if a.runtimeReady {
				a.openMainWindow()
			}
			a.invalidateAllWindows()
		})
	}()
}

const virtualCreationProjectID = "__creation_kong__"

func (a *app) hasCreationProject() bool {
	for _, p := range a.agent.index.Projects {
		if p.IsCreation() {
			return true
		}
	}
	return false
}

func creationCategoryIndex() int {
	return settingsCategoryIndex("advanced")
}

func (a *app) openCreativeWorkshop() {
	a.settings.navigate(creationCategoryIndex())
	a.settings.navigateSubpage("creative_workshop")
	if a.runtimeReady {
		a.openSettings()
	}
	if a.server.connected {
		a.refreshCreationStatus()
	}
	a.invalidateAllWindows()
}

func (a *app) callCreationSetupMethod(method string) {
	client := a.server.client
	if client == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.openCreationPopoverOnFocusedPane()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	payload := a.creationBundlePayload(false)
	a.creation.lastErr = ""
	a.creation.applyErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Started bool                    `json:"started"`
			Status  creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, method, payload, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
				a.openCreationPopoverOnFocusedPane()
			} else {
				a.creation.status = out.Status
				a.creation.loaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) setupCreationSource() {
	a.callCreationSetupMethod("creation.source.setup")
}

func (a *app) setupCreationToolchain() {
	a.callCreationSetupMethod("creation.toolchain.setup")
}

func (a *app) triggerCreationBuild(featureID, title string) {
	client := a.server.client
	if client == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.openCreationPopoverOnFocusedPane()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	a.creation.lastErr = ""
	a.creation.applyErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Started bool                    `json:"started"`
			Status  creation.StatusSnapshot `json:"status"`
		}
		payload := map[string]any{}
		if strings.TrimSpace(featureID) != "" {
			payload["feature_id"] = strings.TrimSpace(featureID)
		}
		if strings.TrimSpace(title) != "" {
			payload["title"] = strings.TrimSpace(title)
		}
		_, err := client.Call(ctx, "creation.build", payload, &out)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
				a.openCreationPopoverOnFocusedPane()
			} else {
				a.creation.status = out.Status
				a.creation.loaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) toggleCreationFeature(featureID string, enabled bool) {
	client := a.server.client
	if client == nil {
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
			Feature     creation.FeaturePatch   `json:"feature"`
			AllDisabled bool                    `json:"all_disabled"`
			Status      creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.feature.toggle", map[string]any{
			"feature_id": featureID,
			"enabled":    enabled,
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
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) exportCreationPatch(featureID string, now time.Time, copyClipboard func(string)) {
	client := a.server.client
	if client == nil {
		a.creation.lastErr = a.msg().SidebarNotConnected()
		a.invalidateAllWindows()
		return
	}
	gen := a.server.gen
	a.creation.lastErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var res creation.ExportResult
		_, err := client.Call(ctx, "creation.feature.export_patch", map[string]any{
			"feature_id": featureID,
		}, &res)
		a.runOnCreationMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.creation.lastErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			if copyClipboard != nil && res.DiffText != "" {
				copyClipboard(res.DiffText)
			}
			a.creation.copiedExportID = featureID
			a.creation.copiedExportPath = res.PatchPath
			a.creation.copiedExportUntil = now.Add(2 * time.Second)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) adaptCreationMigration(featureID string, autoSend bool) {
	client := a.server.client
	if client == nil {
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
			Project agentsvc.Project       `json:"project"`
			Session agentsvc.Session       `json:"session"`
			Index   agentsvc.IndexSnapshot `json:"index"`
			Feature creation.FeaturePatch  `json:"feature"`
			Prompt  string                 `json:"prompt"`
		}
		_, err := client.Call(ctx, "creation.migration.adapt", map[string]any{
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
			a.recordLocalAgentIndex(out.Index)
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
			if a.runtimeReady {
				a.openMainWindow()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) defaultCreationVersionName() (string, bool) {
	if custom := strings.TrimSpace(a.creation.pendingVersionName); custom != "" {
		return custom, false
	}
	for _, sess := range a.agent.index.Sessions {
		if sess.IsCreation() {
			title := strings.TrimSpace(sess.Title)
			switch title {
			case "", "创造模式", "Creation Mode", agentsvc.CreationProjectName:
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
		var receipt *creation.GateReceipt
		if err == nil {
			promoteOpts := creation.PromoteOptions{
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
			targetSlot, receipt, err = creation.PromotePendingWithCanary(ctx, promoteOpts)
			if err != nil && strings.Contains(err.Error(), "verify_failed_host_key") && len(extraEnv) == 0 {
				if rbErr := rebindCreationHostKey(meta.BundleID, hostKey); rbErr == nil {
					targetSlot, receipt, err = creation.PromotePendingWithCanary(ctx, promoteOpts)
				}
			}
		}

		versionID := strings.TrimSpace(fixedVersionID)
		if err == nil && receipt != nil && (autoSave || versionID == "") {
			if saved, sErr := creation.SaveVersion(stateDir, creation.SaveVersionRequest{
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
			a.creation.pendingVersionName = ""
			a.creation.savingCurrentOpen = false
			a.creation.savingCurrentDraft = ""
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
	client := a.server.client
	if client == nil {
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
			Version *creation.SavedVersion  `json:"version"`
			Status  creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.version.save", map[string]any{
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
				a.creation.savingCurrentOpen = false
				a.creation.savingCurrentDraft = ""
				a.creation.savingCurrentSlot = ""
				if strings.TrimSpace(sourceSlot) == creation.SlotPending {
					a.creation.pendingVersionName = ""
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) renameCreationVersion(versionID, newName string) {
	client := a.server.client
	if client == nil {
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
			Version *creation.SavedVersion  `json:"version"`
			Status  creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.version.rename", map[string]any{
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
				a.creation.renamingVersionID = ""
				a.creation.renamingDraft = ""
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) deleteCreationVersion(versionID string) {
	client := a.server.client
	if client == nil {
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
			Status creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.version.delete", map[string]any{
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
				a.creation.confirmDeleteVersionID = ""
				if a.creation.renamingVersionID == versionID {
					a.creation.renamingVersionID = ""
					a.creation.renamingDraft = ""
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) developFromCreationVersion(versionID string) {
	client := a.server.client
	if client == nil {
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
			Session agentsvc.Session        `json:"session"`
			Index   agentsvc.IndexSnapshot  `json:"index"`
			Status  creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.version.checkout", payload, &out)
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
			a.creation.pendingVersionName = ""
			a.creation.savingCurrentOpen = false
			a.creation.renamingVersionID = ""
			a.creation.confirmDeleteVersionID = ""
			if len(out.Index.Sessions) > 0 {
				a.recordLocalAgentIndex(out.Index)
			}
			if out.Session.ID != "" {
				a.section = sectionWorkspace
				a.bindActivePaneToSession(out.Session.ID)
			}
			if wl := a.ensureLayout(); wl != nil {
				if win := wl.activeWindow(); win != nil && win.FocusedBlockID != "" {
					if pv := a.agent.panes[win.FocusedBlockID]; pv != nil {
						pv.creationPopoverOpen = false
					}
				}
			}
			a.settings.navigateSubpage("")
			if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
				a.settingsWin.Close()
			}
			if a.runtimeReady {
				a.openMainWindow()
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) switchToSavedCreationVersion(v creation.SavedVersion) {
	if a.creation.applying {
		return
	}
	client := a.server.client
	if client == nil {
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
			ReadyForHotswap bool                    `json:"ready_for_hotswap"`
			Rebuilding      bool                    `json:"rebuilding"`
			VersionID       string                  `json:"version_id"`
			Status          creation.StatusSnapshot `json:"status"`
		}
		_, err := client.Call(ctx, "creation.version.stage_activate", payload, &out)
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
					a.creation.pendingVersionName = v.Name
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
	if err := a.switchCreationSlot(creation.SlotFactory, "factory", "user_revert", true); err != nil {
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
	snapPath := creation.UISnapshotPath(stateDir)
	if err := a.saveCreationUISnapshot(snapPath); err != nil {
		return fmt.Errorf("save ui snapshot: %w", err)
	}
	if err := creation.SetActiveSlotWithVersion(stateDir, targetSlot, reason, buildID, versionID); err != nil {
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
		_ = kongd.Stop(ctx, a.server.cfg, kongd.StopOptions{Force: true})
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
	if err := spawnCreationRespawn(os.Getpid(), meta.HostBinary, args, env); err != nil {
		return err
	}
	a.allowQuit = true
	if a.runtimeReady {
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

// relaunchClientForSettings restarts only the UI client. It preserves the
// current slot and leaves the background server and its running sessions
// untouched so a layout change does not interrupt active work.
func (a *app) relaunchClientForSettings(reason string) error {
	stateDir := a.agentStateDir()
	snapPath := creation.UISnapshotPath(stateDir)
	if err := a.saveCreationUISnapshot(snapPath); err != nil {
		return fmt.Errorf("save ui snapshot: %w", err)
	}
	meta := currentCreationBundleMeta(a)
	args := []string{"--restore-snapshot=" + snapPath}
	env := withMetalHUDLaunchEnv(clientRelaunchEnv(stateDir), false)
	plan := clientRelaunchPlan{
		Reason:       reason,
		SnapshotPath: snapPath,
		HostBinary:   meta.HostBinary,
		Args:         args,
		Env:          env,
	}
	if clientRelaunchHook != nil {
		return clientRelaunchHook(plan)
	}
	if meta.HostBinary == "" {
		return a.msgErrorNoBundleHost()
	}
	if err := spawnCreationRespawn(os.Getpid(), meta.HostBinary, args, env); err != nil {
		return err
	}
	a.allowQuit = true
	if a.runtimeReady {
		mygo.App.Quit()
	}
	return nil
}

// clientRelaunchEnv preserves the current slot and state directory while
// rebuilding the launch-only Metal HUD variables from the current preferences.
func clientRelaunchEnv(stateDir string) []string {
	drop := map[string]bool{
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
	if strings.TrimSpace(os.Getenv("KONG_STATE_DIR")) == "" && stateDir != "" {
		env = append(env, "KONG_STATE_DIR="+stateDir)
	}
	return env
}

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

func spawnCreationRespawn(waitPID int, hostBinary string, args, env []string) error {
	shArgs := make([]string, 0, 4+len(args))
	shArgs = append(shArgs,
		"-c",
		`while kill -0 "$1" 2>/dev/null; do sleep 0.05; done; shift; exec "$@"`,
		"kong-respawn",
		strconv.Itoa(waitPID),
		hostBinary,
	)
	shArgs = append(shArgs, args...)
	cmd := exec.Command("/bin/sh", shArgs...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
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
	wl := a.ensureLayout()
	drafts := make(map[string]uiContinuityPaneDraft)
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		if pv.draft == "" && pv.modelOverride == "" && pv.effortOverride == "" && pv.sandboxOverride == "" && pv.targetProjectID == "" {
			continue
		}
		var sessID string
		if blk := wl.Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
		}
		drafts[blockID] = uiContinuityPaneDraft{
			SessionID:       sessID,
			Draft:           pv.draft,
			ModelOverride:   pv.modelOverride,
			EffortOverride:  pv.effortOverride,
			SandboxOverride: pv.sandboxOverride,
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
		SelectedProject:  a.agent.selectedProjectID,
		SettingsOpen:     a.settingsWin != nil && !a.settingsWin.IsDestroyed(),
		SettingsSelected: a.settings.selected,
		SettingsSubpage:  a.settings.subpage,
	}
	return creation.WriteJSONAtomic(path, snap)
}

func (a *app) restoreCreationUISnapshot(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	var snap uiContinuitySnapshot
	if err := creation.ReadJSONFile(path, &snap); err != nil {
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
		a.agent.selectedProjectID = snap.SelectedProject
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
				a.destroyFilePreviewPane(blockID)
				a.destroyExplorerPane(blockID)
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
		pv.lastSessionID = d.SessionID
		pv.draft = d.Draft
		pv.modelOverride = d.ModelOverride
		pv.effortOverride = d.EffortOverride
		pv.sandboxOverride = d.SandboxOverride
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
	}
	if snap.SettingsSelected >= 0 && snap.SettingsSelected < len(settingsCategories) {
		a.settings.selected = snap.SettingsSelected
	}
	a.settings.subpage = snap.SettingsSubpage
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
