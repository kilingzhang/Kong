//go:build !ios && !android

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongd"
	"kong/internal/kongd/sshtunnel"
)

func (a *app) startServerRuntime() {
	a.ensureLocalServerConfig()
	a.syncUIDispatchEvidence()
	a.connectServerAsync()
	a.superviseLocalServer()
}

func (a *app) isTestManagedServer(stateDir string) bool {
	return creationWithE2E || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" || kongd.IsIsolatedStateDir(stateDir)
}

func (a *app) isTestAutoQuit() bool {
	if creationWithE2E || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" {
		return true
	}
	if a == nil {
		return false
	}
	return strings.TrimSpace(a.server.cfg.StateDir) != "" && kongd.IsIsolatedStateDir(a.server.cfg.StateDir)
}

func (a *app) applyDesktopServerPolicy(cfg *kongd.Config) {
	if cfg == nil {
		return
	}
	cfg.StageBin = true
	if a.isTestManagedServer(cfg.StateDir) {
		cfg.KeepAlive = false
		cfg.ExitEmpty = true
		return
	}
	cfg.KeepAlive = cfg.KeepAlive || strings.TrimSpace(cfg.StateDir) == ""
}

// ensureLocalServerConfig pins the desktop app to its own state directory
// before any launchd job or helper activation is derived from the environment.
// Inherited KONG_SERVER/KONG_SERVER_SOCK values can point at an older spelling
// of the same socket and must not create a second server identity.
func (a *app) ensureLocalServerConfig() {
	if strings.TrimSpace(a.server.cfg.StateDir) != "" {
		return
	}
	cfg, err := kongd.ResolveLocalServerConfig("")
	if err != nil {
		return
	}
	cfg.KeepAlive = true
	a.applyDesktopServerPolicy(&cfg)
	a.server.cfg = cfg
}

// stopIsolatedServerIfIdle stops a test/E2E auto-exit server immediately on
// app quit so isolated test runs never leave background server processes behind.
func (a *app) stopIsolatedServerIfIdle() {
	if a == nil || !a.server.cfg.ExitEmpty {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if client := a.server.client; client != nil && a.server.status.ExitEmpty {
		_, _ = client.CallRaw(ctx, "server.stop", map[string]any{"if_idle": true, "force": true})
		return
	}
	if a.server.client == nil && strings.TrimSpace(a.server.cfg.StateDir) != "" && kongd.IsIsolatedStateDir(a.server.cfg.StateDir) {
		probeCtx, probeCancel := context.WithTimeout(ctx, 300*time.Millisecond)
		st, err := kongd.ProbeStatus(probeCtx, a.server.cfg.SocketPath)
		probeCancel()
		if err == nil && st.Running && st.ExitEmpty {
			_ = kongd.Stop(ctx, a.server.cfg, kongd.StopOptions{IfIdle: true, Force: true})
		}
	}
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
				a.retryRemoteHostAsync(sid)
			}
			if onDone != nil {
				onDone(err)
			}
			a.invalidateAllWindows()
		})
	}()
}

// qualifyCodexIndex namespaces all Project/Session IDs belonging to a remote server.
