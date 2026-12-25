package kongrpc

import (
	"slices"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// peerHello returns the hello of the device a request to node goes to: the
// server's ("" node) from its link, else from the events welcome; a node
// client's node from joining it. Other nodes are not known here; the server
// that forwards to them knows.
func (c *Client) peerHello(node string) (kongproto.Hello, bool) {
	switch {
	case node == "":
		if l := c.currentLink(); l != nil {
			if h, ok := meshconn.HelloOf(l); ok {
				return h, true
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.hello != nil {
			return *c.hello, true
		}
	case strings.EqualFold(node, c.Node()):
		c.nodeMu.Lock()
		defer c.nodeMu.Unlock()
		if c.nodeHello != nil {
			return *c.nodeHello, true
		}
	}
	return kongproto.Hello{}, false
}

// Introduction returns how the server introduced itself in its latest welcome:
// its hello and what it can do. It reports false while the client is not
// connected.
func (c *Client) Introduction() (hello kongproto.Hello, features []string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected || c.hello == nil {
		return kongproto.Hello{}, nil, false
	}
	return *c.hello, slices.Clone(c.features), true
}

// peerServes reports whether the device a request to node goes to serves
// method. A device whose hello is not known yet is asked anyway.
func (c *Client) peerServes(node, method string) bool {
	h, ok := c.peerHello(node)
	return !ok || h.Serves(method)
}
