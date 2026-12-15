package agentchat

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// botAppTimeout is for calls that reach an app on the internet or start one.
const botAppTimeout = 60 * time.Second

// Apps lists the apps of a computer's bots, by name.
func (c *BotsController) Apps(serverID string) []agentproto.BotApp {
	st := c.servers[c.host.NormalizeServerID(serverID)]
	if st == nil {
		return nil
	}
	return st.Apps
}

// App returns one app of a computer's bots.
func (c *BotsController) App(serverID, appID string) (agentproto.BotApp, bool) {
	apps := c.Apps(serverID)
	if i := slices.IndexFunc(apps, func(a agentproto.BotApp) bool { return a.ID == appID }); i >= 0 {
		return apps[i], true
	}
	return agentproto.BotApp{}, false
}

func sortApps(apps []agentproto.BotApp) []agentproto.BotApp {
	apps = slices.Clone(apps)
	slices.SortFunc(apps, func(a, b agentproto.BotApp) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return apps
}

func (c *BotsController) keepApp(serverID string, app agentproto.BotApp) {
	st := c.stateFor(serverID)
	apps := slices.DeleteFunc(slices.Clone(st.Apps), func(a agentproto.BotApp) bool { return a.ID == app.ID })
	st.Apps = sortApps(append(apps, app))
	c.rev++
}

// callApp runs a call that returns the changed app, and shows it at once.
func (c *BotsController) callApp(serverID, method string, in any, onDone func(agentproto.BotApp, error)) {
	var out agentproto.BotApp
	c.call(serverID, method, botAppTimeout, in, &out, func(err error) {
		if err == nil {
			c.keepApp(serverID, out)
		}
		if onDone != nil {
			onDone(out, err)
		}
	})
}

// AppCatalogAsync loads Kong's own list of apps from a computer.
func (c *BotsController) AppCatalogAsync(serverID string, onDone func([]agentproto.BotAppEntry, error)) {
	var out agentproto.BotAppListResult
	c.call(serverID, "agent.apps.list", 15*time.Second, nil, &out, func(err error) {
		if err == nil {
			c.stateFor(serverID).Apps = sortApps(out.Apps)
			c.rev++
		}
		onDone(out.Catalog, err)
	})
}

// SearchAppsAsync looks for apps in Kong's list and the public registry.
func (c *BotsController) SearchAppsAsync(serverID, query string, onDone func(agentproto.BotAppSearchResult, error)) {
	var out agentproto.BotAppSearchResult
	c.call(serverID, "agent.apps.search", 30*time.Second, agentproto.BotAppSearchInput{Query: query}, &out, func(err error) { onDone(out, err) })
}

// AddAppAsync adds an app to a computer's bots.
func (c *BotsController) AddAppAsync(serverID string, in agentproto.BotAppAddInput, onDone func(agentproto.BotApp, error)) {
	c.callApp(serverID, "agent.apps.add", in, onDone)
}

// UpdateAppAsync changes an app's name or the client it signs in with.
func (c *BotsController) UpdateAppAsync(serverID string, in agentproto.BotAppUpdateInput, onDone func(agentproto.BotApp, error)) {
	c.callApp(serverID, "agent.apps.update", in, onDone)
}

// RemoveAppAsync takes an app and its sign-ins away.
func (c *BotsController) RemoveAppAsync(serverID, appID string, onDone func(error)) {
	c.call(serverID, "agent.apps.remove", 15*time.Second, agentproto.BotAppIDInput{ID: appID}, nil, func(err error) {
		if err == nil {
			st := c.stateFor(serverID)
			st.Apps = slices.DeleteFunc(slices.Clone(st.Apps), func(a agentproto.BotApp) bool { return a.ID == appID })
			c.rev++
		}
		onDone(err)
	})
}

// AppToolsAsync lists what an app can do, which also connects it.
func (c *BotsController) AppToolsAsync(serverID, appID, accountID string, onDone func([]agentproto.BotAppTool, error)) {
	var out agentproto.BotAppToolsResult
	c.call(serverID, "agent.apps.tools", botAppTimeout, agentproto.BotAppIDInput{ID: appID, AccountID: accountID}, &out, func(err error) { onDone(out.Tools, err) })
}

// SaveAppAccountAsync adds an account when its ID is empty, or renames it.
func (c *BotsController) SaveAppAccountAsync(serverID string, in agentproto.BotAppAccountInput, onDone func(agentproto.BotApp, error)) {
	c.callApp(serverID, "agent.apps.accounts.save", in, onDone)
}

// RemoveAppAccountAsync signs one account out of an app.
func (c *BotsController) RemoveAppAccountAsync(serverID string, in agentproto.BotAppAccountInput, onDone func(agentproto.BotApp, error)) {
	c.callApp(serverID, "agent.apps.accounts.remove", in, onDone)
}

// AnswerDraftAsync sends a draft as the user left it, or discards it. The card
// changes with the event the host adds to the chat.
func (c *BotsController) AnswerDraftAsync(e BotEntry, in agentproto.BotDraftAnswerInput, onDone func(error)) {
	in.BotID = e.ID
	c.call(e.ServerID, "agent.bots.drafts.answer", botAppTimeout, in, nil, onDone)
}

type appAccountKey struct{ server, app, account string }

// AppSignIn is a sign-in on its way.
type AppSignIn struct {
	// URL is the page the user finishes it on. It is empty until the app answers.
	URL string
	// Finishing is set once the browser came back.
	Finishing bool
	cancel    context.CancelFunc
}

// AppSignIn returns the sign-in to an account that is under way on this device.
func (c *BotsController) AppSignIn(serverID, appID, accountID string) (AppSignIn, bool) {
	s := c.signIns[appAccountKey{c.host.NormalizeServerID(serverID), appID, accountID}]
	if s == nil {
		return AppSignIn{}, false
	}
	return *s, true
}

// ReopenAppSignIn shows the page of a sign-in again.
func (c *BotsController) ReopenAppSignIn(serverID, appID, accountID string) {
	if s := c.signIns[appAccountKey{c.host.NormalizeServerID(serverID), appID, accountID}]; s != nil {
		c.showSignInPage(s)
	}
}

func (c *BotsController) showSignInPage(s *AppSignIn) {
	if s.URL == "" || s.Finishing || c.OnSignInPage == nil {
		return
	}
	c.OnSignInPage(s.URL, func() {
		c.host.PostUIUpdate(func() {
			if !s.Finishing {
				s.cancel()
			}
		})
	})
}

// CancelAppSignIn gives up on a sign-in, as when the user closed the page.
func (c *BotsController) CancelAppSignIn(serverID, appID, accountID string) {
	if s := c.signIns[appAccountKey{c.host.NormalizeServerID(serverID), appID, accountID}]; s != nil {
		s.cancel()
	}
}

// ErrAppSignInCancelled reports a sign-in the user gave up.
var ErrAppSignInCancelled = errors.New("sign-in cancelled")

// SignInAppAsync signs in to an app. The page opens on this device, whichever
// computer the bots live on, and comes back to a listener here that hands the
// result to that computer. With a token there is no page.
func (c *BotsController) SignInAppAsync(serverID string, in agentproto.BotAppSignInInput, words SignInWords, onDone func(error)) {
	sid := c.host.NormalizeServerID(serverID)
	if !c.host.HasControlBackendFor(sid) {
		onDone(errBotHostOffline)
		return
	}
	key := appAccountKey{sid, in.AppID, in.AccountID}
	if old := c.signIns[key]; old != nil {
		old.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), signInTimeout)
	s := &AppSignIn{cancel: cancel}
	c.signIns[key] = s
	c.host.RunAgentRPC(func() {
		defer cancel()
		app, err := c.signInApp(ctx, sid, in, words, s)
		if err != nil && ctx.Err() != nil {
			err = ErrAppSignInCancelled
		}
		c.host.PostUIUpdate(func() {
			if c.signIns[key] == s {
				delete(c.signIns, key)
			}
			if app.ID != "" {
				c.keepApp(sid, app)
			}
			onDone(err)
			c.host.InvalidateAllWindows()
		})
	})
}

func (c *BotsController) signInApp(ctx context.Context, sid string, in agentproto.BotAppSignInInput, words SignInWords, s *AppSignIn) (app agentproto.BotApp, err error) {
	rpc := func(method string, in, out any) error {
		ctx, cancel := context.WithTimeout(ctx, botAppTimeout)
		defer cancel()
		return c.host.CallServerNode(ctx, sid, method, in, out)
	}
	var back *signInListener
	if in.Token == "" {
		if back, err = listenForSignIn(words); err != nil {
			return app, err
		}
		defer func() { back.close(err == nil) }()
		in.RedirectURL = back.url
	}
	var page agentproto.BotAppSignIn
	if err = rpc("agent.apps.sign_in.start", in, &page); err != nil || page.URL == "" {
		return app, err
	}
	if err = back.expect(page.URL); err != nil {
		return app, err
	}
	c.host.PostUIUpdate(func() {
		s.URL = page.URL
		c.showSignInPage(s)
		c.host.InvalidateAllWindows()
	})
	res, err := back.wait(ctx)
	if err != nil {
		return app, err
	}
	c.host.PostUIUpdate(func() {
		s.Finishing = true
		if c.OnSignInDone != nil {
			c.OnSignInDone()
		}
		c.host.InvalidateAllWindows()
	})
	res.ID = page.ID
	err = rpc("agent.apps.sign_in.finish", res, &app)
	return app, err
}
