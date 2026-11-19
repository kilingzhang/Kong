package kongd

import "time"

// HostCard describes a Kong host's identity, reachable endpoints, and pinned TLS SPKI fingerprint.
type HostCard struct {
	HostID         string   `json:"host_id,omitempty"`
	Label          string   `json:"label"`
	Endpoints      []string `json:"endpoints"`
	TLSFingerprint string   `json:"tls_fingerprint,omitempty"`
}

// PairingBundle is the compact JSON payload carried inside a kong://pair?b=... code.
type PairingBundle struct {
	Version   int      `json:"v"`
	HostID    string   `json:"hid,omitempty"`
	Label     string   `json:"lbl"`
	Endpoints []string `json:"eps"`
	TLSFP     string   `json:"fp,omitempty"`
	Token     string   `json:"tok"`
}

// PairingInfo describes an active short-lived pairing session (QR/deep-link bundle and 6-digit PIN).
type PairingInfo struct {
	Code      string        `json:"code"`
	PIN       string        `json:"pin"`
	Bundle    PairingBundle `json:"bundle"`
	ExpiresAt time.Time     `json:"expires_at"`
}

// PairExchangeResult is returned by POST /api/pair/exchange on successful pairing.
type PairExchangeResult struct {
	Token string   `json:"token"`
	Host  HostCard `json:"host"`
}

// HostsPairInput pairs with a remote Kong host using either a pairing code/bundle or an endpoint + 6-digit PIN.
type HostsPairInput struct {
	Code           string `json:"code,omitempty"`
	Endpoint       string `json:"endpoint,omitempty"`
	TLSFingerprint string `json:"tls_fingerprint,omitempty"`
	PIN            string `json:"pin,omitempty"`
	Label          string `json:"label,omitempty"`
}

// PairedClientSummary describes a paired client credential stored on the server.
type PairedClientSummary struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}
