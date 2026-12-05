// Package appleshare implements the client half of Apple's Screen Sharing
// protocol, an RFB 3.889 session with Apple authentication, an AES-128-CBC
// record layer, and Apple display configuration messages.
//
// The package is transport-level: it owns the TCP session, security
// handshake, encrypted framing, framebuffer decoding, and input encoding. It
// does not depend on Kong UI or RPC types, so both interactive clients and
// headless probes can drive it.
package appleshare
