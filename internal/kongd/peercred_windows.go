//go:build windows

package kongd

import (
	"fmt"
	"net"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sioAfUnixGetPeerPid is Winsock SIO_AF_UNIX_GETPEERPID (_WSAIOR(IOC_VENDOR, 256)).
const sioAfUnixGetPeerPid = 0x58000100

func identifyConn(conn net.Conn, transport string) Principal {
	if uc, ok := conn.(*net.UnixConn); ok {
		if raw, err := uc.SyscallConn(); err == nil {
			var pid int
			_ = raw.Control(func(fd uintptr) {
				// Windows afunix.sys populates outbuf and returns nil error while
				// leaving bytesReturned == 0, so accept (bytesReturned == 0 || expected).
				var peerPID uintptr
				var bytesReturned uint32
				err := windows.WSAIoctl(
					windows.Handle(fd),
					sioAfUnixGetPeerPid,
					nil,
					0,
					(*byte)(unsafe.Pointer(&peerPID)),
					uint32(unsafe.Sizeof(peerPID)),
					&bytesReturned,
					nil,
					0,
				)
				switch {
				case err == nil && (bytesReturned == 0 || bytesReturned == uint32(unsafe.Sizeof(peerPID))) && peerPID > 0:
					pid = int(peerPID)
				case err == nil && bytesReturned == 4 && uint32(peerPID) > 0:
					pid = int(uint32(peerPID))
				default:
					var peerPID32 uint32
					bytesReturned = 0
					if err32 := windows.WSAIoctl(
						windows.Handle(fd),
						sioAfUnixGetPeerPid,
						nil,
						0,
						(*byte)(unsafe.Pointer(&peerPID32)),
						uint32(unsafe.Sizeof(peerPID32)),
						&bytesReturned,
						nil,
						0,
					); err32 == nil && (bytesReturned == 0 || bytesReturned == 4) && peerPID32 > 0 {
						pid = int(peerPID32)
					}
				}
			})
			uid := os.Getuid()
			gid := os.Getgid()
			p := Principal{
				Kind:      "peer",
				Admission: AdmissionPeerCredentials,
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
