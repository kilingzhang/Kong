//go:build darwin && !ios

package resourcediag

import (
	"bytes"
	"encoding/binary"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

var loadProcPIDPath = sync.OnceValues(func() (func(int32, *byte, uint32) int32, error) {
	var fn func(int32, *byte, uint32) int32
	err := loadDarwinFunctions(map[string]any{
		"proc_pidpath": &fn,
	})
	return fn, err
})

func darwinPIDPath(pid int) string {
	fn, err := loadProcPIDPath()
	if err != nil || fn == nil || pid <= 0 {
		return ""
	}
	var buf [4096]byte
	n := fn(int32(pid), &buf[0], uint32(len(buf)))
	if n <= 0 {
		return ""
	}
	if int(n) > len(buf) {
		n = int32(len(buf))
	}
	return string(bytes.TrimRight(buf[:n], "\x00"))
}

func snapshotProcessTable(includeCommand bool) ([]ProcEntry, error) {
	table, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	entries := make([]ProcEntry, 0, len(table))
	for i := range table {
		item := &table[i]
		pid := int(item.Proc.P_pid)
		if pid <= 0 {
			continue
		}
		comm := darwinPIDPath(pid)
		if comm == "" {
			comm = unix.ByteSliceToString(item.Proc.P_comm[:])
		}
		entry := ProcEntry{
			PID:     pid,
			PPID:    int(item.Eproc.Ppid),
			PGID:    int(item.Eproc.Pgid),
			Started: processStart(*item),
			Comm:    comm,
		}
		if includeCommand {
			if cmdLine, ok := readDarwinProcArgs(pid); ok && cmdLine != "" {
				if comm != "" && !strings.Contains(cmdLine, comm) {
					entry.Command = comm + " " + cmdLine
				} else {
					entry.Command = cmdLine
				}
			} else {
				entry.Command = comm
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func processCommandLine(pid int) (string, bool) {
	pidPath := darwinPIDPath(pid)
	cmdLine, ok := readDarwinProcArgs(pid)
	if ok && cmdLine != "" {
		if pidPath != "" && !strings.Contains(cmdLine, pidPath) {
			return pidPath + " " + cmdLine, true
		}
		return cmdLine, true
	}
	if pidPath != "" {
		return pidPath, true
	}
	row, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || row == nil || int(row.Proc.P_pid) != pid {
		return "", false
	}
	comm := unix.ByteSliceToString(row.Proc.P_comm[:])
	return comm, comm != ""
}

// readDarwinProcArgs parses XNU's `kern.procargs2` buffer:
// int32(argc) + exec_path\x00 + NUL padding + argv[0]\x00...argv[argc-1]\x00.
func readDarwinProcArgs(pid int) (string, bool) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) <= 4 {
		return "", false
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	if argc <= 0 || argc > 4096 {
		return "", false
	}
	buf := raw[4:]
	execEnd := bytes.IndexByte(buf, 0)
	if execEnd < 0 {
		return "", false
	}
	execPath := string(buf[:execEnd])
	i := execEnd
	for i < len(buf) && buf[i] == 0 {
		i++
	}
	args := make([]string, 0, min(argc, 64))
	for len(args) < argc && i < len(buf) {
		end := bytes.IndexByte(buf[i:], 0)
		if end < 0 {
			args = append(args, string(buf[i:]))
			break
		}
		args = append(args, string(buf[i:i+end]))
		i += end + 1
	}
	if len(args) == 0 {
		return execPath, execPath != ""
	}
	return strings.Join(args, " "), true
}

// processHasEnvEntry parses XNU's `kern.procargs2` environment vector following argv[argc-1].
func processHasEnvEntry(pid int, needle string) bool {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) <= 4 {
		return false
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	if argc < 0 || argc > 4096 {
		return false
	}
	buf := raw[4:]
	execEnd := bytes.IndexByte(buf, 0)
	if execEnd < 0 {
		return false
	}
	i := execEnd
	for i < len(buf) && buf[i] == 0 {
		i++
	}
	for skipped := 0; skipped < argc && i < len(buf); skipped++ {
		end := bytes.IndexByte(buf[i:], 0)
		if end < 0 {
			return false
		}
		i += end + 1
	}
	want := []byte(needle)
	for i < len(buf) {
		for i < len(buf) && buf[i] == 0 {
			i++
		}
		if i >= len(buf) {
			break
		}
		end := bytes.IndexByte(buf[i:], 0)
		var entry []byte
		if end < 0 {
			entry = buf[i:]
			i = len(buf)
		} else {
			entry = buf[i : i+end]
			i += end + 1
		}
		if bytes.Equal(entry, want) {
			return true
		}
	}
	return false
}
