package irohp2p

// RelayURLs are the URLs of the relays the endpoint holds, its home relay
// first.
func (i EndpointInfo) RelayURLs() []string {
	out := make([]string, 0, len(i.Relays))
	for _, r := range i.Relays {
		out = append(out, r.URL)
	}
	return out
}

// RelayConnected reports whether the endpoint is connected to any relay it
// holds.
func (i EndpointInfo) RelayConnected() bool {
	for _, r := range i.Relays {
		if r.Connected {
			return true
		}
	}
	return false
}
