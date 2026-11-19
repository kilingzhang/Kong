package p2p

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	portMapLifetimeSec = 3600
	portMapTimeout     = 1500 * time.Millisecond
)

// PortMapping records an active router NAT-PMP or UPnP IGD UDP port mapping.
type PortMapping struct {
	Protocol     string // "nat-pmp" or "upnp"
	ExternalIP   string
	ExternalPort int
	InternalPort int
	ExpiresAt    time.Time

	controlURL  string
	serviceType string
	gatewayIP   net.IP
	internalIP  string
}

// Addr returns the external "ip:port" string if active.
func (m *PortMapping) Addr() string {
	if m == nil || m.ExternalIP == "" || m.ExternalPort <= 0 {
		return ""
	}
	return net.JoinHostPort(m.ExternalIP, strconv.Itoa(m.ExternalPort))
}

// PortMapper manages an optional single UDP port mapping on the local router via
// NAT-PMP (RFC 6886) or UPnP IGD without spawning any external commands.
type PortMapper struct {
	mu      sync.Mutex
	active  *PortMapping
	renewCh chan struct{}
	closed  bool
}

func NewPortMapper() *PortMapper {
	return &PortMapper{}
}

// Active returns a copy of the active mapping, or nil if no router mapping exists.
func (pm *PortMapper) Active() *PortMapping {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.active == nil {
		return nil
	}
	cp := *pm.active
	return &cp
}

// EnsureMapping attempts NAT-PMP and UPnP IGD within a strict 1.5s budget to forward
// internalUDPPort on the local router. Failures are non-fatal (returns nil, err).
func (pm *PortMapper) EnsureMapping(ctx context.Context, internalUDPPort int) (*PortMapping, error) {
	if internalUDPPort <= 0 || internalUDPPort > 65535 {
		return nil, errors.New("invalid internal UDP port")
	}
	pm.mu.Lock()
	if pm.closed {
		pm.mu.Unlock()
		return nil, net.ErrClosed
	}
	if pm.active != nil && pm.active.InternalPort == internalUDPPort && time.Until(pm.active.ExpiresAt) > 10*time.Minute {
		cp := *pm.active
		pm.mu.Unlock()
		return &cp, nil
	}
	pm.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, portMapTimeout)
	defer cancel()

	mapping, err := tryNATPMP(probeCtx, internalUDPPort)
	if err != nil {
		mapping, err = tryUPnPIGD(probeCtx, internalUDPPort)
	}
	if err != nil || mapping == nil {
		return nil, err
	}

	pm.mu.Lock()
	if pm.closed {
		pm.mu.Unlock()
		releasePortMapping(mapping)
		return nil, net.ErrClosed
	}
	pm.active = mapping
	if pm.renewCh == nil {
		pm.renewCh = make(chan struct{})
		go pm.renewLoop(pm.renewCh)
	}
	cp := *mapping
	pm.mu.Unlock()
	return &cp, nil
}

// Close releases any active router mapping and stops lazy renewal.
func (pm *PortMapper) Close() {
	pm.mu.Lock()
	if pm.closed {
		pm.mu.Unlock()
		return
	}
	pm.closed = true
	if pm.renewCh != nil {
		close(pm.renewCh)
		pm.renewCh = nil
	}
	m := pm.active
	pm.active = nil
	pm.mu.Unlock()
	if m != nil {
		releasePortMapping(m)
	}
}

// renewLoop wakes up ONLY when an active router mapping exists and approaches expiry (every ~45m).
func (pm *PortMapper) renewLoop(stopCh <-chan struct{}) {
	for {
		pm.mu.Lock()
		m := pm.active
		pm.mu.Unlock()
		if m == nil {
			return
		}
		wait := time.Until(m.ExpiresAt) * 3 / 4
		if wait < 5*time.Minute {
			wait = 5 * time.Minute
		}
		timer := time.NewTimer(wait)
		select {
		case <-stopCh:
			timer.Stop()
			return
		case <-timer.C:
			ctx, cancel := context.WithTimeout(context.Background(), portMapTimeout)
			_, _ = pm.EnsureMapping(ctx, m.InternalPort)
			cancel()
		}
	}
}

func releasePortMapping(m *PortMapping) {
	if m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	switch m.Protocol {
	case "nat-pmp":
		if m.gatewayIP != nil {
			_, _, _ = sendNATPMPMap(ctx, m.gatewayIP, m.InternalPort, 0, 0)
		}
	case "upnp":
		if m.controlURL != "" && m.serviceType != "" {
			_ = upnpDeletePortMapping(ctx, m.controlURL, m.serviceType, m.ExternalPort)
		}
	}
}

// candidateGateways guesses common RFC1918 router gateway IPs (.1) from physical LAN interfaces
// so NAT-PMP works without shelling out to `route` or `netstat`.
func candidateGateways() []net.IP {
	lanIPs := EnumeratePrivateLANIPv4s()
	var gws []net.IP
	seen := make(map[string]struct{})
	for _, ip := range lanIPs {
		ip4 := ip.To4()
		if ip4 == nil {
			continue
		}
		gw := net.IPv4(ip4[0], ip4[1], ip4[2], 1)
		key := gw.String()
		if _, ok := seen[key]; !ok && !gw.Equal(ip4) {
			seen[key] = struct{}{}
			gws = append(gws, gw)
		}
	}
	return gws
}

// tryNATPMP implements RFC 6886 external address query + UDP port mapping request.
func tryNATPMP(ctx context.Context, internalPort int) (*PortMapping, error) {
	gws := candidateGateways()
	if len(gws) == 0 {
		return nil, errors.New("no local gateway candidate for NAT-PMP")
	}
	for _, gw := range gws {
		extIP, err := queryNATPMPExternalIP(ctx, gw)
		if err != nil {
			continue
		}
		extPort, life, err := sendNATPMPMap(ctx, gw, internalPort, internalPort, portMapLifetimeSec)
		if err != nil || extPort <= 0 {
			continue
		}
		if life <= 0 {
			life = portMapLifetimeSec
		}
		return &PortMapping{
			Protocol:     "nat-pmp",
			ExternalIP:   extIP.String(),
			ExternalPort: extPort,
			InternalPort: internalPort,
			ExpiresAt:    time.Now().Add(time.Duration(life) * time.Second),
			gatewayIP:    gw,
		}, nil
	}
	return nil, errors.New("NAT-PMP unavailable")
}

func queryNATPMPExternalIP(ctx context.Context, gw net.IP) (net.IP, error) {
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: gw, Port: 5351})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	dl := time.Now().Add(400 * time.Millisecond)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = conn.SetDeadline(dl)
	if _, err := conn.Write([]byte{0, 0}); err != nil {
		return nil, err
	}
	var resp [16]byte
	n, err := conn.Read(resp[:])
	if err != nil || n < 12 || resp[0] != 0 || resp[1] != 128 {
		return nil, errors.New("invalid NAT-PMP external IP response")
	}
	if binary.BigEndian.Uint16(resp[2:4]) != 0 {
		return nil, errors.New("NAT-PMP external IP error")
	}
	ip := net.IPv4(resp[8], resp[9], resp[10], resp[11])
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
		return nil, errors.New("NAT-PMP returned non-public IP")
	}
	return ip, nil
}

func sendNATPMPMap(ctx context.Context, gw net.IP, internalPort, externalPort, lifetimeSec int) (int, int, error) {
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: gw, Port: 5351})
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	dl := time.Now().Add(450 * time.Millisecond)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = conn.SetDeadline(dl)

	var req [12]byte
	req[0] = 0 // version 0
	req[1] = 1 // opcode 1 = Map UDP
	binary.BigEndian.PutUint16(req[4:6], uint16(internalPort))
	binary.BigEndian.PutUint16(req[6:8], uint16(externalPort))
	binary.BigEndian.PutUint32(req[8:12], uint32(lifetimeSec))
	if _, err := conn.Write(req[:]); err != nil {
		return 0, 0, err
	}
	var resp [16]byte
	n, err := conn.Read(resp[:])
	if err != nil || n < 16 || resp[0] != 0 || resp[1] != 129 {
		return 0, 0, errors.New("invalid NAT-PMP map response")
	}
	if binary.BigEndian.Uint16(resp[2:4]) != 0 {
		return 0, 0, errors.New("NAT-PMP map rejected")
	}
	mappedPort := int(binary.BigEndian.Uint16(resp[10:12]))
	life := int(binary.BigEndian.Uint32(resp[12:16]))
	return mappedPort, life, nil
}

// tryUPnPIGD discovers a local UPnP Internet Gateway Device via SSDP and maps internalPort/UDP.
func tryUPnPIGD(ctx context.Context, internalPort int) (*PortMapping, error) {
	lanIPs := EnumeratePrivateLANIPv4s()
	if len(lanIPs) == 0 {
		return nil, errors.New("no LAN IPv4 for UPnP")
	}
	internalIP := lanIPs[0].String()

	location, err := ssdpDiscoverIGD(ctx)
	if err != nil {
		return nil, err
	}
	controlURL, serviceType, err := fetchUPnPControlURL(ctx, location)
	if err != nil {
		return nil, err
	}
	extIP, err := upnpGetExternalIP(ctx, controlURL, serviceType)
	if err != nil {
		return nil, err
	}
	if parsed := net.ParseIP(extIP); parsed == nil || parsed.IsPrivate() || parsed.IsLoopback() || parsed.IsUnspecified() {
		return nil, errors.New("UPnP gateway external IP is not public")
	}
	if err := upnpAddPortMapping(ctx, controlURL, serviceType, internalPort, internalPort, internalIP, portMapLifetimeSec); err != nil {
		return nil, err
	}
	return &PortMapping{
		Protocol:     "upnp",
		ExternalIP:   extIP,
		ExternalPort: internalPort,
		InternalPort: internalPort,
		ExpiresAt:    time.Now().Add(portMapLifetimeSec * time.Second),
		controlURL:   controlURL,
		serviceType:  serviceType,
		internalIP:   internalIP,
	}, nil
}

func ssdpDiscoverIGD(ctx context.Context) (string, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return "", err
	}
	defer conn.Close()

	dl := time.Now().Add(700 * time.Millisecond)
	if ctxDL, ok := ctx.Deadline(); ok && ctxDL.Before(dl) {
		dl = ctxDL
	}
	_ = conn.SetDeadline(dl)

	mcast := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	for _, st := range []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
	} {
		msg := fmt.Sprintf("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: %s\r\n\r\n", st)
		_, _ = conn.WriteToUDP([]byte(msg), mcast)
	}

	buf := make([]byte, 2048)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return "", errors.New("SSDP IGD discovery timed out")
		}
		sc := bufio.NewScanner(bytes.NewReader(buf[:n]))
		for sc.Scan() {
			line := sc.Text()
			if len(line) > 9 && strings.EqualFold(line[:9], "LOCATION:") {
				loc := strings.TrimSpace(line[9:])
				if loc != "" {
					return loc, nil
				}
			}
		}
	}
}

func fetchUPnPControlURL(ctx context.Context, location string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := (&http.Client{Timeout: 800 * time.Millisecond}).Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", "", err
	}

	type upnpService struct {
		ServiceType string `xml:"serviceType"`
		ControlURL  string `xml:"controlURL"`
	}
	type upnpDevice struct {
		Services []upnpService `xml:"serviceList>service"`
		Devices  []upnpDevice  `xml:"deviceList>device"`
	}
	type upnpRoot struct {
		Device upnpDevice `xml:"device"`
	}
	var root upnpRoot
	if err := xml.Unmarshal(body, &root); err != nil {
		return "", "", err
	}

	var foundType, foundCtrl string
	var walk func(d upnpDevice)
	walk = func(d upnpDevice) {
		if foundCtrl != "" {
			return
		}
		for _, svc := range d.Services {
			if strings.Contains(svc.ServiceType, "WANIPConnection") || strings.Contains(svc.ServiceType, "WANPPPConnection") {
				foundType = strings.TrimSpace(svc.ServiceType)
				foundCtrl = strings.TrimSpace(svc.ControlURL)
				return
			}
		}
		for _, sub := range d.Devices {
			walk(sub)
		}
	}
	walk(root.Device)
	if foundCtrl == "" || foundType == "" {
		return "", "", errors.New("UPnP WANIPConnection service not found")
	}
	base, err := url.Parse(location)
	if err != nil {
		return "", "", err
	}
	ref, err := url.Parse(foundCtrl)
	if err != nil {
		return "", "", err
	}
	return base.ResolveReference(ref).String(), foundType, nil
}

func upnpSOAPCall(ctx context.Context, controlURL, serviceType, action, bodyXML string) ([]byte, error) {
	env := fmt.Sprintf(
		`<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="%s">%s</u:%s></s:Body></s:Envelope>`,
		action, serviceType, bodyXML, action,
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlURL, strings.NewReader(env))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, serviceType, action))
	resp, err := (&http.Client{Timeout: 800 * time.Millisecond}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("UPnP %s failed: HTTP %d", action, resp.StatusCode)
	}
	return raw, nil
}

func upnpGetExternalIP(ctx context.Context, controlURL, serviceType string) (string, error) {
	raw, err := upnpSOAPCall(ctx, controlURL, serviceType, "GetExternalIPAddress", "")
	if err != nil {
		return "", err
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "NewExternalIPAddress" {
			var ip string
			if dec.DecodeElement(&ip, &se) == nil {
				return strings.TrimSpace(ip), nil
			}
		}
	}
	return "", errors.New("UPnP external IP missing in SOAP response")
}

func upnpAddPortMapping(ctx context.Context, controlURL, serviceType string, extPort, intPort int, intIP string, leaseSec int) error {
	body := fmt.Sprintf(
		`<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol><NewInternalPort>%d</NewInternalPort><NewInternalClient>%s</NewInternalClient><NewEnabled>1</NewEnabled><NewPortMappingDescription>Kong P2P</NewPortMappingDescription><NewLeaseDuration>%d</NewLeaseDuration>`,
		extPort, intPort, intIP, leaseSec,
	)
	_, err := upnpSOAPCall(ctx, controlURL, serviceType, "AddPortMapping", body)
	return err
}

func upnpDeletePortMapping(ctx context.Context, controlURL, serviceType string, extPort int) error {
	body := fmt.Sprintf(`<NewRemoteHost></NewRemoteHost><NewExternalPort>%d</NewExternalPort><NewProtocol>UDP</NewProtocol>`, extPort)
	_, err := upnpSOAPCall(ctx, controlURL, serviceType, "DeletePortMapping", body)
	return err
}
