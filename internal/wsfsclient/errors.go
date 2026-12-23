//go:build !ios && !android

package wsfsclient

import (
	"context"
	"errors"
	"os"
	"strings"

	"kong/internal/kongproto"
)

// ErrorKind is why a workspace operation failed, in terms every platform can
// translate. The workspace host runs another operating system than the
// runner, and the error reaches the runner as text, so each mount turns a
// kind into its own errno or NTSTATUS.
type ErrorKind int

const (
	ErrorKindOther ErrorKind = iota
	ErrorKindNotFound
	ErrorKindExist
	ErrorKindPermission
	ErrorKindNotEmpty
	ErrorKindIsDirectory
	ErrorKindNotDirectory
	ErrorKindInvalid
	ErrorKindLinkDown
	ErrorKindBusy
	ErrorKindTooLarge
	ErrorKindNoSpace
	// ErrorKindUnsupported means the workspace host does not serve the
	// method at all, which happens when it runs an older Kong.
	ErrorKindUnsupported
)

// IsLeaseExpired tells that the host refused err because the lease ran out.
// A renewal makes the request succeed when it is sent again.
func IsLeaseExpired(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		if apiErr.Code != kongproto.ErrCodeRefused {
			return false
		}
		msg = strings.ToLower(apiErr.Message)
	}
	// Only the reason decides, so that a path such as "notes/lease
	// expired.md" does not make a missing file look like a lapsed lease.
	if idx := strings.LastIndex(msg, ": "); idx >= 0 {
		msg = msg[idx+2:]
	}
	return strings.Contains(msg, "lease expired")
}

// isLeaseGone tells that the host answered that it has no such lease for
// this token, which no renewal brings back: it restarted, or the session
// let go of the workspace. It may share the workspace again since, under the
// same ID with another token.
func isLeaseGone(err error) bool {
	if err == nil {
		return false
	}
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		return apiErr.Code == kongproto.ErrCodeNotFound ||
			apiErr.Code == kongproto.ErrCodeRefused && strings.Contains(strings.ToLower(apiErr.Message), "capability token rejected")
	}
	msg := strings.ToLower(err.Error())
	if idx := strings.LastIndex(msg, ": "); idx >= 0 {
		msg = msg[idx+2:]
	}
	return strings.Contains(msg, "lease not found") || strings.Contains(msg, "capability token rejected")
}

// isLeaseRefused tells that a request failed because the host does not know
// the lease it was made on. Unlike isLeaseGone it holds for any request: a
// missing file is "not found" as well.
func isLeaseRefused(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		msg = apiErr.Message
	}
	msg = strings.ToLower(msg)
	if idx := strings.LastIndex(msg, ": "); idx >= 0 {
		msg = msg[idx+2:]
	}
	return strings.Contains(msg, "attachment lease not found") || strings.Contains(msg, "capability token rejected")
}

// ClassifyError names why err failed.
func ClassifyError(err error) ErrorKind {
	if err == nil {
		return ErrorKindOther
	}
	switch {
	case errors.Is(err, ErrLinkDown):
		return ErrorKindLinkDown
	case errors.Is(err, context.DeadlineExceeded):
		return ErrorKindLinkDown
	case errors.Is(err, ErrScanStorm):
		return ErrorKindBusy
	}

	var apiErr *kongproto.APIError
	code := ""
	if errors.As(err, &apiErr) {
		code = strings.TrimSpace(apiErr.Code)
		// Both codes mean the workspace host runs a Kong without the
		// method. That is not a link problem, and callers may know a way
		// to do without the method.
		if code == kongproto.ErrCodeMethodNotFound || code == kongproto.ErrCodeUnsupportedByPeer {
			return ErrorKindUnsupported
		}
		if kongproto.IsTransportErrorCode(code) {
			return ErrorKindLinkDown
		}
	}

	// The reason is the sentence after the last ": ". Matching the whole
	// text would let a path such as "permissions/notes-exist.md" decide.
	msg := strings.ToLower(err.Error())
	reason := msg
	if idx := strings.LastIndex(msg, ": "); idx >= 0 {
		reason = msg[idx+2:]
	}
	if kind := classifyReason(reason); kind != ErrorKindOther {
		return kind
	}
	switch {
	case errors.Is(err, os.ErrPermission), code == kongproto.ErrCodeRefused:
		return ErrorKindPermission
	case errors.Is(err, os.ErrNotExist), code == kongproto.ErrCodeNotFound:
		return ErrorKindNotFound
	case errors.Is(err, os.ErrExist), code == kongproto.ErrCodeConflict:
		return ErrorKindExist
	}
	return ErrorKindOther
}

func classifyReason(reason string) ErrorKind {
	contains := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(reason, phrase) {
				return true
			}
		}
		return false
	}
	// On Windows "directory not empty" also satisfies os.ErrExist, so these
	// are checked before the generic existence codes.
	switch {
	case contains("directory not empty", "directory is not empty"):
		return ErrorKindNotEmpty
	case contains("is a directory"):
		return ErrorKindIsDirectory
	case contains("not a directory", "directory name is invalid"):
		return ErrorKindNotDirectory
	case contains("no such file", "file does not exist", "not found", "cannot find the path", "cannot find the file", "the system cannot find"):
		return ErrorKindNotFound
	case contains("file exists", "already exists"):
		return ErrorKindExist
	case contains("permission denied", "operation not permitted", "access is denied", "privilege is not held", "read-only"):
		return ErrorKindPermission
	case contains("payload exceeds"):
		return ErrorKindTooLarge
	case contains("no space left", "not enough space", "insufficient disk space", "disk full", "there is not enough room"):
		return ErrorKindNoSpace
	case contains("is offline", "link_lost", "timed out", "timeout", "deadline exceeded", "connection refused", "network is unreachable", "broken pipe"):
		return ErrorKindLinkDown
	case contains("invalid argument", "invalid workspace path", "escapes authorized root", "not supported", "not implemented"):
		return ErrorKindInvalid
	}
	return ErrorKindOther
}
