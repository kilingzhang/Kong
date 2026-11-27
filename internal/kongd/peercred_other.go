//go:build !darwin && !linux && !windows && !ios && !android

package kongd

import (
	"fmt"
	"net"
	"os"
)

func identifyConn(conn net.Conn, transport string) Principal {
	if _, ok := conn.(*net.UnixConn); ok {
		uid := os.Getuid()
		gid := os.Getgid()
		return Principal{
			Kind:      "peer",
			Admission: AdmissionPeerCredentials,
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
	return Principal{
		Kind:       "anonymous",
		Admission:  AdmissionAnonymous,
		Transport:  transport,
		Path:       transport,
		Display:    "anonymous",
		RemoteAddr: addr,
	}
}
