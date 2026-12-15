package agentchat

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// signInTimeout is how long the user has to finish in the browser. The
// computer the bots live on waits as long.
const signInTimeout = 10 * time.Minute

// SignInWords is what the browser shows when a sign-in is over.
type SignInWords struct{ Done, Failed, Close string }

// signInListener waits on this device for the browser to come back.
type signInListener struct {
	url   string
	words SignInWords
	srv   *http.Server
	got   chan agentproto.BotAppSignInResult
	ended chan struct{}

	mu    sync.Mutex
	state string // what the page was opened with; nothing else counts
	ok    bool
	once  sync.Once
}

// listenForSignIn takes the port a client is registered with, or any other
// when it is taken: most services accept every port on this device.
func listenForSignIn(words SignInWords) (*signInListener, error) {
	u, err := url.Parse(agentproto.BotAppRedirectURL)
	if err != nil {
		return nil, err
	}
	lis, err := net.Listen("tcp", u.Host)
	if err != nil {
		if lis, err = net.Listen("tcp", net.JoinHostPort(u.Hostname(), "0")); err != nil {
			return nil, err
		}
	}
	u.Host = lis.Addr().String()
	l := &signInListener{url: u.String(), words: words, got: make(chan agentproto.BotAppSignInResult, 1), ended: make(chan struct{})}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+u.Path, l.serve)
	l.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = l.srv.Serve(lis) }()
	return l, nil
}

// expect checks the page an app wants to open, and remembers its state.
func (l *signInListener) expect(page string) error {
	u, err := url.Parse(page)
	if err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && agentproto.IsPrivateHost(u.Hostname())) {
		return errors.New("the app's sign-in page has no https address")
	}
	l.mu.Lock()
	l.state = u.Query().Get("state")
	l.mu.Unlock()
	return nil
}

func (l *signInListener) wait(ctx context.Context) (agentproto.BotAppSignInResult, error) {
	select {
	case res := <-l.got:
		return res, nil
	case <-ctx.Done():
		return agentproto.BotAppSignInResult{}, ctx.Err()
	}
}

// close answers the browser with how it went, and stops listening.
func (l *signInListener) close(ok bool) {
	l.once.Do(func() {
		l.mu.Lock()
		l.ok = ok
		l.mu.Unlock()
		close(l.ended)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = l.srv.Shutdown(ctx)
		}()
	})
}

func (l *signInListener) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	l.mu.Lock()
	state := l.state
	l.mu.Unlock()
	if state == "" || q.Get("state") != state || q.Get("code") == "" && q.Get("error") == "" {
		http.NotFound(w, r)
		return
	}
	res := agentproto.BotAppSignInResult{Code: q.Get("code"), State: state, Iss: q.Get("iss")}
	if res.Error = q.Get("error_description"); res.Error == "" {
		res.Error = q.Get("error")
	}
	select {
	case l.got <- res:
	default:
	}
	// The page says how it went, so it waits for the other computer.
	select {
	case <-l.ended:
	case <-r.Context().Done():
		return
	}
	l.mu.Lock()
	title := l.words.Failed
	if l.ok {
		title = l.words.Done
	}
	l.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Connection", "close")
	_, _ = fmt.Fprintf(w, signInPage, html.EscapeString(title), html.EscapeString(title), html.EscapeString(l.words.Close))
}

const signInPage = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>%s</title><style>
:root{color-scheme:light dark}body{margin:0;min-height:100vh;display:grid;place-items:center;font:15px/1.5 -apple-system,"Segoe UI",sans-serif;text-align:center}
h1{font-size:19px;font-weight:600;margin:0 0 6px}p{margin:0;opacity:.6}</style></head><body><main><h1>%s</h1><p>%s</p></main></body></html>`
