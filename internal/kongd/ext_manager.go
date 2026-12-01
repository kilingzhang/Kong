//go:build !ios && !android

// Active spec: docs/specs/extensions.md
package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/netproxy"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	extShimMarkerPrefix       = "# Written by Kong Extension Manager: plugin="
	extOpenHelperName         = "__kong_ext_open"
	extArtideckHookHelperName = "__kong_artideck_hook"
	maxExtensionArchiveBytes  = 256 << 20 // 256 MiB max download/archive size
	maxExtractedBundleBytes   = 512 << 20 // 512 MiB max extracted bundle size
	maxExtractedBundleFiles   = 12000
	extViewTicketTTL          = 10 * time.Minute
	maxExtLogFileBytes        = 5 << 20
	maxExtLogFiles            = 2
)

type extViewTicketEntry struct {
	pluginID      string
	projectRoot   string
	sidebarAction bool
	principal     kongproto.Principal
	expiresAt     time.Time
}

// ExtensionManagerOptions configures ExtensionManager for a kongd instance.
type ExtensionManagerOptions struct {
	Config          daemonctl.Config
	Logger          *log.Logger
	TrustPolicy     *kongrpc.ExtensionTrustPolicy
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
	cfg                      daemonctl.Config
	logger                   *log.Logger
	trustPolicy              kongrpc.ExtensionTrustPolicy
	httpClient               *http.Client
	mergedPathFn             func() string
	onChanged                func()
	onSkillsChanged          func()
	agent                    *agentsvc.Service
	hasActive                atomic.Bool
	nodeProbe                extLifecycleProbeState
	artideck                 artideckRuntimeState
	mu                       sync.RWMutex
	index                    kongrpc.ExtensionsIndex
	manifests                map[string]*kongrpc.ExtensionManifest
	tracked                  map[string][]int // pluginID -> tracked helper/watcher PIDs
	ticketMu                 sync.Mutex
	tickets                  map[string]extViewTicketEntry
	extensionSocketTransport *http.Transport
	rtHooks                  extRuntimeHooksState
}

type ctxMutex struct {
	mu     sync.Mutex
	locked bool
	waitCh chan struct{}
}

func (m *ctxMutex) LockContext(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for {
		m.mu.Lock()
		if !m.locked {
			m.locked = true
			m.mu.Unlock()
			return nil
		}
		ch := m.waitCh
		if ch == nil {
			ch = make(chan struct{})
			m.waitCh = ch
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

func (m *ctxMutex) Unlock() {
	m.mu.Lock()
	m.locked = false
	if m.waitCh != nil {
		close(m.waitCh)
		m.waitCh = nil
	}
	m.mu.Unlock()
}

type extLifecycleProbeState struct {
	lifecycleMu  ctxMutex
	nodeProbeMu  sync.Mutex
	nodeProbeAt  time.Time
	nodeProbeBin string
	nodeProbeVer string
	nodeProbeOK  bool
}

type extRuntimeHooksState struct {
	bootstrapMu    sync.Mutex
	bootstrapped   map[string]map[string]string // sessionID -> pluginID -> last applied skills_profile
	selectionDedup map[string]map[string]string // sessionID -> pluginID -> last delivered selection_context
	driversMu      sync.RWMutex
	drivers        map[string]ExtensionRuntimeDriver
	httpObserveCl  *http.Client
}

// NewExtensionManager creates an ExtensionManager and reconciles any persisted state on disk.
func NewExtensionManager(opts ExtensionManagerOptions) (*ExtensionManager, error) {
	logger := opts.Logger
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	policy := kongrpc.DefaultExtensionTrustPolicy()
	if opts.TrustPolicy != nil {
		policy = *opts.TrustPolicy
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Transport: netproxy.NewOutboundTransport()}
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
		index: kongrpc.ExtensionsIndex{
			SchemaVersion: kongrpc.ExtensionSchemaVersion,
			Items:         make(map[string]kongrpc.ExtensionRecord),
		},
		manifests: make(map[string]*kongrpc.ExtensionManifest),
		tracked:   make(map[string][]int),
		tickets:   make(map[string]extViewTicketEntry),
		artideck:  artideckRuntimeState{watch: newArtideckWatchHub()},
		rtHooks: extRuntimeHooksState{
			bootstrapped:   make(map[string]map[string]string),
			selectionDedup: make(map[string]map[string]string),
			httpObserveCl:  &http.Client{Timeout: 1200 * time.Millisecond},
		},
	}
	m.extensionSocketTransport = m.newExtensionSocketTransport()
	m.RegisterDriver(newArtideckExtensionDriver(m))
	if err := m.ReconcileOnStartup(); err != nil {
		return nil, err
	}
	return m, nil
}

// acquirePluginUseRLock acquires a shared runtime use lock for plugins that support
// in-place hot upgrades (currently Artideck) and returns an idempotent release func.
func (m *ExtensionManager) acquirePluginUseRLock(pluginID string) func() {
	if m == nil || strings.TrimSpace(pluginID) != "artideck" {
		return func() {}
	}
	m.artideck.useMu.RLock()
	var once sync.Once
	return func() { once.Do(m.artideck.useMu.RUnlock) }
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
		var loaded kongrpc.ExtensionsIndex
		if json.Unmarshal(raw, &loaded) == nil && loaded.Items != nil {
			m.index = loaded
		}
	}
	if m.index.Items == nil {
		m.index.Items = make(map[string]kongrpc.ExtensionRecord)
	}
	m.migrateLegacyRyugiInstallLocked()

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
			rec.State = kongrpc.ExtStateFailed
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
			rec.State = kongrpc.ExtStateActive
			_ = m.materializeExtensionRuntimeLocked(id, rec, mf)
		} else {
			rec.State = kongrpc.ExtStateInstalledDisabled
			m.removePluginShimsLocked(id, &mf)
		}
		m.index.Items[id] = rec
	}
	m.refreshActiveFlagLocked()
	_ = m.rebuildClaudeViewsLocked()
	if err := m.saveIndexLocked(); err != nil {
		return err
	}
	m.refreshArtideckLANLocked()
	return nil
}

// migrateLegacyRyugiInstallLocked moves an existing local "ryugi" plugin record
// and directories to "artideck" in place while preserving user settings and data.
func (m *ExtensionManager) migrateLegacyRyugiInstallLocked() {
	old, hasOld := m.index.Items["ryugi"]
	if !hasOld {
		return
	}
	binDir := filepath.Join(m.cfg.StateDir, "bin")
	oldMarker := extShimMarkerPrefix + "ryugi"
	if entries, err := os.ReadDir(binDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			p := filepath.Join(binDir, ent.Name())
			if raw, rErr := os.ReadFile(p); rErr == nil && strings.Contains(string(raw), oldMarker) {
				_ = os.Remove(p)
			}
		}
	}
	_ = os.Remove(filepath.Join(binDir, "__kong_ryugi_hook"))

	if _, hasNew := m.index.Items["artideck"]; hasNew {
		delete(m.index.Items, "ryugi")
		return
	}

	oldExtDir := filepath.Join(m.cfg.ExtensionsDir(), "ryugi")
	newExtDir := filepath.Join(m.cfg.ExtensionsDir(), "artideck")
	if _, err := os.Stat(oldExtDir); err == nil {
		if _, newErr := os.Stat(newExtDir); errors.Is(newErr, os.ErrNotExist) {
			if err := os.Rename(oldExtDir, newExtDir); err != nil {
				m.logger.Printf("extmgr: failed to migrate extensions/ryugi -> extensions/artideck: %v", err)
				return
			}
		}
	}

	oldDataDir := filepath.Join(m.cfg.ExtensionsDataDir(), "ryugi")
	newDataDir := filepath.Join(m.cfg.ExtensionsDataDir(), "artideck")
	if _, err := os.Stat(oldDataDir); err == nil {
		if _, newErr := os.Stat(newDataDir); errors.Is(newErr, os.ErrNotExist) {
			if err := os.Rename(oldDataDir, newDataDir); err != nil {
				m.logger.Printf("extmgr: failed to migrate extensions-data/ryugi -> extensions-data/artideck: %v", err)
			}
		}
	}

	curDir := m.currentBundleDir("artideck")
	if old.CurrentVersion != "" && fileExists(filepath.Join(m.versionBundleDir("artideck", old.CurrentVersion), "plugin.json")) {
		_ = atomicSymlink(filepath.Join("versions", old.CurrentVersion), curDir)
	}
	upVer := firstNonEmptyExt(old.UpstreamVersion, upstreamArtideckBundleVersion(curDir))
	if upVer != "" && fileExists(filepath.Join(curDir, artideckBootstrapSkill)) && fileExists(filepath.Join(curDir, "LICENSE")) {
		mf := buildArtideckOverlayManifest(upVer)
		if old.CurrentVersion != "" {
			mf.Version = old.CurrentVersion
		}
		if fileExists(filepath.Join(curDir, artideckNativeHookPath)) && mf.Hooks != nil {
			for i := range mf.Hooks.Subscriptions {
				if mf.Hooks.Subscriptions[i].Event == "before_turn_start" {
					mf.Hooks.Subscriptions[i].Command = []string{artideckNativeHookPath, "context"}
				}
			}
		}
		kongDir := filepath.Join(curDir, "kong")
		if err := os.MkdirAll(kongDir, 0755); err == nil {
			_ = atomicWriteFile(filepath.Join(kongDir, "artideck-wrapper.sh"), []byte(RenderArtideckWrapperScript()), 0755)
			_ = atomicWriteFile(filepath.Join(kongDir, "kong-tools.md"), []byte(RenderArtideckKongToolsMD()), 0644)
			_ = os.Remove(filepath.Join(kongDir, "ryugi-wrapper.sh"))
		}
		if mfBytes, err := json.MarshalIndent(mf, "", "  "); err == nil {
			_ = atomicWriteFile(filepath.Join(curDir, "plugin.json"), append(mfBytes, '\n'), 0644)
		}
		old.Description = mf.Description
		old.Publisher = mf.Publisher
	} else if mf, err := readAndValidateManifest(curDir); err == nil {
		mf.ID = "artideck"
		if strings.EqualFold(mf.Name, "Ryugi") || mf.Name == "" {
			mf.Name = "Artideck"
		}
		if mfBytes, err := json.MarshalIndent(mf, "", "  "); err == nil {
			_ = atomicWriteFile(filepath.Join(curDir, "plugin.json"), append(mfBytes, '\n'), 0644)
		}
	}

	old.ID = "artideck"
	old.Name = "Artideck"
	m.index.Items["artideck"] = old
	delete(m.index.Items, "ryugi")
}

// upgradeLegacyArtideckArtifactsProfile aligns previously installed Artideck manifests whose
// artifacts_only profile only included ["artifacts"] with upstream's ["artifacts", "interface-craft"]
// whenever the installed bundle contains skills/interface-craft/SKILL.md.
func upgradeLegacyArtideckArtifactsProfile(bundleDir string, mf *kongrpc.ExtensionManifest) bool {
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
		if rec.Enabled && rec.State == kongrpc.ExtStateActive {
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
	sub := fmt.Sprintf("kong-%s-%d-%s", id, os.Getuid(), shortHash)
	cand := filepath.Join(os.TempDir(), sub)
	if runtime.GOOS == "windows" || len(cand)+len("/artboard.sock") <= 100 {
		return cand
	}
	tmpCand := filepath.Join("/tmp", sub)
	if len(tmpCand)+len("/artboard.sock") <= 100 {
		return tmpCand
	}
	return filepath.Join("/tmp", fmt.Sprintf("ke-%d-%s", os.Getuid(), shortHash))
}

func (m *ExtensionManager) saveIndexLocked() error {
	idxPath := m.cfg.WorkshopExtensionsIndexPath()
	if err := os.MkdirAll(filepath.Dir(idxPath), 0700); err != nil {
		return err
	}
	m.index.SchemaVersion = kongrpc.ExtensionSchemaVersion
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

func readAndValidateManifest(dir string) (kongrpc.ExtensionManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("read plugin.json: %w", err)
	}
	var mf kongrpc.ExtensionManifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return kongrpc.ExtensionManifest{}, fmt.Errorf("decode plugin.json: %w", err)
	}
	if err := mf.Validate(); err != nil {
		return kongrpc.ExtensionManifest{}, err
	}
	return mf, nil
}

const nodeRuntimeProbeCacheTTL = 60 * time.Second

// ProbeNodeRuntime locates Node.js via Kong's merged shell PATH and common macOS toolchains.
// Results are cached for nodeRuntimeProbeCacheTTL so repeated server.bootstrap calls do not
// spawn node --version subprocesses synchronously on every reconnect.
func (m *ExtensionManager) ProbeNodeRuntime(ctx context.Context) (binPath string, version string, ok bool) {
	m.nodeProbe.nodeProbeMu.Lock()
	if !m.nodeProbe.nodeProbeAt.IsZero() && time.Since(m.nodeProbe.nodeProbeAt) < nodeRuntimeProbeCacheTTL {
		bin, ver, found := m.nodeProbe.nodeProbeBin, m.nodeProbe.nodeProbeVer, m.nodeProbe.nodeProbeOK
		m.nodeProbe.nodeProbeMu.Unlock()
		return bin, ver, found
	}
	m.nodeProbe.nodeProbeMu.Unlock()

	bin, ver, found := m.probeNodeRuntimeUncached(ctx)
	m.nodeProbe.nodeProbeMu.Lock()
	m.nodeProbe.nodeProbeAt = time.Now()
	m.nodeProbe.nodeProbeBin = bin
	m.nodeProbe.nodeProbeVer = ver
	m.nodeProbe.nodeProbeOK = found
	m.nodeProbe.nodeProbeMu.Unlock()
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
		//archlint:allow ARCH-SUBPROC bounded probe across candidate node paths stopping on first match
		cmd := exec.CommandContext(pCtx, cand, "--version")
		daemonctl.HideCmdWindow(cmd)
		out, cErr := cmd.Output()
		cancel()
		if cErr != nil {
			continue
		}
		ver := strings.TrimSpace(string(out))
		if tup, pErr := kongrpc.ParseLooseSemverTuple(ver); pErr == nil && tup.Major >= 20 {
			return cand, strings.TrimPrefix(ver, "v"), true
		}
	}
	return "", "", false
}

// CatalogSnapshot returns installed extensions alongside Kong's official extension catalog.
func (m *ExtensionManager) CatalogSnapshot(ctx context.Context) kongrpc.PluginCatalogOutput {
	nodeBin, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	_ = nodeBin

	m.mu.RLock()
	defer m.mu.RUnlock()

	out := kongrpc.PluginCatalogOutput{
		Extensions: make([]kongrpc.ExtensionStatusInfo, 0, len(m.index.Items)),
		Catalog:    kongrpc.BuiltInExtensionCatalog(),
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
func (m *ExtensionManager) ListAsPluginInfos() []kongproto.PluginInfo {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]kongproto.PluginInfo, 0, len(m.index.Items))
	for id, rec := range m.index.Items {
		en := rec.Enabled
		out = append(out, kongproto.PluginInfo{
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

func (m *ExtensionManager) statusInfoLocked(id string, rec kongrpc.ExtensionRecord, nodeOK bool, nodeVer string) kongrpc.ExtensionStatusInfo {
	var mfCopy *kongrpc.ExtensionManifest
	var schema []kongrpc.ExtensionSettingField
	if mf := m.manifests[id]; mf != nil {
		cp := *mf
		mfCopy = &cp
		if cp.UI != nil {
			schema = slices.Clone(cp.UI.SettingsSchema)
		}
		if actions := extensionSidebarActions(rec, mf); len(actions) > 0 {
			ui := kongrpc.ExtensionUISpec{}
			if cp.UI != nil {
				ui = *cp.UI
			}
			ui.SidebarActions = slices.Clone(actions)
			mfCopy.UI = &ui
		}
	}
	watchers := m.countActiveWatchersLocked(id)
	out := kongrpc.ExtensionStatusInfo{
		Record:         rec,
		Manifest:       mfCopy,
		ServiceRunning: len(m.tracked[id]) > 0,
		ActiveWatchers: watchers,
		NodeAvailable:  nodeOK,
		NodeVersion:    nodeVer,
		SettingsSchema: schema,
	}
	if id == "artideck" {
		out.RuntimeVersion = rec.RuntimeVersion
		out.UpdateState = m.artideck.updateState
		out.UpdatePhase = m.artideck.updatePhase
		out.UpdateTargetVersion = m.artideck.updateTargetVersion
		out.UpdateError = m.artideck.updateError
		if rec.Source == "official_catalog" {
			status := m.artideck.lan.status
			out.ArtideckLAN = &status
		}
	}
	return out
}

func (m *ExtensionManager) countActiveWatchersLocked(id string) int {
	aliveCount := 0
	if id == "artideck" && m.artideck.watch != nil {
		aliveCount += m.artideck.watch.activeCount()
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
func (m *ExtensionManager) Status(ctx context.Context, id string) (kongrpc.ExtensionStatusInfo, error) {
	_, nodeVer, nodeOK := m.ProbeNodeRuntime(ctx)
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.index.Items[strings.TrimSpace(id)]
	if !ok {
		return kongrpc.ExtensionStatusInfo{}, fmt.Errorf("extension %q is not installed", id)
	}
	return m.statusInfoLocked(rec.ID, rec, nodeOK, nodeVer), nil
}
