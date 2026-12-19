package kongrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

// JoinDevices presents a link's secret to the device that made it, which
// adds the caller to the user's devices (docs/specs/devices.md 2.3). The
// caller is the device key of the link the request travels on, so links
// decides who joins: the server's own endpoint for a computer, the client
// endpoint for a phone.
func JoinDevices(ctx context.Context, target kongproto.NodeCard, req kongproto.DevicesJoinRequest, links LinkResolver) (kongproto.DevicesJoinResult, error) {
	dev, ok := meshconn.DeviceFromCard(target)
	if !ok {
		return kongproto.DevicesJoinResult{}, kongproto.ErrInvalidJoinLink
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
	var out kongproto.DevicesJoinResult
	err = postOverLink(ctx, link, kongproto.DevicesJoinPath, req, &out)
	return out, err
}

// askStepTimeout bounds one step of an ask; the wait step is answered
// within askWaitWindow by the other device.
const (
	askStepTimeout = 40 * time.Second
	// askNearbyGrace is how long an ask retries while the link still goes
	// through a relay: on the same network it turns direct within seconds.
	askNearbyGrace = 10 * time.Second
)

// AskDevice asks a nearby device to add this one and waits for its person
// to answer (docs/specs/devices.md 2.3). selfKey is the key of the link the
// ask travels on. onNumber is called once with the number both devices show
// and the other device's first answer, before the wait. The reply is the final one: AskAdded with the other
// device's list and cards, or AskDeclined, AskExpired, or AskCanceled. When
// ctx ends first, the ask is cancelled on the other device.
func AskDevice(ctx context.Context, target kongproto.NodeCard, selfKey string, req kongproto.DevicesAskRequest, links LinkResolver, onNumber func(number string, first kongproto.DevicesAskReply)) (kongproto.DevicesAskReply, error) {
	dev, ok := meshconn.DeviceFromCard(target)
	if !ok {
		return kongproto.DevicesAskReply{}, errors.New("that device can't be reached")
	}
	if links == nil {
		links = ClientLinkResolver
	}
	link, release, err := links(ctx, dev)
	if err != nil {
		return kongproto.DevicesAskReply{}, err
	}
	defer release()
	step := func(r kongproto.DevicesAskRequest) (kongproto.DevicesAskReply, error) {
		stepCtx, cancel := context.WithTimeout(ctx, askStepTimeout)
		defer cancel()
		var out kongproto.DevicesAskReply
		err := postOverLink(stepCtx, link, kongproto.DevicesAskPath, r, &out)
		return out, err
	}

	nonce, err := kongproto.NewAskNonce()
	if err != nil {
		return kongproto.DevicesAskReply{}, err
	}
	req.Step = kongproto.AskStepAsk
	req.Commit = kongproto.AskCommit(nonce)
	req.Nonce = ""
	var first kongproto.DevicesAskReply
	nearbyUntil := time.Now().Add(askNearbyGrace)
	for {
		first, err = step(req)
		if err == nil || !isAPIError(err, kongproto.ErrCodeNotNearby) || time.Now().After(nearbyUntil) {
			break
		}
		select {
		case <-ctx.Done():
			return kongproto.DevicesAskReply{}, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		return kongproto.DevicesAskReply{}, err
	}
	if first.State != kongproto.AskWaiting {
		// Already one of its devices: nothing to ask.
		return first, nil
	}
	if !kongproto.ValidAskNonce(first.Nonce) || first.ID == "" {
		return kongproto.DevicesAskReply{}, errors.New("the other device sent a broken answer")
	}
	cancelRemote := func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var out kongproto.DevicesAskReply
		_ = postOverLink(cctx, link, kongproto.DevicesAskPath, kongproto.DevicesAskRequest{Step: kongproto.AskStepCancel, ID: first.ID}, &out)
	}
	if _, err := step(kongproto.DevicesAskRequest{Step: kongproto.AskStepReveal, ID: first.ID, Nonce: nonce}); err != nil {
		if ctx.Err() != nil {
			cancelRemote()
		}
		return kongproto.DevicesAskReply{}, err
	}
	if onNumber != nil {
		onNumber(kongproto.AskNumber(selfKey, dev.Key, nonce, first.Nonce), first)
	}
	// The other device closes the question at AskTTL; past that, an
	// unreachable device has not answered.
	deadline := time.Now().Add(kongproto.AskTTL + askNearbyGrace)
	for {
		out, err := step(kongproto.DevicesAskRequest{Step: kongproto.AskStepWait, ID: first.ID})
		if ctx.Err() != nil {
			cancelRemote()
			return kongproto.DevicesAskReply{}, ctx.Err()
		}
		if (err != nil || out.State == kongproto.AskWaiting) && time.Now().After(deadline) {
			return kongproto.DevicesAskReply{ID: first.ID, Name: first.Name, State: kongproto.AskExpired}, nil
		}
		if err != nil {
			// The link may come back; the ask stays open on the other
			// device until it expires.
			select {
			case <-ctx.Done():
				cancelRemote()
				return kongproto.DevicesAskReply{}, ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		if out.State != kongproto.AskWaiting {
			if out.Name == "" {
				out.Name = first.Name
			}
			return out, nil
		}
	}
}

func isAPIError(err error, code string) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == code
}

// postOverLink posts body as JSON to path on the device at the other end of
// link and decodes the answer into out.
func postOverLink(ctx context.Context, link meshconn.Link, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+path, bytes.NewReader(data))
	if err != nil {
		return err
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
		return err
	}
	defer resp.Body.Close()
	respData, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return decodeAPIError(resp.StatusCode, respData)
	}
	return json.Unmarshal(respData, out)
}

// IsNotInDevices reports whether err is a device refusing the caller because
// it is not one of the user's devices.
func IsNotInDevices(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == kongproto.ErrCodeNotInDevices
}
