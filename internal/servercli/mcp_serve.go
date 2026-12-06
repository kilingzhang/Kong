//go:build !ios && !android

package servercli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type capabilityRPCBackend interface {
	List(ctx context.Context, req agentproto.CapabilityListRequest) ([]agentproto.CapabilityDescriptor, error)
	Invoke(ctx context.Context, req agentproto.CapabilityInvokeRequest) (agentproto.CapabilityInvokeResult, error)
}

type daemonCapabilityBackend struct {
	stateDir   string
	serverFlag string
}

func (b daemonCapabilityBackend) List(ctx context.Context, req agentproto.CapabilityListRequest) ([]agentproto.CapabilityDescriptor, error) {
	return fetchCapabilitiesFromDaemon(b.stateDir, b.serverFlag, req)
}

func (b daemonCapabilityBackend) Invoke(ctx context.Context, req agentproto.CapabilityInvokeRequest) (agentproto.CapabilityInvokeResult, error) {
	candidates, err := resolveClientCandidates(b.stateDir, b.serverFlag)
	if err != nil {
		return agentproto.CapabilityInvokeResult{}, err
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		return agentproto.CapabilityInvokeResult{}, err
	}
	defer c.Close(ctx)

	raw, err := c.CallRaw(ctx, "capability.invoke", req)
	if err != nil {
		return agentproto.CapabilityInvokeResult{}, err
	}
	var res agentproto.CapabilityInvokeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return agentproto.CapabilityInvokeResult{}, err
	}
	return res, nil
}

func dispatchMCPGroup(target cliTarget, args []string) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	endpoint := fs.String("endpoint", "", "optional Kong HTTP /mcp endpoint URL (uses stdio bridge when set)")
	tokenEnv := fs.String("token-env", DefaultMCPBridgeTokenEnv, "environment variable holding Bearer token for --endpoint")
	stateDir := fs.String("state-dir", "", "persistent state directory")
	serverFlag := fs.String("server", target.serverSelector, "target host label or endpoint")
	sessionID := fs.String("session-id", "", "optional bound session ID")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	ep := strings.TrimSpace(*endpoint)
	if ep == "" {
		ep = strings.TrimSpace(os.Getenv("KONG_MCP_ENDPOINT"))
	}
	if ep != "" {
		bridgeArgs := []string{"--endpoint", ep, "--token-env", *tokenEnv}
		return runMCPBridgeCommand(bridgeArgs)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	backend := daemonCapabilityBackend{
		stateDir:   *stateDir,
		serverFlag: *serverFlag,
	}
	sid := strings.TrimSpace(*sessionID)
	if sid == "" {
		sid = strings.TrimSpace(os.Getenv("KONG_SESSION_ID"))
	}
	if err := runStdioCapabilityMCPServer(ctx, backend, sid, os.Stdin, os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(os.Stderr, "kong mcp: %v\n", err)
		return 1
	}
	return 0
}

type stdioMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func runStdioCapabilityMCPServer(ctx context.Context, backend capabilityRPCBackend, sessionID string, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 64*1024)
	writeResp := func(id json.RawMessage, result any, rpcErr map[string]any) {
		if len(id) == 0 || strings.TrimSpace(string(id)) == "null" {
			return
		}
		frame := map[string]any{
			"jsonrpc": "2.0",
			"id":      json.RawMessage(id),
		}
		if rpcErr != nil {
			frame["error"] = rpcErr
		} else {
			frame["result"] = result
		}
		if encoded, err := json.Marshal(frame); err == nil {
			_, _ = out.Write(append(encoded, '\n'))
		}
	}

	for {
		lineBytes, readErr := readBridgeLine(reader, mcpBridgeMaxLineBytes)
		line := strings.TrimSpace(string(lineBytes))
		if line != "" {
			var req stdioMCPRequest
			if err := json.Unmarshal([]byte(line), &req); err != nil {
				writeResp(json.RawMessage(`null`), nil, map[string]any{"code": -32700, "message": "Parse error"})
			} else {
				switch req.Method {
				case "initialize":
					writeResp(req.ID, map[string]any{
						"protocolVersion": "2024-11-05",
						"capabilities":    map[string]any{"tools": map[string]any{}},
						"serverInfo":      map[string]any{"name": "kong", "version": "1.0.0"},
					}, nil)
				case "notifications/initialized":
				case "ping":
					writeResp(req.ID, map[string]any{}, nil)
				case "tools/list":
					callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
					caps, err := backend.List(callCtx, agentproto.CapabilityListRequest{CLIOnly: true})
					cancel()
					if err != nil {
						writeResp(req.ID, nil, map[string]any{"code": -32603, "message": err.Error()})
						continue
					}
					tools := make([]map[string]any, 0, len(caps))
					for _, capDesc := range caps {
						tools = append(tools, map[string]any{
							"name":        capDesc.Name,
							"description": capDesc.Description,
							"inputSchema": json.RawMessage(capDesc.InputSchema),
						})
					}
					writeResp(req.ID, map[string]any{"tools": tools}, nil)
				case "tools/call":
					var params struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					}
					if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
						writeResp(req.ID, nil, map[string]any{"code": -32602, "message": "tool name is required"})
						continue
					}
					callCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
					res, err := backend.Invoke(callCtx, agentproto.CapabilityInvokeRequest{
						Name:      strings.TrimSpace(params.Name),
						SessionID: sessionID,
						Args:      params.Arguments,
					})
					cancel()
					if err != nil {
						writeResp(req.ID, map[string]any{
							"content": []map[string]any{{"type": "text", "text": err.Error()}},
							"isError": true,
						}, nil)
						continue
					}
					writeResp(req.ID, map[string]any{
						"content": []map[string]any{{"type": "text", "text": string(res.Result)}},
					}, nil)
				default:
					writeResp(req.ID, nil, map[string]any{"code": -32601, "message": "method not found: " + req.Method})
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
