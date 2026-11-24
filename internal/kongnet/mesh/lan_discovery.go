package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/ipv4"
)

const (
	DefaultLANMulticastGroup = "239.255.97.2"
	DefaultLANMulticastPort  = 53991
	lanBeaconVersion         = 1
	lanBeaconMaxSkew         = 15 * time.Second
	lanBeaconMaxPacketBytes  = 1400
	lanNonceCacheLimit       = 512
)

// LANBeacon is a compact, Ed25519-signed UDP multicast discovery packet.
// Receivers NEVER trust an IP address inside the payload; they bind the
// discovered peer to the observed UDP packet source IP + advertised ports.
type LANBeacon struct {
	Version        int    `json:"v"`
	NetworkID      string `json:"net,omitempty"`
	HostID         string `json:"hid"`
	IrohEndpointID string `json:"iid"` // 64-hex Ed25519 public key
	Label          string `json:"lbl,omitempty"`
	DirectPort     int    `json:"dport,omitempty"` // HTTPS/TLS direct listener port
	IrohUDPPort    int    `json:"iport,omitempty"` // Iroh QUIC UDP port (if known)
	TLSFP          string `json:"fp,omitempty"`
	AtUnix         int64  `json:"at"`
	Nonce          string `json:"nonce"`
	Signature      string `json:"sig"`
}

type lanBeaconSignBody struct {
	Version        int    `json:"v"`
	NetworkID      string `json:"net,omitempty"`
	HostID         string `json:"hid"`
	IrohEndpointID string `json:"iid"`
	Label          string `json:"lbl,omitempty"`
	DirectPort     int    `json:"dport,omitempty"`
	IrohUDPPort    int    `json:"iport,omitempty"`
	TLSFP          string `json:"fp,omitempty"`
	AtUnix         int64  `json:"at"`
	Nonce          string `json:"nonce"`
}

// LANDiscoveredPeer is emitted whenever a valid signed LAN multicast beacon is
// received from another Kong node on the local network.
type LANDiscoveredPeer struct {
	NetworkID      string
	HostID         string
	IrohEndpointID string
	Label          string
	SourceIP       string
	DirectPort     int
	IrohUDPPort    int
	TLSFP          string
	ObservedAt     time.Time
}

// DirectAddr returns the observed LAN UDP address for Iroh MemoryLookup
// hot-injection (e.g., "192.168.1.42:54321") when IrohUDPPort > 0.
func (p LANDiscoveredPeer) IrohDirectAddr() string {
	if p.SourceIP == "" || p.IrohUDPPort <= 0 {
		return ""
	}
	return net.JoinHostPort(p.SourceIP, fmt.Sprintf("%d", p.IrohUDPPort))
}

// DirectEndpoint returns the observed LAN HTTPS endpoint (e.g., "https://192.168.1.42:49152")
// when DirectPort > 0.
func (p LANDiscoveredPeer) DirectEndpoint() string {
	if p.SourceIP == "" || p.DirectPort <= 0 {
		return ""
	}
	return "https://" + net.JoinHostPort(p.SourceIP, fmt.Sprintf("%d", p.DirectPort))
}

func (b LANBeacon) canonicalBytes() ([]byte, error) {
	body := lanBeaconSignBody{
		Version:        b.Version,
		NetworkID:      strings.TrimSpace(b.NetworkID),
		HostID:         strings.TrimSpace(b.HostID),
		IrohEndpointID: strings.ToLower(strings.TrimSpace(b.IrohEndpointID)),
		Label:          strings.TrimSpace(b.Label),
		DirectPort:     b.DirectPort,
		IrohUDPPort:    b.IrohUDPPort,
		TLSFP:          strings.TrimSpace(b.TLSFP),
		AtUnix:         b.AtUnix,
		Nonce:          strings.TrimSpace(b.Nonce),
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len("kong.lan.beacon.v1\n")+len(raw))
	out = append(out, "kong.lan.beacon.v1\n"...)
	out = append(out, raw...)
	return out, nil
}

// SignLANBeacon builds and signs a LANBeacon using the node's Ed25519 key.
func SignLANBeacon(priv ed25519.PrivateKey, b LANBeacon, now time.Time) ([]byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid ed25519 private key")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	pub := priv.Public().(ed25519.PublicKey)
	b.Version = lanBeaconVersion
	b.IrohEndpointID = hex.EncodeToString(pub)
	b.AtUnix = now.Unix()
	if strings.TrimSpace(b.Nonce) == "" {
		var n [12]byte
		_, _ = rand.Read(n[:])
		b.Nonce = hex.EncodeToString(n[:])
	}
	payload, err := b.canonicalBytes()
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, payload)
	b.Signature = base64.RawURLEncoding.EncodeToString(sig)
	return json.Marshal(b)
}

// VerifyLANBeacon parses and cryptographically verifies a raw LANBeacon packet.
func VerifyLANBeacon(raw []byte, now time.Time) (LANBeacon, error) {
	if len(raw) == 0 || len(raw) > lanBeaconMaxPacketBytes {
		return LANBeacon{}, errors.New("invalid beacon packet size")
	}
	var b LANBeacon
	if err := json.Unmarshal(raw, &b); err != nil {
		return LANBeacon{}, err
	}
	if b.Version != lanBeaconVersion {
		return LANBeacon{}, fmt.Errorf("unsupported beacon version %d", b.Version)
	}
	if strings.TrimSpace(b.HostID) == "" || strings.TrimSpace(b.Nonce) == "" {
		return LANBeacon{}, errors.New("beacon missing required identity fields")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	skew := now.Unix() - b.AtUnix
	if skew < 0 {
		skew = -skew
	}
	if time.Duration(skew)*time.Second > lanBeaconMaxSkew {
		return LANBeacon{}, errors.New("beacon timestamp outside freshness window")
	}
	pubRaw, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(b.IrohEndpointID)))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return LANBeacon{}, errors.New("invalid beacon iroh_endpoint_id")
	}
	sig, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(b.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return LANBeacon{}, errors.New("invalid beacon signature encoding")
	}
	payload, err := b.canonicalBytes()
	if err != nil {
		return LANBeacon{}, err
	}
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), payload, sig) {
		return LANBeacon{}, errors.New("beacon signature verification failed")
	}
	b.IrohEndpointID = strings.ToLower(strings.TrimSpace(b.IrohEndpointID))
	return b, nil
}

// LANDiscoveryOptions configures the continuous full-NIC LAN multicast service.
type LANDiscoveryOptions struct {
	// GroupAddr defaults to "239.255.97.2:53991". Tests can override with a
	// loopback unicast/multicast address to avoid touching the real LAN.
	GroupAddr string
	// ListenAddr optionally overrides the UDP bind address (used in tests).
	ListenAddr string
	// Interval controls steady-state beacon cadence (defaults to 15s).
	Interval time.Duration
	// BuildBeacon returns the current beacon fields and signing key. Returning
	// ok=false skips broadcasting (receive-only mode, e.g. mobile clients).
	BuildBeacon func() (ed25519.PrivateKey, LANBeacon, bool)
	// SelfHostID filters out our own reflected multicast packets.
	SelfHostID string
	// SelfIrohID filters out our own reflected multicast packets.
	SelfIrohID string
	// ExpectedNetworkID, if non-empty, only passes beacons matching this mesh network.
	ExpectedNetworkID string
	// OnPeer is called when a verified remote LAN peer beacon is received.
	OnPeer func(LANDiscoveredPeer)
	// Now overrides clock in tests.
	Now func() time.Time
}

// LANDiscovery runs signed UDP multicast discovery across every active IPv4
// interface (bypassing VPN default-route hijacking) with burst-on-change +
// calm steady-state heartbeats.
type LANDiscovery struct {
	opts LANDiscoveryOptions

	mu        sync.Mutex
	seenNonce map[string]int64
	wakeCh    chan struct{}
	cancel    context.CancelFunc
	done      chan struct{}
}

func NewLANDiscovery(opts LANDiscoveryOptions) *LANDiscovery {
	if strings.TrimSpace(opts.GroupAddr) == "" {
		opts.GroupAddr = fmt.Sprintf("%s:%d", DefaultLANMulticastGroup, DefaultLANMulticastPort)
	}
	if opts.Interval <= 0 {
		opts.Interval = 15 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &LANDiscovery{
		opts:      opts,
		seenNonce: make(map[string]int64),
		wakeCh:    make(chan struct{}, 1),
	}
}

// Start launches the multicast listener and periodic multi-interface broadcaster.
func (d *LANDiscovery) Start(parent context.Context) error {
	targetAddr, err := net.ResolveUDPAddr("udp4", d.opts.GroupAddr)
	if err != nil {
		return err
	}
	var udpConn *net.UDPConn
	if strings.TrimSpace(d.opts.ListenAddr) != "" {
		laddr, err := net.ResolveUDPAddr("udp4", d.opts.ListenAddr)
		if err != nil {
			return err
		}
		udpConn, err = net.ListenUDP("udp4", laddr)
		if err != nil {
			return err
		}
	} else {
		udpConn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: targetAddr.Port})
		if err != nil {
			// Fallback to ephemeral port if another process bound the port without SO_REUSEPORT
			// so receive-only / send still functions gracefully.
			udpConn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
			if err != nil {
				return err
			}
		}
	}

	pc := ipv4.NewPacketConn(udpConn)
	if targetAddr.IP.IsMulticast() {
		_ = pc.SetMulticastTTL(1)
		_ = pc.SetMulticastLoopback(false)
		for _, iface := range activeIPv4MulticastInterfaces() {
			_ = pc.JoinGroup(&iface, &net.UDPAddr{IP: targetAddr.IP})
		}
	}

	ctx, cancel := context.WithCancel(parent)
	d.mu.Lock()
	d.cancel = cancel
	d.done = make(chan struct{})
	d.mu.Unlock()

	go func() {
		defer close(d.done)
		defer udpConn.Close()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			d.readLoop(ctx, udpConn)
		}()
		go func() {
			defer wg.Done()
			d.broadcastLoop(ctx, udpConn, pc, targetAddr)
		}()
		<-ctx.Done()
		_ = udpConn.Close()
		wg.Wait()
	}()
	return nil
}

// TriggerBurst wakes the broadcaster immediately (e.g. after OS network change
// or wake from sleep) to send a short burst of beacons.
func (d *LANDiscovery) TriggerBurst() {
	select {
	case d.wakeCh <- struct{}{}:
	default:
	}
}

func (d *LANDiscovery) Stop() {
	d.mu.Lock()
	cancel := d.cancel
	done := d.done
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (d *LANDiscovery) readLoop(ctx context.Context, conn *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			return
		}
		if n <= 0 || src == nil || src.IP == nil {
			continue
		}
		ip4 := src.IP.To4()
		if ip4 == nil {
			continue
		}
		now := d.opts.Now().UTC()
		beacon, vErr := VerifyLANBeacon(buf[:n], now)
		if vErr != nil {
			continue
		}
		if d.opts.SelfHostID != "" && beacon.HostID == d.opts.SelfHostID {
			continue
		}
		if d.opts.SelfIrohID != "" && strings.EqualFold(beacon.IrohEndpointID, d.opts.SelfIrohID) {
			continue
		}
		if d.opts.ExpectedNetworkID != "" && beacon.NetworkID != d.opts.ExpectedNetworkID {
			continue
		}
		if !d.recordNonce(beacon.IrohEndpointID+":"+beacon.Nonce, now.Unix()) {
			continue
		}
		if d.opts.OnPeer != nil {
			d.opts.OnPeer(LANDiscoveredPeer{
				NetworkID:      beacon.NetworkID,
				HostID:         beacon.HostID,
				IrohEndpointID: beacon.IrohEndpointID,
				Label:          beacon.Label,
				SourceIP:       ip4.String(),
				DirectPort:     beacon.DirectPort,
				IrohUDPPort:    beacon.IrohUDPPort,
				TLSFP:          beacon.TLSFP,
				ObservedAt:     now,
			})
		}
	}
}

func (d *LANDiscovery) recordNonce(key string, nowUnix int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.seenNonce[key]; exists {
		return false
	}
	if len(d.seenNonce) >= lanNonceCacheLimit {
		cutoff := nowUnix - int64(lanBeaconMaxSkew.Seconds())*2
		for k, ts := range d.seenNonce {
			if ts < cutoff {
				delete(d.seenNonce, k)
			}
		}
		if len(d.seenNonce) >= lanNonceCacheLimit {
			clear(d.seenNonce)
		}
	}
	d.seenNonce[key] = nowUnix
	return true
}

func (d *LANDiscovery) broadcastLoop(ctx context.Context, conn *net.UDPConn, pc *ipv4.PacketConn, target *net.UDPAddr) {
	if d.opts.BuildBeacon == nil {
		<-ctx.Done()
		return
	}
	sendOnce := func() {
		priv, b, ok := d.opts.BuildBeacon()
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return
		}
		raw, err := SignLANBeacon(priv, b, d.opts.Now().UTC())
		if err != nil {
			return
		}
		if target.IP.IsMulticast() {
			ifaces := activeIPv4MulticastInterfaces()
			if len(ifaces) == 0 {
				_, _ = conn.WriteToUDP(raw, target)
				return
			}
			for i := range ifaces {
				_ = pc.SetMulticastInterface(&ifaces[i])
				_, _ = conn.WriteToUDP(raw, target)
			}
			return
		}
		_, _ = conn.WriteToUDP(raw, target)
	}

	// Send initial beacon promptly, then calm steady-state interval.
	sendOnce()
	ticker := time.NewTicker(d.opts.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sendOnce()
		case <-d.wakeCh:
			if target.IP.IsMulticast() {
				for _, iface := range activeIPv4MulticastInterfaces() {
					_ = pc.JoinGroup(&iface, &net.UDPAddr{IP: target.IP})
				}
			}
			sendOnce()
		}
	}
}

func activeIPv4MulticastInterfaces() []net.Interface {
	all, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]net.Interface, 0, len(all))
	for _, iface := range all {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if iface.Flags&net.FlagMulticast == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		hasIPv4 := false
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP != nil && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
				hasIPv4 = true
				break
			}
		}
		if hasIPv4 {
			out = append(out, iface)
		}
	}
	return out
}
