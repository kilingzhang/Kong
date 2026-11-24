//go:build darwin && !ios

package resourcediag

import (
	"maps"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	procPIDListFDs     = 1
	procPIDFDVnodeInfo = 1
	procFDTypeVnode    = 1
	procFDReadOnly     = 1
)

// Layouts from sys/proc_info.h. Fields unrelated to marker identity are padding.
type markerProcFD struct {
	fd   int32
	kind uint32
}

type markerVnodeFDInfo struct {
	flags              uint32
	_                  [20]byte
	device             uint32
	_                  uint32
	inode              uint64
	_                  [56]byte
	createdSeconds     int64
	createdNanoseconds int64
	_                  [64]byte
}

var loadMarkerSymbols = sync.OnceValues(func() (markerSymbols, error) {
	var symbols markerSymbols
	err := loadDarwinFunctions(map[string]any{
		"proc_pidinfo":   &symbols.pidInfo,
		"proc_pidfdinfo": &symbols.fdInfo,
	})
	return symbols, err
})

type markerSymbols struct {
	pidInfo func(pid, flavor int32, arg uint64, buf *markerProcFD, size int32) int32
	fdInfo  func(pid, fd, flavor int32, buf *markerVnodeFDInfo, size int32) int32
}

func markerFileIdentity(file *os.File) (markerFileID, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return markerFileID{}, err
	}
	return markerFileID{
		Device: uint32(stat.Dev), Inode: stat.Ino,
		CreatedSeconds: stat.Btim.Sec, CreatedNanoseconds: stat.Btim.Nsec,
	}, nil
}

// Discover checks only descendants of verified shared provider roots. It
// recognizes the opened file itself, independent of command text and cwd.
func (m *SessionMarkers) Discover(table []Process, roots map[int]Event) map[int]MarkerOwnership {
	m.discoveryMu.Lock()
	defer m.discoveryMu.Unlock()
	m.mu.Lock()
	if m.closed || len(m.owners) == 0 {
		m.mu.Unlock()
		return nil
	}
	owners := maps.Clone(m.owners)
	m.mu.Unlock()

	byPID := make(map[int]Process, len(table))
	for _, process := range table {
		byPID[process.PID] = process
	}
	for pid, cached := range m.confirmed {
		if byPID[pid].Started != cached.started {
			delete(m.confirmed, pid)
		}
	}
	symbols, err := loadMarkerSymbols()
	if err != nil {
		return nil
	}
	var fixed [128]markerProcFD
	fds := fixed[:]
	var found map[int]MarkerOwnership
	for _, process := range table {
		group := markerProviderGroup(process, byPID, roots)
		if group == "" {
			continue
		}
		cached, ok := m.confirmed[process.PID]
		if !ok {
			ownership, file := readMarkerOwnership(symbols, process.PID, group, owners, &fds)
			if ownership.SessionID == "" && !ownership.Conflict {
				continue
			}
			// An exit and PID reuse between enumeration and fd inspection
			// must never attach the old process table row to the new child.
			current, err := unix.SysctlKinfoProc("kern.proc.pid", process.PID)
			if err != nil || processStart(*current) != process.Started {
				continue
			}
			cached = confirmedMarker{started: process.Started, ownership: ownership, file: file}
			m.confirmed[process.PID] = cached
		}
		if found == nil {
			found = make(map[int]MarkerOwnership)
		}
		found[process.PID] = cached.ownership
	}
	return found
}

func markerProviderGroup(process Process, byPID map[int]Process, roots map[int]Event) string {
	if _, registered := roots[process.PID]; registered {
		return ""
	}
	for depth := 0; depth < len(byPID); depth++ {
		parent, ok := byPID[process.PPID]
		if !ok || parent.Started > process.Started {
			return ""
		}
		if root, ok := roots[parent.PID]; ok {
			if root.SessionID == "" && (root.Group == "codex" || root.Group == "antigravity") {
				return root.Group
			}
			return ""
		}
		process = parent
	}
	return ""
}

func recoverMarkerOwnership(table []Process, candidates map[Identity]map[markerFileID]markerOwner) map[int]MarkerOwnership {
	symbols, err := loadMarkerSymbols()
	if err != nil {
		return nil
	}
	var fixed [128]markerProcFD
	fds := fixed[:]
	found := make(map[int]MarkerOwnership)
	for _, process := range table {
		identity := Identity{PID: process.PID, Started: process.Started}
		owners, ok := candidates[identity]
		if !ok {
			continue
		}
		ownership, file := readMarkerOwnership(symbols, process.PID, "", owners, &fds)
		if ownership.SessionID == "" && !ownership.Conflict {
			continue
		}
		current, err := ProcessIdentity(process.PID)
		if err == nil && current == identity {
			ownership.recoveredGroup = owners[file].group
			found[process.PID] = ownership
		}
	}
	return found
}

func readMarkerOwnership(symbols markerSymbols, pid int, group string, owners map[markerFileID]markerOwner, fds *[]markerProcFD) (MarkerOwnership, markerFileID) {
	const fdSize = int(unsafe.Sizeof(markerProcFD{}))
	var n int
	for {
		n = int(symbols.pidInfo(int32(pid), procPIDListFDs, 0, &(*fds)[0], int32(len(*fds)*fdSize)))
		if n <= 0 || n%fdSize != 0 {
			return MarkerOwnership{}, markerFileID{}
		}
		if n < len(*fds)*fdSize {
			break
		}
		if len(*fds) >= 65_536 {
			return MarkerOwnership{}, markerFileID{}
		}
		*fds = make([]markerProcFD, 2*len(*fds))
	}
	var ownership MarkerOwnership
	var matchedFile markerFileID
	for _, fd := range (*fds)[:n/fdSize] {
		if fd.kind != procFDTypeVnode {
			continue
		}
		var info markerVnodeFDInfo
		size := int32(unsafe.Sizeof(info))
		if symbols.fdInfo(int32(pid), fd.fd, procPIDFDVnodeInfo, &info, size) != size || info.flags&3 != procFDReadOnly {
			continue
		}
		file := markerFileID{
			Device: info.device, Inode: info.inode,
			CreatedSeconds: info.createdSeconds, CreatedNanoseconds: info.createdNanoseconds,
		}
		owner, ok := owners[file]
		if !ok {
			continue
		}
		if owner.sessionID == "" || (group != "" && owner.group != group) ||
			(ownership.SessionID != "" && owner != owners[matchedFile]) {
			return MarkerOwnership{Conflict: true}, markerFileID{}
		}
		ownership.SessionID = owner.sessionID
		matchedFile = file
	}
	return ownership, matchedFile
}
