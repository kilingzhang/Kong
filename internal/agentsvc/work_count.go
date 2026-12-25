//go:build !ios && !android

package agentsvc

import "sync"

// workCount counts work that goes on beside the calls that started it, so that
// a service that closes can wait for it. New work may begin at any moment, also
// while somebody waits for the rest to end. A sync.WaitGroup panics then, which
// ended the server before it had closed its agents.
type workCount struct {
	mu   sync.Mutex
	n    int
	none chan struct{} // closed once no work is left; nil while nobody waits
}

// Add counts n more pieces of work.
func (w *workCount) Add(n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n += n
	if w.n < 0 {
		panic("agentsvc: more work ended than began")
	}
	if w.n == 0 && w.none != nil {
		close(w.none)
		w.none = nil
	}
}

// Done says that a piece of work is over.
func (w *workCount) Done() { w.Add(-1) }

// Go runs do beside its caller and counts it.
func (w *workCount) Go(do func()) {
	w.Add(1)
	go func() {
		defer w.Done()
		do()
	}()
}

// Wait returns at the first moment at which no work is left.
func (w *workCount) Wait() {
	w.mu.Lock()
	if w.n == 0 {
		w.mu.Unlock()
		return
	}
	if w.none == nil {
		w.none = make(chan struct{})
	}
	none := w.none
	w.mu.Unlock()
	<-none
}
