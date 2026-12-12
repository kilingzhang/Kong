// Mesh profile synchronization target for the Tear model tests.
//
// It drives the real gateway.ProfileSync state machine against a scripted
// inline gateway. The fake server either accepts the pushed profile (assigning
// the next revision), fails the RPC, or ignores the pushed font size the way an
// older server ignores an unknown field. Everything runs synchronously so the
// model can reason about call counts and applied-profile counts.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sync"

	"kong/internal/client/gateway"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type profileSyncAction struct {
	Op       string  `json:"op"`
	Revision uint64  `json:"revision"`
	Font     float64 `json:"font"`
	Mode     string  `json:"mode"`
}

type profileView struct {
	Revision uint64  `json:"revision"`
	FontSize float64 `json:"fontSize"`
}

type prefsView struct {
	FontSize float64 `json:"fontSize"`
}

type profileSyncReply struct {
	Loaded      bool        `json:"loaded"`
	Current     profileView `json:"current"`
	Prefs       prefsView   `json:"prefs"`
	Server      profileView `json:"server"`
	Applied     int         `json:"applied"`
	Calls       int         `json:"calls"`
	Invalidated int         `json:"invalidated"`
	Mode        string      `json:"mode"`
}

type fakeProfileGateway struct {
	mu       sync.Mutex
	mode     string
	current  kongproto.MeshProfile
	calls    int
	applied  int
	invalids int
}

func (g *fakeProfileGateway) CallNode(_ context.Context, _ string, method string, params any, out any) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls++
	if method != "config.mesh.set" {
		return fmt.Errorf("unexpected method %q", method)
	}
	req, ok := params.(map[string]any)
	if !ok {
		return fmt.Errorf("unexpected params type %T", params)
	}
	profile, ok := req["profile"].(kongproto.MeshProfile)
	if !ok {
		return fmt.Errorf("unexpected profile type %T", req["profile"])
	}
	switch g.mode {
	case "fail":
		return fmt.Errorf("tear profilesync: rpc failure requested")
	case "reconcile":
		// An older server that does not understand the client's field keeps
		// its own profile unchanged.
		*out.(*kongproto.MeshProfile) = g.current
		return nil
	default:
		next := profile
		if g.current.Revision > next.Revision {
			next.Revision = g.current.Revision
		}
		next.Revision++
		g.current = next
		*out.(*kongproto.MeshProfile) = next
		return nil
	}
}

func (g *fakeProfileGateway) CallNodeRaw(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, nil
}
func (g *fakeProfileGateway) Bootstrap(context.Context) (kongrpc.BootstrapOutput, error) {
	return kongrpc.BootstrapOutput{}, nil
}
func (g *fakeProfileGateway) DialRaw(context.Context) (net.Conn, error) { return nil, nil }
func (g *fakeProfileGateway) PrepareNodeHTTPRequest(*http.Request)      {}
func (g *fakeProfileGateway) RawClient() *kongrpc.Client                { return nil }
func (g *fakeProfileGateway) HostID() string                            { return "host:tear" }
func (g *fakeProfileGateway) Endpoint() string                          { return "" }
func (g *fakeProfileGateway) Connected() bool                           { return true }
func (g *fakeProfileGateway) SupportsFeature(string) bool               { return true }
func (g *fakeProfileGateway) Close(context.Context) error               { return nil }

func (g *fakeProfileGateway) snapshot() (profileView, int, int, int, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return profileView{Revision: g.current.Revision, FontSize: g.current.Interface.FontSize},
		g.calls, g.applied, g.invalids, g.mode
}

func (g *fakeProfileGateway) setMode(mode string) {
	g.mu.Lock()
	g.mode = mode
	g.mu.Unlock()
}

func (g *fakeProfileGateway) seed(mp kongproto.MeshProfile) {
	g.mu.Lock()
	if mp.Revision >= g.current.Revision {
		g.current = mp
	}
	g.mu.Unlock()
}

// resetServer models switching to another ingress gateway with its own,
// independent profile revision sequence.
func (g *fakeProfileGateway) resetServer() {
	g.mu.Lock()
	g.current = kongproto.DefaultMeshProfile()
	g.mu.Unlock()
}

func (g *fakeProfileGateway) countApplied() {
	g.mu.Lock()
	g.applied++
	g.mu.Unlock()
}

type fakeProfileHost struct {
	gw    *fakeProfileGateway
	prefs prefs.Preferences
}

func (h *fakeProfileHost) Gateway() gateway.Client   { return h.gw }
func (h *fakeProfileHost) Prefs() *prefs.Preferences { return &h.prefs }
func (h *fakeProfileHost) IsInlineTestGateway() bool { return true }
func (h *fakeProfileHost) RunAgentRPC(fn func())     { fn() }
func (h *fakeProfileHost) PostUIUpdate(fn func())    { fn() }
func (h *fakeProfileHost) TargetNodeID(id string) string {
	if id == gateway.LocalServerID {
		return ""
	}
	return id
}
func (h *fakeProfileHost) StoreNodeConfig(string, kongproto.NodeConfig) {}
func (h *fakeProfileHost) NodeConfigFor(string) (kongproto.NodeConfig, bool) {
	return kongproto.NodeConfig{}, false
}
func (h *fakeProfileHost) HasControlBackendFor(string) bool { return true }
func (h *fakeProfileHost) OnLocalNodeConfigUpdated(nc kongproto.NodeConfig) {
	gateway.ApplyLocalNodeConfigToPrefs(&h.prefs, nc)
}
func (h *fakeProfileHost) OnMeshProfileAppliedLive(kongproto.MeshProfile) { h.gw.countApplied() }
func (h *fakeProfileHost) InvalidateSettingsAndAllWindows() {
	h.gw.mu.Lock()
	h.gw.invalids++
	h.gw.mu.Unlock()
}

type profileSyncServer struct {
	mu   sync.Mutex
	host *fakeProfileHost
	ps   *gateway.ProfileSync
}

func newProfileSyncServer() *profileSyncServer {
	gw := &fakeProfileGateway{mode: "accept", current: kongproto.DefaultMeshProfile()}
	h := &fakeProfileHost{gw: gw, prefs: prefs.Default()}
	return &profileSyncServer{host: h, ps: gateway.NewProfileSync(h)}
}

func (s *profileSyncServer) reply() profileSyncReply {
	current := s.ps.Current()
	server, calls, applied, invalids, mode := s.host.gw.snapshot()
	return profileSyncReply{
		Loaded: s.ps.Loaded(),
		Current: profileView{
			Revision: current.Revision,
			FontSize: current.Interface.FontSize,
		},
		Prefs:       prefsView{FontSize: s.host.prefs.Interface.FontSize},
		Server:      server,
		Applied:     applied,
		Calls:       calls,
		Invalidated: invalids,
		Mode:        mode,
	}
}

func (s *profileSyncServer) handle(req request) response {
	var a profileSyncAction
	if err := json.Unmarshal(req.Action, &a); err != nil {
		return response{ID: req.ID, Error: err.Error()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch a.Op {
	case "set_pref":
		s.host.prefs.Interface.FontSize = a.Font
	case "apply_live":
		mp := kongproto.DefaultMeshProfile()
		mp.Revision = a.Revision
		mp.Interface.FontSize = a.Font
		s.host.gw.seed(mp)
		s.ps.ApplyServerLive(mp)
	case "push":
		s.ps.PushMeshProfileAsync()
	case "flush":
		s.ps.FlushPending()
	case "reset":
		s.ps.ResetOnGatewaySwitch()
		s.host.gw.resetServer()
	case "set_mode":
		if a.Mode != "accept" && a.Mode != "fail" && a.Mode != "reconcile" {
			return response{ID: req.ID, Error: fmt.Sprintf("unknown mode %q", a.Mode)}
		}
		s.host.gw.setMode(a.Mode)
	case "snapshot":
	default:
		return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
	return response{ID: req.ID, OK: true, Result: s.reply()}
}
