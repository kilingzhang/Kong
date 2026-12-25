//go:build !ios && !android

// Package apphub connects the apps bots use. Kong is the MCP client: it keeps
// the sign-ins and the connections, so an engine never sees a token.
package apphub

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/sealedfile"

	"golang.org/x/oauth2"
)

const (
	// connectTimeout bounds reaching an app; a command may have to download itself first.
	connectTimeout        = 30 * time.Second
	connectCommandTimeout = 3 * time.Minute
	// idleAfter closes a connection nobody used for a while.
	idleAfter = 10 * time.Minute
	// addWait is how long Add waits to tell whether a new app answers.
	addWait = 15 * time.Second
)

// Options is what the hub needs from Kong.
type Options struct {
	// File keeps the apps with their secrets.
	File *sealedfile.File
	// FilesDir returns the folder for pictures and files an app sends.
	FilesDir func() (string, error)
	// Command prepares a program to run: its environment and folder.
	Command func(ctx context.Context, name string, args []string) (*exec.Cmd, error)
	// Changed is called after the list or a state changed.
	Changed func()
	// Ask shows a question an app has in the session whose call raised it.
	Ask func(ctx context.Context, sessionID, app string, q Question) (Answer, error)
	// Client reaches remote apps.
	Client  *http.Client
	Version string
	Now     func() time.Time
	// RegistryURL overrides the public registry in tests.
	RegistryURL string
}

// record is an app with its secrets, as saved.
type record struct {
	App          agentproto.BotApp         `json:"app"`
	Headers      []agentproto.BotAppHeader `json:"headers,omitempty"`
	ClientSecret string                    `json:"client_secret,omitempty"`
	SignIns      map[string]*signIn        `json:"sign_ins,omitempty"` // by account ID
}

// signIn is what Kong has to act as one account.
type signIn struct {
	Token string     `json:"token,omitempty"` // an access token the user pasted
	OAuth *oauthGain `json:"oauth,omitempty"`
}

// oauthGain is the outcome of a browser sign-in: the tokens, and the client they belong to.
type oauthGain struct {
	ClientID     string        `json:"client_id"`
	ClientSecret string        `json:"client_secret,omitempty"`
	AuthURL      string        `json:"auth_url"`
	TokenURL     string        `json:"token_url"`
	AuthStyle    int           `json:"auth_style,omitempty"`
	Token        *oauth2.Token `json:"token"`
}

type savedApps struct {
	Apps []*record `json:"apps"`
}

// Hub keeps the apps of one computer.
type Hub struct {
	opts   Options
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	apps   []*record
	conns  map[connKey]*conn
	flows  map[string]*flow
	closed bool
}

type connKey struct{ app, account string }

// New loads the saved apps.
func New(opts Options) *Hub {
	if opts.Client == nil {
		opts.Client = http.DefaultClient
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Changed == nil {
		opts.Changed = func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{opts: opts, ctx: ctx, cancel: cancel, conns: map[connKey]*conn{}, flows: map[string]*flow{}}
}

// Load reads the saved apps. The first use does it too, so a key store that
// asks the user never holds up the start of Kong.
func (h *Hub) loadLocked() error {
	if h.apps != nil {
		return nil
	}
	var doc savedApps
	err := h.opts.File.Load(&doc)
	if errors.Is(err, sealedfile.ErrUnreadable) {
		// The key is gone, and the sign-ins with it. Start over, and keep the file.
		err = h.opts.File.SetAside()
	}
	if err != nil {
		return err
	}
	h.apps = make([]*record, 0, len(doc.Apps))
	for _, r := range doc.Apps {
		if r != nil && r.App.ID != "" {
			if r.SignIns == nil {
				r.SignIns = map[string]*signIn{}
			}
			for i := range r.App.Accounts {
				if acc := &r.App.Accounts[i]; acc.State == agentproto.BotAppConnecting {
					// Kong stopped before it knew. The next use tells.
					acc.State = agentproto.BotAppReady
				}
			}
			h.apps = append(h.apps, r)
		}
	}
	return nil
}

func (h *Hub) saveLocked() error { return h.opts.File.Save(savedApps{Apps: h.apps}) }

// Close ends every connection.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	conns := h.conns
	h.conns = map[connKey]*conn{}
	h.mu.Unlock()
	h.cancel()
	for _, c := range conns {
		c.close()
	}
}

// Catalog returns Kong's own list of apps to add.
func (h *Hub) Catalog() []agentproto.BotAppEntry { return Catalog() }

// Known returns the apps if they were read already. It never waits for the key store.
func (h *Hub) Known() []agentproto.BotApp {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.apps == nil {
		return nil
	}
	out := make([]agentproto.BotApp, len(h.apps))
	for i, r := range h.apps {
		out[i] = r.view()
	}
	return out
}

// List returns the apps, oldest first.
func (h *Hub) List() ([]agentproto.BotApp, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.loadLocked(); err != nil {
		return nil, err
	}
	out := make([]agentproto.BotApp, len(h.apps))
	for i, r := range h.apps {
		out[i] = r.view()
	}
	return out, nil
}

func (r *record) view() agentproto.BotApp {
	a := r.App
	a.Accounts = slices.Clone(a.Accounts)
	a.Args = slices.Clone(a.Args)
	a.HasClientSecret = r.ClientSecret != ""
	a.HeaderNames = nil
	for _, hd := range r.Headers {
		a.HeaderNames = append(a.HeaderNames, hd.Name)
	}
	return a
}

// find returns an app's record and one of its accounts.
func (h *Hub) findLocked(appID, accountID string) (*record, agentproto.BotAppAccount, error) {
	if err := h.loadLocked(); err != nil {
		return nil, agentproto.BotAppAccount{}, err
	}
	i := slices.IndexFunc(h.apps, func(r *record) bool { return r.App.ID == appID })
	if i < 0 {
		return nil, agentproto.BotAppAccount{}, agentproto.ErrBotAppNotFound
	}
	acc, ok := h.apps[i].App.Account(accountID)
	if !ok {
		return nil, acc, &agentproto.BotInvalidError{Field: "account_id", Reason: "this app has no such account"}
	}
	return h.apps[i], acc, nil
}

// setAccount changes an account's state, and tells when it differs.
func (h *Hub) setAccount(key connKey, state, problem string) {
	h.mu.Lock()
	changed := false
	if r, _, err := h.findLocked(key.app, key.account); err == nil {
		for i := range r.App.Accounts {
			if acc := &r.App.Accounts[i]; acc.ID == key.account && (acc.State != state || acc.Error != problem) {
				acc.State, acc.Error = state, problem
				changed = true
			}
		}
		if changed {
			_ = h.saveLocked()
		}
	}
	h.mu.Unlock()
	if changed {
		h.opts.Changed()
	}
}

// Add installs an app, and tries to reach it so the user sees what it needs.
func (h *Hub) Add(ctx context.Context, in agentproto.BotAppAddInput) (agentproto.BotApp, error) {
	r := &record{SignIns: map[string]*signIn{}}
	id := strings.TrimSpace(in.CatalogID)
	if id != "" {
		e, ok := listed(id)
		found := e.BotAppEntry
		if !ok {
			var err error
			if found, err = h.lookUp(ctx, id); err != nil {
				return agentproto.BotApp{}, err
			}
		}
		if found.Auth == agentproto.BotAppAuthBrowser {
			return agentproto.BotApp{}, &agentproto.BotInvalidError{Field: "catalog_id", Reason: found.Name + " works in the browser already, so there is nothing to add"}
		}
		in.Name, in.Type, in.URL = found.Name, agentproto.BotAppRemote, found.URL
		r.App = agentproto.BotApp{CatalogID: found.ID, Description: found.Description, Auth: found.Auth}
	}
	if err := in.Check(); err != nil {
		return agentproto.BotApp{}, err
	}
	now := h.opts.Now().UnixMilli()
	r.App.ID, r.App.Name, r.App.Type, r.App.AddedAtMs = "app_"+randomID(), strings.TrimSpace(in.Name), in.Type, now
	if in.Type == agentproto.BotAppCommand {
		r.App.Command, r.App.Args, r.App.Auth = strings.TrimSpace(in.Command), in.Args, agentproto.BotAppAuthNone
	} else {
		r.App.URL, r.App.ClientID, r.ClientSecret = strings.TrimSpace(in.URL), strings.TrimSpace(in.ClientID), strings.TrimSpace(in.ClientSecret)
		for _, hd := range in.Headers {
			r.Headers = append(r.Headers, agentproto.BotAppHeader{Name: strings.TrimSpace(hd.Name), Value: strings.TrimSpace(hd.Value)})
		}
	}
	acc := agentproto.BotAppAccount{ID: "acc_" + randomID(), State: agentproto.BotAppNeedsAuth}
	tries := in.Token != "" || (r.App.Auth != agentproto.BotAppAuthAuto && r.App.Auth != agentproto.BotAppAuthClientID && r.App.Auth != agentproto.BotAppAuthToken)
	if tries {
		acc.State = agentproto.BotAppConnecting
	}
	r.App.Accounts = []agentproto.BotAppAccount{acc}
	if token := strings.TrimSpace(in.Token); token != "" {
		r.SignIns[acc.ID] = &signIn{Token: token}
	}

	h.mu.Lock()
	err := h.loadLocked()
	if err == nil {
		switch {
		case id != "" && slices.ContainsFunc(h.apps, func(o *record) bool { return o.App.CatalogID == r.App.CatalogID }):
			err = &agentproto.BotInvalidError{Field: "catalog_id", Reason: r.App.Name + " is added already"}
		case slices.ContainsFunc(h.apps, func(o *record) bool { return strings.EqualFold(o.App.Name, r.App.Name) }):
			err = &agentproto.BotInvalidError{Field: "name", Reason: "another app has this name"}
		case len(h.apps) >= agentproto.MaxBotApps:
			err = &agentproto.BotInvalidError{Field: "apps", Reason: fmt.Sprintf("at most %d apps", agentproto.MaxBotApps)}
		default:
			h.apps = append(h.apps, r)
			if err = h.saveLocked(); err != nil {
				h.apps = h.apps[:len(h.apps)-1]
			}
		}
	}
	h.mu.Unlock()
	if err != nil {
		return agentproto.BotApp{}, err
	}
	h.opts.Changed()
	if tries {
		// Only trying tells whether it answers without a sign-in.
		ctx, cancel := context.WithTimeout(ctx, addWait)
		_, _ = h.Tools(ctx, r.App.ID, acc.ID)
		cancel()
	}
	return h.get(r.App.ID)
}

func (h *Hub) get(id string) (agentproto.BotApp, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, _, err := h.findLocked(id, "")
	if err != nil {
		return agentproto.BotApp{}, err
	}
	return r.view(), nil
}

// Update changes an app's name or OAuth client. A new client signs every account out.
func (h *Hub) Update(in agentproto.BotAppUpdateInput) (agentproto.BotApp, error) {
	h.mu.Lock()
	r, _, err := h.findLocked(in.ID, "")
	var drop []*conn
	if err == nil {
		if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
			r.App.Name = strings.TrimSpace(*in.Name)
		}
		client, secret := r.App.ClientID, r.ClientSecret
		if in.ClientID != nil {
			r.App.ClientID = strings.TrimSpace(*in.ClientID)
		}
		if in.ClientSecret != nil {
			r.ClientSecret = strings.TrimSpace(*in.ClientSecret)
		}
		if r.App.ClientID != client || r.ClientSecret != secret {
			for i := range r.App.Accounts {
				acc := &r.App.Accounts[i]
				if s := r.SignIns[acc.ID]; s != nil && s.OAuth != nil {
					delete(r.SignIns, acc.ID)
					acc.State, acc.Error = agentproto.BotAppNeedsAuth, ""
					drop = append(drop, h.takeConnLocked(connKey{r.App.ID, acc.ID}))
				}
			}
		}
		err = h.saveLocked()
	}
	h.mu.Unlock()
	closeAll(drop)
	if err != nil {
		return agentproto.BotApp{}, err
	}
	h.opts.Changed()
	return h.get(in.ID)
}

// Remove deletes an app with everything it added, and signs it out.
func (h *Hub) Remove(id string) error {
	h.mu.Lock()
	r, _, err := h.findLocked(id, "")
	var drop []*conn
	if err == nil {
		before := h.apps
		h.apps = slices.DeleteFunc(slices.Clone(h.apps), func(o *record) bool { return o == r })
		if err = h.saveLocked(); err != nil {
			h.apps = before
		} else {
			for _, acc := range r.App.Accounts {
				drop = append(drop, h.takeConnLocked(connKey{id, acc.ID}))
			}
		}
	}
	h.mu.Unlock()
	closeAll(drop)
	if err == nil {
		h.opts.Changed()
	}
	return err
}

// SaveAccount adds an account that still has to sign in, or renames one.
func (h *Hub) SaveAccount(in agentproto.BotAppAccountInput) (agentproto.BotApp, error) {
	h.mu.Lock()
	r, _, err := h.findLocked(in.AppID, in.AccountID)
	if err == nil {
		label := agentproto.TruncateRunes(strings.Join(strings.Fields(in.Label), " "), 40)
		if in.AccountID != "" {
			for i := range r.App.Accounts {
				if r.App.Accounts[i].ID == in.AccountID {
					r.App.Accounts[i].Label = label
				}
			}
			err = h.saveLocked()
		} else if len(r.App.Accounts) >= agentproto.MaxBotAppAccounts {
			err = &agentproto.BotInvalidError{Field: "accounts", Reason: fmt.Sprintf("at most %d accounts", agentproto.MaxBotAppAccounts)}
		} else {
			r.App.Accounts = append(r.App.Accounts, agentproto.BotAppAccount{ID: "acc_" + randomID(), Label: label, State: agentproto.BotAppNeedsAuth})
			err = h.saveLocked()
		}
	}
	h.mu.Unlock()
	if err != nil {
		return agentproto.BotApp{}, err
	}
	h.opts.Changed()
	return h.get(in.AppID)
}

// RemoveAccount signs an account out. The last one stays, signed out.
func (h *Hub) RemoveAccount(appID, accountID string) (agentproto.BotApp, error) {
	h.mu.Lock()
	r, acc, err := h.findLocked(appID, accountID)
	var drop *conn
	if err == nil {
		delete(r.SignIns, acc.ID)
		drop = h.takeConnLocked(connKey{appID, acc.ID})
		i := slices.IndexFunc(r.App.Accounts, func(a agentproto.BotAppAccount) bool { return a.ID == acc.ID })
		if len(r.App.Accounts) > 1 {
			r.App.Accounts = slices.Delete(r.App.Accounts, i, i+1)
		} else {
			r.App.Accounts[i].State, r.App.Accounts[i].Error = agentproto.BotAppNeedsAuth, ""
		}
		err = h.saveLocked()
	}
	h.mu.Unlock()
	closeAll([]*conn{drop})
	if err != nil {
		return agentproto.BotApp{}, err
	}
	h.opts.Changed()
	return h.get(appID)
}

func (h *Hub) takeConnLocked(key connKey) *conn {
	c := h.conns[key]
	delete(h.conns, key)
	return c
}

func closeAll(conns []*conn) {
	for _, c := range conns {
		if c != nil {
			c.close()
		}
	}
}

func randomID() string {
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}
