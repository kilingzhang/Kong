//go:build !ios && !android

package kongd

import "strings"

// ServerDomainHash is injected at build time:
//
//	go build -ldflags "-X kong/internal/kongd.ServerDomainHash=<sha256>" ./cmd/kong
//
// It hashes the source inputs of everything the server binary links (the
// packages under cmd/kong, go.mod and go.sum). A rebuilt bundle whose UI
// changed but whose server inputs did not keeps this value, so the running
// server can stay up instead of being restarted for a UI-only update.
//
// Builds that do not inject it (dev runs, in-app Creation Mode builds) leave
// it empty, which disables the comparison rather than restarting servers on a
// guess.
var ServerDomainHash string

// ServerDomainID returns the injected server domain hash, if any.
func ServerDomainID() string {
	return strings.TrimSpace(ServerDomainHash)
}
