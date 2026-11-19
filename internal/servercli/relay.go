package servercli

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"kong/internal/kongd/relay"
)

func dispatchRelayGroup(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(os.Stderr, "Usage: kong relay serve [--listen :8443] [--token <secret>] [--host <public-host>] [--cert file --key file | --insecure-http] [--state-dir dir]")
		return 0
	}
	switch args[0] {
	case "serve":
		return runRelayServe(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "kong relay: unknown subcommand %q (expected: serve)\n", args[0])
		return 2
	}
}

func runRelayServe(args []string) int {
	fs := flag.NewFlagSet("relay serve", flag.ContinueOnError)
	var (
		listenAddr   = fs.String("listen", ":8443", "address to listen on (e.g. :8443 or :443)")
		token        = fs.String("token", "", "shared relay bearer token (auto-generated and persisted if omitted)")
		publicHost   = fs.String("host", "", "public hostname or IP used to print the ready-to-paste relay URL")
		certFile     = fs.String("cert", "", "path to TLS certificate PEM (auto-generated self-signed cert if omitted)")
		keyFile      = fs.String("key", "", "path to TLS private key PEM")
		insecureHTTP = fs.Bool("insecure-http", false, "serve plain HTTP (only use behind a TLS-terminating reverse proxy like Caddy/Nginx)")
		stateDir     = fs.String("state-dir", "", "directory to store auto-generated relay token and TLS certificate")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	dir := strings.TrimSpace(*stateDir)
	if dir == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil {
			dir = filepath.Join(cfgDir, "kong-relay")
		} else {
			dir = filepath.Join(os.TempDir(), "kong-relay")
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "kong relay: create state dir: %v\n", err)
		return 1
	}

	tok := strings.TrimSpace(*token)
	if tok == "" {
		tokPath := filepath.Join(dir, "relay-token")
		if raw, err := os.ReadFile(tokPath); err == nil {
			tok = strings.TrimSpace(string(raw))
		}
		if tok == "" {
			var b [16]byte
			if _, err := rand.Read(b[:]); err != nil {
				fmt.Fprintf(os.Stderr, "kong relay: generate token: %v\n", err)
				return 1
			}
			tok = hex.EncodeToString(b[:])
			if err := os.WriteFile(tokPath, []byte(tok+"\n"), 0o600); err != nil {
				fmt.Fprintf(os.Stderr, "kong relay: save token: %v\n", err)
				return 1
			}
		}
	}

	var tlsCert tls.Certificate
	var tlsFP string
	useTLS := !*insecureHTTP
	if useTLS {
		if strings.TrimSpace(*certFile) != "" || strings.TrimSpace(*keyFile) != "" {
			c, err := tls.LoadX509KeyPair(*certFile, *keyFile)
			if err != nil {
				fmt.Fprintf(os.Stderr, "kong relay: load TLS cert/key: %v\n", err)
				return 1
			}
			tlsCert = c
		} else {
			c, fp, err := loadOrCreateRelayCert(dir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "kong relay: prepare self-signed TLS cert: %v\n", err)
				return 1
			}
			tlsCert = c
			tlsFP = fp
		}
	}

	logger := log.New(os.Stderr, "", log.LstdFlags)
	rs := relay.NewServer(tok, logger)
	httpSrv := &http.Server{
		Handler:           rs.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ln, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kong relay: listen %s: %v\n", *listenAddr, err)
		return 1
	}
	serveLn := ln
	if useTLS {
		serveLn = tls.NewListener(ln, &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{tlsCert},
		})
	}

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	hostForURL := strings.TrimSpace(*publicHost)
	if hostForURL == "" {
		hostForURL = "<your-server-ip-or-domain>"
	}
	shareURL := relay.FormatKongRelayURL(net.JoinHostPort(hostForURL, port), tok, tlsFP, useTLS)
	fmt.Printf("Kong Relay listening on %s (TLS=%v)\n", ln.Addr().String(), useTLS)
	fmt.Printf("Paste this Relay URL into Kong Settings -> Devices & Network -> Advanced:\n  %s\n", shareURL)

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.Serve(serveLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = httpSrv.Shutdown(ctx)
		cancel()
		return 0
	case err := <-errCh:
		fmt.Fprintf(os.Stderr, "kong relay: %v\n", err)
		return 1
	}
}

func loadOrCreateRelayCert(dir string) (tls.Certificate, string, error) {
	certPath := filepath.Join(dir, "relay-tls.crt")
	keyPath := filepath.Join(dir, "relay-tls.key")
	if certPEM, err := os.ReadFile(certPath); err == nil {
		if keyPEM, kErr := os.ReadFile(keyPath); kErr == nil {
			if cert, fp, pErr := parseRelayCert(certPEM, keyPEM); pErr == nil {
				return cert, fp, nil
			}
		}
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	now := time.Now().Add(-time.Hour)
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Kong Relay"},
		NotBefore:    now,
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"kong-relay.local", "localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	return parseRelayCert(certPEM, keyPEM)
}

func parseRelayCert(certPEM, keyPEM []byte) (tls.Certificate, string, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(leaf.RawSubjectPublicKeyInfo)
	return cert, "sha256:" + hex.EncodeToString(sum[:]), nil
}
