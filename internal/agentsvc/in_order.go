//go:build !ios && !android

package agentsvc

import "sync"

// inOrder runs what is asked for under one key one after the other, and what is
// asked for under different keys at the same time.
type inOrder struct {
	mu     sync.Mutex
	newest map[string]chan struct{} // closed when the newest of the key is over
}

// run starts do once everything asked for before under key is over. wg counts
// it, and the returned channel is closed when it is over.
func (o *inOrder) run(wg *workCount, key string, do func()) <-chan struct{} {
	done := make(chan struct{})
	o.mu.Lock()
	if o.newest == nil {
		o.newest = map[string]chan struct{}{}
	}
	before := o.newest[key]
	o.newest[key] = done
	o.mu.Unlock()
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			o.mu.Lock()
			if o.newest[key] == done {
				delete(o.newest, key)
			}
			o.mu.Unlock()
			close(done)
		}()
		if before != nil {
			<-before
		}
		do()
	}()
	return done
}
