//go:build !ios && !android

package kongd

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"kong/internal/kongd/relay"
)

// relayClientManager manages the optional single control WebSocket registering this
// Kong server with a user-configured self-hosted `kong relay serve` endpoint.
// When RelayURL is empty, zero goroutines and zero network connections are kept.
type relayClientManager struct {
	owner *Server

	mu         sync.Mutex
	currentURL string
	cancel     context.CancelFunc
	closed     bool
}

func newRelayClientManager(s *Server) *relayClientManager {
	return &relayClientManager{owner: s}
}

func (m *relayClientManager) Reconcile(rawURL string) {
	urlStr := strings.TrimSpace(rawURL)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	if urlStr == m.currentURL {
		m.mu.Unlock()
		return
	}
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.currentURL = urlStr
	if urlStr == "" {
		m.mu.Unlock()
		m.setRelayStatus("disabled", "")
		return
	}
	cfg, err := relay.ParseURL(urlStr)
	if err != nil {
		m.mu.Unlock()
		m.setRelayStatus("error", err.Error())
		return
	}
	if cfg.Kind != relay.KindKongRelay {
		// TURN relays are allocated lazily on demand by clients/peers, not via a persistent host session.
		m.mu.Unlock()
		m.setRelayStatus("ready", "")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.mu.Unlock()

	m.setRelayStatus("connecting", "")
	go m.runLoop(ctx, cfg)
}

func (m *relayClientManager) runLoop(ctx context.Context, cfg relay.Config) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		m.setRelayStatus("connecting", "")
		err := relay.RunHostSession(ctx, cfg, m.owner.hostID, func() {
			backoff = 2 * time.Second
			m.setRelayStatus("connected", "")
		}, func(rawConn net.Conn) {
			if m.owner.p2p != nil {
				m.owner.p2p.ServeRelayedConn(rawConn)
			} else {
				_ = rawConn.Close()
			}
		})
		if ctx.Err() != nil {
			return
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		m.setRelayStatus("error", errMsg)

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (m *relayClientManager) setRelayStatus(state, errMsg string) {
	m.owner.mu.Lock()
	changed := m.owner.network.RelayState != state || m.owner.network.RelayError != errMsg
	m.owner.network.RelayState = state
	m.owner.network.RelayError = errMsg
	if changed {
		m.owner.broadcastAllLocked("network_changed", nil)
	}
	m.owner.mu.Unlock()
}

func (m *relayClientManager) Close() {
	m.mu.Lock()
	m.closed = true
	cancel := m.cancel
	m.cancel = nil
	m.currentURL = ""
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
