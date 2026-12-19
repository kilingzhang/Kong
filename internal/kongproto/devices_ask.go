package kongproto

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// Asking a nearby device to add this one, and confirming one number
// (docs/specs/devices.md 2.3).
const (
	// DevicesAskStartMethod asks a nearby device; it answers once the
	// number is known. Only the person at this device starts an ask.
	DevicesAskStartMethod = "devices.ask.start"
	// DevicesAskWaitMethod waits a while for the answer to an ask.
	DevicesAskWaitMethod = "devices.ask.wait"
	// DevicesAskCancelMethod stops asking.
	DevicesAskCancelMethod = "devices.ask.cancel"
	// DevicesAskListMethod returns the questions on this device and the
	// asks it sent.
	DevicesAskListMethod = "devices.ask.list"
	// DevicesAskAnswerMethod adds the device that asked, or turns it away.
	DevicesAskAnswerMethod = "devices.ask.answer"
	// DevicesAsksEvent carries DevicesAsks whenever a question or an ask
	// changes.
	DevicesAsksEvent = "devices_asks"
	// DevicesAskPath is where a device that is not yet one of the user's
	// devices asks to be added, over its link.
	DevicesAskPath = "/api/devices/ask"

	// ErrCodeNotNearby refuses an ask that came over a relay or the
	// public internet.
	ErrCodeNotNearby = "not_nearby"
	// ErrCodeAskBusy refuses an ask while another one is open, or too
	// soon after the last one.
	ErrCodeAskBusy = "ask_busy"

	// AskTTL is how long a question waits for a person.
	AskTTL = 2 * time.Minute
)

// The states of an ask, on both devices.
const (
	AskWaiting  = "waiting"
	AskAdded    = "added"
	AskDeclined = "declined"
	AskExpired  = "expired"
	AskCanceled = "canceled"
	// AskFailed is an ask that never reached a person: the device was not
	// reachable, refused, or was busy. Only the asking device has it.
	AskFailed = "failed"
)

// Why an ask failed, for the app to say in its own words.
const (
	AskReasonUnreachable = "unreachable"
	AskReasonNotNearby   = "not_nearby"
	AskReasonBusy        = "busy"
	AskReasonRefused     = "refused"
)

// The steps of an ask on the wire, in order.
const (
	AskStepAsk    = "ask"
	AskStepReveal = "reveal"
	AskStepWait   = "wait"
	AskStepCancel = "cancel"
)

// DevicesAskRequest is one step of an ask, posted to DevicesAskPath. The
// asking device sends Commit with the first step and reveals Nonce only after
// it has the other device's nonce, so neither side picks the number.
type DevicesAskRequest struct {
	Step   string `json:"step"`
	ID     string `json:"id,omitempty"`
	Commit string `json:"commit,omitempty"`
	Nonce  string `json:"nonce,omitempty"`
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind,omitempty"`
	// Cards holds the asking device's own card and the cards of the
	// computers in its list.
	Cards []NodeCard `json:"cards,omitempty"`
}

// DevicesAskReply answers one step of an ask. Nonce is the answering
// device's nonce, sent with the first step. Once the state is AskAdded, List
// and Cards are the answering device's list and the cards of its computers.
type DevicesAskReply struct {
	ID    string `json:"id,omitempty"`
	Nonce string `json:"nonce,omitempty"`
	Name  string `json:"name,omitempty"`
	// Joining is set when the answering device has no other devices yet:
	// its person is asked to join, and clicks Join rather than Add.
	Joining bool              `json:"joining,omitempty"`
	State   string            `json:"state"`
	List    DevicesListOutput `json:"list"`
	Cards   []NodeCard        `json:"cards,omitempty"`
}

// DevicesAskQuestion is a question on this device: another device asks to
// be added.
type DevicesAskQuestion struct {
	ID     string `json:"id"`
	Device string `json:"device"`
	Name   string `json:"name"`
	Kind   string `json:"kind,omitempty"`
	Number string `json:"number"`
	// Joining is set when this device has no other devices yet: the person
	// is asked to join the other device's devices.
	Joining   bool      `json:"joining,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DevicesAskOutgoing is an ask this device sent.
type DevicesAskOutgoing struct {
	ID     string `json:"id"`
	Device string `json:"device"`
	Name   string `json:"name"`
	// Number is set once both nonces are known.
	Number string `json:"number,omitempty"`
	// Joining is set when the other device's person clicks Join rather
	// than Add.
	Joining bool   `json:"joining,omitempty"`
	State   string `json:"state"`
	// Reason and Error say why an ask failed.
	Reason    string    `json:"reason,omitempty"`
	Error     string    `json:"error,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

// Done reports whether the ask has its final state.
func (o DevicesAskOutgoing) Done() bool { return o.State != AskWaiting }

// DevicesAsks is what the asks event and devices.ask.list carry.
type DevicesAsks struct {
	Questions []DevicesAskQuestion `json:"questions,omitempty"`
	Asks      []DevicesAskOutgoing `json:"asks,omitempty"`
}

// DevicesAskStartInput names the nearby device to ask by its card.
type DevicesAskStartInput struct {
	Card NodeCard `json:"card"`
}

// DevicesAskIDInput names one ask this device sent.
type DevicesAskIDInput struct {
	ID string `json:"id"`
}

// DevicesAskAnswerInput answers one question, named by its ID or its
// number; with neither, the only question open.
type DevicesAskAnswerInput struct {
	ID     string `json:"id,omitempty"`
	Number string `json:"number,omitempty"`
	Accept bool   `json:"accept"`
}

// NewAskNonce returns 32 random bytes in lower-case hex.
func NewAskNonce() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// ValidAskNonce reports whether s is a nonce: 64 lower-case hex characters.
func ValidAskNonce(s string) bool { return ValidJoinSecret(s) }

// AskCommit is the commitment to a nonce the asking device sends first.
func AskCommit(nonce string) string {
	sum := sha256.Sum256([]byte("kong-join-commit-v1|" + nonce))
	return hex.EncodeToString(sum[:])
}

// AskNumber is the number both devices show: SHA-256 over both device keys
// in sorted order, then the asking device's nonce and the answering
// device's, first 4 bytes mod 1,000,000, as 6 digits.
func AskNumber(askerKey, answererKey, askerNonce, answererNonce string) string {
	a := strings.ToLower(strings.TrimSpace(askerKey))
	b := strings.ToLower(strings.TrimSpace(answererKey))
	if b < a {
		a, b = b, a
	}
	sum := sha256.Sum256([]byte("kong-join-v1|" + a + "|" + b + "|" + askerNonce + "|" + answererNonce))
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[:4])%1_000_000)
}

// FormatAskNumber spaces a 6-digit number in two groups of three, the way
// both devices show it.
func FormatAskNumber(n string) string {
	if len(n) != 6 {
		return n
	}
	return n[:3] + " " + n[3:]
}

// NormalizeAskNumber drops the spaces and dashes people type in a number.
func NormalizeAskNumber(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
}

// AskFailureReason names why an ask never reached a person, for the app to
// say in its own words.
func AskFailureReason(err error) string {
	if apiErr, ok := AsAPIError(err); ok {
		switch apiErr.Code {
		case ErrCodeNotNearby:
			return AskReasonNotNearby
		case ErrCodeAskBusy:
			return AskReasonBusy
		}
		return AskReasonRefused
	}
	return AskReasonUnreachable
}
