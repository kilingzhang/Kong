//go:build !ios && !android

package kongd

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// localDatagramOutQueue bounds the datagrams waiting to be written to one
// app; beyond it they are dropped, as on any path.
const localDatagramOutQueue = 1024

// datagramPorts holds the datagram channels of the apps on this computer,
// by client ID. Media from another device reaches an app through this
// server's link to that device and the app's channel.
type datagramPorts struct {
	mu    sync.Mutex
	ports map[string]*datagramPort
}

// datagramPort is one app's datagram channel.
type datagramPort struct {
	conn net.Conn
	out  chan []byte
	done chan struct{}

	mu sync.Mutex
	// routes sends each media session's datagrams from the app on the link
	// its host stream went out on.
	routes map[uint32]*meshconn.DatagramHub
}

func (s *Server) datagramPorts() *datagramPorts {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transports.datagramPorts == nil {
		s.transports.datagramPorts = &datagramPorts{ports: make(map[string]*datagramPort)}
	}
	return s.transports.datagramPorts
}

// handleLinkDatagrams opens an app's datagram channel. Only an app of this
// computer's user opens one: it carries that user's remote desktop media.
func (s *Server) handleLinkDatagrams(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if r.Method != http.MethodPost || !strings.EqualFold(r.Header.Get("Upgrade"), kongproto.LinkDatagramsProtocol) {
		http.Error(w, "datagram channel upgrade required", http.StatusBadRequest)
		return
	}
	if !sameUserManagement(p) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	clientID := strings.TrimSpace(r.Header.Get(kongproto.HeaderClient))
	if clientID == "" || len(clientID) > 128 {
		http.Error(w, "client required", http.StatusBadRequest)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "upgrade unsupported", http.StatusInternalServerError)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	port := &datagramPort{
		conn:   conn,
		out:    make(chan []byte, localDatagramOutQueue),
		done:   make(chan struct{}),
		routes: make(map[uint32]*meshconn.DatagramHub),
	}
	// The app asks for its first media stream as soon as it hears that the
	// channel is open. Without a channel here that stream would carry its
	// pictures itself for as long as it lasts, and they would pile up in it.
	defer s.datagramPorts().add(clientID, port)()
	if _, err := rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + kongproto.LinkDatagramsProtocol + "\r\n\r\n"); err != nil || rw.Flush() != nil {
		_ = conn.Close()
		return
	}
	go port.writeLoop()
	port.readLoop(rw.Reader)
}

// add makes port the channel of the app clientID, in place of an older one. The
// returned function takes it back.
func (ps *datagramPorts) add(clientID string, port *datagramPort) func() {
	ps.mu.Lock()
	old := ps.ports[clientID]
	ps.ports[clientID] = port
	ps.mu.Unlock()
	if old != nil {
		_ = old.conn.Close()
	}
	return func() {
		ps.mu.Lock()
		if ps.ports[clientID] == port {
			delete(ps.ports, clientID)
		}
		ps.mu.Unlock()
	}
}

func (p *datagramPort) writeLoop() {
	for {
		select {
		case <-p.done:
			return
		case b := <-p.out:
			if meshconn.WriteDatagramFrame(p.conn, b) != nil {
				_ = p.conn.Close()
				return
			}
		}
	}
}

// readLoop passes each datagram from the app on to the link of its media
// session, until the channel ends.
func (p *datagramPort) readLoop(br *bufio.Reader) {
	defer func() {
		close(p.done)
		_ = p.conn.Close()
	}()
	for {
		b, err := meshconn.ReadDatagramFrame(br)
		if err != nil {
			return
		}
		if len(b) <= kongproto.IrohDgramHeaderSize || b[0] != kongproto.IrohDgramMagic {
			continue
		}
		tag := binary.BigEndian.Uint32(b[2:6])
		p.mu.Lock()
		hub := p.routes[tag]
		p.mu.Unlock()
		if hub != nil {
			_ = hub.Send(tag, b[1], b[kongproto.IrohDgramHeaderSize:])
		}
	}
}

// send queues one datagram for the app, dropping it when the app is behind.
func (p *datagramPort) send(tag uint32, kind byte, payload []byte) {
	b := make([]byte, kongproto.IrohDgramHeaderSize+len(payload))
	b[0] = kongproto.IrohDgramMagic
	b[1] = kind
	binary.BigEndian.PutUint32(b[2:6], tag)
	copy(b[kongproto.IrohDgramHeaderSize:], payload)
	select {
	case p.out <- b:
	default:
	}
}

// bridge passes the datagrams of the media session tag between the app's
// channel and hub, the datagrams of the link the session's host stream goes
// out on. The returned function ends it.
func (p *datagramPort) bridge(tag uint32, hub *meshconn.DatagramHub) func() {
	unregister := hub.Register(tag, func(kind byte, payload []byte) {
		p.send(tag, kind, payload)
	})
	p.mu.Lock()
	p.routes[tag] = hub
	p.mu.Unlock()
	return func() {
		unregister()
		p.mu.Lock()
		if p.routes[tag] == hub {
			delete(p.routes, tag)
		}
		p.mu.Unlock()
	}
}

// hostStreamMedia readies the media of a host stream an app opens to
// another device through this server: with the app's datagram channel and
// a link of the kind that carries datagrams, the session's datagrams are
// bridged between them. The link may just be being made anew, as it is when a
// viewer comes back after a break: the request waits for it, and the device
// has the last word on datagrams. Otherwise the request no longer asks for
// them, and the device sends its media on the stream itself. hub carries the
// datagrams of the link to the device, and is nil for a link without any. It
// returns the query to send on and the function that ends the bridge.
func (s *Server) hostStreamMedia(r *http.Request, hub *meshconn.DatagramHub) (rawQuery string, end func()) {
	q := r.URL.Query()
	end = func() {}
	if !strings.EqualFold(q.Get("media"), "iroh_rtp") {
		return r.URL.RawQuery, end
	}
	tag, err := strconv.ParseUint(q.Get("tag"), 16, 32)
	clientID := strings.TrimSpace(r.Header.Get(kongproto.HeaderClient))
	ports := s.datagramPorts()
	ports.mu.Lock()
	port := ports.ports[clientID]
	ports.mu.Unlock()
	if err != nil || tag == 0 || clientID == "" || port == nil || hub == nil {
		return withoutDatagrams(q), end
	}
	return r.URL.RawQuery, port.bridge(uint32(tag), hub)
}

func withoutDatagrams(q url.Values) string {
	q.Del("media")
	q.Del("tag")
	return q.Encode()
}

// meshLinkStatus is this server's link to the device nodeID names.
func (s *Server) meshLinkStatus(nodeID string) (kongproto.MeshLinkStatus, bool) {
	hub := s.transports.peerHub
	if hub == nil {
		return kongproto.MeshLinkStatus{}, false
	}
	peer := hub.resolveDirectPeer(nodeID)
	if peer == nil {
		return kongproto.MeshLinkStatus{}, false
	}
	peer.mu.RLock()
	key, hostID, link := peer.linkKey, peer.hostID, peer.link
	peer.mu.RUnlock()
	if hostID == "" {
		hostID = strings.TrimSpace(nodeID)
	}
	out := kongproto.MeshLinkStatus{NodeID: hostID, DeviceKey: key, State: meshconn.LinkDown.String()}
	if key != "" {
		if st, ok := s.transports.links.Status(key); ok {
			out.State, out.Path, out.RTTMs, out.LossPermille = st.State.String(), st.Path, st.RTTMs, st.LossPermille
		}
		return out, true
	}
	if link != nil {
		out.State = link.State().String()
		if link.State() == meshconn.LinkUp {
			out.Path = link.Kind()
		}
	}
	return out, true
}

// meshNodeStatus is this server's link to the device nodeID names, and how the
// device introduced itself on it.
func (s *Server) meshNodeStatus(nodeID string) (kongproto.MeshNodeStatus, bool) {
	link, ok := s.meshLinkStatus(nodeID)
	if !ok {
		return kongproto.MeshNodeStatus{}, false
	}
	out := kongproto.MeshNodeStatus{MeshLinkStatus: link}
	if peer := s.transports.peerHub.resolveDirectPeer(nodeID); peer != nil {
		peer.mu.RLock()
		client, online := peer.client, peer.online
		peer.mu.RUnlock()
		if online && client != nil {
			if hello, features, known := client.Introduction(); known {
				out.Hello, out.Features = &hello, features
			}
		}
	}
	return out, true
}

// hostIDForLinkKey is the host ID of the peer whose device key is key.
func (s *Server) hostIDForLinkKey(key string) string {
	hub := s.transports.peerHub
	if hub == nil {
		return ""
	}
	hub.mu.RLock()
	defer hub.mu.RUnlock()
	for _, p := range hub.peers {
		p.mu.RLock()
		k, hid := p.linkKey, p.hostID
		p.mu.RUnlock()
		if hid != "" && strings.EqualFold(k, key) {
			return hid
		}
	}
	return ""
}

// broadcastMeshLink tells this server's apps where its link to a device
// stands after a link event. It reads only the event: the link service may
// hold its own lock while links close.
func (s *Server) broadcastMeshLink(ev meshconn.LinkEvent) {
	st := kongproto.MeshLinkStatus{DeviceKey: ev.Peer, State: ev.State.String()}
	if ev.State == meshconn.LinkUp {
		st.Path, st.RTTMs, st.LossPermille = ev.Path, ev.RTTMs, ev.LossPermille
	}
	st.NodeID = s.hostIDForLinkKey(ev.Peer)
	s.mu.Lock()
	s.broadcastAllLocked(kongproto.EventMeshLinkChanged, st)
	s.mu.Unlock()
}

// meshLinkEventKey keeps one pending mesh_link_changed per device.
func meshLinkEventKey(raw json.RawMessage) string {
	var st struct {
		DeviceKey string `json:"device_key"`
	}
	_ = json.Unmarshal(raw, &st)
	return st.DeviceKey
}
