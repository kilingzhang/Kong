package kongrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// joinTimeout covers bringing up a link to a device first seen in a link or
// discovery: endpoint start, relay connect on a slow cellular network, and
// the QUIC handshake.
const joinTimeout = 25 * time.Second

// LinkResolver returns the link to a device for one request, and a release
// to call once the request is done.
type LinkResolver func(ctx context.Context, dev meshconn.Device) (meshconn.Link, func(), error)

// ClientLinkResolver resolves links on the app's client endpoint.
func ClientLinkResolver(ctx context.Context, dev meshconn.Device) (meshconn.Link, func(), error) {
	l, err := meshconn.ClientLink(ctx, dev)
	if err != nil {
		return nil, nil, err
	}
	return l, func() { meshconn.ReleaseClientLink(dev.Key) }, nil
}

// JoinDevices asks the device target names to add the caller to the user's
// devices (docs/specs/devices.md 2.3). The caller is the device key of the
// link the request travels on, so links decides who joins: the server's own
// endpoint for a computer, the client endpoint for a phone.
func JoinDevices(ctx context.Context, target kongproto.NodeCard, req kongproto.DevicesJoinRequest, links LinkResolver) (kongproto.DevicesJoinResult, error) {
	dev, ok := meshconn.DeviceFromCard(target)
	if !ok {
		return kongproto.DevicesJoinResult{}, kongproto.ErrInvalidJoinLink
	}
	body, err := json.Marshal(req)
	if err != nil {
		return kongproto.DevicesJoinResult{}, err
	}
	if links == nil {
		links = ClientLinkResolver
	}
	ctx, cancel := context.WithTimeout(ctx, joinTimeout)
	defer cancel()
	link, release, err := links(ctx, dev)
	if err != nil {
		return kongproto.DevicesJoinResult{}, err
	}
	defer release()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+kongproto.DevicesJoinPath, bytes.NewReader(body))
	if err != nil {
		return kongproto.DevicesJoinResult{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return link.OpenStream(ctx, kongproto.LaneInteractive)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return kongproto.DevicesJoinResult{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return kongproto.DevicesJoinResult{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return kongproto.DevicesJoinResult{}, decodeAPIError(resp.StatusCode, data)
	}
	var out kongproto.DevicesJoinResult
	if err := json.Unmarshal(data, &out); err != nil {
		return kongproto.DevicesJoinResult{}, err
	}
	return out, nil
}

// IsNotInDevices reports whether err is a device refusing the caller because
// it is not one of the user's devices.
func IsNotInDevices(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == kongproto.ErrCodeNotInDevices
}
