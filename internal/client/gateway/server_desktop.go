//go:build !ios && !android

package gateway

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
)

func (g *Manager) StartServerRuntime() {
	g.EnsureLocalServerConfig()
	g.InitClientCache()
	g.host.SyncUIDispatchEvidence()
	g.ConnectServerAsync()
	g.SuperviseLocalServer()
}

func (g *Manager) IsTestManagedServer(stateDir string) bool {
	return g.host.WithE2E() || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" || pathfmt.IsIsolatedStateDir(stateDir)
}

func (*Manager) TriggerMobileAutoConnectIfNeeded() {}
func (*Manager) ProbeMobileIngressIfOffline()      {}

func (g *Manager) IsTestAutoQuit() bool {
	if g.host.WithE2E() || strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "" {
		return true
	}
	if g == nil {
		return false
	}
	return strings.TrimSpace(g.srv.Cfg.StateDir) != "" && pathfmt.IsIsolatedStateDir(g.srv.Cfg.StateDir)
}

func (g *Manager) ApplyDesktopServerPolicy(cfg *daemonctl.Config) {
	if cfg == nil {
		return
	}
	cfg.StageBin = true
	if g.IsTestManagedServer(cfg.StateDir) {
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
func (g *Manager) EnsureLocalServerConfig() {
	if strings.TrimSpace(g.srv.Cfg.StateDir) != "" {
		return
	}
	cfg, err := daemonctl.ResolveLocalServerConfig("")
	if err != nil {
		return
	}
	cfg.KeepAlive = true
	g.ApplyDesktopServerPolicy(&cfg)
	g.srv.Cfg = cfg
}

// stopIsolatedServerIfIdle stops a test/E2E auto-exit server immediately on
// app quit so isolated test runs never leave background server processes behind.
func (g *Manager) StopIsolatedServerIfIdle() {
	if g == nil || !g.srv.Cfg.ExitEmpty {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if gw := g.Gateway(); gw != nil && g.srv.Status.ExitEmpty {
		_, _, _ = gw.CallNodeRaw(ctx, "", "server.stop", map[string]any{"if_idle": true, "force": true})
		return
	}
	if g.Gateway() == nil && strings.TrimSpace(g.srv.Cfg.StateDir) != "" && pathfmt.IsIsolatedStateDir(g.srv.Cfg.StateDir) {
		probeCtx, probeCancel := context.WithTimeout(ctx, 300*time.Millisecond)
		st, err := daemonctl.ProbeStatus(probeCtx, g.srv.Cfg.SocketPath)
		probeCancel()
		if err == nil && st.Running && st.ExitEmpty {
			_ = daemonctl.Stop(ctx, g.srv.Cfg, daemonctl.StopOptions{IfIdle: true, Force: true})
		}
	}
}

func (g *Manager) RemoteHostStore() RemoteHostStore {
	cli := g.ActiveKongdClient()
	if !g.srv.Connected || cli == nil {
		return nil
	}
	return cli
}

func (g *Manager) InstallRemoteServerOverSSH(serverID string, onDone func(error)) {
	sid := pathfmt.NormalizeServerID(serverID)
	g.rt.Mu.Lock()
	st := g.rt.Nodes[sid]
	if st == nil || st.Installing {
		g.rt.Mu.Unlock()
		return
	}
	var sshEndpoint string
	for _, ep := range st.Record.Endpoints {
		if strings.HasPrefix(strings.TrimSpace(ep), "ssh://") {
			sshEndpoint = strings.TrimSpace(ep)
			break
		}
	}
	if sshEndpoint == "" {
		g.rt.Mu.Unlock()
		if onDone != nil {
			onDone(errors.New("no ssh:// endpoint configured for this host"))
		}
		return
	}
	st.Installing = true
	st.LastErr = ""
	rec := st.Record
	g.rt.Mu.Unlock()
	g.BumpStateRev()
	g.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := sshtunnel.Install(ctx, sshtunnel.InstallOptions{
			Endpoint:       sshEndpoint,
			Version:        kongproto.Version,
			SSHAgent:       rec.SSHAgent,
			AskpassHandler: g.host.SSHAskpassHandler(sid, rec.Label),
		})
		mygo.RunOnMain(func() {
			g.rt.Mu.Lock()
			if cur := g.rt.Nodes[sid]; cur != nil {
				cur.Installing = false
				if err != nil {
					cur.LastErr = err.Error()
				} else {
				}
			}
			g.rt.Mu.Unlock()
			g.BumpStateRev()
			if err == nil {
				g.RetryRemoteHostAsync(sid)
			}
			if onDone != nil {
				onDone(err)
			}
			g.host.InvalidateAllWindows()
		})
	}()
}

func (*Manager) StartOrUpdateMobileHostConnector(bool)                                          {}
func (*Manager) NotifyMobileSessionLost(error)                                                  {}
func (*Manager) NotifyMobileIngressPresence(kongproto.NodePresenceState, string, string, int64) {}
func (*Manager) UpdateMobileConnectorFromBootstrapStore()                                       {}
