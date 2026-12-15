//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// dispatchAppMethod serves the apps of this computer's bots.
func (s *Server) dispatchAppMethod(ctx context.Context, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	hub := s.agent.BotApps()
	switch method {
	case "agent.apps.list":
		apps, err := hub.List()
		if err != nil {
			return nil, mapAppError(err)
		}
		return marshalResp(agentproto.BotAppListResult{Apps: apps, Catalog: hub.Catalog()})
	case "agent.apps.search":
		return appCall(payload, func(in agentproto.BotAppSearchInput) (agentproto.BotAppSearchResult, error) {
			found, err := hub.Search(ctx, in.Query)
			// Kong's own list still helps when the registry does not answer.
			return agentproto.BotAppSearchResult{Found: found, RegistryFailed: err != nil}, nil
		})
	case "agent.apps.add":
		return appCall(payload, func(in agentproto.BotAppAddInput) (agentproto.BotApp, error) { return hub.Add(ctx, in) })
	case "agent.apps.update":
		return appCall(payload, hub.Update)
	case "agent.apps.remove":
		return appCall(payload, func(in agentproto.BotAppIDInput) (map[string]bool, error) {
			return map[string]bool{"ok": true}, hub.Remove(in.ID)
		})
	case "agent.apps.tools":
		return appCall(payload, func(in agentproto.BotAppIDInput) (agentproto.BotAppToolsResult, error) {
			tools, err := hub.Tools(ctx, in.ID, in.AccountID)
			for i := range tools {
				tools[i].InputSchema = nil
			}
			return agentproto.BotAppToolsResult{Tools: tools}, err
		})
	case "agent.apps.accounts.save":
		return appCall(payload, hub.SaveAccount)
	case "agent.apps.accounts.remove":
		return appCall(payload, func(in agentproto.BotAppAccountInput) (agentproto.BotApp, error) {
			return hub.RemoveAccount(in.AppID, in.AccountID)
		})
	case "agent.apps.sign_in.start":
		return appCall(payload, func(in agentproto.BotAppSignInInput) (agentproto.BotAppSignIn, error) {
			res, err := hub.StartSignIn(ctx, in)
			if err == nil && res.URL == "" {
				s.botAppSignedIn(in.AppID)
			}
			return res, err
		})
	case "agent.apps.sign_in.finish":
		return appCall(payload, func(in agentproto.BotAppSignInResult) (agentproto.BotApp, error) {
			a, err := hub.FinishSignIn(ctx, in)
			if err == nil {
				s.botAppSignedIn(a.ID)
			}
			return a, err
		})
	}
	return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown method "+method)
}

// botAppSignedIn lets the bots that wait for an app go on.
func (s *Server) botAppSignedIn(appID string) {
	apps, err := s.agent.BotApps().List()
	if err != nil {
		return
	}
	if a, ok := agentproto.FindBotApp(apps, appID); ok {
		s.agent.BotAppSignedIn(context.Background(), a)
	}
}

func appCall[In, Out any](payload json.RawMessage, fn func(In) (Out, error)) (json.RawMessage, *kongproto.APIError) {
	var in In
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
	}
	out, err := fn(in)
	if err != nil {
		return nil, mapAppError(err)
	}
	return marshalResp(out)
}

// mapAppError keeps the reason alone: the user reads it on the app's page.
func mapAppError(err error) *kongproto.APIError {
	var invalid *agentproto.BotInvalidError
	var needs *agentproto.BotAppNeedsSignInError
	switch {
	case errors.Is(err, agentproto.ErrBotAppNotFound):
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, err.Error())
	case errors.As(err, &invalid):
		return kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, sentence(invalid.Reason))
	case errors.As(err, &needs):
		return kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, needs.Name+" needs you to sign in")
	}
	return mapAgentError(err)
}

func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
