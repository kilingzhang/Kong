package main

import (
	"bytes"
	"runtime"

	"github.com/egoist/mygo/ui"
)

// inWindow is the app's view for a window of a test. What a computer answers
// meanwhile waits for the window's next frame, as in the app, and does not land
// while one is drawn.
func (a *app) inWindow() func() { return a.answersWait(a.view) }

// answersWait is view, with the answers waiting for its frames.
func (a *app) answersWait(view func()) func() {
	return func() {
		c, test := ui.Current(), goroutine()
		a.shell().Dispatch.RunOnMainHook = func(fn func()) {
			if goroutine() == test {
				fn()
				return
			}
			c.Post(fn)
		}
		view()
	}
}

// goroutine names the goroutine that calls it.
func goroutine() string {
	var line [64]byte
	words := bytes.Fields(line[:runtime.Stack(line[:], false)])
	return string(words[1])
}
