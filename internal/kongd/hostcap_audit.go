//go:build !ios && !android

package kongd

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	hostCapAuditFileName  = "hostcap-audit.jsonl"
	hostCapAuditMaxBytes  = 10 << 20
	hostCapAuditMaxFiles  = 3
	hostCapDefaultKeepDay = 14
)

// hostCapAuditLog appends bounded, secret-free audit records.
type hostCapAuditLog struct {
	mu      sync.Mutex
	path    string
	keepDay int
	now     func() time.Time
	lastGC  time.Time
}

func newHostCapAuditLog(stateDir string, now func() time.Time) *hostCapAuditLog {
	if now == nil {
		now = time.Now
	}
	return &hostCapAuditLog{
		path:    filepath.Join(stateDir, hostCapAuditFileName),
		keepDay: hostCapDefaultKeepDay,
		now:     now,
	}
}

func (a *hostCapAuditLog) setRetentionDays(days int) {
	if days <= 0 {
		days = hostCapDefaultKeepDay
	}
	a.mu.Lock()
	a.keepDay = days
	a.mu.Unlock()
}

// Write appends rec as one JSON line, rotating and pruning as needed.
func (a *hostCapAuditLog) Write(rec HostCapAuditRecord) {
	if a == nil {
		return
	}
	rec.TS = a.now().Format(time.RFC3339)
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	raw = append(raw, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	if st, statErr := os.Stat(a.path); statErr == nil && st.Size()+int64(len(raw)) > hostCapAuditMaxBytes {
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

func (a *hostCapAuditLog) rotateLocked() {
	_ = os.Remove(a.rotatedPath(hostCapAuditMaxFiles))
	for i := hostCapAuditMaxFiles - 1; i >= 1; i-- {
		if _, err := os.Stat(a.rotatedPath(i)); err == nil {
			_ = os.Rename(a.rotatedPath(i), a.rotatedPath(i+1))
		}
	}
	_ = os.Rename(a.path, a.rotatedPath(1))
}

func (a *hostCapAuditLog) rotatedPath(i int) string {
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

func (a *hostCapAuditLog) pruneLocked() {
	cutoff := a.now().Add(-time.Duration(a.keepDay) * 24 * time.Hour)
	for i := 0; i <= hostCapAuditMaxFiles; i++ {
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
func (a *hostCapAuditLog) Read(limit int) ([]HostCapAuditRecord, error) {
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
	var out []HostCapAuditRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var rec HostCapAuditRecord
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
