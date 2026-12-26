package limits

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
)

const (
	// magpieAnswerTime is how long a Magpie may take: it asks the providers for
	// quotas older than a minute before it answers.
	magpieAnswerTime = 20 * time.Second
	// magpieGreetTime is how long it may take to say that it is one, and
	// magpieGuessTime the same where nothing says that there is one.
	magpieGreetTime = 5 * time.Second
	magpieGuessTime = time.Second
)

var (
	errMagpieMissing = errors.New("There is no Magpie on this computer.")
	errMagpieStopped = errors.New("Magpie is not running.")
	errMagpieOther   = errors.New("Another program answers at Magpie's address.")
	errMagpieLocked  = errors.New("Magpie asks for a gateway key.")
)

// magpieStateOf is the state an error of askMagpie stands for.
func magpieStateOf(err error) kongproto.MagpieState {
	switch {
	case err == nil:
		return kongproto.MagpieRunning
	case errors.Is(err, errMagpieMissing):
		return kongproto.MagpieMissing
	case errors.Is(err, errMagpieStopped):
		return kongproto.MagpieStopped
	case errors.Is(err, errMagpieOther):
		return kongproto.MagpieOther
	case errors.Is(err, errMagpieLocked):
		return kongproto.MagpieLocked
	}
	return kongproto.MagpieFailed
}

// magpiePlace is where a Magpie is asked.
type magpiePlace struct {
	base    string // like http://127.0.0.1:3425
	version string // empty until it said that it is a Magpie
	key     string
	guessed bool // nothing says that one is there
}

// writtenMagpie is the address a Magpie writes down while it serves, whatever
// its port, and whether this computer has a Magpie at all.
func (m *Manager) writtenMagpie() (at magpiePlace, installed bool) {
	dir := filepath.Join(m.homeDir, ".config", "magpie")
	raw, err := os.ReadFile(filepath.Join(dir, "gateway.json"))
	if err != nil {
		_, err := os.Stat(filepath.Join(dir, "providers.json"))
		return at, err == nil
	}
	var gateway struct {
		Addr    string `json:"addr"`
		Version string `json:"version"`
	}
	_ = json.Unmarshal(raw, &gateway)
	host, port, err := net.SplitHostPort(gateway.Addr)
	if err != nil {
		return at, true
	}
	// One that serves other computers too listens on every address.
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return magpiePlace{base: "http://" + net.JoinHostPort(host, port), version: gateway.Version}, true
}

// askMagpie reads one page of the API of this computer's Magpie into out. An
// address the user set is the only one that counts. Without one, it is where
// the Magpie says it is, or else at the port it has by default.
func (m *Manager) askMagpie(ctx context.Context, set MagpieSetting, path string, query url.Values, out any) (magpiePlace, error) {
	if set.Endpoint != "" {
		at := magpiePlace{base: set.Endpoint, key: set.Key}
		err := m.askMagpieAt(ctx, &at, path, query, out)
		return at, err
	}
	none := errMagpieMissing
	written, installed := m.writtenMagpie()
	written.key = set.Key
	if installed {
		none = errMagpieStopped
	}
	if written.base != "" {
		if err := m.askMagpieAt(ctx, &written, path, query, out); !errors.Is(err, errMagpieStopped) {
			return written, err
		}
	}
	if m.magpieGuess != "" && m.magpieGuess != written.base {
		at := magpiePlace{base: m.magpieGuess, key: set.Key, guessed: true}
		if err := m.askMagpieAt(ctx, &at, path, query, out); !at.guessed {
			return at, err
		}
	}
	return written, none
}

// askMagpieAt asks at one place, after what is there said that it is a Magpie.
func (m *Manager) askMagpieAt(ctx context.Context, at *magpiePlace, path string, query url.Values, out any) error {
	if at.version == "" {
		greeting := *at
		wait := magpieGreetTime
		if at.guessed {
			// The key is for a Magpie, not for whatever has its port.
			greeting.key, wait = "", magpieGuessTime
		}
		var said struct{ Name, Version string }
		err := m.readMagpie(ctx, greeting, "/", wait, &said)
		if errors.Is(err, errMagpieLocked) && at.guessed {
			at.guessed = false // its own words, see readMagpie
			if at.key == "" {
				return err
			}
			err = m.readMagpie(ctx, *at, "/", magpieGreetTime, &said)
		}
		if err != nil {
			return err
		}
		if said.Name != "magpie" {
			return errMagpieOther
		}
		at.version, at.guessed = said.Version, false
	}
	return m.readMagpie(ctx, *at, "/v1/magpie/"+path+"?"+query.Encode(), magpieAnswerTime, out)
}

func (m *Manager) readMagpie(ctx context.Context, at magpiePlace, page string, wait time.Duration, out any) error {
	greeting := page == "/"
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at.base+page, nil)
	if err != nil {
		return err
	}
	if at.key != "" {
		req.Header.Set("Authorization", "Bearer "+at.key)
	}
	client := m.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if op := (*net.OpError)(nil); errors.As(err, &op) && op.Op == "dial" {
			return errMagpieStopped
		}
		return fmt.Errorf("Magpie did not answer: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("Magpie did not answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var said struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &said)
		switch {
		// Another program at a guessed address may want a login as well.
		case resp.StatusCode == http.StatusUnauthorized && (!at.guessed || strings.Contains(said.Error.Message, "gateway key")),
			resp.StatusCode == http.StatusForbidden && at.key == "" && !at.guessed:
			return errMagpieLocked
		case greeting && resp.StatusCode < http.StatusInternalServerError:
			return errMagpieOther
		}
		return fmt.Errorf("Magpie refused the request: %s", cmp.Or(said.Error.Message, resp.Status))
	}
	if err := json.Unmarshal(body, out); err != nil {
		if greeting {
			return errMagpieOther
		}
		return fmt.Errorf("Magpie's answer could not be read: %w", err)
	}
	return nil
}

type magpieWindow struct {
	Name     string  `json:"name"`
	Used     float64 `json:"used"`
	ResetsAt string  `json:"resetsAt"`
	Amount   float64 `json:"amount"`
	Limit    float64 `json:"limit"`
	Unit     string  `json:"unit"`
	Text     bool    `json:"text"` // a remark, not a quota
}

type magpieAccount struct {
	Provider string         `json:"provider"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"` // "subscription", "plan" or "balance"
	Plan     string         `json:"plan"`
	User     string         `json:"user"`
	Pin      string         `json:"pin"` // the same on every computer
	Windows  []magpieWindow `json:"windows"`
	Balance  string         `json:"balance"`
	ReadAt   string         `json:"readAt"`
	Error    string         `json:"error"`
	Resets   *struct {
		Count int    `json:"count"`
		Until string `json:"until"`
	} `json:"resets"`
}

// probeMagpieLimits reads the accounts the computer's Magpie holds. There are
// none while Kong cannot get at it; the Magpie tab says why.
func (m *Manager) probeMagpieLimits(ctx context.Context, refresh bool) ([]kongproto.ProviderAccountLimits, []string) {
	now, set := m.now(), m.magpieSetting()
	m.mu.Lock()
	if m.magpie.setting != set {
		m.magpie = magpieQuotaState{setting: set}
	}
	if !refresh && !m.magpie.limitsAt.IsZero() && now.Sub(m.magpie.limitsAt) < 60*time.Second {
		defer m.mu.Unlock()
		return kongproto.CloneProviderAccountLimits(m.magpie.lastLimits), nil
	}
	m.mu.Unlock()

	var page struct {
		Data []magpieAccount `json:"data"`
	}
	if _, err := m.askMagpie(ctx, set, "quotas", nil, &page); magpieStateOf(err) == kongproto.MagpieFailed {
		m.mu.Lock()
		defer m.mu.Unlock()
		return kongproto.CloneProviderAccountLimits(m.magpie.lastLimits), []string{err.Error()}
	} else if err != nil {
		m.keepMagpieLimits(set, nil, time.Time{})
		return nil, nil
	}
	var out []kongproto.ProviderAccountLimits
	for _, a := range page.Data {
		if lim, ok := a.limits(now); ok {
			out = append(out, lim)
		}
	}
	m.keepMagpieLimits(set, out, now)
	return kongproto.CloneProviderAccountLimits(out), nil
}

func (m *Manager) keepMagpieLimits(set MagpieSetting, list []kongproto.ProviderAccountLimits, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.magpie.setting == set { // else they are from an address of before
		m.magpie.lastLimits, m.magpie.limitsAt = list, at
	}
}

// limits is the account as Kong shows it, false when there is nothing to show.
func (a magpieAccount) limits(now time.Time) (kongproto.ProviderAccountLimits, bool) {
	out := kongproto.ProviderAccountLimits{
		Driver:      kongproto.ProviderKind(a.Provider),
		AccountKey:  a.Pin,
		PlanType:    a.Plan,
		CheckedAt:   cmp.Or(normalizeISOUTC(a.ReadAt), now.UTC().Format(time.RFC3339)),
		SourceID:    kongproto.SourceMagpie,
		SourceLabel: "Magpie",
	}
	if a.Provider == "" || a.Pin == "" {
		return out, false
	}
	switch a.Provider {
	case "codex", "claude", "cursor", "antigravity":
		// Kong reads these itself where an agent is signed in: the email says
		// that it is the same account, and the resets are spent there.
		out.Email = kongproto.ValidEmailAddress(a.User)
	case "opencode-go":
		out.Driver = kongproto.ProviderOpenCode
	default:
		out.DriverName = a.Name
	}
	if out.Email == "" {
		out.AccountName = a.User
		if a.Resets != nil && a.Resets.Count > 0 {
			out.ResetCredits = &kongproto.ResetCredits{AvailableCount: a.Resets.Count, NextExpiresAt: normalizeISOUTC(a.Resets.Until)}
		}
	}
	for _, w := range a.Windows {
		if !w.Text {
			out.Windows = append(out.Windows, w.limit(out.Driver))
		}
	}
	out.Credits = magpieBalance(a.Balance)
	if len(out.Windows) > 0 || kongproto.HasDisplayableCredits(out.Credits) {
		return out, true
	}
	// Many keys have no balance to read; that is no failure to report.
	if a.Error == "" || a.Kind == "balance" {
		return out, false
	}
	out.UnavailableReason = kongproto.UnavailableReasonProbeFailed
	out.Message = "Magpie · " + a.Name + ": " + a.Error
	return out, true
}

var (
	magpieSpanRE    = regexp.MustCompile(`^(\d+) (hour|day)s?$`)
	magpieSlugRE    = regexp.MustCompile(`[^a-z0-9]+`)
	magpieBalanceRE = regexp.MustCompile(`^(\$)?(-?[\d,]+(?:\.\d+)?)(?: credits?)?$`)
)

// magpieSpan reads how long a window named like "5 hours", "7 days" or "Month"
// is. A name that says no length is a window of its own kind.
func magpieSpan(name string) (kind kongproto.LimitWindowKind, label string, mins int64) {
	const day = 24 * 60
	switch strings.ToLower(name) {
	case "day", "daily":
		return kongproto.LimitWindowDaily, "Daily", day
	case "week", "weekly":
		return kongproto.LimitWindowWeekly, "Weekly", 7 * day
	case "month", "monthly":
		return kongproto.LimitWindowMonthly, "Monthly", 0
	}
	span := magpieSpanRE.FindStringSubmatch(strings.ToLower(name))
	if span == nil {
		return kongproto.LimitWindowOther, name, 0
	}
	n, _ := strconv.ParseInt(span[1], 10, 32)
	switch {
	case span[2] == "hour":
		return kongproto.LimitWindowSession, "Session", n * 60
	case n == 1:
		return kongproto.LimitWindowDaily, "Daily", day
	case n == 7:
		return kongproto.LimitWindowWeekly, "Weekly", 7 * day
	case n >= 28 && n <= 31:
		return kongproto.LimitWindowMonthly, "Monthly", n * day
	}
	return kongproto.LimitWindowOther, name, n * day
}

func (w magpieWindow) limit(driver kongproto.ProviderKind) kongproto.LimitWindow {
	slug := func(s string) string {
		return strings.Trim(magpieSlugRE.ReplaceAllString(strings.ToLower(s), "_"), "_")
	}
	id := slug(w.Name)
	kind, label, mins := magpieSpan(w.Name)
	// "7 days · Fable" and "API · Month" are a part of the plan.
	part := ""
	if before, after, ok := strings.Cut(w.Name, " · "); ok {
		var span string
		if kind, span, mins = magpieSpan(before); kind != kongproto.LimitWindowOther {
			part, label = after, span+" · "+after
		} else if kind, span, mins = magpieSpan(after); kind != kongproto.LimitWindowOther {
			part, label = before, before+" · "+span
		}
	}
	// The names Kong's own readings of these providers use.
	own := map[kongproto.ProviderKind]map[kongproto.LimitWindowKind]string{
		kongproto.ProviderClaude:   {kongproto.LimitWindowSession: "five_hour", kongproto.LimitWindowWeekly: "seven_day"},
		kongproto.ProviderOpenCode: {kongproto.LimitWindowSession: "go_rolling", kongproto.LimitWindowWeekly: "go_weekly", kongproto.LimitWindowMonthly: "go_monthly"},
	}
	if name := own[driver][kind]; name != "" {
		id = name
		if part != "" {
			id += "_" + slug(part)
		}
	}
	if driver == kongproto.ProviderOpenCode {
		label = "Go · " + label
	}
	out := kongproto.LimitWindow{
		ID: id, Kind: kind, Label: label, WindowDurationMins: mins,
		UsedPercent: kongproto.ClampPercent(w.Used),
		ResetsAt:    normalizeISOUTC(w.ResetsAt),
	}
	if unit := magpieUnit(w.Unit); unit != "" && w.Limit > 0 {
		out.Spend = &kongproto.SpendCap{Unit: unit, Used: magpieAmount(w.Amount), Limit: magpieAmount(w.Limit)}
	}
	return out
}

func magpieUnit(unit string) kongproto.SpendUnit {
	switch strings.ToLower(unit) {
	case "usd":
		return kongproto.SpendUnitUsd
	case "credit", "credits":
		return kongproto.SpendUnitCredit
	}
	return ""
}

func magpieAmount(v float64) string { return strconv.FormatFloat(max(0, v), 'f', -1, 64) }

// magpieBalance reads "$12.30" or "24260.92 credits".
func magpieBalance(text string) *kongproto.AccountCredits {
	found := magpieBalanceRE.FindStringSubmatch(strings.TrimSpace(text))
	if found == nil {
		return nil
	}
	out := &kongproto.AccountCredits{Balance: kongproto.NormalizeCreditsBalance(strings.ReplaceAll(found[2], ",", ""))}
	if found[1] != "" {
		out.Unit = kongproto.SpendUnitUsd
	}
	return out
}

type magpieCounts struct {
	Calls      int64   `json:"calls"`
	Errors     int64   `json:"errors"`
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
	Cost       float64 `json:"cost"`
	Unpriced   int64   `json:"unpriced"`
}

func (c magpieCounts) totals() kongproto.MagpieTotals {
	return kongproto.MagpieTotals{
		Requests: c.Calls, Failed: c.Errors, InputTokens: c.Input, CachedInputTokens: c.CacheRead,
		CacheWriteTokens: c.CacheWrite, OutputTokens: c.Output, CostUSD: c.Cost, Unpriced: c.Unpriced,
	}
}

type magpieRow struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Sub      string `json:"sub"` // a model's provider, and the account that served it
	magpieCounts
}

type magpiePoint struct {
	Time string `json:"time"`
	magpieCounts
}

func (pt magpiePoint) usage(bucket kongproto.MagpieBucket) (kongproto.MagpieUsagePoint, bool) {
	at, err := time.Parse(time.RFC3339, pt.Time)
	start := at.Format(time.DateOnly)
	if bucket == kongproto.MagpieBucketHour {
		start = at.UTC().Format(time.RFC3339)
	}
	return kongproto.MagpieUsagePoint{Start: start, MagpieTotals: pt.totals()}, err == nil
}

func (r magpieRow) usage() kongproto.MagpieUsageRow {
	return kongproto.MagpieUsageRow{ID: r.ID, Name: cmp.Or(r.Name, r.ID), MagpieTotals: r.totals()}
}

// MagpieUsage reads what went through this computer's Magpie in a period.
func (m *Manager) MagpieUsage(ctx context.Context, in kongproto.MagpieUsageInput) (kongproto.MagpieUsage, error) {
	period := fmt.Sprintf("last:%dh", in.Hours)
	if in.Hours <= 0 {
		for _, day := range []string{in.SinceDay, in.UntilDay} {
			if _, err := time.Parse(time.DateOnly, day); err != nil {
				return kongproto.MagpieUsage{}, fmt.Errorf("a period needs hours, or sinceDay and untilDay as YYYY-MM-DD: %w", err)
			}
		}
		period = in.SinceDay + ".." + in.UntilDay
	}
	query := url.Values{"period": {period}}
	if in.App != "" {
		query.Set("agent", in.App)
	}
	if in.Provider != "" {
		query.Set("provider", in.Provider)
	}
	if provider, model, ok := strings.Cut(in.Model, "/"); ok {
		query.Set("provider", provider)
		query.Set("model", model)
	}
	var page struct {
		magpieCounts
		Bucket    kongproto.MagpieBucket `json:"bucket"`
		Series    []magpiePoint          `json:"series"`
		Models    []magpieRow            `json:"models"`
		Providers []magpieRow            `json:"providers"`
		Agents    []magpieRow            `json:"agents"`
	}
	set := m.magpieSetting()
	at, err := m.askMagpie(ctx, set, "usage", query, &page)
	about := kongproto.MagpieUsage{
		State: magpieStateOf(err), Endpoint: at.base, Chosen: set.Endpoint != "", HasKey: set.Key != "", Version: at.version,
	}
	if err != nil {
		if about.State == kongproto.MagpieFailed {
			about.Problem = err.Error()
		}
		return about, nil
	}
	usage := kongproto.MagpieUsage{Totals: page.totals(), Bucket: page.Bucket}
	for _, pt := range page.Series {
		if point, ok := pt.usage(page.Bucket); ok {
			usage.Points = append(usage.Points, point)
		}
	}
	for _, r := range page.Providers {
		usage.Providers = append(usage.Providers, r.usage())
	}
	for _, r := range page.Models {
		if r.Calls == 0 {
			continue // only tried on the way to another one
		}
		row := r.usage()
		// Magpie lists a model once per account; the row here is for all.
		provider, _, _ := strings.Cut(r.Sub, " · ")
		row.ID, row.Provider = r.Provider+"/"+r.Model, cmp.Or(provider, r.Provider)
		row.Name = strings.TrimPrefix(cmp.Or(r.Name, r.Model), "models/")
		usage.Models = append(usage.Models, row)
	}
	for _, r := range page.Agents {
		usage.Apps = append(usage.Apps, r.usage())
	}
	usage = kongproto.MergeMagpieUsage([]kongproto.MagpieUsage{usage})
	usage.State, usage.Endpoint, usage.Chosen, usage.HasKey, usage.Version = about.State, about.Endpoint, about.Chosen, about.HasKey, about.Version
	return usage, nil
}
