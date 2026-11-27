//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func customBinaryPointsInsideDir(customPath, rootDir string) bool {
	custom := strings.TrimSpace(customPath)
	if custom == "" {
		return false
	}
	expanded := expandUserPath(custom)
	absCustom, _ := filepath.Abs(expanded)
	realCustom := absCustom
	if r, err := filepath.EvalSymlinks(absCustom); err == nil {
		realCustom = r
	}
	absRoot, _ := filepath.Abs(rootDir)
	realRoot := absRoot
	if r, err := filepath.EvalSymlinks(absRoot); err == nil {
		realRoot = r
	}
	return isPathInsideDir(absCustom, absRoot) || isPathInsideDir(realCustom, realRoot)
}

type streamingCLICommandOpts struct {
	Ctx             context.Context
	BinPath         string
	Args            []string
	Env             []string
	CloseStdin      bool
	SplitCR         bool
	PreferErrorLine bool
	Throttle        time.Duration
	OnProgress      func(line string)
}

func runStreamingCLICommand(opts streamingCLICommandOpts) error {
	cmd := exec.CommandContext(opts.Ctx, opts.BinPath, opts.Args...)
	hideCmdWindow(cmd)
	cmd.Env = opts.Env
	if opts.CloseStdin {
		cmd.Stdin = nil
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	linesCh := make(chan string, 32)
	scanStream := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 16*1024), 128*1024)
		if opts.SplitCR {
			scanner.Split(scanCRLFOrCR)
		}
		for scanner.Scan() {
			line := cleanTerminalProgressLine(scanner.Text())
			if line != "" {
				select {
				case linesCh <- line:
				default:
				}
			}
		}
	}

	doneStreams := make(chan struct{})
	go func() {
		defer close(doneStreams)
		subDone := make(chan struct{}, 2)
		go func() { scanStream(stdoutPipe); subDone <- struct{}{} }()
		go func() { scanStream(stderrPipe); subDone <- struct{}{} }()
		<-subDone
		<-subDone
	}()

	throttle := opts.Throttle
	if throttle <= 0 {
		throttle = agentProgressThrottle
	}
	lastLine := ""
	lastErrNamedLine := ""
	lastEmit := time.Time{}
drainLoop:
	for {
		select {
		case line := <-linesCh:
			lastLine = line
			if opts.PreferErrorLine {
				lower := strings.ToLower(line)
				if strings.Contains(lower, "error") || strings.Contains(lower, "fail") {
					lastErrNamedLine = line
				}
			}
			if opts.OnProgress != nil && time.Since(lastEmit) >= throttle {
				lastEmit = time.Now()
				opts.OnProgress(line)
			}
		case <-doneStreams:
			break drainLoop
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		reason := lastLine
		if opts.PreferErrorLine && lastErrNamedLine != "" {
			reason = lastErrNamedLine
		}
		if reason != "" {
			return fmt.Errorf("%w (%s)", waitErr, reason)
		}
		return waitErr
	}
	return nil
}

func scanCRLFOrCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i, b := range data {
		if b == '\n' {
			if i > 0 && data[i-1] == '\r' {
				return i + 1, data[:i-1], nil
			}
			return i + 1, data[:i], nil
		}
		if b == '\r' {
			if i+1 < len(data) {
				if data[i+1] == '\n' {
					return i + 2, data[:i], nil
				}
				return i + 1, data[:i], nil
			}
			if !atEOF {
				return 0, nil, nil
			}
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

type homebrewOwnership struct {
	BrewBin       string
	PackageName   string
	Kind          string
	UpdateArgs    []string
	UpdateCommand string
}

func detectHomebrewOwnership(realPath, mergedPath string) (homebrewOwnership, bool) {
	prefix, kind, pkgName, ok := homebrewPackageFromPath(realPath)
	if !ok {
		return homebrewOwnership{}, false
	}
	brewBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "brew"), "brew", mergedPath)
	var args []string
	if kind == "cask" {
		args = []string{"upgrade", "--cask", pkgName}
	} else {
		args = []string{"upgrade", pkgName}
	}
	return homebrewOwnership{
		BrewBin:       brewBin,
		PackageName:   pkgName,
		Kind:          kind,
		UpdateArgs:    args,
		UpdateCommand: "brew " + strings.Join(args, " "),
	}, true
}
