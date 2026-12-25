package kongrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/portfwd"
)

// OpenToolServer opens a stream to a tool server of a project: from one Kong to
// the computer with the project (kongproto.ProjectServerPath), or from an
// agent's Kong command to its own computer (kongproto.SessionServerPath). open
// is the first line. Each line after the answer is a message of the protocol.
// The client must stay open while the stream is used.
func (c *Client) OpenToolServer(ctx context.Context, path string, open any) (net.Conn, error) {
	if c == nil {
		return nil, ErrNotConnected
	}
	conn, err := c.dialUpgrade(ctx, "", path, nil)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	fail := func(err error) (net.Conn, error) {
		_ = conn.Close()
		return nil, err
	}
	line, err := json.Marshal(open)
	if err != nil {
		return fail(err)
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return fail(err)
	}
	lines := bufio.NewReader(conn)
	if line, err = lines.ReadBytes('\n'); err != nil {
		return fail(err)
	}
	var opened kongproto.ProjectServerOpened
	if err := json.Unmarshal(line, &opened); err != nil {
		return fail(err)
	}
	if opened.Error != nil {
		return fail(opened.Error)
	}
	return portfwd.NewBufferedConn(conn, lines), nil
}
