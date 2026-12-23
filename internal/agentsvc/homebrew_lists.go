//go:build !ios && !android

package agentsvc

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	homebrewListsFreshFor = 10 * time.Minute
	homebrewUpdateTimeout = 90 * time.Second
	homebrewConfigTimeout = 10 * time.Second
	homebrewOptOutSetting = "HOMEBREW_NO_AUTO_UPDATE: set"
)

// homebrewLists keeps Homebrew's local package lists current. `brew info` only
// reads those lists, so without a refresh it keeps naming an old version as the
// latest one until the user happens to run `brew update`.
type homebrewLists struct {
	mu   sync.Mutex
	runs map[string]*homebrewListRun
}

type homebrewListRun struct {
	started time.Time
	done    chan struct{}
}

// refresh brings the lists of brewBin up to date, at most once per
// homebrewListsFreshFor. Agents installed by the same Homebrew share one run.
// The run outlives ctx, so an impatient caller only stops waiting for it.
func (l *homebrewLists) refresh(ctx context.Context, brewBin string, env []string) {
	l.mu.Lock()
	run := l.runs[brewBin]
	if run == nil || time.Since(run.started) >= homebrewListsFreshFor {
		run = &homebrewListRun{started: time.Now(), done: make(chan struct{})}
		if l.runs == nil {
			l.runs = make(map[string]*homebrewListRun)
		}
		l.runs[brewBin] = run
		go func() {
			defer close(run.done)
			updateHomebrewLists(context.WithoutCancel(ctx), brewBin, env)
		}()
	}
	l.mu.Unlock()

	select {
	case <-run.done:
	case <-ctx.Done():
	}
}

func updateHomebrewLists(ctx context.Context, brewBin string, env []string) {
	// Homebrew reports the opt-out itself, because brew.env can set it too.
	cfgCtx, cancel := context.WithTimeout(ctx, homebrewConfigTimeout)
	cfgCmd := exec.CommandContext(cfgCtx, brewBin, "config")
	hideCmdWindow(cfgCmd)
	cfgCmd.Env = env
	out, err := cfgCmd.Output()
	cancel()
	if err != nil || strings.Contains(string(out), homebrewOptOutSetting) {
		return
	}

	upCtx, cancel := context.WithTimeout(ctx, homebrewUpdateTimeout)
	defer cancel()
	cmd := exec.CommandContext(upCtx, brewBin, "update", "--auto-update")
	hideCmdWindow(cmd)
	cmd.Env = env
	cmd.WaitDelay = time.Second
	_ = cmd.Run()
}
