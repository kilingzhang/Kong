package p2p

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	stunTypeBindingRequest  uint16 = 0x0001
	stunTypeBindingResponse uint16 = 0x0101
	stunAttrMappedAddr      uint16 = 0x0001
	stunAttrXORMappedAddr   uint16 = 0x0020
)

// DefaultSTUNServers lists public zero-account RFC 5389 STUN endpoints reachable both
// inside mainland China and globally.
var DefaultSTUNServers = []string{
	"stun.miwifi.com:3478",
	"stun.qq.com:3478",
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
}

// BuildSTUNBindingRequest builds a 20-byte RFC 5389 Binding Request with a random 12-byte txID.
func BuildSTUNBindingRequest() ([]byte, [12]byte, error) {
	var txID [12]byte
	if _, err := rand.Read(txID[:]); err != nil {
		return nil, txID, err
	}
	pkt := make([]byte, 20)
	binary.BigEndian.PutUint16(pkt[0:2], stunTypeBindingRequest)
	binary.BigEndian.PutUint16(pkt[2:4], 0)
	binary.BigEndian.PutUint32(pkt[4:8], stunMagicCookie)
	copy(pkt[8:20], txID[:])
	return pkt, txID, nil
}

// ParseSTUNBindingResponse parses a STUN Binding Response, returning its transaction ID
// and mapped IP/port (preferring XOR-MAPPED-ADDRESS over MAPPED-ADDRESS).
func ParseSTUNBindingResponse(pkt []byte) ([12]byte, *net.UDPAddr, error) {
	var txID [12]byte
	if len(pkt) < 20 {
		return txID, nil, errors.New("stun response too short")
	}
	msgType := binary.BigEndian.Uint16(pkt[0:2])
	msgLen := int(binary.BigEndian.Uint16(pkt[2:4]))
	if msgType != stunTypeBindingResponse {
		return txID, nil, fmt.Errorf("unexpected stun message type 0x%04x", msgType)
	}
	if binary.BigEndian.Uint32(pkt[4:8]) != stunMagicCookie {
		return txID, nil, errors.New("invalid stun magic cookie")
	}
	if 20+msgLen > len(pkt) {
		return txID, nil, errors.New("truncated stun attributes")
	}
	copy(txID[:], pkt[8:20])

	var mappedFallback *net.UDPAddr
	off := 20
	end := 20 + msgLen
	for off+4 <= end {
		attrType := binary.BigEndian.Uint16(pkt[off : off+2])
		attrLen := int(binary.BigEndian.Uint16(pkt[off+2 : off+4]))
		off += 4
		if off+attrLen > end {
			break
		}
		val := pkt[off : off+attrLen]
		switch attrType {
		case stunAttrXORMappedAddr:
			if addr, err := parseSTUNAddress(val, true, txID); err == nil {
				return txID, addr, nil
			}
		case stunAttrMappedAddr:
			if addr, err := parseSTUNAddress(val, false, txID); err == nil {
				mappedFallback = addr
			}
		}
		// Attributes are padded to 4-byte boundaries.
		if rem := attrLen % 4; rem != 0 {
			attrLen += 4 - rem
		}
		off += attrLen
	}
	if mappedFallback != nil {
		return txID, mappedFallback, nil
	}
	return txID, nil, errors.New("stun response missing mapped address")
}

func parseSTUNAddress(val []byte, xor bool, txID [12]byte) (*net.UDPAddr, error) {
	if len(val) < 8 {
		return nil, errors.New("stun address attribute too short")
	}
	family := val[1]
	port := binary.BigEndian.Uint16(val[2:4])
	if xor {
		port ^= uint16(stunMagicCookie >> 16)
	}
	switch family {
	case 0x01: // IPv4
		ip := make(net.IP, 4)
		copy(ip, val[4:8])
		if xor {
			var magic [4]byte
			binary.BigEndian.PutUint32(magic[:], stunMagicCookie)
			for i := 0; i < 4; i++ {
				ip[i] ^= magic[i]
			}
		}
		return &net.UDPAddr{IP: ip, Port: int(port)}, nil
	case 0x02: // IPv6
		if len(val) < 20 {
			return nil, errors.New("stun ipv6 address attribute too short")
		}
		ip := make(net.IP, 16)
		copy(ip, val[4:20])
		if xor {
			var mask [16]byte
			binary.BigEndian.PutUint32(mask[0:4], stunMagicCookie)
			copy(mask[4:16], txID[:])
			for i := 0; i < 16; i++ {
				ip[i] ^= mask[i]
			}
		}
		return &net.UDPAddr{IP: ip, Port: int(port)}, nil
	default:
		return nil, fmt.Errorf("unsupported stun address family 0x%02x", family)
	}
}

// BuildSTUNBindingResponse creates a RFC 5389 Binding Response with XOR-MAPPED-ADDRESS.
// Used by mock STUN servers in tests and diagnostics.
func BuildSTUNBindingResponse(txID [12]byte, clientAddr *net.UDPAddr) []byte {
	var attr []byte
	if ip4 := clientAddr.IP.To4(); ip4 != nil {
		attr = make([]byte, 12)
		binary.BigEndian.PutUint16(attr[0:2], stunAttrXORMappedAddr)
		binary.BigEndian.PutUint16(attr[2:4], 8)
		attr[4] = 0
		attr[5] = 0x01
		binary.BigEndian.PutUint16(attr[6:8], uint16(clientAddr.Port)^uint16(stunMagicCookie>>16))
		var magic [4]byte
		binary.BigEndian.PutUint32(magic[:], stunMagicCookie)
		for i := 0; i < 4; i++ {
			attr[8+i] = ip4[i] ^ magic[i]
		}
	} else {
		ip16 := clientAddr.IP.To16()
		attr = make([]byte, 24)
		binary.BigEndian.PutUint16(attr[0:2], stunAttrXORMappedAddr)
		binary.BigEndian.PutUint16(attr[2:4], 20)
		attr[4] = 0
		attr[5] = 0x02
		binary.BigEndian.PutUint16(attr[6:8], uint16(clientAddr.Port)^uint16(stunMagicCookie>>16))
		var mask [16]byte
		binary.BigEndian.PutUint32(mask[0:4], stunMagicCookie)
		copy(mask[4:16], txID[:])
		for i := 0; i < 16; i++ {
			attr[8+i] = ip16[i] ^ mask[i]
		}
	}
	pkt := make([]byte, 20+len(attr))
	binary.BigEndian.PutUint16(pkt[0:2], stunTypeBindingResponse)
	binary.BigEndian.PutUint16(pkt[2:4], uint16(len(attr)))
	binary.BigEndian.PutUint32(pkt[4:8], stunMagicCookie)
	copy(pkt[8:20], txID[:])
	copy(pkt[20:], attr)
	return pkt
}

// DiscoverNAT queries multiple STUN servers concurrently over demux (reusing the exact
// same local UDP port as QUIC) and classifies the host's UDP NAT behavior.
func DiscoverNAT(ctx context.Context, demux *DemuxPacketConn, servers []string) (NATType, *net.UDPAddr, error) {
	if demux == nil {
		return NATUnknown, nil, errors.New("nil demux packet conn")
	}
	if len(servers) == 0 {
		servers = DefaultSTUNServers
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	type pendingReq struct {
		server string
		target *net.UDPAddr
		pkt    []byte
		txID   [12]byte
	}
	var reqs []pendingReq
	var wg sync.WaitGroup
	var mu sync.Mutex
	resolver := net.DefaultResolver
	for _, raw := range servers {
		srv := strings.TrimSpace(raw)
		if srv == "" {
			continue
		}
		wg.Add(1)
		go func(s string) {
			defer wg.Done()
			host, portStr, err := net.SplitHostPort(s)
			if err != nil {
				return
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || port <= 0 || port > 65535 {
				return
			}
			var ip net.IP
			if parsed := net.ParseIP(host); parsed != nil {
				ip = parsed
			} else {
				ips, rErr := resolver.LookupIP(probeCtx, "ip4", host)
				if rErr != nil || len(ips) == 0 {
					return
				}
				ip = ips[0]
			}
			pkt, txID, err := BuildSTUNBindingRequest()
			if err != nil {
				return
			}
			mu.Lock()
			reqs = append(reqs, pendingReq{
				server: s,
				target: &net.UDPAddr{IP: ip, Port: port},
				pkt:    pkt,
				txID:   txID,
			})
			mu.Unlock()
		}(srv)
	}
	wg.Wait()
	if len(reqs) == 0 {
		return NATUnknown, nil, errors.New("no resolvable STUN servers")
	}

	// Send initial burst + 1 retry after 600ms if fewer than 2 responses arrived.
	for _, r := range reqs {
		_, _ = demux.WriteRaw(r.pkt, r.target)
	}

	results := make(map[string]*net.UDPAddr, len(reqs))
	retrySent := false
	retryAt := time.Now().Add(600 * time.Millisecond)
	dl, ok := probeCtx.Deadline()
	if !ok {
		dl = time.Now().Add(2500 * time.Millisecond)
	}

	for len(results) < 2 && len(results) < len(reqs) {
		readDL := dl
		if !retrySent && retryAt.Before(readDL) {
			readDL = retryAt
		}
		pkt, _, err := demux.ReadSTUN(readDL)
		if err != nil {
			if !retrySent && time.Now().Before(dl) {
				retrySent = true
				for _, r := range reqs {
					if _, done := results[r.server]; !done {
						_, _ = demux.WriteRaw(r.pkt, r.target)
					}
				}
				continue
			}
			break
		}
		txID, mapped, pErr := ParseSTUNBindingResponse(pkt)
		if pErr != nil || mapped == nil {
			continue
		}
		for _, r := range reqs {
			if bytes.Equal(r.txID[:], txID[:]) {
				results[r.server] = mapped
				break
			}
		}
	}

	if len(results) == 0 {
		return NATUnknown, nil, errors.New("STUN timed out (UDP may be blocked)")
	}

	var observed []*net.UDPAddr
	for _, r := range reqs {
		if addr, ok := results[r.server]; ok {
			observed = append(observed, addr)
		}
	}
	primary := observed[0]

	// Check if reflexive IP matches a local non-private interface IP (direct public IP).
	if isDirectPublicIP(primary.IP) {
		return NATPublic, primary, nil
	}
	if len(observed) >= 2 {
		sameMapping := true
		for _, other := range observed[1:] {
			if !other.IP.Equal(primary.IP) || other.Port != primary.Port {
				sameMapping = false
				break
			}
		}
		if sameMapping {
			return NATCone, primary, nil
		}
		return NATSymmetric, primary, nil
	}
	// Single STUN response: treat as cone-optimistic (punching will still run cleanly).
	return NATCone, primary, nil
}

func isDirectPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			var localIP net.IP
			switch v := raw.(type) {
			case *net.IPNet:
				localIP = v.IP
			case *net.IPAddr:
				localIP = v.IP
			}
			if localIP != nil && localIP.Equal(ip) {
				return true
			}
		}
	}
	return false
}
