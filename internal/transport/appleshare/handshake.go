package appleshare

import (
	"context"
	"crypto/aes"
	"crypto/des"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"time"
)

const (
	appleSecurityDH   = 30
	appleSecurityDH31 = 31
	appleSecurityDH32 = 32
)

// connect opens the TCP connection, defaulting to the Screen Sharing port.
func connect(ctx context.Context, addr string) (net.Conn, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, errors.New("appleshare: address is required")
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(addr, "5900")
	}

	d := net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	return conn, nil
}

// handshake performs the cleartext RFB exchange and leaves the connection ready
// for the Apple prelude. The returned wrap key decrypts the first rekey.
func handshake(w *wire, opts Options) (ServerInfo, []byte, int, error) {
	version, err := negotiateVersion(w)
	if err != nil {
		return ServerInfo{}, nil, 0, err
	}

	secType, err := selectSecurity(w, version, opts)
	if err != nil {
		return ServerInfo{}, nil, 0, err
	}

	var wrapKey []byte
	switch secType {
	case SecurityNone:
	case SecurityVNCAuth:
		if err := authenticateVNC(w, opts.Password); err != nil {
			return ServerInfo{}, nil, 0, err
		}
	case SecurityAppleDH, 31, 32:
		wrapKey, err = authenticateAppleDH(w, opts.Username, opts.Password)
		if err != nil {
			return ServerInfo{}, nil, 0, err
		}
	}
	if err := readSecurityResult(w); err != nil {
		return ServerInfo{}, nil, 0, err
	}

	if err := w.writeMessage([]byte{clientInitFlag}); err != nil {
		return ServerInfo{}, nil, 0, fmt.Errorf("appleshare: write ClientInit: %w", err)
	}
	info, err := readServerInit(w)
	if err != nil {
		return ServerInfo{}, nil, 0, err
	}
	peer := fmt.Sprint(w.conn.RemoteAddr())
	if _, relayed := w.conn.(*relayConn); relayed {
		peer = "via Kong on the Mac"
	}
	opts.log(fmt.Sprintf("screen sharing %s: %dx%d %q", peer, info.Width, info.Height, info.Name))
	return info, wrapKey, version, nil
}

func negotiateVersion(w *wire) (int, error) {
	banner := make([]byte, 12)
	if err := w.readFull(banner); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	text := string(banner)
	if !strings.HasPrefix(text, "RFB ") {
		return 0, fmt.Errorf("appleshare: not an RFB server: %q", text)
	}
	var major, minor int
	if _, err := fmt.Sscanf(text, "RFB %3d.%3d\n", &major, &minor); err != nil || major != 3 {
		return 0, fmt.Errorf("appleshare: unsupported RFB banner %q", text)
	}
	switch {
	case minor >= 889:
		if err := w.writeRaw([]byte(protocolVersion889)); err != nil {
			return 0, fmt.Errorf("appleshare: write version: %w", err)
		}
		return 889, nil
	case minor >= 8:
		if err := w.writeRaw([]byte(protocolVersion8)); err != nil {
			return 0, fmt.Errorf("appleshare: write version: %w", err)
		}
		return 8, nil
	default:
		return 0, fmt.Errorf("appleshare: server speaks RFB 3.%d; 3.8 or newer is required", minor)
	}
}

func selectSecurity(w *wire, version int, opts Options) (SecurityType, error) {
	if version < 7 {
		t, err := w.readU32()
		if err != nil {
			return 0, fmtShortRead("security type", err)
		}
		return SecurityType(t), nil
	}
	count, err := w.readU8()
	if err != nil {
		return 0, fmtShortRead("security type count", err)
	}
	if count == 0 {
		reason, _ := readReason(w)
		return 0, fmt.Errorf("appleshare: server refused the connection: %s", reason)
	}
	types, err := w.readBytes(int(count))
	if err != nil {
		return 0, fmtShortRead("security types", err)
	}
	chosen := chooseSecurity(types, opts)
	if chosen == 0 {
		return 0, fmt.Errorf("appleshare: no supported sign-in method among %v", types)
	}
	if err := w.writeRaw([]byte{byte(chosen)}); err != nil {
		return 0, fmt.Errorf("appleshare: select security type: %w", err)
	}
	return chosen, nil
}

func chooseSecurity(offered []byte, opts Options) SecurityType {
	has := func(t SecurityType) bool {
		for _, v := range offered {
			if SecurityType(v) == t {
				return true
			}
		}
		return false
	}
	appleDH := []SecurityType{SecurityAppleDH, 31, 32}
	if opts.Username != "" || opts.Password != "" {
		for _, t := range appleDH {
			if has(t) {
				return t
			}
		}
	}
	if opts.Password != "" && has(SecurityVNCAuth) {
		return SecurityVNCAuth
	}
	if has(SecurityNone) {
		return SecurityNone
	}
	return 0
}

func readSecurityResult(w *wire) error {
	var b [4]byte
	if err := w.readFull(b[:]); err != nil {
		return fmtShortRead("security result", err)
	}
	if binary.BigEndian.Uint32(b[:]) == 0 {
		return nil
	}
	reason, _ := readReason(w)
	if reason == "" {
		return ErrAuthFailed
	}
	return fmt.Errorf("%w: %s", ErrAuthFailed, reason)
}

func readReason(w *wire) (string, error) {
	n, err := w.readU32()
	if err != nil {
		return "", err
	}
	if n > 1<<16 {
		return "", errors.New("appleshare: reason too long")
	}
	b, err := w.readBytes(int(n))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func readServerInit(w *wire) (ServerInfo, error) {
	var b [4]byte
	if err := w.readFull(b[:]); err != nil {
		return ServerInfo{}, fmtShortRead("ServerInit size", err)
	}
	info := ServerInfo{
		Width:  int(binary.BigEndian.Uint16(b[0:2])),
		Height: int(binary.BigEndian.Uint16(b[2:4])),
	}
	pf, err := w.readBytes(16)
	if err != nil {
		return ServerInfo{}, fmtShortRead("ServerInit pixel format", err)
	}
	format, err := parsePixelFormat(pf)
	if err != nil {
		return ServerInfo{}, err
	}
	info.Format = format
	n, err := w.readU32()
	if err != nil {
		return ServerInfo{}, fmtShortRead("ServerInit name length", err)
	}
	if n > 1<<20 {
		return ServerInfo{}, errors.New("appleshare: ServerInit name too long")
	}
	name, err := w.readBytes(int(n))
	if err != nil {
		return ServerInfo{}, fmtShortRead("ServerInit name", err)
	}
	info.Name = string(name)
	if info.Width <= 0 || info.Height <= 0 {
		return ServerInfo{}, errors.New("appleshare: server reported an empty framebuffer")
	}
	return info, nil
}

func authenticateAppleDH(w *wire, username, password string) ([]byte, error) {
	gen, err := w.readU16()
	if err != nil {
		return nil, fmtShortRead("DH generator", err)
	}
	keyLen, err := w.readU16()
	if err != nil {
		return nil, fmtShortRead("DH key length", err)
	}
	if keyLen < 64 || keyLen > 1024 {
		return nil, fmt.Errorf("appleshare: invalid DH key length %d", keyLen)
	}
	modulus, err := w.readBytes(int(keyLen))
	if err != nil {
		return nil, fmtShortRead("DH modulus", err)
	}
	serverPub, err := w.readBytes(int(keyLen))
	if err != nil {
		return nil, fmtShortRead("DH public key", err)
	}

	p := new(big.Int).SetBytes(modulus)
	if p.Sign() <= 0 {
		return nil, errors.New("appleshare: invalid DH modulus")
	}
	g := big.NewInt(int64(gen))
	priv, err := randomBigInt(int(keyLen))
	if err != nil {
		return nil, err
	}
	clientPub := new(big.Int).Exp(g, priv, p)
	shared := new(big.Int).Exp(new(big.Int).SetBytes(serverPub), priv, p)
	sharedPadded := leftPad(shared, int(keyLen))
	key := md5.Sum(sharedPadded)

	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("appleshare: DH cipher: %w", err)
	}
	credentials := make([]byte, 128)
	if _, err := rand.Read(credentials); err != nil {
		return nil, fmt.Errorf("appleshare: credential padding: %w", err)
	}
	writeCString(credentials[:64], username)
	writeCString(credentials[64:], password)
	encrypted := make([]byte, 128)
	for off := 0; off < len(credentials); off += aes.BlockSize {
		block.Encrypt(encrypted[off:off+aes.BlockSize], credentials[off:off+aes.BlockSize])
	}
	clear(credentials)

	reply := make([]byte, 0, len(encrypted)+int(keyLen))
	reply = append(reply, encrypted...)
	reply = append(reply, leftPad(clientPub, int(keyLen))...)
	if err := w.writeRaw(reply); err != nil {
		return nil, fmt.Errorf("appleshare: DH response: %w", err)
	}
	return key[:], nil
}

func authenticateVNC(w *wire, password string) error {
	challenge, err := w.readBytes(16)
	if err != nil {
		return fmtShortRead("VNC challenge", err)
	}
	key := make([]byte, 8)
	copy(key, password)
	for i := range key {
		key[i] = reverseBits(key[i])
	}
	block, err := des.NewCipher(key)
	if err != nil {
		return fmt.Errorf("appleshare: VNC cipher: %w", err)
	}
	response := make([]byte, 16)
	block.Encrypt(response[0:8], challenge[0:8])
	block.Encrypt(response[8:16], challenge[8:16])
	if err := w.writeRaw(response); err != nil {
		return fmt.Errorf("appleshare: VNC response: %w", err)
	}
	return nil
}

func reverseBits(b byte) byte {
	var out byte
	for i := 0; i < 8; i++ {
		out = (out << 1) | (b & 1)
		b >>= 1
	}
	return out
}

func randomBigInt(bits int) (*big.Int, error) {
	buf := make([]byte, bits)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("appleshare: DH private key: %w", err)
	}
	v := new(big.Int).SetBytes(buf)
	if v.Sign() == 0 {
		v.SetInt64(2)
	}
	return v, nil
}

func leftPad(v *big.Int, size int) []byte {
	out := make([]byte, size)
	b := v.Bytes()
	if len(b) > size {
		b = b[len(b)-size:]
	}
	copy(out[size-len(b):], b)
	return out
}

func writeCString(dst []byte, value string) {
	b := []byte(value)
	if len(b) > len(dst)-1 {
		b = b[:len(dst)-1]
	}
	copy(dst, b)
	dst[len(b)] = 0
}
