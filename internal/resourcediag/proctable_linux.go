//go:build linux && !android

package resourcediag

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func snapshotProcessTable(includeCommand bool) ([]ProcEntry, error) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	entries := make([]ProcEntry, 0, len(dirs))
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		pid, pErr := strconv.Atoi(d.Name())
		if pErr != nil || pid <= 0 {
			continue
		}
		ppid, pgid, startTicks, comm, ok := readLinuxProcStat(pid)
		if !ok {
			continue
		}
		if exe, lErr := os.Readlink(filepath.Join("/proc", d.Name(), "exe")); lErr == nil && exe != "" {
			comm = exe
		}
		entry := ProcEntry{
			PID:     pid,
			PPID:    ppid,
			PGID:    pgid,
			Started: startTicks,
			Ended:   linuxProcEnded(pid),
			Comm:    comm,
		}
		if includeCommand {
			if cmdLine, cOK := readLinuxCmdline(pid); cOK && cmdLine != "" {
				entry.Command = cmdLine
			} else {
				entry.Command = comm
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func processCommandLine(pid int) (string, bool) {
	if cmdLine, ok := readLinuxCmdline(pid); ok && cmdLine != "" {
		return cmdLine, true
	}
	if exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe")); err == nil && exe != "" {
		return exe, true
	}
	_, _, _, comm, ok := readLinuxProcStat(pid)
	return comm, ok && comm != ""
}

func visitProcessEnv(pid int, visit func(entry []byte) bool) {
	if data, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ")); err == nil {
		visitEnvBlock(data, visit)
	}
}

func processFolder(pid int) string {
	dir, _ := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
	return dir
}

func readLinuxCmdline(pid int) (string, bool) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil || len(raw) == 0 {
		return "", false
	}
	raw = bytes.TrimRight(raw, "\x00")
	parts := bytes.Split(raw, []byte{0})
	strs := make([]string, 0, len(parts))
	for _, p := range parts {
		strs = append(strs, string(p))
	}
	out := strings.TrimSpace(strings.Join(strs, " "))
	return out, out != ""
}

func linuxProcEnded(pid int) bool {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	i := bytes.LastIndexByte(raw, ')')
	return err == nil && i >= 0 && bytes.HasPrefix(raw[i+1:], []byte(" Z"))
}

func readLinuxProcStat(pid int) (ppid, pgid int, startTicks int64, comm string, ok bool) {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, 0, 0, "", false
	}
	s := string(raw)
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx < 0 || closeIdx <= openIdx || closeIdx+2 >= len(s) {
		return 0, 0, 0, "", false
	}
	comm = s[openIdx+1 : closeIdx]
	fields := strings.Fields(s[closeIdx+2:])
	// fields[0]=state, fields[1]=ppid, fields[2]=pgrp, ..., fields[19]=starttime
	if len(fields) < 20 {
		return 0, 0, 0, "", false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	pgid, err2 := strconv.Atoi(fields[2])
	startTicks, err3 := strconv.ParseInt(fields[19], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, "", false
	}
	return ppid, pgid, startTicks, comm, true
}
