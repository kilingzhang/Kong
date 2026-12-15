//go:build !ios && !android

package apphub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// signInTimeout is how long the user has to finish in the browser.
const signInTimeout = 10 * time.Minute

// flow is a sign-in waiting for the user's browser.
type flow struct {
	key    connKey
	cancel context.CancelFunc
	result chan agentproto.BotAppSignInResult // what the browser brought back
	done   chan error                         // how it ended
}

// StartSignIn begins a sign-in and returns the page the user finishes it on.
// With a token there is no page: the account is ready when it returns.
func (h *Hub) StartSignIn(ctx context.Context, in agentproto.BotAppSignInInput) (agentproto.BotAppSignIn, error) {
	h.mu.Lock()
	r, acc, err := h.findLocked(in.AppID, in.AccountID)
	var app agentproto.BotApp
	var secret string
	if err == nil {
		app, secret = r.view(), r.ClientSecret
	}
	h.mu.Unlock()
	if err != nil {
		return agentproto.BotAppSignIn{}, err
	}
	key := connKey{app.ID, acc.ID}
	if app.Type != agentproto.BotAppRemote {
		_, err := h.Tools(ctx, app.ID, acc.ID)
		return agentproto.BotAppSignIn{}, err
	}
	if token := strings.TrimSpace(in.Token); token != "" {
		return agentproto.BotAppSignIn{}, h.signInWithToken(ctx, key, token)
	}
	if !loopbackURL(in.RedirectURL) {
		return agentproto.BotAppSignIn{}, &agentproto.BotInvalidError{Field: "redirect_url", Reason: "it must be an address on the user's device"}
	}
	cfg := &auth.AuthorizationCodeHandlerConfig{RedirectURL: in.RedirectURL, RequestRefreshToken: true, AcceptUnadvertisedIss: true, Client: h.opts.Client}
	e, _ := curated(app.CatalogID)
	if len(e.scopes) > 0 {
		cfg.ScopeFilter = func([]string) []string { return e.scopes }
	}
	switch {
	case app.ClientID != "":
		cred := &oauthex.ClientCredentials{ClientID: app.ClientID}
		if secret != "" {
			cred.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
		}
		cfg.PreregisteredClient = cred
	case app.Auth == agentproto.BotAppAuthClientID, app.Auth == agentproto.BotAppAuthToken:
		return agentproto.BotAppSignIn{}, &agentproto.BotInvalidError{Field: "client_id", Reason: app.Name + " needs a client ID first"}
	default:
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "Kong", RedirectURIs: []string{in.RedirectURL}, TokenEndpointAuthMethod: "none",
			GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
		}}
	}

	flowCtx, cancel := context.WithTimeout(h.ctx, signInTimeout)
	f := &flow{key: key, cancel: cancel, result: make(chan agentproto.BotAppSignInResult, 1), done: make(chan error, 1)}
	page := make(chan string, 1)
	cfg.AuthorizationCodeFetcher = func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		page <- offlineURL(args.URL)
		select {
		case res := <-f.result:
			if res.Error != "" {
				return nil, errors.New(res.Error)
			}
			return &auth.AuthorizationResult{Code: res.Code, State: res.State, Iss: res.Iss}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var gain *oauthGain
	cfg.NewTokenSource = func(ctx context.Context, c *oauth2.Config, t *oauth2.Token) (oauth2.TokenSource, error) {
		gain = &oauthGain{ClientID: c.ClientID, ClientSecret: c.ClientSecret, AuthURL: c.Endpoint.AuthURL, TokenURL: c.Endpoint.TokenURL, AuthStyle: int(c.Endpoint.AuthStyle), Token: t}
		return oauth2.StaticTokenSource(t), nil
	}
	handler, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		cancel()
		return agentproto.BotAppSignIn{}, err
	}

	id := randomID()
	h.mu.Lock()
	for other, o := range h.flows {
		// A new sign-in to the same account replaces the one before.
		if o.key == key {
			o.cancel()
			delete(h.flows, other)
		}
	}
	h.flows[id] = f
	h.mu.Unlock()
	go func() {
		defer cancel()
		err := h.authorize(flowCtx, handler, app.URL)
		if err == nil && gain == nil {
			err = errors.New("the service gave no access")
		}
		if err == nil {
			err = h.keepSignIn(key, &signIn{OAuth: gain})
		}
		f.done <- err
		h.mu.Lock()
		delete(h.flows, id)
		h.mu.Unlock()
	}()
	select {
	case u := <-page:
		return agentproto.BotAppSignIn{ID: id, URL: u}, nil
	case err := <-f.done:
		if err == nil {
			err = errors.New("the service asked for no sign-in")
		}
		return agentproto.BotAppSignIn{}, fmt.Errorf("%s: %w", app.Name, err)
	case <-ctx.Done():
		cancel()
		return agentproto.BotAppSignIn{}, ctx.Err()
	}
}

// authorize runs the sign-in with what the app answers to a caller it does not know.
func (h *Hub) authorize(ctx context.Context, handler *auth.AuthorizationCodeHandler, endpoint string) error {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"kong","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := h.opts.Client.Do(req)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusUnauthorized {
		// Some apps answer anyone and only refuse the calls. Their sign-in is described in the usual place.
		resp.Body.Close()
		resp = &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(nil))}
	}
	return handler.Authorize(ctx, req, resp)
}

// FinishSignIn brings back what the browser got, and waits until the app works.
func (h *Hub) FinishSignIn(ctx context.Context, res agentproto.BotAppSignInResult) (agentproto.BotApp, error) {
	h.mu.Lock()
	f := h.flows[res.ID]
	h.mu.Unlock()
	if f == nil {
		return agentproto.BotApp{}, &agentproto.BotInvalidError{Field: "id", Reason: "this sign-in took too long. Start again"}
	}
	select {
	case f.result <- res:
	default:
		return agentproto.BotApp{}, &agentproto.BotInvalidError{Field: "id", Reason: "this sign-in is finished already"}
	}
	select {
	case err := <-f.done:
		if err != nil {
			return agentproto.BotApp{}, err
		}
	case <-ctx.Done():
		return agentproto.BotApp{}, ctx.Err()
	}
	// Reaching the app now shows at once whether the account may use it.
	if _, err := h.Tools(ctx, f.key.app, f.key.account); err != nil {
		return agentproto.BotApp{}, err
	}
	return h.get(f.key.app)
}

func (h *Hub) signInWithToken(ctx context.Context, key connKey, token string) error {
	if strings.ContainsAny(token, " \r\n\t") {
		return &agentproto.BotInvalidError{Field: "token", Reason: "a token has no spaces"}
	}
	if err := h.keepSignIn(key, &signIn{Token: token}); err != nil {
		return err
	}
	_, err := h.Tools(ctx, key.app, key.account)
	var needs *agentproto.BotAppNeedsSignInError
	if errors.As(err, &needs) {
		_ = h.keepSignIn(key, nil)
		return &agentproto.BotInvalidError{Field: "token", Reason: needs.Name + " does not accept this token"}
	}
	return err
}

// keepSignIn saves an account's sign-in, or drops it when s is nil.
func (h *Hub) keepSignIn(key connKey, s *signIn) error {
	h.mu.Lock()
	r, _, err := h.findLocked(key.app, key.account)
	var old *conn
	if err == nil {
		if s == nil {
			delete(r.SignIns, key.account)
		} else {
			r.SignIns[key.account] = s
		}
		old = h.takeConnLocked(key)
		err = h.saveLocked()
	}
	h.mu.Unlock()
	closeAll([]*conn{old})
	return err
}

// keptSource renews an account's access token, and saves each new one:
// many services accept a refresh token only once.
func (h *Hub) keptSource(key connKey, g oauthGain) oauth2.TokenSource {
	cfg := &oauth2.Config{ClientID: g.ClientID, ClientSecret: g.ClientSecret, Endpoint: oauth2.Endpoint{AuthURL: g.AuthURL, TokenURL: g.TokenURL, AuthStyle: oauth2.AuthStyle(g.AuthStyle)}}
	ctx := context.WithValue(h.ctx, oauth2.HTTPClient, h.opts.Client)
	return &keptSource{hub: h, key: key, gain: g, src: cfg.TokenSource(ctx, g.Token)}
}

type keptSource struct {
	hub  *Hub
	key  connKey
	mu   sync.Mutex
	gain oauthGain
	src  oauth2.TokenSource
}

func (k *keptSource) Token() (*oauth2.Token, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, err := k.src.Token()
	if err != nil || t.AccessToken == k.gain.Token.AccessToken {
		return t, err
	}
	k.gain.Token = t
	h := k.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if r, _, err := h.findLocked(k.key.app, k.key.account); err == nil {
		if s := r.SignIns[k.key.account]; s != nil && s.OAuth != nil && s.OAuth.ClientID == k.gain.ClientID {
			s.OAuth.Token = t
			_ = h.saveLocked()
		}
	}
	return t, nil
}

// offlineURL asks Google for a refresh token, which it gives only to who asks its own way.
func offlineURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "accounts.google.com" {
		return raw
	}
	q := u.Query()
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	u.RawQuery = q.Encode()
	return u.String()
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && u.User == nil
}
