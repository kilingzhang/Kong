//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

func (s *Server) listPluginsLocked() []kongproto.PluginInfo {
	var out []kongproto.PluginInfo
	if len(s.goMethods) > 0 {
		methods := make(map[string]string, len(s.goMethods))
		for k, v := range s.goMethods {
			methods[k] = v.description
		}
		out = append(out, kongproto.PluginInfo{
			Name:        "go.host",
			Runtime:     "go",
			Description: "Native Go methods registered on the server",
			Methods:     methods,
		})
	}
	if s.extMgr != nil {
		out = append(out, s.extMgr.ListAsPluginInfos()...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Runtime != out[j].Runtime {
			return out[i].Runtime < out[j].Runtime
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// validateSocketOwnership keeps a daemon from binding or unlinking a socket
// that belongs to another state directory. Every legitimate local daemon
// listens inside its own state dir (or on the short /tmp fallback derived from
// it), so anything else means the discovery env vars resolved to a stranger's
// endpoint, which is exactly how a test once hijacked the daily server.
func (s *Server) validateSocketOwnership() error {
	sock := filepath.Clean(strings.TrimSpace(s.cfg.SocketPath))
	dir := filepath.Clean(strings.TrimSpace(s.cfg.StateDir))
	if dir == "." || dir == "" {
		return nil // embedded runs without a state dir cannot be checked
	}
	if pathfmt.SameStateDir(filepath.Dir(sock), dir) {
		return nil
	}
	if daemonctl.DiscoverySocketMatchesStateDir(sock, dir) && (strings.HasPrefix(filepath.Base(sock), "kong-") || strings.HasPrefix(filepath.Base(sock), "k-")) {
		return nil
	}
	return fmt.Errorf("refusing to listen on %s: %w (state dir %q)", sock, daemonctl.ErrForeignServer, dir)
}

type serverBoundListener struct {
	ln          net.Listener
	connKind    string
	handler     http.Handler
	cleanupPath string
}

func (s *Server) Run(ctx context.Context) error {
	// Catch termination signals before binding the Unix socket so a SIGTERM
	// arriving during startup (for example right after a helper activation
	// trial answers /api/status) always flows through graceful shutdown and
	// removes server.sock instead of exiting via Go's default signal death.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	if err := s.validateSocketOwnership(); err != nil {
		return err
	}
	wrappedMux := s.buildServerHTTPHandler()
	bound, err := s.bindServerListeners(ctx, wrappedMux)
	if err != nil {
		return err
	}

	rec := kongproto.RuntimeRecord{
		Endpoint:   s.cfg.Endpoint,
		PID:        os.Getpid(),
		InstanceID: s.instanceID,
		Version:    kongproto.Version,
		StartedAt:  s.startedAt.Format(time.RFC3339),
	}
	if recBytes, err := json.Marshal(rec); err == nil {
		_ = pathfmt.WriteFileAtomic(s.cfg.RuntimePath(), append(recBytes, '\n'), 0600)
	}

	defer s.transports.direct.Close()
	defer s.transports.relay.Close()
	defer s.transports.p2p.Close()
	defer s.closeMDNS()
	defer s.transports.tailnet.Close()
	s.reconcileDirectAndAddresses()
	if s.settings.TailscaleEnabled && s.settings.TailscaleMode != "off" {
		v := s.settings
		go func() {
			s.managementMu.Lock()
			defer s.managementMu.Unlock()
			if err := s.transports.tailnet.Apply(ctx, v); err != nil {
				s.setNetworkError(err)
			}
			s.reconcileDirectAndAddresses()
		}()
	}

	serveErr := make(chan error, len(bound)+2)
	stopResourceProtection := s.startResourceProtection(ctx)
	var httpServers []*http.Server
	for _, b := range bound {
		connKind := b.connKind
		srv := &http.Server{
			Handler:           b.handler,
			ReadHeaderTimeout: 10 * time.Second,
			ConnContext: func(baseCtx context.Context, c net.Conn) context.Context {
				return context.WithValue(baseCtx, ctxKeyPrincipal{}, identifyConn(c, connKind))
			},
		}
		httpServers = append(httpServers, srv)
		go func(hs *http.Server, l net.Listener) {
			if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				serveErr <- err
			}
		}(srv, b.ln)
	}

	s.mu.Lock()
	s.lifecycle.listenStartedAt = time.Now()
	s.mu.Unlock()
	s.logger.Printf("kong server listening endpoint=%s pid=%d instance_id=%s",
		s.cfg.Endpoint, os.Getpid(), s.instanceID)
	s.signalReady()

	artideckUpdateDone, stopPeerHub := s.startBackgroundServices(ctx, sigCh)
	defer stopPeerHub()

	reapInterval := 10 * time.Second
	if s.cfg.ExitEmpty {
		reapInterval = s.exitEmptyPolicy().reapInterval
	}
	reapTicker := time.NewTicker(reapInterval)
	defer reapTicker.Stop()

	var exitErr error
	for done := false; !done; {
		select {
		case <-ctx.Done():
			done = true
		case <-sigCh:
			done = true
		case <-s.lifecycle.shutdownCh:
			done = true
		case err := <-serveErr:
			exitErr = err
			done = true
		case <-reapTicker.C:
			s.reapExpired()
		}
	}

	s.shutdownServerSubsystems(bound, httpServers, artideckUpdateDone, stopResourceProtection)
	return exitErr
}

func (s *Server) buildServerHTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", s.handleControlWS)
	mux.HandleFunc("/api/data", s.handleDataWS)
	mux.HandleFunc("/api/host/stream", s.handleHostStream)
	mux.HandleFunc("/api/portfwd/tunnel", s.handlePortfwdTunnelHTTP)
	mux.HandleFunc("/api/status", s.handleHTTPStatus)
	mux.HandleFunc("/api/help", s.handleHTTPHelp)
	mux.HandleFunc("/llms.txt", s.handleHTTPLLMsTxt)
	mux.HandleFunc("/api/pair/exchange", s.handlePairExchange)
	mux.HandleFunc("/api/fs/upload", s.handleFSUploadBinary)
	mux.HandleFunc("/api/fs/download", s.handleFSDownloadBinary)
	mux.HandleFunc("/api/fs/image", s.handleFSImagePreview)
	mux.HandleFunc("/api/hooks/", s.handleScheduledTaskWebhook)
	mux.HandleFunc("/api/device-hub/", s.handleDeviceHubHTTP)
	mux.HandleFunc("/api/node/loopback/", s.handleNodeLoopbackHTTP)
	mux.HandleFunc("/api/mesh/node/", s.handleMeshNodeProxyHTTP)
	mux.HandleFunc("/ext/", s.handleExtHTTP)
	mux.HandleFunc("/", http.NotFound)
	s.registerManagementRoutes(mux)
	return s.withBearerUpgrade(mux)
}

func (s *Server) bindServerListeners(ctx context.Context, wrappedMux http.Handler) ([]serverBoundListener, error) {
	if err := os.MkdirAll(s.cfg.ServerDir(), 0700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(s.cfg.SocketPath), 0700); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(s.cfg.SocketPath); err == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
		_, probeErr := daemonctl.ProbeStatus(probeCtx, s.cfg.SocketPath)
		cancel()
		if probeErr == nil {
			return nil, fmt.Errorf("server already running at %s", s.cfg.SocketPath)
		}
		if cleanupErr := daemonctl.CleanupUnresponsiveServerForRun(ctx, s.cfg); cleanupErr != nil {
			return nil, cleanupErr
		}
		_ = os.Remove(s.cfg.SocketPath)
	}

	unixLn, err := net.Listen("unix", s.cfg.SocketPath)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", s.cfg.SocketPath, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(s.cfg.SocketPath, 0600)
	}

	bound := []serverBoundListener{{
		ln:       unixLn,
		connKind: "unix",
		handler:  wrappedMux,
	}}
	closeBound := func() {
		for _, b := range bound {
			_ = b.ln.Close()
			if b.cleanupPath != "" {
				_ = os.Remove(b.cleanupPath)
			}
		}
	}

	s.mu.Lock()
	s.listeners = []kongproto.ListenerInfo{{
		Endpoint:  s.cfg.Endpoint,
		Addresses: []string{s.cfg.SocketPath},
		Transport: "unix",
		Admission: kongproto.AdmissionPeerCredentials,
		Primary:   true,
	}}
	for _, rawExtra := range s.cfg.ExtraListeners {
		extra := strings.TrimSpace(rawExtra)
		if extra == "" {
			continue
		}
		switch {
		case strings.HasPrefix(extra, "tailnet-serve://"):
			sockPath, pErr := parseExtraUnixPath(strings.TrimPrefix(extra, "tailnet-serve://"))
			if pErr != nil {
				s.mu.Unlock()
				closeBound()
				return nil, fmt.Errorf("extra-listen %s: %w", extra, pErr)
			}
			uLn, lErr := listenPrivateUnixSocket(sockPath)
			if lErr != nil {
				s.mu.Unlock()
				closeBound()
				return nil, fmt.Errorf("extra-listen %s: %w", extra, lErr)
			}
			bound = append(bound, serverBoundListener{
				ln:          uLn,
				connKind:    "unix",
				cleanupPath: sockPath,
				handler: s.remoteServeHandler(func(r *http.Request) (kongproto.Principal, error) {
					return AuthorizeTailnetServeUnix(r.Context(), s, r, principalFromContext(r.Context()))
				}),
			})
			s.listeners = append(s.listeners, kongproto.ListenerInfo{
				Endpoint:  "tailnet-serve://unix" + sockPath,
				Addresses: []string{sockPath},
				Transport: "tailnet-serve",
				Admission: kongproto.AdmissionTailscale,
			})

		case strings.HasPrefix(extra, "tailnet://"):
			addr := strings.TrimPrefix(extra, "tailnet://")
			tLn, lErr := net.Listen("tcp", addr)
			if lErr != nil {
				s.mu.Unlock()
				closeBound()
				return nil, fmt.Errorf("extra-listen %s: %w", extra, lErr)
			}
			bound = append(bound, serverBoundListener{
				ln:       tLn,
				connKind: "tcp",
				handler: s.remoteServeHandler(func(r *http.Request) (kongproto.Principal, error) {
					return AuthorizeHostTailscaledTCP(r.Context(), s, r.RemoteAddr)
				}),
			})
			s.listeners = append(s.listeners, kongproto.ListenerInfo{
				Endpoint:  "tailnet://" + tLn.Addr().String(),
				Addresses: []string{tLn.Addr().String()},
				Transport: "tailnet",
				Admission: kongproto.AdmissionTailscale,
			})

		default:
			addr := strings.TrimPrefix(extra, "tcp://")
			tLn, lErr := net.Listen("tcp", addr)
			if lErr != nil {
				s.mu.Unlock()
				closeBound()
				return nil, fmt.Errorf("extra-listen %s: %w", extra, lErr)
			}
			bound = append(bound, serverBoundListener{
				ln:       tLn,
				connKind: "tcp",
				handler:  wrappedMux,
			})
			adm := "none"
			if s.cfg.AllowAnonymous {
				adm = kongproto.AdmissionAnonymous
			}
			s.listeners = append(s.listeners, kongproto.ListenerInfo{
				Endpoint:  "tcp://" + tLn.Addr().String(),
				Addresses: []string{tLn.Addr().String()},
				Transport: "tcp",
				Admission: adm,
			})
		}
	}
	s.mu.Unlock()
	return bound, nil
}

func (s *Server) shutdownServerSubsystems(
	bound []serverBoundListener,
	httpServers []*http.Server,
	artideckUpdateDone <-chan struct{},
	stopResourceProtection func(),
) {
	s.triggerShutdown()
	s.lifecycle.artideckUpdateCancel()
	<-artideckUpdateDone
	s.closeAllConnections()
	s.stopTailscaleAutoMesh()
	s.stopMeshRegistrar()
	s.shutdownCreation()
	if s.terms != nil {
		_ = s.terms.Close()
	}
	stopResourceProtection()
	if s.agent != nil {
		_ = s.agent.Close()
	}
	if s.protection != nil {
		s.protection.markers.Close()
	}
	if s.remoteHost != nil {
		s.remoteHost.Close()
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	for _, hs := range httpServers {
		_ = hs.Shutdown(shutCtx)
	}
	cancel()
	for _, b := range bound {
		if b.cleanupPath != "" {
			_ = os.Remove(b.cleanupPath)
		}
	}
	if s.overlays != nil {
		_ = s.overlays.Close()
	}
	if s.transports.pairing != nil && s.transports.pairing.db != nil {
		_ = s.transports.pairing.db.Close()
	}
	if s.db != nil {
		_ = s.db.Close()
	}
	s.cleanupRuntimeFiles()
}

func parseExtraUnixPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "unix/") {
		s = "/" + strings.TrimLeft(strings.TrimPrefix(s, "unix/"), "/")
	}
	if !strings.HasPrefix(s, "/") && !filepath.IsAbs(s) {
		return "", fmt.Errorf("unix listener path must be absolute: %q", raw)
	}
	return filepath.Clean(s), nil
}

func listenPrivateUnixSocket(sockPath string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(sockPath), 0700); err != nil {
		return nil, err
	}
	if st, err := os.Lstat(sockPath); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("refusing to overwrite non-socket file %s", sockPath)
		}
		_ = os.Remove(sockPath)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(sockPath, 0600); err != nil {
			_ = ln.Close()
			_ = os.Remove(sockPath)
			return nil, err
		}
	}
	return ln, nil
}

func (s *Server) withBearerUpgrade(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := principalFromContext(r.Context())
		if p.Kind == "anonymous" && s.transports.pairing != nil {
			if tok, fromCookie := extractBearerOrSessionCookie(r); tok != "" {
				if !fromCookie || r.Method == http.MethodGet || r.Method == http.MethodHead || kongrpc.CheckWebSocketOrigin(r, s.cfg.WebSocketOriginPatterns) {
					if cred, ok := s.transports.pairing.markAuthenticated(tok); ok {
						disp := cred.Label
						if disp == "" {
							disp = "paired:" + cred.ID[:8]
						}
						p = kongproto.Principal{
							Kind:           kongproto.PrincipalKindExternal,
							Admission:      kongproto.AdmissionPairedBearer,
							Transport:      p.Transport,
							Path:           p.Path,
							Display:        disp,
							RemoteAddr:     r.RemoteAddr,
							PairedClientID: cred.ID,
						}
						ctx := context.WithValue(r.Context(), ctxKeyPrincipal{}, p)
						ctx = context.WithValue(ctx, principalKey{}, cred.ID)
						r = r.WithContext(ctx)
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) triggerShutdown() {
	s.lifecycle.stopOnce.Do(func() {
		s.mu.Lock()
		s.setDefaultStopPresenceLocked()
		s.mu.Unlock()
		if s.lifecycle.artideckUpdateCancel != nil {
			s.lifecycle.artideckUpdateCancel()
		}
		if s.transports.liveActivity != nil {
			s.transports.liveActivity.Close()
		}
		if s.devices != nil {
			shCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			s.devices.CloseAll(shCtx)
			cancel()
		}
		if s.extMgr != nil {
			shCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			s.extMgr.ShutdownAll(shCtx)
			cancel()
		}
		if s.transports.peerHub != nil {
			s.transports.peerHub.Stop()
		}
		s.mu.Lock()
		lbTr := s.transports.loopbackHTTP
		dhTr := s.transports.deviceHubHTTP
		s.transports.loopbackHTTP = nil
		s.transports.deviceHubHTTP = nil
		s.mu.Unlock()
		if lbTr != nil {
			lbTr.CloseIdleConnections()
		}
		if dhTr != nil {
			dhTr.CloseIdleConnections()
		}
		if s.agent != nil {
			shCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			s.agent.PrepareForShutdown(shCtx)
			cancel()
		}
		s.closeModules()
		close(s.lifecycle.shutdownCh)
	})
}

// Shutdown asks the server to stop and unwind. It is safe to call more than
// once and from any goroutine.
func (s *Server) Shutdown() {
	s.triggerShutdown()
}

func (s *Server) closeAllConnections() {
	s.mu.Lock()
	s.lifecycle.stopping = true
	s.setDefaultStopPresenceLocked()
	stoppingPayload := s.stoppingEventPayloadLocked()
	var conns []*controlConn
	for _, cl := range s.clients {
		if cl.ActiveConn != nil {
			cl.ActiveConn.enqueueEvent("server_stopping", stoppingPayload)
			conns = append(conns, cl.ActiveConn)
		}
	}
	s.mu.Unlock()

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer flushCancel()
	for _, cc := range conns {
		cc.flushOutgoing(flushCtx)
	}
	for _, cc := range conns {
		_ = cc.ws.CloseWithStatus(kongproto.WSCloseGoingAway, "server shutting down")
	}
}

func (s *Server) cleanupRuntimeFiles() {
	if rec, err := daemonctl.ReadRuntimeRecord(s.cfg.RuntimePath()); err == nil && rec.InstanceID == s.instanceID {
		_ = os.Remove(s.cfg.RuntimePath())
		_ = os.Remove(s.cfg.SocketPath)
	}
}

func (s *Server) signalReady() {
	readyPath := strings.TrimSpace(os.Getenv(kongproto.EnvReadyPath))
	if readyPath == "" {
		return
	}
	if f, err := os.OpenFile(readyPath, os.O_WRONLY, 0); err == nil {
		_, _ = f.WriteString("ready\n")
		_ = f.Close()
	}
}

func (s *Server) checkAdmission(p kongproto.Principal) bool {
	if isPrincipalLocal(p) {
		return true
	}
	if isPrincipalExternal(p) {
		if p.Admission == kongproto.AdmissionTailscale && p.PairedClientID == "" {
			s.mu.Lock()
			serverTagged := len(s.network.Tags) > 0 || strings.TrimSpace(s.settings.AdvertiseTags) != ""
			restrict := s.settings.RestrictAccount
			allowMembers := s.settings.AllowTailnetMembers
			ownerLogin := s.network.LoginName
			s.mu.Unlock()
			if !serverTagged && restrict {
				if ownerLogin != "" && !strings.EqualFold(p.TailnetLogin, ownerLogin) {
					return false
				}
			} else if !allowMembers && ownerLogin != "" && !strings.EqualFold(p.TailnetLogin, ownerLogin) {
				return false
			}
		}
		return true
	}
	return s.cfg.AllowAnonymous
}

func (s *Server) samePrincipalIdentity(a, b kongproto.Principal) bool {
	if a.Kind == "" || a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case "peer", kongproto.PrincipalKindLocal:
		return a.UID != nil && b.UID != nil && *a.UID == *b.UID && a.Transport == b.Transport
	case kongproto.PrincipalKindExternal, "paired_bearer", "tailscale_owner", "tailscale_identified":
		if a.PairedClientID != "" || b.PairedClientID != "" {
			return a.PairedClientID != "" && a.PairedClientID == b.PairedClientID
		}
		if (a.TailnetUserID == 0 && a.TailnetLogin == "") ||
			(b.TailnetUserID == 0 && b.TailnetLogin == "") {
			return a.TailnetNode != "" && a.TailnetNode == b.TailnetNode
		}
		if a.TailnetUserID != 0 && b.TailnetUserID != 0 {
			return a.TailnetUserID == b.TailnetUserID
		}
		if a.TailnetLogin != "" || b.TailnetLogin != "" {
			return a.TailnetLogin != "" && a.TailnetLogin == b.TailnetLogin
		}
		return a.TailnetNode != "" && a.TailnetNode == b.TailnetNode
	case "anonymous":
		return s.cfg.AllowAnonymous
	default:
		return false
	}
}

func (s *Server) handleHTTPStatus(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		s.logControlHandshakeFailure(p, "admission", "forbidden", http.StatusForbidden, 0)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	st := s.statusLocked(&p)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (s *Server) handleHTTPHelp(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.buildHelpObject())
}

func (s *Server) handleHTTPLLMsTxt(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !s.checkAdmission(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(s.renderLLMsTxt()))
}

func (s *Server) startBackgroundServices(ctx context.Context, sigCh <-chan os.Signal) (<-chan struct{}, func()) {
	stopping := func() bool {
		if len(sigCh) > 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return true
		case <-s.lifecycle.shutdownCh:
			return true
		default:
			return false
		}
	}
	if !stopping() {
		s.startMeshRegistrar(ctx)
	}
	if !stopping() {
		s.startTailscaleAutoMesh(ctx)
	}
	stopPeerHub := func() {}
	if !stopping() && s.transports.peerHub != nil {
		s.transports.peerHub.Start(ctx)
		stopPeerHub = s.transports.peerHub.Stop
	}
	artideckDone := make(chan struct{})
	if !stopping() {
		go func() {
			defer close(artideckDone)
			s.runArtideckUpdates(s.lifecycle.artideckUpdateContext)
		}()
	} else {
		close(artideckDone)
	}
	return artideckDone, stopPeerHub
}
