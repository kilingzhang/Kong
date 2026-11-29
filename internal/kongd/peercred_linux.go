//go:build linux && !ios && !android

package kongd

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
	"kong/internal/kongrpc"
)

func identifyConn(conn net.Conn, transport string) kongrpc.Principal {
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
				p := kongrpc.Principal{
					Kind:      "peer",
					Admission: kongrpc.AdmissionPeerCredentials,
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
	return kongrpc.Principal{
		Kind:       "anonymous",
		Admission:  kongrpc.AdmissionAnonymous,
		Transport:  transport,
		Path:       transport,
		Display:    "anonymous",
		RemoteAddr: addr,
	}
}
