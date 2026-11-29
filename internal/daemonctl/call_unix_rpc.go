//go:build !ios && !android

package daemonctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"slices"

	"github.com/coder/websocket"

	"kong/internal/kongproto"
)

type unixDialError struct{ err error }

func (e *unixDialError) Error() string { return e.err.Error() }
func (e *unixDialError) Unwrap() error { return e.err }

func callUnixControlRPC(ctx context.Context, sockPath, label, kind, method string, params any, out any) (kongproto.WelcomeMessage, error) {
	var welcome kongproto.WelcomeMessage
	dialer := &net.Dialer{}
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(dCtx, "unix", sockPath)
			},
		},
	}
	conn, _, err := websocket.Dial(ctx, "ws://localhost/api/control", &websocket.DialOptions{
		HTTPClient:   httpClient,
		Subprotocols: []string{kongproto.ControlProtocol},
	})
	if err != nil {
		return welcome, &unixDialError{err: err}
	}
	defer conn.CloseNow()
	conn.SetReadLimit(kongproto.MaxChunkedMessageBytes)

	rev := kongproto.CurrentAPIRevision
	minRev := kongproto.MinAPIRevision
	hello := kongproto.HelloMessage{
		Type:           "hello",
		Protocol:       kongproto.ControlProtocol,
		APIRevision:    &rev,
		APIMinRevision: &minRev,
		ClientInfo: &kongproto.ClientSelfInfo{
			Kind:     kind,
			Platform: platformName(),
			Name:     "kong",
			Version:  kongproto.Version,
			Label:    label,
		},
	}
	helloBytes, err := json.Marshal(hello)
	if err != nil {
		return welcome, err
	}
	if err := conn.Write(ctx, websocket.MessageText, helloBytes); err != nil {
		return welcome, err
	}
	_, welcomeBytes, err := conn.Read(ctx)
	if err != nil {
		return welcome, err
	}
	if err := json.Unmarshal(welcomeBytes, &welcome); err != nil {
		return welcome, err
	}
	var payload json.RawMessage
	if params != nil {
		payload, err = json.Marshal(params)
		if err != nil {
			return welcome, err
		}
	}
	reqBytes, err := json.Marshal(kongproto.RequestMessage{
		Type:    "request",
		ID:      "ctl-1",
		Method:  method,
		Payload: payload,
	})
	if err != nil {
		return welcome, err
	}
	if err := conn.Write(ctx, websocket.MessageText, reqBytes); err != nil {
		return welcome, err
	}
	for {
		_, msgBytes, err := conn.Read(ctx)
		if err != nil {
			return welcome, err
		}
		var env struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(msgBytes, &env); err != nil || env.Type != "response" {
			continue
		}
		var resp kongproto.ResponseMessage
		if err := json.Unmarshal(msgBytes, &resp); err != nil {
			return welcome, err
		}
		if resp.ID != "ctl-1" {
			continue
		}
		if resp.Error != nil {
			return welcome, resp.Error
		}
		if out != nil && len(resp.Payload) > 0 {
			if err := json.Unmarshal(resp.Payload, out); err != nil {
				return welcome, fmt.Errorf("decode %s response: %w", method, err)
			}
		}
		_ = conn.Close(websocket.StatusNormalClosure, "")
		return welcome, nil
	}
}

func welcomeHasFeature(w kongproto.WelcomeMessage, feature string) bool {
	return slices.Contains(w.Features, feature)
}

func platformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "windows", "linux":
		return runtime.GOOS
	default:
		return runtime.GOOS
	}
}
