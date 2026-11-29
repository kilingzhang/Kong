//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package codex

import (
	"context"
	"fmt"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

type mockTransportAdapter struct {
	inner agentsvc.MockJSONRPCTransport
}

type mockTransportLifecycleAdapter struct {
	*mockTransportAdapter
	lc agentsvc.MockJSONRPCLifecycle
}

func wrapMockJSONRPCTransport(inner agentsvc.MockJSONRPCTransport, errCB func(method string, err error)) *appserver.Process {
	base := &mockTransportAdapter{inner: inner}
	var tr protocol.Transport = base
	if lc, ok := inner.(agentsvc.MockJSONRPCLifecycle); ok && lc != nil {
		tr = &mockTransportLifecycleAdapter{mockTransportAdapter: base, lc: lc}
	}
	var opts []protocol.ClientOption
	if errCB != nil {
		opts = append(opts, protocol.WithHandlerErrorCallback(errCB))
	}
	client := protocol.NewClient(tr, opts...)
	return appserver.NewProcessFromClient(client)
}

func (a *mockTransportAdapter) Send(ctx context.Context, req protocol.Request) (protocol.Response, error) {
	if a == nil || a.inner == nil {
		return protocol.Response{}, fmt.Errorf("mock transport unavailable")
	}
	mResp, err := a.inner.Send(ctx, agentsvc.MockJSONRPCRequest{
		JSONRPC: req.JSONRPC,
		ID:      agentsvc.MockJSONRPCID{Value: req.ID.Value},
		Method:  req.Method,
		Params:  req.Params,
	})
	if err != nil {
		return protocol.Response{}, err
	}
	var rpcErr *protocol.Error
	if mResp.Error != nil {
		rpcErr = &protocol.Error{
			Code:    mResp.Error.Code,
			Message: mResp.Error.Message,
			Data:    mResp.Error.Data,
		}
	}
	return protocol.Response{
		JSONRPC: mResp.JSONRPC,
		ID:      protocol.RequestID{Value: mResp.ID.Value},
		Result:  mResp.Result,
		Error:   rpcErr,
	}, nil
}

func (a *mockTransportAdapter) Notify(ctx context.Context, notif protocol.Notification) error {
	if a == nil || a.inner == nil {
		return fmt.Errorf("mock transport unavailable")
	}
	return a.inner.Notify(ctx, agentsvc.MockJSONRPCNotification{
		JSONRPC: notif.JSONRPC,
		Method:  notif.Method,
		Params:  notif.Params,
	})
}

func (a *mockTransportAdapter) OnRequest(handler protocol.RequestHandler) {
	if a == nil || a.inner == nil {
		return
	}
	if handler == nil {
		a.inner.OnRequest(nil)
		return
	}
	a.inner.OnRequest(func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		resp, err := handler(ctx, protocol.Request{
			JSONRPC: req.JSONRPC,
			ID:      protocol.RequestID{Value: req.ID.Value},
			Method:  req.Method,
			Params:  req.Params,
		})
		if err != nil {
			return agentsvc.MockJSONRPCResponse{}, err
		}
		var rpcErr *agentsvc.MockJSONRPCError
		if resp.Error != nil {
			rpcErr = &agentsvc.MockJSONRPCError{
				Code:    resp.Error.Code,
				Message: resp.Error.Message,
				Data:    resp.Error.Data,
			}
		}
		return agentsvc.MockJSONRPCResponse{
			JSONRPC: resp.JSONRPC,
			ID:      agentsvc.MockJSONRPCID{Value: resp.ID.Value},
			Result:  resp.Result,
			Error:   rpcErr,
		}, nil
	})
}

func (a *mockTransportAdapter) OnNotify(handler protocol.NotificationHandler) {
	if a == nil || a.inner == nil {
		return
	}
	if handler == nil {
		a.inner.OnNotify(nil)
		return
	}
	a.inner.OnNotify(func(ctx context.Context, notif agentsvc.MockJSONRPCNotification) {
		handler(ctx, protocol.Notification{
			JSONRPC: notif.JSONRPC,
			Method:  notif.Method,
			Params:  notif.Params,
		})
	})
}

func (a *mockTransportAdapter) Close() error {
	if a == nil || a.inner == nil {
		return nil
	}
	return a.inner.Close()
}

func (l *mockTransportLifecycleAdapter) Done() <-chan struct{} {
	return l.lc.Done()
}

func (l *mockTransportLifecycleAdapter) Err() error {
	return l.lc.Err()
}
