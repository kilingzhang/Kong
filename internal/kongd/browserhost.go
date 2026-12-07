//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"kong/internal/kongproto"
)

// The browserhost methods let a paired device open web pages in this host's
// Kong app, signed in as this host's user, and stream them like a remote app
// window. kongd only checks the caller and relays each call to the local app,
// which owns the pages.
func (s *Server) registerBrowserHostMethods() {
	if s.remoteHost == nil {
		return
	}
	s.RegisterMethod("browserhost.open", "browserhost: open a page in this host's Kong app", true, s.browserHostOpen)
	s.RegisterMethod("browserhost.command", "browserhost: navigate, place or close a hosted page", true, s.browserHostCommand)
	s.RegisterMethod("browserhost.state", "browserhost: address bar state of a hosted page", false, s.browserHostState)
}

func (s *Server) browserHostOpen(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.BrowserHostOpenInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if _, isFile := kongproto.BrowserHostFilePath(in.URL); !isFile && !browserHostWebURL(in.URL) {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Only http:// and https:// addresses and HTML files can be opened.")
	}
	if in.DisplayID == 0 {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "display_id is required")
	}
	return s.relayBrowserHost(ctx, p, kongproto.BrowserHostRequest{Open: &in})
}

func (s *Server) browserHostCommand(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.BrowserHostCommandInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if strings.TrimSpace(in.PageID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "page_id is required")
	}
	switch in.Command {
	case kongproto.BrowserHostCmdNavigate:
		if !browserHostWebURL(in.URL) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Only http:// and https:// addresses can be opened.")
		}
	case kongproto.BrowserHostCmdPlace:
		if in.DisplayID == 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "display_id is required")
		}
	case kongproto.BrowserHostCmdBack, kongproto.BrowserHostCmdForward, kongproto.BrowserHostCmdReload,
		kongproto.BrowserHostCmdStop, kongproto.BrowserHostCmdHide, kongproto.BrowserHostCmdClose:
	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Unsupported browser host command.")
	}
	return s.relayBrowserHost(ctx, p, kongproto.BrowserHostRequest{Command: &in})
}

func (s *Server) browserHostState(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	var in kongproto.BrowserHostStateInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	if strings.TrimSpace(in.PageID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "page_id is required")
	}
	return s.relayBrowserHost(ctx, p, kongproto.BrowserHostRequest{State: &in})
}

// relayBrowserHost authorizes p like remote desktop control, since a hosted
// page acts with this host's sign-ins, then hands req to the local Kong app.
func (s *Server) relayBrowserHost(ctx context.Context, p kongproto.Principal, req kongproto.BrowserHostRequest) (any, *kongproto.APIError) {
	if s.remoteHost == nil {
		return nil, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteHostUnsupported, "This host cannot share pages.")
	}
	subj := s.remoteHostSubjectOf(p)
	if err := s.remoteHost.authz.Authorize(subj, remoteHostActionControl); err != nil {
		return nil, asAPIError(err)
	}
	if err := s.remoteHost.env.SecurityBlock(); err != nil {
		return nil, asAPIError(err)
	}
	args, err := json.Marshal(req)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	s.mu.Lock()
	target := s.localAppClientLocked()
	if target == nil {
		s.mu.Unlock()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBrowserHostAppUnavailable, 409, "Kong is not open on this device.")
	}
	if target.Info == nil || !slices.Contains(target.Info.Actions, kongproto.BrowserHostAction) {
		s.mu.Unlock()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBrowserHostAppOutdated, 409, "Kong on this device needs an update to open pages for other devices.")
	}
	requester := kongproto.ClientSummary{ClientID: "server", Connected: true, Principal: p}
	raw, apiErr := s.performOnClientLocked(ctx, target, requester, kongproto.BrowserHostAction, args)
	if apiErr != nil {
		if apiErr.Code == kongproto.ErrCodeRefused && strings.Contains(apiErr.Message, kongproto.ErrCodeBrowserHostPageGone) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBrowserHostPageGone, 404, "The page was closed on this device.")
		}
		return nil, apiErr
	}
	return raw, nil
}

// localAppClientLocked returns the Kong app running on this machine, which
// reaches kongd over the unix socket. Pages never go to a remote client.
func (s *Server) localAppClientLocked() *clientState {
	for _, cl := range s.clients {
		if cl.ActiveConn != nil && cl.Info != nil && cl.Info.Kind == "app" && cl.Principal.Transport == "unix" {
			return cl
		}
	}
	return nil
}

func browserHostWebURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")
}
