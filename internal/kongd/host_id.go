//go:build !ios && !android

package kongd

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"strings"
	"time"

	"kong/internal/kongdb"
)

func ensureNodeIdentity(db *kongdb.DB) (kongdb.NodeIdentity, tls.Certificate, error) {
	nowMs := time.Now().UnixMilli()
	row, exists, err := db.GetNodeIdentity()
	if err != nil {
		return kongdb.NodeIdentity{}, tls.Certificate{}, err
	}
	changed := !exists
	if !isValidHostID(row.HostID) {
		row.HostID = "hostid:" + randomHex(16)
		changed = true
	}
	if decoded, dErr := hex.DecodeString(strings.ToLower(strings.TrimSpace(row.IrohSecretHex))); dErr != nil || len(decoded) != 32 {
		var seed [32]byte
		if _, rErr := rand.Read(seed[:]); rErr != nil {
			return kongdb.NodeIdentity{}, tls.Certificate{}, rErr
		}
		row.IrohSecretHex = hex.EncodeToString(seed[:])
		changed = true
	} else {
		row.IrohSecretHex = strings.ToLower(strings.TrimSpace(row.IrohSecretHex))
	}

	var cert tls.Certificate
	var fp string
	if row.TLSCertPEM != "" && row.TLSKeyPEM != "" {
		if parsedCert, parsedFP, pErr := parseTLSCertificateWithFP([]byte(row.TLSCertPEM), []byte(row.TLSKeyPEM)); pErr == nil {
			cert = parsedCert
			fp = parsedFP
		}
	}
	if fp == "" {
		certPEM, keyPEM, newCert, newFP, gErr := generateMeshTLSKeyPair()
		if gErr != nil {
			return kongdb.NodeIdentity{}, tls.Certificate{}, gErr
		}
		row.TLSCertPEM = string(certPEM)
		row.TLSKeyPEM = string(keyPEM)
		row.TLSFP = newFP
		cert = newCert
		fp = newFP
		changed = true
	} else if row.TLSFP != fp {
		row.TLSFP = fp
		changed = true
	}
	if row.CreatedAtMs <= 0 {
		row.CreatedAtMs = nowMs
		changed = true
	}
	if changed {
		row.UpdatedAtMs = nowMs
		if err := db.UpsertNodeIdentity(row); err != nil {
			return kongdb.NodeIdentity{}, tls.Certificate{}, err
		}
	}
	return row, cert, nil
}

func loadOrCreateHostID(stateDir string) (string, error) {
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	row, _, err := ensureNodeIdentity(db)
	if err != nil {
		return "", err
	}
	return row.HostID, nil
}

func loadOrCreateMeshTLS(stateOrServerDir string) (tls.Certificate, string, error) {
	db, err := kongdb.OpenStateDir(stateOrServerDir)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	defer func() { _ = db.Close() }()
	row, cert, err := ensureNodeIdentity(db)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return cert, row.TLSFP, nil
}

func isValidHostID(id string) bool {
	if !strings.HasPrefix(id, "hostid:") {
		return false
	}
	rest := strings.TrimPrefix(id, "hostid:")
	if len(rest) < 16 || len(rest) > 64 {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func readConfigValueFromDB(pathOrDir, key string) (string, bool, error) {
	db, err := kongdb.OpenStateDir(pathOrDir)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = db.Close() }()
	r, ok, gErr := db.GetConfig(key)
	return r.ValueJSON, ok, gErr
}

func putRawConfigInDB(pathOrDir, key, rawJSON string) error {
	db, err := kongdb.OpenStateDir(pathOrDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.PutConfig(kongdb.ConfigRow{Key: key, Revision: 1, UpdatedAtMs: 1, ValueJSON: rawJSON})
}
