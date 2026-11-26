//go:build !ios && !android

// Active spec: docs/specs/extensions.md
package kongd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentsvc"
)

const (
	extShimMarkerPrefix      = "# Written by Kong Extension Manager: plugin="
	extOpenHelperName        = "__kong_ext_open"
	extRyugiHookHelperName   = "__kong_ryugi_hook"
	maxExtensionArchiveBytes = 256 << 20 // 256 MiB max download/archive size
	maxExtractedBundleBytes  = 512 << 20 // 512 MiB max extracted bundle size
	maxExtractedBundleFiles  = 12000
	extViewTicketTTL         = 10 * time.Minute
	maxExtLogFileBytes       = 5 << 20
	maxExtLogFiles           = 2
)

type extViewTicketEntry struct {
	pluginID      string
	projectRoot   string
	sidebarAction bool
	principal     Principal
	expiresAt     time.Time
}

// ExtensionManagerOptions configures ExtensionManager for a kongd instance.
type ExtensionManagerOptions struct {
	Config          Config
	Logger          *log.Logger
	TrustPolicy     *ExtensionTrustPolicy
	HTTPClient      *http.Client
	MergedPathFunc  func() string
	OnChanged       func()
	OnSkillsChanged func()
	Agent           *agentsvc.Service
}

// ExtensionManager owns installation, cryptographic verification, versioned staging,
// rollback, <StateDir>/bin shim generation, Claude skill-only view projection,
// isolated environment wiring, process-group cleanup, and /ext/* view tickets.
type ExtensionManager struct {
	cfg             Config
	logger          *log.Logger
	trustPolicy     ExtensionTrustPolicy
	httpClient      *http.Client
	mergedPathFn    func() string
	onChanged       func()
	onSkillsChanged func()
	agent           *agentsvc.Service

	hasActive   atomic.Bool
	lifecycleMu sync.Mutex
	ryugi       ryugiRuntimeState

	mu        sync.RWMutex
	index     ExtensionsIndex
	manifests map[string]*ExtensionManifest
	tracked   map[string][]int // pluginID -> tracked helper/watcher PIDs

	ticketMu sync.Mutex
	tickets  map[string]extViewTicketEntry

	extensionSocketTransport *http.Transport

	bootstrapMu    sync.Mutex
	bootstrapped   map[string]map[string]string // sessionID -> pluginID -> last applied skills_profile
	selectionDedup map[string]map[string]string // sessionID -> pluginID -> last delivered selection_context
	driversMu      sync.RWMutex
	drivers        map[string]ExtensionRuntimeDriver
	httpObserveCl  *http.Client

	nodeProbeMu  sync.Mutex
	nodeProbeAt  time.Time
	nodeProbeBin string
	nodeProbeVer string
	nodeProbeOK  bool
}

// NewExtensionManager creates an ExtensionManager and reconciles any persisted state on disk.
func NewExtensionManager(opts ExtensionManagerOptions) (*ExtensionManager, error) {
	logger := opts.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	policy := DefaultExtensionTrustPolicy()
	if opts.TrustPolicy != nil {
		policy = *opts.TrustPolicy
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 90 * time.Second}
	}
	m := &ExtensionManager{
		cfg:             opts.Config,
		logger:          logger,
		trustPolicy:     policy,
		httpClient:      hc,
		mergedPathFn:    opts.MergedPathFunc,
		onChanged:       opts.OnChanged,
		onSkillsChanged: opts.OnSkillsChanged,
		agent:           opts.Agent,
		index: ExtensionsIndex{
			SchemaVersion: ExtensionSchemaVersion,
			Items:         make(map[string]ExtensionRecord),
		},
		manifests:      make(map[string]*ExtensionManifest),
		tracked:        make(map[string][]int),
		tickets:        make(map[string]extViewTicketEntry),
		bootstrapped:   make(map[string]map[string]string),
		selectionDedup: make(map[string]map[string]string),
		ryugi:          ryugiRuntimeState{watch: newRyugiWatchHub()},
		httpObserveCl:  &http.Client{Timeout: 1200 * time.Millisecond},
	}
	m.extensionSocketTransport = m.newExtensionSocketTransport()
	m.RegisterDriver(newRyugiExtensionDriver(m))
	if err := m.ReconcileOnStartup(); err != nil {
		return nil, err
	}
	return m, nil
}

// acquirePluginUseRLock acquires a shared runtime use lock for plugins that support
// in-place hot upgrades (currently Ryugi) and returns an idempotent release func.
func (m *ExtensionManager) acquirePluginUseRLock(pluginID string) func() {
	if m == nil || strings.TrimSpace(pluginID) != "ryugi" {
		return func() {}
	}
	m.ryugi.useMu.RLock()
	var once sync.Once
	return func() { once.Do(m.ryugi.useMu.RUnlock) }
}

// HasActiveExtensions provides a lock-free fast path for agentsvc hot loops.
func (m *ExtensionManager) HasActiveExtensions() bool {
	if m == nil {
		return false
	}
	return m.hasActive.Load()
}

// ReconcileOnStartup cleans abandoned staging directories, reloads workshop/extensions_index.json,
// verifies manifests, and re-materializes shims and skill projections without starting idle daemons.
func (m *ExtensionManager) ReconcileOnStartup() error {
	_ = os.RemoveAll(m.cfg.ExtensionsStagingDir())
	_ = os.MkdirAll(m.cfg.ExtensionsDir(), 0700)
	_ = os.MkdirAll(m.cfg.ExtensionsDataDir(), 0700)
	_ = os.MkdirAll(m.cfg.ExtensionsRuntimeDir(), 0700)

	m.mu.Lock()
	defer m.mu.Unlock()

	if raw, err := os.ReadFile(m.cfg.WorkshopExtensionsIndexPath()); err == nil {
		var loaded ExtensionsIndex
		if json.Unmarshal(raw, &loaded) == nil && loaded.Items != nil {
			m.index = loaded
		}
	}
	if m.index.Items == nil {
		m.index.Items = make(map[string]ExtensionRecord)
	}

	for id, rec := range m.index.Items {
		curDir := m.currentBundleDir(id)
		// The saved index is the commit record. A crash during activation can
		// leave the pointer ahead of the last committed version.
		target := filepath.Join("versions", rec.CurrentVersion)
		if active, err := os.Readlink(curDir); err == nil && active != target &&
			fileExists(filepath.Join(m.versionBundleDir(id, rec.CurrentVersion), "plugin.json")) {
			if err := atomicSymlink(target, curDir); err != nil {
				return err
			}
		}
		mf, err := readAndValidateManifest(curDir)
		if err != nil {
			rec.Enabled = false
			rec.State = ExtStateFailed
			rec.LastError = err.Error()
			m.index.Items[id] = rec
			continue
		}
		if drv := m.driver(id); drv != nil {
			if drv.OnReconcile(curDir, &rec, &mf) {
				if mfBytes, mErr := json.MarshalIndent(mf, "", "  "); mErr == nil {
					_ = atomicWriteFile(filepath.Join(curDir, "plugin.json"), append(mfBytes, '\n'), 0644)
				}
			}
		}
		m.manifests[id] = &mf
		if rec.Enabled {
			rec.State = ExtStateActive
			_ = m.materializeExtensionRuntimeLocked(id, rec, mf)
		} else {
			rec.State = ExtStateInstalledDisabled
			m.removePluginShimsLocked(id, &mf)
		}
		m.index.Items[id] = rec
	}
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	return m.saveIndexLocked()
}

// upgradeLegacyRyugiArtifactsProfile aligns previously installed Ryugi manifests whose
// artifacts_only profile only included ["artifacts"] with upstream's ["artifacts", "interface-craft"]
// whenever the installed bundle contains skills/interface-craft/SKILL.md.
func upgradeLegacyRyugiArtifactsProfile(bundleDir string, mf *ExtensionManifest) bool {
	if mf == nil || mf.Skills == nil || len(mf.Skills.Profiles) == 0 {
		return false
	}
	prof, ok := mf.Skills.Profiles["artifacts_only"]
	if !ok || !slices.Equal(prof.Include, []string{"artifacts"}) {
		return false
	}
	if !fileExists(filepath.Join(bundleDir, "skills", "interface-craft", "SKILL.md")) {
		return false
	}
	prof.Include = []string{"artifacts", "interface-craft"}
	mf.Skills.Profiles["artifacts_only"] = prof
	return true
}

func (m *ExtensionManager) refreshActiveFlagLocked() {
	active := false
	for _, rec := range m.index.Items {
		if rec.Enabled && rec.State == ExtStateActive {
			active = true
			break
		}
	}
	m.hasActive.Store(active)
}

func (m *ExtensionManager) currentBundleDir(id string) string {
	return filepath.Join(m.cfg.ExtensionsDir(), id, "current")
}

func (m *ExtensionManager) versionBundleDir(id, version string) string {
	return filepath.Join(m.cfg.ExtensionsDir(), id, "versions", version)
}

func (m *ExtensionManager) pluginDataDir(id string) string {
	return filepath.Join(m.cfg.ExtensionsDataDir(), id)
}

func (m *ExtensionManager) pluginRuntimeSocketDir(id string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(m.cfg.StateDir) + "\x00" + id))
	shortHash := hex.EncodeToString(sum[:4])
	return filepath.Join(os.TempDir(), fmt.Sprintf("kong-%s-%d-%s", id, os.Getuid(), shortHash))
}

func (m *ExtensionManager) saveIndexLocked() error {
	idxPath := m.cfg.WorkshopExtensionsIndexPath()
	if err := os.MkdirAll(filepath.Dir(idxPath), 0700); err != nil {
		return err
	}
	m.index.SchemaVersion = ExtensionSchemaVersion
	m.index.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(m.index, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(idxPath, append(raw, '\n'), 0600)
}

func atomicWriteFile(dest string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%s", dest, os.Getpid(), randomHex(4))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func atomicSymlink(target, linkPath string) error {
	if err := os.MkdirAll(filepath.Dir(linkPath), 0700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%s", linkPath, os.Getpid(), randomHex(4))
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, linkPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readAndValidateManifest(dir string) (ExtensionManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return ExtensionManifest{}, fmt.Errorf("read plugin.json: %w", err)
	}
	var mf ExtensionManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return ExtensionManifest{}, fmt.Errorf("decode plugin.json: %w", err)
	}
	if err := mf.Validate(); err != nil {
		return ExtensionManifest{}, err
	}
	return mf, nil
}

const nodeRuntimeProbeCacheTTL = 60 * time.Second

// ProbeNodeRuntime locates Node.js via Kong's merged shell PATH and common macOS toolchains.
// Results are cached for nodeRuntimeProbeCacheTTL so repeated server.bootstrap calls do not
// spawn node --version subprocesses synchronously on every reconnect.
func (m *ExtensionManager) ProbeNodeRuntime(ctx context.Context) (binPath string, version string, ok bool) {
	m.nodeProbeMu.Lock()
	if !m.nodeProbeAt.IsZero() && time.Since(m.nodeProbeAt) < nodeRuntimeProbeCacheTTL {
		bin, ver, found := m.nodeProbeBin, m.nodeProbeVer, m.nodeProbeOK
		m.nodeProbeMu.Unlock()
		return bin, ver, found
	}
	m.nodeProbeMu.Unlock()

	bin, ver, found := m.probeNodeRuntimeUncached(ctx)
	m.nodeProbeMu.Lock()
	m.nodeProbeAt = time.Now()
	m.nodeProbeBin = bin
	m.nodeProbeVer = ver
	m.nodeProbeOK = found
	m.nodeProbeMu.Unlock()
	return bin, ver, found
}

func (m *ExtensionManager) probeNodeRuntimeUncached(ctx context.Context) (binPath string, version string, ok bool) {
	var searchDirs []string
	if m.mergedPathFn != nil {
		for _, p := range filepath.SplitList(m.mergedPathFn()) {
			if p = strings.TrimSpace(p); p != "" {
				searchDirs = append(searchDirs, p)
			}
		}
	}
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if p = strings.TrimSpace(p); p != "" {
			searchDirs = append(searchDirs, p)
		}
	}
	home, _ := os.UserHomeDir()
	nodeName := "node"
	if runtime.GOOS == "windows" {
		nodeName = "node.exe"
		if pf := strings.TrimSpace(os.Getenv("ProgramFiles")); pf != "" {
			searchDirs = append(searchDirs, filepath.Join(pf, "nodejs"))
		}
		if lad := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); lad != "" {
			searchDirs = append(searchDirs,
				filepath.Join(lad, "Programs", "nodejs"),
				filepath.Join(lad, "Volta", "bin"),
				filepath.Join(lad, "mise", "shims"),
			)
		}
		if home != "" {
			searchDirs = append(searchDirs,
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, "scoop", "shims"),
			)
		}
	} else {
		searchDirs = append(searchDirs,
			"/opt/homebrew/bin",
			"/usr/local/bin",
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
			filepath.Join(home, ".fnm", "current", "bin"),
		)
		if nvmVersions, err := os.ReadDir(filepath.Join(home, ".nvm", "versions", "node")); err == nil {
			for i := len(nvmVersions) - 1; i >= 0; i-- {
				searchDirs = append(searchDirs, filepath.Join(home, ".nvm", "versions", "node", nvmVersions[i].Name(), "bin"))
			}
		}
	}

	seen := make(map[string]bool)
	for _, d := range searchDirs {
		cand := filepath.Join(d, nodeName)
		key := cand
		if runtime.GOOS == "windows" {
			key = strings.ToLower(cand)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		st, err := os.Stat(cand)
		if err != nil || st.IsDir() || (runtime.GOOS != "windows" && st.Mode()&0111 == 0) {
			continue
		}
		pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		cmd := exec.CommandContext(pCtx, cand, "--version")
		hideCmdWindow(cmd)
		out, cErr := cmd.Output()
		cancel()
		if cErr != nil {
			continue
		}
		ver := strings.TrimSpace(string(out))
		if tup, pErr := parseLooseSemverTuple(ver); pErr == nil && tup.major >= 20 {
			return cand, strings.TrimPrefix(ver, "v"), true
		}
	}
	return "", "", false
}

// CatalogSnapshot returns installed extensions alongside Kong's official extension catalog.
func (m *ExtensionManager) CatalogSnapshot(ctx context.Context) PluginCatalogOutput {
	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	_ = nodeBin

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := PluginCatalogOutput{
		Extensions: make([]ExtensionStatusInfo, 0, len(m.index.Items)),
		Catalog:    BuiltInExtensionCatalog(),
	}
	ids := make([]string, 0, len(m.index.Items))
	for id := range m.index.Items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec := m.index.Items[id]
		out.Extensions = append(out.Extensions, m.statusInfoLocked(id, rec, nodeOK, nodeVer))
	}
	return out
}

// ListAsPluginInfos projects installed bundle extensions into PluginInfo entries for BootstrapOutput / plugin.list.
func (m *ExtensionManager) ListAsPluginInfos() []PluginInfo {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]PluginInfo, 0, len(m.index.Items))
	for id, rec := range m.index.Items {
		en := rec.Enabled
		out = append(out, PluginInfo{
			ID:             id,
			Name:           rec.Name,
			Runtime:        "bundle",
			Version:        rec.CurrentVersion,
			Enabled:        &en,
			State:          rec.State,
			UpstreamAuthor: rec.Publisher.UpstreamName,
			Homepage:       rec.Publisher.Homepage,
			SourcePath:     m.currentBundleDir(id),
			Description:    rec.Description,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *ExtensionManager) statusInfoLocked(id string, rec ExtensionRecord, nodeOK bool, nodeVer string) ExtensionStatusInfo {
	var mfCopy *ExtensionManifest
	var schema []ExtensionSettingField
	if mf := m.manifests[id]; mf != nil {
		cp := *mf
		mfCopy = &cp
		if cp.UI != nil {
			schema = slices.Clone(cp.UI.SettingsSchema)
		}
		if actions := extensionSidebarActions(rec, mf); len(actions) > 0 {
			ui := ExtensionUISpec{}
			if cp.UI != nil {
				ui = *cp.UI
			}
			ui.SidebarActions = slices.Clone(actions)
			mfCopy.UI = &ui
		}
	}
	watchers := m.countActiveWatchersLocked(id)
	out := ExtensionStatusInfo{
		Record:         rec,
		Manifest:       mfCopy,
		ServiceRunning: len(m.tracked[id]) > 0,
		ActiveWatchers: watchers,
		NodeAvailable:  nodeOK,
		NodeVersion:    nodeVer,
		SettingsSchema: schema,
	}
	if id == "ryugi" {
		out.RuntimeVersion = rec.RuntimeVersion
		out.UpdateState = m.ryugi.updateState
		out.UpdateError = m.ryugi.updateError
	}
	return out
}

func (m *ExtensionManager) countActiveWatchersLocked(id string) int {
	aliveCount := 0
	if id == "ryugi" && m.ryugi.watch != nil {
		aliveCount += m.ryugi.watch.activeCount()
	}
	workersDir := filepath.Join(m.pluginDataDir(id), "data", "cmd-comment-watch", "workers", "kong")
	if aliveCount == 0 {
		entries, err := os.ReadDir(workersDir)
		if err != nil {
			return 0
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(workersDir, ent.Name()))
			if rErr != nil {
				continue
			}
			var st struct {
				PID int `json:"pid"`
			}
			if json.Unmarshal(raw, &st) == nil && isPIDAlive(st.PID) {
				aliveCount++
			}
		}
		return aliveCount
	}
	entries, err := os.ReadDir(workersDir)
	if err != nil {
		return aliveCount
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(workersDir, ent.Name()))
		if rErr != nil {
			continue
		}
		var st struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(raw, &st) == nil && isPIDAlive(st.PID) {
			aliveCount++
		}
	}
	return aliveCount
}

// Status returns detailed status for a single installed extension.
func (m *ExtensionManager) Status(ctx context.Context, id string) (ExtensionStatusInfo, error) {
	_, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.index.Items[strings.TrimSpace(id)]
	if !ok {
		return ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	return m.statusInfoLocked(rec.ID, rec, nodeOK, nodeVer), nil
}

// Install installs or upgrades an Extension Bundle atomically from the official catalog,
// a signed release archive/URL, or (when allowLocal is true) a local directory or archive.
func (m *ExtensionManager) Install(ctx context.Context, in PluginInstallInput) (PluginInstallOutput, error) {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}
	source := strings.TrimSpace(in.Source)
	targetID := strings.TrimSpace(in.ID)
	if source == "" {
		source = targetID
	}
	if source == "" {
		return PluginInstallOutput{}, errors.New("plugin id or source is required")
	}

	if err := os.MkdirAll(m.cfg.ExtensionsStagingDir(), 0700); err != nil {
		return PluginInstallOutput{}, err
	}
	stageDir, err := os.MkdirTemp(m.cfg.ExtensionsStagingDir(), "stage-*")
	if err != nil {
		return PluginInstallOutput{}, err
	}
	defer func() { _ = os.RemoveAll(stageDir) }()

	unpackDir := filepath.Join(stageDir, "bundle")
	if err := os.MkdirAll(unpackDir, 0755); err != nil {
		return PluginInstallOutput{}, err
	}

	var (
		mf         ExtensionManifest
		sourceKind string
		sourceURL  string
		trustTier  string
	)

	// Determine existing version if already installed (for downgrade check & permission diff).
	m.mu.RLock()
	var prevRec *ExtensionRecord
	if targetID != "" {
		if existing, ok := m.index.Items[targetID]; ok {
			cp := existing
			prevRec = &cp
		}
	}
	m.mu.RUnlock()
	if old := in.ryugiPrevious; old != nil && (prevRec == nil || !prevRec.Enabled ||
		prevRec.Source != "official_catalog" || prevRec.CurrentVersion != old.CurrentVersion ||
		prevRec.RuntimeVersion != old.RuntimeVersion || !prevRec.UpdatedAt.Equal(old.UpdatedAt)) {
		return PluginInstallOutput{}, errRyugiUpdateSuperseded
	}

	switch {
	case source == "ryugi" || (targetID == "ryugi" && source == "ryugi"):
		bundleURL := strings.TrimSpace(os.Getenv("KONG_RYUGI_BUNDLE_URL"))
		if bundleURL != "" && !in.automatic {
			mf, err = m.stageSignedArchiveSource(ctx, bundleURL, "ryugi", stageDir, unpackDir, prevRec, in.AllowDowngrade)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "release_url"
			sourceURL = bundleURL
			trustTier = ExtTrustOfficial
		} else {
			release := in.ryugiRelease
			if release == nil {
				resolved, resolveErr := m.resolveRyugiRelease(ctx, strings.TrimSpace(in.Version))
				if resolveErr != nil {
					return PluginInstallOutput{}, resolveErr
				}
				release = &resolved
			}
			mf, sourceURL, err = m.stageOfficialRyugiFromGitHub(ctx, *release, stageDir, unpackDir)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "official_catalog"
			trustTier = ExtTrustOfficial
		}

	case strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://"):
		mf, err = m.stageSignedArchiveSource(ctx, source, targetID, stageDir, unpackDir, prevRec, in.AllowDowngrade)
		if err != nil {
			return PluginInstallOutput{}, err
		}
		sourceKind = "release_url"
		sourceURL = source
		trustTier = mf.Publisher.TrustTier
		if trustTier == "" {
			trustTier = ExtTrustThirdPartySigned
		}

	default:
		// Local file (.tar.gz) or local directory: check if signed .attestation.json exists alongside archive;
		// otherwise require AllowLocal.
		cleanSrc := filepath.Clean(source)
		info, stErr := os.Stat(cleanSrc)
		if stErr != nil {
			return PluginInstallOutput{}, fmt.Errorf("unknown catalog id or missing path %q: %w", source, stErr)
		}
		if !info.IsDir() && fileExists(cleanSrc+".attestation.json") && !in.AllowLocal {
			mf, err = m.stageLocalSignedArchive(cleanSrc, cleanSrc+".attestation.json", targetID, unpackDir, prevRec, in.AllowDowngrade)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "release_archive"
			sourceURL = cleanSrc
			trustTier = mf.Publisher.TrustTier
			if trustTier == "" {
				trustTier = ExtTrustOfficial
			}
		} else {
			if !in.AllowLocal {
				return PluginInstallOutput{}, errors.New("installing unsigned local bundles requires --allow-local")
			}
			if info.IsDir() {
				if err := copyBundleDirectorySafe(cleanSrc, unpackDir); err != nil {
					return PluginInstallOutput{}, err
				}
			} else {
				f, oErr := os.Open(cleanSrc)
				if oErr != nil {
					return PluginInstallOutput{}, oErr
				}
				err = extractTarGzSafe(f, unpackDir, false)
				_ = f.Close()
				if err != nil {
					return PluginInstallOutput{}, err
				}
			}
			// If installing a raw upstream ryugi checkout locally without plugin.json, apply the official overlay automatically.
			if !fileExists(filepath.Join(unpackDir, "plugin.json")) && fileExists(filepath.Join(unpackDir, "skills", "using-ryugi", "SKILL.md")) {
				if _, oErr := ApplyRyugiOverlay(unpackDir, in.Version); oErr != nil {
					return PluginInstallOutput{}, oErr
				}
			}
			mf, err = readAndValidateManifest(unpackDir)
			if err != nil {
				return PluginInstallOutput{}, err
			}
			sourceKind = "local_dev"
			sourceURL = cleanSrc
			trustTier = ExtTrustLocalDev
		}
	}

	if prevRec == nil {
		m.mu.RLock()
		if existing, ok := m.index.Items[mf.ID]; ok {
			cp := existing
			prevRec = &cp
		}
		m.mu.RUnlock()
	}
	if prevRec != nil && !in.AllowDowngrade && trustTier != ExtTrustLocalDev {
		if cmp, cErr := CompareExtensionVersions(mf.Version, prevRec.CurrentVersion); cErr == nil && cmp < 0 {
			return PluginInstallOutput{}, fmt.Errorf("refusing downgrade of %s from %s to %s without --allow-downgrade", mf.ID, prevRec.CurrentVersion, mf.Version)
		}
	}

	// Verify CLI command non-collision with other installed extensions.
	if err := m.checkCommandCollisions(mf); err != nil {
		return PluginInstallOutput{}, err
	}

	// Check runtime requirements (e.g. node >= 20.0.0).
	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	if reqNode, needsNode := mf.Compatibility.RuntimeRequirements["node"]; needsNode && reqNode != "" {
		if !nodeOK {
			return PluginInstallOutput{}, fmt.Errorf("%s requires Node.js (%s), which was not found on PATH", mf.Name, reqNode)
		}
	}

	// Check permission grants: on upgrade, if new permissions are added without AutoGrant/GrantPermissions, reject cleanly.
	grantedPerms := slices.Clone(mf.Permissions)
	if !in.AutoGrant && len(in.GrantPermissions) > 0 {
		for _, reqP := range mf.Permissions {
			if !slices.Contains(in.GrantPermissions, reqP) {
				return PluginInstallOutput{}, fmt.Errorf("required permission %q was not granted", reqP)
			}
		}
	} else if !in.AutoGrant && prevRec != nil {
		for _, reqP := range mf.Permissions {
			if !slices.Contains(prevRec.GrantedPermissions, reqP) {
				return PluginInstallOutput{}, fmt.Errorf("upgrade of %s requests new permission %q; re-confirm permissions to proceed", mf.ID, reqP)
			}
		}
	}

	managedRyugi := sourceKind == "official_catalog" && !in.SkipPrewarm
	prewarmed := false
	runtimeVersion := ""
	if managedRyugi {
		var installed bool
		mf, runtimeVersion, installed, err = m.prepareRyugiPair(ctx, mf, unpackDir, stageDir, nodeBin, prevRec, in)
		if err != nil {
			return PluginInstallOutput{}, err
		}
		if installed {
			status, err := m.Status(ctx, mf.ID)
			return PluginInstallOutput{Extension: status, Prewarmed: true}, err
		}
		if err := atomicWriteFile(filepath.Join(unpackDir, "kong", "upstream-source"), []byte(sourceURL+"\n"), 0600); err != nil {
			return PluginInstallOutput{}, err
		}
		prewarmed = true
	}
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}
	if managedRyugi && prevRec != nil {
		var acquired bool
		switch {
		case in.ryugiForce:
			// Revoke active Ryugi view tickets so open previews stop re-acquiring
			// ryugiUseMu while we force-restart the runtime.
			m.revokeViewTicketsForPlugin(mf.ID)
			acquired = m.tryAcquireRyugiWriteLease(ctx, 3*time.Second)
			if !acquired && ctx.Err() == nil {
				// A wedged Ryugi Hub can keep a reverse-proxy reader holding ryugiUseMu;
				// force-stop managed Ryugi processes to unblock readers, then retry.
				m.mu.RLock()
				prevMF := m.manifests[mf.ID]
				m.mu.RUnlock()
				_, _ = m.stopExtensionProcessesMode(ctx, mf.ID, prevMF, true)
				acquired = m.tryAcquireRyugiWriteLease(ctx, 5*time.Second)
			}
		case in.ryugiManual || !in.automatic:
			acquired = m.tryAcquireRyugiWriteLease(ctx, 2*time.Second)
		default:
			acquired = m.tryAcquireIdleRyugi(m.agent)
		}
		if !acquired {
			return PluginInstallOutput{}, errRyugiUpdateBusy
		}
		defer m.ryugi.useMu.Unlock()
		if prevRec.RuntimeVersion == "" && prevRec.Source == "official_catalog" {
			if err := m.pinLegacyRyugi(*prevRec); err != nil {
				return PluginInstallOutput{}, err
			}
			prevRec.RuntimeVersion = ryugiBundleRuntimeVersion(m.currentBundleDir(mf.ID))
		}
	}

	// Commit the staged directory before stopping services or changing the active pointer.
	verDest := m.versionBundleDir(mf.ID, mf.Version)
	if err := os.MkdirAll(filepath.Dir(verDest), 0700); err != nil {
		return PluginInstallOutput{}, err
	}
	var savedDir string
	if _, err := os.Lstat(verDest); err == nil {
		savedDir = filepath.Join(stageDir, "replaced-bundle")
		if err := os.Rename(verDest, savedDir); err != nil {
			return PluginInstallOutput{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return PluginInstallOutput{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(verDest)
			if savedDir != "" {
				_ = os.Rename(savedDir, verDest)
			}
		}
	}()
	if err := os.Rename(unpackDir, verDest); err != nil {
		return PluginInstallOutput{}, fmt.Errorf("commit version directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}
	if prevRec != nil {
		m.mu.RLock()
		previousManifest := m.manifests[mf.ID]
		m.mu.RUnlock()
		if _, stopErr := m.stopExtensionProcessesMode(ctx, mf.ID, previousManifest, in.ryugiForce); stopErr != nil && managedRyugi {
			return PluginInstallOutput{}, stopErr
		}
	}
	if err := ctx.Err(); err != nil {
		return PluginInstallOutput{}, err
	}

	// Flip extensions/<id>/current -> versions/<version>.
	curLink := m.currentBundleDir(mf.ID)
	if err := atomicSymlink(filepath.Join("versions", mf.Version), curLink); err != nil {
		return PluginInstallOutput{}, fmt.Errorf("activate current symlink: %w", err)
	}

	now := time.Now().UTC()
	m.mu.Lock()
	settings := mf.DefaultSettingsMap()
	var projOverrides map[string]ExtensionProjectOverride
	installedAt := now
	var versions []string
	if prevRec != nil {
		installedAt = prevRec.InstalledAt
		for k, v := range prevRec.Settings {
			settings[k] = v
		}
		projOverrides = maps.Clone(prevRec.ProjectOverrides)
		versions = slices.Clone(prevRec.InstalledVersions)
	}
	if !slices.Contains(versions, mf.Version) {
		versions = append(versions, mf.Version)
	}
	retainedVersions := []string{mf.Version}

	rec := ExtensionRecord{
		ID:                 mf.ID,
		Mechanism:          "plugin",
		Runtime:            "bundle",
		Surfaces:           slices.Clone(mf.Surfaces),
		Name:               mf.Name,
		Description:        mf.Description,
		CurrentVersion:     mf.Version,
		UpstreamVersion:    mf.UpstreamVersion,
		RuntimeVersion:     runtimeVersion,
		InstalledVersions:  retainedVersions,
		Enabled:            true,
		State:              ExtStateActive,
		Source:             sourceKind,
		SourceURL:          sourceURL,
		TrustTier:          trustTier,
		Publisher:          mf.Publisher,
		GrantedPermissions: grantedPerms,
		Settings:           settings,
		ProjectOverrides:   projOverrides,
		InstalledAt:        installedAt,
		UpdatedAt:          now,
	}
	if prevRec != nil {
		rec.Enabled = prevRec.Enabled
		if !rec.Enabled {
			rec.State = ExtStateInstalledDisabled
		}
	}
	previousManifest := m.manifests[mf.ID]
	restore := func() {
		if prevRec == nil {
			delete(m.index.Items, mf.ID)
			delete(m.manifests, mf.ID)
			_ = os.Remove(curLink)
			m.removePluginShimsLocked(mf.ID, &mf)
		} else {
			m.index.Items[mf.ID] = *prevRec
			m.manifests[mf.ID] = previousManifest
			_ = atomicSymlink(filepath.Join("versions", prevRec.CurrentVersion), curLink)
			if prevRec.Enabled && previousManifest != nil {
				_ = m.materializeExtensionRuntimeLocked(mf.ID, *prevRec, *previousManifest)
			}
		}
		m.refreshActiveFlagLocked()
		_ = m.rebuildClaudeViewsLocked()
	}
	if err := m.materializeExtensionRuntimeLocked(mf.ID, rec, mf); err != nil {
		restore()
		m.mu.Unlock()
		return PluginInstallOutput{}, err
	}
	if !rec.Enabled {
		m.removePluginShimsLocked(mf.ID, &mf)
	}
	mfCopy := mf
	m.manifests[mf.ID] = &mfCopy
	m.index.Items[mf.ID] = rec
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	if err := m.saveIndexLocked(); err != nil {
		restore()
		m.mu.Unlock()
		return PluginInstallOutput{}, err
	}
	committed = true
	m.pruneOldVersionsLocked(mf.ID, retainedVersions, versions)
	statusInfo := m.statusInfoLocked(mf.ID, rec, nodeOK, nodeVer)
	m.mu.Unlock()

	// Optional prewarm: for Ryugi, run `ryugi.cjs --version --format json` inside isolated cache
	// so ryugi-artifacts is cached inside <StateDir>/extensions-data/ryugi/cache immediately.
	if !managedRyugi && !in.SkipPrewarm && mf.ID == "ryugi" && nodeBin != "" {
		if err := m.prewarmRyugiArtifacts(ctx, verDest, nodeBin); err == nil {
			prewarmed = true
		} else {
			m.logger.Printf("extmgr: ryugi prewarm note (will retry on first invocation): %v", err)
		}
	}

	m.notifyChanged(true)
	return PluginInstallOutput{
		Extension: statusInfo,
		Prewarmed: prewarmed,
	}, nil
}

func (m *ExtensionManager) prewarmRyugiArtifacts(ctx context.Context, bundleDir, nodeBin string) error {
	launcher := filepath.Join(bundleDir, "skills", "artifacts", "app", "ryugi.cjs")
	if !fileExists(launcher) {
		return nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, nodeBin, launcher, "--version", "--format", "json")
	hideCmdWindow(cmd)
	cmd.Env = m.isolatedExtensionEnv("ryugi", bundleDir, nodeBin, "", "", "timeline_card_only")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (m *ExtensionManager) pruneOldVersionsLocked(id string, keep, versions []string) {
	for _, v := range versions {
		if !slices.Contains(keep, v) {
			_ = os.RemoveAll(m.versionBundleDir(id, v))
		}
	}
}

func (m *ExtensionManager) checkCommandCollisions(cand ExtensionManifest) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wantCmds := make(map[string]bool)
	for _, c := range cand.CLI {
		wantCmds[strings.ToLower(c.Name)] = true
		for _, al := range c.Aliases {
			wantCmds[strings.ToLower(al)] = true
		}
	}
	for otherID, otherMF := range m.manifests {
		if otherID == cand.ID || otherMF == nil {
			continue
		}
		for _, oc := range otherMF.CLI {
			for _, name := range append([]string{oc.Name}, oc.Aliases...) {
				if wantCmds[strings.ToLower(name)] {
					return fmt.Errorf("CLI command %q conflicts with installed extension %q", name, otherID)
				}
			}
		}
	}
	return nil
}

func (m *ExtensionManager) stageSignedArchiveSource(
	ctx context.Context,
	archiveURL, wantID, stageDir, unpackDir string,
	prevRec *ExtensionRecord,
	allowDowngrade bool,
) (ExtensionManifest, error) {
	archPath := filepath.Join(stageDir, "bundle.tar.gz")
	if err := m.downloadBoundedFile(ctx, archiveURL, archPath, maxExtensionArchiveBytes); err != nil {
		return ExtensionManifest{}, fmt.Errorf("download extension archive: %w", err)
	}
	attPath := filepath.Join(stageDir, "bundle.attestation.json")
	if err := m.downloadBoundedFile(ctx, archiveURL+".attestation.json", attPath, 1<<20); err != nil {
		return ExtensionManifest{}, fmt.Errorf("download release-attestation.json: %w", err)
	}
	return m.stageLocalSignedArchive(archPath, attPath, wantID, unpackDir, prevRec, allowDowngrade)
}

func (m *ExtensionManager) stageLocalSignedArchive(
	archPath, attPath, wantID, unpackDir string,
	prevRec *ExtensionRecord,
	allowDowngrade bool,
) (ExtensionManifest, error) {
	attRaw, err := os.ReadFile(attPath)
	if err != nil {
		return ExtensionManifest{}, fmt.Errorf("read attestation: %w", err)
	}
	var att ReleaseAttestation
	if err := json.Unmarshal(attRaw, &att); err != nil {
		return ExtensionManifest{}, fmt.Errorf("decode attestation: %w", err)
	}
	st, err := os.Stat(archPath)
	if err != nil {
		return ExtensionManifest{}, err
	}
	sumHex, err := sha256FileHex(archPath)
	if err != nil {
		return ExtensionManifest{}, err
	}
	curVer := ""
	if prevRec != nil {
		curVer = prevRec.CurrentVersion
	}
	if err := VerifyReleaseAttestation(att, m.trustPolicy, wantID, runtime.GOOS, runtime.GOARCH, sumHex, st.Size(), curVer, allowDowngrade); err != nil {
		return ExtensionManifest{}, err
	}
	f, err := os.Open(archPath)
	if err != nil {
		return ExtensionManifest{}, err
	}
	err = extractTarGzSafe(f, unpackDir, false)
	_ = f.Close()
	if err != nil {
		return ExtensionManifest{}, err
	}
	mf, err := readAndValidateManifest(unpackDir)
	if err != nil {
		return ExtensionManifest{}, err
	}
	if mf.ID != att.PluginID || mf.Version != att.Version {
		return ExtensionManifest{}, fmt.Errorf("manifest (%s@%s) does not match signed attestation (%s@%s)", mf.ID, mf.Version, att.PluginID, att.Version)
	}
	return mf, nil
}

func (m *ExtensionManager) resolveRyugiRelease(ctx context.Context, wantVersion string) (ryugiRelease, error) {
	apiBase := strings.TrimRight(strings.TrimSpace(os.Getenv("KONG_RYUGI_UPSTREAM_API_URL")), "/")
	if apiBase == "" {
		apiBase = "https://api.github.com/repos/Innei/ryugi"
	}
	relEndpoint := apiBase + "/releases/latest"
	if wantVersion != "" {
		tag := wantVersion
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
		relEndpoint = apiBase + "/releases/tags/" + tag
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, relEndpoint, nil)
	if err != nil {
		return ryugiRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Kong-ExtensionManager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ryugiRelease{}, fmt.Errorf("fetch upstream Innei/ryugi release metadata: %w", err)
	}
	body, rErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if rErr != nil {
		return ryugiRelease{}, rErr
	}
	if resp.StatusCode != http.StatusOK {
		return ryugiRelease{}, fmt.Errorf("upstream GitHub release lookup returned HTTP %d", resp.StatusCode)
	}
	var ghRel struct {
		TagName    string `json:"tag_name"`
		TarballURL string `json:"tarball_url"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &ghRel); err != nil || strings.TrimSpace(ghRel.TarballURL) == "" {
		return ryugiRelease{}, errors.New("invalid GitHub release metadata for Innei/ryugi")
	}

	upVer := strings.TrimPrefix(strings.TrimSpace(ghRel.TagName), "v")
	if !stableRyugiVersion.MatchString(upVer) {
		return ryugiRelease{}, fmt.Errorf("invalid upstream Ryugi stable version %q", upVer)
	}
	if wantVersion != "" && strings.TrimPrefix(wantVersion, "v") != upVer {
		return ryugiRelease{}, errors.New("upstream Ryugi release does not match requested version")
	}
	if apiBase == "https://api.github.com/repos/Innei/ryugi" &&
		ghRel.TarballURL != apiBase+"/tarball/v"+upVer {
		return ryugiRelease{}, errors.New("unexpected Ryugi tarball source")
	}
	release := ryugiRelease{Version: upVer, TarballURL: ghRel.TarballURL}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	hookName := "ryugi-hook-" + runtime.GOOS + "-" + arch
	for _, asset := range ghRel.Assets {
		if asset.Name == hookName {
			if apiBase == "https://api.github.com/repos/Innei/ryugi" &&
				asset.URL != "https://github.com/Innei/ryugi/releases/download/v"+upVer+"/"+hookName {
				return ryugiRelease{}, errors.New("unexpected Ryugi hook source")
			}
			release.HookURL, release.HookSHA256 = asset.URL, asset.Digest
			break
		}
	}
	return release, nil
}

func (m *ExtensionManager) stageOfficialRyugiFromGitHub(
	ctx context.Context, release ryugiRelease, stageDir, unpackDir string,
) (ExtensionManifest, string, error) {
	upVer := release.Version
	if minSafe := m.trustPolicy.MinSafeVersions["ryugi"]; minSafe != "" && upVer != "" {
		if cmp, cErr := CompareExtensionVersions(upVer, minSafe); cErr == nil && cmp < 0 {
			return ExtensionManifest{}, "", fmt.Errorf("upstream ryugi %s is below minimum safe version %s", upVer, minSafe)
		}
	}

	tarPath := filepath.Join(stageDir, "ryugi-upstream.tar.gz")
	if err := m.downloadBoundedFile(ctx, release.TarballURL, tarPath, maxExtensionArchiveBytes); err != nil {
		return ExtensionManifest{}, "", fmt.Errorf("download upstream Innei/ryugi tarball: %w", err)
	}
	tf, err := os.Open(tarPath)
	if err != nil {
		return ExtensionManifest{}, "", err
	}
	// GitHub tarballs wrap files inside a single top-level "<owner>-<repo>-<sha>/" directory.
	err = extractTarGzSafe(tf, unpackDir, true)
	_ = tf.Close()
	if err != nil {
		return ExtensionManifest{}, "", err
	}
	if upstreamRyugiBundleVersion(unpackDir) != upVer {
		return ExtensionManifest{}, "", errors.New("Ryugi source archive version does not match the release")
	}

	mf, err := ApplyRyugiOverlay(unpackDir, upVer)
	if err != nil {
		return ExtensionManifest{}, "", err
	}
	if fileExists(filepath.Join(unpackDir, "skills", "artifacts", "app", "hook-bin.sh")) {
		if err := m.stageRyugiNativeHook(ctx, release, unpackDir); err != nil {
			return ExtensionManifest{}, "", err
		}
		for i := range mf.Hooks.Subscriptions {
			sub := &mf.Hooks.Subscriptions[i]
			if sub.Event == "before_turn_start" {
				sub.Command = []string{ryugiNativeHookPath, "context"}
			}
		}
		if err := writeRyugiPairManifest(unpackDir, mf); err != nil {
			return ExtensionManifest{}, "", err
		}
	}

	return mf, release.TarballURL, nil
}

func (m *ExtensionManager) downloadBoundedFile(ctx context.Context, urlStr, destPath string, maxBytes int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Kong-ExtensionManager/1.0")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, urlStr)
	}
	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	n, cErr := io.Copy(f, io.LimitReader(resp.Body, maxBytes+1))
	_ = f.Close()
	if cErr != nil {
		_ = os.Remove(destPath)
		return cErr
	}
	if n > maxBytes {
		_ = os.Remove(destPath)
		return fmt.Errorf("archive exceeds %d byte limit", maxBytes)
	}
	return nil
}

// extractTarGzSafe extracts a .tar.gz stream into destDir while enforcing file count/size caps
// and rejecting path traversal, hardlinks, device nodes, setuid/setgid bits, and escaping symlinks.
func extractTarGzSafe(r io.Reader, destDir string, stripFirstComponent bool) error {
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("gzip reader: %w", err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)

	var totalBytes int64
	fileCount := 0
	type pendingLink struct {
		linkPath string
		target   string
	}
	var links []pendingLink

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar entry: %w", err)
		}
		fileCount++
		if fileCount > maxExtractedBundleFiles {
			return fmt.Errorf("archive exceeds %d file limit", maxExtractedBundleFiles)
		}

		rawName := strings.TrimLeft(filepath.ToSlash(hdr.Name), "/")
		if rawName == "" || rawName == "." {
			continue
		}
		if stripFirstComponent {
			idx := strings.IndexByte(rawName, '/')
			if idx < 0 {
				continue
			}
			rawName = strings.TrimLeft(rawName[idx+1:], "/")
			if rawName == "" {
				continue
			}
		}
		for _, part := range strings.Split(rawName, "/") {
			if part == ".." {
				return fmt.Errorf("unsafe path traversal in archive entry %q", hdr.Name)
			}
		}
		targetPath := filepath.Join(absDest, filepath.FromSlash(rawName))
		if !isSubpathOrEqual(absDest, targetPath) {
			return fmt.Errorf("archive entry %q escapes destination", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || totalBytes+hdr.Size > maxExtractedBundleBytes {
				return fmt.Errorf("extracted archive exceeds %d byte limit", maxExtractedBundleBytes)
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
				return err
			}
			perm := os.FileMode(hdr.Mode) & 0777
			if perm == 0 {
				perm = 0644
			}
			if perm&0111 != 0 {
				perm = 0755
			} else {
				perm = 0644
			}
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			n, cErr := io.Copy(out, io.LimitReader(tr, hdr.Size+1))
			_ = out.Close()
			if cErr != nil {
				return cErr
			}
			if n > hdr.Size {
				return fmt.Errorf("tar entry %q exceeded declared size", hdr.Name)
			}
			totalBytes += n
		case tar.TypeSymlink:
			linkTgt := hdr.Linkname
			if filepath.IsAbs(linkTgt) {
				return fmt.Errorf("absolute symlink %q -> %q rejected", hdr.Name, linkTgt)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(targetPath), filepath.FromSlash(linkTgt)))
			if !isSubpathOrEqual(absDest, resolved) {
				return fmt.Errorf("symlink %q -> %q escapes bundle root", hdr.Name, linkTgt)
			}
			links = append(links, pendingLink{linkPath: targetPath, target: linkTgt})
		default:
			return fmt.Errorf("unsupported tar entry type %d for %q", hdr.Typeflag, hdr.Name)
		}
	}

	for _, lk := range links {
		if err := os.MkdirAll(filepath.Dir(lk.linkPath), 0755); err != nil {
			return err
		}
		_ = os.Remove(lk.linkPath)
		if err := os.Symlink(lk.target, lk.linkPath); err != nil {
			return err
		}
	}
	return nil
}

func copyBundleDirectorySafe(srcDir, dstDir string) error {
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(absSrc, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absSrc, path)
		if err != nil || rel == "." {
			return err
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) ||
			rel == "node_modules" || strings.HasPrefix(rel, "node_modules"+string(os.PathSeparator)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(absDst, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			lt, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if filepath.IsAbs(lt) {
				return fmt.Errorf("absolute symlink %s rejected", rel)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), lt))
			if !isSubpathOrEqual(absDst, resolved) {
				return fmt.Errorf("escaping symlink %s -> %s rejected", rel, lt)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			return os.Symlink(lt, target)
		}
		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if info.Mode().IsRegular() {
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			perm := os.FileMode(0644)
			if info.Mode()&0111 != 0 {
				perm = 0755
			}
			return os.WriteFile(target, raw, perm)
		}
		return nil
	})
}

func isSubpathOrEqual(root, cand string) bool {
	cleanRoot := filepath.Clean(root)
	cleanCand := filepath.Clean(cand)
	if cleanRoot == cleanCand {
		return true
	}
	return strings.HasPrefix(cleanCand, cleanRoot+string(os.PathSeparator))
}

func sha256FileHex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// extensionEventDeliveryCommand is shared by the upstream CLI and native
// watcher. Plugin command flags follow the subcommand name.
func (m *ExtensionManager) extensionEventDeliveryCommand(pluginID string) []string {
	launcher := filepath.Join(m.cfg.StateDir, "bin", "kong")
	if !fileExists(launcher) {
		if exe, err := os.Executable(); err == nil && exe != "" {
			launcher = exe
		}
	}
	return []string{launcher, "plugin", "deliver-event", "--state-dir", m.cfg.StateDir,
		"--server", m.extensionLocalServer(), "--plugin", pluginID}
}

func (m *ExtensionManager) extensionLocalServer() string {
	if m.cfg.SocketPath != "" {
		return UnixEndpoint(m.cfg.SocketPath)
	}
	return "local"
}

// materializeExtensionRuntimeLocked writes <StateDir>/bin shims, __kong_ext_open, and hosts.json.
func (m *ExtensionManager) materializeExtensionRuntimeLocked(id string, rec ExtensionRecord, mf ExtensionManifest) error {
	dataDir := m.pluginDataDir(id)
	for _, sub := range []string{"", "data", "cache", "server", "logs"} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0700); err != nil {
			return err
		}
	}
	rtDir := m.pluginRuntimeSocketDir(id)
	if err := os.MkdirAll(rtDir, 0700); err == nil {
		_ = os.Chmod(rtDir, 0700)
	}

	// Write RYUGI_HOSTS_CONFIG hosts.json binding "kong" to the local owning daemon.
	deliveryCommand := m.extensionEventDeliveryCommand(id)
	hostsCfg := map[string]any{
		"hosts": map[string]any{
			"kong": map[string]any{
				"env":       "KONG_SESSION_ID",
				"agent":     "Kong",
				"command":   deliveryCommand,
				"timeoutMs": 15000,
			},
		},
	}
	if rawHosts, err := json.MarshalIndent(hostsCfg, "", "  "); err == nil {
		_ = atomicWriteFile(filepath.Join(dataDir, "hosts.json"), append(rawHosts, '\n'), 0600)
	}

	// Write <StateDir>/bin/__kong_ext_open browser interceptor helper.
	binDir := filepath.Join(m.cfg.StateDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return err
	}
	openHelperPath := filepath.Join(binDir, extOpenHelperName)
	openScript := fmt.Sprintf("#!/bin/sh\n%s__shared__\nexec %s plugin notify-url --state-dir %s --server %s \"$@\" >/dev/null 2>&1\n",
		extShimMarkerPrefix,
		shellQuoteSingle(deliveryCommand[0]),
		shellQuoteSingle(m.cfg.StateDir),
		shellQuoteSingle(m.extensionLocalServer()),
	)
	_ = atomicWriteFile(openHelperPath, []byte(openScript), 0755)

	if id == "ryugi" {
		hookHelperPath := filepath.Join(binDir, extRyugiHookHelperName)
		hookVersion := firstNonEmptyExt(rec.RuntimeVersion, rec.UpstreamVersion, mf.UpstreamVersion, "1.111.1")
		hookScript := renderRyugiHookHelperShim(deliveryCommand[0], m.cfg.StateDir, m.extensionLocalServer(), hookVersion)
		_ = atomicWriteFile(hookHelperPath, []byte(hookScript), 0755)
	}

	// Write <StateDir>/bin/<cmd> shims for CLI commands declared in manifest.
	if slices.Contains(rec.GrantedPermissions, ExtPermCLIPath) {
		openMode := rec.EffectiveSetting("", "open_mode", "timeline_card_only")
		curBundle := m.currentBundleDir(id)
		for _, cliSpec := range mf.CLI {
			targetBin := filepath.Join(curBundle, filepath.FromSlash(cliSpec.Path))
			for _, cmdName := range append([]string{cliSpec.Name}, cliSpec.Aliases...) {
				cmdName = strings.TrimSpace(cmdName)
				if cmdName == "" || IsReservedCLICommand(cmdName) {
					continue
				}
				shimPath := filepath.Join(binDir, cmdName)
				if existing, rErr := os.ReadFile(shimPath); rErr == nil {
					if !strings.Contains(string(existing), extShimMarkerPrefix) {
						return fmt.Errorf("refusing to overwrite non-extension binary %s", shimPath)
					}
				}
				shim := renderExtensionCLIShim(id, targetBin, m.cfg.StateDir, m.cfg.SocketPath, dataDir, rtDir, openMode)
				if err := atomicWriteFile(shimPath, []byte(shim), 0755); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func renderExtensionCLIShim(pluginID, targetBin, stateDir, sockPath, dataDir, rtDir, openMode string) string {
	return strings.Join([]string{
		"#!/bin/sh",
		extShimMarkerPrefix + pluginID,
		"export KONG_EXT_ID=" + shellQuoteSingle(pluginID),
		"export KONG_STATE_DIR=" + shellQuoteSingle(stateDir),
		"export KONG_SERVER_SOCK=" + shellQuoteSingle(sockPath),
		"export KONG_EXT_DATA_DIR=" + shellQuoteSingle(dataDir),
		"export KONG_EXT_RUNTIME_DIR=" + shellQuoteSingle(rtDir),
		`export KONG_EXT_OPEN_MODE="${KONG_EXT_OPEN_MODE:-` + strings.ReplaceAll(openMode, `"`, "") + `}"`,
		"target=" + shellQuoteSingle(targetBin),
		`if [ ! -x "$target" ]; then`,
		`  echo "Kong extension ` + pluginID + ` is disabled or unavailable." >&2`,
		`  exit 127`,
		`fi`,
		`exec "$target" "$@"`,
		"",
	}, "\n")
}

func renderRyugiHookHelperShim(kongLauncher, stateDir, serverEndpoint, hookVersion string) string {
	quotedKong := shellQuoteSingle(kongLauncher)
	quotedState := shellQuoteSingle(stateDir)
	quotedServer := shellQuoteSingle(serverEndpoint)
	version := strings.TrimSpace(hookVersion)
	if !stableRyugiVersion.MatchString(version) {
		version = "1.111.1"
	}
	return strings.Join([]string{
		"#!/bin/sh",
		extShimMarkerPrefix + "ryugi",
		`if [ "${KONG_RYUGI_WRAPPER_ACTIVE:-}" = "1" ]; then`,
		`  exit 0`,
		`fi`,
		`case "${1:-}" in`,
		`  launch-prepare)`,
		`    shift`,
		`    while [ $# -gt 0 ]; do`,
		`      case "$1" in`,
		`        --) shift; break ;;`,
		`        *) shift ;;`,
		`      esac`,
		`    done`,
		`    case "${1:-}" in`,
		`      start|update|write|create|verify|open)`,
		`        exec ` + quotedKong + ` plugin notify-artifact --prepare --cwd "$PWD" -- "$@"`,
		`        ;;`,
		`    esac`,
		`    exit 0`,
		`    ;;`,
		`  subscribe)`,
		`    PAYLOAD="$(cat)"`,
		`    if [ -n "$PAYLOAD" ]; then`,
		`      ` + quotedKong + ` plugin notify-artifact --state-dir ` + quotedState + ` --server ` + quotedServer + ` --plugin ryugi --hook-json "$PAYLOAD" >/dev/null 2>&1 &`,
		`    fi`,
		`    exit 0`,
		`    ;;`,
		`  --version)`,
		`    printf 'ryugi-hook ` + version + `\n'`,
		`    exit 0`,
		`    ;;`,
		`esac`,
		`exit 0`,
		"",
	}, "\n")
}

func (m *ExtensionManager) removePluginShimsLocked(id string, mf *ExtensionManifest) {
	binDir := filepath.Join(m.cfg.StateDir, "bin")
	marker := extShimMarkerPrefix + id
	if mf != nil {
		for _, cliSpec := range mf.CLI {
			for _, cmdName := range append([]string{cliSpec.Name}, cliSpec.Aliases...) {
				shimPath := filepath.Join(binDir, strings.TrimSpace(cmdName))
				if raw, err := os.ReadFile(shimPath); err == nil && strings.Contains(string(raw), marker) {
					_ = os.Remove(shimPath)
				}
			}
		}
	}
	if entries, err := os.ReadDir(binDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			p := filepath.Join(binDir, ent.Name())
			if raw, rErr := os.ReadFile(p); rErr == nil && strings.Contains(string(raw), marker) {
				_ = os.Remove(p)
			}
		}
	}
}

// rebuildClaudeViewsLocked synthesizes read-only skill-only Claude plugin directories
// (excluding hooks/ and monitors/ so Claude never double-fires hooks). Existing valid
// profile directories are synchronized in place so live mid-turn Claude processes never
// lose their mounted skill directory while settings or versions are updated.
func (m *ExtensionManager) rebuildClaudeViewsLocked() error {
	viewRoot := filepath.Join(m.cfg.ExtensionsRuntimeDir(), "claude-plugin-view")
	if !m.hasActive.Load() {
		_ = os.RemoveAll(viewRoot)
		return nil
	}
	if err := os.MkdirAll(viewRoot, 0755); err != nil {
		return err
	}
	keepDirs := make(map[string]bool)
	for id, rec := range m.index.Items {
		if !rec.Enabled || rec.State != ExtStateActive {
			continue
		}
		mf := m.manifests[id]
		if mf == nil || mf.Skills == nil || !slices.Contains(rec.GrantedPermissions, ExtPermSkillsRegister) {
			continue
		}
		skillsSrc := filepath.Join(m.currentBundleDir(id), filepath.FromSlash(mf.Skills.Root))
		entries, err := os.ReadDir(skillsSrc)
		if err != nil {
			continue
		}
		profiles := mf.Skills.Profiles
		if len(profiles) == 0 {
			profiles = map[string]ExtensionSkillProfile{
				"default": {Include: []string{"*"}},
			}
		}
		for profName, prof := range profiles {
			dirName := id + "-" + profName
			keepDirs[dirName] = true
			profDir := filepath.Join(viewRoot, dirName)
			skillsDir := filepath.Join(profDir, "skills")
			if err := os.MkdirAll(filepath.Join(profDir, ".claude-plugin"), 0755); err != nil {
				continue
			}
			if err := os.MkdirAll(skillsDir, 0755); err != nil {
				continue
			}
			cpJSON, _ := json.Marshal(map[string]any{
				"name":        id,
				"version":     strings.Split(rec.CurrentVersion, "-")[0],
				"description": rec.Description,
			})
			_ = atomicWriteFile(filepath.Join(profDir, ".claude-plugin", "plugin.json"), append(cpJSON, '\n'), 0644)

			includeAll := len(prof.Include) == 0 || slices.Contains(prof.Include, "*")
			wantSkills := make(map[string]string)
			for _, ent := range entries {
				if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
					continue
				}
				if !includeAll && !slices.Contains(prof.Include, ent.Name()) {
					continue
				}
				target := filepath.Join(skillsSrc, ent.Name())
				if fileExists(filepath.Join(target, "SKILL.md")) {
					wantSkills[ent.Name()] = target
				}
			}
			if existing, err := os.ReadDir(skillsDir); err == nil {
				for _, ent := range existing {
					if _, keep := wantSkills[ent.Name()]; !keep {
						_ = os.RemoveAll(filepath.Join(skillsDir, ent.Name()))
					}
				}
			}
			for name, target := range wantSkills {
				linkPath := filepath.Join(skillsDir, name)
				if cur, err := os.Readlink(linkPath); err == nil && cur == target {
					continue
				}
				_ = atomicSymlink(target, linkPath)
			}
		}
	}
	if existing, err := os.ReadDir(viewRoot); err == nil {
		for _, ent := range existing {
			if !keepDirs[ent.Name()] {
				_ = os.RemoveAll(filepath.Join(viewRoot, ent.Name()))
			}
		}
	}
	return nil
}

// SetEnabled enables or disables an installed extension atomically.
func (m *ExtensionManager) SetEnabled(ctx context.Context, id string, enabled bool) (ExtensionStatusInfo, error) {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	id = strings.TrimSpace(id)
	m.mu.Lock()
	rec, ok := m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	mf := m.manifests[id]
	m.mu.Unlock()

	if !enabled {
		_, _ = m.stopExtensionProcesses(ctx, id, mf)
	}

	_, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	m.mu.Lock()
	rec, ok = m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	rec.Enabled = enabled
	rec.UpdatedAt = time.Now().UTC()
	if enabled {
		if mf == nil {
			loaded, lErr := readAndValidateManifest(m.currentBundleDir(id))
			if lErr != nil {
				m.mu.Unlock()
				return ExtensionStatusInfo{}, lErr
			}
			mf = &loaded
			m.manifests[id] = mf
		}
		rec.State = ExtStateActive
		if err := m.materializeExtensionRuntimeLocked(id, rec, *mf); err != nil {
			m.mu.Unlock()
			return ExtensionStatusInfo{}, err
		}
	} else {
		rec.State = ExtStateInstalledDisabled
		m.removePluginShimsLocked(id, mf)
		m.revokeViewTicketsForPlugin(id)
	}
	m.index.Items[id] = rec
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	if err := m.saveIndexLocked(); err != nil {
		m.mu.Unlock()
		return ExtensionStatusInfo{}, err
	}
	info := m.statusInfoLocked(id, rec, nodeOK, nodeVer)
	m.mu.Unlock()

	m.notifyChanged(true)
	return info, nil
}

// Configure updates global settings or project-level overrides for an installed extension.
func (m *ExtensionManager) Configure(ctx context.Context, in PluginConfigureInput) (ExtensionStatusInfo, error) {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	id := strings.TrimSpace(in.ID)
	_, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)

	m.mu.Lock()
	rec, ok := m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	mf := m.manifests[id]
	if len(in.Settings) > 0 {
		if rec.Settings == nil {
			rec.Settings = make(map[string]string)
		}
		for k, v := range in.Settings {
			rec.Settings[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if pid := strings.TrimSpace(in.ProjectID); pid != "" {
		if rec.ProjectOverrides == nil {
			rec.ProjectOverrides = make(map[string]ExtensionProjectOverride)
		}
		if in.ClearProject {
			delete(rec.ProjectOverrides, pid)
		} else if in.ProjectOverride != nil {
			rec.ProjectOverrides[pid] = *in.ProjectOverride
		}
	}
	rec.UpdatedAt = time.Now().UTC()
	if rec.Enabled && mf != nil {
		_ = m.materializeExtensionRuntimeLocked(id, rec, *mf)
	}
	m.index.Items[id] = rec
	_ = m.rebuildClaudeViewsLocked()
	if err := m.saveIndexLocked(); err != nil {
		m.mu.Unlock()
		return ExtensionStatusInfo{}, err
	}
	info := m.statusInfoLocked(id, rec, nodeOK, nodeVer)
	m.mu.Unlock()

	m.notifyChanged(true)
	return info, nil
}

// Uninstall performs the strict 5-step zero-residue teardown:
// fence traffic -> unmount shims/skills/views -> stop Hub & watcher PGIDs -> wipe bundle (+ data on purge).
func (m *ExtensionManager) Uninstall(ctx context.Context, in PluginUninstallInput) (PluginUninstallOutput, error) {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	id := strings.TrimSpace(in.ID)
	m.mu.Lock()
	rec, ok := m.index.Items[id]
	if !ok {
		m.mu.Unlock()
		return PluginUninstallOutput{}, fmt.Errorf("extension %q is not installed", id)
	}
	mf := m.manifests[id]
	rec.Enabled = false
	rec.State = ExtStateDeactivating
	m.index.Items[id] = rec
	m.refreshActiveFlagLocked()
	m.removePluginShimsLocked(id, mf)
	_ = m.rebuildClaudeViewsLocked()
	m.mu.Unlock()

	// Revoke all active view tickets for this plugin immediately.
	m.revokeViewTicketsForPlugin(id)

	stopped, _ := m.stopExtensionProcesses(ctx, id, mf)

	// Remove bundle installation directory.
	_ = os.RemoveAll(filepath.Join(m.cfg.ExtensionsDir(), id))
	// Remove temporary runtime socket directory.
	_ = os.RemoveAll(m.pluginRuntimeSocketDir(id))

	purged := false
	if in.Purge {
		_ = os.RemoveAll(m.pluginDataDir(id))
		purged = true
	}

	m.mu.Lock()
	delete(m.index.Items, id)
	delete(m.manifests, id)
	delete(m.tracked, id)
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	// Remove __kong_ext_open if no bundle extensions remain installed.
	if len(m.index.Items) == 0 {
		_ = os.Remove(filepath.Join(m.cfg.StateDir, "bin", extOpenHelperName))
	}
	_ = m.saveIndexLocked()
	m.mu.Unlock()

	m.clearBootstrappedPlugin(id)
	m.notifyChanged(true)

	note := ""
	if mf != nil && mf.Hooks != nil && mf.Hooks.ProjectGitignore != nil {
		note = fmt.Sprintf("Project-local %s/ directories belong to your repositories and were left untouched.", mf.Hooks.ProjectGitignore.Dir)
	}
	return PluginUninstallOutput{
		ID:                id,
		Removed:           true,
		PurgedData:        purged,
		StoppedProcesses:  stopped,
		ProjectDotDirNote: note,
	}, nil
}

// ShutdownAll terminates all managed extension daemons and comment watchers on kongd exit.
func (m *ExtensionManager) ShutdownAll(ctx context.Context) {
	if m == nil {
		return
	}
	m.extensionSocketTransport.CloseIdleConnections()
	m.mu.RLock()
	ids := make([]string, 0, len(m.index.Items))
	mfs := make(map[string]*ExtensionManifest, len(m.manifests))
	for id := range m.index.Items {
		ids = append(ids, id)
		mfs[id] = m.manifests[id]
	}
	m.mu.RUnlock()

	for _, id := range ids {
		_, _ = m.stopExtensionProcesses(ctx, id, mfs[id])
	}
}

func (m *ExtensionManager) stopExtensionProcesses(ctx context.Context, id string, mf *ExtensionManifest) (int, error) {
	return m.stopExtensionProcessesMode(ctx, id, mf, false)
}

func (m *ExtensionManager) stopExtensionProcessesMode(ctx context.Context, id string, mf *ExtensionManifest, force bool) (int, error) {
	nodeBin, _, _ := m.ProbeNodeRuntime(ctx)
	curBundle := m.currentBundleDir(id)
	var gracefulErr error

	// 1. Stop in-process watchers first, then run graceful stop_command if configured.
	if id == "ryugi" {
		m.stopAllRyugiWatchers(true)
	}
	if mf != nil && mf.Service != nil && len(mf.Service.StopCommand) > 0 {
		stopBin := filepath.Join(curBundle, filepath.FromSlash(mf.Service.StopCommand[0]))
		if fileExists(stopBin) {
			sCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			cmd := exec.CommandContext(sCtx, stopBin, mf.Service.StopCommand[1:]...)
			hideCmdWindow(cmd)
			cmd.Env = m.isolatedExtensionEnv(id, curBundle, nodeBin, "", "", "timeline_card_only")
			stopErr := cmd.Run()
			cancel()
			if stopErr != nil && id == "ryugi" && ryugiBundleRuntimeVersion(curBundle) != "" && ctx.Err() == nil {
				gracefulErr = fmt.Errorf("stop active Ryugi runtime: %w", stopErr)
			}
		}
	}

	// 2. Collect all tracked PIDs, watcher worker PIDs, and managed Ryugi Hub PIDs.
	selfPID, parentPID := os.Getpid(), os.Getppid()
	pidSet := make(map[int]struct{})
	addPID := func(pid int) {
		if pid > 1 && pid != selfPID && pid != parentPID {
			pidSet[pid] = struct{}{}
		}
	}
	m.mu.Lock()
	for _, pid := range m.tracked[id] {
		addPID(pid)
	}
	delete(m.tracked, id)
	m.mu.Unlock()

	workersDir := filepath.Join(m.pluginDataDir(id), "data", "cmd-comment-watch", "workers", "kong")
	if entries, err := os.ReadDir(workersDir); err == nil {
		for _, ent := range entries {
			p := filepath.Join(workersDir, ent.Name())
			if raw, rErr := os.ReadFile(p); rErr == nil {
				var st struct {
					PID int `json:"pid"`
				}
				if json.Unmarshal(raw, &st) == nil {
					addPID(st.PID)
				}
			}
			_ = os.Remove(p)
		}
	}

	var managedServerDir string
	if id == "ryugi" {
		managedServerDir = filepath.Join(m.pluginDataDir(id), "server")
		if raw, err := os.ReadFile(filepath.Join(managedServerDir, "server.pid")); err == nil {
			if pid, pErr := strconv.Atoi(strings.TrimSpace(string(raw))); pErr == nil {
				addPID(pid)
			}
		}
		if _, _, _, pid, err := parseRyugiServerInfoFile(filepath.Join(managedServerDir, "server-info")); err == nil {
			addPID(pid)
		}
	}

	// 3. SIGTERM -> poll up to 3s -> SIGKILL process groups and PIDs.
	var livePIDs []int
	for pid := range pidSet {
		if isPIDAlive(pid) {
			livePIDs = append(livePIDs, pid)
			signalExtProcessGroup(pid)
		}
	}
	if len(livePIDs) > 0 {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			stillAlive := false
			for _, pid := range livePIDs {
				if isPIDAlive(pid) {
					stillAlive = true
					break
				}
			}
			if !stillAlive {
				break
			}
			time.Sleep(40 * time.Millisecond)
		}
		killedAny := false
		for _, pid := range livePIDs {
			if isPIDAlive(pid) {
				killExtProcessGroup(pid)
				killedAny = true
			}
		}
		if killedAny {
			killDeadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(killDeadline) {
				stillAlive := false
				for _, pid := range livePIDs {
					if isPIDAlive(pid) {
						stillAlive = true
						break
					}
				}
				if !stillAlive {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
		}
	}

	if force && id == "ryugi" {
		survivors := 0
		for _, pid := range livePIDs {
			if isPIDAlive(pid) {
				survivors++
			}
		}
		if survivors == 0 {
			if gracefulErr != nil {
				m.logger.Printf("extmgr: forced Ryugi runtime stop after graceful stop error: %v", gracefulErr)
				gracefulErr = nil
			}
			if managedServerDir != "" {
				_ = os.Remove(filepath.Join(managedServerDir, "server.pid"))
				_ = os.Remove(filepath.Join(managedServerDir, "server-info"))
			}
		}
	}

	// 4. Remove ephemeral socket files inside pluginRuntimeSocketDir.
	if gracefulErr != nil {
		return len(livePIDs), gracefulErr
	}
	rtDir := m.pluginRuntimeSocketDir(id)
	if entries, err := os.ReadDir(rtDir); err == nil {
		for _, ent := range entries {
			_ = os.RemoveAll(filepath.Join(rtDir, ent.Name()))
		}
	}
	return len(livePIDs), nil
}

func isPIDAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	return processAlive(pid)
}

func (m *ExtensionManager) isolatedExtensionEnv(id, bundleDir, nodeBin, sessionID, projectRoot, openMode string) []string {
	dataDir := m.pluginDataDir(id)
	rtDir := m.pluginRuntimeSocketDir(id)
	env := os.Environ()
	set := func(k, v string) {
		if v == "" {
			return
		}
		prefix := k + "="
		for i, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				env[i] = prefix + v
				return
			}
		}
		env = append(env, prefix+v)
	}
	set("PLUGIN_ROOT", bundleDir)
	set("PLUGIN_DATA", filepath.Join(dataDir, "data"))
	set("XDG_CACHE_HOME", filepath.Join(dataDir, "cache"))
	set("RYUGI_SERVER_HOME", filepath.Join(dataDir, "server"))
	set("RYUGI_RUNTIME_DIR", rtDir)
	set("RYUGI_HOSTS_CONFIG", filepath.Join(dataDir, "hosts.json"))
	set("RYUGI_NO_UPDATE_CHECK", "1")
	if id == "ryugi" {
		set("AI_AGENT", "Kong")
		set("KONG_RYUGI_WRAPPER_ACTIVE", "1")
		set("RYUGI_ARTIFACTS_VERSION", ryugiBundleRuntimeVersion(bundleDir))
		if hookHelper := filepath.Join(m.cfg.StateDir, "bin", extRyugiHookHelperName); fileExists(hookHelper) {
			set("RYUGI_HOOK_BIN", hookHelper)
			set("RYUGI_PLUGIN_ROOT", bundleDir)
		} else if hook := filepath.Join(bundleDir, ryugiNativeHookPath); fileExists(hook) {
			set("RYUGI_HOOK_BIN", hook)
			set("RYUGI_PLUGIN_ROOT", bundleDir)
		}
	}
	set("KONG_EXT_ID", id)
	set("KONG_EXT_DATA_DIR", dataDir)
	set("KONG_EXT_RUNTIME_DIR", rtDir)
	set("KONG_EXT_NODE_BIN", nodeBin)
	set("KONG_EXT_OPEN_MODE", openMode)
	set("KONG_STATE_DIR", m.cfg.StateDir)
	set("KONG_SERVER_SOCK", m.cfg.SocketPath)
	set("KONG_SESSION_ID", sessionID)
	set("KONG_PROJECT_ROOT", projectRoot)
	return env
}

// Doctor runs self-diagnostics across one or all installed extensions.
func (m *ExtensionManager) Doctor(ctx context.Context, targetID string) PluginDoctorOutput {
	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	m.mu.RLock()
	defer m.mu.RUnlock()

	var checks []PluginDoctorCheck
	healthy := true
	add := func(pid, name string, ok bool, detail string) {
		if !ok {
			healthy = false
		}
		checks = append(checks, PluginDoctorCheck{PluginID: pid, Name: name, OK: ok, Detail: detail})
	}

	for id, rec := range m.index.Items {
		if targetID != "" && id != targetID {
			continue
		}
		curDir := m.currentBundleDir(id)
		mf, err := readAndValidateManifest(curDir)
		if err != nil {
			add(id, "manifest", false, err.Error())
			continue
		}
		add(id, "manifest", true, fmt.Sprintf("%s@%s", mf.ID, mf.Version))

		if _, needsNode := mf.Compatibility.RuntimeRequirements["node"]; needsNode {
			if nodeOK {
				add(id, "node_runtime", true, fmt.Sprintf("%s (v%s)", nodeBin, nodeVer))
			} else {
				add(id, "node_runtime", false, "Node.js >= 20 not found")
			}
		}

		if rec.Enabled {
			for _, cliSpec := range mf.CLI {
				shimPath := filepath.Join(m.cfg.StateDir, "bin", cliSpec.Name)
				raw, sErr := os.ReadFile(shimPath)
				ok := sErr == nil && strings.Contains(string(raw), extShimMarkerPrefix+id)
				detail := shimPath
				if !ok {
					detail = "missing or unmanaged shim at " + shimPath
				}
				add(id, "cli_shim:"+cliSpec.Name, ok, detail)
			}
			rtDir := m.pluginRuntimeSocketDir(id)
			if st, stErr := os.Lstat(rtDir); stErr == nil {
				permOK := st.IsDir() && st.Mode().Perm()&0077 == 0
				add(id, "runtime_socket_dir", permOK, fmt.Sprintf("%s (%04o)", rtDir, st.Mode().Perm()))
			}
		}
	}
	return PluginDoctorOutput{Healthy: healthy, Checks: checks}
}

// Logs reads bounded recent extension log output.
func (m *ExtensionManager) Logs(id string, maxBytes int) (PluginLogsOutput, error) {
	id = strings.TrimSpace(id)
	if maxBytes <= 0 || maxBytes > 256<<10 {
		maxBytes = 64 << 10
	}
	logPath := m.extensionLogPath(id)
	raw, err := os.ReadFile(logPath)
	if errors.Is(err, os.ErrNotExist) {
		return PluginLogsOutput{ID: id, Content: ""}, nil
	}
	if err != nil {
		return PluginLogsOutput{}, err
	}
	if len(raw) > maxBytes {
		raw = raw[len(raw)-maxBytes:]
	}
	return PluginLogsOutput{ID: id, Content: string(raw)}, nil
}

func (m *ExtensionManager) extensionLogPath(id string) string {
	return filepath.Join(m.pluginDataDir(id), "logs", "extension.log")
}

func (m *ExtensionManager) appendExtensionLog(id, line string) {
	logPath := m.extensionLogPath(id)
	_ = os.MkdirAll(filepath.Dir(logPath), 0700)
	rotateServerLogWithLimits(logPath, maxExtLogFileBytes, maxExtLogFiles, maxExtLogFileBytes*maxExtLogFiles)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), strings.TrimRight(line, "\r\n"))
	_ = f.Close()
}

// IssueViewTicket mints a plugin-scoped view ticket (never sharing kongd's main control cookie).
func (m *ExtensionManager) IssueViewTicket(in PluginIssueViewTicketInput, p Principal) (PluginIssueViewTicketOutput, error) {
	if in.SidebarActionID != "" {
		return PluginIssueViewTicketOutput{}, errors.New("sidebar actions require a registered action ticket")
	}
	id := strings.TrimSpace(in.PluginID)
	release := m.acquirePluginUseRLock(id)
	defer release()
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.index.Items[id]
	if !ok || !rec.Enabled {
		return PluginIssueViewTicketOutput{}, fmt.Errorf("extension %q is not active", id)
	}
	return m.issueViewTicket(id, in, p), nil
}

// issueViewTicket requires m.mu to be held while the active extension is checked and the ticket is stored.
func (m *ExtensionManager) issueViewTicket(id string, in PluginIssueViewTicketInput, p Principal) PluginIssueViewTicketOutput {
	tok := randomHex(24)
	exp := time.Now().Add(extViewTicketTTL)
	projectRoot := strings.TrimSpace(in.ProjectRoot)

	m.ticketMu.Lock()
	now := time.Now()
	for k, v := range m.tickets {
		if !now.Before(v.expiresAt) {
			delete(m.tickets, k)
		}
	}
	m.tickets[tok] = extViewTicketEntry{
		pluginID:      id,
		projectRoot:   projectRoot,
		sidebarAction: in.SidebarActionID != "",
		principal:     p,
		expiresAt:     exp,
	}
	m.ticketMu.Unlock()

	sub := strings.TrimLeft(strings.TrimSpace(in.Subpath), "/")
	hubPrefix := fmt.Sprintf("/ext/%s/hub/", id)
	boardPrefix := fmt.Sprintf("/ext/%s/board/", id)
	target := hubPrefix + sub
	if strings.EqualFold(in.RouteKind, "board") || strings.EqualFold(in.RouteKind, "artboard") {
		target = boardPrefix + sub
	}
	return PluginIssueViewTicketOutput{
		PluginID:    id,
		ProjectRoot: projectRoot,
		Ticket:      tok,
		HubPrefix:   hubPrefix,
		BoardPrefix: boardPrefix,
		TargetPath:  target,
		ExpiresAtMs: exp.UnixMilli(),
	}
}

func (m *ExtensionManager) validateViewTicket(tok, pluginID string) (extViewTicketEntry, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return extViewTicketEntry{}, false
	}
	now := time.Now()
	m.ticketMu.Lock()
	entry, ok := m.tickets[tok]
	m.ticketMu.Unlock()
	if !ok || entry.pluginID != pluginID || !now.Before(entry.expiresAt) {
		return extViewTicketEntry{}, false
	}
	return entry, true
}

func (m *ExtensionManager) revokeViewTicketsForPlugin(pluginID string) {
	m.ticketMu.Lock()
	for k, v := range m.tickets {
		if v.pluginID == pluginID {
			delete(m.tickets, k)
		}
	}
	m.ticketMu.Unlock()
}

func (m *ExtensionManager) clearBootstrappedPlugin(pluginID string) {
	m.bootstrapMu.Lock()
	for _, mset := range m.bootstrapped {
		delete(mset, pluginID)
	}
	m.bootstrapMu.Unlock()
}

func (m *ExtensionManager) notifyChanged(skillsChanged bool) {
	if skillsChanged && m.onSkillsChanged != nil {
		m.onSkillsChanged()
	}
	if m.onChanged != nil {
		m.onChanged()
	}
}

func (m *ExtensionManager) recordTrackedPID(pluginID string, pid int) {
	if pid <= 1 {
		return
	}
	m.mu.Lock()
	if !slices.Contains(m.tracked[pluginID], pid) {
		m.tracked[pluginID] = append(m.tracked[pluginID], pid)
	}
	m.mu.Unlock()
}

// EffectivePluginSetting queries the active setting value for (pluginID, projectID, key).
func (m *ExtensionManager) EffectivePluginSetting(pluginID, projectID, key, fallback string) string {
	if m == nil {
		return fallback
	}
	m.mu.RLock()
	rec, ok := m.index.Items[pluginID]
	m.mu.RUnlock()
	if !ok {
		return fallback
	}
	return rec.EffectiveSetting(projectID, key, fallback)
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// unused import guard for bytes/strconv when extended in ext_bridge.go
var (
	_ = bytes.NewReader
	_ = strconv.Itoa
)
