//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongrpc"
)

// artideckLANState is owned by ExtensionManager.mu. Each binding owns its
// endpoints and browser sessions; replacing a binding revokes them together.
type artideckLANState struct {
	status  kongrpc.ArtideckLANStatus
	binding *artideckLANBinding
	closed  bool
}

type artideckLANBinding struct {
	network   kongrpc.ArtideckLANNetwork
	subnet    netip.Prefix
	hub       *http.Server
	board     *http.Server
	cancel    context.CancelFunc
	transport *http.Transport
	listeners [2]net.Listener
	auth      artideckLANAuth
	catalog   artideckLANCatalog
}

func artideckLANNetworks() []kongrpc.ArtideckLANNetwork {
	var networks []kongrpc.ArtideckLANNetwork
	for _, addr := range lanIPv4Inventory() {
		networks = append(networks, kongrpc.ArtideckLANNetwork{
			ID:        addr.iface + "|" + addr.prefix.String(),
			Interface: addr.iface,
			IP:        addr.prefix.Addr().String(),
			Subnet:    addr.prefix.Masked().String(),
		})
	}
	slices.SortFunc(networks, func(a, b kongrpc.ArtideckLANNetwork) int { return strings.Compare(a.ID, b.ID) })
	return slices.Compact(networks)
}

func selectArtideckLANNetwork(networks []kongrpc.ArtideckLANNetwork, selection string) (kongrpc.ArtideckLANNetwork, kongrpc.ArtideckLANState) {
	if len(networks) == 0 {
		return kongrpc.ArtideckLANNetwork{}, kongrpc.ArtideckLANNoNetwork
	}
	if selection == "" {
		if len(networks) == 1 {
			return networks[0], kongrpc.ArtideckLANReady
		}
		return kongrpc.ArtideckLANNetwork{}, kongrpc.ArtideckLANSelectNetwork
	}
	iface, raw, ok := strings.Cut(selection, "|")
	prefix, err := netip.ParsePrefix(raw)
	if !ok || err != nil {
		return kongrpc.ArtideckLANNetwork{}, kongrpc.ArtideckLANUnavailable
	}
	var candidate kongrpc.ArtideckLANNetwork
	matches := 0
	for _, network := range networks {
		if network.ID == selection {
			return network, kongrpc.ArtideckLANReady
		}
		if network.Interface == iface && network.Subnet == prefix.Masked().String() {
			candidate = network
			matches++
		}
	}
	if matches == 1 {
		return candidate, kongrpc.ArtideckLANReady
	}
	return kongrpc.ArtideckLANNetwork{}, kongrpc.ArtideckLANUnavailable
}

func validateArtideckLANConfig(in kongrpc.PluginConfigureInput, rec kongrpc.ExtensionRecord, networks []kongrpc.ArtideckLANNetwork) (*kongrpc.ArtideckLANConfig, error) {
	if strings.TrimSpace(in.ID) != "artideck" || rec.Source != "official_catalog" || in.ProjectID != "" || in.ProjectOverride != nil || in.ClearProject || len(in.Settings) != 0 {
		return nil, errors.New("LAN access is a host setting for the official Artideck extension")
	}
	cfg := *in.ArtideckLAN
	if !cfg.Enabled {
		if rec.ArtideckLAN != nil {
			cfg.Network = rec.ArtideckLAN.Network
		} else {
			cfg.Network = ""
		}
		return &cfg, nil
	}
	if !isManagedArtideck(rec) || !slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermServiceLocalHTTP) {
		return nil, errors.New("enable Artideck and grant local HTTP access first")
	}
	network, state := selectArtideckLANNetwork(networks, cfg.Network)
	if state != kongrpc.ArtideckLANReady || cfg.Network != "" && cfg.Network != network.ID {
		return nil, errors.New("choose an available Artideck network")
	}
	cfg.Network = network.ID
	return &cfg, nil
}

func (m *ExtensionManager) configureArtideckLAN(ctx context.Context, in kongrpc.PluginConfigureInput) (kongrpc.ExtensionStatusInfo, error) {
	_, nodeVersion, nodeOK := m.ProbeNodeRuntime(ctx)
	networks := artideckLANNetworks()
	if err := ctx.Err(); err != nil {
		return kongrpc.ExtensionStatusInfo{}, err
	}
	m.mu.Lock()
	rec := m.index.Items["artideck"]
	cfg, err := validateArtideckLANConfig(in, rec, networks)
	if err != nil {
		m.mu.Unlock()
		return kongrpc.ExtensionStatusInfo{}, err
	}
	previous := rec
	if rec.ArtideckLAN == nil || *rec.ArtideckLAN != *cfg {
		rec.ArtideckLAN, rec.UpdatedAt = cfg, time.Now().UTC()
		m.index.Items["artideck"] = rec
		if err := m.saveIndexLocked(); err != nil {
			m.index.Items["artideck"] = previous
			m.mu.Unlock()
			return kongrpc.ExtensionStatusInfo{}, err
		}
	}
	changed := m.reconcileArtideckLANLocked(rec, networks)
	out := m.statusInfoLocked("artideck", rec, nodeOK, nodeVersion)
	m.mu.Unlock()
	if changed {
		m.notifyChanged(false)
	}
	return out, nil
}

func (m *ExtensionManager) refreshArtideckLAN() {
	m.mu.Lock()
	changed := m.refreshArtideckLANLocked()
	m.mu.Unlock()
	if changed {
		m.notifyChanged(false)
	}
}

func (m *ExtensionManager) refreshArtideckLANLocked() bool {
	rec := m.index.Items["artideck"]
	var networks []kongrpc.ArtideckLANNetwork
	if rec.Source == "official_catalog" && !m.artideck.lan.closed {
		networks = artideckLANNetworks()
	}
	return m.reconcileArtideckLANLocked(rec, networks)
}

func (m *ExtensionManager) reconcileArtideckLANLocked(rec kongrpc.ExtensionRecord, networks []kongrpc.ArtideckLANNetwork) bool {
	s := &m.artideck.lan
	if s.closed {
		return false
	}
	next := kongrpc.ArtideckLANStatus{Networks: networks, State: kongrpc.ArtideckLANOff}
	var selected kongrpc.ArtideckLANNetwork
	if cfg := rec.ArtideckLAN; cfg != nil {
		next.Enabled, next.Selection = cfg.Enabled, cfg.Network
		if cfg.Enabled {
			if isManagedArtideck(rec) && slices.Contains(rec.GrantedPermissions, kongrpc.ExtPermServiceLocalHTTP) {
				selected, next.State = selectArtideckLANNetwork(networks, cfg.Network)
			} else {
				next.State = kongrpc.ArtideckLANInactive
			}
		}
	}
	if s.binding != nil && (next.State != kongrpc.ArtideckLANReady || s.binding.network != selected) {
		s.binding.close()
		s.binding = nil
	}
	if next.State == kongrpc.ArtideckLANReady {
		next.Selection = selected.ID
		if s.binding == nil {
			binding, err := m.bindArtideckLAN(selected)
			if err != nil {
				m.logger.Printf("extmgr: bind Artideck LAN: %v", err)
				next.State = kongrpc.ArtideckLANBindFailed
			} else {
				s.binding = binding
			}
		}
		if s.binding != nil {
			next.URL = "http://" + s.binding.hub.Addr
		}
	}
	old := s.status
	s.status = next
	return old.Enabled != next.Enabled || old.Selection != next.Selection || old.State != next.State ||
		old.URL != next.URL || !slices.Equal(old.Networks, next.Networks)
}

func (m *ExtensionManager) closeArtideckLANLocked() {
	if b := m.artideck.lan.binding; b != nil {
		b.close()
		m.artideck.lan.binding = nil
	}
}

func (m *ExtensionManager) bindArtideckLAN(network kongrpc.ArtideckLANNetwork) (*artideckLANBinding, error) {
	subnet, err := netip.ParsePrefix(network.Subnet)
	if err != nil {
		return nil, err
	}
	var bindErr error
	for _, port := range []int{27319, 27320, 27321} {
		hub, err := net.Listen("tcp4", net.JoinHostPort(network.IP, strconv.Itoa(port)))
		if err != nil {
			bindErr = err
			continue
		}
		board, err := net.Listen("tcp4", net.JoinHostPort(network.IP, strconv.Itoa(port+10)))
		if err != nil {
			_ = hub.Close()
			bindErr = err
			continue
		}
		return m.serveArtideckLAN(network, subnet, hub, board), nil
	}
	return nil, bindErr
}

func (m *ExtensionManager) serveArtideckLAN(network kongrpc.ArtideckLANNetwork, subnet netip.Prefix, hub, board net.Listener) *artideckLANBinding {
	ctx, cancel := context.WithCancel(context.Background())
	b := &artideckLANBinding{network: network, subnet: subnet, cancel: cancel, transport: newArtideckLANTransport()}
	server := func(ln net.Listener, isBoard bool) *http.Server {
		return &http.Server{
			Addr:              ln.Addr().String(),
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       30 * time.Second,
			MaxHeaderBytes:    32 << 10,
			BaseContext:       func(net.Listener) context.Context { return ctx },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				m.handleArtideckLAN(w, r, b, isBoard)
			}),
		}
	}
	b.hub, b.board = server(hub, false), server(board, true)
	b.listeners = [2]net.Listener{hub, board}
	go b.hub.Serve(hub)
	go b.board.Serve(board)
	return b
}

func newArtideckLANTransport() *http.Transport {
	dial := &net.Dialer{Timeout: 3 * time.Second}
	return &http.Transport{
		DialContext:           dial.DialContext,
		MaxIdleConns:          12,
		MaxIdleConnsPerHost:   6,
		IdleConnTimeout:       30 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

func (b *artideckLANBinding) close() {
	b.cancel()
	for _, listener := range b.listeners {
		_ = listener.Close()
	}
	_ = b.hub.Close()
	_ = b.board.Close()
	b.transport.CloseIdleConnections()
}
