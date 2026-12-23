//go:build !ios && !android

package kongd

import (
	"context"
	"net/http"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/portfwd"
)

func (s *Server) registerManagementRoutes(m *http.ServeMux) {
	m.HandleFunc("/api/settings", s.localManagement(s.handleSettings))
	m.HandleFunc("/api/client/preferences", s.localManagement(s.handleClientPreferences))
	m.HandleFunc("/api/clients/command", s.localManagement(s.handleClientCommand))
	m.HandleFunc("/api/clients/command/result", s.localManagement(s.handleCommandResult))
	m.HandleFunc("/api/network/login", s.localManagement(s.handleNetworkLogin))
	m.HandleFunc("/api/network/logout", s.localManagement(s.handleNetworkLogout))
	m.HandleFunc("/api/network/rename", s.localManagement(s.handleNetworkRename))
	m.HandleFunc("/api/icloud/sync", s.localManagement(s.handleICloudSync))
}

func (s *Server) handleNetworkLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	v := s.settings
	s.mu.Unlock()
	v.TailscaleEnabled = true
	if v.TailscaleMode == "off" {
		v.TailscaleMode = "tsnet"
	}
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.transports.tailnet.Apply(r.Context(), v); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	authURL, err := s.transports.tailnet.Login(r.Context())
	if err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]string{"url": authURL})
}

func (s *Server) handleNetworkLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	if err := s.transports.tailnet.Logout(r.Context()); err != nil {
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	v := s.settings
	v.TailscaleEnabled = false
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleNetworkRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		Hostname string `json:"hostname"`
	}
	if !decodeManagement(w, r, &req) {
		return
	}
	s.managementMu.Lock()
	defer s.managementMu.Unlock()
	s.mu.Lock()
	v := s.settings
	s.mu.Unlock()
	v.Hostname = strings.TrimSpace(req.Hostname)
	if err := validateServerSettings(v); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if _, _, err := s.saveNetworkSettings(v); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	s.mu.Lock()
	s.settings = v
	s.broadcastAllLocked("server_settings_changed", nil)
	s.mu.Unlock()
	if err := s.transports.tailnet.Rename(r.Context(), v.Hostname); err != nil {
		s.setNetworkError(err)
		writeJSON(w, 503, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, s.status(nil))
}

// remoteServeHandler serves the listeners other devices reach: device links
// and the tailnet. authFn classifies the caller (devices_access.go).
func (s *Server) remoteServeHandler(authFn func(r *http.Request) (kongproto.Principal, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		p, authErr := authFn(r)
		// A device that is not one of the user's devices may only ask to
		// be added, or present a link one of them made.
		if (r.URL.Path == kongproto.DevicesJoinPath || r.URL.Path == kongproto.DevicesAskPath) && r.Method == http.MethodPost {
			if authErr != nil {
				http.Error(w, authErr.Error(), http.StatusForbidden)
				return
			}
			if r.URL.Path == kongproto.DevicesAskPath {
				s.handleDevicesAsk(w, r, p)
			} else {
				s.handleDevicesJoin(w, r, p)
			}
			return
		}
		if authErr != nil {
			http.Error(w, authErr.Error(), http.StatusForbidden)
			return
		}
		// Allow single-use data_ticket on /api/data without requiring headers on cross-origin/mobile WebSocket dialers.
		hasDataTicket := r.URL.Path == "/api/data" && strings.TrimSpace(r.URL.Query().Get("ticket")) != ""
		if !s.checkAdmission(p) && !hasDataTicket {
			if p.DeviceKey != "" {
				s.writeNotInDevices(w, p.DeviceKey)
				return
			}
			http.Error(w, "Only your devices can connect.", http.StatusForbidden)
			return
		}

		r = r.WithContext(context.WithValue(r.Context(), ctxKeyPrincipal{}, p))
		switch r.URL.Path {
		case "/api/ping":
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", 405)
				return
			}
			writeJSON(w, 200, map[string]any{
				"ok":      true,
				"host_id": s.hostID,
				"ts":      time.Now().UnixMilli(),
			})
		case kongproto.EventsPath:
			s.handleEvents(w, r)
		case "/api/data":
			s.handleDataWS(w, r)
		case "/api/host/stream":
			s.handleHostStream(w, r)
		case "/api/status":
			if r.Method != "GET" {
				http.Error(w, "method not allowed", 405)
				return
			}
			probe := s.probeStatus()
			s.mu.Lock()
			st := s.statusForRequestLocked(r, probe)
			s.mu.Unlock()
			st.Network.AuthURL = ""
			st.SocketPath = ""
			if st.Network.Address != "" {
				st.Endpoint = st.Network.Address
			}
			writeJSON(w, 200, st)
		case "/api/help":
			s.handleHTTPHelp(w, r)
		case "/llms.txt":
			s.handleHTTPLLMsTxt(w, r)
		case "/api/clients/command":
			s.handleClientCommand(w, r)
		case "/api/clients/command/result":
			s.handleCommandResult(w, r)
		case "/api/fs/upload":
			s.handleFSUploadBinary(w, r)
		case "/api/fs/download":
			s.handleFSDownloadBinary(w, r)
		case "/api/fs/image":
			s.handleFSImagePreview(w, r)
		case kongproto.WSFSChangesPath:
			s.handleWSFSChangesHTTP(w, r)
		default:
			if strings.HasPrefix(r.URL.Path, kongproto.RPCPathPrefix) {
				s.handleRPC(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/device-hub/") {
				s.handleDeviceHubHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/node/loopback/") {
				s.handleNodeLoopbackHTTP(w, r)
				return
			}
			if r.URL.Path == "/api/portfwd/tunnel" {
				s.handlePortfwdTunnelHTTP(w, r)
				return
			}
			if r.URL.Path == appleShareRelayPath {
				s.handleAppleShareRelayHTTP(w, r)
				return
			}
			if r.URL.Path == portfwd.BrowsePath {
				s.handleBrowseTunnelHTTP(w, r)
				return
			}
			if r.URL.Path == kongproto.ProjectServerPath {
				s.handleProjectServerHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/mesh/node/") {
				s.handleMeshNodeProxyHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})
}
