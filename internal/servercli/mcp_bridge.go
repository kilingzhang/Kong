//go:build !ios && !android

package servercli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// DefaultMCPBridgeTokenEnv is the default environment variable carrying the Bearer token
	// so credentials stay out of process argv.
	DefaultMCPBridgeTokenEnv = "KONG_MCP_TOKEN"

	mcpBridgeMaxLineBytes   = 16 * 1024 * 1024
	mcpBridgeDefaultTimeout = 65 * time.Minute
)

// MCPBridgeOptions configures the stdio JSON-RPC to HTTP Bearer `/mcp` bridge.
type MCPBridgeOptions struct {
	Endpoint      string
	Authorization string
	Input         io.Reader
	Output        io.Writer
	HTTPClient    *http.Client
}

type jsonRPCEnvelope struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func (e jsonRPCEnvelope) hasID() bool {
	return len(e.ID) > 0 && strings.TrimSpace(string(e.ID)) != "null"
}

func (e jsonRPCEnvelope) isResponse() bool {
	return e.hasID() && (len(e.Result) > 0 || len(e.Error) > 0)
}

func (e jsonRPCEnvelope) isSessionHandshake() bool {
	return e.Method == "initialize" || e.Method == "notifications/initialized"
}

func runMCPBridgeCommand(args []string) int {
	fs := flag.NewFlagSet("mcp-bridge", flag.ContinueOnError)
	endpoint := fs.String("endpoint", "", "loopback Kong HTTP /mcp endpoint URL")
	tokenEnv := fs.String("token-env", DefaultMCPBridgeTokenEnv, "environment variable containing the Bearer token")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ep := strings.TrimSpace(*endpoint)
	if ep == "" {
		ep = strings.TrimSpace(os.Getenv("KONG_MCP_ENDPOINT"))
	}
	if ep == "" {
		fmt.Fprintln(os.Stderr, "Usage: Kong __internal mcp-bridge --endpoint <url> [--token-env KONG_MCP_TOKEN]")
		return 2
	}

	envName := strings.TrimSpace(*tokenEnv)
	if envName == "" {
		envName = DefaultMCPBridgeTokenEnv
	}
	rawToken := strings.TrimSpace(os.Getenv(envName))
	if rawToken == "" {
		fmt.Fprintf(os.Stderr, "mcp-bridge: environment variable %s is empty or unset\n", envName)
		return 2
	}

	authHeader := formatBearerAuthorization(rawToken)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := RunMCPStdioBridge(ctx, MCPBridgeOptions{
		Endpoint:      ep,
		Authorization: authHeader,
		Input:         os.Stdin,
		Output:        os.Stdout,
	}); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "mcp-bridge: %v\n", err)
		return 1
	}
	return 0
}

func formatBearerAuthorization(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "Bearer ") {
		return trimmed
	}
	return "Bearer " + trimmed
}

// RunMCPStdioBridge relays newline-delimited JSON-RPC 2.0 frames between stdio and Kong's
// HTTP `/mcp` endpoint with Bearer authorization, `Mcp-Session-Id` / `Mcp-Protocol-Version`
// tracking, handshake ordering, and both `application/json` and `text/event-stream` responses.
func RunMCPStdioBridge(ctx context.Context, opts MCPBridgeOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(opts.Endpoint) == "" {
		return errors.New("mcp-bridge endpoint is required")
	}
	if opts.Input == nil || opts.Output == nil {
		return errors.New("mcp-bridge input and output streams are required")
	}

	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: mcpBridgeDefaultTimeout}
	}

	b := &mcpStdioBridge{
		endpoint:      strings.TrimSpace(opts.Endpoint),
		authorization: formatBearerAuthorization(opts.Authorization),
		output:        opts.Output,
		client:        client,
	}

	reader := bufio.NewReaderSize(opts.Input, 64*1024)
	var wg sync.WaitGroup

	// Order only initialize and notifications/initialized so Mcp-Session-Id and
	// Mcp-Protocol-Version are captured before subsequent requests execute, while
	// JSON-RPC responses bypass the barrier to prevent SSE callback deadlocks.
	var barrierMu sync.Mutex
	var sessionBarrier chan struct{}

	for {
		lineBytes, readErr := readBridgeLine(reader, mcpBridgeMaxLineBytes)
		line := strings.TrimSpace(string(lineBytes))
		if line != "" {
			var env jsonRPCEnvelope
			if err := json.Unmarshal([]byte(line), &env); err != nil {
				b.writeErrorResponse(nil, -32700, "Parse error")
			} else if isJSONObject([]byte(line)) {
				switch {
				case env.isResponse():
					wg.Add(1)
					go func(payload string, e jsonRPCEnvelope) {
						defer wg.Done()
						b.forward(ctx, payload, e)
					}(line, env)

				case env.isSessionHandshake():
					barrierMu.Lock()
					prev := sessionBarrier
					next := make(chan struct{})
					sessionBarrier = next
					barrierMu.Unlock()

					wg.Add(1)
					go func(payload string, e jsonRPCEnvelope, waitCh, doneCh chan struct{}) {
						defer wg.Done()
						defer close(doneCh)
						if waitCh != nil {
							select {
							case <-waitCh:
							case <-ctx.Done():
								return
							}
						}
						b.forward(ctx, payload, e)
					}(line, env, prev, next)

				default:
					barrierMu.Lock()
					waitCh := sessionBarrier
					barrierMu.Unlock()

					wg.Add(1)
					go func(payload string, e jsonRPCEnvelope, barrier chan struct{}) {
						defer wg.Done()
						if barrier != nil {
							select {
							case <-barrier:
							case <-ctx.Done():
								return
							}
						}
						b.forward(ctx, payload, e)
					}(line, env, waitCh)
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			wg.Wait()
			return readErr
		}
		if ctx.Err() != nil {
			break
		}
	}

	wg.Wait()
	return nil
}

type mcpStdioBridge struct {
	endpoint      string
	authorization string
	output        io.Writer
	client        *http.Client

	outMu sync.Mutex

	stateMu         sync.RWMutex
	sessionID       string
	protocolVersion string
}

func (b *mcpStdioBridge) writeRawJSONLine(raw []byte) {
	compact := bytes.TrimSpace(raw)
	if len(compact) == 0 {
		return
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, compact); err == nil {
		compact = buf.Bytes()
	}
	compact = append(compact, '\n')
	b.outMu.Lock()
	_, _ = b.output.Write(compact)
	b.outMu.Unlock()
}

func (b *mcpStdioBridge) writeErrorResponse(id json.RawMessage, code int, msg string) {
	idVal := any(nil)
	if len(id) > 0 {
		idVal = id
	}
	frame := map[string]any{
		"jsonrpc": "2.0",
		"id":      idVal,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return
	}
	b.writeRawJSONLine(raw)
}

func (b *mcpStdioBridge) forward(ctx context.Context, line string, env jsonRPCEnvelope) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, strings.NewReader(line))
	if err != nil {
		if env.hasID() {
			b.writeErrorResponse(env.ID, -32603, fmt.Sprintf("Kong MCP bridge request failed: %v", err))
		}
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if b.authorization != "" {
		req.Header.Set("Authorization", b.authorization)
	}

	b.stateMu.RLock()
	sid := b.sessionID
	pver := b.protocolVersion
	b.stateMu.RUnlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
	if pver != "" {
		req.Header.Set("Mcp-Protocol-Version", pver)
	}

	resp, err := b.client.Do(req)
	if err != nil {
		if env.hasID() {
			b.writeErrorResponse(env.ID, -32603, fmt.Sprintf("Kong MCP bridge request failed: %v", err))
		}
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
	}()

	if nextSID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); nextSID != "" {
		b.stateMu.Lock()
		b.sessionID = nextSID
		b.stateMu.Unlock()
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if env.hasID() {
			b.writeErrorResponse(env.ID, -32603, fmt.Sprintf("Kong MCP endpoint responded with HTTP %d.", resp.StatusCode))
		}
		return
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return
	}

	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if strings.EqualFold(mediaType, "text/event-stream") {
		if err := b.relaySSE(resp.Body); err != nil && env.hasID() {
			b.writeErrorResponse(env.ID, -32603, fmt.Sprintf("Kong MCP SSE stream failed: %v", err))
		}
		return
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, mcpBridgeMaxLineBytes))
	if err != nil {
		if env.hasID() {
			b.writeErrorResponse(env.ID, -32603, fmt.Sprintf("Kong MCP response read failed: %v", err))
		}
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return
	}
	if err := b.handlePayload(trimmed); err != nil && env.hasID() {
		b.writeErrorResponse(env.ID, -32603, fmt.Sprintf("Kong MCP response decode failed: %v", err))
	}
}

func (b *mcpStdioBridge) relaySSE(r io.Reader) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), mcpBridgeMaxLineBytes)
	var dataLines []string

	flush := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		if strings.TrimSpace(payload) == "" {
			return nil
		}
		return b.handlePayload([]byte(payload))
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimPrefix(line, "data:")
			data = strings.TrimPrefix(data, " ")
			dataLines = append(dataLines, data)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}

func (b *mcpStdioBridge) handlePayload(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		var entries []json.RawMessage
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return err
		}
		for _, entry := range entries {
			b.captureProtocolVersion(entry)
			b.writeRawJSONLine(entry)
		}
		return nil
	}
	if !json.Valid(trimmed) {
		return errors.New("invalid JSON payload from MCP endpoint")
	}
	b.captureProtocolVersion(trimmed)
	b.writeRawJSONLine(trimmed)
	return nil
}

func (b *mcpStdioBridge) captureProtocolVersion(entry []byte) {
	var parsed struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
		} `json:"result"`
	}
	if json.Unmarshal(entry, &parsed) == nil {
		if ver := strings.TrimSpace(parsed.Result.ProtocolVersion); ver != "" {
			b.stateMu.Lock()
			b.protocolVersion = ver
			b.stateMu.Unlock()
		}
	}
}

func isJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

func readBridgeLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return nil, errors.New("mcp-bridge input line exceeded 16 MiB limit")
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
}
