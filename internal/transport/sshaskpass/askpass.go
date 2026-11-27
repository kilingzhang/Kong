package sshaskpass

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	EnvInternalMode = "KONG_INTERNAL_MODE"
	EnvAskpassSock  = "KONG_ASKPASS_SOCK"
	EnvAskpassToken = "KONG_ASKPASS_TOKEN"
	EnvAskpassHost  = "KONG_ASKPASS_HOST"

	KindHostKeyNew     = "host_key_new"
	KindHostKeyChanged = "host_key_changed"
	KindPassphrase     = "passphrase"
	KindPassword       = "password"
	KindOTP            = "otp"
	KindFIDOTouch      = "fido_touch"
)

var (
	reFingerprint    = regexp.MustCompile(`(SHA256:[A-Za-z0-9+/=]+|MD5:[0-9a-f:]+)`)
	reKeyType        = regexp.MustCompile(`\b(ED25519-SK|ECDSA-SK|ED25519|ECDSA|RSA|DSA)\b`)
	reConnectHost    = regexp.MustCompile(`(?i)authenticity of host '([^' ]+)(?: \([^']*\))?'`)
	rePassphrasePath = regexp.MustCompile(`(?i)passphrase for (?:key )?'([^']+)'`)
	rePasswordTarget = regexp.MustCompile(`(?i)\(?([^()\s]+@[^()\s:'"]+)\)?'s password`)
	reKnownHostsLine = regexp.MustCompile(`(?i)Offending [^\s]+ key in ((?:[A-Za-z]:)?[^\s:]+:\d+)`)
)

// Prompt describes a structured interactive SSH prompt rendered as a native UI card.
type Prompt struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"` // one of Kind*
	HostLabel      string `json:"host_label,omitempty"`
	RawPrompt      string `json:"raw_prompt"`
	Host           string `json:"host,omitempty"`
	KeyType        string `json:"key_type,omitempty"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	KeyPath        string `json:"key_path,omitempty"`
	KnownHostsLine string `json:"known_hosts_line,omitempty"`
	Secret         bool   `json:"secret"`
	TouchOnly      bool   `json:"touch_only,omitempty"`
}

// Response carries the user's answer (or cancellation) back to the waiting OpenSSH askpass child.
type Response struct {
	Value    string `json:"value"`
	Canceled bool   `json:"canceled,omitempty"`
}

// PromptHandler handles an interactive SSH prompt (e.g. via Desktop UI card or terminal prompt).
// When ctx is canceled (for example SSH exited or timed out), the handler must dismiss the card.
type PromptHandler func(ctx context.Context, p Prompt) (Response, error)

// ClassifyPrompt maps raw OpenSSH prompt text into one of the 6 structured Prompt kinds.
func ClassifyPrompt(raw, hostLabel string) Prompt {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	p := Prompt{
		ID:        "sshprompt:" + randHex(8),
		HostLabel: strings.TrimSpace(hostLabel),
		RawPrompt: trimmed,
	}

	if m := reFingerprint.FindString(trimmed); m != "" {
		p.Fingerprint = m
	}
	if m := reKeyType.FindString(trimmed); m != "" {
		p.KeyType = m
	}

	switch {
	case strings.Contains(lower, "remote host identification has changed") ||
		strings.Contains(lower, "offending") && strings.Contains(lower, "key in") ||
		strings.Contains(lower, "host key verification failed"):
		p.Kind = KindHostKeyChanged
		p.Secret = false
		if m := reKnownHostsLine.FindStringSubmatch(trimmed); len(m) == 2 {
			p.KnownHostsLine = m[1]
		}

	case strings.Contains(lower, "are you sure you want to continue connecting") ||
		strings.Contains(lower, "authenticity of host"):
		p.Kind = KindHostKeyNew
		p.Secret = false
		if m := reConnectHost.FindStringSubmatch(trimmed); len(m) == 2 {
			p.Host = m[1]
		}

	case strings.Contains(lower, "confirm user presence") ||
		strings.Contains(lower, "touch your security key") ||
		strings.Contains(lower, "sign_and_send_pubkey") && strings.Contains(lower, "sk"):
		p.Kind = KindFIDOTouch
		p.Secret = false
		p.TouchOnly = true

	case strings.Contains(lower, "pin for authenticator") ||
		(strings.Contains(lower, "enter pin") && (strings.Contains(lower, "sk") || strings.Contains(lower, "fido") || strings.Contains(lower, "security key"))):
		p.Kind = KindFIDOTouch
		p.Secret = true
		p.TouchOnly = false

	case strings.Contains(lower, "passphrase"):
		p.Kind = KindPassphrase
		p.Secret = true
		if m := rePassphrasePath.FindStringSubmatch(trimmed); len(m) == 2 {
			p.KeyPath = m[1]
		}

	case strings.Contains(lower, "verification code") ||
		strings.Contains(lower, "one-time") ||
		strings.Contains(lower, "otp") ||
		strings.Contains(lower, "authenticator code") ||
		strings.Contains(lower, "two-factor") ||
		strings.Contains(lower, "2fa") ||
		strings.Contains(lower, "passcode"):
		p.Kind = KindOTP
		p.Secret = true

	default:
		p.Kind = KindPassword
		p.Secret = true
		if m := rePasswordTarget.FindStringSubmatch(trimmed); len(m) == 2 {
			p.Host = m[1]
		}
	}

	if p.Host == "" && p.HostLabel != "" {
		p.Host = p.HostLabel
	}
	return p
}

// Broker hosts a private `0600` Unix domain socket that receives prompts from
// OpenSSH `SSH_ASKPASS` child invocations and routes them to a PromptHandler.
type Broker struct {
	dir        string
	sockPath   string
	token      string
	helperExe  string
	handler    PromptHandler
	httpServer *http.Server
	ln         net.Listener

	closeOnce sync.Once
	closedCh  chan struct{}
}

// NewBroker starts an isolated `0600` askpass IPC broker in `/tmp/kong-ask-*`.
func NewBroker(helperExe string, handler PromptHandler) (*Broker, error) {
	if handler == nil {
		return nil, errors.New("askpass PromptHandler is required")
	}
	if strings.TrimSpace(helperExe) == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		helperExe = exe
	}
	tempRoot := "/tmp"
	if runtime.GOOS == "windows" {
		tempRoot = ""
	}
	dir, err := os.MkdirTemp(tempRoot, "kong-ask-*")
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0700); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}
	sockPath := filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(sockPath, 0600); err != nil {
			_ = ln.Close()
			_ = os.RemoveAll(dir)
			return nil, err
		}
	}

	b := &Broker{
		dir:       dir,
		sockPath:  sockPath,
		token:     randHex(32),
		helperExe: helperExe,
		handler:   handler,
		ln:        ln,
		closedCh:  make(chan struct{}),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/prompt", b.handlePromptHTTP)
	b.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = b.httpServer.Serve(ln)
	}()
	return b, nil
}

// SocketPath returns the `0600` Unix socket path for this broker.
func (b *Broker) SocketPath() string { return b.sockPath }

// Token returns the per-broker authentication secret.
func (b *Broker) Token() string { return b.token }

// Env returns environment variables (`SSH_ASKPASS`, `SSH_ASKPASS_REQUIRE=force`, etc.)
// to attach to an OpenSSH child process for `hostLabel`.
func (b *Broker) Env(base []string, hostLabel string) []string {
	filtered := make([]string, 0, len(base)+6)
	skipPrefixes := []string{
		"SSH_ASKPASS=",
		"SSH_ASKPASS_REQUIRE=",
		"DISPLAY=",
		EnvInternalMode + "=",
		EnvAskpassSock + "=",
		EnvAskpassToken + "=",
		EnvAskpassHost + "=",
	}
	for _, kv := range base {
		skip := false
		for _, pfx := range skipPrefixes {
			if strings.HasPrefix(kv, pfx) {
				skip = true
				break
			}
		}
		if !skip {
			filtered = append(filtered, kv)
		}
	}
	return append(filtered,
		"SSH_ASKPASS="+b.helperExe,
		"SSH_ASKPASS_REQUIRE=force",
		"DISPLAY=kong:0",
		EnvInternalMode+"=askpass",
		EnvAskpassSock+"="+b.sockPath,
		EnvAskpassToken+"="+b.token,
		EnvAskpassHost+"="+hostLabel,
	)
}

// Close shuts down the askpass listener, cancels any in-flight prompts, and removes `/tmp/kong-ask-*`.
func (b *Broker) Close() error {
	b.closeOnce.Do(func() {
		close(b.closedCh)
		if b.httpServer != nil {
			_ = b.httpServer.Close()
		}
		if b.ln != nil {
			_ = b.ln.Close()
		}
		if b.dir != "" {
			_ = os.RemoveAll(b.dir)
		}
	})
	return nil
}

type askpassWireRequest struct {
	RawPrompt string `json:"raw_prompt"`
	HostLabel string `json:"host_label,omitempty"`
}

func (b *Broker) handlePromptHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gotTok := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if subtle.ConstantTimeCompare([]byte(gotTok), []byte(b.token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req askpassWireRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	prompt := ClassifyPrompt(req.RawPrompt, req.HostLabel)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	go func() {
		select {
		case <-b.closedCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	resp, err := b.handler(ctx, prompt)
	if err != nil {
		resp = Response{Canceled: true}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// RunHelperClient executes the `SSH_ASKPASS` helper process: connects to `KONG_ASKPASS_SOCK`,
// sends the prompt string from `args`, prints the user's answer to stdout, and exits 0 (or 1 on cancel).
func RunHelperClient(args []string, out io.Writer, errOut io.Writer) int {
	sockPath := strings.TrimSpace(os.Getenv(EnvAskpassSock))
	token := strings.TrimSpace(os.Getenv(EnvAskpassToken))
	hostLabel := strings.TrimSpace(os.Getenv(EnvAskpassHost))
	if sockPath == "" || token == "" {
		fmt.Fprintln(errOut, "kong askpass: missing KONG_ASKPASS_SOCK or KONG_ASKPASS_TOKEN")
		return 1
	}

	rawPrompt := strings.Join(args, " ")
	body, _ := json.Marshal(askpassWireRequest{
		RawPrompt: rawPrompt,
		HostLabel: hostLabel,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	hc := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(dCtx, "unix", sockPath)
			},
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/prompt", strings.NewReader(string(body)))
	if err != nil {
		return 1
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	httpResp, err := hc.Do(req)
	if err != nil {
		fmt.Fprintf(errOut, "kong askpass: %v\n", err)
		return 1
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		return 1
	}
	var resp Response
	if err := json.NewDecoder(httpResp.Body).Decode(&resp); err != nil || resp.Canceled {
		return 1
	}
	fmt.Fprintln(out, resp.Value)
	return 0
}

func randHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
