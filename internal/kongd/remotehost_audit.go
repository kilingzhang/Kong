//go:build !ios && !android

package kongd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	remoteHostAuditFileName  = "remotehost-audit.jsonl"
	remoteHostAuditMaxBytes  = 10 << 20
	remoteHostAuditMaxFiles  = 3
	remoteHostDefaultKeepDay = 14
)

// remoteHostAuditLog appends bounded, secret-free audit records.
type remoteHostAuditLog struct {
	mu      sync.Mutex // guards the files
	path    string
	keepDay int
	now     func() time.Time
	lastGC  time.Time
	// queue holds the lines that writeOut has not written yet.
	queueMu sync.Mutex
	queue   [][]byte
}

func newRemoteHostAuditLog(stateDir string, now func() time.Time) *remoteHostAuditLog {
	if now == nil {
		now = time.Now
	}
	return &remoteHostAuditLog{
		path:    filepath.Join(stateDir, remoteHostAuditFileName),
		keepDay: remoteHostDefaultKeepDay,
		now:     now,
	}
}

func (a *remoteHostAuditLog) setRetentionDays(days int) {
	if days <= 0 {
		days = remoteHostDefaultKeepDay
	}
	a.mu.Lock()
	a.keepDay = days
	a.mu.Unlock()
}

// Write notes rec. The file is written on the side: no picture and no click
// waits for a busy disk.
func (a *remoteHostAuditLog) Write(rec kongproto.RemoteHostAuditRecord) {
	if a == nil {
		return
	}
	rec.TS = a.now().Format(time.RFC3339)
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	a.queueMu.Lock()
	a.queue = append(a.queue, append(raw, '\n'))
	first := len(a.queue) == 1
	a.queueMu.Unlock()
	if first {
		go a.writeOut()
	}
}

// writeOut appends what waits in the queue to the file, rotating and pruning as
// needed.
func (a *remoteHostAuditLog) writeOut() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queueMu.Lock()
	raw := bytes.Join(a.queue, nil)
	a.queue = nil
	a.queueMu.Unlock()
	if len(raw) == 0 {
		return
	}
	if st, statErr := os.Stat(a.path); statErr == nil && st.Size()+int64(len(raw)) > remoteHostAuditMaxBytes {
		a.rotateLocked()
	}
	f, openErr := os.OpenFile(a.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if openErr != nil {
		return
	}
	_, _ = f.Write(raw)
	_ = f.Close()

	if a.now().Sub(a.lastGC) > time.Hour {
		a.lastGC = a.now()
		a.pruneLocked()
	}
}

func (a *remoteHostAuditLog) rotateLocked() {
	_ = os.Remove(a.rotatedPath(remoteHostAuditMaxFiles))
	for i := remoteHostAuditMaxFiles - 1; i >= 1; i-- {
		if _, err := os.Stat(a.rotatedPath(i)); err == nil {
			_ = os.Rename(a.rotatedPath(i), a.rotatedPath(i+1))
		}
	}
	_ = os.Rename(a.path, a.rotatedPath(1))
}

func (a *remoteHostAuditLog) rotatedPath(i int) string {
	return a.path + "." + itoaSmall(i)
}

func itoaSmall(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [4]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func (a *remoteHostAuditLog) pruneLocked() {
	cutoff := a.now().Add(-time.Duration(a.keepDay) * 24 * time.Hour)
	for i := 0; i <= remoteHostAuditMaxFiles; i++ {
		path := a.path
		if i > 0 {
			path = a.rotatedPath(i)
		}
		if st, err := os.Stat(path); err == nil && st.ModTime().Before(cutoff) {
			_ = os.Remove(path)
		}
	}
}

// Read returns up to limit recent records, newest first.
func (a *remoteHostAuditLog) Read(limit int) ([]kongproto.RemoteHostAuditRecord, error) {
	a.writeOut()
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.Open(a.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []kongproto.RemoteHostAuditRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var rec kongproto.RemoteHostAuditRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		out = append(out, rec)
		if len(out) > limit*4 {
			out = out[len(out)-limit*4:]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
