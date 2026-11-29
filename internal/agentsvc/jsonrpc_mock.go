//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// MockJSONRPCID represents a vendor-neutral JSON-RPC 2.0 request/response ID (string, int64, or nil).
type MockJSONRPCID struct {
	Value any
}

// Equal reports whether r and other represent the same logical JSON-RPC ID.
func (r MockJSONRPCID) Equal(other MockJSONRPCID) bool {
	if r.Value == nil && other.Value == nil {
		return true
	}
	if r.Value == nil || other.Value == nil {
		return false
	}
	if rNum, ok := normalizeMockRPCNumericID(r.Value); ok {
		if oNum, ok := normalizeMockRPCNumericID(other.Value); ok {
			return rNum == oNum
		}
		return false
	}
	rs, rok := r.Value.(string)
	os, ook := other.Value.(string)
	return rok && ook && rs == os
}

// MarshalJSON encodes MockJSONRPCID as a JSON string, integer, or null.
func (r MockJSONRPCID) MarshalJSON() ([]byte, error) {
	if r.Value == nil {
		return []byte("null"), nil
	}
	if num, ok := normalizeMockRPCNumericID(r.Value); ok {
		return []byte(num), nil
	}
	if s, ok := r.Value.(string); ok {
		return json.Marshal(s)
	}
	return nil, fmt.Errorf("unsupported mock JSON-RPC id type %T", r.Value)
}

// UnmarshalJSON decodes a JSON string, integer, or null into MockJSONRPCID.
func (r *MockJSONRPCID) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return errors.New("invalid JSON-RPC id")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		r.Value = nil
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		r.Value = s
		return nil
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid numeric JSON-RPC id: %w", err)
	}
	r.Value = n
	return nil
}

func normalizeMockRPCNumericID(v any) (string, bool) {
	switch n := v.(type) {
	case int:
		return strconv.FormatInt(int64(n), 10), true
	case int8:
		return strconv.FormatInt(int64(n), 10), true
	case int16:
		return strconv.FormatInt(int64(n), 10), true
	case int32:
		return strconv.FormatInt(int64(n), 10), true
	case int64:
		return strconv.FormatInt(n, 10), true
	case uint:
		return strconv.FormatUint(uint64(n), 10), true
	case uint8:
		return strconv.FormatUint(uint64(n), 10), true
	case uint16:
		return strconv.FormatUint(uint64(n), 10), true
	case uint32:
		return strconv.FormatUint(uint64(n), 10), true
	case uint64:
		return strconv.FormatUint(n, 10), true
	default:
		return "", false
	}
}

// MockJSONRPCError represents a vendor-neutral JSON-RPC 2.0 error payload.
type MockJSONRPCError struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *MockJSONRPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// MockJSONRPCRequest represents a vendor-neutral JSON-RPC 2.0 request frame.
type MockJSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      MockJSONRPCID   `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// MockJSONRPCResponse represents a vendor-neutral JSON-RPC 2.0 response frame.
type MockJSONRPCResponse struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      MockJSONRPCID     `json:"id"`
	Result  json.RawMessage   `json:"result,omitempty"`
	Error   *MockJSONRPCError `json:"error,omitempty"`
}

// MockJSONRPCNotification represents a vendor-neutral JSON-RPC 2.0 notification frame.
type MockJSONRPCNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// MockJSONRPCRequestHandler handles server-initiated JSON-RPC requests in tests.
type MockJSONRPCRequestHandler func(ctx context.Context, req MockJSONRPCRequest) (MockJSONRPCResponse, error)

// MockJSONRPCNotificationHandler receives server-initiated JSON-RPC notifications in tests.
type MockJSONRPCNotificationHandler func(ctx context.Context, notif MockJSONRPCNotification)

// MockJSONRPCTransport provides a bidirectional Go-stdlib JSON-RPC 2.0 seam for tests without SDK imports.
type MockJSONRPCTransport interface {
	Send(ctx context.Context, req MockJSONRPCRequest) (MockJSONRPCResponse, error)
	Notify(ctx context.Context, notif MockJSONRPCNotification) error
	OnRequest(handler MockJSONRPCRequestHandler)
	OnNotify(handler MockJSONRPCNotificationHandler)
	Close() error
}

// MockJSONRPCLifecycle is optionally implemented by MockJSONRPCTransport mocks that expose termination state.
type MockJSONRPCLifecycle interface {
	Done() <-chan struct{}
	Err() error
}

// CodexMockTransportFactory injects a mock JSON-RPC transport and binary path into internal/agentsvc/codex.
type CodexMockTransportFactory func(ctx context.Context) (MockJSONRPCTransport, string, error)
