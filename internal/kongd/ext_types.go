package kongd

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentsvc"
)

// ExtensionSchemaVersion is the current schema version for plugin.json, release-attestation.json,
// and workshop/extensions_index.json.
const ExtensionSchemaVersion = 1

// Extension lifecycle states tracked by ExtensionManager.
const (
	ExtStateNotInstalled      = "not_installed"
	ExtStateDownloading       = "downloading"
	ExtStateVerifying         = "verifying"
	ExtStateStaging           = "staging"
	ExtStateInstalledDisabled = "installed_disabled"
	ExtStateActivating        = "activating"
	ExtStateActive            = "active"
	ExtStateUpgrading         = "upgrading"
	ExtStateDeactivating      = "deactivating"
	ExtStateUninstalling      = "uninstalling"
	ExtStateFailed            = "failed"
)

// Trust tiers for extension bundles.
const (
	ExtTrustOfficial         = "official"
	ExtTrustThirdPartySigned = "third_party_signed"
	ExtTrustLocalDev         = "local_dev"
)

// Canonical capability permissions declared in ExtensionManifest.Permissions.
const (
	ExtPermCLIPath             = "cli.path"
	ExtPermSkillsRegister      = "skills.register"
	ExtPermMCPRegisterTools    = "mcp.register_tools"
	ExtPermHookBootstrap       = "hooks.session_bootstrap"
	ExtPermHookBeforeTurnStart = "hooks.before_turn_start"
	ExtPermHookObserveSteps    = "hooks.observe_steps"
	ExtPermHookTurnSettled     = "hooks.turn_settled"
	ExtPermSessionReviewWake   = "session.review_and_wake"
	ExtPermServiceLocalHTTP    = "service.local_http"
	ExtPermNetworkNPMRegistry  = "network.npm_registry"
	ExtPermNetworkOutbound     = "network.outbound"
	ExtPermChatBeforeSend      = "kong.chat.before_send"
	ExtPermChatItemOverlay     = "kong.chat.item_overlay"
	ExtPermFSProjectDotDirPfx  = "fs.project_dotdir:"
)

// ReservedCLICommandNames lists core host, shell, VCS, and engine executables that an extension
// may never shadow in <StateDir>/bin/.
var ReservedCLICommandNames = []string{
	"kong", "kong-host", "git", "sh", "bash", "zsh", "fish", "ssh", "scp", "sftp",
	"claude", "codex", "agy", "antigravity", "opencode", "pi", "grok", "kimi", "cursor",
	"node", "npm", "npx", "pnpm", "yarn", "bun", "python", "python3", "go", "cargo", "rustc",
	"sudo", "su", "launchctl", "codesign", "rm", "mv", "cp", "ln", "chmod", "chown", "curl",
}

var (
	extIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	extCmdNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)
	dotDirNamePattern = regexp.MustCompile(`^\.[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$`)
)

// IsReservedCLICommand reports whether cmdName collides with a protected host or system binary name.
func IsReservedCLICommand(cmdName string) bool {
	norm := strings.ToLower(strings.TrimSpace(cmdName))
	norm = strings.TrimSuffix(norm, ".cmd")
	norm = strings.TrimSuffix(norm, ".exe")
	if strings.HasPrefix(norm, "__kong_") {
		return true
	}
	return slices.Contains(ReservedCLICommandNames, norm)
}

// IsValidExtensionPermission checks whether perm is a known capability string.
func IsValidExtensionPermission(perm string) bool {
	p := strings.TrimSpace(perm)
	switch p {
	case ExtPermCLIPath,
		ExtPermSkillsRegister,
		ExtPermMCPRegisterTools,
		ExtPermHookBootstrap,
		ExtPermHookBeforeTurnStart,
		ExtPermHookObserveSteps,
		ExtPermHookTurnSettled,
		ExtPermSessionReviewWake,
		ExtPermServiceLocalHTTP,
		ExtPermNetworkNPMRegistry,
		ExtPermNetworkOutbound,
		ExtPermChatBeforeSend,
		ExtPermChatItemOverlay:
		return true
	}
	if strings.HasPrefix(p, ExtPermFSProjectDotDirPfx) {
		dir := strings.TrimPrefix(p, ExtPermFSProjectDotDirPfx)
		return dotDirNamePattern.MatchString(dir)
	}
	return false
}

// ExtensionPublisher identifies the author/distributor of an Extension Bundle.
type ExtensionPublisher struct {
	ID           string `json:"id,omitempty"`
	Name         string `json:"name"`
	UpstreamName string `json:"upstream_name,omitempty"`
	TrustTier    string `json:"trust_tier"` // "official" | "third_party_signed" | "local_dev"
	Homepage     string `json:"homepage,omitempty"`
	License      string `json:"license,omitempty"`
}

// ExtensionCompatibility declares host version, OS/arch, and external runtime requirements.
type ExtensionCompatibility struct {
	MinKongVersion      string            `json:"min_kong_version,omitempty"`
	MinAPIRevision      int               `json:"min_api_revision,omitempty"`
	OS                  []string          `json:"os,omitempty"`
	Arch                []string          `json:"arch,omitempty"`
	RuntimeRequirements map[string]string `json:"runtime_requirements,omitempty"` // e.g. {"node": ">=20.0.0"}
}

// ExtensionDependency declares a version constraint on another WorkshopItem / plugin.
type ExtensionDependency struct {
	Item    string `json:"item"`
	Version string `json:"version,omitempty"`
}

// ExtensionCLISpec declares a CLI command exposed via a managed shim in <StateDir>/bin/.
type ExtensionCLISpec struct {
	Name        string   `json:"name"`
	Aliases     []string `json:"aliases,omitempty"`
	Path        string   `json:"path"`
	Description string   `json:"description,omitempty"`
}

// ExtensionSkillProfile defines a selectable subset of skills exposed to engines.
type ExtensionSkillProfile struct {
	Label           string   `json:"label"`
	Include         []string `json:"include"`
	InjectBootstrap bool     `json:"inject_bootstrap,omitempty"`
}

// ExtensionSkillsSpec configures skill projection and optional session bootstrap injection.
type ExtensionSkillsSpec struct {
	Root           string                           `json:"root"`
	BootstrapSkill string                           `json:"bootstrap_skill,omitempty"`
	ToolMapping    string                           `json:"tool_mapping,omitempty"`
	Profiles       map[string]ExtensionSkillProfile `json:"profiles,omitempty"`
	DefaultProfile string                           `json:"default_profile,omitempty"`
}

// ExtensionMCPSpec reserves optional dynamic MCP tool registration on ctrlmcp.
type ExtensionMCPSpec struct {
	Enabled  bool     `json:"enabled"`
	Endpoint string   `json:"endpoint,omitempty"`
	Tools    []string `json:"tools,omitempty"`
}

// ExtensionServiceSpec configures an optional local HTTP/WebSocket service or external state-file server.
type ExtensionServiceSpec struct {
	Mode             string            `json:"mode,omitempty"` // "managed_unix" | "external_state_file"
	Entry            string            `json:"entry,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Protocol         string            `json:"protocol,omitempty"`
	Activation       string            `json:"activation,omitempty"` // "on_demand"
	IdleTimeoutSec   int               `json:"idle_timeout_sec,omitempty"`
	HealthPath       string            `json:"health_path,omitempty"`
	ProxyPrefix      string            `json:"proxy_prefix,omitempty"`
	ProxyRoutes      map[string]string `json:"proxy_routes,omitempty"` // e.g. {"hub": "/ext/ryugi/hub/", "artboard": "/ext/ryugi/board/"}
	ProjectStateFile string            `json:"project_state_file,omitempty"`
	StopCommand      []string          `json:"stop_command,omitempty"`
	MaxMemoryMB      int               `json:"max_memory_mb,omitempty"`
}

// ExtensionGitignoreSpec configures automatic gitignore creation inside a plugin's project dot-directory.
type ExtensionGitignoreSpec struct {
	Dir   string   `json:"dir"`
	Rules []string `json:"rules"`
}

// ExtensionHookSub declares one lifecycle hook subscription and its cold/warm wake gate.
type ExtensionHookSub struct {
	Event           string   `json:"event"` // "session_bootstrap" | "before_turn_start" | "on_step_observed" | "on_approval_request" | "on_turn_settled"
	Endpoint        string   `json:"endpoint,omitempty"`
	Command         []string `json:"command,omitempty"`
	Mode            string   `json:"mode,omitempty"`         // "sync" | "async"
	WakeService     string   `json:"wake_service,omitempty"` // "never" | "when_marker_present" | "always"
	TimeoutMs       int      `json:"timeout_ms,omitempty"`
	CoalesceMs      int      `json:"coalesce_ms,omitempty"`
	MaxContextBytes int      `json:"max_context_bytes,omitempty"`
	OnError         string   `json:"on_error,omitempty"` // "fail_open" | "ignore"
}

// ExtensionHooksSpec configures lifecycle hook dispatch for an extension bundle.
type ExtensionHooksSpec struct {
	Driver              string                  `json:"driver,omitempty"` // "service_http" | "stdio_command" | "ryugi_native_bridge"
	Transport           string                  `json:"transport,omitempty"`
	ProjectActiveMarker string                  `json:"project_active_marker,omitempty"`
	ProjectGitignore    *ExtensionGitignoreSpec `json:"project_gitignore,omitempty"`
	Subscriptions       []ExtensionHookSub      `json:"subscriptions,omitempty"`
}

// ExtensionMonitorSpec declares an event monitor that delivers review/comment events to Kong sessions.
type ExtensionMonitorSpec struct {
	ID          string   `json:"id"`
	Driver      string   `json:"driver,omitempty"` // "service_push" | "ryugi_cmd_comment_watch" | "command"
	Transport   string   `json:"transport,omitempty"`
	Entry       []string `json:"entry,omitempty"`
	Activation  string   `json:"activation,omitempty"`
	Description string   `json:"description,omitempty"`
}

// ExtensionSettingField describes one user-configurable plugin setting (optionally project-overridable).
type ExtensionSettingField struct {
	Key                string   `json:"key"`
	Label              string   `json:"label,omitempty"`
	Type               string   `json:"type"` // "enum" | "bool" | "string"
	Options            []string `json:"options,omitempty"`
	Default            string   `json:"default"`
	ProjectOverridable bool     `json:"project_overridable,omitempty"`
}

// ExtensionSidebarAction opens a page served by the extension in a standalone window.
type ExtensionSidebarAction struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Icon      string `json:"icon,omitempty"`
	RouteKind string `json:"route_kind"` // "hub" | "board"
	Subpath   string `json:"subpath,omitempty"`
}

// ExtensionUISpec configures client preview surfaces, timeline cards, sidebar actions, and settings.
type ExtensionUISpec struct {
	DefaultSurface         string                   `json:"default_surface,omitempty"`
	HomePath               string                   `json:"home_path,omitempty"`
	SandboxUntrustedFrames bool                     `json:"sandbox_untrusted_frames,omitempty"`
	TimelineCardTypes      []string                 `json:"timeline_card_types,omitempty"`
	SettingsSchema         []ExtensionSettingField  `json:"settings_schema,omitempty"`
	SidebarActions         []ExtensionSidebarAction `json:"sidebar_actions,omitempty"`
}

// ExtensionManifest represents a parsed and validated plugin.json (schema_version: 1),
// aligned with Creative Workshop's WorkshopItem model.
type ExtensionManifest struct {
	SchemaVersion   int                    `json:"schema_version"`
	Mechanism       string                 `json:"mechanism"` // "plugin"
	Surfaces        []string               `json:"surfaces,omitempty"`
	Runtime         string                 `json:"runtime"` // "bundle"
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	Description     string                 `json:"description,omitempty"`
	Version         string                 `json:"version"`
	UpstreamVersion string                 `json:"upstream_version,omitempty"`
	Publisher       ExtensionPublisher     `json:"publisher"`
	Compatibility   ExtensionCompatibility `json:"compatibility,omitempty"`
	Dependencies    []ExtensionDependency  `json:"dependencies,omitempty"`
	CLI             []ExtensionCLISpec     `json:"cli,omitempty"`
	Skills          *ExtensionSkillsSpec   `json:"skills,omitempty"`
	MCP             *ExtensionMCPSpec      `json:"mcp,omitempty"`
	Service         *ExtensionServiceSpec  `json:"service,omitempty"`
	Hooks           *ExtensionHooksSpec    `json:"hooks,omitempty"`
	Monitors        []ExtensionMonitorSpec `json:"monitors,omitempty"`
	UI              *ExtensionUISpec       `json:"ui,omitempty"`
	Permissions     []string               `json:"permissions,omitempty"`
}

// Validate enforces structural, naming, path-escape, and capability rules on ExtensionManifest.
func (m ExtensionManifest) Validate() error {
	if m.SchemaVersion != ExtensionSchemaVersion {
		return fmt.Errorf("unsupported plugin.json schema_version %d (expected %d)", m.SchemaVersion, ExtensionSchemaVersion)
	}
	if m.Mechanism != "" && m.Mechanism != "plugin" {
		return fmt.Errorf("invalid mechanism %q (expected \"plugin\")", m.Mechanism)
	}
	if m.Runtime != "bundle" && m.Runtime != "builtin" {
		return fmt.Errorf("invalid runtime %q (expected \"bundle\" or \"builtin\")", m.Runtime)
	}
	id := strings.TrimSpace(m.ID)
	if !extIDPattern.MatchString(id) || strings.Contains(id, "..") {
		return fmt.Errorf("invalid plugin id %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("plugin name is required")
	}
	if _, err := parseLooseSemverTuple(m.Version); err != nil {
		return fmt.Errorf("invalid plugin version %q: %w", m.Version, err)
	}

	seenCmds := make(map[string]bool)
	for _, c := range m.CLI {
		for _, cand := range append([]string{c.Name}, c.Aliases...) {
			cand = strings.TrimSpace(cand)
			if cand == "" {
				continue
			}
			if !extCmdNamePattern.MatchString(cand) {
				return fmt.Errorf("invalid CLI command name %q", cand)
			}
			if IsReservedCLICommand(cand) {
				return fmt.Errorf("CLI command %q is reserved by Kong or the host OS", cand)
			}
			low := strings.ToLower(cand)
			if seenCmds[low] {
				return fmt.Errorf("duplicate CLI command %q in manifest", cand)
			}
			seenCmds[low] = true
		}
		if !isSafeRelativeBundlePath(c.Path) {
			return fmt.Errorf("unsafe CLI path %q", c.Path)
		}
	}
	if m.Skills != nil {
		if m.Skills.Root != "" && !isSafeRelativeBundlePath(m.Skills.Root) {
			return fmt.Errorf("unsafe skills.root %q", m.Skills.Root)
		}
		if m.Skills.BootstrapSkill != "" && !isSafeRelativeBundlePath(m.Skills.BootstrapSkill) {
			return fmt.Errorf("unsafe skills.bootstrap_skill %q", m.Skills.BootstrapSkill)
		}
		if m.Skills.ToolMapping != "" && !isSafeRelativeBundlePath(m.Skills.ToolMapping) {
			return fmt.Errorf("unsafe skills.tool_mapping %q", m.Skills.ToolMapping)
		}
	}
	if m.Hooks != nil && m.Hooks.ProjectGitignore != nil {
		if !dotDirNamePattern.MatchString(m.Hooks.ProjectGitignore.Dir) {
			return fmt.Errorf("unsafe project_gitignore.dir %q", m.Hooks.ProjectGitignore.Dir)
		}
	}
	if m.UI != nil {
		seen := make(map[string]bool, len(m.UI.SidebarActions))
		for _, action := range m.UI.SidebarActions {
			if !extCmdNamePattern.MatchString(action.ID) || seen[action.ID] {
				return fmt.Errorf("invalid or duplicate sidebar action ID %q", action.ID)
			}
			seen[action.ID] = true
			if strings.TrimSpace(action.Label) == "" {
				return fmt.Errorf("sidebar action %q requires a label", action.ID)
			}
			if action.RouteKind != "hub" && action.RouteKind != "board" {
				return fmt.Errorf("sidebar action %q has invalid route kind %q", action.ID, action.RouteKind)
			}
			if !isSafeSidebarActionPath(action.Subpath) {
				return fmt.Errorf("sidebar action %q has unsafe subpath %q", action.ID, action.Subpath)
			}
		}
	}
	for _, perm := range m.Permissions {
		if !IsValidExtensionPermission(perm) {
			return fmt.Errorf("unknown or unsafe permission %q", perm)
		}
	}
	return nil
}

func isSafeSidebarActionPath(subpath string) bool {
	if subpath == "" {
		return true
	}
	for _, part := range strings.Split(strings.TrimSuffix(subpath, "/"), "/") {
		if !sidebarPathSegmentPattern.MatchString(part) || part == "." || part == ".." {
			return false
		}
	}
	return true
}

var sidebarPathSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

// DefaultSettingsMap extracts default values declared in UI.SettingsSchema.
func (m ExtensionManifest) DefaultSettingsMap() map[string]string {
	out := make(map[string]string)
	if m.UI == nil {
		return out
	}
	for _, f := range m.UI.SettingsSchema {
		if strings.TrimSpace(f.Key) != "" && f.Default != "" {
			out[f.Key] = f.Default
		}
	}
	return out
}

func isSafeRelativeBundlePath(rel string) bool {
	s := strings.TrimSpace(rel)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || strings.Contains(s, ":") {
		return false
	}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == "." || part == ".." || part == "" {
			return false
		}
	}
	return true
}

// ReleaseAttestation is the signed supply-chain envelope binding plugin identity, version, target,
// SHA-256 digest, archive size, and publication time to prevent rollback and mix-and-match attacks.
type ReleaseAttestation struct {
	SchemaVersion  int    `json:"schema_version"`
	KeyID          string `json:"key_id"`
	PluginID       string `json:"plugin_id"`
	Version        string `json:"version"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	ArchiveName    string `json:"archive_name"`
	ArchiveSHA256  string `json:"archive_sha256"`
	ArchiveSize    int64  `json:"archive_size"`
	MinKongVersion string `json:"min_kong_version,omitempty"`
	PublishedAt    string `json:"published_at"`
	Signature      string `json:"signature"`
}

type canonicalAttestationPayload struct {
	SchemaVersion  int    `json:"schema_version"`
	KeyID          string `json:"key_id"`
	PluginID       string `json:"plugin_id"`
	Version        string `json:"version"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	ArchiveName    string `json:"archive_name"`
	ArchiveSHA256  string `json:"archive_sha256"`
	ArchiveSize    int64  `json:"archive_size"`
	MinKongVersion string `json:"min_kong_version,omitempty"`
	PublishedAt    string `json:"published_at"`
}

// CanonicalSigningBytes returns deterministic domain-separated bytes signed by KeyID.
func (a ReleaseAttestation) CanonicalSigningBytes() ([]byte, error) {
	payload := canonicalAttestationPayload{
		SchemaVersion:  a.SchemaVersion,
		KeyID:          strings.TrimSpace(a.KeyID),
		PluginID:       strings.TrimSpace(a.PluginID),
		Version:        strings.TrimSpace(a.Version),
		OS:             strings.TrimSpace(a.OS),
		Arch:           strings.TrimSpace(a.Arch),
		ArchiveName:    strings.TrimSpace(a.ArchiveName),
		ArchiveSHA256:  strings.ToLower(strings.TrimSpace(a.ArchiveSHA256)),
		ArchiveSize:    a.ArchiveSize,
		MinKongVersion: strings.TrimSpace(a.MinKongVersion),
		PublishedAt:    strings.TrimSpace(a.PublishedAt),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return append([]byte("kong-extension-attestation-v1\x00"), raw...), nil
}

// SignAttestation signs a ReleaseAttestation with an Ed25519 private key and returns base64url signature.
func SignAttestation(a *ReleaseAttestation, priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return errors.New("invalid ed25519 private key length")
	}
	msg, err := a.CanonicalSigningBytes()
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, msg)
	a.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return nil
}

// ExtensionTrustPolicy configures the multi-key Ed25519 keyring and minimum safe versions.
type ExtensionTrustPolicy struct {
	TrustedKeys     map[string]ed25519.PublicKey // key_id -> 32-byte Ed25519 public key
	MinSafeVersions map[string]string            // plugin_id -> minimum allowed version (revocation floor)
}

// DefaultExtensionTrustPolicy returns Kong's built-in official extension keyring and revocation floors.
func DefaultExtensionTrustPolicy() ExtensionTrustPolicy {
	// Built-in official extension signing root + standby rotation key.
	rootHex := "8f40c5d87e2b9104a3319d5eb712c9f48a0172e6359d40f1bc278a94650e1d3b"
	nextHex := "3a91e74c0528fb16d9e2047cc831a5f092be6410d78c3a25f1049eb8627d31ca"
	keys := make(map[string]ed25519.PublicKey, 2)
	if b, err := hex.DecodeString(rootHex); err == nil && len(b) == ed25519.PublicKeySize {
		keys["kong-ext-root-2026-01"] = ed25519.PublicKey(b)
	}
	if b, err := hex.DecodeString(nextHex); err == nil && len(b) == ed25519.PublicKeySize {
		keys["kong-ext-next-2026-02"] = ed25519.PublicKey(b)
	}
	return ExtensionTrustPolicy{
		TrustedKeys: keys,
		MinSafeVersions: map[string]string{
			"ryugi": "1.100.0",
		},
	}
}

// VerifyReleaseAttestation validates signature, target OS/arch, digest, size, revocation floor,
// and monotonic version progression (unless allowDowngrade is true).
func VerifyReleaseAttestation(
	a ReleaseAttestation,
	policy ExtensionTrustPolicy,
	wantPluginID, wantOS, wantArch, actualSHA256 string,
	actualSize int64,
	currentVersion string,
	allowDowngrade bool,
) error {
	if a.SchemaVersion != ExtensionSchemaVersion {
		return fmt.Errorf("unsupported attestation schema_version %d", a.SchemaVersion)
	}
	pub, ok := policy.TrustedKeys[strings.TrimSpace(a.KeyID)]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("untrusted attestation key_id %q", a.KeyID)
	}
	sigBytes, err := decodeBase64Flexible(a.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return errors.New("malformed attestation signature")
	}
	msg, err := a.CanonicalSigningBytes()
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, msg, sigBytes) {
		return errors.New("attestation signature verification failed")
	}
	if wantPluginID != "" && a.PluginID != wantPluginID {
		return fmt.Errorf("attestation plugin_id %q does not match %q", a.PluginID, wantPluginID)
	}
	if wantOS != "" && a.OS != "any" && a.OS != wantOS {
		return fmt.Errorf("attestation os %q does not match host %q", a.OS, wantOS)
	}
	if wantArch != "" && a.Arch != "any" && a.Arch != wantArch {
		return fmt.Errorf("attestation arch %q does not match host %q", a.Arch, wantArch)
	}
	if actualSize >= 0 && a.ArchiveSize != actualSize {
		return fmt.Errorf("attestation archive_size %d does not match %d", a.ArchiveSize, actualSize)
	}
	if actualSHA256 != "" && !strings.EqualFold(strings.TrimSpace(a.ArchiveSHA256), strings.TrimSpace(actualSHA256)) {
		return errors.New("attestation archive_sha256 mismatch")
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(a.PublishedAt)); err != nil {
		return fmt.Errorf("invalid attestation published_at: %w", err)
	}
	if minSafe := strings.TrimSpace(policy.MinSafeVersions[a.PluginID]); minSafe != "" {
		cmp, err := CompareExtensionVersions(a.Version, minSafe)
		if err != nil {
			return err
		}
		if cmp < 0 {
			return fmt.Errorf("version %s is below minimum safe version %s", a.Version, minSafe)
		}
	}
	if strings.TrimSpace(currentVersion) != "" && !allowDowngrade {
		cmp, err := CompareExtensionVersions(a.Version, currentVersion)
		if err != nil {
			return err
		}
		if cmp < 0 {
			return fmt.Errorf("refusing version downgrade from %s to %s without allow_downgrade", currentVersion, a.Version)
		}
	}
	return nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.StdEncoding.DecodeString(s)
}

type semverTuple struct {
	major int
	minor int
	patch int
	pre   string
}

func parseLooseSemverTuple(raw string) (semverTuple, error) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if s == "" {
		return semverTuple{}, errors.New("empty version")
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	pre := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return semverTuple{}, fmt.Errorf("expected X.Y.Z, got %q", raw)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return semverTuple{}, fmt.Errorf("invalid major in %q", raw)
	}
	minV, err := strconv.Atoi(parts[1])
	if err != nil || minV < 0 {
		return semverTuple{}, fmt.Errorf("invalid minor in %q", raw)
	}
	pat := 0
	if len(parts) == 3 {
		pat, err = strconv.Atoi(parts[2])
		if err != nil || pat < 0 {
			return semverTuple{}, fmt.Errorf("invalid patch in %q", raw)
		}
	}
	return semverTuple{major: maj, minor: minV, patch: pat, pre: pre}, nil
}

// CompareExtensionVersions compares two semantic version strings (supporting -kong.N suffixes).
// Returns -1 if a < b, 0 if equal, +1 if a > b.
func CompareExtensionVersions(a, b string) (int, error) {
	va, err := parseLooseSemverTuple(a)
	if err != nil {
		return 0, err
	}
	vb, err := parseLooseSemverTuple(b)
	if err != nil {
		return 0, err
	}
	if va.major != vb.major {
		if va.major < vb.major {
			return -1, nil
		}
		return 1, nil
	}
	if va.minor != vb.minor {
		if va.minor < vb.minor {
			return -1, nil
		}
		return 1, nil
	}
	if va.patch != vb.patch {
		if va.patch < vb.patch {
			return -1, nil
		}
		return 1, nil
	}
	// Note: "-kong.N" packaging revisions sort AFTER bare upstream "X.Y.Z" or numerically among "-kong.N".
	ak, aIsKong := parseKongPackagingRev(va.pre)
	bk, bIsKong := parseKongPackagingRev(vb.pre)
	if aIsKong && bIsKong {
		if ak < bk {
			return -1, nil
		}
		if ak > bk {
			return 1, nil
		}
		return 0, nil
	}
	if va.pre == vb.pre {
		return 0, nil
	}
	if va.pre == "" && bIsKong {
		return -1, nil
	}
	if aIsKong && vb.pre == "" {
		return 1, nil
	}
	if va.pre == "" {
		return 1, nil
	}
	if vb.pre == "" {
		return -1, nil
	}
	if va.pre < vb.pre {
		return -1, nil
	}
	return 1, nil
}

func parseKongPackagingRev(pre string) (int, bool) {
	if !strings.HasPrefix(pre, "kong.") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(pre, "kong."))
	if err != nil {
		return 0, false
	}
	return n, true
}

// ExtensionProjectOverride stores per-project enablement and setting overrides for an extension.
type ExtensionProjectOverride struct {
	Enabled  *bool             `json:"enabled,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`
}

// ExtensionRecord persists one installed WorkshopItem (mechanism="plugin", runtime="bundle") in workshop/extensions_index.json.
type ExtensionRecord struct {
	ID                       string                              `json:"id"`
	Mechanism                string                              `json:"mechanism"` // "plugin"
	Runtime                  string                              `json:"runtime"`   // "bundle"
	Surfaces                 []string                            `json:"surfaces,omitempty"`
	Name                     string                              `json:"name"`
	Description              string                              `json:"description,omitempty"`
	CurrentVersion           string                              `json:"current_version"`
	UpstreamVersion          string                              `json:"upstream_version,omitempty"`
	RuntimeVersion           string                              `json:"runtime_version,omitempty"`
	InstalledVersions        []string                            `json:"installed_versions,omitempty"`
	Enabled                  bool                                `json:"enabled"`
	State                    string                              `json:"state"`
	Source                   string                              `json:"source"` // "official_catalog" | "release_url" | "local_dev"
	SourceURL                string                              `json:"source_url,omitempty"`
	TrustTier                string                              `json:"trust_tier"`
	Publisher                ExtensionPublisher                  `json:"publisher"`
	GrantedPermissions       []string                            `json:"granted_permissions,omitempty"`
	Settings                 map[string]string                   `json:"settings,omitempty"`
	ProjectOverrides         map[string]ExtensionProjectOverride `json:"project_overrides,omitempty"`
	InstalledAt              time.Time                           `json:"installed_at"`
	UpdatedAt                time.Time                           `json:"updated_at"`
	LastError                string                              `json:"last_error,omitempty"`
}

// EffectiveEnabledForProject evaluates whether the extension is active for projectID.
func (r ExtensionRecord) EffectiveEnabledForProject(projectID string) bool {
	if !r.Enabled || r.State != ExtStateActive {
		return false
	}
	if ov, ok := r.ProjectOverrides[strings.TrimSpace(projectID)]; ok && ov.Enabled != nil {
		return *ov.Enabled
	}
	return true
}

// EffectiveSetting returns the effective value of key for projectID (project override -> user setting -> manifest default).
func (r ExtensionRecord) EffectiveSetting(projectID, key, fallback string) string {
	if ov, ok := r.ProjectOverrides[strings.TrimSpace(projectID)]; ok && ov.Settings != nil {
		if v, exists := ov.Settings[key]; exists && strings.TrimSpace(v) != "" {
			return v
		}
	}
	if r.Settings != nil {
		if v, exists := r.Settings[key]; exists && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return fallback
}

// ExtensionsIndex is the persisted root structure of <StateDir>/workshop/extensions_index.json.
type ExtensionsIndex struct {
	SchemaVersion int                        `json:"schema_version"`
	Items         map[string]ExtensionRecord `json:"items"`
	UpdatedAt     time.Time                  `json:"updated_at"`
}

// OfficialCatalogEntry describes a first-class curated integration available for one-click install.
type OfficialCatalogEntry struct {
	ID                   string                  `json:"id"`
	Runtime              string                  `json:"runtime,omitempty"` // "" / "bundle" | "builtin"
	Name                 string                  `json:"name"`
	Summary              string                  `json:"summary"`
	UpstreamAuthor       string                  `json:"upstream_author"`
	UpstreamHomepage     string                  `json:"upstream_homepage"`
	UpstreamRepo         string                  `json:"upstream_repo"`
	AdapterRepo          string                  `json:"adapter_repo"`
	License              string                  `json:"license"`
	LicenseURL           string                  `json:"license_url"`
	RecommendedVersion   string                  `json:"recommended_version"`
	RuntimeRequirements  map[string]string       `json:"runtime_requirements,omitempty"`
	RequestedPermissions []string                `json:"requested_permissions"`
	SettingsSchema       []ExtensionSettingField `json:"settings_schema,omitempty"`
}

// BuiltInExtensionCatalog returns Kong's built-in official extension integrations directory.
// Keeps Ryugi's original name, attribution to Innei, and full workflow defaults intact.
func BuiltInExtensionCatalog() []OfficialCatalogEntry {
	return []OfficialCatalogEntry{
		{
			ID:               "ryugi",
			Name:             "Ryugi",
			Summary:          "Interactive artifacts (Artboard, Document, Whiteboard, HTML, Slides, Verify, Storyboard) and 10 engineering workflow skills.",
			UpstreamAuthor:   "Innei",
			UpstreamHomepage: "https://ryugi.innei.dev",
			UpstreamRepo:     "https://github.com/Innei/ryugi",
			AdapterRepo:      "https://github.com/kong-app/kong-plugin-ryugi",
			License:          "Ryugi License 1.0 & MIT",
			LicenseURL:       "https://github.com/Innei/ryugi/blob/main/LICENSE",
			RuntimeRequirements: map[string]string{
				"node": ">=20.0.0",
			},
			RequestedPermissions: []string{
				ExtPermCLIPath,
				ExtPermSkillsRegister,
				ExtPermHookBootstrap,
				ExtPermHookBeforeTurnStart,
				ExtPermHookObserveSteps,
				ExtPermHookTurnSettled,
				ExtPermSessionReviewWake,
				ExtPermServiceLocalHTTP,
				ExtPermFSProjectDotDirPfx + ".ryugi",
				ExtPermNetworkNPMRegistry,
			},
			SettingsSchema: []ExtensionSettingField{
				{
					Key:                "skills_profile",
					Label:              "Workflow Mode",
					Type:               "enum",
					Options:            []string{"full_workflow", "artifacts_only"},
					Default:            "full_workflow",
					ProjectOverridable: true,
				},
				{
					Key:                "open_mode",
					Label:              "Artifact Display",
					Type:               "enum",
					Options:            []string{"timeline_card_only", "right_panel", "external_browser"},
					Default:            "timeline_card_only",
					ProjectOverridable: true,
				},
				{
					Key:                "delivery_mode_when_busy",
					Label:              "When Session Is Busy",
					Type:               "enum",
					Options:            []string{"queue", "steer"},
					Default:            "queue",
					ProjectOverridable: false,
				},
			},
		},
		{
			ID:               "translation",
			Runtime:          "builtin",
			Name:             "Phrase Translate",
			Summary:          "Bidirectional session chat translation (auto-translate prompts and assistant replies without polluting agent history, with optional English expression learning).",
			UpstreamAuthor:   "Kong (inspired by kilingzhang/phrase)",
			UpstreamHomepage: "https://github.com/kilingzhang/phrase",
			UpstreamRepo:     "https://github.com/kilingzhang/phrase",
			License:          "MIT",
			RequestedPermissions: []string{
				ExtPermChatBeforeSend,
				ExtPermChatItemOverlay,
				ExtPermNetworkOutbound,
			},
		},
	}
}

// ExtensionStatusInfo combines persisted record, manifest metadata, and live process status for UI/CLI.
type ExtensionStatusInfo struct {
	Record         ExtensionRecord         `json:"record"`
	Manifest       *ExtensionManifest      `json:"manifest,omitempty"`
	ServiceRunning bool                    `json:"service_running,omitempty"`
	ActiveWatchers int                     `json:"active_watchers,omitempty"`
	RuntimeVersion string                  `json:"runtime_version,omitempty"`
	UpdateState    string                  `json:"update_state,omitempty"`
	UpdateError    string                  `json:"update_error,omitempty"`
	NodeAvailable  bool                    `json:"node_available,omitempty"`
	NodeVersion    string                  `json:"node_version,omitempty"`
	SettingsSchema []ExtensionSettingField `json:"settings_schema,omitempty"`
}

// --- Plugin / Extension Control RPC Models ---

type PluginCatalogOutput struct {
	Extensions []ExtensionStatusInfo  `json:"extensions"`
	Catalog    []OfficialCatalogEntry `json:"catalog"`
	Plugins    []PluginInfo           `json:"plugins,omitempty"`
}

type ryugiRelease struct {
	Version    string
	TarballURL string
	HookURL    string
	HookSHA256 string
}

type ryugiRuntimeRelease struct {
	Version    string
	Integrity  string
	TarballURL string
}

type PluginCheckUpdateInput struct {
	ID    string `json:"id"`
	Force bool   `json:"force,omitempty"`
}

type PluginInstallInput struct {
	ID               string   `json:"id,omitempty"`
	Source           string   `json:"source,omitempty"` // catalog ID, release URL, archive path, or local dir
	Version          string   `json:"version,omitempty"`
	AllowLocal       bool     `json:"allow_local,omitempty"`
	AllowDowngrade   bool     `json:"allow_downgrade,omitempty"`
	GrantPermissions []string `json:"grant_permissions,omitempty"`
	AutoGrant        bool     `json:"auto_grant,omitempty"`
	SkipPrewarm      bool     `json:"skip_prewarm,omitempty"`

	automatic     bool
	ryugiManual   bool
	ryugiForce    bool
	ryugiRelease  *ryugiRelease
	ryugiRuntime  *ryugiRuntimeRelease
	ryugiPrevious *ExtensionRecord
}

type PluginInstallOutput struct {
	Extension ExtensionStatusInfo `json:"extension"`
	Prewarmed bool                `json:"prewarmed,omitempty"`
}

type PluginUninstallInput struct {
	ID    string `json:"id"`
	Purge bool   `json:"purge,omitempty"`
}

type PluginUninstallOutput struct {
	ID                string `json:"id"`
	Removed           bool   `json:"removed"`
	PurgedData        bool   `json:"purged_data,omitempty"`
	StoppedProcesses  int    `json:"stopped_processes,omitempty"`
	ProjectDotDirNote string `json:"project_dotdir_note,omitempty"`
}

type PluginSetEnabledInput struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

type PluginConfigureInput struct {
	ID              string                    `json:"id"`
	Settings        map[string]string         `json:"settings,omitempty"`
	ProjectID       string                    `json:"project_id,omitempty"`
	ProjectOverride *ExtensionProjectOverride `json:"project_override,omitempty"`
	ClearProject    bool                      `json:"clear_project,omitempty"`
}

type PluginDoctorInput struct {
	ID string `json:"id,omitempty"`
}

type PluginDoctorCheck struct {
	PluginID string `json:"plugin_id"`
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail,omitempty"`
}

type PluginDoctorOutput struct {
	Healthy bool                `json:"healthy"`
	Checks  []PluginDoctorCheck `json:"checks"`
}

type PluginLogsInput struct {
	ID       string `json:"id"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type PluginLogsOutput struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type PluginIssueViewTicketInput struct {
	PluginID        string `json:"plugin_id"`
	ProjectRoot     string `json:"project_root,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	RouteKind       string `json:"route_kind,omitempty"` // "hub" | "board"
	Subpath         string `json:"subpath,omitempty"`
	SidebarActionID string `json:"sidebar_action_id,omitempty"`
}

type PluginIssueViewTicketOutput struct {
	PluginID    string `json:"plugin_id"`
	ProjectRoot string `json:"project_root,omitempty"`
	Ticket      string `json:"ticket"`
	HubPrefix   string `json:"hub_prefix"`
	BoardPrefix string `json:"board_prefix,omitempty"`
	TargetPath  string `json:"target_path"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}

// PluginDeliverEventRPCInput wraps agentsvc.DeliverExtensionEventInput with plugin identification.
type PluginDeliverEventRPCInput struct {
	PluginID string                              `json:"plugin_id"`
	Event    agentsvc.DeliverExtensionEventInput `json:"event"`
}
