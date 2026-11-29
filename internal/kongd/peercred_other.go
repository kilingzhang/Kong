//go:build !darwin && !linux && !ios && !android

package kongd

import (
	"fmt"
	"kong/internal/kongrpc"
	"net"
	"os"
)

func identifyConn(conn net.Conn, transport string) kongrpc.Principal {
	if _, ok := conn.(*net.UnixConn); ok {
		uid := os.Getuid()
		gid := os.Getgid()
		return kongrpc.Principal{
			Kind:      "peer",
			Admission: kongrpc.AdmissionPeerCredentials,
			Transport: "unix",
			Path:      "unix",
			Display:   fmt.Sprintf("uid %d", uid),
			UID:       &uid,
			GID:       &gid,
		}
	}
	addr := ""
	if conn.RemoteAddr() != nil {
		addr = conn.RemoteAddr().String()
	}
	return kongrpc.Principal{
		Kind:       "anonymous",
		Admission:  kongrpc.AdmissionAnonymous,
		Transport:  transport,
		Path:       transport,
		Display:    "anonymous",
		RemoteAddr: addr,
	}
}
