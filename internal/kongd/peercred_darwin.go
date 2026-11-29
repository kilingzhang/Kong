//go:build darwin && !ios && !android

package kongd

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
	"kong/internal/kongproto"
)

func identifyConn(conn net.Conn, transport string) kongproto.Principal {
	if uc, ok := conn.(*net.UnixConn); ok {
		raw, err := uc.SyscallConn()
		if err == nil {
			var uid, gid, pid int
			var gotCred, gotPID bool
			_ = raw.Control(func(fd uintptr) {
				if cred, cErr := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED); cErr == nil {
					uid = int(cred.Uid)
					if len(cred.Groups) > 0 {
						gid = int(cred.Groups[0])
					}
					gotCred = true
				}
				if p, pErr := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID); pErr == nil && p > 0 {
					pid = p
					gotPID = true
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
				if gotPID {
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
