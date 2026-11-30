package kongproto

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
)

// PairingDeviceProof proves possession of a Kong installation's pairing key.
// Neither a device name nor a connection ID can prove ownership.
type PairingDeviceProof struct {
	PublicKey []byte `json:"public_key"`
	Signature []byte `json:"signature"`
}

// PairingDeviceHeader carries the proof outside the strict exchange JSON so
// older hosts can still accept an invitation from a newer client.
const PairingDeviceHeader = "Kong-Pairing-Device"

func (p *PairingDeviceProof) HeaderValue() string {
	if p == nil || len(p.PublicKey) != ed25519.PublicKeySize || len(p.Signature) != ed25519.SignatureSize {
		return ""
	}
	var bytes [ed25519.PublicKeySize + ed25519.SignatureSize]byte
	copy(bytes[:], p.PublicKey)
	copy(bytes[ed25519.PublicKeySize:], p.Signature)
	return base64.RawURLEncoding.EncodeToString(bytes[:])
}

func ParsePairingDeviceHeader(value string) *PairingDeviceProof {
	if len(value) != base64.RawURLEncoding.EncodedLen(ed25519.PublicKeySize+ed25519.SignatureSize) {
		return nil
	}
	bytes, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(bytes) != ed25519.PublicKeySize+ed25519.SignatureSize {
		return nil
	}
	return &PairingDeviceProof{PublicKey: bytes[:ed25519.PublicKeySize], Signature: bytes[ed25519.PublicKeySize:]}
}

type PairingProofPurpose string

const (
	PairingProofExchange   PairingProofPurpose = "exchange"
	PairingProofConnection PairingProofPurpose = "connection"
)

func SignPairingDevice(key ed25519.PrivateKey, purpose PairingProofPurpose, challenge string) *PairingDeviceProof {
	if len(key) != ed25519.PrivateKeySize || strings.TrimSpace(challenge) == "" {
		return nil
	}
	return &PairingDeviceProof{
		PublicKey: key.Public().(ed25519.PublicKey),
		Signature: ed25519.Sign(key, pairingDeviceMessage(purpose, challenge)),
	}
}

// VerifiedKey returns the stable device key only if the proof matches this request.
func (p *PairingDeviceProof) VerifiedKey(purpose PairingProofPurpose, challenge string) string {
	if p == nil || strings.TrimSpace(challenge) == "" || len(p.PublicKey) != ed25519.PublicKeySize ||
		!ed25519.Verify(ed25519.PublicKey(p.PublicKey), pairingDeviceMessage(purpose, challenge), p.Signature) {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(p.PublicKey)
}

func pairingDeviceMessage(purpose PairingProofPurpose, challenge string) []byte {
	return []byte("kong-pairing-device/" + string(purpose) + "\n" + strings.TrimSpace(challenge))
}
