package limits

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// magpieManager is a Manager whose home has a Magpie at addr; an empty addr
// leaves it without one.
func magpieManager(t *testing.T, addr string) *Manager {
	t.Helper()
	home := t.TempDir()
	if addr != "" {
		dir := filepath.Join(home, ".config", "magpie")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "gateway.json"), []byte(`{"addr":"`+addr+`","pid":1,"version":"0.1.7105"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	return New(Options{HomeDir: home, Now: func() time.Time { return now }})
}

const magpieQuotas = `{"object":"list","data":[
 {"provider":"codex","name":"ChatGPT","kind":"subscription","plan":"pro","user":"me@example.com","pin":"codex/6e83aebddace9493","readAt":"2026-12-26T09:59:00Z",
  "windows":[{"name":"7 days","used":64,"resetsAt":"2026-12-30T00:00:00Z"},{"name":"Requests from magpie","used":0,"text":true}],
  "resets":{"count":2,"until":"2027-01-01T00:00:00Z"}},
 {"provider":"claude","name":"Claude","kind":"subscription","user":"me@example.com","pin":"claude/1","windows":[{"name":"5 hours","used":10},{"name":"7 days","used":20},{"name":"7 days · Fable","used":30}]},
 {"provider":"opencode-go","name":"OpenCode Go","kind":"plan","user":"Github","pin":"opencode-go/2","windows":[{"name":"5 hours","used":1},{"name":"7 days","used":2},{"name":"Month","used":3}]},
 {"provider":"mistral","name":"Mistral","kind":"plan","pin":"mistral/3","windows":[{"name":"Month","used":11.2,"amount":16.88,"limit":150,"unit":"USD"},{"name":"API · Month","used":0,"limit":14.99,"unit":"USD"}]},
 {"provider":"zcode","name":"ZCode","kind":"plan","user":"someone","pin":"zcode/4","windows":[{"name":"5 hours","used":5}],"resets":{"count":1,"until":"2027-01-01T00:00:00Z"}},
 {"provider":"deepseek","name":"DeepSeek","kind":"balance","pin":"deepseek/5","balance":"$12.30"},
 {"provider":"router","name":"Router","kind":"balance","pin":"router/6","balance":"24,260.92 credits"},
 {"provider":"apimart","name":"APIMart","kind":"balance","pin":"apimart/7","error":"no balance here"},
 {"provider":"kimi","name":"Kimi","kind":"plan","pin":"kimi/8","error":"sign in again"},
 {"provider":"nopin","name":"No pin","windows":[{"name":"Month","used":1}]}
]}`

func TestMagpieAccountsBecomeLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/magpie/quotas" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, magpieQuotas)
	}))
	defer srv.Close()
	list, errs := magpieManager(t, srv.Listener.Addr().String()).probeMagpieLimits(context.Background(), false)
	if len(errs) != 0 {
		t.Fatalf("errors = %v", errs)
	}
	got := map[string]kongproto.ProviderAccountLimits{}
	for _, a := range list {
		if a.SourceID != kongproto.SourceMagpie || a.SourceLabel != "Magpie" || a.Redeemable {
			t.Errorf("%s: source %q %q, redeemable %v", a.AccountKey, a.SourceID, a.SourceLabel, a.Redeemable)
		}
		got[a.AccountKey] = a
	}
	if len(got) != 8 {
		t.Fatalf("got %d accounts, want 8: %+v", len(got), list)
	}
	for key, want := range map[string][]kongproto.LimitWindow{
		"codex/6e83aebddace9493": {{ID: "7_days", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", WindowDurationMins: 10080, UsedPercent: 64, ResetsAt: "2026-12-30T00:00:00Z"}},
		"claude/1": {
			{ID: "five_hour", Kind: kongproto.LimitWindowSession, Label: "Session", WindowDurationMins: 300, UsedPercent: 10},
			{ID: "seven_day", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", WindowDurationMins: 10080, UsedPercent: 20},
			{ID: "seven_day_fable", Kind: kongproto.LimitWindowWeekly, Label: "Weekly · Fable", WindowDurationMins: 10080, UsedPercent: 30},
		},
		"opencode-go/2": {
			{ID: "go_rolling", Kind: kongproto.LimitWindowSession, Label: "Go · Session", WindowDurationMins: 300, UsedPercent: 1},
			{ID: "go_weekly", Kind: kongproto.LimitWindowWeekly, Label: "Go · Weekly", WindowDurationMins: 10080, UsedPercent: 2},
			{ID: "go_monthly", Kind: kongproto.LimitWindowMonthly, Label: "Go · Monthly", UsedPercent: 3},
		},
		"mistral/3": {
			{ID: "month", Kind: kongproto.LimitWindowMonthly, Label: "Monthly", UsedPercent: 11.2, Spend: &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "16.88", Limit: "150"}},
			{ID: "api_month", Kind: kongproto.LimitWindowMonthly, Label: "API · Monthly", Spend: &kongproto.SpendCap{Unit: kongproto.SpendUnitUsd, Used: "0", Limit: "14.99"}},
		},
	} {
		if !reflect.DeepEqual(got[key].Windows, want) {
			t.Errorf("%s windows = %+v, want %+v", key, got[key].Windows, want)
		}
	}
	// Kong reads ChatGPT itself: the email joins the two readings, and the
	// resets are spent there.
	if a := got["codex/6e83aebddace9493"]; a.Driver != kongproto.ProviderCodex || a.Email != "me@example.com" || a.ResetCredits != nil {
		t.Errorf("codex = %+v", a)
	}
	if a := got["opencode-go/2"]; a.Driver != kongproto.ProviderOpenCode || a.AccountName != "Github" || a.DriverName != "" {
		t.Errorf("opencode = %+v", a)
	}
	if a := got["zcode/4"]; a.Driver != "zcode" || a.DriverName != "ZCode" || a.AccountName != "someone" || a.ResetCredits == nil || a.ResetCredits.AvailableCount != 1 {
		t.Errorf("zcode = %+v", a)
	}
	if c := got["deepseek/5"].Credits; c == nil || c.Unit != kongproto.SpendUnitUsd || kongproto.FormatSpendAmount(c.Unit, c.Balance) != "$12.30" {
		t.Errorf("dollar balance = %+v", c)
	}
	if c := got["router/6"].Credits; c == nil || c.Unit != "" || kongproto.FormatCreditsBalance(c.Balance) != "24,260.92" {
		t.Errorf("credit balance = %+v", c)
	}
	if a := got["kimi/8"]; a.UnavailableReason != kongproto.UnavailableReasonProbeFailed || a.Message != "Magpie · Kimi: sign in again" {
		t.Errorf("failed plan = %+v", a)
	}
}

// A computer without a Magpie, or with one that is not running, has no such
// accounts and nothing to complain about. One that fails says so and keeps
// its last readings on show.
func TestMagpieLimitsWithoutAnAnswer(t *testing.T) {
	broken := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if broken {
			http.Error(w, `{"error":{"message":"busy"}}`, http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, magpieQuotas)
	}))
	addr := srv.Listener.Addr().String()
	ctx := context.Background()

	if list, errs := magpieManager(t, "").probeMagpieLimits(ctx, true); len(list)+len(errs) != 0 {
		t.Fatalf("no Magpie: %v %v", list, errs)
	}
	m := magpieManager(t, addr)
	if list, _ := m.probeMagpieLimits(ctx, true); len(list) != 8 {
		t.Fatalf("running: %d accounts", len(list))
	}
	broken = true
	if list, errs := m.probeMagpieLimits(ctx, true); len(list) != 8 || len(errs) != 1 || !strings.Contains(errs[0], "busy") {
		t.Fatalf("failing: %d accounts, errors %v", len(list), errs)
	}
	srv.Close()
	if list, errs := m.probeMagpieLimits(ctx, true); len(list)+len(errs) != 0 {
		t.Fatalf("stopped: %v %v", list, errs)
	}
}

func TestMagpieUsage(t *testing.T) {
	period, bucket, only := "", "day", ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		period = q.Get("period")
		q.Del("period")
		only = q.Encode()
		_, _ = io.WriteString(w, `{"calls":12,"errors":2,"input":100,"output":30,"cache_read":400,"cache_write":5,"cost":1.5,"unpriced":1,
		 "bucket":"`+bucket+`","series":[{"label":"25","time":"2026-12-25T00:00:00+09:00","calls":4,"cost":0.5},{"label":"26","time":"2026-12-26T00:00:00+09:00","calls":8,"errors":2,"cost":1}],
		 "providers":[{"id":"codex","name":"ChatGPT","calls":12,"cost":1.5}],
		 "agents":[{"id":"kong","name":"kong","calls":12,"cost":1.5}],
		 "models":[
		  {"id":"codex/gpt-6.2-sol @ a@example.com","provider":"codex","model":"gpt-6.2-sol","name":"GPT-6.2 Sol","sub":"ChatGPT · a@example.com","calls":2,"cost":0.5},
		  {"id":"google/models/gemini-4","provider":"google","model":"models/gemini-4","name":"models/gemini-4","sub":"Google Gemini","calls":1,"cost":0.7},
		  {"id":"codex/gpt-6.2-sol @ b@example.com","provider":"codex","model":"gpt-6.2-sol","name":"GPT-6.2 Sol","sub":"ChatGPT · b@example.com","calls":9,"cost":0.3}]}`)
	}))
	defer srv.Close()
	ctx := context.Background()
	// One that serves other computers too listens on every address.
	_, port, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	m := magpieManager(t, "[::]:"+port)
	got, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{SinceDay: "2026-12-20", UntilDay: "2026-12-26"})
	if err != nil {
		t.Fatal(err)
	}
	if period != "2026-12-20..2026-12-26" {
		t.Errorf("asked for %q", period)
	}
	if got.State != kongproto.MagpieRunning || got.Version != "0.1.7105" || got.Totals.Tokens() != 535 || got.Totals.Failed != 2 {
		t.Errorf("usage = %+v", got)
	}
	// A day is the one where the computer is.
	if got.Bucket != kongproto.MagpieBucketDay || len(got.Points) != 2 || got.Points[0].Start != "2026-12-25" || got.Points[1].Requests != 8 || got.Points[1].Failed != 2 {
		t.Errorf("points = %s %+v", got.Bucket, got.Points)
	}
	// A model is one row, whichever account served it, and names no account.
	if len(got.Models) != 2 || got.Models[0].ID != "codex/gpt-6.2-sol" || got.Models[0].Requests != 11 || got.Models[0].Provider != "ChatGPT" || got.Models[1].Name != "gemini-4" {
		t.Errorf("models = %+v", got.Models)
	}
	bucket = "hour"
	if got, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); err != nil || period != "last:24h" || got.Points[0].Start != "2026-12-24T15:00:00Z" {
		t.Errorf("hours asked for %q: %+v %v", period, got.Points, err)
	}
	for want, in := range map[string]kongproto.MagpieUsageInput{
		"": {Hours: 24}, "agent=kong": {Hours: 24, App: "kong"}, "provider=codex": {Hours: 24, Provider: "codex"},
		"model=models%2Fgemini-4&provider=google": {Hours: 24, Model: "google/models/gemini-4"},
	} {
		if _, err := m.MagpieUsage(ctx, in); err != nil || only != want {
			t.Errorf("%+v asked for %q, want %q: %v", in, only, want, err)
		}
	}
	if _, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{SinceDay: "all&x=1", UntilDay: "2026-12-26"}); err == nil {
		t.Error("a period that is no day was accepted")
	}
	if got, err := magpieManager(t, "").MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); err != nil || got.State != kongproto.MagpieMissing {
		t.Errorf("no Magpie: %+v %v", got, err)
	}
	bucket = `"` // no JSON any more
	if got, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); err != nil || got.State != kongproto.MagpieFailed || !strings.Contains(got.Problem, "could not be read") {
		t.Errorf("failed: %+v %v", got, err)
	}
	srv.Close()
	if got, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); err != nil || got.State != kongproto.MagpieStopped {
		t.Errorf("stopped: %+v %v", got, err)
	}
}

// fakeMagpie answers like a Magpie that asks for a key, when it has one.
type fakeMagpie struct {
	key  string
	keys []string // the ones it was given, page by page
}

func (f *fakeMagpie) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.keys = append(f.keys, r.URL.Path+" "+given)
	switch {
	case f.key != "" && given != f.key:
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"send an enabled gateway key as Authorization: Bearer <key> or x-api-key"}}`)
	case r.URL.Path == "/":
		_, _ = io.WriteString(w, `{"name":"magpie","version":"0.2.0","serves":"app"}`)
	case r.URL.Path == "/v1/magpie/quotas":
		_, _ = io.WriteString(w, magpieQuotas)
	default:
		_, _ = io.WriteString(w, `{"calls":3}`)
	}
}

func magpieServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// closedAddress is one where nothing answers.
func closedAddress(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.Listener.Addr().String()
}

// Nobody has to say where a Magpie is: it writes its address down, and else it
// is at its usual port. Whatever else is there is left alone.
func TestMagpieIsFound(t *testing.T) {
	ctx := context.Background()
	magpie := magpieServer(t, &fakeMagpie{})
	locked := magpieServer(t, &fakeMagpie{key: "gk-1"})
	website := magpieServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") }))
	login := magpieServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "who are you?", http.StatusUnauthorized) }))
	closed := closedAddress(t)
	for _, v := range []struct {
		name, written, guess string
		state                kongproto.MagpieState
		endpoint             string
	}{
		{"written down", magpie.Listener.Addr().String(), "http://" + closed, kongproto.MagpieRunning, magpie.URL},
		{"at the usual port", "", magpie.URL, kongproto.MagpieRunning, magpie.URL},
		{"an old note", closed, magpie.URL, kongproto.MagpieRunning, magpie.URL},
		{"not running", closed, "http://" + closed, kongproto.MagpieStopped, "http://" + closed},
		{"none", "", "http://" + closed, kongproto.MagpieMissing, ""},
		{"a website", "", website.URL, kongproto.MagpieMissing, ""},
		{"a program with a login", "", login.URL, kongproto.MagpieMissing, ""},
		{"not running, and a website", closed, website.URL, kongproto.MagpieStopped, "http://" + closed},
		{"one that asks for a key", "", locked.URL, kongproto.MagpieLocked, locked.URL},
	} {
		m := magpieManager(t, v.written)
		m.magpieGuess = v.guess
		got, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24})
		if err != nil || got.State != v.state || got.Endpoint != v.endpoint || got.Chosen || got.HasKey || got.Problem != "" {
			t.Errorf("%s: %+v %v", v.name, got, err)
		}
	}
	// One that was closed is on this computer all the same.
	m := magpieManager(t, "")
	dir := filepath.Join(m.homeDir, ".config", "magpie")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "providers.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); got.State != kongproto.MagpieStopped {
		t.Errorf("closed: %+v", got)
	}
}

// An address the user set is the only one Kong asks, and it says what is wrong
// with it.
func TestMagpieAtTheSetAddress(t *testing.T) {
	ctx := context.Background()
	found := &fakeMagpie{}
	near := magpieServer(t, found)
	far := &fakeMagpie{key: "gk-1"}
	srv := magpieServer(t, far)
	website := magpieServer(t, http.NotFoundHandler())
	set := MagpieSetting{}
	m := magpieManager(t, near.Listener.Addr().String())
	m.magpieSetting = func() MagpieSetting { return set }
	ask := func(s MagpieSetting) kongproto.MagpieUsage {
		t.Helper()
		set = s
		got, err := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := ask(MagpieSetting{}); got.State != kongproto.MagpieRunning || got.Endpoint != near.URL {
		t.Fatalf("found: %+v", got)
	}
	if list, _ := m.probeMagpieLimits(ctx, false); len(list) != 8 {
		t.Fatalf("found: %d accounts", len(list))
	}
	found.keys = nil

	if got := ask(MagpieSetting{Endpoint: "http://" + closedAddress(t)}); got.State != kongproto.MagpieStopped || !got.Chosen {
		t.Errorf("nothing there: %+v", got)
	}
	// Accounts of the address before do not stay on show.
	if list, errs := m.probeMagpieLimits(ctx, false); len(list)+len(errs) != 0 {
		t.Errorf("nothing there: %v %v", list, errs)
	}
	if got := ask(MagpieSetting{Endpoint: website.URL}); got.State != kongproto.MagpieOther || got.Endpoint != website.URL {
		t.Errorf("another program: %+v", got)
	}
	if got := ask(MagpieSetting{Endpoint: srv.URL}); got.State != kongproto.MagpieLocked || got.HasKey {
		t.Errorf("without its key: %+v", got)
	}
	if got := ask(MagpieSetting{Endpoint: srv.URL, Key: "gk-2"}); got.State != kongproto.MagpieLocked || !got.HasKey {
		t.Errorf("with another key: %+v", got)
	}
	got := ask(MagpieSetting{Endpoint: srv.URL, Key: "gk-1"})
	if got.State != kongproto.MagpieRunning || got.Version != "0.2.0" || got.Totals.Requests != 3 || !got.Chosen || !got.HasKey {
		t.Errorf("with its key: %+v", got)
	}
	if len(found.keys) != 0 {
		t.Errorf("the one on this computer was asked too: %v", found.keys)
	}
}

// A key is only sent to what said that it is a Magpie.
func TestMagpieKeyStaysWithMagpie(t *testing.T) {
	ctx := context.Background()
	seen := ""
	website := magpieServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen += r.Header.Get("Authorization")
		http.NotFound(w, r)
	}))
	magpie := &fakeMagpie{key: "gk-1"}
	srv := magpieServer(t, magpie)
	m := magpieManager(t, "")
	m.magpieSetting = func() MagpieSetting { return MagpieSetting{Key: "gk-1"} }
	m.magpieGuess = website.URL
	if got, _ := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); got.State != kongproto.MagpieMissing || seen != "" {
		t.Errorf("a website got %q: %+v", seen, got)
	}
	m.magpieGuess = srv.URL
	if got, _ := m.MagpieUsage(ctx, kongproto.MagpieUsageInput{Hours: 24}); got.State != kongproto.MagpieRunning {
		t.Errorf("with a key: %+v", got)
	}
	if want := []string{"/ ", "/ gk-1", "/v1/magpie/usage gk-1"}; !reflect.DeepEqual(magpie.keys, want) {
		t.Errorf("asked %q, want %q", magpie.keys, want)
	}
}
