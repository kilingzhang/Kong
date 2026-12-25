//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"path/filepath"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// restartableDriver is busy: it restarts only when forced.
type restartableDriver struct {
	*scriptedMockDriver
	forced []bool
}

func (d *restartableDriver) RestartRuntime(force bool) (restarted, deferred bool) {
	d.forced = append(d.forced, force)
	return force, !force
}

// "Restart now" in an agent's settings was answered with method_not_found: the
// request never reached the case that handles it.
func TestRestartNowReachesTheAgent(t *testing.T) {
	scrubLiveKongEnv(t)
	drv := &restartableDriver{scriptedMockDriver: newScriptedMockDriver(agentproto.DriverCodex, nil)}
	dir := t.TempDir()
	srv, err := NewServer(daemonctl.Config{
		StateDir:       dir,
		SocketPath:     filepath.Join(dir, "s.sock"),
		AllowAnonymous: true,
	}, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		AgentDrivers: map[string]agentsvc.ProviderDriver{agentproto.DriverCodex: drv},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })

	local := kongproto.Principal{Transport: "internal"}
	caller := newTestConn("settings", local, nil).cl
	for _, force := range []bool{false, true} {
		payload, _ := json.Marshal(map[string]any{"driver": agentproto.EngineCodex, "force": force})
		raw, apiErr := srv.dispatchMethod(context.Background(), caller, local, "provider.runtime.restart", payload)
		if apiErr != nil {
			t.Fatalf("force %v: %+v", force, apiErr)
		}
		var out agentproto.ProviderRuntimeRestartResponse
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out.Result.Restarted != force || out.Result.Deferred == force {
			t.Fatalf("force %v: result = %+v", force, out.Result)
		}
	}
	if len(drv.forced) != 2 || drv.forced[0] || !drv.forced[1] {
		t.Fatalf("driver saw force = %v, want [false true]", drv.forced)
	}
}
