//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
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
	AutoCompactWindow int64  `json:"auto_compact_window,omitempty"`
	AccountLabel      string `json:"account_label,omitempty"`
	SignedIn          bool   `json:"signed_in,omitempty"`
	ExplicitLoggedOut bool   `json:"explicit_logged_out,omitempty"`
	// RefusedLogin names the token files Google refused, see loginFilesMark.
	RefusedLogin string `json:"refused_login,omitempty"`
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
		loaded.AutoCompactWindow = agentproto.NormalizeAntigravityAutoCompactWindow(loaded.AutoCompactWindow)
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
// When cause says Google refused the saved login, the login counts as expired until its
// files change or the user signs in again.
func (d *Driver) clearAntigravityAccountMetadataLocked(cause error) string {
	d.agy.auth.signedInMem = false
	if isAntigravityLoginRefused(cause) {
		d.agy.auth.persisted.RefusedLogin = antigravityLoginFilesMark(d.antigravityACPDataDir())
		_ = d.saveAntigravityAuthLocked()
	}
	if d.agy.auth.persisted.SignedIn || d.agy.auth.persisted.AccountLabel != "" {
		d.agy.auth.persisted.SignedIn = false
		d.agy.auth.persisted.AccountLabel = ""
		_ = d.saveAntigravityAuthLocked()
	}
	d.agy.rt.cachedModels = nil
	d.agy.rt.slashCommands = nil
	d.agy.rt.supportedRuntimeModes = nil
	d.clearCachedAntigravityQuota()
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

func decodeAntigravityJWTClaimsEmail(idToken string) string {
	parts := strings.Split(strings.TrimSpace(idToken), ".")
	if len(parts) < 2 {
		return ""
	}
	seg := strings.TrimRight(parts[1], "=")
	if seg == "" {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	return kongproto.ValidEmailAddress(claims.Email)
}

func extractAntigravityTokenEmail(raw []byte) string {
	var doc struct {
		Email        string `json:"email"`
		AccountEmail string `json:"account_email"`
		IDTokenEmail string `json:"id_token_email"`
		UserEmail    string `json:"user_email"`
		IDToken      string `json:"id_token"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	for _, cand := range []string{doc.Email, doc.AccountEmail, doc.IDTokenEmail, doc.UserEmail} {
		if email := kongproto.ValidEmailAddress(cand); email != "" {
			return email
		}
	}
	return decodeAntigravityJWTClaimsEmail(doc.IDToken)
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
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false, ""
	}
	if strings.TrimSpace(doc.ClientID) == "" ||
		strings.TrimSpace(doc.ClientSecret) == "" ||
		strings.TrimSpace(doc.RefreshToken) == "" {
		return false, ""
	}
	return true, extractAntigravityTokenEmail(raw)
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
	return d.prepareAntigravitySpawnSpecWithSlot(exePath, baseEnv, auth, cwd, skipPermissions, "antigravity-acp")
}

func (d *Driver) prepareAntigravitySpawnSpecWithSlot(exePath string, baseEnv []string, auth persistedAntigravityAuth, cwd string, skipPermissions bool, appDataDirName string) (agentproto.AntigravitySpawnSpec, func(), error) {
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
	baseACPDir := filepath.Join(profileDir, "antigravity-acp")
	if strings.TrimSpace(appDataDirName) == "" || runtime.GOOS == "windows" {
		appDataDirName = "antigravity-acp"
	}
	acpDir := filepath.Join(profileDir, appDataDirName)
	tempRoot := d.antigravityRuntimeTempRootDir()
	if tempRoot == "" {
		tempRoot = filepath.Join(baseACPDir, "tmp")
	}

	retireAntigravityTempLeftovers(tempRoot)
	for _, dir := range []string{profileDir, baseACPDir, filepath.Join(baseACPDir, "conversations"), filepath.Join(baseACPDir, "brain"), acpDir, tempRoot} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			if ownsProfileTmp {
				_ = os.RemoveAll(profileDir)
			}
			return agentproto.AntigravitySpawnSpec{}, nil, err
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(dir, 0700)
		}
	}

	// One temp directory per process for browser shims (host TMPDIR is left untouched for spawned apps).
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
	// Merge only Kong-owned keys (`auth`, `gcp`) into settings.json so user-managed rules
	// (such as permissions.allow/ask/deny) survive across launches.
	writeAntigravityProfileSettings(filepath.Join(baseACPDir, "settings.json"), method, auth.GCPProject, auth.GCPLocation)

	// Private GEMINI_HOME isolates credentials and hooks; link/sync global skills, plugins,
	// plugin enablement flags, MCP server config, and MCP OAuth tokens from ~/.gemini before
	// copying/linking shared files into restricted app-data slots.
	// Note: UserHomeDir() already returns "" in PurePATHOnly/mock test mode unless KongCLIHomeDir is explicitly set.
	if homeDir := d.svc.UserHomeDir(); homeDir != "" {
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
		reconcileAntigravityUserMCPProfile(userGemini, profileDir, baseACPDir)
	}
	d.svc.SyncAntigravitySkillConfig(true)

	if acpDir != baseACPDir {
		// Isolate jetbox_summaries_store per permission class while sharing auth/MCP token files,
		// conversations/, and brain/ with the canonical antigravity-acp directory.
		reconcileAntigravitySkillLink(filepath.Join(baseACPDir, "conversations"), filepath.Join(acpDir, "conversations"))
		reconcileAntigravitySkillLink(filepath.Join(baseACPDir, "brain"), filepath.Join(acpDir, "brain"))
		for _, name := range []string{"settings.json", "acp_token.json", "antigravity-oauth-token"} {
			linkOrCopyAntigravityAuthFile(filepath.Join(baseACPDir, name), filepath.Join(acpDir, name))
		}
		syncAntigravityMCPOAuthTokens(
			filepath.Join(baseACPDir, "mcp_oauth_tokens.json"),
			filepath.Join(acpDir, "mcp_oauth_tokens.json"),
		)
	}

	browserScript, err := writeAntigravityBrowserCaptureScript(runTmpDir)
	if err != nil {
		cleanupTmp()
		return agentproto.AntigravitySpawnSpec{}, nil, err
	}

	env := buildIsolatedAntigravityEnv(baseEnv, profileDir, "")
	env = agentsvc.ReplaceOrSetEnv(env, "BROWSER", browserScript)
	env = applyAntigravityAutoCompactWindowEnv(env, agentproto.NormalizeAntigravityAutoCompactWindow(auth.AutoCompactWindow))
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

	args := []string{"acp", "--gemini-dir", profileDir, "--app-data-dir", appDataDirName}
	if skipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	return agentproto.AntigravitySpawnSpec{
		ExecutablePath:  exePath,
		Args:            args,
		Dir:             spawnDir,
		ProfileDir:      profileDir,
		ACPDir:          baseACPDir,
		TmpDir:          runTmpDir,
		Env:             env,
		SkipPermissions: skipPermissions,
	}, cleanupTmp, nil
}

func antigravityHelperProfileDir(profileDir string) string {
	clean := filepath.Clean(strings.TrimSpace(profileDir))
	if clean == "" || clean == "." {
		return ""
	}
	return clean + "-helper"
}

func linkOrCopyAntigravityAuthFile(src, dst string) {
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return
	}
	_ = os.Remove(dst)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(src, dst); err == nil {
			return
		}
	}
	copyFileAtomic600(src, dst)
}

// prepareAntigravityHelperSpawnSpec prepares an auth-only `<profile>-helper` profile with an empty
// `config/` directory (no hooks, plugins, or external MCP servers) and an ephemeral
// `--app-data-dir disposable/<slot>` so helper processes (model refresh, quota probes, logout)
// never trigger user hooks/MCP OAuth or scan live sessions' restart summaries.
func (d *Driver) prepareAntigravityHelperSpawnSpec(exePath string, baseEnv []string, auth persistedAntigravityAuth, cwd string) (agentproto.AntigravitySpawnSpec, func(), error) {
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
	realACPDir := filepath.Join(profileDir, "antigravity-acp")
	helperRoot := antigravityHelperProfileDir(profileDir)
	helperConfigDir := filepath.Join(helperRoot, "config")
	disposableBase := filepath.Join(helperRoot, "disposable")

	for _, dir := range []string{profileDir, realACPDir, helperRoot, helperConfigDir, disposableBase} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			if ownsProfileTmp {
				_ = os.RemoveAll(profileDir)
				_ = os.RemoveAll(helperRoot)
			}
			return agentproto.AntigravitySpawnSpec{}, nil, err
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(dir, 0700)
		}
	}

	method := agentproto.NormalizeAntigravityAuthMethod(auth.Method)
	writeAntigravityProfileSettings(filepath.Join(realACPDir, "settings.json"), method, auth.GCPProject, auth.GCPLocation)

	slotDir, err := os.MkdirTemp(disposableBase, "slot-")
	if err != nil {
		if ownsProfileTmp {
			_ = os.RemoveAll(profileDir)
			_ = os.RemoveAll(helperRoot)
		}
		return agentproto.AntigravitySpawnSpec{}, nil, err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(slotDir, 0700)
	}
	if err := os.MkdirAll(filepath.Join(slotDir, "conversations"), 0700); err != nil {
		_ = os.RemoveAll(slotDir)
		if ownsProfileTmp {
			_ = os.RemoveAll(profileDir)
			_ = os.RemoveAll(helperRoot)
		}
		return agentproto.AntigravitySpawnSpec{}, nil, err
	}
	for _, name := range []string{"settings.json", "acp_token.json", "antigravity-oauth-token"} {
		linkOrCopyAntigravityAuthFile(filepath.Join(realACPDir, name), filepath.Join(slotDir, name))
	}

	cleanup := func() {
		_ = os.RemoveAll(slotDir)
		if ownsProfileTmp {
			_ = os.RemoveAll(profileDir)
			_ = os.RemoveAll(helperRoot)
		}
	}

	env := buildIsolatedAntigravityEnv(baseEnv, helperRoot, "")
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
		spawnDir = helperRoot
	}
	appDataRel := filepath.ToSlash(filepath.Join("disposable", filepath.Base(slotDir)))
	args := []string{"acp", "--gemini-dir", helperRoot, "--app-data-dir", appDataRel}
	return agentproto.AntigravitySpawnSpec{
		ExecutablePath: exePath,
		Args:           args,
		Dir:            spawnDir,
		ProfileDir:     helperRoot,
		ACPDir:         slotDir,
		TmpDir:         slotDir,
		Env:            env,
	}, cleanup, nil
}

func writeAntigravityProfileSettings(settingsPath, method, gcpProject, gcpLocation string) {
	doc := make(map[string]any)
	if existing, err := os.ReadFile(settingsPath); err == nil && len(existing) > 0 {
		var parsed map[string]any
		if json.Unmarshal(existing, &parsed) == nil && parsed != nil {
			doc = parsed
		}
	}
	doc["auth"] = map[string]any{"type": method}
	p := strings.TrimSpace(gcpProject)
	loc := strings.TrimSpace(gcpLocation)
	if p != "" || loc != "" {
		gcp := make(map[string]any, 2)
		if p != "" {
			gcp["project"] = p
		}
		if loc != "" {
			gcp["location"] = loc
		}
		doc["gcp"] = gcp
	} else {
		delete(doc, "gcp")
	}
	if settingsBytes, mErr := json.Marshal(doc); mErr == nil {
		_ = agentsvc.WriteAtomicSecretFile(settingsPath, append(settingsBytes, '\n'))
	}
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
		refused := d.agy.auth.persisted.RefusedLogin != "" && !d.agy.auth.persisted.ExplicitLoggedOut &&
			d.agy.auth.persisted.RefusedLogin == antigravityLoginFilesMark(acpDir)
		if acpDir != "" && !d.agy.auth.persisted.ExplicitLoggedOut && !refused {
			// Read only Kong's own profile token files; never copy external tokens.
			tokenPath := filepath.Join(acpDir, "acp_token.json")
			hasOwnTokenFile, tokenLabel = hasValidAntigravityTokenFile(tokenPath)
			oauthPath := filepath.Join(acpDir, "antigravity-oauth-token")
			if st, err := os.Stat(oauthPath); err == nil && !st.IsDir() && st.Size() > 0 {
				hasOwnTokenFile = true
				if tokenLabel == "" && st.Size() <= 256*1024 {
					if raw, rErr := os.ReadFile(oauthPath); rErr == nil {
						tokenLabel = extractAntigravityTokenEmail(raw)
					}
				}
			}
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
			LoginExpired:       refused,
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
	autoCompactWindow := agentproto.NormalizeAntigravityAutoCompactWindow(d.agy.auth.persisted.AutoCompactWindow)
	authCfg := agentproto.AntigravityAuthConfig{
		Method:            agentproto.NormalizeAntigravityAuthMethod(d.agy.auth.persisted.Method),
		HasAPIKey:         strings.TrimSpace(d.agy.auth.persisted.APIKey) != "",
		GCPProject:        d.agy.auth.persisted.GCPProject,
		GCPLocation:       d.agy.auth.persisted.GCPLocation,
		AutoCompactWindow: autoCompactWindow,
	}
	autoCompactPending := antigravityClientBehindWindow(d.agy.rt.client, autoCompactWindow) ||
		antigravityClientBehindWindow(d.agy.rt.restrictedClient, autoCompactWindow)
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
	if errStr == "" && (!installed || binState.Compatibility == "legacy") && binState.ErrorDetail != "" {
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
		AutoCompactPending:    autoCompactPending,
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

// antigravityAuthIdentity returns cfg without the auto-compaction window, so callers can tell a
// credential change from a compaction-only change.
func antigravityAuthIdentity(cfg persistedAntigravityAuth) persistedAntigravityAuth {
	cfg.AutoCompactWindow = 0
	return cfg
}

// configureAuth updates the authentication method, API key, GCP project/location, or conversation
// auto-compaction window for Antigravity.
func (d *Driver) configureAuth(ctx context.Context, cfg agentproto.AntigravityAuthConfig) (agentproto.AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextMethod := agentproto.NormalizeAntigravityAuthMethod(cfg.Method)
	nextWindow := agentproto.NormalizeAntigravityAutoCompactWindow(cfg.AutoCompactWindow)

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
	d.agy.auth.persisted.AutoCompactWindow = nextWindow
	if prev.Method != nextMethod {
		d.agy.auth.persisted.SignedIn = false
		d.agy.auth.persisted.RefusedLogin = ""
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
	authChanged := antigravityAuthIdentity(prev) != antigravityAuthIdentity(d.agy.auth.persisted)
	if changed {
		d.agy.auth.lastErr = ""
	}
	saveErr := d.saveAntigravityAuthLocked()
	d.agy.rt.mu.Unlock()
	if saveErr != nil {
		return d.antigravityStatus(ctx), saveErr
	}
	switch {
	case !changed:
	case authChanged:
		d.recycleAntigravityClient()
	default:
		d.recycleIdleAntigravityClients()
	}
	return d.maybeBroadcastAntigravityStatus(ctx), nil
}
