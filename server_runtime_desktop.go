//go:build !ios && !android

package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongd"
	"kong/internal/kongd/sshtunnel"
)

func (a *app) startServerRuntime() {
	a.connectServerAsync()
	a.superviseLocalServer()
}

func (a *app) remoteHostStore() remoteHostStore {
	if !a.server.connected || a.server.client == nil {
		return nil
	}
	return a.server.client
}

func remoteServerMissing(err error) bool { return errors.Is(err, sshtunnel.ErrRemoteKongMissing) }

func (a *app) installRemoteServerOverSSH(serverID string, onDone func(error)) {
	sid := normalizeServerID(serverID)
	a.hub.mu.Lock()
	st := a.hub.conns[sid]
	if st == nil || st.installing {
		a.hub.mu.Unlock()
		return
	}
	var sshEndpoint string
	for _, ep := range st.record.Endpoints {
		if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
			sshEndpoint = strings.TrimSpace(ep)
			break
		}
	}
	if sshEndpoint == "" {
		a.hub.mu.Unlock()
		if onDone != nil {
			onDone(errors.New("no ssh:// endpoint configured for this host"))
		}
		return
	}
	st.installing = true
	st.lastErr = ""
	rec := st.record
	a.hub.mu.Unlock()
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := sshtunnel.Install(ctx, sshtunnel.InstallOptions{
			Endpoint:       sshEndpoint,
			Version:        kongd.Version,
			SSHAgent:       rec.SSHAgent,
			AskpassHandler: a.sshPrompts.HandlerForHost(sid, rec.Label),
		})
		mygo.RunOnMain(func() {
			a.hub.mu.Lock()
			if cur := a.hub.conns[sid]; cur != nil {
				cur.installing = false
				if err != nil {
					cur.lastErr = err.Error()
				} else {
					cur.needsInstall = false
				}
			}
			a.hub.mu.Unlock()
			if err == nil {
				a.connectRemoteHostAsync(sid)
			}
			if onDone != nil {
				onDone(err)
			}
			a.invalidateAllWindows()
		})
	}()
}

// qualifyCodexIndex namespaces all Project/Session IDs belonging to a remote server.
