package kongd

import (
	"crypto/rand"
	"encoding/hex"
)

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}
