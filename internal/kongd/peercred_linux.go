//go:build linux && !ios && !android

package kongd

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
	"kong/internal/kongproto"
)

func identifyConn(conn net.Conn, transport string) kongproto.Principal {
	if uc, ok := conn.(*net.UnixConn); ok {
		if raw, err := uc.SyscallConn(); err == nil {
			var uid, gid, pid int
			var gotCred bool
			_ = raw.Control(func(fd uintptr) {
				if cred, cErr := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED); cErr == nil && cred != nil {
					uid = int(cred.Uid)
					gid = int(cred.Gid)
					pid = int(cred.Pid)
					gotCred = true
				}
			})
			if gotCred {
				p := kongproto.Principal{
					Kind:      "peer",
					Admission: kongproto.AdmissionPeerCredentials,
					Transport: "unix",
					Path:      "unix",
					Display:   fmt.Sprintf("uid %d", uid),
					UID:       &uid,
					GID:       &gid,
				}
				if pid > 0 {
					p.PID = &pid
				}
				return p
			}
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
