//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type agyLoginWorkerInput struct {
	flow        *activeAntigravityLoginFlow
	loginCtx    context.Context
	loginCancel context.CancelFunc
	urlReadyCh  chan struct{}
	authCfg     persistedAntigravityAuth
	method      string
	exePath     string
	baseEnv     []string
	release     func()
}

// StartAntigravityLogin begins an interactive Antigravity sign-in flow and captures the OAuth URL.
func (s *Service) StartAntigravityLogin(ctx context.Context) (agentproto.AntigravityStatus, error) {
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
	if s.agy.rt.connFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			return s.AntigravityStatus(ctx), err
		}
	}

	s.agy.rt.mu.Lock()
	authCfg := s.agy.auth.persisted
	method := agentproto.NormalizeAntigravityAuthMethod(authCfg.Method)
	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		s.agy.rt.mu.Unlock()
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
	s.agy.auth.loginFlow = flow
	s.agy.auth.state = agentproto.AntigravityAuthState{
		Phase:     agentproto.AntigravityAuthPhaseStarting,
		FlowID:    flowID,
		ExpiresAt: expiresAt,
	}
	s.agy.auth.lastErr = ""
	s.agy.rt.mu.Unlock()

	// Stop existing session runtime before starting sign-in, matching T3 Code AntigravityAuth.runSignIn.
	s.recycleAntigravityClient()

	urlReadyCh := make(chan struct{}, 1)
	go s.runAntigravityLoginFlowWorker(agyLoginWorkerInput{
		flow:        flow,
		loginCtx:    loginCtx,
		loginCancel: loginCancel,
		urlReadyCh:  urlReadyCh,
		authCfg:     authCfg,
		method:      method,
		exePath:     exePath,
		baseEnv:     baseEnv,
		release:     release,
	})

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

func (s *Service) runAntigravityLoginFlowWorker(in agyLoginWorkerInput) {
	defer close(in.flow.done)
	defer in.loginCancel()

	setupCwd, cwdErr := os.MkdirTemp("", "kong-agy-setup-*")
	if cwdErr != nil {
		in.release()
		s.finishAntigravityLoginFlow(in.flow, agentproto.AntigravityAuthPhaseFailed, cwdErr.Error())
		return
	}
	defer os.RemoveAll(setupCwd)

	client, spec, captureFile, err := s.startAntigravityLoginClient(in, setupCwd)
	if err != nil {
		s.finishAntigravityLoginFlow(in.flow, agentproto.AntigravityAuthPhaseFailed, err.Error())
		return
	}

	watchCtx, watchCancel := context.WithCancel(in.loginCtx)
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

	authRes, authErr := client.AuthenticateWithInfo(in.loginCtx, in.method)
	watchCancel()
	if authErr != nil {
		_ = client.Close()
		if errors.Is(in.loginCtx.Err(), context.Canceled) {
			s.finishAntigravityLoginFlow(in.flow, agentproto.AntigravityAuthPhaseCancelled, "")
		} else {
			s.finishAntigravityLoginFlow(in.flow, agentproto.AntigravityAuthPhaseFailed, authErr.Error())
		}
		return
	}

	s.finalizeAntigravityLoginSuccess(in.loginCtx, in.flow, client, spec, setupCwd, authRes)
}

func (s *Service) startAntigravityLoginClient(in agyLoginWorkerInput, setupCwd string) (*agyACPClient, agentproto.AntigravitySpawnSpec, string, error) {
	spec, cleanupTmp, prepErr := s.prepareAntigravitySpawnSpec(in.exePath, in.baseEnv, in.authCfg, setupCwd, false)
	if prepErr != nil {
		in.release()
		return nil, agentproto.AntigravitySpawnSpec{}, "", prepErr
	}
	captureFile, shimErr := installAntigravityLoginBrowserLauncher(&spec)
	if shimErr != nil {
		in.release()
		if cleanupTmp != nil {
			cleanupTmp()
		}
		return nil, agentproto.AntigravitySpawnSpec{}, "", shimErr
	}
	releaseAll := func() {
		in.release()
		if cleanupTmp != nil {
			cleanupTmp()
		}
	}

	binVer := s.AntigravityBinaryStatus(in.loginCtx).InstalledVersion
	client, startErr := startAntigravityACPClient(in.loginCtx, agyACPClientOptions{
		Spec:            spec,
		ClientVersion:   s.version,
		RuntimeVersion:  binVer,
		ClientFileReads: false,
		ReleaseLease:    releaseAll,
		ConnFactory:     s.agy.rt.connFactory,
		OnAuthURL: func(authURL, redirectURI, state string) {
			s.agy.rt.mu.Lock()
			if s.agy.auth.loginFlow == in.flow {
				in.flow.authURL = authURL
				in.flow.redirectURI = redirectURI
				in.flow.oauthState = state
				s.agy.auth.state = agentproto.AntigravityAuthState{
					Phase:            agentproto.AntigravityAuthPhaseWaiting,
					FlowID:           in.flow.flowID,
					AuthorizationURL: authURL,
					ExpiresAt:        in.flow.expiresAt,
				}
			}
			s.agy.rt.mu.Unlock()
			select {
			case in.urlReadyCh <- struct{}{}:
			default:
			}
			s.maybeBroadcastAntigravityStatus(context.Background())
		},
		OnSessionUpdate: s.handleAntigravitySessionUpdate,
	})
	if startErr != nil {
		return nil, agentproto.AntigravitySpawnSpec{}, "", startErr
	}
	return client, spec, captureFile, nil
}

func (s *Service) finalizeAntigravityLoginSuccess(loginCtx context.Context, flow *activeAntigravityLoginFlow, client *agyACPClient, spec agentproto.AntigravitySpawnSpec, setupCwd string, authRes agyAuthenticateResult) {
	s.agy.rt.mu.Lock()
	if s.agy.auth.loginFlow == flow {
		s.agy.auth.state = agentproto.AntigravityAuthState{
			Phase:  agentproto.AntigravityAuthPhaseVerifying,
			FlowID: flow.flowID,
		}
	}
	s.agy.rt.mu.Unlock()
	s.maybeBroadcastAntigravityStatus(context.Background())

	// Discover live models immediately on the authenticated disposable client, then close before deleting temp session files.
	models, slash, probeSessID := s.discoverModelsOnDisposableClient(loginCtx, client, setupCwd)
	runtimeVer := client.runtimeVersion
	_ = client.Close()
	removeAntigravityTempSessionFiles(spec.ACPDir, probeSessID, setupCwd)

	s.agy.rt.mu.Lock()
	if s.agy.auth.loginFlow == flow {
		s.agy.auth.loginFlow = nil
	}
	s.agy.auth.persisted.ExplicitLoggedOut = false
	s.agy.auth.persisted.SignedIn = true
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agy.auth.persisted.AccountLabel) == "" {
		s.agy.auth.persisted.AccountLabel = tierName
	}
	s.agy.auth.signedInMem = true
	s.agy.auth.lastErr = ""
	if len(models) > 0 {
		s.agy.rt.cachedModels = mergeAntigravityModelCatalog(s.agy.rt.cachedModels, models, nil, true)
	}
	if len(slash) > 0 {
		s.agy.rt.slashCommands = slash
	}
	s.agy.auth.state = agentproto.AntigravityAuthState{
		Phase:  agentproto.AntigravityAuthPhaseSucceeded,
		FlowID: flow.flowID,
	}
	_ = s.saveAntigravityAuthLocked()
	s.saveAntigravityModelsCacheLocked(runtimeVer)
	s.agy.rt.mu.Unlock()

	s.recycleAntigravityClient()
	s.maybeBroadcastAntigravityStatus(context.Background())
}

func (s *Service) finishAntigravityLoginFlow(flow *activeAntigravityLoginFlow, phase, errMsg string) {
	s.agy.rt.mu.Lock()
	if s.agy.auth.loginFlow == flow {
		s.agy.auth.loginFlow = nil
		s.agy.auth.state = agentproto.AntigravityAuthState{
			Phase:   phase,
			FlowID:  flow.flowID,
			Message: errMsg,
		}
		if phase == agentproto.AntigravityAuthPhaseFailed && errMsg != "" {
			s.agy.auth.lastErr = errMsg
		}
	}
	s.agy.rt.mu.Unlock()
	s.maybeBroadcastAntigravityStatus(context.Background())
}

func (s *Service) cancelActiveAntigravityLoginFlow(markCancelled bool) {
	s.agy.rt.mu.Lock()
	flow := s.agy.auth.loginFlow
	s.agy.auth.loginFlow = nil
	if flow != nil && markCancelled {
		s.agy.auth.state = agentproto.AntigravityAuthState{
			Phase:  agentproto.AntigravityAuthPhaseCancelled,
			FlowID: flow.flowID,
		}
	}
	s.agy.rt.mu.Unlock()
	if flow != nil {
		flow.cancel()
		select {
		case <-flow.done:
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

// CancelAntigravityLogin aborts an in-flight interactive Antigravity login flow.
func (s *Service) CancelAntigravityLogin(ctx context.Context) (agentproto.AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.cancelActiveAntigravityLoginFlow(true)
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

// SubmitAntigravityAuthCallback validates and forwards a pasted loopback OAuth redirect URL to the active login listener.
func (s *Service) SubmitAntigravityAuthCallback(ctx context.Context, rawCallbackURL string) (agentproto.AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agy.rt.mu.Lock()
	flow := s.agy.auth.loginFlow
	var redir, expectedState, flowID string
	var expiresAt int64
	if flow != nil {
		redir = flow.redirectURI
		expectedState = flow.oauthState
		flowID = flow.flowID
		expiresAt = flow.expiresAt
	}
	s.agy.rt.mu.Unlock()

	if flow == nil {
		return s.AntigravityStatus(ctx), errors.New("no Antigravity sign-in flow is currently waiting for a callback")
	}
	validatedURL, err := validateAntigravityLoopbackCallbackURL(rawCallbackURL, redir, expectedState)
	if err != nil {
		return s.AntigravityStatus(ctx), err
	}

	s.agy.rt.mu.Lock()
	if s.agy.auth.loginFlow == flow {
		s.agy.auth.state = agentproto.AntigravityAuthState{
			Phase:            agentproto.AntigravityAuthPhaseVerifying,
			FlowID:           flowID,
			AuthorizationURL: flow.authURL,
			ExpiresAt:        expiresAt,
		}
	}
	s.agy.rt.mu.Unlock()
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
func (s *Service) LogoutAntigravity(ctx context.Context) (agentproto.AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.cancelActiveAntigravityLoginFlow(false)

	var abortOutOfTurn []*agyActiveTurnState
	var detachedThreads []string
	var clientsToClose []*agyACPClient
	s.agy.rt.mu.Lock()
	if s.agy.rt.client != nil {
		clientsToClose = append(clientsToClose, s.agy.rt.client)
		s.agy.rt.client = nil
	}
	if s.agy.rt.restrictedClient != nil {
		clientsToClose = append(clientsToClose, s.agy.rt.restrictedClient)
		s.agy.rt.restrictedClient = nil
	}
	authSnapshot := s.agy.auth.persisted
	s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	for _, ts := range s.agy.rt.activeTurns {
		if ts != nil && ts.isOutOfTurn {
			abortOutOfTurn = append(abortOutOfTurn, ts)
		}
	}
	for tid := range s.agy.rt.detachedTools {
		detachedThreads = append(detachedThreads, tid)
	}
	s.agy.auth.persisted.ExplicitLoggedOut = true
	s.agy.auth.persisted.SignedIn = false
	s.agy.auth.persisted.AccountLabel = ""
	if s.agy.auth.persisted.Method == agentproto.AntigravityAuthGeminiAPIKey || s.agy.auth.persisted.Method == agentproto.AntigravityAuthAgentPlatform {
		s.agy.auth.persisted.APIKey = ""
	}
	s.agy.rt.cachedModels = nil
	s.agy.rt.slashCommands = nil
	s.agy.auth.signedInMem = false
	s.agy.auth.state = agentproto.AntigravityAuthState{Phase: agentproto.AntigravityAuthPhaseIdle}
	s.agy.auth.lastErr = ""
	_ = s.saveAntigravityAuthLocked()
	s.agy.rt.mu.Unlock()

	for _, ts := range abortOutOfTurn {
		ts.requestOutOfTurnFinish("disconnected")
	}
	for _, tid := range detachedThreads {
		s.settleAntigravityDetachedTools(tid, "failed")
	}

	s.deleteConfigKey(antigravityModelsCacheKey)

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
	if s.agy.rt.connFactory != nil {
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
		ConnFactory:     s.agy.rt.connFactory,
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
func (s *Service) RefreshAntigravityModels(ctx context.Context) (agentproto.AntigravityStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agy.rt.mu.Lock()
	authCfg := s.agy.auth.persisted
	acct := s.computeAntigravityAccountLocked()
	s.agy.rt.mu.Unlock()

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
	if s.agy.rt.connFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			s.agy.rt.mu.Lock()
			s.agy.auth.lastErr = err.Error()
			s.agy.rt.mu.Unlock()
			return s.maybeBroadcastAntigravityStatus(ctx), err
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
		s.agy.rt.mu.Lock()
		s.agy.auth.lastErr = err.Error()
		s.agy.rt.mu.Unlock()
		return s.maybeBroadcastAntigravityStatus(ctx), err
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
		ConnFactory:     s.agy.rt.connFactory,
		OnSessionUpdate: s.handleAntigravitySessionUpdate,
	})
	if err != nil {
		s.agy.rt.mu.Lock()
		s.agy.auth.lastErr = err.Error()
		s.agy.rt.mu.Unlock()
		return s.maybeBroadcastAntigravityStatus(ctx), err
	}

	authRes, authErr := client.AuthenticateWithInfo(refreshCtx, authCfg.Method)
	if authErr != nil {
		_ = client.Close()
		var cacheToRemove string
		s.agy.rt.mu.Lock()
		if isAntigravityAuthRequiredError(authErr) {
			cacheToRemove = s.clearAntigravityAccountMetadataLocked()
		}
		s.agy.auth.lastErr = authErr.Error()
		s.agy.rt.mu.Unlock()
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

	s.agy.rt.mu.Lock()
	s.agy.auth.signedInMem = true
	s.agy.auth.lastErr = ""
	authChanged := false
	if !s.agy.auth.persisted.SignedIn || s.agy.auth.persisted.ExplicitLoggedOut {
		s.agy.auth.persisted.SignedIn = true
		s.agy.auth.persisted.ExplicitLoggedOut = false
		authChanged = true
	}
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agy.auth.persisted.AccountLabel) == "" {
		s.agy.auth.persisted.AccountLabel = tierName
		authChanged = true
	}
	if authChanged {
		_ = s.saveAntigravityAuthLocked()
	}
	if len(models) > 0 {
		s.agy.rt.cachedModels = mergeAntigravityModelCatalog(s.agy.rt.cachedModels, models, nil, true)
		if len(slash) > 0 {
			s.agy.rt.slashCommands = slash
		}
		s.saveAntigravityModelsCacheLocked(runtimeVer)
	}
	s.agy.rt.mu.Unlock()
	return s.maybeBroadcastAntigravityStatus(ctx), nil
}

func (s *Service) discoverModelsOnDisposableClient(ctx context.Context, client *agyACPClient, probeCwd string) ([]agentproto.ModelOption, []string, string) {
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Disposable helper runtimes always pass mcpServers=[] and no systemPrompt.append, matching T3 Code.
	sessRes, err := client.SessionNew(rpcCtx, probeCwd, nil, nil, nil)
	if err != nil || sessRes.SessionID == "" {
		return nil, nil, ""
	}
	sessID := sessRes.SessionID
	_, _, cfgAvail := modeConfigFromOptions(sessRes.ConfigOptions)
	var availModes []string
	availModes = append(availModes, cfgAvail...)
	if sessRes.Modes != nil {
		for _, m := range sessRes.Modes.AvailableModes {
			if id := strings.TrimSpace(m.ID); id != "" {
				availModes = append(availModes, id)
			}
		}
	}
	if len(availModes) > 0 {
		s.agy.rt.mu.Lock()
		_ = s.recordAntigravitySupportedModesLocked(availModes)
		s.agy.rt.mu.Unlock()
	}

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
		s.agy.rt.mu.Lock()
		n := len(s.agy.rt.slashCommands)
		s.agy.rt.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	s.agy.rt.mu.Lock()
	slash := append([]string(nil), s.agy.rt.slashCommands...)
	s.agy.rt.mu.Unlock()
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

func parseModelsFromConfigOptions(opts []agyConfigOption) []agentproto.ModelOption {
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
	out := make([]agentproto.ModelOption, 0, len(choices))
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
		out = append(out, agentproto.ModelOption{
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
//
//archlint:keep platform-specific helper invoked by package tests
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
