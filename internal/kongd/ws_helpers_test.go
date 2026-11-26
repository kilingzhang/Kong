package kongd

import (
	"context"
	"net"
	"net/http"
)

func upgradeWebSocket(w http.ResponseWriter, r *http.Request, allowedSubprotocols []string, principal Principal) (*WSConn, error) {
	return upgradeWebSocketWithOptions(w, r, wsUpgradeOptions{
		AllowedSubprotocols: allowedSubprotocols,
		Principal:           principal,
	})
}

func dialWebSocket(ctx context.Context, dialFn func(ctx context.Context) (net.Conn, error), reqPath string, subprotocol string) (*WSConn, error) {
	return dialWebSocketWithOptions(ctx, dialFn, reqPath, wsDialOptions{Subprotocol: subprotocol})
}
