//go:build !ios && !android

package kongd

import (
	"context"
	"net"
	"strings"
	"sync"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

type mdnsResponder struct {
	mu           sync.Mutex
	adv          MDNSAdvertisement
	pc           net.PacketConn
	customListen bool
	closed       bool
	done         chan struct{}
}

func newMDNSResponder(listenAddr string) (*mdnsResponder, error) {
	addr := strings.TrimSpace(listenAddr)
	custom := addr != ""
	var pc net.PacketConn
	var err error
	if custom {
		pc, err = net.ListenPacket("udp4", addr)
	} else {
		lc := net.ListenConfig{Control: mdnsReuseControl}
		pc, err = lc.ListenPacket(context.Background(), "udp4", ":5353")
		if err == nil {
			joinMDNSMulticast(pc)
		}
	}
	if err != nil {
		return nil, err
	}
	r := &mdnsResponder{
		pc:           pc,
		customListen: custom,
		done:         make(chan struct{}),
	}
	go r.serve()
	return r, nil
}

func joinMDNSMulticast(pc net.PacketConn) {
	if pc == nil {
		return
	}
	p4 := ipv4.NewPacketConn(pc)
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251)}
	joined := 0
	mcastIfaces := mdnsMulticastInterfaces()
	for i := range mcastIfaces {
		if p4.JoinGroup(&mcastIfaces[i], group) == nil {
			joined++
		}
	}
	if joined == 0 {
		_ = p4.JoinGroup(nil, group)
	}
	_ = p4.SetMulticastLoopback(true)
}

func (r *mdnsResponder) RejoinMulticast() {
	if r == nil || r.customListen {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	pc := r.pc
	r.mu.Unlock()
	joinMDNSMulticast(pc)
}

func (r *mdnsResponder) Addr() string {
	if r == nil || r.pc == nil {
		return ""
	}
	return r.pc.LocalAddr().String()
}

func (r *mdnsResponder) Update(adv MDNSAdvertisement) {
	if r == nil {
		return
	}
	r.mu.Lock()
	adv.IPv4s = append([]net.IP(nil), adv.IPv4s...)
	r.adv = adv
	r.mu.Unlock()
}

func (r *mdnsResponder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	pc := r.pc
	adv := r.adv
	custom := r.customListen
	r.mu.Unlock()
	if pc != nil {
		if !custom && adv.Port > 0 {
			ips := adv.IPv4s
			if len(ips) == 0 {
				ips = enumerateLANIPv4s()
			}
			if pkt, err := buildMDNSGoodbye(adv, ips); err == nil && len(pkt) > 0 {
				_, _ = pc.WriteTo(pkt, &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353})
			}
		}
		_ = pc.Close()
	}
	<-r.done
}

func (r *mdnsResponder) serve() {
	defer close(r.done)
	buf := make([]byte, 4096)
	mcastDest := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	for {
		n, src, err := r.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		wantsService, wantUnicast := parseMDNSQuery(buf[:n])
		if !wantsService {
			continue
		}
		r.mu.Lock()
		adv := r.adv
		r.mu.Unlock()
		if adv.Port <= 0 {
			continue
		}
		ips := adv.IPv4s
		if len(ips) == 0 {
			ips = enumerateLANIPv4s()
		}
		if len(ips) == 0 && r.customListen {
			ips = []net.IP{net.IPv4(127, 0, 0, 1)}
		}
		resp, err := buildMDNSResponse(adv, ips)
		if err != nil || len(resp) == 0 {
			continue
		}
		dest := src
		if udpSrc, ok := src.(*net.UDPAddr); ok && !r.customListen && udpSrc.Port == 5353 && !wantUnicast {
			dest = mcastDest
		}
		_, _ = r.pc.WriteTo(resp, dest)
	}
}

func parseMDNSQuery(pkt []byte) (wantsService bool, wantUnicast bool) {
	var p dnsmessage.Parser
	hdr, err := p.Start(pkt)
	if err != nil || hdr.Response {
		return false, false
	}
	for {
		q, err := p.Question()
		if err != nil {
			return wantsService, wantUnicast
		}
		if strings.EqualFold(q.Name.String(), mdnsServiceName) && (q.Type == dnsmessage.TypePTR || q.Type == dnsmessage.TypeALL) {
			wantsService = true
			if uint16(q.Class)&0x8000 != 0 {
				wantUnicast = true
			}
		}
	}
}
