package meshconn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

// NetworkNotifyCooldown spaces out network-change handling: a burst of OS
// notifications produces one rebind.
const NetworkNotifyCooldown = 15 * time.Second

// clientLinkStartTimeout bounds starting the endpoint, relay connect on a
// slow cellular network included.
const clientLinkStartTimeout = 12 * time.Second

// Client links: a process that is not a Kong server (the phone app, the
// desktop app, the CLI) owns its links to servers through one endpoint and
// one link manager. On a phone this is the device's link owner and its key
// is the phone's device key.

type clientLinkConfig struct {
	secretHex            string
	relayCSV             string
	disableDiscovery     bool
	disableDefaultRelays bool
}

type clientLinkOwner struct {
	mu      sync.Mutex
	startMu sync.Mutex
	cfg     clientLinkConfig
	ep      irohp2p.Endpoint
	mgr     *Manager
	info    irohp2p.EndpointInfo
	proxy   string
	// devices holds the roads of every registered device: the pinned ones
	// (SetClientLinkDevices) and those a client currently holds (ClientLink).
	devices map[string]Device
	pinned  map[string]bool
	refs    map[string]int
	// swapped is closed whenever the endpoint is installed or taken down,
	// so a handle waiting on a link of the old one looks again.
	swapped  chan struct{}
	notifyAt time.Time
	// gen counts endpoint replacements, so a slow start never installs an
	// endpoint for settings that changed meanwhile.
	gen       uint64
	reprobing atomic.Bool
}

// clientLinks is the process's one client link owner; it is closed and
// replaced as a whole when its settings change.
var clientLinks = &clientLinkOwner{
	devices: map[string]Device{},
	pinned:  map[string]bool{},
	refs:    map[string]int{},
	swapped: make(chan struct{}),
}

// ClientIrohSecretKeyFile is the file of this client's device key secret.
const ClientIrohSecretKeyFile = "iroh-client-secret.key"

// errNoDeviceKey: a link carries the device's identity, so none is dialed
// before the key is known. A made-up key is a stranger to every device.
var errNoDeviceKey = errors.New("this device's key is not loaded")

// LoadOrCreateClientIrohSecretKey returns this client's device key secret
// (64 hex), created once in dir. A key that exists but cannot be read is an
// error, never a reason to make another one: that would be a new device.
func LoadOrCreateClientIrohSecretKey(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", fmt.Errorf("iroh client key dir is empty")
	}
	target := filepath.Join(dir, ClientIrohSecretKeyFile)
	raw, err := os.ReadFile(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err == nil {
		trimmed := strings.ToLower(strings.TrimSpace(string(raw)))
		if decoded, dErr := hex.DecodeString(trimmed); dErr == nil && len(decoded) == 32 {
			return trimmed, nil
		}
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	encoded := hex.EncodeToString(key[:])
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if err := pathfmt.WriteFileAtomic(target, []byte(encoded+"\n"), 0600); err != nil {
		return "", err
	}
	return encoded, nil
}

// SetClientLinkKey sets the secret of this client's device key. Changing it
// closes every client link; registered devices are redialed with the new key.
func SetClientLinkKey(secretHex string) {
	clientLinks.update(func(c *clientLinkConfig) {
		c.secretHex = strings.ToLower(strings.TrimSpace(secretHex))
	})
}

// SetClientLinkRelays sets the custom relays and discovery choice of the
// client endpoint. Changing them restarts it; links come back on their own.
func SetClientLinkRelays(relayCSV string, disableDiscovery, disableDefaultRelays bool) {
	clientLinks.update(func(c *clientLinkConfig) {
		c.relayCSV = strings.TrimSpace(relayCSV)
		c.disableDiscovery = disableDiscovery
		c.disableDefaultRelays = disableDefaultRelays
	})
}

// clientLinkEvents receives the client links' transitions and path changes.
var clientLinkEvents atomic.Pointer[func(LinkEvent)]

// SetClientLinkEvents sets the receiver of the client links' transitions and
// path changes: the phone's link journal. nil removes it.
func SetClientLinkEvents(fn func(LinkEvent)) {
	if fn == nil {
		clientLinkEvents.Store(nil)
		return
	}
	clientLinkEvents.Store(&fn)
}

func emitClientLinkEvent(ev LinkEvent) {
	if fn := clientLinkEvents.Load(); fn != nil {
		(*fn)(ev)
	}
}

// ClientLink returns the link to a server and waits until it is up or ctx
// ends. The server stays in this client's registry until the matching
// ReleaseClientLink. The link stays valid when the client endpoint restarts.
func ClientLink(ctx context.Context, d Device) (Link, error) {
	d.Key = normalizeKey(d.Key)
	if d.Key == "" {
		return nil, fmt.Errorf("%w: no device key", ErrLinkDown)
	}
	o := clientLinks
	o.mu.Lock()
	if prev, ok := o.devices[d.Key]; ok && o.pinned[d.Key] && len(d.Relays) == 0 && len(d.DirectAddrs) == 0 && len(d.TailnetAddrs) == 0 {
		// A bare key from a caller keeps the roads the registry knows.
		d = prev
	}
	o.devices[d.Key] = d
	o.refs[d.Key]++
	o.mu.Unlock()
	mgr, err := o.manager(ctx)
	if err != nil {
		ReleaseClientLink(d.Key)
		return nil, err
	}
	mgr.Ensure(d)
	h := &clientLinkHandle{key: d.Key}
	if err := WaitLinkUp(ctx, h); err != nil {
		ReleaseClientLink(d.Key)
		return nil, err
	}
	return h, nil
}

// PinnedClientLink returns the link to a server pinned with
// SetClientLinkDevices. Like every client link it outlives endpoint
// restarts.
func PinnedClientLink(key string) Link { return &clientLinkHandle{key: normalizeKey(key)} }

// SuspendClientLinks tells every server this client is about to be
// suspended, lets requests the servers have in flight on it finish for up
// to drain, and ends the links until ResumeClientLinks. The servers stop
// waiting on a link that could not answer.
func SuspendClientLinks(drain time.Duration) {
	o := clientLinks
	o.mu.Lock()
	mgr := o.mgr
	o.mu.Unlock()
	if mgr == nil {
		return
	}
	mgr.Leave(GoingAwaySuspend, 0)
	ctx, cancel := context.WithTimeout(context.Background(), drain)
	mgr.Drain(ctx)
	cancel()
	if mgr.Leaving() { // not back in the meantime
		mgr.Disconnect()
	}
}

// ResumeClientLinks links every server again after SuspendClientLinks;
// otherwise it does nothing.
func ResumeClientLinks() {
	o := clientLinks
	o.mu.Lock()
	mgr := o.mgr
	o.mu.Unlock()
	if mgr != nil {
		mgr.Return()
	}
}

// KickClientLink redials a server's client link at once, for a manual retry.
func KickClientLink(key string) {
	o := clientLinks
	o.mu.Lock()
	mgr := o.mgr
	o.mu.Unlock()
	if mgr != nil {
		mgr.Kick(normalizeKey(key))
	}
}

// clientLinkHandle is the link to one server as a client holds it. Every
// call goes to the link of the endpoint running now, so the handle outlives
// endpoint restarts. Closing it does nothing; ReleaseClientLink ends a hold.
type clientLinkHandle struct{ key string }

// cur returns the server's link on the running endpoint, or nil while none
// runs, with the channel that closes when that changes.
func (h *clientLinkHandle) cur() (Link, <-chan struct{}) {
	o := clientLinks
	o.mu.Lock()
	mgr, swapped := o.mgr, o.swapped
	o.mu.Unlock()
	if mgr == nil {
		return nil, swapped
	}
	return mgr.Link(h.key), swapped
}

func (h *clientLinkHandle) peerHello() (kongproto.Hello, bool) {
	l, _ := h.cur()
	if l == nil {
		return kongproto.Hello{}, false
	}
	return HelloOf(l)
}

// clientHello states a client process in its links' hello: the phone app or
// a CLI, which serves no methods to other devices.
func clientHello() kongproto.Hello {
	kind := kongproto.DeviceKindComputer
	if runtime.GOOS == "ios" || runtime.GOOS == "android" {
		kind = kongproto.DeviceKindPhone
	}
	return kongproto.NewHello(kongproto.Version, kind, nil)
}

func (h *clientLinkHandle) live(ctx context.Context) (Link, error) {
	if l, _ := h.cur(); l != nil {
		return l, nil
	}
	mgr, err := clientLinks.manager(ctx)
	if err != nil {
		return nil, err
	}
	return mgr.Link(h.key), nil
}

func (h *clientLinkHandle) OpenStream(ctx context.Context, lane kongproto.Lane) (Stream, error) {
	l, err := h.live(ctx)
	if err != nil {
		return nil, err
	}
	return l.OpenStream(ctx, lane)
}

func (h *clientLinkHandle) AcceptStream(ctx context.Context) (Stream, error) {
	l, err := h.live(ctx)
	if err != nil {
		return nil, err
	}
	return l.AcceptStream(ctx)
}

func (h *clientLinkHandle) SendDatagram(b []byte) error {
	if l, _ := h.cur(); l != nil {
		return l.SendDatagram(b)
	}
	return ErrLinkDown
}

func (h *clientLinkHandle) ReadDatagram(ctx context.Context) ([]byte, error) {
	l, err := h.live(ctx)
	if err != nil {
		return nil, err
	}
	return l.ReadDatagram(ctx)
}

func (h *clientLinkHandle) MaxDatagramSize() int {
	if l, _ := h.cur(); l != nil {
		return l.MaxDatagramSize()
	}
	return 0
}

func (h *clientLinkHandle) State() LinkState {
	if l, _ := h.cur(); l != nil {
		return l.State()
	}
	o := clientLinks
	o.mu.Lock()
	held := o.refs[h.key] > 0 || o.pinned[h.key]
	o.mu.Unlock()
	if held {
		// The endpoint is restarting.
		return LinkConnecting
	}
	return LinkDown
}

func (h *clientLinkHandle) Peer() string { return h.key }
func (h *clientLinkHandle) Kind() string { return "quic" }

func (h *clientLinkHandle) Road() uint64 {
	if l, _ := h.cur(); l != nil {
		return l.Road()
	}
	return 0
}
func (h *clientLinkHandle) Close() error { return nil }

func (h *clientLinkHandle) Done() <-chan struct{} {
	l, swapped := h.cur()
	if l == nil {
		return swapped
	}
	return l.Done()
}

func (h *clientLinkHandle) stateChanged() <-chan struct{} {
	l, swapped := h.cur()
	if l == nil {
		return swapped
	}
	inner := linkStateWait(l)
	out := make(chan struct{})
	go func() {
		select {
		case <-inner:
		case <-swapped:
		}
		close(out)
	}()
	return out
}

func (h *clientLinkHandle) datagramHub() *DatagramHub {
	if l, _ := h.cur(); l != nil {
		return LinkDatagrams(l)
	}
	return nil
}

func (h *clientLinkHandle) livePath() (irohp2p.ConnInfo, bool) {
	if l, _ := h.cur(); l != nil {
		return LinkPath(l)
	}
	return irohp2p.ConnInfo{}, false
}

func (h *clientLinkHandle) connStats() (irohp2p.ConnStats, bool) {
	if l, _ := h.cur(); l != nil {
		return LinkConnStats(l)
	}
	return irohp2p.ConnStats{}, false
}

func (h *clientLinkHandle) upSince() time.Time {
	if l, _ := h.cur(); l != nil {
		return LinkUpSince(l)
	}
	return time.Time{}
}

// ReleaseClientLink ends one hold on a server's link. When nothing holds it
// and it is not pinned, it leaves the registry and its link closes.
func ReleaseClientLink(key string) {
	key = normalizeKey(key)
	o := clientLinks
	o.mu.Lock()
	if o.refs[key] > 1 {
		o.refs[key]--
		o.mu.Unlock()
		return
	}
	delete(o.refs, key)
	if o.pinned[key] {
		o.mu.Unlock()
		return
	}
	delete(o.devices, key)
	mgr := o.mgr
	o.mu.Unlock()
	if mgr != nil {
		mgr.Remove(key)
	}
}

// SetClientLinkDevices replaces the servers this client keeps linked at all
// times (a phone's computers).
func SetClientLinkDevices(ctx context.Context, devs []Device) error {
	o := clientLinks
	o.mu.Lock()
	for key := range o.pinned {
		if o.refs[key] == 0 {
			delete(o.devices, key)
		}
	}
	o.pinned = make(map[string]bool, len(devs))
	for _, d := range devs {
		if k := normalizeKey(d.Key); k != "" {
			d.Key = k
			o.pinned[k] = true
			o.devices[k] = d
		}
	}
	all := o.registryLocked()
	mgr := o.mgr
	o.mu.Unlock()
	if mgr == nil && len(all) == 0 {
		return nil
	}
	if mgr == nil {
		// Starting installs the registry.
		_, err := o.manager(ctx)
		return err
	}
	mgr.SetDevices(all)
	return nil
}

func (o *clientLinkOwner) registryLocked() []Device {
	out := make([]Device, 0, len(o.devices))
	for _, d := range o.devices {
		out = append(out, d)
	}
	return out
}

// ClientLinkStatus reports the client endpoint, when it runs.
func ClientLinkStatus() (irohp2p.EndpointInfo, bool) {
	o := clientLinks
	o.mu.Lock()
	ep, info := o.ep, o.info
	o.mu.Unlock()
	if ep == nil {
		return irohp2p.EndpointInfo{}, false
	}
	if live, err := ep.Info(); err == nil && live.EndpointID != "" {
		return live, true
	}
	return info, true
}

// ClientLinkStatuses snapshots every client link.
func ClientLinkStatuses() []LinkStatus {
	o := clientLinks
	o.mu.Lock()
	mgr := o.mgr
	o.mu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.Statuses()
}

// ClientLinksNetworkChanged tells the client endpoint the local network
// changed: it rebinds and redials every link that is down. When the relays
// became unreachable directly, it moves them behind the system proxy.
func ClientLinksNetworkChanged() {
	o := clientLinks
	now := time.Now()
	o.mu.Lock()
	ep, mgr, cfg, proxy, gen := o.ep, o.mgr, o.cfg, o.proxy, o.gen
	if ep == nil || (!o.notifyAt.IsZero() && now.Sub(o.notifyAt) < NetworkNotifyCooldown) {
		o.mu.Unlock()
		return
	}
	o.notifyAt = now
	o.mu.Unlock()
	InvalidateAdaptiveIrohProxyCache()
	applyClientTailnet(ep)
	mgr.NetworkChanged()
	if !o.reprobing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer o.reprobing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if ResolveAdaptiveIrohProxy(ctx, cfg.relayCSV, cfg.disableDefaultRelays) == proxy {
			return
		}
		if live, err := ep.Info(); err == nil && live.RelayConnected() {
			return
		}
		o.mu.Lock()
		if o.gen != gen {
			o.mu.Unlock()
			return
		}
		oldEP, oldMgr := o.takeLocked()
		o.mu.Unlock()
		closeClientLinks(oldEP, oldMgr)
		sCtx, sCancel := context.WithTimeout(context.Background(), clientLinkStartTimeout)
		defer sCancel()
		_, _ = o.manager(sCtx)
	}()
}

func (o *clientLinkOwner) update(edit func(*clientLinkConfig)) {
	o.mu.Lock()
	next := o.cfg
	edit(&next)
	if next == o.cfg {
		o.mu.Unlock()
		return
	}
	o.cfg = next
	ep, mgr := o.takeLocked()
	restart := mgr != nil && len(o.devices) > 0
	o.mu.Unlock()
	closeClientLinks(ep, mgr)
	if restart {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), clientLinkStartTimeout)
			defer cancel()
			_, _ = o.manager(ctx)
		}()
	}
}

func (o *clientLinkOwner) takeLocked() (irohp2p.Endpoint, *Manager) {
	ep, mgr := o.ep, o.mgr
	o.ep, o.mgr = nil, nil
	o.info = irohp2p.EndpointInfo{}
	o.proxy = ""
	o.gen++
	o.swapLocked()
	return ep, mgr
}

func (o *clientLinkOwner) swapLocked() {
	close(o.swapped)
	o.swapped = make(chan struct{})
}

// manager returns the running link manager, starting the endpoint first
// when needed.
func (o *clientLinkOwner) manager(ctx context.Context) (*Manager, error) {
	o.mu.Lock()
	if o.mgr != nil {
		mgr := o.mgr
		o.mu.Unlock()
		return mgr, nil
	}
	o.mu.Unlock()

	o.startMu.Lock()
	defer o.startMu.Unlock()
	o.mu.Lock()
	if o.mgr != nil {
		mgr := o.mgr
		o.mu.Unlock()
		return mgr, nil
	}
	cfg, gen := o.cfg, o.gen
	o.mu.Unlock()
	if cfg.secretHex == "" {
		return nil, errNoDeviceKey
	}

	ep, err := irohp2p.NewEndpoint()
	if err != nil {
		return nil, err
	}
	startCtx, cancel := context.WithTimeout(ctx, clientLinkStartTimeout)
	defer cancel()
	proxy := ResolveAdaptiveIrohProxy(startCtx, cfg.relayCSV, cfg.disableDefaultRelays)
	info, err := ep.Start(startCtx, EndpointConfigForLinks(irohp2p.EndpointConfig{
		SecretKeyHex:         cfg.secretHex,
		RelayURL:             cfg.relayCSV,
		ProxyURL:             proxy,
		DisableDefaultRelays: cfg.disableDefaultRelays,
		DisableDiscovery:     cfg.disableDiscovery,
	}))
	if err != nil {
		_ = ep.Close()
		return nil, fmt.Errorf("start link endpoint: %w", err)
	}
	applyClientTailnet(ep)
	mgr := NewManager(ManagerConfig{Endpoint: ep, LocalKey: info.EndpointID, Hello: clientHello, OnEvent: emitClientLinkEvent})

	o.mu.Lock()
	if o.gen != gen {
		o.mu.Unlock()
		closeClientLinks(ep, mgr)
		return nil, fmt.Errorf("%w: link settings changed", ErrLinkDown)
	}
	o.ep, o.mgr, o.info, o.proxy = ep, mgr, info, proxy
	o.swapLocked()
	devs := o.registryLocked()
	o.mu.Unlock()
	if len(devs) > 0 {
		mgr.SetDevices(devs)
	}
	return mgr, nil
}

// applyClientTailnet gives a client's links the tailnet path when this
// machine is on a tailnet through the system's Tailscale (a phone with the
// Tailscale app, a computer running only the CLI): a socket bound to its
// tailnet address.
func applyClientTailnet(ep irohp2p.Endpoint) {
	cfg := irohp2p.TailnetConfig{}
	if ip := localTailnetAddr(); ip.IsValid() {
		cfg.Bind = netip.AddrPortFrom(ip, 0).String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = ep.SetTailnet(ctx, cfg)
}

// localTailnetAddr is this machine's tailnet address, IPv4 first, or the
// zero address.
func localTailnetAddr() netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return netip.Addr{}
	}
	var v6 netip.Addr
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !kongproto.IsTailnetAddr(ip) {
			continue
		}
		if ip.Is4() {
			return ip
		}
		if !v6.IsValid() {
			v6 = ip
		}
	}
	return v6
}

func closeClientLinks(ep irohp2p.Endpoint, mgr *Manager) {
	if mgr != nil {
		mgr.Close()
	}
	if ep != nil {
		_ = ep.Close()
	}
}

// EndpointConfigForLinks completes an endpoint config for device links: the
// link protocol, and binding to physical interfaces outside tests so a VPN
// or proxy tunnel never carries the direct path.
func EndpointConfigForLinks(cfg irohp2p.EndpointConfig) irohp2p.EndpointConfig {
	cfg.ALPN = LinkALPN
	cfg.PinPhysical = !IsTestBinary()
	return cfg
}
