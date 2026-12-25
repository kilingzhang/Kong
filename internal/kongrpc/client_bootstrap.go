package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"kong/internal/kongproto"
)

// A client with ClientOptions.Bootstrap has the server's state: it gets the
// whole of it when its events stream opens without the events before it, and
// every change after that as an event. The request travels with the open and
// the reply right behind the welcome, so having the state costs no round trip
// of its own, and nothing the server says later can overtake it.

// dataTicketLife is how long the tickets that came with the state are used,
// a little less than the server honours them.
const dataTicketLife = 12 * time.Second

// bootstrapInput is the request for the state, as of now.
func (c *Client) bootstrapInput() BootstrapInput {
	in := c.opts.Bootstrap()
	if !in.PeerOnly && !strings.HasPrefix(c.endpoint, "unix://") && c.opts.CustomDial == nil {
		in.WantDataTickets = true
	}
	return in
}

// readBootstrap reads the state that comes next on the stream.
func (r *eventsReader) readBootstrap() (BootstrapOutput, error) {
	var out BootstrapOutput
	frame := struct {
		Type  string           `json:"type"`
		Reply *BootstrapOutput `json:"reply"`
	}{Reply: &out}
	if err := r.dec.Decode(&frame); err != nil {
		return out, r.failure(err)
	}
	if frame.Type != kongproto.EventsFrameBootstrap || frame.Reply == nil {
		return out, errors.New("events stream: the state did not follow the welcome")
	}
	// The decoder keeps a buffer as large as the largest value it has read,
	// and no event comes near the size of the state.
	r.dec = json.NewDecoder(io.MultiReader(r.dec.Buffered(), r.frames))
	return out, nil
}

// askBootstrap asks for the state in a request of its own: after the stream
// lost events while it was up, and when the server is of version 0.2.69-beta.6
// or older, which does not send it with the welcome.
func (c *Client) askBootstrap(ctx context.Context) (BootstrapOutput, error) {
	var out BootstrapOutput
	if err := c.Call(ctx, "server.bootstrap", c.bootstrapInput(), &out); err != nil {
		return out, fmt.Errorf("server state: %w", err)
	}
	return out, nil
}

// takeBootstrap notes what the client itself needs of the state and hands it
// to the client's owner.
func (c *Client) takeBootstrap(out BootstrapOutput) {
	expires := time.Now().Add(dataTicketLife)
	c.mu.Lock()
	c.status = out.ServerStatus
	if out.State.Revision >= c.state.Revision {
		c.state = out.State
	}
	for id, token := range out.DataTickets {
		c.dataTickets[id] = cachedDataTicket{token: token, expiresAt: expires}
	}
	c.mu.Unlock()
	if c.opts.OnBootstrap != nil {
		c.opts.OnBootstrap(c, out)
	}
}
