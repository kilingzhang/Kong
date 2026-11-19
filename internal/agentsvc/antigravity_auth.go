//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func defaultAntigravityModels() []ModelOption {
	textAndImage := []string{"text", "image"}
	return []ModelOption{
		{
			ID:                     "gemini-4-carbon",
			Model:                  "gemini-4-carbon",
			DisplayName:            "Gemini 4 Carbon",
			IsDefault:              true,
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        textAndImage,
		},
		{
			ID:                     "gemini-4-argon",
			Model:                  "gemini-4-argon",
			DisplayName:            "Gemini 4 Argon",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        textAndImage,
		},
		{
			ID:                     "gemini-4-hydrogen",
			Model:                  "gemini-4-hydrogen",
			DisplayName:            "Gemini 4 Hydrogen",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        textAndImage,
		},
		{
			ID:                     "gemini-3.8-flash",
			Model:                  "gemini-3.8-flash",
			DisplayName:            "Gemini 3.8 Flash",
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			InputModalities:        textAndImage,
		},
		{
			ID:              "claude-opus-5-5",
			Model:           "claude-opus-5-5",
			DisplayName:     "Claude Opus 5.5",
			InputModalities: textAndImage,
		},
		{
			ID:              "claude-sonnet-4-6",
			Model:           "claude-sonnet-4-6",
			DisplayName:     "Claude Sonnet 4.6",
			InputModalities: textAndImage,
		},
	}
}

func (s *Service) antigravityProfileRootDir() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "providers", "antigravity", "default")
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
	s.agyRuntimeMu.Unlock()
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

func cloneModelOptions(in []ModelOption) []ModelOption {
	if len(in) == 0 {
		return nil
	}
	out := make([]ModelOption, len(in))
	for i, m := range in {
		mc := m
		if len(m.SupportedEfforts) > 0 {
			mc.SupportedEfforts = append([]string(nil), m.SupportedEfforts...)
		}
		if len(m.InputModalities) > 0 {
			mc.InputModalities = append([]string(nil), m.InputModalities...)
		}
		if m.ServiceTiers != nil {
			mc.ServiceTiers = append([]string{}, m.ServiceTiers...)
		}
		out[i] = mc
	}
	return out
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
		AccessToken  string `json:"access_token"`
		ExpiryDate   int64  `json:"expiry_date"`
		Email        string `json:"email"`
		AccountEmail string `json:"account_email"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false, ""
	}
	hasRefresh := doc.ClientID != "" && doc.ClientSecret != "" && doc.RefreshToken != ""
	hasFreshAccess := doc.AccessToken != "" && doc.ExpiryDate > time.Now().UnixMilli()+60_000
	if !hasRefresh && !hasFreshAccess {
		return false, ""
	}
	label := firstNonEmptyString(doc.Email, doc.AccountEmail)
	return true, label
}

func (s *Service) maybeSeedAntigravityOAuthTokenLocked(acpDir string) {
	if acpDir == "" || s.agyAuth.ExplicitLoggedOut {
		return
	}
	method := NormalizeAntigravityAuthMethod(s.agyAuth.Method)
	if method != AntigravityAuthOAuthPersonal {
		return
	}
	targetToken := filepath.Join(acpDir, "acp_token.json")
	if ok, _ := hasValidAntigravityTokenFile(targetToken); ok {
		return
	}
	if s.purePATHOnly {
		return
	}
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return
	}
	candidates := []string{
		filepath.Join(homeDir, ".gemini", "antigravity-cli", "acp_token.json"),
		filepath.Join(homeDir, ".gemini", "antigravity", "acp_token.json"),
		filepath.Join(homeDir, ".config", "antigravity", "acp_token.json"),
	}
	for _, cand := range candidates {
		ok, label := hasValidAntigravityTokenFile(cand)
		if !ok {
			continue
		}
		raw, err := os.ReadFile(cand)
		if err != nil {
			continue
		}
		if writeAtomicSecretFile(targetToken, raw) == nil {
			if label != "" && s.agyAuth.AccountLabel == "" {
				s.agyAuth.AccountLabel = label
			}
			return
		}
	}
}

func (s *Service) prepareAntigravitySpawnSpec(exePath string, baseEnv []string, auth persistedAntigravityAuth) (AntigravitySpawnSpec, error) {
	profileDir := s.antigravityProfileRootDir()
	if profileDir == "" {
		tmpBase, err := os.MkdirTemp("", "kong-agy-profile-*")
		if err != nil {
			return AntigravitySpawnSpec{}, err
		}
		profileDir = tmpBase
	}
	acpDir := filepath.Join(profileDir, "antigravity-acp")
	tmpDir := filepath.Join(profileDir, "runtime-tmp")

	// Retire previous runtime-tmp directory asynchronously so stale temp locks never block startup.
	if st, err := os.Stat(tmpDir); err == nil && st.IsDir() {
		retired := fmt.Sprintf("%s.old-%d", tmpDir, time.Now().UnixNano())
		if os.Rename(tmpDir, retired) == nil {
			go func(dir string) { _ = os.RemoveAll(dir) }(retired)
		}
	}
	for _, d := range []string{profileDir, acpDir, filepath.Join(acpDir, "conversations"), tmpDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return AntigravitySpawnSpec{}, err
		}
	}

	method := NormalizeAntigravityAuthMethod(auth.Method)
	settings := map[string]any{
		"auth": map[string]any{
			"type": method,
		},
		"autoUpdate": false,
	}
	if method == AntigravityAuthOAuthBusiness || method == AntigravityAuthAgentPlatform {
		gcp := map[string]any{}
		if p := strings.TrimSpace(auth.GCPProject); p != "" {
			gcp["project"] = p
		}
		if loc := strings.TrimSpace(auth.GCPLocation); loc != "" {
			gcp["location"] = loc
		}
		if len(gcp) > 0 {
			settings["gcp"] = gcp
		}
	}
	if settingsBytes, err := json.MarshalIndent(settings, "", "  "); err == nil {
		_ = writeAtomicSecretFile(filepath.Join(acpDir, "settings.json"), settingsBytes)
	}

	// Link global user skills into the isolated GEMINI_HOME profile so ~/.gemini/skills & ~/.gemini/config/skills work seamlessly.
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.purePATHOnly {
		linkSkillDirIfPresent(filepath.Join(homeDir, ".gemini", "skills"), filepath.Join(profileDir, "skills"))
		if err := os.MkdirAll(filepath.Join(profileDir, "config"), 0700); err == nil {
			linkSkillDirIfPresent(filepath.Join(homeDir, ".gemini", "config", "skills"), filepath.Join(profileDir, "config", "skills"))
		}
	}

	browserScript, err := writeAntigravityBrowserCaptureScript(tmpDir)
	if err != nil {
		return AntigravitySpawnSpec{}, err
	}

	env := buildIsolatedAntigravityEnv(baseEnv, profileDir, tmpDir, "")
	env = replaceOrSetEnv(env, "BROWSER", browserScript)
	switch method {
	case AntigravityAuthGeminiAPIKey:
		if key := strings.TrimSpace(auth.APIKey); key != "" {
			env = replaceOrSetEnv(env, "GEMINI_API_KEY", key)
		}
	case AntigravityAuthAgentPlatform:
		if key := strings.TrimSpace(auth.APIKey); key != "" {
			env = replaceOrSetEnv(env, "GOOGLE_API_KEY", key)
		}
		if proj := strings.TrimSpace(auth.GCPProject); proj != "" {
			env = replaceOrSetEnv(env, "GOOGLE_CLOUD_PROJECT", proj)
		}
		if loc := strings.TrimSpace(auth.GCPLocation); loc != "" {
			env = replaceOrSetEnv(env, "GOOGLE_CLOUD_LOCATION", loc)
		}
	case AntigravityAuthOAuthBusiness:
		if proj := strings.TrimSpace(auth.GCPProject); proj != "" {
			env = replaceOrSetEnv(env, "GOOGLE_CLOUD_PROJECT", proj)
			env = replaceOrSetEnv(env, "AGY_ACP_CCPA_PROJECT", proj)
		}
	}

	args := []string{"acp", "--gemini-dir", profileDir, "--app-data-dir", "antigravity-acp"}
	return AntigravitySpawnSpec{
		ExecutablePath: exePath,
		Args:           args,
		Dir:            profileDir,
		ProfileDir:     profileDir,
		ACPDir:         acpDir,
		TmpDir:         tmpDir,
		Env:            env,
	}, nil
}

func linkSkillDirIfPresent(srcDir, dstLink string) {
	info, err := os.Stat(srcDir)
	if err != nil || !info.IsDir() {
		return
	}
	if _, err := os.Lstat(dstLink); err == nil {
		return
	}
	_ = os.Symlink(srcDir, dstLink)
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
		acpDir := s.antigravityACPDataDir()
		if acpDir != "" {
			s.maybeSeedAntigravityOAuthTokenLocked(acpDir)
			tokenPath := filepath.Join(acpDir, "acp_token.json")
			if ok, tokenLabel := hasValidAntigravityTokenFile(tokenPath); ok {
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
		}
		// In deterministic test mode with a custom ConnFactory and no stateDir token requirement, honor explicit signed-in marker.
		if s.agyConnFactory != nil && s.agyAuthSignedInMem && !s.agyAuth.ExplicitLoggedOut {
			return AccountStatus{
				SignedIn:           true,
				AuthMode:           method,
				AccountLabel:       firstNonEmptyString(s.agyAuth.AccountLabel, "Google Account"),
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
	running := s.agyClient != nil
	if s.agyClient != nil {
		if s.agyClient.binaryPath != "" {
			binPath = s.agyClient.binaryPath
		}
		if s.agyClient.runtimeVersion != "" {
			serverVer = s.agyClient.runtimeVersion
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
	models := cloneModelOptions(s.agyCachedModels)
	if len(models) == 0 {
		models = defaultAntigravityModels()
	}
	slash := append([]string(nil), s.agySlashCommands...)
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
	if method == AntigravityAuthOAuthBusiness && strings.TrimSpace(authCfg.GCPProject) == "" {
		s.agyRuntimeMu.Unlock()
		release()
		return s.AntigravityStatus(ctx), errors.New("Google Cloud project ID is required for Gemini Enterprise sign-in")
	}
	if method == AntigravityAuthGeminiAPIKey && strings.TrimSpace(authCfg.APIKey) == "" {
		s.agyRuntimeMu.Unlock()
		release()
		return s.AntigravityStatus(ctx), errors.New("Gemini API key is required before verifying credentials")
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

	urlReadyCh := make(chan struct{}, 1)

	go func() {
		defer close(flow.done)
		defer loginCancel()

		spec, prepErr := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg)
		if prepErr != nil {
			release()
			s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, prepErr.Error())
			return
		}
		binVer := s.AntigravityBinaryStatus(loginCtx).InstalledVersion
		client, startErr := startAntigravityACPClient(loginCtx, agyACPClientOptions{
			Spec:           spec,
			ClientVersion:  s.version,
			RuntimeVersion: binVer,
			ReleaseLease:   release,
			ConnFactory:    s.agyConnFactory,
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
		defer func() { _ = client.Close() }()

		authErr := client.Authenticate(loginCtx, method)
		if authErr != nil {
			if errors.Is(loginCtx.Err(), context.Canceled) {
				s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseCancelled, "")
			} else {
				s.finishAntigravityLoginFlow(flow, AntigravityAuthPhaseFailed, authErr.Error())
			}
			return
		}

		// Discover live models immediately on the authenticated client.
		models, slash := s.discoverModelsFromACPClient(loginCtx, client, spec.ACPDir)

		s.agyRuntimeMu.Lock()
		if s.agyLoginFlow == flow {
			s.agyLoginFlow = nil
		}
		s.agyAuth.ExplicitLoggedOut = false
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
		s.saveAntigravityModelsCacheLocked(client.runtimeVersion)
		s.agyRuntimeMu.Unlock()

		s.recycleAntigravityClient()
		s.maybeBroadcastAntigravityStatus(context.Background())
	}()

	// Wait briefly (up to 2.5s) so OAuth flows immediately return with AuthorizationURL populated,
	// and API-key flows finish synchronously in a single RPC round-trip.
	waitTimer := time.NewTimer(2500 * time.Millisecond)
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

	waitTimer := time.NewTimer(8 * time.Second)
	defer waitTimer.Stop()
	select {
	case <-flow.done:
	case <-waitTimer.C:
	case <-ctx.Done():
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

// LogoutAntigravity clears stored Antigravity OAuth tokens / API keys and recycles any running ACP process.
func (s *Service) LogoutAntigravity(ctx context.Context) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.cancelActiveAntigravityLoginFlow(false)

	s.agyRuntimeMu.Lock()
	curClient := s.agyClient
	s.agyClient = nil
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	s.agyAuth.ExplicitLoggedOut = true
	s.agyAuth.AccountLabel = ""
	if s.agyAuth.Method == AntigravityAuthGeminiAPIKey || s.agyAuth.Method == AntigravityAuthAgentPlatform {
		s.agyAuth.APIKey = ""
	}
	s.agyAuthSignedInMem = false
	s.agyAuthState = AntigravityAuthState{Phase: AntigravityAuthPhaseIdle}
	s.agyLastErr = ""
	_ = s.saveAntigravityAuthLocked()
	s.agyRuntimeMu.Unlock()

	if curClient != nil {
		logoutCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = curClient.Logout(logoutCtx)
		cancel()
		_ = curClient.Close()
	}
	if acpDir := s.antigravityACPDataDir(); acpDir != "" {
		_ = os.Remove(filepath.Join(acpDir, "acp_token.json"))
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

// RefreshAntigravityModels queries the live Antigravity ACP server for available models and thinking levels.
func (s *Service) RefreshAntigravityModels(ctx context.Context) (AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := s.ensureAntigravityClient(ctx)
	if err != nil {
		return s.AntigravityStatus(ctx), err
	}
	models, slash := s.discoverModelsFromACPClient(ctx, client, client.spec.ACPDir)
	if len(models) > 0 {
		s.agyRuntimeMu.Lock()
		s.agyCachedModels = models
		if len(slash) > 0 {
			s.agySlashCommands = slash
		}
		s.saveAntigravityModelsCacheLocked(client.runtimeVersion)
		s.agyRuntimeMu.Unlock()
	}
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

func (s *Service) discoverModelsFromACPClient(ctx context.Context, client *agyACPClient, acpDir string) ([]ModelOption, []string) {
	probeCwd, err := os.MkdirTemp("", "kong-agy-models-*")
	if err != nil {
		return nil, nil
	}
	defer os.RemoveAll(probeCwd)

	rpcCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	sessRes, err := client.SessionNew(rpcCtx, probeCwd, nil)
	if err != nil || sessRes.SessionID == "" {
		return nil, nil
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = client.SessionClose(closeCtx, sessRes.SessionID)
		closeCancel()
		removeAntigravityTempSessionFiles(acpDir, sessRes.SessionID, probeCwd)
	}()

	models := parseModelsFromConfigOptions(sessRes.ConfigOptions)
	if len(models) == 0 {
		return nil, nil
	}
	initialModel := currentModelFromConfigOptions(sessRes.ConfigOptions)
	// Probe per-model thinking effort options when the model isn't already active.
	for i := range models {
		if models[i].ID == initialModel {
			defEff, efforts := parseThoughtEffortsFromConfigOptions(sessRes.ConfigOptions)
			models[i].DefaultReasoningEffort = defEff
			models[i].SupportedEfforts = efforts
			continue
		}
		setRes, setErr := client.SessionSetModel(rpcCtx, sessRes.SessionID, models[i].ID)
		if setErr != nil {
			continue
		}
		defEff, efforts := parseThoughtEffortsFromConfigOptions(setRes.ConfigOptions)
		models[i].DefaultReasoningEffort = defEff
		models[i].SupportedEfforts = efforts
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
	return models, slash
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
