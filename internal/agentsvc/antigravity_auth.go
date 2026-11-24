//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	antigravityAuthConfigFile  = "antigravity_auth_config.json"
	antigravityModelsCacheFile = "antigravity_models_cache.json"
	antigravityLoginTimeout    = 5 * time.Minute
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
	AuthMethod    string        `json:"auth_method"`
	ServerVersion string        `json:"server_version,omitempty"`
	Models        []ModelOption `json:"models"`
	SlashCommands []string      `json:"slash_commands,omitempty"`
	UpdatedAt     int64         `json:"updated_at"`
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

func (s *Service) antigravityProfileRootDir() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "providers", "antigravity", "default")
}

func (s *Service) antigravityRuntimeTempRootDir() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	// Keep beside providers/antigravity, matching T3 Code resolveAntigravityInstanceDirectories.
	return filepath.Join(filepath.Clean(s.stateDir), "antigravity-tmp", "default")
}

func (s *Service) antigravityACPDataDir() string {
	root := s.antigravityProfileRootDir()
	if root == "" {
		return ""
	}
	return filepath.Join(root, "antigravity-acp")
}

func (s *Service) antigravityAuthConfigPath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), antigravityAuthConfigFile)
}

func (s *Service) antigravityModelsCachePath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), antigravityModelsCacheFile)
}

func (s *Service) initAntigravityRuntimeManager() {
	s.agyRuntimeMu.Lock()
	s.agyAuth = persistedAntigravityAuth{Method: AntigravityAuthOAuthPersonal}
	s.agyAuthState = AntigravityAuthState{Phase: AntigravityAuthPhaseIdle}
	if authPath := s.antigravityAuthConfigPath(); authPath != "" {
		if raw, err := os.ReadFile(authPath); err == nil {
			var loaded persistedAntigravityAuth
			if json.Unmarshal(raw, &loaded) == nil {
				loaded.Method = NormalizeAntigravityAuthMethod(loaded.Method)
				s.agyAuth = loaded
			}
		}
	}
	if acct := s.computeAntigravityAccountLocked(); acct.SignedIn {
		if cachePath := s.antigravityModelsCachePath(); cachePath != "" {
			if raw, err := os.ReadFile(cachePath); err == nil {
				var cached persistedAntigravityModelsCache
				if json.Unmarshal(raw, &cached) == nil {
					if len(cached.Models) > 0 {
						s.agyCachedModels = cached.Models
					}
					if len(cached.SlashCommands) > 0 {
						s.agySlashCommands = cached.SlashCommands
					}
				}
			}
		}
	}
	s.agyRuntimeMu.Unlock()
}

// clearAntigravityAccountMetadataLocked mirrors T3 Code AntigravityProvider.clearAccountMetadata:
// drops cached models, slash commands, and signed-in state on sign-out or auth-required.
func (s *Service) clearAntigravityAccountMetadataLocked() string {
	s.agyAuthSignedInMem = false
	if s.agyAuth.SignedIn || s.agyAuth.AccountLabel != "" {
		s.agyAuth.SignedIn = false
		s.agyAuth.AccountLabel = ""
		_ = s.saveAntigravityAuthLocked()
	}
	s.agyCachedModels = nil
	s.agySlashCommands = nil
	return s.antigravityModelsCachePath()
}

func (s *Service) saveAntigravityAuthLocked() error {
	p := s.antigravityAuthConfigPath()
	if p == "" {
		return nil
	}
	s.agyAuth.Method = NormalizeAntigravityAuthMethod(s.agyAuth.Method)
	raw, err := json.MarshalIndent(s.agyAuth, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicSecretFile(p, raw)
}

func (s *Service) saveAntigravityModelsCacheLocked(serverVer string) {
	p := s.antigravityModelsCachePath()
	if p == "" || len(s.agyCachedModels) == 0 {
		return
	}
	rec := persistedAntigravityModelsCache{
		AuthMethod:    NormalizeAntigravityAuthMethod(s.agyAuth.Method),
		ServerVersion: serverVer,
		Models:        cloneModelOptions(s.agyCachedModels),
		SlashCommands: append([]string(nil), s.agySlashCommands...),
		UpdatedAt:     time.Now().UnixMilli(),
	}
	if raw, err := json.MarshalIndent(rec, "", "  "); err == nil {
		_ = writeAtomicSecretFile(p, raw)
	}
}

func writeAtomicSecretFile(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".kong-secret-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0600); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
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
	label := firstNonEmptyString(doc.Email, doc.AccountEmail)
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

func (s *Service) prepareAntigravitySpawnSpec(exePath string, baseEnv []string, auth persistedAntigravityAuth, cwd string, skipPermissions bool) (AntigravitySpawnSpec, func(), error) {
	profileDir := s.antigravityProfileRootDir()
	ownsProfileTmp := false
	if profileDir == "" {
		tmpBase, err := os.MkdirTemp("", "kong-agy-profile-*")
		if err != nil {
			return AntigravitySpawnSpec{}, nil, err
		}
		profileDir = tmpBase
		ownsProfileTmp = true
	}
	acpDir := filepath.Join(profileDir, "antigravity-acp")
	tempRoot := s.antigravityRuntimeTempRootDir()
	if tempRoot == "" {
		tempRoot = filepath.Join(acpDir, "tmp")
	}

	retireAntigravityTempLeftovers(tempRoot)
	for _, d := range []string{profileDir, acpDir, filepath.Join(acpDir, "conversations"), tempRoot} {
		if err := os.MkdirAll(d, 0700); err != nil {
			if ownsProfileTmp {
				_ = os.RemoveAll(profileDir)
			}
			return AntigravitySpawnSpec{}, nil, err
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
		return AntigravitySpawnSpec{}, nil, err
	}
	cleanupTmp := func() {
		_ = os.RemoveAll(runTmpDir)
		if ownsProfileTmp {
			_ = os.RemoveAll(profileDir)
		}
	}

	method := NormalizeAntigravityAuthMethod(auth.Method)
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
		_ = writeAtomicSecretFile(filepath.Join(acpDir, "settings.json"), append(settingsBytes, '\n'))
	}

	// Private GEMINI_HOME isolates credentials/hooks/MCP; link global skills from ~/.gemini matching T3 Code AntigravitySkills.ts.
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.purePATHOnly {
		userGemini := filepath.Join(homeDir, ".gemini")
		reconcileAntigravitySkillLink(
			filepath.Join(userGemini, "config", "skills"),
			filepath.Join(profileDir, "config", "skills"),
		)
		reconcileAntigravitySkillLink(
			filepath.Join(userGemini, "antigravity-cli", "skills"),
			filepath.Join(profileDir, "antigravity-cli", "skills"),
		)
	}

	browserScript, err := writeAntigravityBrowserCaptureScript(runTmpDir)
	if err != nil {
		cleanupTmp()
		return AntigravitySpawnSpec{}, nil, err
	}

	env := buildIsolatedAntigravityEnv(baseEnv, profileDir, runTmpDir, "")
	env = replaceOrSetEnv(env, "BROWSER", browserScript)
	// Match T3 Code antigravityEnvironment: put GCP project/location only in settings.json;
	// never inject GOOGLE_CLOUD_PROJECT, GOOGLE_CLOUD_LOCATION, or AGY_ACP_CCPA_PROJECT into env.
	switch method {
	case AntigravityAuthGeminiAPIKey:
		if key := strings.TrimSpace(auth.APIKey); key != "" {
			env = replaceOrSetEnv(env, "GEMINI_API_KEY", key)
		}
	case AntigravityAuthAgentPlatform:
		if key := strings.TrimSpace(auth.APIKey); key != "" {
			env = replaceOrSetEnv(env, "GOOGLE_API_KEY", key)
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
	return AntigravitySpawnSpec{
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
	switch NormalizeAntigravityAuthMethod(auth.Method) {
	case AntigravityAuthOAuthPersonal:
		return ""
	case AntigravityAuthOAuthBusiness:
		if strings.TrimSpace(auth.GCPProject) != "" && strings.TrimSpace(auth.GCPLocation) != "" {
			return ""
		}
		return "Gemini Enterprise needs a GCP project and location in Antigravity settings."
	case AntigravityAuthGeminiAPIKey:
		if strings.TrimSpace(auth.APIKey) != "" {
			return ""
		}
		return "Enter a Gemini API key in Antigravity settings."
	case AntigravityAuthAgentPlatform:
		if strings.TrimSpace(auth.APIKey) != "" ||
			(strings.TrimSpace(auth.GCPProject) != "" && strings.TrimSpace(auth.GCPLocation) != "") {
			return ""
		}
		return "Agent Platform needs an API key, or a GCP project and location, in Antigravity settings."
	default:
		return ""
	}
}

func (s *Service) computeAntigravityAccountLocked() AccountStatus {
	method := NormalizeAntigravityAuthMethod(s.agyAuth.Method)
	switch method {
	case AntigravityAuthGeminiAPIKey:
		hasKey := strings.TrimSpace(s.agyAuth.APIKey) != ""
		label := ""
		if hasKey {
			label = "Gemini API Key"
		}
		return AccountStatus{
			SignedIn:           hasKey,
			AuthMode:           method,
			AccountLabel:       label,
			RequiresOpenaiAuth: !hasKey,
		}
	case AntigravityAuthAgentPlatform:
		hasKey := strings.TrimSpace(s.agyAuth.APIKey) != ""
		hasGCP := strings.TrimSpace(s.agyAuth.GCPProject) != "" && strings.TrimSpace(s.agyAuth.GCPLocation) != ""
		ready := hasKey || hasGCP
		label := s.agyAuth.GCPProject
		if label == "" && hasKey {
			label = "Google Cloud API Key"
		}
		return AccountStatus{
			SignedIn:           ready,
			AuthMode:           method,
			AccountLabel:       label,
			RequiresOpenaiAuth: !ready,
		}
	default:
		if method == AntigravityAuthOAuthBusiness &&
			(strings.TrimSpace(s.agyAuth.GCPProject) == "" || strings.TrimSpace(s.agyAuth.GCPLocation) == "") {
			return AccountStatus{
				SignedIn:           false,
				AuthMode:           method,
				RequiresOpenaiAuth: true,
			}
		}
		acpDir := s.antigravityACPDataDir()
		tokenLabel := ""
		hasOwnTokenFile := false
		if acpDir != "" && !s.agyAuth.ExplicitLoggedOut {
			// Match T3 Code strictly: read only Kong's own profile acp_token.json; never copy external tokens.
			tokenPath := filepath.Join(acpDir, "acp_token.json")
			hasOwnTokenFile, tokenLabel = hasValidAntigravityTokenFile(tokenPath)
		}
		// Native Go `agy` CLI (1.5.12+) stores OAuth credentials in OS keyring instead of acp_token.json,
		// so also honor confirmed sign-in state recorded after `authenticate` succeeded.
		if !s.agyAuth.ExplicitLoggedOut && (hasOwnTokenFile || s.agyAuth.SignedIn || s.agyAuthSignedInMem) {
			label := firstNonEmptyString(tokenLabel, s.agyAuth.AccountLabel)
			if label == "" {
				if method == AntigravityAuthOAuthBusiness {
					label = firstNonEmptyString(s.agyAuth.GCPProject, "Gemini Enterprise")
				} else {
					label = "Google Account"
				}
			}
			return AccountStatus{
				SignedIn:           true,
				AuthMode:           method,
				AccountLabel:       label,
				RequiresOpenaiAuth: false,
			}
		}
		return AccountStatus{
			SignedIn:           false,
			AuthMode:           method,
			RequiresOpenaiAuth: true,
		}
	}
}

// AntigravityStatus returns a zero-idle-subprocess snapshot of Antigravity binary, auth, and model state.
func (s *Service) AntigravityStatus(ctx context.Context) AntigravityStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	binState := s.AntigravityBinaryStatus(ctx)

	s.agyRuntimeMu.Lock()
	installed := binState.Installed || s.agyConnFactory != nil
	binPath := binState.ExecutablePath
	serverVer := binState.InstalledVersion
	activeClient := s.agyClient
	if activeClient == nil {
		activeClient = s.agyRestrictedClient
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
	acct := s.computeAntigravityAccountLocked()
	authCfg := AntigravityAuthConfig{
		Method:      NormalizeAntigravityAuthMethod(s.agyAuth.Method),
		HasAPIKey:   strings.TrimSpace(s.agyAuth.APIKey) != "",
		GCPProject:  s.agyAuth.GCPProject,
		GCPLocation: s.agyAuth.GCPLocation,
	}
	authState := s.agyAuthState
	if authState.Phase == "" {
		authState.Phase = AntigravityAuthPhaseIdle
	}
	// Match T3 Code AntigravityProvider: never expose hardcoded or cached models/commands when not installed or signed out.
	var models []ModelOption
	var slash []string
	if installed && acct.SignedIn {
		models = cloneModelOptions(s.agyCachedModels)
		slash = append([]string(nil), s.agySlashCommands...)
	}
	errStr := s.agyLastErr
	if errStr == "" && !installed && binState.ErrorDetail != "" {
		errStr = binState.ErrorDetail
	}
	s.agyRuntimeMu.Unlock()

	return AntigravityStatus{
		Running:       running,
		Installed:     installed,
		BinaryPath:    binPath,
		ServerVersion: serverVer,
		Error:         errStr,
		AuthConfig:    authCfg,
		AuthState:     authState,
		Account:       acct,
		Models:        models,
		SlashCommands: slash,
	}
}

func (s *Service) maybeBroadcastAntigravityStatus(ctx context.Context) AntigravityStatus {
	st := s.AntigravityStatus(ctx)
	if s.onAgyStatusChanged == nil {
		return st
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return st
	}
	encoded := string(raw)
	s.agyRuntimeMu.Lock()
	unchanged := encoded == s.agyLastStatusBroadcast
	if !unchanged {
		s.agyLastStatusBroadcast = encoded
	}
	s.agyRuntimeMu.Unlock()
	if !unchanged {
		s.onAgyStatusChanged(st)
	}
	return st
}

// ConfigureAntigravityAuth updates the authentication method, API key, or GCP project/location for Antigravity.
func (s *Service) ConfigureAntigravityAuth(ctx context.Context, cfg AntigravityAuthConfig) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextMethod := NormalizeAntigravityAuthMethod(cfg.Method)

	s.agyRuntimeMu.Lock()
	prev := s.agyAuth
	s.agyAuth.Method = nextMethod
	if cfg.ClearAPIKey {
		s.agyAuth.APIKey = ""
	} else if trimmedKey := strings.TrimSpace(cfg.APIKey); trimmedKey != "" {
		s.agyAuth.APIKey = trimmedKey
	}
	s.agyAuth.GCPProject = strings.TrimSpace(cfg.GCPProject)
	s.agyAuth.GCPLocation = strings.TrimSpace(cfg.GCPLocation)
	if prev.Method != nextMethod {
		s.agyAuth.SignedIn = false
		s.agyAuthSignedInMem = false
		s.agyAuth.AccountLabel = ""
		s.agyAuthState = AntigravityAuthState{Phase: AntigravityAuthPhaseIdle}
	}
	if nextMethod == AntigravityAuthGeminiAPIKey || nextMethod == AntigravityAuthAgentPlatform {
		if strings.TrimSpace(s.agyAuth.APIKey) != "" {
			s.agyAuth.ExplicitLoggedOut = false
		}
	}
	changed := prev != s.agyAuth
	if changed {
		s.agyLastErr = ""
	}
	saveErr := s.saveAntigravityAuthLocked()
	s.agyRuntimeMu.Unlock()
	if saveErr != nil {
		return s.AntigravityStatus(ctx), saveErr
	}
	if changed {
		s.recycleAntigravityClient()
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

// StartAntigravityLogin begins an interactive Antigravity sign-in flow and captures the OAuth URL.
func (s *Service) StartAntigravityLogin(ctx context.Context) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.cancelActiveAntigravityLoginFlow(false)

	var (
		exePath string
		baseEnv []string
		release func()
		err     error
	)
	if s.agyConnFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			return s.AntigravityStatus(ctx), err
		}
	}

	s.agyRuntimeMu.Lock()
	authCfg := s.agyAuth
	method := NormalizeAntigravityAuthMethod(authCfg.Method)
	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		s.agyRuntimeMu.Unlock()
		release()
		return s.AntigravityStatus(ctx), errors.New(issue)
	}
	flowID := newID("agyauth")
	expiresAt := time.Now().Add(antigravityLoginTimeout).UnixMilli()
	loginCtx, loginCancel := context.WithTimeout(context.Background(), antigravityLoginTimeout)
	flow := &activeAntigravityLoginFlow{
		flowID:    flowID,
		expiresAt: expiresAt,
		cancel:    loginCancel,
		done:      make(chan struct{}),
	}
	s.agyLoginFlow = flow
	s.agyAuthState = AntigravityAuthState{
		Phase:     AntigravityAuthPhaseStarting,
		FlowID:    flowID,
		ExpiresAt: expiresAt,
	}
	s.agyLastErr = ""
	s.agyRuntimeMu.Unlock()

	// Stop existing session runtime before starting sign-in, matching T3 Code AntigravityAuth.runSignIn.
	s.recycleAntigravityClient()

	urlReadyCh := make(chan struct{}, 1)

	go func() {
		defer close(flow.done)
		defer loginCancel()

		setupCwd, cwdErr := os.MkdirTemp("", "kong-agy-setup-*")
		if cwdErr != nil {
			release()
			s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, cwdErr.Error())
			return
		}
		defer os.RemoveAll(setupCwd)

		spec, cleanupTmp, prepErr := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg, setupCwd, false)
		if prepErr != nil {
			release()
			s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, prepErr.Error())
			return
		}
		captureFile, shimErr := installAntigravityLoginBrowserShim(&spec)
		if shimErr != nil {
			release()
			if cleanupTmp != nil {
				cleanupTmp()
			}
			s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, shimErr.Error())
			return
		}
		releaseAll := func() {
			release()
			if cleanupTmp != nil {
				cleanupTmp()
			}
		}

		binVer := s.AntigravityBinaryStatus(loginCtx).InstalledVersion
		client, startErr := startAntigravityACPClient(loginCtx, agyACPClientOptions{
			Spec:            spec,
			ClientVersion:   s.version,
			RuntimeVersion:  binVer,
			ClientFileReads: false,
			ReleaseLease:    releaseAll,
			ConnFactory:     s.agyConnFactory,
			OnAuthURL: func(authURL, redirectURI, state string) {
				s.agyRuntimeMu.Lock()
				if s.agyLoginFlow == flow {
					flow.authURL = authURL
					flow.redirectURI = redirectURI
					flow.oauthState = state
					s.agyAuthState = AntigravityAuthState{
						Phase:            AntigravityAuthPhaseWaiting,
						FlowID:           flow.flowID,
						AuthorizationURL: authURL,
						ExpiresAt:        flow.expiresAt,
					}
				}
				s.agyRuntimeMu.Unlock()
				select {
				case urlReadyCh <- struct{}{}:
				default:
				}
				s.maybeBroadcastAntigravityStatus(context.Background())
			},
			OnSessionUpdate: s.handleAntigravitySessionUpdate,
		})
		if startErr != nil {
			s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, startErr.Error())
			return
		}

		watchCtx, watchCancel := context.WithCancel(loginCtx)
		defer watchCancel()
		if captureFile != "" {
			go func() {
				ticker := time.NewTicker(50 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-watchCtx.Done():
						return
					case <-ticker.C:
						if rawBytes, rErr := os.ReadFile(captureFile); rErr == nil {
							if line := strings.TrimSpace(string(rawBytes)); line != "" {
								client.maybeEmitAuthURL(line)
								return
							}
						}
					}
				}
			}()
		}

		authRes, authErr := client.AuthenticateWithInfo(loginCtx, method)
		watchCancel()
		if authErr != nil {
			_ = client.Close()
			if errors.Is(loginCtx.Err(), context.Canceled) {
				s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseCancelled, "")
			} else {
				s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, authErr.Error())
			}
			return
		}

		s.agyRuntimeMu.Lock()
		if s.agyLoginFlow == flow {
			s.agyAuthState = AntigravityAuthState{
				Phase:  AntigravityAuthPhaseVerifying,
				FlowID: flow.flowID,
			}
		}
		s.agyRuntimeMu.Unlock()
		s.maybeBroadcastAntigravityStatus(context.Background())

		// Discover live models immediately on the authenticated disposable client, then close before deleting temp session files.
		models, slash, probeSessID := s.discoverModelsOnDisposableClient(loginCtx, client, setupCwd)
		runtimeVer := client.runtimeVersion
		_ = client.Close()
		removeAntigravityTempSessionFiles(spec.ACPDir, probeSessID, setupCwd)

		s.agyRuntimeMu.Lock()
		if s.agyLoginFlow == flow {
			s.agyLoginFlow = nil
		}
		s.agyAuth.ExplicitLoggedOut = false
		s.agyAuth.SignedIn = true
		if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agyAuth.AccountLabel) == "" {
			s.agyAuth.AccountLabel = tierName
		}
		s.agyAuthSignedInMem = true
		s.agyLastErr = ""
		if len(models) > 0 {
			s.agyCachedModels = models
		}
		if len(slash) > 0 {
			s.agySlashCommands = slash
		}
		s.agyAuthState = AntigravityAuthState{
			Phase:  AntigravityAuthPhaseSucceeded,
			FlowID: flow.flowID,
		}
		_ = s.saveAntigravityAuthLocked()
		s.saveAntigravityModelsCacheLocked(runtimeVer)
		s.agyRuntimeMu.Unlock()

		s.recycleAntigravityClient()
		s.maybeBroadcastAntigravityStatus(context.Background())
	}()

	// Wait briefly (up to 6s, safely under CLI 8s RPC timeout) so cached keyring/API-key sign-in + model
	// discovery complete in one RPC when fast, while interactive browser OAuth returns immediately on urlReadyCh.
	waitTimer := time.NewTimer(6 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-urlReadyCh:
	case <-flow.done:
	case <-waitTimer.C:
	case <-ctx.Done():
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

func (s *Service) finishAntigravityLoginFlow(flow *activeAntigravityLoginFlow, phase, errMsg string) {
	s.agyRuntimeMu.Lock()
	if s.agyLoginFlow == flow {
		s.agyLoginFlow = nil
		s.agyAuthState = AntigravityAuthState{
			Phase:   phase,
			FlowID:  flow.flowID,
			Message: errMsg,
		}
		if phase == AntigravityAuthPhaseFailed && errMsg != "" {
			s.agyLastErr = errMsg
		}
	}
	s.agyRuntimeMu.Unlock()
	s.maybeBroadcastAntigravityStatus(context.Background())
}

func (s *Service) cancelActiveAntigravityLoginFlow(markCancelled bool) {
	s.agyRuntimeMu.Lock()
	flow := s.agyLoginFlow
	s.agyLoginFlow = nil
	if flow != nil && markCancelled {
		s.agyAuthState = AntigravityAuthState{
			Phase:  AntigravityAuthPhaseCancelled,
			FlowID: flow.flowID,
		}
	}
	s.agyRuntimeMu.Unlock()
	if flow != nil {
		flow.cancel()
		select {
		case <-flow.done:
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

// CancelAntigravityLogin aborts an in-flight interactive Antigravity login flow.
func (s *Service) CancelAntigravityLogin(ctx context.Context) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.cancelActiveAntigravityLoginFlow(true)
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

// SubmitAntigravityAuthCallback validates and forwards a pasted loopback OAuth redirect URL to the active login listener.
func (s *Service) SubmitAntigravityAuthCallback(ctx context.Context, rawCallbackURL string) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agyRuntimeMu.Lock()
	flow := s.agyLoginFlow
	var redir, expectedState, flowID string
	var expiresAt int64
	if flow != nil {
		redir = flow.redirectURI
		expectedState = flow.oauthState
		flowID = flow.flowID
		expiresAt = flow.expiresAt
	}
	s.agyRuntimeMu.Unlock()

	if flow == nil {
		return s.AntigravityStatus(ctx), errors.New("no Antigravity sign-in flow is currently waiting for a callback")
	}
	validatedURL, err := validateAntigravityLoopbackCallbackURL(rawCallbackURL, redir, expectedState)
	if err != nil {
		return s.AntigravityStatus(ctx), err
	}

	s.agyRuntimeMu.Lock()
	if s.agyLoginFlow == flow {
		s.agyAuthState = AntigravityAuthState{
			Phase:            AntigravityAuthPhaseVerifying,
			FlowID:           flowID,
			AuthorizationURL: flow.authURL,
			ExpiresAt:        expiresAt,
		}
	}
	s.agyRuntimeMu.Unlock()
	s.maybeBroadcastAntigravityStatus(ctx)

	if err := performAntigravityLoopbackCallback(ctx, validatedURL); err != nil {
		return s.AntigravityStatus(ctx), err
	}

	waitTimer := time.NewTimer(6 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-flow.done:
	case <-waitTimer.C:
	case <-ctx.Done():
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

// LogoutAntigravity clears stored Antigravity OAuth tokens / API keys and invokes native ACP `logout`.
func (s *Service) LogoutAntigravity(ctx context.Context) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.cancelActiveAntigravityLoginFlow(false)

	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clientsToClose []*agyACPClient
	s.agyRuntimeMu.Lock()
	if s.agyClient != nil {
		clientsToClose = append(clientsToClose, s.agyClient)
		s.agyClient = nil
	}
	if s.agyRestrictedClient != nil {
		clientsToClose = append(clientsToClose, s.agyRestrictedClient)
		s.agyRestrictedClient = nil
	}
	authSnapshot := s.agyAuth
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid := range s.agyDetachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	s.agyAuth.ExplicitLoggedOut = true
	s.agyAuth.SignedIn = false
	s.agyAuth.AccountLabel = ""
	if s.agyAuth.Method == AntigravityAuthGeminiAPIKey || s.agyAuth.Method == AntigravityAuthAgentPlatform {
		s.agyAuth.APIKey = ""
	}
	s.agyCachedModels = nil
	s.agySlashCommands = nil
	s.agyAuthSignedInMem = false
	s.agyAuthState = AntigravityAuthState{Phase: AntigravityAuthPhaseIdle}
	s.agyLastErr = ""
	_ = s.saveAntigravityAuthLocked()
	s.agyRuntimeMu.Unlock()

	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}

	if cachePath := s.antigravityModelsCachePath(); cachePath != "" {
		_ = os.Remove(cachePath)
	}

	if len(clientsToClose) > 0 {
		logoutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = clientsToClose[0].Logout(logoutCtx)
		cancel()
		for _, c := range clientsToClose {
			_ = c.Close()
		}
	} else {
		// Match T3 Code AntigravityAuth.logout: start a short-lived ACP runtime to invoke native `logout`
		// so the runtime clears credentials for the active `auth.type` cleanly.
		s.invokeDisposableAntigravityLogout(ctx, authSnapshot)
	}
	if acpDir := s.antigravityACPDataDir(); acpDir != "" {
		_ = os.Remove(filepath.Join(acpDir, "acp_token.json"))
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

func (s *Service) invokeDisposableAntigravityLogout(ctx context.Context, authCfg persistedAntigravityAuth) {
	var (
		exePath string
		baseEnv []string
		release func()
		err     error
	)
	if s.agyConnFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			return
		}
	}
	tmpCwd, err := os.MkdirTemp("", "kong-agy-logout-*")
	if err != nil {
		release()
		return
	}
	defer os.RemoveAll(tmpCwd)

	spec, cleanupTmp, err := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg, tmpCwd, false)
	if err != nil {
		release()
		return
	}
	releaseAll := func() {
		release()
		if cleanupTmp != nil {
			cleanupTmp()
		}
	}

	logoutCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	client, err := startAntigravityACPClient(logoutCtx, agyACPClientOptions{
		Spec:            spec,
		ClientVersion:   s.version,
		RuntimeVersion:  s.AntigravityBinaryStatus(logoutCtx).InstalledVersion,
		ClientFileReads: false,
		ReleaseLease:    releaseAll,
		ConnFactory:     s.agyConnFactory,
	})
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()

	if client.initRes.AgentCapabilities.Auth == nil || client.initRes.AgentCapabilities.Auth.Logout != nil {
		_ = client.Logout(logoutCtx)
	}
}

// RefreshAntigravityModels queries a disposable Antigravity ACP runtime for available models and thinking levels,
// matching T3 Code AntigravityDriver.refreshModels.
func (s *Service) RefreshAntigravityModels(ctx context.Context) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agyRuntimeMu.Lock()
	authCfg := s.agyAuth
	acct := s.computeAntigravityAccountLocked()
	s.agyRuntimeMu.Unlock()

	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		return s.AntigravityStatus(ctx), errors.New(issue)
	}
	if !acct.SignedIn {
		return s.AntigravityStatus(ctx), errors.New("Sign in to Antigravity in provider settings before refreshing models.")
	}

	var (
		exePath string
		baseEnv []string
		release func()
		err     error
	)
	if s.agyConnFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			return s.AntigravityStatus(ctx), err
		}
	}

	probeCwd, err := os.MkdirTemp("", "kong-agy-models-*")
	if err != nil {
		release()
		return s.AntigravityStatus(ctx), err
	}
	defer os.RemoveAll(probeCwd)

	spec, cleanupTmp, err := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg, probeCwd, false)
	if err != nil {
		release()
		return s.AntigravityStatus(ctx), err
	}
	releaseAll := func() {
		release()
		if cleanupTmp != nil {
			cleanupTmp()
		}
	}

	refreshCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	client, err := startAntigravityACPClient(refreshCtx, agyACPClientOptions{
		Spec:            spec,
		ClientVersion:   s.version,
		RuntimeVersion:  s.AntigravityBinaryStatus(refreshCtx).InstalledVersion,
		ClientFileReads: false,
		ReleaseLease:    releaseAll,
		ConnFactory:     s.agyConnFactory,
		OnSessionUpdate: s.handleAntigravitySessionUpdate,
	})
	if err != nil {
		return s.AntigravityStatus(ctx), err
	}

	authRes, authErr := client.AuthenticateWithInfo(refreshCtx, authCfg.Method)
	if authErr != nil {
		_ = client.Close()
		var cacheToRemove string
		if isAntigravityAuthRequiredError(authErr) {
			s.agyRuntimeMu.Lock()
			cacheToRemove = s.clearAntigravityAccountMetadataLocked()
			s.agyLastErr = authErr.Error()
			s.agyRuntimeMu.Unlock()
		}
		if cacheToRemove != "" {
			_ = os.Remove(cacheToRemove)
		}
		return s.maybeBroadcastAntigravityStatus(ctx), authErr
	}

	models, slash, probeSessID := s.discoverModelsOnDisposableClient(refreshCtx, client, probeCwd)
	runtimeVer := client.runtimeVersion
	// Close the disposable ACP process BEFORE deleting its temporary session SQLite files, matching T3 Code.
	_ = client.Close()
	removeAntigravityTempSessionFiles(spec.ACPDir, probeSessID, probeCwd)

	s.agyRuntimeMu.Lock()
	s.agyAuthSignedInMem = true
	authChanged := false
	if !s.agyAuth.SignedIn || s.agyAuth.ExplicitLoggedOut {
		s.agyAuth.SignedIn = true
		s.agyAuth.ExplicitLoggedOut = false
		authChanged = true
	}
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agyAuth.AccountLabel) == "" {
		s.agyAuth.AccountLabel = tierName
		authChanged = true
	}
	if authChanged {
		_ = s.saveAntigravityAuthLocked()
	}
	if len(models) > 0 {
		s.agyCachedModels = models
		if len(slash) > 0 {
			s.agySlashCommands = slash
		}
		s.saveAntigravityModelsCacheLocked(runtimeVer)
	}
	s.agyRuntimeMu.Unlock()
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

func (s *Service) discoverModelsOnDisposableClient(ctx context.Context, client *agyACPClient, probeCwd string) ([]ModelOption, []string, string) {
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Disposable helper runtimes always pass mcpServers=[] and no systemPrompt.append, matching T3 Code.
	sessRes, err := client.SessionNew(rpcCtx, probeCwd, nil, nil, nil)
	if err != nil || sessRes.SessionID == "" {
		return nil, nil, ""
	}
	sessID := sessRes.SessionID

	models := parseModelsFromConfigOptions(sessRes.ConfigOptions)
	if len(models) == 0 {
		return nil, nil, sessID
	}
	initialModel := currentModelFromConfigOptions(sessRes.ConfigOptions)
	modelOptID := modelOptionIDFromConfigOptions(sessRes.ConfigOptions)
	if modelOptID == "" {
		modelOptID = "model"
	}

	// Match T3 Code AntigravityDriver.publishCatalog:
	// Only probe per-model thinking levels when the initial model exposes a `thought_level` config option,
	// use `session/set_config_option` (`setModel`), and restore `initialModel` at the end.
	if thoughtOptionIDFromConfigOptions(sessRes.ConfigOptions) != "" && initialModel != "" {
		defEff, efforts := parseThoughtEffortsFromConfigOptions(sessRes.ConfigOptions)
		for i := range models {
			if models[i].ID == initialModel {
				models[i].DefaultReasoningEffort = defEff
				models[i].SupportedEfforts = efforts
				continue
			}
			setRes, setErr := client.SessionSetConfigOption(rpcCtx, sessID, modelOptID, models[i].ID)
			if setErr != nil {
				setRes, setErr = client.SessionSetModel(rpcCtx, sessID, models[i].ID)
			}
			if setErr != nil {
				continue
			}
			mDef, mEfforts := parseThoughtEffortsFromConfigOptions(setRes.ConfigOptions)
			models[i].DefaultReasoningEffort = mDef
			models[i].SupportedEfforts = mEfforts
		}
		// Restore initial default model on the session, matching T3 Code `[...models, { value: current }]`.
		_, _ = client.SessionSetConfigOption(rpcCtx, sessID, modelOptID, initialModel)
	}

	for attempt := 0; attempt < 15; attempt++ {
		s.agyRuntimeMu.Lock()
		n := len(s.agySlashCommands)
		s.agyRuntimeMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	s.agyRuntimeMu.Lock()
	slash := append([]string(nil), s.agySlashCommands...)
	s.agyRuntimeMu.Unlock()
	return models, slash, sessID
}

func modelOptionIDFromConfigOptions(opts []agyConfigOption) string {
	for _, o := range opts {
		if (o.ID == "model" || o.Category == "model") && o.Type == "select" {
			return o.ID
		}
	}
	return ""
}

func parseModelsFromConfigOptions(opts []agyConfigOption) []ModelOption {
	var modelOpt *agyConfigOption
	for i := range opts {
		if opts[i].ID == "model" && opts[i].Type == "select" {
			modelOpt = &opts[i]
			break
		}
	}
	if modelOpt == nil {
		return nil
	}
	choices := modelOpt.choices()
	if len(choices) == 0 {
		return nil
	}
	cur := strings.TrimSpace(modelOpt.CurrentValue)
	modalities := []string{"text", "image"}
	out := make([]ModelOption, 0, len(choices))
	defaultAssigned := false
	for _, ch := range choices {
		id := strings.TrimSpace(ch.Value)
		if id == "" {
			continue
		}
		disp := strings.TrimSpace(ch.Name)
		if disp == "" {
			disp = id
		}
		isDef := cur != "" && id == cur && !defaultAssigned
		if isDef {
			defaultAssigned = true
		}
		out = append(out, ModelOption{
			ID:              id,
			Model:           id,
			DisplayName:     disp,
			IsDefault:       isDef,
			InputModalities: append([]string(nil), modalities...),
		})
	}
	if !defaultAssigned && len(out) > 0 {
		out[0].IsDefault = true
	}
	return out
}

func currentModelFromConfigOptions(opts []agyConfigOption) string {
	for _, o := range opts {
		if o.ID == "model" && o.Type == "select" {
			return strings.TrimSpace(o.CurrentValue)
		}
	}
	return ""
}

func parseThoughtEffortsFromConfigOptions(opts []agyConfigOption) (string, []string) {
	for _, o := range opts {
		if (o.Category == "thought_level" || o.ID == "thought_level" || o.ID == "thinking_level") && o.Type == "select" {
			choices := o.choices()
			if len(choices) == 0 {
				return "", nil
			}
			efforts := make([]string, 0, len(choices))
			for _, ch := range choices {
				v := strings.TrimSpace(ch.Value)
				if v != "" && !slices.Contains(efforts, v) {
					efforts = append(efforts, v)
				}
			}
			defEff := strings.TrimSpace(o.CurrentValue)
			if defEff == "" && len(efforts) > 0 {
				defEff = efforts[0]
			}
			return defEff, efforts
		}
	}
	return "", nil
}

func thoughtOptionIDFromConfigOptions(opts []agyConfigOption) string {
	for _, o := range opts {
		if (o.Category == "thought_level" || o.ID == "thought_level" || o.ID == "thinking_level") && o.Type == "select" {
			return o.ID
		}
	}
	return ""
}

func removeAntigravityTempSessionFiles(acpDir, sessionID, expectedCwd string) {
	if acpDir == "" || sessionID == "" || strings.ContainsAny(sessionID, `/\..`) {
		return
	}
	base := filepath.Join(acpDir, "conversations", sessionID)
	metaRaw, err := os.ReadFile(base + ".meta")
	if err != nil {
		return
	}
	var meta struct {
		Cwd string `json:"cwd"`
	}
	if json.Unmarshal(metaRaw, &meta) != nil {
		return
	}
	if expectedCwd != "" && filepath.Clean(meta.Cwd) != filepath.Clean(expectedCwd) {
		return
	}
	for _, suffix := range []string{".db", ".db-wal", ".db-shm", ".db-journal", ".meta"} {
		_ = os.Remove(base + suffix)
	}
	_ = os.RemoveAll(filepath.Join(acpDir, "brain", sessionID))
}

// isAntigravityProfileCleanForHelper mirrors T3 Code isAntigravityTextGenerationAvailable:
// verifies <profileDir>/config/{hooks.json,mcp_config.json} are absent, 0-byte (CLI 1.5.8+),
// or contain an empty hooks/mcpServers object (<= 64 KB) before running non-interactive helper tasks.
func isAntigravityProfileCleanForHelper(profileDir string) bool {
	if strings.TrimSpace(profileDir) == "" {
		return true
	}
	for _, spec := range []struct {
		file string
		key  string
	}{
		{file: "hooks.json", key: "hooks"},
		{file: "mcp_config.json", key: "mcpServers"},
	} {
		p := filepath.Join(profileDir, "config", spec.file)
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return false
		}
		if !info.Mode().IsRegular() || info.Size() > 64_000 {
			return false
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return false
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			continue
		}
		var doc map[string]any
		if json.Unmarshal([]byte(trimmed), &doc) != nil {
			return false
		}
		target := doc
		if nested, exists := doc[spec.key]; exists {
			nestedMap, ok := nested.(map[string]any)
			if !ok {
				return false
			}
			target = nestedMap
		}
		if len(target) > 0 {
			return false
		}
	}
	return true
}
