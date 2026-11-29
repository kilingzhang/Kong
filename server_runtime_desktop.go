//go:build !ios && !android

package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/transport/sshtunnel"
	creationui "kong/internal/ui/creation"
)

func (a *app) startServerRuntime() {
	a.ensureLocalServerConfig()
	a.initClientCache()
	a.shell().SyncUIDispatchEvidence()
	a.connectServerAsync()
	a.superviseLocalServer()
}

func (a *app) isTestManagedServer(stateDir string) bool {
	return creationui.WithE2E || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" || pathfmt.IsIsolatedStateDir(stateDir)
}

func (*app) triggerMobileAutoConnectIfNeeded() {}

func (a *app) isTestAutoQuit() bool {
	if creationui.WithE2E || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" {
		return true
	}
	if a == nil {
		return false
	}
	return strings.TrimSpace(a.server.cfg.StateDir) != "" && pathfmt.IsIsolatedStateDir(a.server.cfg.StateDir)
}

func (a *app) applyDesktopServerPolicy(cfg *daemonctl.Config) {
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
	cfg, err := daemonctl.ResolveLocalServerConfig("")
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
	if gw := a.gateway(); gw != nil && a.server.status.ExitEmpty {
		_, _, _ = gw.CallNodeRaw(ctx, "", "server.stop", map[string]any{"if_idle": true, "force": true})
		return
	}
	if a.gateway() == nil && strings.TrimSpace(a.server.cfg.StateDir) != "" && pathfmt.IsIsolatedStateDir(a.server.cfg.StateDir) {
		probeCtx, probeCancel := context.WithTimeout(ctx, 300*time.Millisecond)
		st, err := daemonctl.ProbeStatus(probeCtx, a.server.cfg.SocketPath)
		probeCancel()
		if err == nil && st.Running && st.ExitEmpty {
			_ = daemonctl.Stop(ctx, a.server.cfg, daemonctl.StopOptions{IfIdle: true, Force: true})
		}
	}
}

func (a *app) remoteHostStore() remoteHostStore {
	cli := a.activeKongdClient()
	if !a.server.connected || cli == nil {
		return nil
	}
	return cli
}

func (a *app) installRemoteServerOverSSH(serverID string, onDone func(error)) {
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	st := a.gw.nodes[sid]
	if st == nil || st.installing {
		a.gw.mu.Unlock()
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
		a.gw.mu.Unlock()
		if onDone != nil {
			onDone(errors.New("no ssh:// endpoint configured for this host"))
		}
		return
	}
	st.installing = true
	st.lastErr = ""
	rec := st.record
	a.gw.mu.Unlock()
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := sshtunnel.Install(ctx, sshtunnel.InstallOptions{
			Endpoint:       sshEndpoint,
			Version:        kongproto.Version,
			SSHAgent:       rec.SSHAgent,
			AskpassHandler: a.subsystems.devices.SSHPrompts.HandlerForHost(sid, rec.Label),
		})
		mygo.RunOnMain(func() {
			a.gw.mu.Lock()
			if cur := a.gw.nodes[sid]; cur != nil {
				cur.installing = false
				if err != nil {
					cur.lastErr = err.Error()
				} else {
				}
			}
			a.gw.mu.Unlock()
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

func (*app) startOrUpdateMobileHostConnector(bool)                                          {}
func (*app) notifyMobileSessionLost(error)                                                  {}
func (*app) notifyMobileIngressPresence(kongproto.NodePresenceState, string, string, int64) {}
func (*app) updateMobileConnectorFromBootstrapStore()                                       {}
