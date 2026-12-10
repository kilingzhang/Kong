//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/resourcediag"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agySTDOUTAuthPrefix   = "Open the following link to authenticate the ACP server:"
	agySTDERRAuthMarker   = "__KONG_AGY_AUTH_URL__"
	agyMaxJSONRPCLine     = 16 * 1024 * 1024
	agyMaxAuthURLLen      = 16_384
	agySignInRequiredText = "Sign in to Antigravity in Settings before you continue."
)

var agySignInRequiredErr = errors.New(agySignInRequiredText)

type agyRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *agyRPCError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return fmt.Sprintf("ACP error %d", e.Code)
}

func isAntigravityAuthRequiredError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, agySignInRequiredErr) {
		return true
	}
	var rpcErr *agyRPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		if rpcErr.Code == -32000 {
			return true
		}
		lower := strings.ToLower(rpcErr.Message)
		if strings.Contains(lower, "authentication required") ||
			strings.Contains(lower, "not authenticated") ||
			strings.Contains(lower, "unauthenticated") ||
			strings.Contains(lower, "sign in") {
			return true
		}
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "authentication required") ||
		strings.Contains(lower, "not authenticated") ||
		strings.Contains(lower, "sign in to antigravity") ||
		strings.Contains(lower, "oauth token")
}

type agyInitResult struct {
	ProtocolVersion   int `json:"protocolVersion"`
	AgentCapabilities struct {
		LoadSession        bool `json:"loadSession"`
		PromptCapabilities struct {
			Image           bool `json:"image"`
			Audio           bool `json:"audio"`
			EmbeddedContext bool `json:"embeddedContext"`
		} `json:"promptCapabilities"`
		MCPCapabilities struct {
			Stdio bool `json:"stdio"`
			HTTP  bool `json:"http"`
			SSE   bool `json:"sse"`
			ACP   bool `json:"acp"`
		} `json:"mcpCapabilities"`
		SessionCapabilities struct {
			Resume map[string]any `json:"resume"`
			Fork   map[string]any `json:"fork"`
			List   map[string]any `json:"list"`
		} `json:"sessionCapabilities"`
		Auth *struct {
			Logout map[string]any `json:"logout"`
		} `json:"auth,omitempty"`
		Meta map[string]any `json:"_meta"`
	} `json:"agentCapabilities"`
	Capabilities *struct {
		Session *struct {
			Resume any `json:"resume,omitempty"`
			Fork   any `json:"fork,omitempty"`
			Load   any `json:"load,omitempty"`
			Prompt *struct {
				Image           any `json:"image"`
				Audio           any `json:"audio"`
				EmbeddedContext any `json:"embeddedContext"`
			} `json:"prompt,omitempty"`
			MCP *struct {
				Stdio any `json:"stdio"`
				HTTP  any `json:"http"`
				SSE   any `json:"sse"`
				ACP   any `json:"acp"`
			} `json:"mcp,omitempty"`
		} `json:"session,omitempty"`
		Meta map[string]any `json:"_meta,omitempty"`
	} `json:"capabilities,omitempty"`
	AgentInfo struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
	Info *struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"info,omitempty"`
	AuthMethods []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"authMethods"`
}

type agyConfigChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type agyConfigOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type"`
	CurrentValue string          `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

func (o agyConfigOption) choices() []agyConfigChoice {
	if len(o.Options) == 0 {
		return nil
	}
	var rawEntries []map[string]json.RawMessage
	if err := json.Unmarshal(o.Options, &rawEntries); err != nil {
		return nil
	}
	var out []agyConfigChoice
	for _, entry := range rawEntries {
		if _, hasVal := entry["value"]; hasVal {
			var c agyConfigChoice
			b, _ := json.Marshal(entry)
			if json.Unmarshal(b, &c) == nil && strings.TrimSpace(c.Value) != "" {
				out = append(out, c)
			}
			continue
		}
		if nestedRaw, hasNested := entry["options"]; hasNested {
			var nested []agyConfigChoice
			if json.Unmarshal(nestedRaw, &nested) == nil {
				for _, c := range nested {
					if strings.TrimSpace(c.Value) != "" {
						out = append(out, c)
					}
				}
			}
		}
	}
	return out
}

type agySessionResult struct {
	SessionID     string            `json:"sessionId"`
	ConfigOptions []agyConfigOption `json:"configOptions,omitempty"`
	Modes         *struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"availableModes"`
	} `json:"modes,omitempty"`
}

type agySetConfigResult struct {
	ConfigOptions []agyConfigOption `json:"configOptions,omitempty"`
}

type agyPromptUsage struct {
	InputTokens       int64 `json:"inputTokens,omitempty"`
	OutputTokens      int64 `json:"outputTokens,omitempty"`
	CachedReadTokens  int64 `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int64 `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int64 `json:"thoughtTokens,omitempty"`
	TotalTokens       int64 `json:"totalTokens,omitempty"`
}

type agyPromptResult struct {
	StopReason string          `json:"stopReason"`
	Usage      *agyPromptUsage `json:"usage,omitempty"`
}

type agySessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type agyPermissionOption struct {
	OptionID string         `json:"optionId"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Meta     map[string]any `json:"_meta,omitempty"`
}

type agyPermToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	Content    json.RawMessage `json:"content,omitempty"`
	Locations  []struct {
		Path string `json:"path"`
		Line *int   `json:"line,omitempty"`
	} `json:"locations,omitempty"`
}

type agyPermissionRequest struct {
	SessionID string                `json:"sessionId"`
	ToolCall  agyPermToolCall       `json:"toolCall"`
	Options   []agyPermissionOption `json:"options"`
}

type agyElicitationRequest struct {
	SessionID       string          `json:"sessionId,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Message         string          `json:"message"`
	ElicitationID   string          `json:"elicitationId,omitempty"`
	URL             string          `json:"url,omitempty"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
	Meta            map[string]any  `json:"_meta,omitempty"`
}

type agyReadTextFileRequest struct {
	SessionID string `json:"sessionId,omitempty"`
	Path      string `json:"path"`
	Line      *int   `json:"line,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

type agyReadTextFileResponse struct {
	Content string `json:"content"`
}

type agyACPClientOptions struct {
	Spec            agentproto.AntigravitySpawnSpec
	ResourceEvent   func(resourcediag.Event)
	ClientVersion   string
	RuntimeVersion  string
	ClientFileReads bool
	ReleaseLease    func()
	ConnFactory     agentproto.AntigravityConnFactory
	OnAuthURL       func(authURL, redirectURI, state string)
	OnSessionUpdate func(agySessionNotification)
	OnPermission    func(ctx context.Context, req agyPermissionRequest) (any, error)
	OnElicitation   func(ctx context.Context, req agyElicitationRequest) (any, error)
	OnReadTextFile  func(ctx context.Context, req agyReadTextFileRequest) (agyReadTextFileResponse, error)
	OnDisconnected  func(err error)
}

type agyPendingCall struct {
	ch chan agyCallReply
}

type agyCallReply struct {
	result json.RawMessage
	err    error
}

type agyNotifQueueItem struct {
	notif  agySessionNotification
	syncCh chan struct{}
}

type agyACPClient struct {
	spec            agentproto.AntigravitySpawnSpec
	pipes           agentproto.AntigravityStdioPipes
	releaseLease    func()
	stderrTail      *agentsvc.StderrTail
	initRes         agyInitResult
	isV2Wire        bool
	binaryPath      string
	runtimeVersion  string
	writeMu         sync.Mutex
	mu              sync.Mutex
	closed          bool
	closeErr        error
	nextID          atomic.Int64
	pending         map[int64]*agyPendingCall
	emittedURLs     map[string]bool
	reqCtx          context.Context
	reqCancel       context.CancelFunc
	notifQueue      agyNotifQueueState
	onAuthURL       func(authURL, redirectURI, state string)
	onSessionUpdate func(agySessionNotification)
	onPermission    func(ctx context.Context, req agyPermissionRequest) (any, error)
	onElicitation   func(ctx context.Context, req agyElicitationRequest) (any, error)
	onReadTextFile  func(ctx context.Context, req agyReadTextFileRequest) (agyReadTextFileResponse, error)
	onDisconnected  func(err error)
}

type agyNotifQueueState struct {
	notifMu     sync.Mutex
	notifClosed bool
	notifCh     chan agyNotifQueueItem
	notifDone   chan struct{}
	doneCh      chan struct{}
}

func startAntigravityACPClient(ctx context.Context, opts agyACPClientOptions) (*agyACPClient, error) {
	var pipes agentproto.AntigravityStdioPipes
	var err error
	if opts.ConnFactory != nil {
		pipes, err = opts.ConnFactory(ctx, opts.Spec)
	} else {
		pipes, err = spawnAntigravityStdioProcess(opts.Spec)
	}
	if err != nil {
		if opts.ReleaseLease != nil {
			opts.ReleaseLease()
		}
		return nil, err
	}
	pipes.Wait = agentsvc.TrackResourceProcess(opts.ResourceEvent, agentproto.EngineAntigravity, "", pipes.PID, pipes.Wait)

	reqCtx, reqCancel := context.WithCancel(context.Background())
	c := &agyACPClient{
		spec:            opts.Spec,
		pipes:           pipes,
		releaseLease:    opts.ReleaseLease,
		stderrTail:      agentsvc.NewStderrTail(16 * 1024),
		binaryPath:      opts.Spec.ExecutablePath,
		runtimeVersion:  agentsvc.FirstNonEmptyString(opts.RuntimeVersion, pipes.ServerVersion),
		pending:         make(map[int64]*agyPendingCall),
		emittedURLs:     make(map[string]bool),
		reqCtx:          reqCtx,
		reqCancel:       reqCancel,
		onAuthURL:       opts.OnAuthURL,
		onSessionUpdate: opts.OnSessionUpdate,
		onPermission:    opts.OnPermission,
		onElicitation:   opts.OnElicitation,
		onReadTextFile:  opts.OnReadTextFile,
		onDisconnected:  opts.OnDisconnected,
		notifQueue: agyNotifQueueState{
			notifCh:   make(chan agyNotifQueueItem, 512),
			notifDone: make(chan struct{}),
			doneCh:    make(chan struct{}),
		},
	}

	go c.runNotifLoop()
	go c.readStderrLoop()
	go c.readStdoutLoop()

	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	clientInfo := antigravityClientInfo(opts.ClientVersion)
	readTextFile := opts.ClientFileReads && normalizeAntigravityVersionString(c.runtimeVersion) != "1.4.5"
	elicitationCap := map[string]any{
		"form": map[string]any{},
		"url":  map[string]any{},
	}
	initParams := map[string]any{
		"protocolVersion": 2,
		"info":            clientInfo,
		"capabilities": map[string]any{
			"elicitation": elicitationCap,
		},
		"clientCapabilities": map[string]any{
			"fs": map[string]any{
				"readTextFile":  readTextFile,
				"writeTextFile": false,
			},
			"terminal": false,
			"session": map[string]any{
				"notices":    map[string]any{},
				"compaction": map[string]any{},
			},
			"elicitation": elicitationCap,
		},
		"clientInfo": clientInfo,
	}
	var initRes agyInitResult
	if err := c.Call(initCtx, "initialize", initParams, &initRes); err != nil {
		stderrMsg := strings.TrimSpace(c.stderrTail.Tail())
		_ = c.Close()
		if stderrMsg != "" {
			return nil, fmt.Errorf("antigravity ACP initialize failed: %w (%s)", err, agentsvc.FormatStderrExcerpt(stderrMsg, 240))
		}
		return nil, fmt.Errorf("antigravity ACP initialize failed: %w", err)
	}
	c.initRes = initRes
	c.isV2Wire = initRes.Info != nil
	if initRes.Info != nil && initRes.AgentInfo.Name == "" {
		c.initRes.AgentInfo.Name = initRes.Info.Name
		c.initRes.AgentInfo.Version = initRes.Info.Version
	}
	if initRes.Capabilities != nil {
		if len(initRes.Capabilities.Meta) > 0 && len(c.initRes.AgentCapabilities.Meta) == 0 {
			c.initRes.AgentCapabilities.Meta = initRes.Capabilities.Meta
		}
	}
	if initRes.Capabilities != nil && initRes.Capabilities.Session != nil {
		sessCap := initRes.Capabilities.Session
		if sessCap.Resume != nil && c.initRes.AgentCapabilities.SessionCapabilities.Resume == nil {
			c.initRes.AgentCapabilities.SessionCapabilities.Resume = map[string]any{}
		}
		if sessCap.Fork != nil && c.initRes.AgentCapabilities.SessionCapabilities.Fork == nil {
			c.initRes.AgentCapabilities.SessionCapabilities.Fork = map[string]any{}
		}
		if sessCap.Load != nil {
			c.initRes.AgentCapabilities.LoadSession = true
		}
		if sessCap.Prompt != nil {
			if sessCap.Prompt.Image != nil {
				c.initRes.AgentCapabilities.PromptCapabilities.Image = true
			}
			if sessCap.Prompt.Audio != nil {
				c.initRes.AgentCapabilities.PromptCapabilities.Audio = true
			}
			if sessCap.Prompt.EmbeddedContext != nil {
				c.initRes.AgentCapabilities.PromptCapabilities.EmbeddedContext = true
			}
		}
		if sessCap.MCP != nil {
			if sessCap.MCP.Stdio != nil {
				c.initRes.AgentCapabilities.MCPCapabilities.Stdio = true
			}
			if sessCap.MCP.HTTP != nil {
				c.initRes.AgentCapabilities.MCPCapabilities.HTTP = true
			}
			if sessCap.MCP.SSE != nil {
				c.initRes.AgentCapabilities.MCPCapabilities.SSE = true
			}
			if sessCap.MCP.ACP != nil {
				c.initRes.AgentCapabilities.MCPCapabilities.ACP = true
			}
		}
	}
	if v := normalizeAntigravityVersionString(c.initRes.AgentInfo.Version); v != "" {
		c.runtimeVersion = v
	} else if pipes.ServerVersion != "" {
		c.runtimeVersion = pipes.ServerVersion
	}
	if err := validateAntigravityRuntimeVersion(c.runtimeVersion); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func spawnAntigravityStdioProcess(spec agentproto.AntigravitySpawnSpec) (agentproto.AntigravityStdioPipes, error) {
	cmd := exec.Command(spec.ExecutablePath, spec.Args...)
	agentsvc.SetProcessGroup(cmd)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	cmd.Env = spec.Env
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return agentproto.AntigravityStdioPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return agentproto.AntigravityStdioPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return agentproto.AntigravityStdioPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		return agentproto.AntigravityStdioPipes{}, err
	}
	return agentproto.AntigravityStdioPipes{
		PID:    cmd.Process.Pid,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   cmd.Wait,
		Kill: func() error {
			if cmd.Process == nil {
				return nil
			}
			pid := cmd.Process.Pid
			_ = agentsvc.KillProcessGroup(pid, 250*time.Millisecond)
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return err
			}
			return nil
		},
	}, nil
}

func antigravityClientInfo(clientVer string) map[string]any {
	if strings.TrimSpace(clientVer) == "" {
		clientVer = "0.2.12"
	}
	return map[string]any{
		"name":    "kong",
		"title":   "Kong",
		"version": clientVer,
	}
}

// validateAntigravityRuntimeVersion rejects runtimes below 1.5.1 (including 1.5.0),
// which only serve allowlisted editors and must not be bypassed by impersonating another client.
func validateAntigravityRuntimeVersion(runtimeVer string) error {
	norm := normalizeAntigravityVersionString(runtimeVer)
	if norm == "" {
		return nil
	}
	sv, ok := agentproto.ParseSemverToken(norm)
	if !ok || !sv.Known {
		return nil
	}
	if !sv.AtLeast(1, 5, 1) {
		return antigravityIncompatibleVersionError(sv.Raw)
	}
	return nil
}

func antigravityIncompatibleVersionError(version string) error {
	v := strings.TrimSpace(version)
	if v == "" {
		v = "1.5.0"
	}
	return fmt.Errorf("Antigravity %s only serves allowlisted editors, not Kong. Update Antigravity CLI to 1.5.1 or newer, then retry.", v)
}

func writeAntigravityBrowserCaptureScript(tmpDir string) (string, error) {
	return writeAntigravityBrowserCaptureScriptWithFile(tmpDir, "")
}

func writeAntigravityBrowserCaptureScriptWithFile(tmpDir, captureFile string) (string, error) {
	if err := os.MkdirAll(tmpDir, 0700); err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		p := filepath.Join(tmpDir, "kong-agy-browser.cmd")
		var b strings.Builder
		b.WriteString("@echo off\r\n")
		if captureFile != "" {
			b.WriteString("echo %~1>\"" + captureFile + "\"\r\n")
		}
		b.WriteString("echo " + agySTDERRAuthMarker + "%~1 1>&2\r\nexit /b 0\r\n")
		if err := os.WriteFile(p, []byte(b.String()), 0600); err != nil {
			return "", err
		}
		return p, nil
	}
	p := filepath.Join(tmpDir, "kong-agy-browser.sh")
	var b strings.Builder
	b.WriteString("#!/bin/sh\nurl=\"$1\"\n")
	if captureFile != "" {
		quotedCap := agentsvc.ShellSingleQuote(captureFile)
		quotedTmp := agentsvc.ShellSingleQuote(captureFile + ".tmp")
		b.WriteString("printf '%s\\n' \"$url\" > " + quotedTmp + " && mv -f " + quotedTmp + " " + quotedCap + "\n")
	}
	b.WriteString("printf '" + agySTDERRAuthMarker + "%s\\n' \"$url\" >&2\nexit 0\n")
	if err := os.WriteFile(p, []byte(b.String()), 0700); err != nil {
		return "", err
	}
	return p, nil
}

// installAntigravityLoginBrowserShim intercepts OAuth URL browser launches from both
// native Go `agy` CLI (`open` on macOS / `xdg-open` on Linux, which ignore $BROWSER and discard stderr)
// and older Python harnesses (`$BROWSER`), writing the captured Google OAuth URL atomically to a file.
// Only used on disposable interactive login processes; never applied to coding sessions.
func installAntigravityLoginBrowserLauncher(spec *agentproto.AntigravitySpawnSpec) (string, error) {
	if spec == nil || spec.TmpDir == "" {
		return "", nil
	}
	captureFile := filepath.Join(spec.TmpDir, "auth_url.txt")
	browserScript, err := writeAntigravityBrowserCaptureScriptWithFile(spec.TmpDir, captureFile)
	if err != nil {
		return "", err
	}
	spec.Env = agentsvc.ReplaceOrSetEnv(spec.Env, "BROWSER", browserScript)

	if runtime.GOOS == "windows" {
		return captureFile, nil
	}
	shimDir := filepath.Join(spec.TmpDir, "browser-shim")
	if err := os.MkdirAll(shimDir, 0700); err != nil {
		return "", err
	}
	quotedCap := agentsvc.ShellSingleQuote(captureFile)
	quotedTmp := agentsvc.ShellSingleQuote(captureFile + ".tmp")

	writeShim := func(name, realBin string) error {
		script := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    https://accounts.google.com/o/oauth2/*)
      printf '%%s\n' "$arg" > %s && mv -f %s %s
      printf '%s%%s\n' "$arg" >&2
      exit 0
      ;;
  esac
done
if [ -x %s ]; then
  exec %s "$@"
fi
exit 0
`, quotedTmp, quotedTmp, quotedCap, agySTDERRAuthMarker, agentsvc.ShellSingleQuote(realBin), agentsvc.ShellSingleQuote(realBin))
		return os.WriteFile(filepath.Join(shimDir, name), []byte(script), 0700)
	}

	if runtime.GOOS == "windows" {
		// Windows does not use POSIX open/xdg-open shell shims; rely on stderr/URL output.
		return captureFile, nil
	}
	if runtime.GOOS == "darwin" {
		if err := writeShim("open", "/usr/bin/open"); err != nil {
			return "", err
		}
	} else {
		realXDG := "/usr/bin/xdg-open"
		if p, lookErr := exec.LookPath("xdg-open"); lookErr == nil && p != "" {
			realXDG = p
		}
		if err := writeShim("xdg-open", realXDG); err != nil {
			return "", err
		}
	}

	hasPath := false
	for _, kv := range spec.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "PATH") && strings.TrimSpace(v) != "" {
			hasPath = true
			break
		}
	}
	if hasPath {
		spec.Env = agentsvc.PrependPathToEnv(spec.Env, shimDir)
	} else {
		spec.Env = agentsvc.PrependPathToEnv(spec.Env, shimDir, "/usr/bin", "/bin")
	}
	return captureFile, nil
}

func containsAnyWhitespace(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n', '\v', '\f':
			return true
		}
	}
	return false
}

func isAntigravityLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost"
}

func parseGoogleOAuthAuthorizationURL(raw string) (cleanURL, redirectURI, state string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > agyMaxAuthURLLen || containsAnyWhitespace(trimmed) {
		return "", "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host != "accounts.google.com" || u.User != nil || u.Fragment != "" {
		return "", "", "", false
	}
	if u.Path != "/o/oauth2/v2/auth" && u.Path != "/o/oauth2/auth" {
		return "", "", "", false
	}
	q := u.Query()
	if len(q["response_type"]) != 1 || q.Get("response_type") != "code" || strings.TrimSpace(q.Get("client_id")) == "" {
		return "", "", "", false
	}
	if len(q["state"]) != 1 || len(q["redirect_uri"]) != 1 {
		return "", "", "", false
	}
	st := q.Get("state")
	redir := q.Get("redirect_uri")
	if st == "" || len(st) > 512 || containsAnyWhitespace(st) || redir == "" {
		return "", "", "", false
	}
	ru, err := url.Parse(redir)
	if err != nil || ru.Scheme != "http" || ru.User != nil || ru.RawQuery != "" || ru.Fragment != "" {
		return "", "", "", false
	}
	if !isAntigravityLoopbackHost(ru.Hostname()) || (ru.Path != "/" && ru.Path != "" && ru.Path != "/auth/callback") {
		return "", "", "", false
	}
	portStr := ru.Port()
	if portStr == "" || portStr[0] == '0' {
		return "", "", "", false
	}
	portNum := 0
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return "", "", "", false
		}
		portNum = portNum*10 + int(portStr[i]-'0')
	}
	if portNum < 1024 || portNum > 65535 {
		return "", "", "", false
	}
	return trimmed, redir, st, true
}

func validateAntigravityLoopbackCallbackURL(rawCallback, expectedRedirectURI, expectedState string) (string, error) {
	trimmed := strings.TrimSpace(rawCallback)
	if trimmed == "" {
		return "", errors.New("callback URL is required")
	}
	if len(trimmed) > agyMaxAuthURLLen {
		return "", errors.New("the sign-in response URL is too long")
	}
	cb, err := url.Parse(trimmed)
	if err != nil || cb.Scheme != "http" || cb.User != nil || cb.Fragment != "" {
		return "", errors.New("paste the complete redirect URL from the Google sign-in page")
	}
	if !isAntigravityLoopbackHost(cb.Hostname()) {
		return "", errors.New("this redirect URL does not belong to the current sign-in")
	}
	if cb.Port() == "" {
		return "", errors.New("callback URL is missing the local callback port")
	}
	q := cb.Query()
	states := q["state"]
	if len(states) != 1 || states[0] == "" || (expectedState != "" && states[0] != expectedState) {
		return "", errors.New("this redirect URL does not belong to the current sign-in")
	}
	codes := q["code"]
	errs := q["error"]
	validCodeOnly := len(codes) == 1 && codes[0] != "" && len(errs) == 0
	validErrOnly := len(errs) == 1 && errs[0] != "" && len(codes) == 0
	if !validCodeOnly && !validErrOnly {
		return "", errors.New("the redirect URL must contain one Google sign-in response")
	}
	issuers := q["iss"]
	if len(issuers) > 1 || (len(issuers) == 1 && issuers[0] != "https://accounts.google.com") {
		return "", errors.New("the redirect URL is not a Google sign-in response")
	}
	if expectedRedirectURI != "" {
		exp, pErr := url.Parse(expectedRedirectURI)
		if pErr != nil {
			return "", errors.New("invalid active sign-in redirect URI")
		}
		expPath := exp.Path
		if expPath == "" {
			expPath = "/"
		}
		cbPath := cb.Path
		if cbPath == "" {
			cbPath = "/"
		}
		if cb.Port() != exp.Port() || cbPath != expPath {
			return "", errors.New("this redirect URL does not belong to the current sign-in")
		}
		// Forward using the exact host/port expected by the listener.
		cb.Host = exp.Host
	}
	return cb.String(), nil
}
