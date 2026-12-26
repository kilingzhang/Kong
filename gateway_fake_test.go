package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"kong/internal/agentsvc"
	"kong/internal/client/gateway"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type (
	meshNodeState             = gateway.MeshNodeState
	hostPresenceView          = gateway.HostPresenceView
	meshNodeProviderSnapshots = gateway.MeshNodeProviderSnapshots
)

// FakeGatewayCall records one RPC sent by the stateless UI client to GatewayClient.
type FakeGatewayCall struct {
	NodeID string
	Method string
	Params json.RawMessage
}

// FakeGatewayHandler handles one mocked RPC call in memory with zero processes or disk.
type FakeGatewayHandler func(ctx context.Context, nodeID string, params json.RawMessage) (any, error)

// FakeGateway is a pure in-memory GatewayClient test double enabling millisecond,
// zero-process, zero-disk ui.Tester tests that assert both UI rendering and outgoing RPCs.
type FakeGateway struct {
	mu          sync.Mutex
	hostID      string
	endpoint    string
	connected   bool
	seq         uint64
	bootstrap   kongrpc.BootstrapOutput
	handlers    map[string]FakeGatewayHandler
	nodeHandler map[string]map[string]FakeGatewayHandler
	fallback    func(ctx context.Context, nodeID, method string, params json.RawMessage) (any, error)
	termClient  *kongrpc.Client
	calls       []FakeGatewayCall
	onEvent     func(kongrpc.SequencedEvent)
}

func newFakeGateway(hostID string) *FakeGateway {
	if strings.TrimSpace(hostID) == "" {
		hostID = "host:fake-gateway"
	}
	mp := kongproto.DefaultMeshProfile()
	nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
	return &FakeGateway{
		hostID:      hostID,
		endpoint:    "fake://" + hostID,
		connected:   true,
		handlers:    make(map[string]FakeGatewayHandler),
		nodeHandler: make(map[string]map[string]FakeGatewayHandler),
		bootstrap: kongrpc.BootstrapOutput{
			ServerStatus: kongproto.ServerStatus{
				Running: true,
				HostID:  hostID,
			},
			MeshProfile: &mp,
			NodeConfig:  &nc,
		},
	}
}

func (f *FakeGateway) Handle(method string, fn FakeGatewayHandler) {
	f.mu.Lock()
	f.handlers[method] = fn
	f.mu.Unlock()
}

func (f *FakeGateway) HandleNode(nodeID, method string, fn FakeGatewayHandler) {
	f.mu.Lock()
	if f.nodeHandler[nodeID] == nil {
		f.nodeHandler[nodeID] = make(map[string]FakeGatewayHandler)
	}
	f.nodeHandler[nodeID][method] = fn
	f.mu.Unlock()
}

func (f *FakeGateway) SetBootstrap(boot kongrpc.BootstrapOutput) {
	f.mu.Lock()
	f.bootstrap = boot
	f.mu.Unlock()
}

func (f *FakeGateway) Calls() []FakeGatewayCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]FakeGatewayCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *FakeGateway) CallCount(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Method == method {
			n++
		}
	}
	return n
}

func (f *FakeGateway) EmitEvent(nodeID, eventType string, payload any) {
	raw, _ := json.Marshal(payload)
	f.mu.Lock()
	f.seq++
	ev := kongrpc.SequencedEvent{
		Type:   eventType,
		NodeID: nodeID,
		Seq:    f.seq,
		Data:   raw,
	}
	cb := f.onEvent
	f.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

func (f *FakeGateway) CallNode(ctx context.Context, nodeID, method string, params any, out any) error {
	raw, err := f.CallNodeRaw(ctx, nodeID, method, params)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 && string(raw) != "null" {
		if uErr := json.Unmarshal(raw, out); uErr != nil {
			return uErr
		}
	}
	return nil
}

func (f *FakeGateway) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error) {
	var rawParams json.RawMessage
	if params != nil {
		if existing, ok := params.(json.RawMessage); ok {
			rawParams = existing
		} else {
			b, err := json.Marshal(params)
			if err != nil {
				return nil, err
			}
			rawParams = b
		}
	}
	f.mu.Lock()
	if !f.connected {
		f.mu.Unlock()
		return nil, errors.New("fake gateway disconnected")
	}
	f.calls = append(f.calls, FakeGatewayCall{NodeID: nodeID, Method: method, Params: rawParams})
	var h FakeGatewayHandler
	if nodeID != "" {
		if nh := f.nodeHandler[nodeID]; nh != nil {
			h = nh[method]
		}
	}
	if h == nil {
		h = f.handlers[method]
	}
	fb := f.fallback
	termCli := f.termClient
	f.mu.Unlock()

	if h == nil && termCli != nil && strings.HasPrefix(method, "terminal.") {
		return termCli.CallNodeRaw(ctx, nodeID, method, rawParams)
	}
	if h == nil {
		if fb != nil {
			res, err := fb(ctx, nodeID, method, rawParams)
			if err != nil {
				return nil, err
			}
			if res == nil {
				return json.RawMessage(`{}`), nil
			}
			if rawRes, ok := res.(json.RawMessage); ok {
				return rawRes, nil
			}
			b, err := json.Marshal(res)
			if err != nil {
				return nil, err
			}
			return json.RawMessage(b), nil
		}
		switch method {
		case "config.mesh.get":
			f.mu.Lock()
			var mp kongproto.MeshProfile
			if f.bootstrap.MeshProfile != nil {
				mp = *f.bootstrap.MeshProfile
			} else {
				mp = kongproto.DefaultMeshProfile()
			}
			f.mu.Unlock()
			b, _ := json.Marshal(mp)
			return json.RawMessage(b), nil
		case "config.mesh.set":
			var in kongproto.MeshProfileSetInput
			if err := json.Unmarshal(rawParams, &in); err != nil {
				return nil, err
			}
			next := in.Profile
			kongrpc.NormalizeMeshProfile(&next)
			f.mu.Lock()
			var prevRev uint64
			if f.bootstrap.MeshProfile != nil {
				prevRev = f.bootstrap.MeshProfile.Revision
			}
			next.Revision = prevRev + 1
			cp := next
			f.bootstrap.MeshProfile = &cp
			f.mu.Unlock()
			b, _ := json.Marshal(next)
			return json.RawMessage(b), nil
		case "config.node.get":
			f.mu.Lock()
			nc := kongproto.DefaultNodeConfig(kongproto.ServerSettings{})
			isRemote := nodeID != "" && !strings.EqualFold(nodeID, localServerID) && !strings.EqualFold(nodeID, "self") && !strings.EqualFold(nodeID, f.hostID)
			if isRemote {
				for _, mn := range f.bootstrap.MeshNodes {
					if strings.EqualFold(mn.ID, nodeID) || (mn.HostID != "" && strings.EqualFold(mn.HostID, nodeID)) {
						if mn.NodeConfig != nil {
							nc = *mn.NodeConfig
						}
						break
					}
				}
			} else if f.bootstrap.NodeConfig != nil {
				nc = *f.bootstrap.NodeConfig
			}
			f.mu.Unlock()
			b, _ := json.Marshal(nc)
			return json.RawMessage(b), nil
		case "config.node.set":
			var in kongproto.NodeConfigSetInput
			if err := json.Unmarshal(rawParams, &in); err != nil {
				return nil, err
			}
			next := in.Config
			kongrpc.NormalizeNodeConfig(&next)
			f.mu.Lock()
			isRemote := nodeID != "" && !strings.EqualFold(nodeID, localServerID) && !strings.EqualFold(nodeID, "self") && !strings.EqualFold(nodeID, f.hostID)
			if isRemote {
				var prevRev uint64
				foundIdx := -1
				for i, mn := range f.bootstrap.MeshNodes {
					if strings.EqualFold(mn.ID, nodeID) || (mn.HostID != "" && strings.EqualFold(mn.HostID, nodeID)) {
						foundIdx = i
						if mn.NodeConfig != nil {
							prevRev = mn.NodeConfig.Revision
						}
						break
					}
				}
				next.Revision = prevRev + 1
				cp := next
				if foundIdx >= 0 {
					f.bootstrap.MeshNodes[foundIdx].NodeConfig = &cp
				}
			} else {
				var prevRev uint64
				if f.bootstrap.NodeConfig != nil {
					prevRev = f.bootstrap.NodeConfig.Revision
				}
				next.Revision = prevRev + 1
				cp := next
				f.bootstrap.NodeConfig = &cp
			}
			f.mu.Unlock()
			b, _ := json.Marshal(next)
			return json.RawMessage(b), nil
		}
		return nil, fmt.Errorf("fake gateway: unhandled method %q (node=%q)", method, nodeID)
	}
	res, err := h(ctx, nodeID, rawParams)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return json.RawMessage(`{}`), nil
	}
	if rawRes, ok := res.(json.RawMessage); ok {
		return rawRes, nil
	}
	b, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

// ReadNodeFile sends what the fs.read handler of the computer says is in the
// file. An fs.read call therefore stands for a file sent.
func (f *FakeGateway) ReadNodeFile(ctx context.Context, ask kongrpc.FileAsk, dst io.Writer) (kongrpc.FileSent, error) {
	var out kongrpc.FSReadOutput
	if err := f.CallNode(ctx, ask.Node, "fs.read", kongrpc.FSReadInput{Path: ask.Path}, &out); err != nil {
		return kongrpc.FileSent{}, err
	}
	data := []byte(out.Content)
	if out.Encoding == "base64" {
		var err error
		if data, err = base64.StdEncoding.DecodeString(out.Content); err != nil {
			return kongrpc.FileSent{}, err
		}
	}
	sent := kongrpc.FileSent{Tag: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
	if ask.Known == sent.Tag {
		sent.Unchanged = true
		return sent, nil
	}
	part := data[min(ask.From, sent.Size):]
	if ask.First > 0 {
		part = part[:min(ask.First, int64(len(part)))]
	}
	if ask.Begin != nil {
		if err := ask.Begin(sent); err != nil {
			return sent, err
		}
	}
	n, err := dst.Write(part)
	sent.Written = int64(n)
	return sent, err
}

// DownloadImagePreview sends pictures as they are.
func (f *FakeGateway) DownloadImagePreview(ctx context.Context, ask kongrpc.ImageAsk, dst io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	sent, err := f.ReadNodeFile(ctx, kongrpc.FileAsk{Node: ask.Node, Path: ask.Path, Known: ask.Known}, dst)
	return kongrpc.ImagePreviewMeta{OriginalSize: sent.Size, BytesWritten: sent.Written, Tag: sent.Tag, Unchanged: sent.Unchanged}, false, err
}

func (f *FakeGateway) Bootstrap(ctx context.Context) (kongrpc.BootstrapOutput, error) {
	f.mu.Lock()
	if !f.connected {
		f.mu.Unlock()
		return kongrpc.BootstrapOutput{}, errors.New("fake gateway disconnected")
	}
	boot := f.bootstrap
	f.mu.Unlock()
	return boot, nil
}

func (f *FakeGateway) DialRaw(context.Context) (net.Conn, error) {
	return nil, errors.New("fake gateway does not support raw TCP dialing")
}

func (f *FakeGateway) PrepareNodeHTTPRequest(*http.Request) {}
func (f *FakeGateway) IsInlineTestDouble() bool             { return true }
func (f *FakeGateway) RawClient() *kongrpc.Client {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.termClient
}
func (f *FakeGateway) HostID() string   { return f.hostID }
func (f *FakeGateway) Endpoint() string { return f.endpoint }
func (f *FakeGateway) Connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}
func (f *FakeGateway) SupportsFeature(string) bool { return true }
func (f *FakeGateway) Close(context.Context) error {
	f.mu.Lock()
	f.connected = false
	f.mu.Unlock()
	return nil
}

// setTestGateway attaches a pure in-memory FakeGateway to app and hydrates its
// bootstrap state immediately with zero subprocesses, sockets, or disk files.
func (a *app) setTestGateway(gw *FakeGateway) {
	if gw == nil {
		a.gwMgr().SetActiveGateway(nil, "", "", "", 0)
		a.server.Connected = false
		return
	}
	a.gwMgr().SetActiveGateway(gw, gw.HostID(), "Fake Gateway", "local", 0)
	a.server.Connected = gw.Connected()
	if boot, err := gw.Bootstrap(context.Background()); err == nil {
		a.gwMgr().ApplyBootstrapSnapshot(boot)
	}
}

// setTestAgentService wires a pure in-memory FakeGateway backed by
// kongd.NewInMemoryAgentDispatcher(svc), routing 100% of client RPCs through
// GatewayClient.CallNode without any in-process localSvc fallback in production.
func (a *app) setTestAgentService(svc *agentsvc.Service) *FakeGateway {
	if svc == nil {
		a.setTestGateway(nil)
		return nil
	}
	savedPrefs := a.prefs
	savedMotion := a.motion
	disp := kongd.NewInMemoryAgentDispatcher(svc)
	gw := newFakeGateway("host:test-local")
	gw.bootstrap.MeshProfile = nil // preserve test's pre-configured a.prefs & a.motion
	gw.bootstrap.NodeConfig = nil
	gw.bootstrap.Drafts = svc.ListDrafts()
	gw.fallback = func(ctx context.Context, _ string, method string, params json.RawMessage) (any, error) {
		return disp.Dispatch(ctx, method, params)
	}
	// Tests never read the picture of the account they run in.
	gw.Handle("agent.bots.user_picture.get", func(context.Context, string, json.RawMessage) (any, error) {
		return agentproto.BotAvatarImage{}, nil
	})
	a.setTestGateway(gw)
	a.prefs = savedPrefs
	a.profileSync().ApplyServerLive(prefs.PrefsToMeshProfile(a.prefs, kongproto.DefaultMeshProfile()))
	a.motion = savedMotion
	a.chatCtrl().ApplyAgentIndex(svc.Index())
	a.chatCtrl().ApplyCodexStatus(localServerID, svc.Status(context.Background()))
	if snap, err := svc.ProviderStatus(context.Background(), agentproto.EngineAntigravity, agentproto.ProviderStatusOptions{Cached: true}); err == nil {
		if agySt, ok := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](snap); ok {
			a.chatCtrl().ApplyAntigravityStatus(localServerID, agySt)
		}
	}
	if cBin, err := svc.ProviderBinaryStatus(context.Background(), agentproto.EngineCodex); err == nil {
		a.settingsCtrl().ApplyCodexBinaryState(cBin)
	}
	if agyBin, err := svc.ProviderBinaryStatus(context.Background(), agentproto.EngineAntigravity); err == nil {
		a.settingsCtrl().ApplyAntigravityBinaryState(agyBin)
	}
	a.gwMgr().ApplyExternalCLIRuntimesMap(svc.ExternalCLIRuntimesStatus(context.Background()))
	a.gwMgr().ApplyKongCLIState(svc.KongCLIStatus(context.Background()))
	a.chatCtrl().ApplyAgentArchivePolicy(svc.ArchivePolicy())
	return gw
}

// writePreferences is a test-only helper retained strictly for legacy unit tests
// that serialize prefs.Preferences JSON fixtures to temporary directories.
func writePreferences(path string, p prefs.Preferences) error {
	if path == "" {
		return errors.New("preferences directory unavailable")
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}
