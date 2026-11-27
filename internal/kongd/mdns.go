package kongd

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

const (
	mdnsServiceName   = "_kong._tcp.local."
	mdnsMulticastAddr = "224.0.0.251:5353"
	defaultMDNSScan   = 650 * time.Millisecond
)

// MDNSAdvertisement describes the TXT/SRV metadata answered for _kong._tcp.local. queries.
type MDNSAdvertisement struct {
	HostID          string
	Label           string
	TLSFingerprint  string
	IrohEndpointID  string
	IrohDirectAddrs []string
	Port            int
	IPv4s           []net.IP
}

func buildMDNSQuery() ([]byte, error) {
	svc, err := dnsmessage.NewName(mdnsServiceName)
	if err != nil {
		return nil, err
	}
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{})
	if err := b.StartQuestions(); err != nil {
		return nil, err
	}
	if err := b.Question(dnsmessage.Question{
		Name:  svc,
		Type:  dnsmessage.TypePTR,
		Class: dnsmessage.ClassINET,
	}); err != nil {
		return nil, err
	}
	return b.Finish()
}

func packMDNSDirectAddrs(addrs []string, maxLen int) string {
	if len(addrs) == 0 || maxLen <= 0 {
		return ""
	}
	var partial []string
	curLen := 0
	for _, addr := range addrs {
		if addr == "" {
			continue
		}
		addLen := len(addr)
		if len(partial) > 0 {
			addLen++
		}
		if curLen+addLen > maxLen {
			if len(partial) == 0 {
				continue
			}
			break
		}
		partial = append(partial, addr)
		curLen += addLen
	}
	return strings.Join(partial, ",")
}

func buildMDNSResponse(adv MDNSAdvertisement, ips []net.IP) ([]byte, error) {
	if adv.Port <= 0 || len(ips) == 0 {
		return nil, nil
	}
	svc, err := dnsmessage.NewName(mdnsServiceName)
	if err != nil {
		return nil, err
	}
	shortHID := sanitizeDNSLabel(adv.HostID)
	if len(shortHID) > 12 {
		shortHID = shortHID[:12]
	}
	if shortHID == "" {
		shortHID = "host"
	}
	baseLabel := sanitizeDNSLabel(adv.Label)
	if baseLabel == "" {
		baseLabel = "kong"
	}
	instLabel := baseLabel + "-" + shortHID
	if len(instLabel) > 63 {
		instLabel = instLabel[:63]
		instLabel = strings.TrimRight(instLabel, "-")
	}
	instName, err := dnsmessage.NewName(instLabel + "." + mdnsServiceName)
	if err != nil {
		return nil, err
	}
	hostName, err := dnsmessage.NewName("kong-" + shortHID + ".local.")
	if err != nil {
		return nil, err
	}

	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{
		Response:      true,
		Authoritative: true,
	})
	b.EnableCompression()
	if err := b.StartAnswers(); err != nil {
		return nil, err
	}
	if err := b.PTRResource(dnsmessage.ResourceHeader{
		Name:  svc,
		Type:  dnsmessage.TypePTR,
		Class: dnsmessage.ClassINET,
		TTL:   120,
	}, dnsmessage.PTRResource{PTR: instName}); err != nil {
		return nil, err
	}

	if err := b.StartAdditionals(); err != nil {
		return nil, err
	}
	if err := b.SRVResource(dnsmessage.ResourceHeader{
		Name:  instName,
		Type:  dnsmessage.TypeSRV,
		Class: dnsmessage.ClassINET,
		TTL:   120,
	}, dnsmessage.SRVResource{
		Port:   uint16(adv.Port),
		Target: hostName,
	}); err != nil {
		return nil, err
	}

	txts := []string{fmt.Sprintf("port=%d", adv.Port)}
	if hid := strings.TrimSpace(adv.HostID); hid != "" {
		txts = append(txts, "hid="+truncateUTF8Bytes(hid, 128))
	}
	if lbl := strings.TrimSpace(adv.Label); lbl != "" {
		txts = append(txts, "lbl="+truncateUTF8Bytes(lbl, 120))
	}
	if fp, ok := NormalizeTLSFingerprint(adv.TLSFingerprint); ok {
		txts = append(txts, "fp="+fp)
	}
	if iid := strings.ToLower(strings.TrimSpace(adv.IrohEndpointID)); IsIrohEndpointID(iid) {
		txts = append(txts, "iid="+iid)
	}
	if len(adv.IrohDirectAddrs) > 0 {
		uniqueAddrs := uniqueTrimmedStrings(adv.IrohDirectAddrs)
		if joined := packMDNSDirectAddrs(uniqueAddrs, 220); joined != "" {
			txts = append(txts, "ida="+joined)
		}
	}
	if err := b.TXTResource(dnsmessage.ResourceHeader{
		Name:  instName,
		Type:  dnsmessage.TypeTXT,
		Class: dnsmessage.ClassINET,
		TTL:   120,
	}, dnsmessage.TXTResource{TXT: txts}); err != nil {
		return nil, err
	}

	for _, ip := range ips {
		ip4 := ip.To4()
		if ip4 == nil {
			continue
		}
		if err := b.AResource(dnsmessage.ResourceHeader{
			Name:  hostName,
			Type:  dnsmessage.TypeA,
			Class: dnsmessage.ClassINET,
			TTL:   120,
		}, dnsmessage.AResource{A: [4]byte{ip4[0], ip4[1], ip4[2], ip4[3]}}); err != nil {
			return nil, err
		}
	}
	return b.Finish()
}

func sanitizeDNSLabel(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(s) {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	out := s[:maxBytes]
	for len(out) > 0 && (out[len(out)-1]&0xc0) == 0x80 {
		out = out[:len(out)-1]
	}
	return out
}

func isVirtualOrNonLANInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return true
	}
	for _, prefix := range []string{
		"lo", "utun", "ipsec", "gif", "stf",
		"bridge", "vmenet", "vethernet", "anpi", "ap", "awdl", "llw", "feth", "pktap", "xhc", "p2p",
		"docker", "br-", "veth", "virbr", "vmnet", "vmware", "vboxnet", "virtualbox", "podman", "hyper-v",
		"cni", "flannel", "cali", "cilium", "kube",
		"tailscale", "wg", "wireguard", "wintun", "zt", "tun", "tap", "ppp", "colima", "orb",
		"isatap", "teredo", "npcap",
	} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

func interfaceHasIPv4(ifi net.Interface) bool {
	addrs, err := ifi.Addrs()
	if err != nil {
		return false
	}
	for _, raw := range addrs {
		var ip net.IP
		switch v := raw.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip4 := ip.To4(); ip4 != nil && !ip4.IsLoopback() {
			return true
		}
	}
	return false
}

func mdnsMulticastInterfaces() []net.Interface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	out := make([]net.Interface, 0, len(ifaces))
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 ||
			ifi.Flags&net.FlagMulticast == 0 ||
			ifi.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 ||
			isVirtualOrNonLANInterface(ifi.Name) ||
			!interfaceHasIPv4(ifi) {
			continue
		}
		out = append(out, ifi)
	}
	return out
}

// DiscoverLANHosts sends a single on-demand _kong._tcp.local. mDNS query and collects replies until ctx ends.
// When customAddr is empty inside a Go test binary, it returns nil without hitting the real LAN.
func DiscoverLANHosts(ctx context.Context, customAddr string) ([]DiscoveredHost, error) {
	target := strings.TrimSpace(customAddr)
	if target == "" {
		if isTestBinary() {
			return nil, nil
		}
		target = mdnsMulticastAddr
	}
	raddr, err := net.ResolveUDPAddr("udp4", target)
	if err != nil {
		return nil, err
	}
	maxDeadline := time.Now().Add(defaultMDNSScan)
	if dl, hasDeadline := ctx.Deadline(); !hasDeadline || dl.After(maxDeadline) {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, maxDeadline)
		defer cancel()
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	query, err := buildMDNSQuery()
	if err != nil {
		return nil, err
	}
	var p4 *ipv4.PacketConn
	var mcastIfaces []net.Interface
	if target == mdnsMulticastAddr {
		p4 = ipv4.NewPacketConn(conn)
		mcastIfaces = mdnsMulticastInterfaces()
	}
	var sendMu sync.Mutex
	sendClosed := false
	defer func() {
		sendMu.Lock()
		sendClosed = true
		sendMu.Unlock()
	}()
	sendQuery := func() {
		sendMu.Lock()
		defer sendMu.Unlock()
		if sendClosed {
			return
		}
		if p4 != nil && len(mcastIfaces) > 0 {
			sent := 0
			for i := range mcastIfaces {
				if p4.SetMulticastInterface(&mcastIfaces[i]) == nil {
					_ = p4.SetMulticastLoopback(true)
					if _, wErr := conn.WriteToUDP(query, raddr); wErr == nil {
						sent++
					}
				}
			}
			if sent > 0 {
				return
			}
		}
		_, _ = conn.WriteToUDP(query, raddr)
	}
	sendQuery()
	retryTimer := time.AfterFunc(200*time.Millisecond, func() {
		if ctx.Err() == nil {
			sendQuery()
		}
	})
	defer retryTimer.Stop()

	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(dl)
	}
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetReadDeadline(time.Now())
		case <-stopWatch:
		}
	}()

	ptrs := make(map[string]struct{})
	srvs := make(map[string]mdnsSRVData)
	txts := make(map[string]map[string]string)
	aMap := make(map[string][]string)
	srcIPByInstance := make(map[string]string)

	buf := make([]byte, 4096)
	for {
		n, src, readErr := conn.ReadFromUDP(buf)
		if n > 0 {
			srcIP := ""
			if src != nil && src.IP != nil {
				if ip4 := src.IP.To4(); ip4 != nil {
					srcIP = ip4.String()
				}
			}
			parseMDNSResponsePacket(buf[:n], srcIP, ptrs, srvs, txts, aMap, srcIPByInstance)
		}
		if readErr != nil {
			break
		}
	}

	return aggregateDiscoveredLANHosts(ptrs, srvs, txts, aMap, srcIPByInstance), nil
}

func aggregateDiscoveredLANHosts(
	ptrs map[string]struct{},
	srvs map[string]mdnsSRVData,
	txts map[string]map[string]string,
	aMap map[string][]string,
	srcIPByInstance map[string]string,
) []DiscoveredHost {
	byKey := make(map[string]*DiscoveredHost)
	for inst := range ptrs {
		kv := txts[inst]
		srv := srvs[inst]
		port := srv.port
		if port <= 0 && kv != nil {
			port, _ = strconv.Atoi(kv["port"])
		}
		if port <= 0 {
			continue
		}
		ips := aMap[srv.target]
		if len(ips) == 0 {
			if srcIP := srcIPByInstance[inst]; srcIP != "" {
				ips = []string{srcIP}
			}
		}
		if len(ips) == 0 {
			continue
		}
		hid := strings.TrimSpace(kv["hid"])
		lbl := strings.TrimSpace(kv["lbl"])
		if lbl == "" {
			lbl = strings.TrimSuffix(inst, "."+mdnsServiceName)
			lbl = strings.TrimSuffix(lbl, ".")
		}
		fp, _ := NormalizeTLSFingerprint(kv["fp"])
		iid := strings.ToLower(strings.TrimSpace(kv["iid"]))
		if !IsIrohEndpointID(iid) {
			iid = ""
		}
		var ida []string
		if rawIDA := strings.TrimSpace(kv["ida"]); rawIDA != "" {
			for _, part := range strings.Split(rawIDA, ",") {
				if addr := strings.TrimSpace(part); addr != "" {
					ida = appendUniqueString(ida, addr)
				}
			}
		}

		key := hid
		if key == "" {
			key = strings.ToLower(inst)
		}
		rec, exists := byKey[key]
		if !exists {
			rec = &DiscoveredHost{
				HostID:          hid,
				Label:           lbl,
				TLSFingerprint:  fp,
				IrohEndpointID:  iid,
				IrohDirectAddrs: ida,
				Source:          "lan",
				RequiresPairing: true,
			}
			byKey[key] = rec
		} else {
			if rec.Label == "" && lbl != "" {
				rec.Label = lbl
			}
			if rec.TLSFingerprint == "" && fp != "" {
				rec.TLSFingerprint = fp
			}
			if rec.IrohEndpointID == "" && iid != "" {
				rec.IrohEndpointID = iid
			}
			for _, addr := range ida {
				rec.IrohDirectAddrs = appendUniqueString(rec.IrohDirectAddrs, addr)
			}
		}
		for _, ip := range ips {
			ep := "https://" + net.JoinHostPort(ip, strconv.Itoa(port))
			rec.Endpoints = appendUniqueString(rec.Endpoints, ep)
		}
		if iid != "" {
			rec.Endpoints = appendUniqueString(rec.Endpoints, FormatIrohP2PEndpoint(iid))
		}
	}

	out := make([]DiscoveredHost, 0, len(byKey))
	for _, rec := range byKey {
		sort.Strings(rec.Endpoints)
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].HostID < out[j].HostID
	})
	return out
}

type mdnsSRVData struct {
	target string
	port   int
}

func parseMDNSResponsePacket(
	pkt []byte,
	srcIP string,
	ptrs map[string]struct{},
	srvs map[string]mdnsSRVData,
	txts map[string]map[string]string,
	aMap map[string][]string,
	srcIPByInstance map[string]string,
) {
	var p dnsmessage.Parser
	hdr, err := p.Start(pkt)
	if err != nil || !hdr.Response {
		return
	}
	_ = p.SkipAllQuestions()

	consumeSection := func(next func() (dnsmessage.ResourceHeader, error)) {
		for {
			rh, err := next()
			if err != nil {
				return
			}
			name := strings.ToLower(rh.Name.String())
			switch rh.Type {
			case dnsmessage.TypePTR:
				ptr, err := p.PTRResource()
				if err != nil {
					return
				}
				if name == mdnsServiceName {
					inst := strings.ToLower(ptr.PTR.String())
					ptrs[inst] = struct{}{}
					if srcIP != "" {
						srcIPByInstance[inst] = srcIP
					}
				}
			case dnsmessage.TypeSRV:
				srv, err := p.SRVResource()
				if err != nil {
					return
				}
				srvs[name] = mdnsSRVData{
					target: strings.ToLower(srv.Target.String()),
					port:   int(srv.Port),
				}
				ptrs[name] = struct{}{}
				if srcIP != "" {
					srcIPByInstance[name] = srcIP
				}
			case dnsmessage.TypeTXT:
				txt, err := p.TXTResource()
				if err != nil {
					return
				}
				kv := txts[name]
				if kv == nil {
					kv = make(map[string]string, len(txt.TXT))
					txts[name] = kv
				}
				for _, entry := range txt.TXT {
					k, v, ok := strings.Cut(entry, "=")
					if ok {
						kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
					}
				}
			case dnsmessage.TypeA:
				a, err := p.AResource()
				if err != nil {
					return
				}
				ip := net.IPv4(a.A[0], a.A[1], a.A[2], a.A[3]).String()
				aMap[name] = appendUniqueString(aMap[name], ip)
			default:
				if err := p.SkipAnswer(); err != nil {
					return
				}
			}
		}
	}

	consumeSection(p.AnswerHeader)
	_ = p.SkipAllAuthorities()
	consumeSection(func() (dnsmessage.ResourceHeader, error) { return p.AdditionalHeader() })
}

func appendUniqueString(list []string, item string) []string {
	for _, existing := range list {
		if existing == item {
			return list
		}
	}
	return append(list, item)
}
