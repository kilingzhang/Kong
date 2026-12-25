package kongrpc

import (
	"time"

	"kong/internal/kongproto"
	"kong/internal/redact"
)

// ClientFailure describes a failed control operation without its request or
// response payload. Err is for classification by the observer, not logging.
type ClientFailure struct {
	Stage     string
	Method    string
	RequestID string
	ClientID  string
	Duration  time.Duration
	Err       error
}

func (c *Client) observeFailure(f ClientFailure) {
	if observe := c.opts.OnFailure; observe != nil && f.Err != nil {
		f.Method = ControlDiagnosticIdentifier(f.Method)
		f.RequestID = ControlDiagnosticIdentifier(f.RequestID)
		f.ClientID = ControlDiagnosticIdentifier(f.ClientID)
		observe(f)
	}
}

func ControlDiagnosticIdentifier(value string) string {
	if len(value) > 128 {
		return "[redacted]"
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '-' || c == '.' || c == ':' {
			continue
		}
		return "[redacted]"
	}
	return redact.Secrets(value)
}

// ControlDiagnosticErrorCode retains standard API codes without recording
// arbitrary values from remote servers.
func ControlDiagnosticErrorCode(code string) string {
	switch code {
	case kongproto.ErrCodeBadRequest, kongproto.ErrCodeNotFound, kongproto.ErrCodeMethodNotFound, kongproto.ErrCodeConflict, kongproto.ErrCodeNotSupported,
		kongproto.ErrCodeRefused, kongproto.ErrCodeClientUnavailable, kongproto.ErrCodeTooLarge, kongproto.ErrCodeTimeout, kongproto.ErrCodeInternal,
		kongproto.ErrCodeUnsupportedByPeer, kongproto.ErrCodeUpdateRequired, kongproto.ErrCodeDeadlineExceeded, kongproto.ErrCodeStalled, kongproto.ErrCodeCancelled,
		kongproto.ErrCodeLinkLost, kongproto.ErrCodeRestarting, kongproto.ErrCodeOverloaded,
		kongproto.ErrCodeMountUnavailable, kongproto.ErrCodeFilesOffline, kongproto.ErrCodeNoMatchingDevice:
		return code
	default:
		return "unknown"
	}
}
