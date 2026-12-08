package kongd

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"

	"kong/internal/kongproto"
)

// testDeviceKey is a valid device key made from one seed byte, for a device
// that is never started.
func testDeviceKey(seed byte) string {
	pub := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	return hex.EncodeToString(pub)
}

// testDeviceEndpoint is the host record endpoint of testDeviceKey(seed).
func testDeviceEndpoint(seed byte) string {
	return kongproto.FormatIrohP2PEndpoint(testDeviceKey(seed))
}
