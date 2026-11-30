package creation

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

type ModalInputState struct {
	PendingVersionName     string
	PendingNameHandle      ui.Handle
	SavingCurrentOpen      bool
	SavingCurrentDraft     string
	SavingCurrentSlot      string
	SavingCurrentFocus     bool
	SavingNameHandle       ui.Handle
	RenamingVersionID      string
	RenamingDraft          string
	RenamingFocus          bool
	RenameHandle           ui.Handle
	ConfirmDeleteVersionID string
}

type BundleMeta struct {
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

type SwitchPlan struct {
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

// Controller owns Creation Mode status polling, slot switching, build triggers,
// saved version dialogs, and Creative Workshop UI rendering.
type Controller struct {
	host                    Host
	Status                  kongproto.StatusSnapshot
	Loaded                  bool
	Loading                 bool
	statusReqSeq            uint64
	pendingMode             *bool // Requested switch value until the node acknowledges it.
	Opening                 bool
	LastErr                 string
	Applying                bool
	ApplyErr                string
	SwitchingToSlot         string
	CopiedExportID          string
	CopiedExportPath        string
	CopiedExportUntil       time.Time
	CopiedLogUntil          time.Time
	RitualBurstAt           time.Time
	ExpandedDiffs           map[string]bool
	ExpandedVersionIDs      map[string]bool
	ExpandedCollectionItems map[string]bool
	BannerLogExpanded       bool
	Modals                  ModalInputState
	PendingAdaptPrompt      string
	BootFallbackReason      string
	UpgradedFromSlot        string
	TimelineScroll          ui.ScrollState
	SettingsScroll          ui.ScrollState
	SlotSwitchHook          func(SwitchPlan) error
	mainMu                  sync.Mutex
	pendingMain             []func()
}

// New constructs a Creation Controller backed by host.
func New(host Host) *Controller {
	return &Controller{
		host:                    host,
		ExpandedDiffs:           make(map[string]bool),
		ExpandedVersionIDs:      make(map[string]bool),
		ExpandedCollectionItems: make(map[string]bool),
	}
}

func (u *Controller) runOnMain(fn func()) {
	if u.host.RuntimeReady() {
		u.host.RunOnMain(fn)
		return
	}
	u.mainMu.Lock()
	u.pendingMain = append(u.pendingMain, fn)
	u.mainMu.Unlock()
}

func (u *Controller) DrainMain() {
	if u.host.RuntimeReady() {
		return
	}
	u.mainMu.Lock()
	fns := u.pendingMain
	u.pendingMain = nil
	u.mainMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (u *Controller) ensureMaps() {
	if u.ExpandedDiffs == nil {
		u.ExpandedDiffs = make(map[string]bool)
	}
	if u.ExpandedVersionIDs == nil {
		u.ExpandedVersionIDs = make(map[string]bool)
	}
	if u.ExpandedCollectionItems == nil {
		u.ExpandedCollectionItems = make(map[string]bool)
	}
}

func (u *Controller) EffectiveStatus() kongproto.StatusSnapshot {
	u.DrainMain()
	st := u.Status
	meta := u.CurrentBundleMeta()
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
	if st.UpgradeFallbackReason == "" && u.BootFallbackReason != "" {
		st.UpgradeFallbackReason = u.BootFallbackReason
	}
	if st.UpgradedFromSlot == "" && u.UpgradedFromSlot != "" {
		st.UpgradedFromSlot = u.UpgradedFromSlot
	}
	return st
}

func (u *Controller) CurrentBundleMeta() BundleMeta {
	meta := BundleMeta{
		ActiveSlot:    strings.TrimSpace(os.Getenv("KONG_ACTIVE_SLOT")),
		CoreBuildID:   strings.TrimSpace(u.host.CoreBuildID()),
		BundleVersion: kongproto.Version,
		BundleID:      "app.kong",
		WithE2E:       WithE2E,
	}
	if slot := strings.TrimSpace(u.host.LaunchSlot()); slot != "" {
		meta.ActiveSlot = slot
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

func (u *Controller) HandleBootNotices() {
	if reason := strings.TrimSpace(u.host.BootFallbackReason()); reason != "" {
		u.BootFallbackReason = reason
	}
	if prevSlot := strings.TrimSpace(u.host.UpgradedFromSlot()); prevSlot != "" {
		u.UpgradedFromSlot = prevSlot
	}
	if u.BootFallbackReason != "" {
		tx := u.host.Msg()
		u.host.HandleActivity("creation-fallback", tx.CreationBannerTitle(), tx.CreationFallbackNotice(u.BootFallbackReason), "error")
	} else if u.UpgradedFromSlot != "" {
		tx := u.host.Msg()
		u.host.HandleActivity("creation-upgrade", tx.CreationBannerTitle(), tx.CreationUpgradeToast(u.UpgradedFromSlot), "done")
	}
}

func (u *Controller) HandleEvent(raw json.RawMessage) {
	if !u.host.CreationModeEnabled() {
		return
	}
	var snap kongproto.StatusSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return
	}
	prev := u.Status
	u.statusReqSeq++
	u.Loading = false
	u.Status = snap
	u.Loaded = true
	u.LastErr = ""
	if strings.TrimSpace(snap.BuildError) != "" && strings.TrimSpace(prev.BuildError) == "" {
		u.BannerLogExpanded = true
		u.host.OpenCreationPopoverOnFocusedPane()
	} else if (strings.TrimSpace(snap.SourceError) != "" && strings.TrimSpace(prev.SourceError) == "") ||
		(strings.TrimSpace(snap.ToolchainError) != "" && strings.TrimSpace(prev.ToolchainError) == "") {
		u.host.OpenCreationPopoverOnFocusedPane()
	}
	u.host.InvalidateAllWindows()
}

func (u *Controller) bundlePayload(includeBootReasons bool) map[string]any {
	meta := u.CurrentBundleMeta()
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
		payload["upgrade_fallback_reason"] = strings.TrimSpace(u.host.BootFallbackReason())
		payload["upgraded_from_slot"] = strings.TrimSpace(u.host.UpgradedFromSlot())
	}
	return payload
}

func (u *Controller) setModeEnabled(enabled bool) {
	if u.pendingMode != nil || u.host.CreationModeEnabled() == enabled {
		return
	}
	u.pendingMode = &enabled
	u.host.SetCreationModeEnabled(enabled, func(err error) {
		u.pendingMode = nil
		if err != nil {
			u.revealError(err.Error())
			return
		}
		u.LastErr, u.ApplyErr = "", ""
		if enabled {
			u.RefreshStatus()
		} else {
			u.statusReqSeq++
			u.Loaded, u.Loading = false, false
			u.Status = kongproto.StatusSnapshot{}
			u.PendingAdaptPrompt = ""
			u.host.CloseCreationPopoverOnFocusedPane()
		}
		u.host.InvalidateAllWindows()
	})
}

func (u *Controller) RefreshStatus() {
	if !u.host.CreationModeEnabled() || !u.host.GatewayAvailable() {
		return
	}
	gen := u.host.ServerGen()
	u.statusReqSeq++
	reqSeq := u.statusReqSeq
	payload := u.bundlePayload(true)
	u.Loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var snap kongproto.StatusSnapshot
		err := u.host.CallLocalNode(ctx, "creation.status", payload, &snap)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen || u.statusReqSeq != reqSeq {
				return
			}
			u.Loading = false
			if err != nil {
				u.LastErr = err.Error()
			} else {
				u.Status = snap
				u.Loaded = true
				u.LastErr = ""
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) revealError(errMsg string) {
	errMsg = strings.TrimSpace(errMsg)
	if errMsg == "" {
		return
	}
	u.LastErr = errMsg
	tx := u.host.Msg()
	u.host.HandleActivity("creation-open-error", tx.CreationBannerTitle(), errMsg, "danger")
	u.host.RevealErrorInSettings()
	u.host.InvalidateAllWindows()
}

func (u *Controller) OpenSession(createNew bool) {
	if !u.host.CreationModeEnabled() {
		u.host.RevealErrorInSettings()
		return
	}
	if u.Opening {
		return
	}
	if !u.host.GatewayAvailable() {
		if !u.host.ServerConnected() && u.host.RuntimeReady() {
			u.host.ConnectServerAsync()
		}
		u.revealError(u.host.Msg().SidebarNotConnected())
		return
	}
	gen := u.host.ServerGen()
	payload := u.bundlePayload(false)
	payload["new_session"] = createNew
	u.Opening = true
	u.LastErr = ""
	u.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var out struct {
			Project agentproto.Project        `json:"project"`
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
			Status  kongproto.StatusSnapshot  `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.open_session", payload, &out)
		u.runOnMain(func() {
			u.Opening = false
			if u.host.ServerGen() != gen || !u.host.CreationModeEnabled() {
				u.host.InvalidateAllWindows()
				return
			}
			if err != nil {
				u.revealError(err.Error())
				return
			}
			u.host.ClearActivity("creation-open-error")
			u.Status = out.Status
			u.Loaded = true
			u.LastErr = ""
			u.host.RecordLocalMutationAgentIndex(out.Index)
			draft := u.PendingAdaptPrompt
			u.PendingAdaptPrompt = ""
			u.host.SwitchToWorkspaceSession(out.Session.ID, draft)
			if u.host.RuntimeReady() {
				u.host.OpenMainWindow()
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) OpenWorkshop() {
	if !u.host.CreationModeEnabled() {
		u.host.RevealErrorInSettings()
		return
	}
	u.host.OpenWorkshopSettings()
	if u.host.ServerConnected() {
		u.RefreshStatus()
	}
	u.host.InvalidateAllWindows()
}

func (u *Controller) callSetupMethod(method string) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.OpenCreationPopoverOnFocusedPane()
		u.host.InvalidateAllWindows()
		return
	}
	gen := u.host.ServerGen()
	payload := u.bundlePayload(false)
	u.LastErr = ""
	u.ApplyErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Started bool                     `json:"started"`
			Status  kongproto.StatusSnapshot `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, method, payload, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
				u.host.OpenCreationPopoverOnFocusedPane()
			} else {
				u.Status = out.Status
				u.Loaded = true
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) SetupSource()    { u.callSetupMethod("creation.source.setup") }
func (u *Controller) SetupToolchain() { u.callSetupMethod("creation.toolchain.setup") }

func (u *Controller) TriggerBuild(featureID, title string) {
	if !u.host.GatewayAvailable() {
		u.LastErr = u.host.Msg().SidebarNotConnected()
		u.host.OpenCreationPopoverOnFocusedPane()
		u.host.InvalidateAllWindows()
		return
	}
	gen := u.host.ServerGen()
	u.LastErr = ""
	u.ApplyErr = ""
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
		err := u.host.CallLocalNode(ctx, "creation.build", payload, &out)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
				u.host.OpenCreationPopoverOnFocusedPane()
			} else {
				u.Status = out.Status
				u.Loaded = true
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) ToggleFeature(featureID string, enabled bool) {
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
			Feature     kongproto.FeaturePatch   `json:"feature"`
			AllDisabled bool                     `json:"all_disabled"`
			Status      kongproto.StatusSnapshot `json:"status"`
		}
		err := u.host.CallLocalNode(ctx, "creation.feature.toggle", map[string]any{
			"feature_id": featureID,
			"enabled":    enabled,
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
			}
			u.host.InvalidateAllWindows()
		})
	}()
}

func (u *Controller) ExportPatch(featureID string, now time.Time, copyClipboard func(string)) {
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
		var res kongproto.ExportResult
		err := u.host.CallLocalNode(ctx, "creation.feature.export_patch", map[string]any{
			"feature_id": featureID,
		}, &res)
		u.runOnMain(func() {
			if u.host.ServerGen() != gen {
				return
			}
			if err != nil {
				u.LastErr = err.Error()
				u.host.InvalidateAllWindows()
				return
			}
			if copyClipboard != nil && res.DiffText != "" {
				copyClipboard(res.DiffText)
			}
			u.CopiedExportID = featureID
			u.CopiedExportPath = res.PatchPath
			u.CopiedExportUntil = now.Add(2 * time.Second)
			u.host.InvalidateAllWindows()
		})
	}()
}
