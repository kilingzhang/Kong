//go:build ios

package main

import (
	"context"
	"sync"

	"kong/internal/signinsheet"
)

var signInSheet struct {
	sync.Mutex
	close context.CancelFunc
}

// openAppSignIn shows the page over Kong, which would stop listening for it
// soon after the user left for Safari.
func (a *app) openAppSignIn(url string, closed func()) {
	ctx, cancel := context.WithCancel(context.Background())
	signInSheet.Lock()
	before := signInSheet.close
	signInSheet.close = cancel
	signInSheet.Unlock()
	if before != nil {
		before()
	}
	go func() {
		svc, err := signinsheet.NewService()
		if err == nil {
			err = svc.Show(ctx, url)
		}
		if ctx.Err() != nil {
			return // Kong closed it
		}
		if err != nil {
			a.openSignInBrowser(url)
			return
		}
		closed()
	}()
}

func (a *app) closeAppSignIn() {
	signInSheet.Lock()
	defer signInSheet.Unlock()
	if signInSheet.close != nil {
		signInSheet.close()
		signInSheet.close = nil
	}
}
