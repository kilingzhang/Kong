//go:build !ios && !android

package agentinspect

import (
	"bufio"
	"compress/gzip"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kong/internal/redact"
)

type logFile struct {
	source     string
	path       string
	size       int64
	modTime    time.Time
	compressed bool
}

func runLogs(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inspect logs", flag.ContinueOnError)
	stateDir := fs.String("state-dir", "", "Kong state directory")
	source := fs.String("source", "client", "client, server, build, or all")
	list := fs.Bool("list", false, "list log files instead of reading them")
	tail := fs.Int("tail", 100, "return the last N lines")
	id := fs.String("id", "", "search for a session, turn, request, or build id")
	if err := fs.Parse(args); err != nil {
		return ErrUsage
	}
	cfg, err := resolveStateDir(*stateDir)
	if err != nil {
		return err
	}
	sourceName := strings.ToLower(strings.TrimSpace(*source))
	if sourceName == "" {
		sourceName = "client"
	}
	switch sourceName {
	case "client", "server", "build", "all":
	default:
		return ErrUsage
	}
	files := logFilesForSource(cfg.StateDir, sourceName)
	sort.SliceStable(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })

	if *list {
		return writeJSON(map[string]any{
			"v":          1,
			"source":     sourceName,
			"files":      logFileSummaries(cfg.StateDir, files),
			"note":       "Read-only. Rotated files are gzipped; paths are relative to the state directory.",
			"source_dir": redact.Line(filepath.Join(cfg.StateDir, "diagnostics")),
		})
	}

	if strings.TrimSpace(*id) != "" {
		return searchLogs(ctx, cfg.StateDir, files, strings.TrimSpace(*id), 50)
	}

	if *tail <= 0 {
		*tail = 100
	}
	if *tail > maxLogLines {
		*tail = maxLogLines
	}
	if sourceName == "all" {
		out := make(map[string]any, 4)
		for _, name := range []string{"client", "server", "build"} {
			out[name] = redactedLines(tailSource(cfg.StateDir, name, *tail))
		}
		return writeJSON(map[string]any{"v": 1, "sources": out})
	}
	lines := tailSource(cfg.StateDir, sourceName, *tail)
	return writeJSON(map[string]any{
		"v":      1,
		"source": sourceName,
		"lines":  redactedLines(lines),
	})
}

func logFilesForSource(stateDir, source string) []logFile {
	var out []logFile
	collect := func(name, dir string, match func(string) bool) {
		if source != "all" && source != name {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() || !match(entry.Name()) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			out = append(out, logFile{
				source:     name,
				path:       filepath.Join(dir, entry.Name()),
				size:       info.Size(),
				modTime:    info.ModTime(),
				compressed: strings.HasSuffix(entry.Name(), ".gz"),
			})
		}
	}
	clientLogDir := filepath.Join(stateDir, "diagnostics")
	collect("client", clientLogDir, func(name string) bool {
		return strings.HasPrefix(name, "client.log") &&
			(strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".log.gz"))
	})
	collect("build", filepath.Join(stateDir, "diagnostics", "builds"), func(name string) bool {
		return strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".log.gz")
	})
	collect("server", filepath.Join(stateDir, "servers"), func(name string) bool {
		return strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".log.gz")
	})
	return out
}

func logFileSummaries(stateDir string, files []logFile) []map[string]any {
	out := make([]map[string]any, 0, len(files))
	for _, file := range files {
		out = append(out, map[string]any{
			"source":     file.source,
			"file":       fileRelative(stateDir, file.path),
			"size":       file.size,
			"mod_time":   file.modTime.UTC().Format(time.RFC3339),
			"compressed": file.compressed,
		})
	}
	return out
}

func redactedLines(lines []string) []string {
	home, _ := os.UserHomeDir()
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, redact.UserPathsForHome(line, home))
	}
	return out
}

func tailSource(stateDir, source string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	files := logFilesForSource(stateDir, source)
	// Read newest files first and stop as soon as enough recent lines are in
	// hand, so a 100 MB diagnostics directory does not turn into a 100 MB read.
	sort.SliceStable(files, func(i, j int) bool { return files[i].modTime.After(files[j].modTime) })
	chunks := make([][]string, 0, 8)
	total := 0
	for _, file := range files {
		chunk := readLogLines(file.path, maxLogBytes, maxLogLines)
		if len(chunk) > maxLogLines {
			chunk = chunk[len(chunk)-maxLogLines:]
		}
		chunks = append(chunks, chunk)
		total += len(chunk)
		if total >= limit {
			break
		}
	}
	// chunks are newest to oldest; restore chronological order.
	lines := make([]string, 0, total)
	for i := len(chunks) - 1; i >= 0; i-- {
		lines = append(lines, chunks[i]...)
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

func searchLogs(ctx context.Context, stateDir string, files []logFile, needle string, limit int) error {
	if limit <= 0 || limit > maxLimit {
		limit = 50
	}
	if len(needle) > 200 {
		return fmt.Errorf("id is too long")
	}
	matches := make([]map[string]any, 0, limit)
	const maxSearchFiles = 12
	for i, file := range files {
		if i >= maxSearchFiles {
			break
		}
		if err := checkContext(ctx); err != nil {
			return err
		}
		lines := readLogLines(file.path, maxLogBytes, maxLogLines)
		for i := len(lines) - 1; i >= 0 && len(matches) < limit; i-- {
			if !strings.Contains(lines[i], needle) {
				continue
			}
			matches = append(matches, map[string]any{
				"source": file.source,
				"file":   fileRelative(stateDir, file.path),
				"line":   redact.Line(lines[i]),
			})
		}
		if len(matches) >= limit {
			break
		}
	}
	// Restore chronological order for the matching window.
	for i, j := 0, len(matches)-1; i < j; i, j = i+1, j-1 {
		matches[i], matches[j] = matches[j], matches[i]
	}
	return writeJSON(map[string]any{
		"v":       1,
		"id":      needle,
		"count":   len(matches),
		"limit":   limit,
		"matches": matches,
	})
}

func readLogLines(path string, maxBytes int64, maxLines int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var reader io.Reader = io.LimitReader(f, maxBytes)
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return nil
		}
		defer gz.Close()
		reader = io.LimitReader(gz, maxBytes)
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var lines []string
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if len(lines) > maxLines {
			lines = lines[len(lines)-maxLines:]
		}
	}
	return lines
}
