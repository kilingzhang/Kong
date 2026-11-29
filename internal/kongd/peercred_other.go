//go:build !darwin && !linux && !windows && !ios && !android

package kongd

import (
	"fmt"
	"kong/internal/kongproto"
	"net"
	"os"
)

func identifyConn(conn net.Conn, transport string) kongproto.Principal {
	if _, ok := conn.(*net.UnixConn); ok {
		uid := os.Getuid()
		gid := os.Getgid()
		return kongproto.Principal{
			Kind:      "peer",
			Admission: kongproto.AdmissionPeerCredentials,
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
	return kongproto.Principal{
		Kind:       "anonymous",
		Admission:  kongproto.AdmissionAnonymous,
		Transport:  transport,
		Path:       transport,
		Display:    "anonymous",
		RemoteAddr: addr,
	}
}
