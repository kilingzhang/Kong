package settings

import (
	"github.com/egoist/mygo/style"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// botRead is how far a page under Bots got with reading its computer.
type botRead struct {
	target  string
	loaded  bool
	loading bool
	stale   bool // it changed while it was being read
	busy    int  // changes under way, which a read must not undo
	err     string
}

func (r *botRead) isBusy() bool { return r.busy > 0 }

// readBots asks target for what the page of r shows, and hands take the answer.
// again reads it once more when it changed meanwhile.
func readBots[T any](s *Controller, r *botRead, target string, ask func(target string, done func(T, error)), take func(T), again func(target string)) {
	r.loading = true
	ask(target, func(got T, err error) {
		if r.target != target {
			return
		}
		r.loading, r.loaded, r.err = false, true, ""
		if err != nil {
			r.err = s.host.FormatBotError(err)
		} else if r.busy == 0 {
			take(got)
		}
		if r.stale {
			r.stale = false
			again(target)
		}
	})
}

// botChange begins a change on target of what the page of r shows. The page
// shows it at once: undo takes it back when the computer refuses, and take has
// what the computer says after the last one.
func botChange[T any](s *Controller, r *botRead, target, what string, undo func(), take func(T)) func(T, error) {
	if r.target == target {
		r.busy++
	}
	return func(got T, err error) {
		if r.target == target {
			// The page may have been opened anew meanwhile.
			r.busy = max(0, r.busy-1)
			if err != nil {
				undo()
			} else if r.busy == 0 {
				take(got)
			}
		}
		if err != nil {
			s.host.QueueToast("error", what, s.host.FormatBotError(err))
		}
	}
}

// readAgain reads serverID anew when subpage shows it, as it changed there.
func (s *Controller) readAgain(r *botRead, subpage, serverID string, read func(target string)) {
	if r.target != serverID || s.Nav.Subpage != subpage {
		return
	}
	if r.stale = r.loading; !r.loading {
		read(serverID)
	}
}

// onceRead shows body once the page's computer was read, and until then that it
// is being read, or why it could not be.
func (s *page) onceRead(p kit.Palette, card style.Color, r *botRead, read func(target string), body func()) {
	tx := s.host.Tx()
	live.Show(func() bool { return r.loaded && r.err == "" }, body, func() {
		kit.SettingsCard(card, func() {
			live.Show(func() bool { return r.err == "" }, func() { emptyNote(p, tx.ExplorerLoading()) }, func() {
				failedRow(p, func() string { return r.err }, "bots-page-again", tx.BotsAppsTryAgain(), func() bool { return r.loading }, func() { read(s.target) })
			})
		})
	})
}
