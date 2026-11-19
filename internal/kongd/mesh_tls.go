package kongd

import (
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
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func isTestBinary() bool {
	return len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test")
}

const tlsFingerprintPrefix = "sha256:"

// SPKIFingerprint returns the canonical "sha256:<64-hex>" fingerprint of a certificate's SubjectPublicKeyInfo.
func SPKIFingerprint(cert *x509.Certificate) string {
	if cert == nil || len(cert.RawSubjectPublicKeyInfo) == 0 {
		return ""
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return tlsFingerprintPrefix + hex.EncodeToString(sum[:])
}

// NormalizeTLSFingerprint validates and normalizes a "sha256:<64-hex>" fingerprint string.
func NormalizeTLSFingerprint(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", true
	}
	if !strings.HasPrefix(s, tlsFingerprintPrefix) {
		return "", false
	}
	hexPart := strings.TrimPrefix(s, tlsFingerprintPrefix)
	if len(hexPart) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", false
	}
	return s, true
}

func tlsConfigForEndpoint(base *tls.Config, pinnedFP, serverName string) *tls.Config {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if cfg.ServerName == "" && serverName != "" {
		cfg.ServerName = serverName
	}
	normFP, ok := NormalizeTLSFingerprint(pinnedFP)
	if !ok || normFP == "" {
		return cfg
	}
	prevVerify := cfg.VerifyConnection
	cfg.InsecureSkipVerify = true
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if prevVerify != nil {
			if err := prevVerify(cs); err != nil {
				return err
			}
		}
		if len(cs.PeerCertificates) == 0 {
			return errors.New("server presented no TLS certificate")
		}
		leaf := cs.PeerCertificates[0]
		now := time.Now()
		if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
			return fmt.Errorf("server TLS certificate expired or not yet valid (%s..%s)", leaf.NotBefore.Format(time.RFC3339), leaf.NotAfter.Format(time.RFC3339))
		}
		if SPKIFingerprint(leaf) == normFP {
			// TLS handshake already proved possession of the private key matching leaf.RawSubjectPublicKeyInfo.
			return nil
		}
		opts := x509.VerifyOptions{
			DNSName:       serverName,
			CurrentTime:   now,
			Intermediates: x509.NewCertPool(),
		}
		for _, ic := range cs.PeerCertificates[1:] {
			opts.Intermediates.AddCert(ic)
		}
		if _, err := leaf.Verify(opts); err == nil {
			return nil
		}
		return fmt.Errorf("TLS certificate SPKI fingerprint mismatch (got %s, want %s)", SPKIFingerprint(leaf), normFP)
	}
	return cfg
}

func loadOrCreateMeshTLS(serverDir string) (tls.Certificate, string, error) {
	if err := os.MkdirAll(serverDir, 0o700); err != nil {
		return tls.Certificate{}, "", err
	}
	certPath := filepath.Join(serverDir, "mesh-tls.crt")
	keyPath := filepath.Join(serverDir, "mesh-tls.key")

	if certPEM, err := os.ReadFile(certPath); err == nil {
		if keyPEM, kErr := os.ReadFile(keyPath); kErr == nil {
			if cert, fp, pErr := parseTLSCertificateWithFP(certPEM, keyPEM); pErr == nil {
				return cert, fp, nil
			}
		}
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now().Add(-time.Hour)
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "Kong Mesh Peer"},
		NotBefore:    now,
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"kong.local", "localhost"},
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

	if err := writeFileAtomic(certPath, certPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	return parseTLSCertificateWithFP(certPEM, keyPEM)
}

func parseTLSCertificateWithFP(certPEM, keyPEM []byte) (tls.Certificate, string, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if cert.Leaf == nil && len(cert.Certificate) > 0 {
		leaf, pErr := x509.ParseCertificate(cert.Certificate[0])
		if pErr != nil {
			return tls.Certificate{}, "", pErr
		}
		cert.Leaf = leaf
	}
	if cert.Leaf == nil || time.Now().After(cert.Leaf.NotAfter.Add(-24*time.Hour)) {
		return tls.Certificate{}, "", errors.New("mesh-tls certificate expired")
	}
	fp := SPKIFingerprint(cert.Leaf)
	if fp == "" {
		return tls.Certificate{}, "", errors.New("mesh-tls certificate missing SPKI")
	}
	return cert, fp, nil
}
