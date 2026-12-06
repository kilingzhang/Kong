package transport

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	taskOutputPollInterval      = 250 * time.Millisecond
	taskOutputMaxLocateAttempts = 40
	taskOutputMaxReadBytes      = 256 * 1024
)

// TaskOutputRoot returns Claude Code's per-user temp directory where background/bash task
// output files are written (`<base>/claude-<uid>`), or "" when uid is unavailable.
func TaskOutputRoot(env []string, cwd string) string {
	uid := os.Getuid()
	if uid < 0 {
		return ""
	}
	envVal := func(key string) string {
		prefix := key + "="
		for _, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				return strings.TrimSpace(kv[len(prefix):])
			}
		}
		return ""
	}
	fallback := "/tmp"
	if runtime.GOOS != "darwin" {
		if v := envVal("TMPDIR"); v != "" {
			fallback = v
		} else if v := envVal("TMP"); v != "" {
			fallback = v
		} else if v := envVal("TEMP"); v != "" {
			fallback = v
		}
	}
	base := envVal("CLAUDE_CODE_TMPDIR")
	if base == "" {
		base = fallback
	}
	if !filepath.IsAbs(base) && strings.TrimSpace(cwd) != "" {
		resolvedCwd := strings.TrimSpace(cwd)
		if realCwd, err := filepath.EvalSymlinks(resolvedCwd); err == nil {
			resolvedCwd = realCwd
		}
		base = filepath.Join(resolvedCwd, base)
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	if realBase, err := filepath.EvalSymlinks(base); err == nil {
		base = realBase
	}
	return filepath.Join(base, "claude-"+strconv.Itoa(uid))
}

func locateTaskOutputFile(root, sessionID, taskID string) string {
	if root == "" || sessionID == "" || taskID == "" {
		return ""
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	fileName := taskID + ".output"
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(root, entry.Name(), sessionID, "tasks", fileName)
		if info, stErr := os.Stat(candidate); stErr == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// TailTaskOutput polls Claude Code's task output file for incremental stdout/stderr streaming
// while a command/task runs, flushing trailing bytes safely across UTF-8 boundaries on ctx cancel.
func TailTaskOutput(
	ctx context.Context,
	root string,
	sessionID string,
	taskID string,
	onChunk func(string),
) {
	tailTaskOutput(context.Background(), ctx.Done(), root, sessionID, taskID, onChunk)
}

// TailTaskOutputWithStop polls Claude Code's task output file until either stopCh closes
// (performing one final read + UTF-8 flush before returning) or ctx is cancelled (hard abort).
func TailTaskOutputWithStop(
	ctx context.Context,
	stopCh <-chan struct{},
	root string,
	sessionID string,
	taskID string,
	onChunk func(string),
) {
	tailTaskOutput(ctx, stopCh, root, sessionID, taskID, onChunk)
}

func tailTaskOutput(
	ctx context.Context,
	stopCh <-chan struct{},
	root string,
	sessionID string,
	taskID string,
	onChunk func(string),
) {
	if ctx == nil {
		ctx = context.Background()
	}
	if root == "" || sessionID == "" || taskID == "" || onChunk == nil {
		return
	}
	var filePath string
	for attempt := 0; attempt < taskOutputMaxLocateAttempts; attempt++ {
		if ctx.Err() != nil {
			return
		}
		filePath = locateTaskOutputFile(root, sessionID, taskID)
		if filePath != "" {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-time.After(taskOutputPollInterval):
		}
	}
	if filePath == "" {
		return
	}

	var (
		offset  int64
		pending []byte
	)
	drainOnce := func(final bool) {
		if ctx.Err() != nil {
			return
		}
		info, err := os.Stat(filePath)
		if err != nil {
			return
		}
		size := info.Size()
		if size < offset {
			offset = 0
			pending = nil
		}
		if size > offset {
			start := offset
			skipped := false
			if size-offset > taskOutputMaxReadBytes {
				start = size - taskOutputMaxReadBytes
				skipped = true
				pending = nil
			}
			f, err := os.Open(filePath)
			if err == nil {
				if _, sErr := f.Seek(start, io.SeekStart); sErr == nil {
					buf := make([]byte, size-start)
					n, rErr := io.ReadFull(f, buf)
					if n > 0 && (rErr == nil || rErr == io.EOF || rErr == io.ErrUnexpectedEOF) {
						chunk := buf[:n]
						first := 0
						if skipped {
							for first < len(chunk) && (chunk[first]&0xc0) == 0x80 {
								first++
							}
						}
						offset = start + int64(n)
						combined := append(pending, chunk[first:]...)
						pending = nil

						emitBytes := combined
						if !final {
							cut := len(combined)
							for back := 1; back <= 3 && back <= len(combined); back++ {
								tail := combined[len(combined)-back:]
								if !utf8.Valid(tail) && !utf8.FullRune(tail) {
									cut = len(combined) - back
									break
								}
							}
							if cut < len(combined) {
								pending = append([]byte(nil), combined[cut:]...)
								emitBytes = combined[:cut]
							}
						}
						text := string(emitBytes)
						if skipped && text != "" {
							text = "\n" + text
						}
						if text != "" && ctx.Err() == nil {
							onChunk(text)
						}
					}
				}
				_ = f.Close()
			}
		}
		if final && len(pending) > 0 && ctx.Err() == nil {
			onChunk(string(pending))
			pending = nil
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			drainOnce(true)
			return
		default:
			drainOnce(false)
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				drainOnce(true)
				return
			case <-time.After(taskOutputPollInterval):
			}
		}
	}
}
