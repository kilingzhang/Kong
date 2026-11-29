//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	antigravityAuthConfigKey  = "antigravity_auth_config"
	antigravityModelsCacheKey = "antigravity_models_cache"
	antigravityLoginTimeout   = 5 * time.Minute
)

type persistedAntigravityAuth struct {
	Method            string `json:"method"`
	APIKey            string `json:"api_key,omitempty"`
	GCPProject        string `json:"gcp_project,omitempty"`
	GCPLocation       string `json:"gcp_location,omitempty"`
	AccountLabel      string `json:"account_label,omitempty"`
	SignedIn          bool   `json:"signed_in,omitempty"`
	ExplicitLoggedOut bool   `json:"explicit_logged_out,omitempty"`
}

type persistedAntigravityModelsCache struct {
	AuthMethod            string                   `json:"auth_method"`
	ServerVersion         string                   `json:"server_version,omitempty"`
	Models                []agentproto.ModelOption `json:"models"`
	SlashCommands         []string                 `json:"slash_commands,omitempty"`
	SupportedRuntimeModes map[string][]string      `json:"supported_runtime_modes,omitempty"`
	UpdatedAt             int64                    `json:"updated_at"`
}

type activeAntigravityLoginFlow struct {
	flowID      string
	authURL     string
	redirectURI string
	oauthState  string
	expiresAt   int64
	cancel      context.CancelFunc
	done        chan struct{}
}

func (d *Driver) antigravityRuntimeTempRootDir() string {
	if strings.TrimSpace(d.svc.StateDir()) == "" {
		return ""
	}
	// Keep beside providers/antigravity, matching T3 Code resolveAntigravityInstanceDirectories.
	return filepath.Join(filepath.Clean(d.svc.StateDir()), "antigravity-tmp", "default")
}

func (d *Driver) antigravityACPDataDir() string {
	root := d.svc.AntigravityProfileRootDir()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "antigravity-acp")
}

func (d *Driver) initAntigravityRuntimeManager() {
	d.agy.rt.mu.Lock()
	d.agy.auth.persisted = persistedAntigravityAuth{Method: agentproto.AntigravityAuthOAuthPersonal}
	d.agy.auth.state = agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseIdle}
	var loaded persistedAntigravityAuth
	if d.svc.ReadConfigJSON(antigravityAuthConfigKey, &loaded) {
		loaded.Method = agentproto.NormalizeAntigravityAuthMethod(loaded.Method)
		d.agy.auth.persisted = loaded
	}
	if acct := d.computeAntigravityAccountLocked(); acct.SignedIn {
		var cached persistedAntigravityModelsCache
		if d.svc.ReadConfigJSON(antigravityModelsCacheKey, &cached) {
			if len(cached.Models) > 0 {
				d.agy.rt.cachedModels = cached.Models
			}
			if len(cached.SlashCommands) > 0 {
				d.agy.rt.slashCommands = cached.SlashCommands
			}
			if len(cached.SupportedRuntimeModes) > 0 {
				d.agy.rt.supportedRuntimeModes = cached.SupportedRuntimeModes
			}
		}
	}
	d.agy.rt.mu.Unlock()
}

// clearAntigravityAccountMetadataLocked mirrors T3 Code AntigravityProvider.clearAccountMetadata:
// drops cached models, slash commands, and signed-in state on sign-out or auth-required.
func (d *Driver) clearAntigravityAccountMetadataLocked() string {
	d.agy.auth.signedInMem = false
	if d.agy.auth.persisted.SignedIn || d.agy.auth.persisted.AccountLabel != "" {
		d.agy.auth.persisted.SignedIn = false
		d.agy.auth.persisted.AccountLabel = ""
		_ = d.saveAntigravityAuthLocked()
	}
	d.agy.rt.cachedModels = nil
	d.agy.rt.slashCommands = nil
	d.agy.rt.supportedRuntimeModes = nil
	d.svc.DeleteConfigKey(antigravityModelsCacheKey)
	return ""
}

func (d *Driver) saveAntigravityAuthLocked() error {
	d.agy.auth.persisted.Method = agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method)
	return d.svc.WriteConfigJSON(antigravityAuthConfigKey, d.agy.auth.persisted)
}

func (d *Driver) saveAntigravityModelsCacheLocked(serverVer string) {
	if len(d.agy.rt.cachedModels) == 0 && len(d.agy.rt.supportedRuntimeModes) == 0 {
		return
	}
	var modesCopy map[string][]string
	if len(d.agy.rt.supportedRuntimeModes) > 0 {
		modesCopy = make(map[string][]string, len(d.agy.rt.supportedRuntimeModes))
		for k, v := range d.agy.rt.supportedRuntimeModes {
			modesCopy[k] = append([]string(nil), v...)
		}
	}
	rec := persistedAntigravityModelsCache{
		AuthMethod:            agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method),
		ServerVersion:         serverVer,
		Models:                agentproto.CloneModelOptions(d.agy.rt.cachedModels),
		SlashCommands:         append([]string(nil), d.agy.rt.slashCommands...),
		SupportedRuntimeModes: modesCopy,
		UpdatedAt:             time.Now().UnixMilli(),
	}
	_ = d.svc.WriteConfigJSON(antigravityModelsCacheKey, rec)
}

func hasValidAntigravityTokenFile(path string) (bool, string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, ""
	}
	var doc struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		RefreshToken string `json:"refresh_token"`
		Email        string `json:"email"`
		AccountEmail string `json:"account_email"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false, ""
	}
	if strings.TrimSpace(doc.ClientID) == "" ||
		strings.TrimSpace(doc.ClientSecret) == "" ||
		strings.TrimSpace(doc.RefreshToken) == "" {
		return false, ""
	}
	label := agentsvc.FirstNonEmptyString(doc.Email, doc.AccountEmail)
	return true, label
}

func retireAntigravityTempLeftovers(tempRoot string) {
	if tempRoot == "" {
		return
	}
	parent := filepath.Dir(tempRoot)
	prefix := filepath.Base(tempRoot) + ".old-"
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), prefix) {
			victim := filepath.Join(parent, ent.Name())
			go func(dir string) { _ = os.RemoveAll(dir) }(victim)
		}
	}
}

func (d *Driver) prepareAntigravitySpawnSpec(exePath string, baseEnv []string, auth persistedAntigravityAuth, cwd string, skipPermissions bool) (agentproto.AntigravitySpawnSpec, func(), error) {
	profileDir := d.svc.AntigravityProfileRootDir()
	ownsProfileTmp := false
	if profileDir == "" {
		tmpBase, err := os.MkdirTemp("", "kong-agy-profile-*")
		if err != nil {
			return agentproto.AntigravitySpawnSpec{}, nil, err
		}
		profileDir = tmpBase
		ownsProfileTmp = true
	}
	acpDir := filepath.Join(profileDir, "antigravity-acp")
	tempRoot := d.antigravityRuntimeTempRootDir()
	if tempRoot == "" {
		tempRoot = filepath.Join(acpDir, "tmp")
	}

	retireAntigravityTempLeftovers(tempRoot)
	for _, d := range []string{profileDir, acpDir, filepath.Join(acpDir, "conversations"), tempRoot} {
		if err := os.MkdirAll(d, 0700); err != nil {
			if ownsProfileTmp {
				_ = os.RemoveAll(profileDir)
			}
			return agentproto.AntigravitySpawnSpec{}, nil, err
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(d, 0700)
		}
	}

	// One temp directory per process so cleanup never deletes files another running session still reads.
	runTmpDir, err := os.MkdirTemp(tempRoot, "run-")
	if err != nil {
		if ownsProfileTmp {
			_ = os.RemoveAll(profileDir)
		}
		return agentproto.AntigravitySpawnSpec{}, nil, err
	}
	cleanupTmp := func() {
		_ = os.RemoveAll(runTmpDir)
		if ownsProfileTmp {
			_ = os.RemoveAll(profileDir)
		}
	}

	method := agentproto.NormalizeAntigravityAuthMethod(auth.Method)
	// Match T3 Code antigravityProfileSettings: write only `auth.type` and optional `gcp.{project,location}`.
	type profileAuthBlock struct {
		Type string `json:"type"`
	}
	type profileGCPBlock struct {
		Project  string `json:"project,omitempty"`
		Location string `json:"location,omitempty"`
	}
	type profileSettingsDoc struct {
		Auth profileAuthBlock `json:"auth"`
		GCP  *profileGCPBlock `json:"gcp,omitempty"`
	}
	settingsDoc := profileSettingsDoc{
		Auth: profileAuthBlock{Type: method},
	}
	if p, loc := strings.TrimSpace(auth.GCPProject), strings.TrimSpace(auth.GCPLocation); p != "" || loc != "" {
		settingsDoc.GCP = &profileGCPBlock{
			Project:  p,
			Location: loc,
		}
	}
	if settingsBytes, mErr := json.Marshal(settingsDoc); mErr == nil {
		_ = agentsvc.WriteAtomicSecretFile(filepath.Join(acpDir, "settings.json"), append(settingsBytes, '\n'))
	}

	// Private GEMINI_HOME isolates credentials/hooks/MCP; link global skills/plugins from ~/.gemini
	// and project universal ~/.agents/skills + active Kong extension skills via config/skills.json.
	homeDir := d.svc.UserHomeDir()
	if homeDir != "" && !d.svc.PurePATHOnly() {
		userGemini := filepath.Join(homeDir, ".gemini")
		reconcileAntigravitySkillLink(
			filepath.Join(userGemini, "config", "skills"),
			filepath.Join(profileDir, "config", "skills"),
		)
		reconcileAntigravitySkillLink(
			filepath.Join(userGemini, "config", "plugins"),
			filepath.Join(profileDir, "config", "plugins"),
		)
		reconcileAntigravitySkillLink(
			filepath.Join(userGemini, "antigravity-cli", "skills"),
			filepath.Join(profileDir, "antigravity-cli", "skills"),
		)
	}
	d.svc.SyncAntigravitySkillConfig(true)

	browserScript, err := writeAntigravityBrowserCaptureScript(runTmpDir)
	if err != nil {
		cleanupTmp()
		return agentproto.AntigravitySpawnSpec{}, nil, err
	}

	env := buildIsolatedAntigravityEnv(baseEnv, profileDir, runTmpDir, "")
	env = agentsvc.ReplaceOrSetEnv(env, "BROWSER", browserScript)
	// Match T3 Code antigravityEnvironment: put GCP project/location only in settings.json;
	// never inject GOOGLE_CLOUD_PROJECT, GOOGLE_CLOUD_LOCATION, or AGY_ACP_CCPA_PROJECT into env.
	switch method {
	case agentproto.AntigravityAuthGeminiAPIKey:
		if key := strings.TrimSpace(auth.APIKey); key != "" {
			env = agentsvc.ReplaceOrSetEnv(env, "GEMINI_API_KEY", key)
		}
	case agentproto.AntigravityAuthAgentPlatform:
		if key := strings.TrimSpace(auth.APIKey); key != "" {
			env = agentsvc.ReplaceOrSetEnv(env, "GOOGLE_API_KEY", key)
		}
	}

	spawnDir := strings.TrimSpace(cwd)
	if spawnDir == "" {
		spawnDir = profileDir
	}

	args := []string{"acp", "--gemini-dir", profileDir, "--app-data-dir", "antigravity-acp"}
	if skipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	return agentproto.AntigravitySpawnSpec{
		ExecutablePath:  exePath,
		Args:            args,
		Dir:             spawnDir,
		ProfileDir:      profileDir,
		ACPDir:          acpDir,
		TmpDir:          runTmpDir,
		Env:             env,
		SkipPermissions: skipPermissions,
	}, cleanupTmp, nil
}

func reconcileAntigravitySkillLink(targetDir, linkPath string) {
	info, err := os.Stat(targetDir)
	if err != nil || !info.IsDir() {
		// Remove dangling symlink so the harness's own mkdir never fails.
		if li, lErr := os.Lstat(linkPath); lErr == nil && li.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(linkPath)
		}
		return
	}
	if li, lErr := os.Lstat(linkPath); lErr == nil {
		if li.Mode()&os.ModeSymlink != 0 {
			if dest, rErr := os.Readlink(linkPath); rErr == nil {
				resolved := dest
				if !filepath.IsAbs(resolved) {
					resolved = filepath.Join(filepath.Dir(linkPath), resolved)
				}
				if filepath.Clean(resolved) == filepath.Clean(targetDir) {
					return
				}
			}
			_ = os.Remove(linkPath)
		} else if li.IsDir() {
			// Empty directory placeholder from a prior launch without the link;os.Remove refuses non-empty dirs.
			if rmErr := os.Remove(linkPath); rmErr != nil {
				return
			}
		} else {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(linkPath), 0700); err != nil {
		return
	}
	_ = os.Symlink(targetDir, linkPath)
}

func antigravityAuthConfigIssue(auth persistedAntigravityAuth) string {
	switch agentproto.NormalizeAntigravityAuthMethod(auth.Method) {
	case agentproto.AntigravityAuthOAuthPersonal:
		return ""
	case agentproto.AntigravityAuthOAuthBusiness:
		if strings.TrimSpace(auth.GCPProject) != "" && strings.TrimSpace(auth.GCPLocation) != "" {
			return ""
		}
		return "Gemini Enterprise needs a GCP project and location in Antigravity settings."
	case agentproto.AntigravityAuthGeminiAPIKey:
		if strings.TrimSpace(auth.APIKey) != "" {
			return ""
		}
		return "Enter a Gemini API key in Antigravity settings."
	case agentproto.AntigravityAuthAgentPlatform:
		if strings.TrimSpace(auth.APIKey) != "" ||
			(strings.TrimSpace(auth.GCPProject) != "" && strings.TrimSpace(auth.GCPLocation) != "") {
			return ""
		}
		return "Agent Platform needs an API key, or a GCP project and location, in Antigravity settings."
	default:
		return ""
	}
}

func (d *Driver) computeAntigravityAccountLocked() agentproto.AccountStatus {
	method := agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method)
	switch method {
	case agentproto.AntigravityAuthGeminiAPIKey:
		hasKey := strings.TrimSpace(d.agy.auth.persisted.APIKey) != ""
		label := ""
		if hasKey {
			label = "Gemini API Key"
		}
		return agentproto.AccountStatus{
			SignedIn:           hasKey,
			AuthMode:           method,
			AccountLabel:       label,
			RequiresOpenaiAuth: !hasKey,
		}
	case agentproto.AntigravityAuthAgentPlatform:
		hasKey := strings.TrimSpace(d.agy.auth.persisted.APIKey) != ""
		hasGCP := strings.TrimSpace(d.agy.auth.persisted.GCPProject) != "" && strings.TrimSpace(d.agy.auth.persisted.GCPLocation) != ""
		ready := hasKey || hasGCP
		label := d.agy.auth.persisted.GCPProject
		if label == "" && hasKey {
			label = "Google Cloud API Key"
		}
		return agentproto.AccountStatus{
			SignedIn:           ready,
			AuthMode:           method,
			AccountLabel:       label,
			RequiresOpenaiAuth: !ready,
		}
	default:
		if method == agentproto.AntigravityAuthOAuthBusiness &&
			(strings.TrimSpace(d.agy.auth.persisted.GCPProject) == "" || strings.TrimSpace(d.agy.auth.persisted.GCPLocation) == "") {
			return agentproto.AccountStatus{
				SignedIn:           false,
				AuthMode:           method,
				RequiresOpenaiAuth: true,
			}
		}
		acpDir := d.antigravityACPDataDir()
		tokenLabel := ""
		hasOwnTokenFile := false
		if acpDir != "" && !d.agy.auth.persisted.ExplicitLoggedOut {
			// Match T3 Code strictly: read only Kong's own profile acp_token.json; never copy external tokens.
			tokenPath := filepath.Join(acpDir, "acp_token.json")
			hasOwnTokenFile, tokenLabel = hasValidAntigravityTokenFile(tokenPath)
		}
		// Native Go `agy` CLI (1.5.12+) stores OAuth credentials in OS keyring instead of acp_token.json,
		// so also honor confirmed sign-in state recorded after `authenticate` succeeded.
		if !d.agy.auth.persisted.ExplicitLoggedOut && (hasOwnTokenFile || d.agy.auth.persisted.SignedIn || d.agy.auth.signedInMem) {
			label := agentsvc.FirstNonEmptyString(tokenLabel, d.agy.auth.persisted.AccountLabel)
			if label == "" {
				if method == agentproto.AntigravityAuthOAuthBusiness {
					label = agentsvc.FirstNonEmptyString(d.agy.auth.persisted.GCPProject, "Gemini Enterprise")
				} else {
					label = "Google Account"
				}
			}
			return agentproto.AccountStatus{
				SignedIn:           true,
				AuthMode:           method,
				AccountLabel:       label,
				RequiresOpenaiAuth: false,
			}
		}
		return agentproto.AccountStatus{
			SignedIn:           false,
			AuthMode:           method,
			RequiresOpenaiAuth: true,
		}
	}
}

// antigravityStatus returns a zero-idle-subprocess snapshot of Antigravity binary, auth, and model state.
func (d *Driver) antigravityStatus(ctx context.Context) agentproto.AntigravityStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	binState := d.binaryStatus(ctx)

	d.agy.rt.mu.Lock()
	installed := binState.Installed || d.agy.rt.connFactory != nil
	binPath := binState.ExecutablePath
	serverVer := binState.InstalledVersion
	activeClient := d.agy.rt.client
	if activeClient == nil {
		activeClient = d.agy.rt.restrictedClient
	}
	running := activeClient != nil
	if activeClient != nil {
		if activeClient.binaryPath != "" {
			binPath = activeClient.binaryPath
		}
		if activeClient.runtimeVersion != "" {
			serverVer = activeClient.runtimeVersion
		}
	}
	acct := d.computeAntigravityAccountLocked()
	authCfg := agentproto.AntigravityAuthConfig{
		Method:      agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method),
		HasAPIKey:   strings.TrimSpace(d.agy.auth.persisted.APIKey) != "",
		GCPProject:  d.agy.auth.persisted.GCPProject,
		GCPLocation: d.agy.auth.persisted.GCPLocation,
	}
	authState := d.agy.auth.state
	if authState.Phase == "" {
		authState.Phase = agentproto.AntigravityAuthPhaseIdle
	}
	// Match T3 Code AntigravityProvider: never expose hardcoded or cached models/commands when not installed or signed out.
	var models []agentproto.ModelOption
	var slash []string
	var supportedModes []string
	if installed && acct.SignedIn {
		models = agentproto.CloneModelOptions(d.agy.rt.cachedModels)
		slash = append([]string(nil), d.agy.rt.slashCommands...)
		supportedModes = append([]string(nil), d.agy.rt.supportedRuntimeModes[authCfg.Method]...)
	}
	errStr := d.agy.auth.lastErr
	if errStr == "" && !installed && binState.ErrorDetail != "" {
		errStr = binState.ErrorDetail
	}
	d.agy.rt.mu.Unlock()

	return agentproto.AntigravityStatus{
		Running:               running,
		Installed:             installed,
		BinaryPath:            binPath,
		ServerVersion:         serverVer,
		Error:                 errStr,
		AuthConfig:            authCfg,
		AuthState:             authState,
		Account:               acct,
		Models:                models,
		SlashCommands:         slash,
		SupportedRuntimeModes: supportedModes,
	}
}

func (d *Driver) antigravitySupportedRuntimeModes() []string {
	d.agy.rt.mu.Lock()
	method := agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method)
	advertised := append([]string(nil), d.agy.rt.supportedRuntimeModes[method]...)
	d.agy.rt.mu.Unlock()
	if len(advertised) > 0 {
		return advertised
	}
	return []string{
		agentproto.RuntimeModeFullAccess,
		agentproto.RuntimeModeWorkspaceWrite,
		agentproto.RuntimeModeReadOnly,
	}
}

func (d *Driver) maybeBroadcastAntigravityStatus(ctx context.Context) agentproto.AntigravityStatus {
	st := d.antigravityStatus(ctx)
	if d.agy.auth.onStatusChanged == nil && d == nil {
		return st
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return st
	}
	encoded := string(raw)
	d.agy.rt.mu.Lock()
	unchanged := encoded == d.agy.auth.lastStatusBroadcast
	if !unchanged {
		d.agy.auth.lastStatusBroadcast = encoded
	}
	d.agy.rt.mu.Unlock()
	if !unchanged {
		if d.agy.auth.onStatusChanged != nil {
			d.agy.auth.onStatusChanged(st)
		} else if d.svc != nil {
			d.svc.NotifyProviderStatusChanged(agentproto.BuildAntigravityProviderStatusSnapshot(st))
		}
	}
	return st
}

// configureAuth updates the authentication method, API key, or GCP project/location for Antigravity.
func (d *Driver) configureAuth(ctx context.Context, cfg agentproto.AntigravityAuthConfig) (agentproto.AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextMethod := agentproto.NormalizeAntigravityAuthMethod(cfg.Method)

	d.agy.rt.mu.Lock()
	prev := d.agy.auth.persisted
	d.agy.auth.persisted.Method = nextMethod
	if cfg.ClearAPIKey {
		d.agy.auth.persisted.APIKey = ""
	} else if trimmedKey := strings.TrimSpace(cfg.APIKey); trimmedKey != "" {
		d.agy.auth.persisted.APIKey = trimmedKey
	}
	d.agy.auth.persisted.GCPProject = strings.TrimSpace(cfg.GCPProject)
	d.agy.auth.persisted.GCPLocation = strings.TrimSpace(cfg.GCPLocation)
	if prev.Method != nextMethod {
		d.agy.auth.persisted.SignedIn = false
		d.agy.auth.signedInMem = false
		d.agy.auth.persisted.AccountLabel = ""
		d.agy.auth.state = agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseIdle}
	}
	if nextMethod == agentproto.AntigravityAuthGeminiAPIKey || nextMethod == agentproto.AntigravityAuthAgentPlatform {
		if strings.TrimSpace(d.agy.auth.persisted.APIKey) != "" {
			d.agy.auth.persisted.ExplicitLoggedOut = false
		}
	}
	changed := prev != d.agy.auth.persisted
	if changed {
		d.agy.auth.lastErr = ""
	}
	saveErr := d.saveAntigravityAuthLocked()
	d.agy.rt.mu.Unlock()
	if saveErr != nil {
		return d.antigravityStatus(ctx), saveErr
	}
	if changed {
		d.recycleAntigravityClient()
	}
	return d.maybeBroadcastAntigravityStatus(ctx), nil
}
