//go:build !ios && !android

package services

import (
	"io"
	"os"
	"strings"
)

const logTailWindow = 256 * 1024

func readLogTail(path string, lines int) (string, bool, error) {
	if strings.TrimSpace(path) == "" {
		return "", false, nil
	}
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	size := info.Size()
	start := int64(0)
	truncated := false
	if size > logTailWindow {
		start = size - logTailWindow
		truncated = true
	}
	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return "", false, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, logTailWindow))
	if err != nil {
		return "", false, err
	}
	text := string(raw)
	if truncated {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return "", truncated, nil
	}
	all := strings.Split(text, "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
		truncated = true
	}
	return strings.Join(all, "\n"), truncated, nil
}
