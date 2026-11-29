//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAntigravityAuthOAuthCallbackRedactionAndModelsRefresh(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	ctx := context.Background()

	// 1. Initial state: binary installed, signed out, no hardcoded fallback models.
	st0 := mustAgyDriver(t, svc).antigravityStatus(ctx)
	if !st0.Installed || st0.Account.SignedIn {
		t.Fatalf("expected installed & signed-out initial status, got %+v", st0)
	}
	if len(st0.Models) != 0 || len(st0.SlashCommands) != 0 {
		t.Fatalf("expected empty models/commands when signed out (matching T3 Code), got models=%+v slash=%+v", st0.Models, st0.SlashCommands)
	}

	// 2. Configure API key and verify raw key is redacted from status but persisted with 0600 permissions.
	stKey, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "AIzaSyTestRuntimeKey",
	})
	if err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}
	if stKey.AuthConfig.APIKey != "" || !stKey.AuthConfig.HasAPIKey || !stKey.Account.SignedIn {
		t.Fatalf("expected redacted API key status & signed-in state, got %+v", stKey)
	}
	info, err := os.Stat(filepath.Join(stateDir, "kong.db"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 kong.db permissions, err=%v mode=%v", err, info.Mode().Perm())
	}

	// 3. Switch to OAuth Personal and run interactive loopback callback flow.
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:      agentproto.AntigravityAuthOAuthPersonal,
		ClearAPIKey: true,
	}); err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	callbackGotCode := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		select {
		case callbackGotCode <- r.URL.Query().Get("code"):
		default:
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Authentication complete"))
	})
	cbSrv := &http.Server{Handler: mux}
	go func() { _ = cbSrv.Serve(ln) }()
	defer cbSrv.Close()

	redirectURI := "http://" + ln.Addr().String() + "/"
	peer.authHandler = func(conn *mockACPPeerConn, methodID string, spec agentproto.AntigravitySpawnSpec) error {
		if spec.ACPDir != "" {
			if _, statErr := os.Stat(filepath.Join(spec.ACPDir, "acp_token.json")); statErr == nil {
				return nil
			}
		}
		authURL := "https://accounts.google.com/o/oauth2/v2/auth?client_id=test-client&redirect_uri=" +
			url.QueryEscape(redirectURI) + "&response_type=code&state=state-xyz-987"
		conn.writeRawLine("Open the following link to authenticate the ACP server: " + authURL)
		select {
		case code := <-callbackGotCode:
			if code != "auth-code-42" {
				return fmt.Errorf("unexpected code %q", code)
			}
			tokDir := spec.ACPDir
			_ = os.MkdirAll(tokDir, 0700)
			_ = os.WriteFile(filepath.Join(tokDir, "acp_token.json"), []byte(`{"client_id":"cid","client_secret":"csec","refresh_token":"rtok","access_token":"ya29.mock","expiry_date":4102444800000}`), 0600)
			return nil
		case <-time.After(5 * time.Second):
			return fmt.Errorf("timed out waiting for callback")
		}
	}

	stWait, err := mustAgyDriver(t, svc).startLogin(ctx)
	if err != nil {
		t.Fatalf("StartAntigravityLogin: %v", err)
	}
	if stWait.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting || !strings.Contains(stWait.AuthState.AuthorizationURL, "accounts.google.com") {
		t.Fatalf("expected waiting OAuth state with Google URL, got %+v", stWait.AuthState)
	}

	// Reject mismatched OAuth state parameter.
	if _, err := mustAgyDriver(t, svc).SubmitAntigravityAuthCallback(ctx, redirectURI+"?code=auth-code-42&state=wrong-state"); err == nil {
		t.Fatal("expected state mismatch error")
	}
	// Reject non-loopback host SSRF attempt.
	if _, err := mustAgyDriver(t, svc).SubmitAntigravityAuthCallback(ctx, "http://example.com/?code=auth-code-42&state=state-xyz-987"); err == nil {
		t.Fatal("expected non-loopback callback rejection")
	}

	// Valid loopback callback completes login.
	stDone, err := mustAgyDriver(t, svc).SubmitAntigravityAuthCallback(ctx, redirectURI+"?code=auth-code-42&state=state-xyz-987")
	if err != nil {
		t.Fatalf("SubmitAntigravityAuthCallback: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !stDone.Account.SignedIn && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		stDone = mustAgyDriver(t, svc).antigravityStatus(ctx)
	}
	if !stDone.Account.SignedIn {
		t.Fatalf("expected SignedIn after callback, got %+v", stDone)
	}

	// 4. Refresh models discovers models + per-model efforts and cleans up disposable session files.
	stModels, err := mustAgyDriver(t, svc).refreshModels(ctx)
	if err != nil {
		t.Fatalf("RefreshAntigravityModels: %v", err)
	}
	if len(stModels.Models) != 2 || stModels.Models[0].Model != "gemini-4-carbon" || len(stModels.Models[0].SupportedEfforts) != 3 {
		t.Fatalf("unexpected refreshed models: %+v", stModels.Models)
	}
	if len(stModels.Models[1].SupportedEfforts) != 0 {
		t.Fatalf("expected Claude Opus 5.5 to have 0 efforts, got %+v", stModels.Models[1])
	}
	if len(stModels.SlashCommands) != 2 {
		t.Fatalf("expected 2 slash commands, got %+v", stModels.SlashCommands)
	}

	// 5. Logout removes token and sets ExplicitLoggedOut so global ~/.gemini token is not re-seeded.
	globalDir := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
	_ = os.MkdirAll(globalDir, 0700)
	_ = os.WriteFile(filepath.Join(globalDir, "acp_token.json"), []byte(`{"access_token":"ya29.global"}`), 0600)

	stOut, err := mustAgyDriver(t, svc).logout(ctx)
	if err != nil {
		t.Fatalf("LogoutAntigravity: %v", err)
	}
	if stOut.Account.SignedIn {
		t.Fatalf("expected signed out after LogoutAntigravity, got %+v", stOut)
	}
}

func TestAntigravityNewSessionDefaultsToFullAccess(t *testing.T) {
	peer := newMockACPPeer(t)
	svc, _ := setupIsolatedAntigravityService(t, peer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := mustAgyDriver(t, svc).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey,
		APIKey: "test-runtime-key",
	}); err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc.AddProject("AgyRepo", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}

	permission := make(chan error, 1)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, _ []map[string]any) (string, error) {
		result, err := conn.callClient("session/request_permission", map[string]any{
			"sessionId": sessionID,
			"toolCall":  map[string]any{"toolCallId": "cmd", "title": "Run a command", "kind": "execute"},
			"options": []map[string]any{
				{"optionId": "allow", "kind": "allow_once"},
				{"optionId": "deny", "kind": "reject_once"},
			},
		})
		if err == nil && !strings.Contains(string(result), `"optionId":"allow"`) {
			err = fmt.Errorf("expected automatic tool approval, got %s", result)
		}
		permission <- err
		return "end_turn", err
	}
	if _, _, err := svc.StartTurn(ctx, sess.ID, "Use a tool", "", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-permission:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("full-access tool request did not resolve automatically")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		cur, _, ok := svc.Store().FindSession(sess.ID)
		if ok && cur.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session did not settle after the turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAntigravityKeyringSignInAndRealCLI1512OAuthCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}

	// 1. Real agy 1.5.12 OAuth URL format (/o/oauth2/auth, localhost, /auth/callback)
	//    must parse and validate for both localhost and 127.0.0.1 callback pastes.
	realAuthURL := "https://accounts.google.com/o/oauth2/auth?access_type=offline&client_id=1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com&code_challenge=abc&code_challenge_method=S256&prompt=consent&redirect_uri=http%3A%2F%2Flocalhost%3A59817%2Fauth%2Fcallback&response_type=code&scope=email&state=real-state-123"
	parsed, redir, oauthState, ok := parseGoogleOAuthAuthorizationURL(realAuthURL)
	if !ok || parsed != realAuthURL || redir != "http://localhost:59817/auth/callback" || oauthState != "real-state-123" {
		t.Fatalf("parseGoogleOAuthAuthorizationURL failed for agy 1.5.12 URL: ok=%v parsed=%q redir=%q state=%q", ok, parsed, redir, oauthState)
	}

	cb1, err := validateAntigravityLoopbackCallbackURL("http://localhost:59817/auth/callback?code=xyz&state=real-state-123", redir, oauthState)
	if err != nil || cb1 != "http://localhost:59817/auth/callback?code=xyz&state=real-state-123" {
		t.Fatalf("expected valid localhost callback, got %q err=%v", cb1, err)
	}
	cb2, err := validateAntigravityLoopbackCallbackURL("http://127.0.0.1:59817/auth/callback?code=xyz&state=real-state-123", redir, oauthState)
	if err != nil || !strings.HasPrefix(cb2, "http://localhost:59817/auth/callback?") {
		t.Fatalf("expected 127.0.0.1 paste to normalize to expected host, got %q err=%v", cb2, err)
	}
	if _, err := validateAntigravityLoopbackCallbackURL("http://localhost:59817/auth/callback?code=xyz&state=wrong", redir, oauthState); err == nil {
		t.Fatal("expected mismatched state to fail")
	}
	if _, err := validateAntigravityLoopbackCallbackURL("http://evil.example:59817/auth/callback?code=xyz&state=real-state-123", redir, oauthState); err == nil {
		t.Fatal("expected non-loopback host to fail")
	}

	// 2. Login browser PATH shim must capture the OAuth URL to file even when child stderr is discarded
	//    (matching agy 1.5.12 calling exec.Command("open", url) / exec.Command("xdg-open", url) with stderr -> /dev/null).
	runTmp := t.TempDir()
	spec := agentproto.AntigravitySpawnSpec{
		Env:    []string{"PATH=/usr/bin:/bin"},
		TmpDir: runTmp,
	}
	captureFile, err := installAntigravityLoginBrowserLauncher(&spec)
	if err != nil {
		t.Fatalf("installAntigravityLoginBrowserShim: %v", err)
	}
	var shimPath string
	for _, kv := range spec.Env {
		if strings.HasPrefix(kv, "PATH=") {
			shimPath = strings.TrimPrefix(kv, "PATH=")
		}
	}
	openerName := "xdg-open"
	if runtime.GOOS == "darwin" {
		openerName = "open"
	}
	cmd := exec.Command("/bin/sh", "-c", openerName+` "$1"`, "_", realAuthURL)
	cmd.Env = []string{"PATH=" + shimPath}
	cmd.Stdout = nil
	cmd.Stderr = nil // discarded, just like agy 1.5.12
	if err := cmd.Run(); err != nil {
		t.Fatalf("shim %s failed: %v", openerName, err)
	}
	capturedRaw, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatalf("expected capture file %s to be written: %v", captureFile, err)
	}
	if strings.TrimSpace(string(capturedRaw)) != realAuthURL {
		t.Fatalf("captured URL mismatch: got %q want %q", strings.TrimSpace(string(capturedRaw)), realAuthURL)
	}

	// 3. macOS Keychain-style sign-in (authenticate returns _meta.antigravity.tier.name WITHOUT writing acp_token.json)
	//    must persist SignedIn=true + AccountLabel="Google AI Ultra" across Service restart (even with no ConnFactory),
	//    expose discovered models, and reset cleanly on LogoutAntigravity or auth method switch.
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+"/usr/bin:/bin")
	stateDir := t.TempDir()

	peer := newMockACPPeer(t)
	peer.authResult = map[string]any{
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"tier": map[string]any{
					"id":   "ultra",
					"name": "Google AI Ultra",
				},
			},
		},
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	drv := NewDriver(Options{Service: svc, ConnFactory: peer.factory()})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	ctx := context.Background()

	stBefore := mustAgyDriver(t, svc).antigravityStatus(ctx)
	if stBefore.Account.SignedIn {
		t.Fatalf("expected signed out before login, got %+v", stBefore.Account)
	}

	stAfter, err := mustAgyDriver(t, svc).startLogin(ctx)
	if err != nil {
		t.Fatalf("StartAntigravityLogin: %v", err)
	}
	if !stAfter.Account.SignedIn || stAfter.AuthState.Phase != agentproto.AntigravityAuthPhaseSucceeded {
		t.Fatalf("expected keyring sign-in to mark SignedIn=true & phase=succeeded without acp_token.json, got account=%+v authState=%+v", stAfter.Account, stAfter.AuthState)
	}
	if stAfter.Account.AccountLabel != "Google AI Ultra" {
		t.Fatalf("expected AccountLabel='Google AI Ultra', got %q", stAfter.Account.AccountLabel)
	}
	if len(stAfter.Models) == 0 {
		t.Fatalf("expected discovered models after login, got %+v", stAfter.Models)
	}
	if _, statErr := os.Stat(filepath.Join(mustAgyDriver(t, svc).antigravityACPDataDir(), "acp_token.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected test to simulate keyring auth without acp_token.json, statErr=%v", statErr)
	}
	_ = drv.Close()
	_ = svc.Close()

	// Fresh Service instance (NO ConnFactory, mimicking real production kongd!) must still report SignedIn=true + AccountLabel + models!
	svcReloaded, err := agentsvc.New(agentsvc.Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New reloaded: %v", err)
	}
	drvReloaded := NewDriver(Options{Service: svcReloaded})
	svcReloaded.RegisterDriver(drvReloaded)
	t.Cleanup(func() {
		_ = drvReloaded.Close()
		_ = svcReloaded.Close()
	})
	stReloaded := mustAgyDriver(t, svcReloaded).antigravityStatus(ctx)
	if !stReloaded.Account.SignedIn || stReloaded.Account.AccountLabel != "Google AI Ultra" || len(stReloaded.Models) == 0 {
		t.Fatalf("expected persisted keyring sign-in to survive production Service restart, got account=%+v models=%d", stReloaded.Account, len(stReloaded.Models))
	}

	// Switching auth method must clear persisted SignedIn and AccountLabel.
	mustAgyDriver(t, svcReloaded).agy.rt.connFactory = peer.factory()
	stSwitched, err := mustAgyDriver(t, svcReloaded).configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method:      agentproto.AntigravityAuthOAuthBusiness,
		GCPProject:  "corp-proj",
		GCPLocation: "us-central1",
	})
	if err != nil {
		t.Fatalf("ConfigureAntigravityAuth: %v", err)
	}
	if stSwitched.Account.SignedIn || stSwitched.Account.AccountLabel != "" {
		t.Fatalf("expected auth method switch to clear SignedIn & AccountLabel, got %+v", stSwitched.Account)
	}

	// Sign in again, then LogoutAntigravity must clear persisted SignedIn across restart.
	if _, err := mustAgyDriver(t, svcReloaded).startLogin(ctx); err != nil {
		t.Fatalf("re-login: %v", err)
	}
	stLoggedOut, err := mustAgyDriver(t, svcReloaded).logout(ctx)
	if err != nil {
		t.Fatalf("LogoutAntigravity: %v", err)
	}
	if stLoggedOut.Account.SignedIn {
		t.Fatalf("expected SignedIn=false after LogoutAntigravity, got %+v", stLoggedOut.Account)
	}
	_ = svcReloaded.Close()

	svcAfterLogout, err := agentsvc.New(agentsvc.Options{
		StateDir:     stateDir,
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New after logout: %v", err)
	}
	drvAfterLogout := NewDriver(Options{Service: svcAfterLogout})
	svcAfterLogout.RegisterDriver(drvAfterLogout)
	defer func() {
		_ = drvAfterLogout.Close()
		_ = svcAfterLogout.Close()
	}()
	if st := mustAgyDriver(t, svcAfterLogout).antigravityStatus(ctx); st.Account.SignedIn {
		t.Fatalf("expected logout to persist across restart, got %+v", st.Account)
	}
}

func TestResolveAntigravitySessionMCPServersInjectsCtrlMCP(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:     t.TempDir(),
		Version:      "test",
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	defer func() {
		_ = drv.Close()
		_ = svc.Close()
	}()

	sess := agentproto.Session{ID: "sess-agy-orc"}
	proj := agentproto.Project{ID: "proj-1", RootPath: t.TempDir()}

	httpClient := &agyACPClient{}
	httpClient.initRes.AgentCapabilities.MCPCapabilities.HTTP = true

	// Without mcpEndpoint: no kong-ctrlmcp entry injected.
	plain := mustAgyDriver(t, svc).resolveAntigravitySessionMCPServers(context.Background(), httpClient, sess, proj, "", "")
	for _, srv := range plain {
		if name, _ := srv["name"].(string); name == "kong-ctrlmcp" {
			t.Fatalf("expected no kong-ctrlmcp when mcpEndpoint is empty, got %+v", plain)
		}
	}

	// With mcpCapabilities.http=true: injects kong-ctrlmcp HTTP MCP server with Authorization: Bearer <token>.
	withCtrl := mustAgyDriver(t, svc).resolveAntigravitySessionMCPServers(context.Background(), httpClient, sess, proj, "http://127.0.0.1:45678/mcp", "secret-tok")
	foundHTTP := false
	for _, srv := range withCtrl {
		if name, _ := srv["name"].(string); name == "kong-ctrlmcp" {
			foundHTTP = true
			if typ, _ := srv["type"].(string); typ != "http" {
				t.Fatalf("expected kong-ctrlmcp type=http, got %+v", srv)
			}
			if u, _ := srv["url"].(string); u != "http://127.0.0.1:45678/mcp" {
				t.Fatalf("expected kong-ctrlmcp url, got %+v", srv)
			}
			headers, _ := srv["headers"].([]map[string]string)
			gotAuth := ""
			for _, h := range headers {
				if strings.EqualFold(h["name"], "Authorization") {
					gotAuth = h["value"]
				}
			}
			if gotAuth != "Bearer secret-tok" {
				t.Fatalf("expected Authorization Bearer header, got %+v", srv)
			}
		}
	}
	if !foundHTTP {
		t.Fatalf("expected kong-ctrlmcp HTTP server in Antigravity MCP servers, got %+v", withCtrl)
	}

	// With mcpCapabilities.http=false: falls back to stdio kong __internal mcp-bridge.
	stdioClient := &agyACPClient{}
	withStdio := mustAgyDriver(t, svc).resolveAntigravitySessionMCPServers(context.Background(), stdioClient, sess, proj, "http://127.0.0.1:45678/mcp", "secret-tok")
	foundStdio := false
	for _, srv := range withStdio {
		if name, _ := srv["name"].(string); name == "kong-ctrlmcp" {
			foundStdio = true
			if cmd, _ := srv["command"].(string); cmd == "" {
				t.Fatalf("expected stdio kong-ctrlmcp command, got %+v", srv)
			}
		}
	}
	if !foundStdio {
		t.Fatalf("expected kong-ctrlmcp stdio fallback when HTTP MCP is unsupported, got %+v", withStdio)
	}
}

func TestAntigravityAppendPromptUsesSimulatedUserInstructionsNotACPSystemPrompt(t *testing.T) {
	sess := agentproto.Session{ID: "sess-agy-ap"}

	// 1. Even when agy advertises _meta.antigravity.systemPrompt.append, non-Creation sessions
	//    must NOT inject ExecutionProfile.AppendPrompt into real ACP _meta.antigravity.systemPrompt.append
	//    (matching T3 Code t3AcpPromptWithInstructions).
	initAdv := agyInitResult{}
	initAdv.AgentCapabilities.Meta = map[string]any{
		"antigravity": map[string]any{
			"systemPrompt": map[string]any{"append": true},
		},
	}
	meta := buildAntigravitySessionMeta(initAdv, "1.5.12", sess, t.TempDir(), t.TempDir())
	if agyMeta, ok := meta["antigravity"].(map[string]any); ok {
		if _, hasSP := agyMeta["systemPrompt"]; hasSP {
			t.Fatalf("expected no _meta.antigravity.systemPrompt for regular session, got %+v", meta)
		}
	}

	// 2. ExecutionProfile.AppendPrompt is delivered via simulated user wrapper (<kong_instructions> + <user_request>),
	//    deduplicated when unchanged, re-delivered when slot AppendPrompt changes or after compaction.
	st1 := agyPromptInstructionState{
		sandboxMode:  agentproto.RuntimeModeFullAccess,
		appendPrompt: "Always reply in concise Chinese.",
	}
	wrapped, didWrap := wrapAntigravityPromptWithInstructions("Hello", st1, nil, false, "")
	if !didWrap || !strings.Contains(wrapped, "Always reply in concise Chinese.") || !strings.Contains(wrapped, "<kong_instructions>") || !strings.Contains(wrapped, "<user_request>\nHello\n</user_request>") {
		t.Fatalf("expected AppendPrompt wrapped in <kong_instructions> + <user_request>, got wrapped=%v text=%q", didWrap, wrapped)
	}
	// Same state deduplicates on next turn.
	if _, didWrap2 := wrapAntigravityPromptWithInstructions("Next", st1, &st1, false, ""); didWrap2 {
		t.Fatal("expected identical appendPrompt state to deduplicate on next turn")
	}
	// Compaction re-delivers cleanly.
	if wrappedCmp, didWrapCmp := wrapAntigravityPromptWithInstructions("After compact", st1, &st1, true, ""); !didWrapCmp || !strings.Contains(wrappedCmp, "Always reply in concise Chinese.") {
		t.Fatalf("expected AppendPrompt re-delivered after compaction, got didWrap=%v text=%q", didWrapCmp, wrappedCmp)
	}
	// Changing AppendPrompt (e.g. switching planner -> executor slot) re-delivers cleanly without touching ACP systemPrompt.
	st2 := agyPromptInstructionState{
		sandboxMode:  agentproto.RuntimeModeFullAccess,
		appendPrompt: "Executor mode: run targeted tests.",
	}
	wrapped2, didWrap3 := wrapAntigravityPromptWithInstructions("Run", st2, &st1, false, "")
	if !didWrap3 || !strings.Contains(wrapped2, "Executor mode: run targeted tests.") {
		t.Fatalf("expected changed appendPrompt to re-deliver, got didWrap=%v text=%q", didWrap3, wrapped2)
	}

	// 3. Per-turn scheduler instructions (<orchestrator_role>, <plan>) go inside <kong_instructions>
	//    while <user_request> contains ONLY the clean user prompt (matching T3 Code layout).
	wrappedSched, baseDelivered := wrapAntigravityPromptWithInstructions(
		"Fix bug",
		st2,
		&st2, // unchanged base state
		false,
		"",
		`<orchestrator_role phase="plan">Planner rules</orchestrator_role>`,
	)
	if baseDelivered {
		t.Fatal("expected baseDelivered=false when only per-turn scheduler instructions were added")
	}
	wantSched := "<kong_instructions>\n<orchestrator_role phase=\"plan\">Planner rules</orchestrator_role>\n</kong_instructions>\n\n<user_request>\nFix bug\n</user_request>"
	if wrappedSched != wantSched {
		t.Fatalf("unexpected scheduler wrapper layout:\ngot:\n%s\nwant:\n%s", wrappedSched, wantSched)
	}
	// Native slash commands remain unwrapped even when per-turn scheduler instructions exist.
	if slashOut, _ := wrapAntigravityPromptWithInstructions("/compact", st2, nil, false, "", `<orchestrator_role phase="plan">x</orchestrator_role>`); slashOut != "/compact" {
		t.Fatalf("expected native slash command unwrapped, got %q", slashOut)
	}

	// 4. StripHandoffContext strips <kong_instructions> and unwraps <user_request> cleanly on replay.
	if stripped := agentproto.StripHandoffContext(wrappedSched); stripped != "Fix bug" {
		t.Fatalf("expected StripHandoffContext to unwrap <kong_instructions>+<user_request> to %q, got %q", "Fix bug", stripped)
	}
}

type agyMockSettledModule struct {
	mu           sync.Mutex
	steps        []agentsvc.StepEvent
	settled      []agentsvc.TurnOutcome
	nextAction   agentsvc.SettledAction
	consumedOnce bool
}

func TestAntigravityClientInfoForRuntime(t *testing.T) {
	for _, tc := range []struct {
		runtimeVer string
		wantName   string
	}{
		{"", "zed"},
		{"unknown", "zed"},
		{"1.4.5", "zed"},
		{"1.5.0", "zed"},
		{"1.5.1", "kong"},
		{"1.5.11-mock", "kong"},
		{"2.0.0", "kong"},
	} {
		got := antigravityClientInfoForRuntime(tc.runtimeVer, "0.2.13")
		if got["name"] != tc.wantName {
			t.Fatalf("antigravityClientInfoForRuntime(%q) = %+v, want name %q", tc.runtimeVer, got, tc.wantName)
		}
		if tc.wantName == "zed" && got["version"] != "0.0.0" {
			t.Fatalf("expected zed version 0.0.0 for %q, got %+v", tc.runtimeVer, got)
		}
		if tc.wantName == "kong" && got["version"] != "0.2.13" {
			t.Fatalf("expected kong version 0.2.13 for %q, got %+v", tc.runtimeVer, got)
		}
	}
}

func TestBuildAntigravityPromptBlocks_MediaParity(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "ok.png")
	gifPath := filepath.Join(dir, "anim.gif")
	svgPath := filepath.Join(dir, "icon.svg")
	mp4Path := filepath.Join(dir, "clip.mp4")
	for _, p := range []string{pngPath, gifPath, svgPath, mp4Path} {
		if err := os.WriteFile(p, []byte("dummy-bytes"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	var caps145 agyInitResult
	caps145.AgentInfo.Version = "1.4.5"
	caps145.AgentCapabilities.PromptCapabilities.Image = true
	caps145.AgentCapabilities.PromptCapabilities.Audio = true
	caps145.AgentCapabilities.PromptCapabilities.EmbeddedContext = true

	// 1. Supported image/png becomes native image block; gif & svg fall back to text path.
	blocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "inspect media",
		media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: pngPath},
			{Kind: agentproto.MediaKindLocalImage, Path: gifPath},
			{Kind: agentproto.MediaKindLocalImage, Path: svgPath},
		},
		caps: caps145, runtimeVer: "1.4.5", modelID: "gemini-3.8-flash", modelDisplayName: "Gemini 3.8 Flash",
	})
	if err != nil {
		t.Fatalf("buildAntigravityPromptBlocks images: %v", err)
	}
	if len(blocks) != 2 || blocks[0]["type"] != "text" || blocks[1]["type"] != "image" || blocks[1]["mimeType"] != "image/png" {
		t.Fatalf("expected 1 text + 1 png image block, got %+v", blocks)
	}
	text0, _ := blocks[0]["text"].(string)
	if !strings.Contains(text0, gifPath) || !strings.Contains(text0, svgPath) {
		t.Fatalf("expected gif and svg paths to fall back into text block, got %q", text0)
	}

	// 2. MP4 video becomes resource_link ONLY on 1.4.5 + Gemini model (non-Windows).
	if runtime.GOOS != "windows" {
		vBlocks, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
			prompt: "watch clip", media: []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: mp4Path}},
			caps: caps145, runtimeVer: "1.4.5", modelID: "agy-opaque", modelDisplayName: "Gemini Pro",
		})
		if err != nil {
			t.Fatalf("buildAntigravityPromptBlocks video 1.4.5 gemini: %v", err)
		}
		if len(vBlocks) != 2 || vBlocks[1]["type"] != "resource_link" || vBlocks[1]["mimeType"] != "video/mp4" {
			t.Fatalf("expected resource_link video/mp4 on 1.4.5 + Gemini display name, got %+v", vBlocks)
		}
	}

	// 3. Non-Gemini model or non-1.4.5 runtime falls back to text path for MP4.
	vClaude, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "watch clip", media: []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: mp4Path}},
		caps: caps145, runtimeVer: "1.4.5", modelID: "claude-opus-5-5", modelDisplayName: "Claude Opus 5.5",
	})
	if err != nil {
		t.Fatalf("buildAntigravityPromptBlocks video claude: %v", err)
	}
	if len(vClaude) != 1 || vClaude[0]["type"] != "text" || !strings.Contains(vClaude[0]["text"].(string), mp4Path) {
		t.Fatalf("expected MP4 on Claude to fall back to text path, got %+v", vClaude)
	}
	caps151 := caps145
	caps151.AgentInfo.Version = "1.5.1"
	v151, err := buildAntigravityPromptBlocks(antigravityPromptBuildInput{
		prompt: "watch clip", media: []agentproto.MediaInput{{Kind: agentproto.MediaKindFile, Path: mp4Path}},
		caps: caps151, runtimeVer: "1.5.1", modelID: "gemini-3.8-flash", modelDisplayName: "Gemini 3.8 Flash",
	})
	if err != nil {
		t.Fatalf("buildAntigravityPromptBlocks video 1.5.1: %v", err)
	}
	if len(v151) != 1 || v151[0]["type"] != "text" {
		t.Fatalf("expected MP4 on 1.5.1 to fall back to text path, got %+v", v151)
	}

	// 4. legacyAntigravityFamily resolves 1.3 suffixed IDs to the longest matching 1.4 family.
	opts := []agyConfigOption{{
		ID:   "model",
		Type: "select",
		Options: json.RawMessage(`[
			{"value":"gemini-3.8","name":"Gemini 3.8"},
			{"value":"gemini-3.8-flash","name":"Gemini 3.8 Flash"}
		]`),
	}}
	if got := legacyAntigravityFamily(opts, "gemini-3.8-flash-high"); got != "gemini-3.8-flash" {
		t.Fatalf("legacyAntigravityFamily = %q, want %q", got, "gemini-3.8-flash")
	}
	if got := legacyAntigravityFamily(opts, "claude-opus-5-5"); got != "" {
		t.Fatalf("legacyAntigravityFamily unrelated = %q, want empty", got)
	}
}

func encodeTestProtoVarint(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			return out
		}
	}
}

func encodeTestProtoFieldVarint(fieldNum int, v int64) []byte {
	out := encodeTestProtoVarint(uint64(fieldNum<<3 | 0))
	return append(out, encodeTestProtoVarint(uint64(v))...)
}

func encodeTestProtoFieldBytes(fieldNum int, data []byte) []byte {
	out := encodeTestProtoVarint(uint64(fieldNum<<3 | 2))
	out = append(out, encodeTestProtoVarint(uint64(len(data)))...)
	return append(out, data...)
}

func TestAntigravityTokenUsageDBBreakdownSpeedAndSelfHeal(t *testing.T) {
	// 1. Verify Gemini-style promptRes.Usage normalization (exclusive inputTokens, inclusive outputTokens).
	inTok, cachedTok, outTok, reasonTok, totalTok := normalizeAntigravityPromptUsage(&agyPromptUsage{
		InputTokens:      52354,
		CachedReadTokens: 956247,
		OutputTokens:     5119,
		ThoughtTokens:    2276,
		TotalTokens:      1013720,
	})
	if inTok != 1008601 || cachedTok != 956247 || outTok != 5119 || reasonTok != 2276 || totalTok != 1013720 {
		t.Fatalf("normalizeAntigravityPromptUsage = (%d, %d, %d, %d, %d), want (1008601, 956247, 5119, 2276, 1013720)",
			inTok, cachedTok, outTok, reasonTok, totalTok)
	}

	// 2. Verify multi-step fallback promptRes.Usage never overwrites single-step LastTurnTotalTokens
	// and accumulates session totals cleanly without data races.
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	defer drv.Close()
	sessID := "sess-agy-fallback"
	tsFallback := &agyActiveTurnState{
		sessionID: sessID,
		threadID:  "thr-fallback",
		turnID:    "turn-1",
	}
	drv.applyAntigravityUsageUpdate(tsFallback, 318757, 1048576)
	u1 := svc.TokenUsageForSession(sessID)
	if u1 == nil || u1.LastTurnTotalTokens != 318757 || u1.LastInputTokens != 0 || u1.LastCachedInputTokens != 0 || u1.ModelContextWindow == nil || *u1.ModelContextWindow != 1048576 {
		t.Fatalf("un-broken-down usage_update = %+v, want LastTurnTotalTokens=318757 LastInputTokens=0 ctx=1048576", u1)
	}
	drv.reconcileAntigravityTurnTokenUsage(tsFallback, &agyPromptUsage{
		InputTokens:      52354,
		CachedReadTokens: 956247,
		OutputTokens:     5119,
		ThoughtTokens:    2276,
		TotalTokens:      1013720,
	})
	u2 := svc.TokenUsageForSession(sessID)
	if u2 == nil || u2.LastTurnTotalTokens != 318757 || u2.TotalTokens != 1013720 || u2.InputTokens != 1008601 || u2.CachedInputTokens != 956247 || u2.OutputTokens != 5119 {
		t.Fatalf("multi-step promptRes.Usage reconciliation = %+v, want LastTurnTotalTokens=318757 and cumulative 1013720/1008601/956247/5119", u2)
	}

	// 3. Verify SQLite trajectory DB per-step breakdown, real decode TokensPerSecond measurement,
	// and hydrate self-heal of legacy corrupted snapshots when sqlite3 is available.
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI unavailable")
	}
	threadID := "52d0837f-f217-4cf9-8f46-7d7d2826d7ac"
	convDir := filepath.Join(drv.antigravityACPDataDir(), "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	dbPath := filepath.Join(convDir, threadID+".db")

	makeTS := func(sec, ns int64) []byte {
		var out []byte
		out = append(out, encodeTestProtoFieldVarint(1, sec)...)
		if ns != 0 {
			out = append(out, encodeTestProtoFieldVarint(2, ns)...)
		}
		return out
	}
	makeStepMetaHex := func(createdSec, createdNs, finGenSec, finGenNs, completedSec, completedNs int64, uncached, cached, out, reason int64, id, model string) string {
		var usage []byte
		usage = append(usage, encodeTestProtoFieldVarint(2, uncached)...)
		usage = append(usage, encodeTestProtoFieldVarint(3, out)...)
		usage = append(usage, encodeTestProtoFieldVarint(5, cached)...)
		usage = append(usage, encodeTestProtoFieldVarint(9, reason)...)
		usage = append(usage, encodeTestProtoFieldBytes(11, []byte(id))...)

		var meta []byte
		meta = append(meta, encodeTestProtoFieldBytes(1, makeTS(createdSec, createdNs))...)
		if finGenSec > 0 || finGenNs > 0 {
			meta = append(meta, encodeTestProtoFieldBytes(7, makeTS(finGenSec, finGenNs))...)
		}
		if completedSec > 0 || completedNs > 0 {
			meta = append(meta, encodeTestProtoFieldBytes(8, makeTS(completedSec, completedNs))...)
		}
		meta = append(meta, encodeTestProtoFieldBytes(9, usage)...)
		if model != "" {
			meta = append(meta, encodeTestProtoFieldBytes(24, encodeTestProtoFieldBytes(12, []byte(model)))...)
		}
		return fmt.Sprintf("%x", meta)
	}

	// Step 1: 14386 output tokens over 100.0s (completedAt 120s includes tool time -> excluded).
	// Step 2: 487 output tokens (88 reasoning) over 2.5s.
	// Weighted average = (14386 + 487) / (100.0 + 2.5) = 145.1 tok/s.
	step1Hex := makeStepMetaHex(1000, 0, 1100, 0, 1120, 0, 302385, 0, 14386, 4647, "gen-step-1", "claude-sonnet-4-6")
	step2Hex := makeStepMetaHex(2000, 0, 2002, 500_000_000, 2010, 0, 2539, 315731, 487, 88, "gen-step-2", "claude-sonnet-4-6")
	sql := fmt.Sprintf(
		"CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB);\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (240, 15, 3, X'%s');\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (250, 15, 3, X'%s');\n",
		step1Hex, step2Hex,
	)
	if out, err := exec.Command("sqlite3", dbPath, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert: %v (%s)", err, string(out))
	}

	dbSessID := "sess-agy-db"
	tsDB := &agyActiveTurnState{
		sessionID:         dbSessID,
		threadID:          threadID,
		turnID:            "turn-db-1",
		preStepIdx:        240,
		agyTurnUsageState: agyTurnUsageState{lastUsageStepIdx: 240},
		dbPath:            dbPath,
	}
	drv.applyAntigravityUsageUpdate(tsDB, 318757, 1048576)
	uDB := svc.TokenUsageForSession(dbSessID)
	if uDB == nil {
		t.Fatal("expected DB-backed token usage snapshot")
	}
	if uDB.LastTurnTotalTokens != 318757 || uDB.LastInputTokens != 318270 || uDB.LastCachedInputTokens != 315731 || uDB.LastOutputTokens != 487 || uDB.LastReasoningOutputTokens != 88 {
		t.Fatalf("DB-backed last step breakdown = %+v, want total=318757 in=318270 cached=315731 out=487 reason=88", uDB)
	}
	if uDB.InputTokens != 620655 || uDB.CachedInputTokens != 315731 || uDB.OutputTokens != 14873 {
		t.Fatalf("DB-backed cumulative totals = %+v, want in=620655 cached=315731 out=14873", uDB)
	}
	if uDB.TokensPerSecond != 145.1 || uDB.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected DB weighted average 145.1 tok/s on claude-sonnet-4-6, got %+v", uDB)
	}

	// Non-DB ACP usage_update fallback preserves TokensPerSecond and SpeedModel.
	drv.applyAntigravityUsageUpdate(tsDB, 350000, 1048576)
	if kept := svc.TokenUsageForSession(dbSessID); kept == nil || kept.TokensPerSecond != 145.1 || kept.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected non-DB usage_update to retain 145.1 tok/s, got %+v", kept)
	}

	// Compaction (step_type=23), image-gen (step_type=91), and <500ms steps are excluded without disturbing 145.1.
	compHex := makeStepMetaHex(3000, 0, 3001, 0, 3001, 0, 1000, 0, 5000, 0, "gen-comp", "claude-sonnet-4-6")
	imgHex := makeStepMetaHex(4000, 0, 4001, 0, 4001, 0, 1000, 0, 500, 0, "gen-img", "claude-sonnet-4-6")
	fastHex := makeStepMetaHex(5000, 0, 5000, 200_000_000, 5000, 200_000_000, 1000, 0, 100, 0, "gen-fast", "claude-sonnet-4-6")
	sqlExtra := fmt.Sprintf(
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (260, 23, 3, X'%s');\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (270, 91, 3, X'%s');\n"+
			"INSERT INTO steps (idx, step_type, status, metadata) VALUES (280, 15, 3, X'%s');\n",
		compHex, imgHex, fastHex,
	)
	if out, err := exec.Command("sqlite3", dbPath, sqlExtra).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert extra: %v (%s)", err, string(out))
	}
	drv.reconcileAntigravityTurnTokenUsage(tsDB, nil)
	if afterExcl := svc.TokenUsageForSession(dbSessID); afterExcl == nil || afterExcl.TokensPerSecond != 145.1 {
		t.Fatalf("expected excluded/fast steps to retain 145.1 tok/s, got %+v", afterExcl)
	}

	// Hydrate self-heal restores both breakdown and DB-derived TokensPerSecond when TokensPerSecond <= 0.
	win := int64(1048576)
	healed := drv.healAntigravityHydratedTokenUsage(
		agentproto.Session{ID: "sess-agy-heal"},
		threadID,
		&agentproto.TokenUsageSnapshot{
			TotalTokens:               318757,
			InputTokens:               318757,
			LastTurnTotalTokens:       318757,
			LastInputTokens:           318270,
			LastCachedInputTokens:     315731,
			LastOutputTokens:          487,
			LastReasoningOutputTokens: 88,
			ModelContextWindow:        &win,
		},
	)
	if healed == nil || healed.TokensPerSecond != 145.1 || healed.SpeedModel != "claude-sonnet-4-6" {
		t.Fatalf("expected hydrate self-heal to recover 145.1 tok/s from DB, got %+v", healed)
	}

	// Switching models resets the tracker cleanly so stale speed is cleared.
	switchHex := makeStepMetaHex(6000, 0, 6000, 100_000_000, 6000, 100_000_000, 1000, 0, 80, 0, "gen-switch", "gemini-2.5-pro")
	if out, err := exec.Command("sqlite3", dbPath, fmt.Sprintf("INSERT INTO steps (idx, step_type, status, metadata) VALUES (290, 15, 3, X'%s');", switchHex)).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert switch: %v (%s)", err, string(out))
	}
	drv.reconcileAntigravityTurnTokenUsage(tsDB, nil)
	if afterSwitch := svc.TokenUsageForSession(dbSessID); afterSwitch == nil || afterSwitch.TokensPerSecond != 0 || afterSwitch.SpeedModel != "gemini-2.5-pro" {
		t.Fatalf("expected model switch + <500ms step to clear stale 145.1 speed, got %+v", afterSwitch)
	}

	// Compaction step (step_type=23) with large pre-compaction tokens must not override smaller post-compaction usage_update.
	postCompHex := makeStepMetaHex(7000, 0, 7002, 0, 7002, 0, 250000, 0, 1000, 0, "gen-post-comp", "gemini-2.5-pro")
	if out, err := exec.Command("sqlite3", dbPath, fmt.Sprintf("INSERT INTO steps (idx, step_type, status, metadata) VALUES (300, 23, 3, X'%s');", postCompHex)).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 insert compaction step: %v (%s)", err, string(out))
	}
	drv.applyAntigravityUsageUpdate(tsDB, 4200, 1048576)
	if postComp := svc.TokenUsageForSession(dbSessID); postComp == nil || postComp.LastTurnTotalTokens != 4200 || postComp.LastInputTokens != 0 {
		t.Fatalf("expected post-compaction usage_update to keep bare LastTurnTotalTokens=4200, got %+v", postComp)
	}
}

func TestNeutralizeAntigravitySlashCommands(t *testing.T) {
	cmds := []string{"goal", "swarm", "plan", "grill-me", "compact"}
	const z = "/\u200b"

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "handoff log with /goal commands neutralized while paths untouched",
			in:   "Ended 13:25 /goal Keep CPU at zero\nbackward /goal resume\nbackward /goal clear\npath=/tmp/scratch/goal-render\nfile=/goal.go\ndir=/goal/sub\nurl=https://example.com/goal",
			want: "Ended 13:25 " + z + "goal Keep CPU at zero\nbackward " + z + "goal resume\nbackward " + z + "goal clear\npath=/tmp/scratch/goal-render\nfile=/goal.go\ndir=/goal/sub\nurl=https://example.com/goal",
		},
		{
			name: "prose CJK and backticked slash commands neutralized",
			in:   "我们现在的 /goal 和 `/swarm` 以及用/plan测试和 /grill-me 流程",
			want: "我们现在的 " + z + "goal 和 `" + z + "swarm` 以及用" + z + "plan测试和 " + z + "grill-me 流程",
		},
		{
			name: "relative paths and identifiers untouched",
			in:   "./goal ../plan foo_goal /goal_complete /goal-extra",
			want: "./goal ../plan foo_goal /goal_complete /goal-extra",
		},
		{
			name: "idempotent on already neutralized text",
			in:   "already " + z + "goal ok",
			want: "already " + z + "goal ok",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := neutralizeAntigravitySlashCommands(tc.in, cmds)
			if got != tc.want {
				t.Fatalf("neutralizeAntigravitySlashCommands:\ngot:  %q\nwant: %q", got, tc.want)
			}
			if tc.name != "idempotent on already neutralized text" {
				if restored := agentproto.RestoreNeutralizedAntigravitySlashCommands(got); restored != tc.in {
					t.Fatalf("restoreNeutralizedAntigravitySlashCommands:\ngot:  %q\nwant: %q", restored, tc.in)
				}
			}
		})
	}
}

func TestStripAntigravityControlComments(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "trailing GOAL_COMPLETE block stripped with trailing blank lines",
			in:   "已完成改动。\n\n如果需要我可以帮你安装到 `/Applications/Kong.app`。\n\n<!-- GOAL_COMPLETE -->\n",
			want: "已完成改动。\n\n如果需要我可以帮你安装到 `/Applications/Kong.app`。",
		},
		{
			name: "inline GOAL_CANCELLED and flexible spacing stripped",
			in:   "Cancelled as requested. <!--  goal_cancelled  -->",
			want: "Cancelled as requested.",
		},
		{
			name: "code spans and fenced code blocks preserved",
			in:   "Mention `<!-- GOAL_COMPLETE -->` inline.\n\n```html\n<!-- GOAL_COMPLETE -->\n```\n\n<!-- GOAL_COMPLETE -->",
			want: "Mention `<!-- GOAL_COMPLETE -->` inline.\n\n```html\n<!-- GOAL_COMPLETE -->\n```",
		},
		{
			name: "regular HTML comments untouched by control-comment stripper",
			in:   "Hello\n\n<!-- regular note -->\n\nWorld",
			want: "Hello\n\n<!-- regular note -->\n\nWorld",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripAntigravityControlComments(tc.in); got != tc.want {
				t.Fatalf("stripAntigravityControlComments:\ngot:  %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestAntigravityPromptNeutralizesHandoffSlashCommandsAndStripsGoalComplete(t *testing.T) {
	peer := newMockACPPeer(t)
	var (
		promptMu        sync.Mutex
		capturedPrompts []string
	)
	peer.promptHandler = func(conn *mockACPPeerConn, sessionID string, prompt []map[string]any) (string, error) {
		var b strings.Builder
		for _, blk := range prompt {
			if txt, _ := blk["text"].(string); txt != "" {
				b.WriteString(txt)
				b.WriteByte('\n')
			}
		}
		promptMu.Lock()
		capturedPrompts = append(capturedPrompts, b.String())
		turnIdx := len(capturedPrompts)
		promptMu.Unlock()
		if turnIdx == 1 {
			// Dynamically advertise a custom skill slash command for subsequent turns.
			conn.sendUpdate(sessionID, map[string]any{
				"sessionUpdate": "available_commands_update",
				"availableCommands": []map[string]any{
					{"name": "goal"},
					{"name": "plan"},
					{"name": "grill-me"},
					{"name": "custom-skill"},
				},
			})
		}
		conn.sendUpdate(sessionID, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "已完成验证。\n\n<!-- GOAL_COMPLETE -->"},
		})
		return "end_turn", nil
	}
	svc, stateDir := setupIsolatedAntigravityService(t, peer, nil)
	writeMockAntigravityToken(t, stateDir)

	proj, _, err := svc.AddProject("SlashSafeRepo", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Slash Safe Session",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	handoff := &agentproto.HandoffBundle{
		Kind:        "user_switch",
		Instruction: "Continue directly.",
		RecentCommands: []agentproto.CommandSummary{
			{ExitCode: 0, Command: "go test .", StderrTail: "Ended 13:25 /goal Keep CPU at zero\n/plan review\n/swarm status\n/tmp/scratch/goal-render"},
		},
	}
	userPrompt := "我们现在的 /goal 实现是全局通用的吗？可以用 /grill-me 聊聊"
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, userPrompt, agentproto.TurnOptions{
		Handoff: handoff,
	}); err != nil {
		t.Fatalf("StartTurnWithOptions turn 1: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hist := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
		if len(hist.Turns) > 0 && hist.Turns[0].Status == "completed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	promptMu.Lock()
	if len(capturedPrompts) < 1 {
		promptMu.Unlock()
		t.Fatal("expected turn 1 ACP prompt to be captured")
	}
	gotPrompt := capturedPrompts[0]
	promptMu.Unlock()

	// 1. Handoff /goal, /plan, /swarm and prose /goal must be neutralized; /grill-me in user prose and /tmp/scratch/goal-render stay intact.
	if strings.Contains(gotPrompt, " /goal ") || strings.Contains(gotPrompt, "\n/plan ") || strings.Contains(gotPrompt, "\n/swarm ") {
		t.Fatalf("expected handoff & reserved slash commands neutralized in ACP prompt, got:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "/\u200bgoal") || !strings.Contains(gotPrompt, "/\u200bplan") || !strings.Contains(gotPrompt, "/\u200bswarm") {
		t.Fatalf("expected zero-width neutralized slash commands in ACP prompt, got:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "/tmp/scratch/goal-render") {
		t.Fatalf("expected file path preserved in ACP prompt, got:\n%s", gotPrompt)
	}
	if !strings.Contains(gotPrompt, "可以用 /grill-me 聊聊") {
		t.Fatalf("expected non-reserved user slash command /grill-me preserved in user prompt, got:\n%s", gotPrompt)
	}

	// 2. Stored user turn preserves raw prompt, and stored assistant turn strips <!-- GOAL_COMPLETE -->.
	hist := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	if len(hist.Turns) != 1 {
		t.Fatalf("expected 1 persisted turn, got %d", len(hist.Turns))
	}
	var gotUser, gotAssistant string
	for _, it := range hist.Turns[0].Items {
		if it.Kind == "user" {
			gotUser = it.Text
		}
		if it.Kind == "assistant" {
			gotAssistant = it.Text
		}
	}
	if gotUser != userPrompt {
		t.Fatalf("persisted user text = %q, want %q", gotUser, userPrompt)
	}
	if gotAssistant != "已完成验证。" {
		t.Fatalf("persisted assistant text = %q, want %q", gotAssistant, "已完成验证。")
	}

	// 3. Turn 2 verifies dynamically advertised slash commands (/custom-skill) are also neutralized in injected context.
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "继续检查", agentproto.TurnOptions{
		AppendContext: []string{"Previous trace mentioned /custom-skill and /goal."},
	}); err != nil {
		t.Fatalf("StartTurnWithOptions turn 2: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		hist2 := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
		if len(hist2.Turns) >= 2 && hist2.Turns[1].Status == "completed" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	promptMu.Lock()
	var gotPrompt2 string
	if len(capturedPrompts) >= 2 {
		gotPrompt2 = capturedPrompts[1]
	}
	promptMu.Unlock()
	if !strings.Contains(gotPrompt2, "/\u200bcustom-skill") || strings.Contains(gotPrompt2, " /custom-skill ") {
		t.Fatalf("expected dynamically advertised /custom-skill neutralized in AppendContext, got:\n%s", gotPrompt2)
	}
}
