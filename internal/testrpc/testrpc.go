// Package testrpc is a fake Kong server for tests of clients: it speaks the
// session protocol and hands each request to a test's function.
package testrpc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"kong/internal/kongproto"
)

// Request is one request a client sent.
type Request struct {
	Ctx    context.Context
	Method string
	NodeID string
	Params json.RawMessage
	Header http.Header
}

// Server serves POST /api/rpc/<method> through Handle and POST /api/events
// with a welcome and a stream that stays open. Every other path goes to
// Other, or gets 404.
type Server struct {
	Features []string
	// Hello is sent in the welcome; nil sends none.
	Hello *kongproto.Hello
	// Handle answers a request; a json.RawMessage result is sent as is.
	Handle func(Request) (any, *kongproto.APIError)
	Other  http.Handler
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, kongproto.RPCPathPrefix):
		s.serveRPC(w, r)
	case r.URL.Path == kongproto.EventsPath:
		s.serveEvents(w, r)
	case s.Other != nil:
		s.Other.ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) serveRPC(w http.ResponseWriter, r *http.Request) {
	params, err := io.ReadAll(io.LimitReader(r.Body, kongproto.MaxRequestBytes))
	if err != nil {
		writeError(w, kongproto.ErrLinkLost(err.Error()))
		return
	}
	var res any = map[string]any{}
	if s.Handle != nil {
		var apiErr *kongproto.APIError
		res, apiErr = s.Handle(Request{
			Ctx:    r.Context(),
			Method: strings.TrimPrefix(r.URL.Path, kongproto.RPCPathPrefix),
			NodeID: r.Header.Get(kongproto.HeaderNode),
			Params: params,
			Header: r.Header,
		})
		if apiErr != nil {
			writeError(w, apiErr)
			return
		}
	}
	raw, ok := res.(json.RawMessage)
	if !ok {
		if raw, err = json.Marshal(res); err != nil {
			writeError(w, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error()))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	var open kongproto.EventsOpen
	if err := json.NewDecoder(r.Body).Decode(&open); err != nil || open.ClientID == "" {
		http.Error(w, "invalid events open", http.StatusBadRequest)
		return
	}
	welcome, _ := json.Marshal(kongproto.EventsWelcome{
		Type:       kongproto.EventsFrameWelcome,
		ClientID:   open.ClientID,
		Epoch:      "testrpc",
		Resumed:    open.Epoch == "testrpc",
		InstanceID: "testrpc",
		Features:   s.Features,
		Hello:      s.Hello,
	})
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(welcome, '\n'))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-r.Context().Done()
}

func writeError(w http.ResponseWriter, apiErr *kongproto.APIError) {
	status := apiErr.Status
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiErr)
}

// TakingUploads takes files as a computer does, and has the others of its
// requests answered by next.
func TakingUploads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/fs/upload" {
			next.ServeHTTP(w, req)
			return
		}
		_, _ = io.Copy(io.Discard, req.Body)
		_ = json.NewEncoder(w).Encode(map[string]string{"path": "/uploads/" + req.URL.Query().Get("filename")})
	})
}
