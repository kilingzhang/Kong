package kongrpc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// A node client (ClientOptions.Node) talks to another device through the
// server it connects to: every request names the device as its node, host
// streams go out through the server's link to the device, and their media
// datagrams reach the client on its local link. An app on a computer reaches
// other computers this way, so every pair of devices keeps one link: the
// servers'.
type nodeClientState struct {
	nodeMu       sync.Mutex
	nodeFeatures []string
	nodeHello    *kongproto.Hello
	nodeLink     kongproto.MeshLinkStatus
	// localDG is the local link the client's media datagrams travel on.
	localDG meshconn.Link
}

// nodeRefreshTimeout bounds asking the server about the node again after the
// client's events were lost.
const nodeRefreshTimeout = 5 * time.Second

// Node is the device a node client talks to, or "".
func (c *Client) Node() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.opts.Node)
}

// joinNode learns what the node is and can do, and where the server's link to
// it stands. The server knows all of that while the device is there. If it does
// not, the device is asked, which also tells whether it can be reached.
func (c *Client) joinNode(ctx context.Context) error {
	if c.refreshNode(ctx) {
		return nil
	}
	var (
		hello          kongproto.Hello
		st             kongproto.ServerStatus
		helloErr, sErr error
		both           sync.WaitGroup
	)
	both.Go(func() { helloErr = c.CallNode(ctx, c.Node(), "server.hello", nil, &hello) })
	both.Go(func() { sErr = c.CallNode(ctx, c.Node(), "server.status", nil, &st) })
	both.Wait()
	if err := cmp.Or(helloErr, sErr); err != nil {
		return err
	}
	c.nodeMu.Lock()
	c.nodeHello, c.nodeFeatures = &hello, st.Features
	c.nodeMu.Unlock()
	return nil
}

// refreshNode asks the server what it knows of the node, and reports whether
// that includes what the node is and can do.
func (c *Client) refreshNode(ctx context.Context) bool {
	var st kongproto.MeshNodeStatus
	if _, err := c.call(ctx, callOptions{local: true}, "mesh.link.status", kongproto.MeshLinkStatusInput{NodeID: c.Node()}, func(raw json.RawMessage) error {
		return json.Unmarshal(raw, &st)
	}); err != nil {
		return false
	}
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	c.nodeLink = st.MeshLinkStatus
	if st.Hello == nil {
		return false
	}
	c.nodeHello, c.nodeFeatures = st.Hello, st.Features
	return true
}

// noteMeshLink takes a mesh_link_changed event that concerns the node.
func (c *Client) noteMeshLink(raw json.RawMessage) {
	var st kongproto.MeshLinkStatus
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	sameNode := st.NodeID != "" && strings.EqualFold(st.NodeID, c.Node())
	sameDevice := st.DeviceKey != "" && strings.EqualFold(st.DeviceKey, c.nodeLink.DeviceKey)
	if sameNode || sameDevice {
		c.nodeLink = st
	}
}

// afterEventsLost fetches again what the client follows by events.
func (c *Client) afterEventsLost() {
	if c.Node() == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), nodeRefreshTimeout)
		defer cancel()
		c.refreshNode(ctx)
	}()
}

func (c *Client) nodeSupportsFeature(name string) bool {
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	for _, f := range c.nodeFeatures {
		if f == name {
			return true
		}
	}
	return false
}

// nodePath reports the path of the server's link to the node.
func (c *Client) nodePath() (irohp2p.ConnInfo, bool) {
	c.nodeMu.Lock()
	st := c.nodeLink
	c.nodeMu.Unlock()
	if st.State != meshconn.LinkUp.String() || st.Path == "" {
		return irohp2p.ConnInfo{}, false
	}
	return irohp2p.ConnInfo{PathKind: st.Path, RTTMs: st.RTTMs}, true
}

// mediaDatagrams returns the datagram hub the client's media sessions use,
// opening the local datagram channel of a node client.
func (c *Client) mediaDatagrams(ctx context.Context) *meshconn.DatagramHub {
	if c.Node() == "" {
		return c.datagramHub()
	}
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	if c.localDG == nil {
		sock, err := kongproto.ParseUnixEndpoint(c.endpoint)
		if err != nil {
			return nil
		}
		c.localDG = meshconn.LocalLink(sock)
	}
	if err := meshconn.OpenLocalDatagrams(ctx, c.localDG, c.id); err != nil {
		return nil
	}
	return meshconn.LinkDatagrams(c.localDG)
}

// currentMediaDatagrams returns the datagram hub media sessions use now,
// without opening anything.
func (c *Client) currentMediaDatagrams() *meshconn.DatagramHub {
	if c.Node() == "" {
		return c.datagramHub()
	}
	c.nodeMu.Lock()
	defer c.nodeMu.Unlock()
	if c.localDG == nil {
		return nil
	}
	return meshconn.LinkDatagrams(c.localDG)
}

// closeNode closes the node client's local datagram channel.
func (c *Client) closeNode() {
	c.nodeMu.Lock()
	l := c.localDG
	c.localDG = nil
	c.nodeMu.Unlock()
	if l != nil {
		_ = l.Close()
	}
}

var errNodeClientNeedsLocal = errors.New("a node client connects to its own server")
