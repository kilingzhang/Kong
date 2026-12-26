//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"kong/internal/childproc"
	"kong/internal/transport/meshconn"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	localHardwareIDOnce sync.Once
	localHardwareIDVal  string
)

func cachedLocalHardwareID() string {
	if meshconn.IsTestBinary() {
		return ""
	}
	localHardwareIDOnce.Do(func() {
		localHardwareIDVal = detectLocalHardwareID()
	})
	return localHardwareIDVal
}

func detectLocalHardwareID() string {
	switch runtime.GOOS {
	case "darwin":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := childproc.Command(ctx, "ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
		if err != nil {
			return ""
		}
		return parseDarwinIOPlatformUUID(string(out))
	case "linux":
		for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
			if raw, err := os.ReadFile(path); err == nil {
				if id := strings.TrimSpace(string(raw)); id != "" {
					return id
				}
			}
		}
	}
	return ""
}

func parseDarwinIOPlatformUUID(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if !strings.Contains(line, "IOPlatformUUID") {
			continue
		}
		idx := strings.Index(line, "=")
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(line[idx+1:])
		val = strings.Trim(val, `"`)
		if val != "" {
			return val
		}
	}
	return ""
}

func machineSlotForStateDir(stateDir string) string {
	hwID := strings.TrimSpace(cachedLocalHardwareID())
	cleanDir := strings.TrimSpace(stateDir)
	if hwID == "" || cleanDir == "" {
		return ""
	}
	cleanDir = filepath.Clean(cleanDir)
	sum := sha256.Sum256([]byte("kong-machine-slot-v1\n" + strings.ToLower(hwID) + "\n" + cleanDir))
	return "slot:" + hex.EncodeToString(sum[:16])
}
