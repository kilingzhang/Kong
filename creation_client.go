package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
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
	status                  kongproto.StatusSnapshot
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
	modals                  creationModalInputState
	pendingAdaptPrompt      string
	bootFallbackReason      string
	upgradedFromSlot        string
	timelineScroll          ui.ScrollState
	settingsScroll          ui.ScrollState
	mainMu                  sync.Mutex
	pendingMain             []func()
}

type creationModalInputState struct {
	pendingVersionName     string
	pendingNameHandle      ui.Handle
	savingCurrentOpen      bool
	savingCurrentDraft     string
	savingCurrentSlot      string
	savingCurrentFocus     bool
	savingNameHandle       ui.Handle
	renamingVersionID      string
	renamingDraft          string
	renamingFocus          bool
	renameHandle           ui.Handle
	confirmDeleteVersionID string
}

func (a *app) runOnCreationMain(fn func()) {
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	a.creation.mainMu.Lock()
	a.creation.pendingMain = append(a.creation.pendingMain, fn)
	a.creation.mainMu.Unlock()
}

func (a *app) drainCreationMain() {
	if a.winLifecycle.runtimeReady {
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

func (a *app) effectiveCreationStatus() kongproto.StatusSnapshot {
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
		BundleVersion: kongproto.Version,
		BundleID:      "app.kong",
		WithE2E:       creationWithE2E,
	}
	if a != nil && strings.TrimSpace(a.subsystems.launchOpts.Slot) != "" {
		meta.ActiveSlot = strings.TrimSpace(a.subsystems.launchOpts.Slot)
	}
	if meta.ActiveSlot == "" {
		meta.ActiveSlot = kongproto.SlotFactory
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
	if reason := strings.TrimSpace(a.subsystems.launchOpts.BootFallbackReason); reason != "" {
		a.creation.bootFallbackReason = reason
	}
	if prevSlot := strings.TrimSpace(a.subsystems.launchOpts.UpgradedFromSlot); prevSlot != "" {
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
		pv.reqDeck.creationPopoverOpen = true
	}
}

func (a *app) handleCreationEvent(raw json.RawMessage) {
	var snap kongproto.StatusSnapshot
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
		payload["upgrade_fallback_reason"] = strings.TrimSpace(a.subsystems.launchOpts.BootFallbackReason)
		payload["upgraded_from_slot"] = strings.TrimSpace(a.subsystems.launchOpts.UpgradedFromSlot)
	}
	return payload
}

func (a *app) refreshCreationStatus() {
	gw := a.gateway()
	if gw == nil {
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
		var snap kongproto.StatusSnapshot
		_, err := gw.CallNode(ctx, "", "creation.status", payload, &snap)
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
	a.settings.Navigate(creationCategoryIndex())
	if a.winLifecycle.runtimeReady {
		a.openSettings()
	}
	a.invalidateAllWindows()
}

func (a *app) openCreationSession(createNew bool) {
	if a.creation.opening {
		return
	}
	gw := a.gateway()
	if gw == nil {
		if !a.server.connecting && a.winLifecycle.runtimeReady {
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
			Project agentproto.Project        `json:"project"`
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
			Status  kongproto.StatusSnapshot  `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.open_session", payload, &out)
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
			a.recordLocalMutationAgentIndex(out.Index)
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
			if a.winLifecycle.runtimeReady {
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
	return settingsui.CategoryIndex("advanced")
}

func (a *app) openCreativeWorkshop() {
	a.settings.Navigate(creationCategoryIndex())
	a.settings.NavigateSubpage("creative_workshop")
	if a.winLifecycle.runtimeReady {
		a.openSettings()
	}
	if a.server.connected {
		a.refreshCreationStatus()
	}
	a.invalidateAllWindows()
}

func (a *app) callCreationSetupMethod(method string) {
	gw := a.gateway()
	if gw == nil {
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
			Started bool                     `json:"started"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", method, payload, &out)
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
	gw := a.gateway()
	if gw == nil {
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
			Started bool                     `json:"started"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		payload := map[string]any{}
		if strings.TrimSpace(featureID) != "" {
			payload["feature_id"] = strings.TrimSpace(featureID)
		}
		if strings.TrimSpace(title) != "" {
			payload["title"] = strings.TrimSpace(title)
		}
		_, err := gw.CallNode(ctx, "", "creation.build", payload, &out)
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
			Feature     kongproto.FeaturePatch   `json:"feature"`
			AllDisabled bool                     `json:"all_disabled"`
			Status      kongproto.StatusSnapshot `json:"status"`
		}
		_, err := gw.CallNode(ctx, "", "creation.feature.toggle", map[string]any{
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
		var res kongproto.ExportResult
		_, err := gw.CallNode(ctx, "", "creation.feature.export_patch", map[string]any{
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
