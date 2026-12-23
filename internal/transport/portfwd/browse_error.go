package portfwd

import (
	"context"
	"errors"
	"net"
	"syscall"
)

// BrowseReason is why a browser connection through another computer failed.
// It crosses the network in BrowseReasonHeader, so values never change meaning.
type BrowseReason string

const (
	// BrowseOffline means the other computer itself could not be reached.
	BrowseOffline BrowseReason = "offline"
	// BrowseTimeout means the site did not answer in time.
	BrowseTimeout BrowseReason = "timeout"
	// BrowseRefused means nothing accepts connections at the address.
	BrowseRefused BrowseReason = "refused"
	// BrowseNotFound means the site's name has no address.
	BrowseNotFound BrowseReason = "not_found"
	// BrowseProxy means the other computer's proxy did not connect.
	BrowseProxy BrowseReason = "proxy"
	// BrowseBlocked means Kong does not open the address for other devices.
	BrowseBlocked BrowseReason = "blocked"
	// BrowseNoAnswer means the connection closed before the site sent anything.
	BrowseNoAnswer BrowseReason = "no_answer"
	// BrowseFailed is any other failure to connect to the site.
	BrowseFailed BrowseReason = "failed"
)

// BrowseReasonHeader carries the BrowseReason of a refused browse upgrade.
const BrowseReasonHeader = "X-Kong-Browse-Reason"

// windowsConnRefused is WSAECONNREFUSED, which syscall.ECONNREFUSED does not
// match on Windows.
const windowsConnRefused = syscall.Errno(10061)

// BrowseError is a failed browser connection with its reason.
type BrowseError struct {
	Reason BrowseReason
	Err    error
}

func (e *BrowseError) Error() string { return e.Err.Error() }
func (e *BrowseError) Unwrap() error { return e.Err }

// BrowseReasonOf returns why err failed a browser connection, "" for nil.
func BrowseReasonOf(err error) BrowseReason {
	var known *BrowseError
	var dns *net.DNSError
	var timeout net.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &known):
		return known.Reason
	case errors.Is(err, ErrPolicyDenied):
		return BrowseBlocked
	case errors.As(err, &dns) && dns.IsNotFound:
		return BrowseNotFound
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return BrowseTimeout
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, windowsConnRefused):
		return BrowseRefused
	}
	return BrowseFailed
}
