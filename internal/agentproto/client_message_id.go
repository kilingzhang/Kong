package agentproto

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// NewClientMessageID returns a random idempotency key for one logical turn
// submission. Retries of the same submission must reuse the key.
func NewClientMessageID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("cmid-%d", time.Now().UnixNano())
	}
	return "cmid-" + hex.EncodeToString(raw[:])
}
