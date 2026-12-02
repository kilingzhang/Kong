// Active spec: docs/specs/remote-desktop-and-permissions.md

// Package portfwd provides L0 foundation primitives for raw TCP port forwarding
// over hijacked HTTP/1.1 Upgrade streams (kong.portfwd.v1), target address
// policy validation, half-close duplex stream piping, and on-demand loopback listeners.
package portfwd
