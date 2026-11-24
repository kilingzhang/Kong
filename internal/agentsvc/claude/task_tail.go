//go:build !ios && !android

package claude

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
	// taskOutputPollInterval matches T3 Code's CLAUDE_TASK_OUTPUT_POLL_MS (250ms).
	taskOutputPollInterval = 250 * time.Millisecond
	// taskOutputMaxLocateAttempts bounds discovery when Claude never creates the output file.
	taskOutputMaxLocateAttempts = 40
	// taskOutputMaxReadBytes caps each read to the trailing 256 KiB so fast writers cannot bloat memory.
	taskOutputMaxReadBytes = 256 * 1024
)

// TaskOutputRoot returns Claude Code's per-user temp directory where background/bash task
// output files are written (`<base>/claude-<uid>`). Returns "" when uid is unavailable (Windows).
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
	// On macOS Claude Code ignores launchd's TMPDIR and falls back to /tmp unless CLAUDE_CODE_TMPDIR is set.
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

// TailTaskOutput polls Claude Code's private task output file for live command streaming while
// a tool/task is running. Canceling ctx triggers one final drain before returning.
func TailTaskOutput(
	ctx context.Context,
	root string,
	sessionID string,
	taskID string,
	onChunk func(string),
) {
	if root == "" || sessionID == "" || taskID == "" || onChunk == nil {
		return
	}
	var filePath string
	for attempt := 0; attempt < taskOutputMaxLocateAttempts; attempt++ {
		filePath = locateTaskOutputFile(root, sessionID, taskID)
		if filePath != "" {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(taskOutputPollInterval):
		}
	}
	if filePath == "" {
		return
	}

	var (
		offset  int64
		pending []byte // carry over trailing incomplete UTF-8 rune bytes between reads
	)

	drainOnce := func(final bool) {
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
							// Skip leading UTF-8 continuation bytes (10xxxxxx) if truncation cut mid-codepoint.
							for first < len(chunk) && (chunk[first]&0xc0) == 0x80 {
								first++
							}
						}
						offset = start + int64(n)
						combined := append(pending, chunk[first:]...)
						pending = nil

						emitBytes := combined
						if !final {
							// Hold back up to 3 trailing bytes if they form an incomplete UTF-8 sequence.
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
						if text != "" {
							onChunk(text)
						}
					}
				}
				_ = f.Close()
			}
		}
		if final && len(pending) > 0 {
			onChunk(string(pending))
			pending = nil
		}
	}

	for {
		select {
		case <-ctx.Done():
			drainOnce(true)
			return
		default:
			drainOnce(false)
			select {
			case <-ctx.Done():
				drainOnce(true)
				return
			case <-time.After(taskOutputPollInterval):
			}
		}
	}
}
