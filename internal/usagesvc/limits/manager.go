package limits

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// Options configures live provider quota probing and reset-credit redemption.
type Options struct {
	HostID            string
	HomeDir           string
	Env               map[string]string
	Now               func() time.Time
	HTTPClient        *http.Client
	AllowNetworkFetch bool

	ClaudeBin         string
	ClaudeBinResolver func(context.Context) string
	GrokBin           string
	GrokBinResolver   func(context.Context) string

	CodexLimitsProvider func(context.Context, bool) []kongproto.ProviderAccountLimits
	CodexRedeemFunc     func(context.Context, string) (string, error)
	CursorLimitsProbe   func(context.Context, bool) []kongproto.ProviderAccountLimits
	OpenCodeDataDirs    func() []string
	MagpieSetting       func() MagpieSetting
}

// MagpieSetting is what a user set for this computer's Magpie: its address,
// empty to let Kong find it, and the gateway key it asks for.
type MagpieSetting struct{ Endpoint, Key string }

type grokQuotaState struct {
	refreshMu       sync.Mutex
	lastLimits      []kongproto.ProviderAccountLimits
	limitsAt        time.Time
	memToken        *grokCachedToken
	failedRefreshFP string
}

type claudeQuotaState struct {
	lastLimits        []kongproto.ProviderAccountLimits
	limitsAt          time.Time
	probedCLIVer      string
	pendingRedeemReqs map[string]string // creditID -> idempotent request_id across unsettled failures
}

type openCodeQuotaState struct {
	lastLimits []kongproto.ProviderAccountLimits
	limitsAt   time.Time
}

type magpieQuotaState struct {
	lastLimits []kongproto.ProviderAccountLimits
	limitsAt   time.Time
	setting    MagpieSetting // the one they were read with
}

// Manager probes live provider quota windows and redeems reset credits.
type Manager struct {
	hostID              string
	homeDir             string
	env                 map[string]string
	httpClient          *http.Client
	allowNetworkFetch   bool
	claudeBin           string
	claudeBinResolver   func(context.Context) string
	grokBin             string
	grokBinResolver     func(context.Context) string
	now                 func() time.Time
	codexLimitsProvider func(context.Context, bool) []kongproto.ProviderAccountLimits
	codexRedeemFunc     func(context.Context, string) (string, error)
	cursorLimitsProbe   func(context.Context, bool) []kongproto.ProviderAccountLimits
	openCodeDataDirsFn  func() []string
	magpieSetting       func() MagpieSetting
	magpieGuess         string // where a Magpie may be that wrote no address down

	mu       sync.Mutex
	redeemMu sync.Mutex
	claude   claudeQuotaState
	grok     grokQuotaState
	openCode openCodeQuotaState
	magpie   magpieQuotaState
	recent   []kongproto.ProviderAccountLimits // last good reading of each account
}

// New constructs a quota limits Manager.
func New(opts Options) *Manager {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	hostID := strings.TrimSpace(opts.HostID)
	if hostID == "" {
		hostID, _ = os.Hostname()
	}
	if hostID == "" {
		hostID = "local"
	}
	m := &Manager{
		hostID:              hostID,
		homeDir:             home,
		env:                 maps.Clone(opts.Env),
		httpClient:          opts.HTTPClient,
		allowNetworkFetch:   opts.AllowNetworkFetch,
		claudeBin:           strings.TrimSpace(opts.ClaudeBin),
		claudeBinResolver:   opts.ClaudeBinResolver,
		grokBin:             strings.TrimSpace(opts.GrokBin),
		grokBinResolver:     opts.GrokBinResolver,
		now:                 nowFn,
		codexLimitsProvider: opts.CodexLimitsProvider,
		codexRedeemFunc:     opts.CodexRedeemFunc,
		cursorLimitsProbe:   opts.CursorLimitsProbe,
		openCodeDataDirsFn:  opts.OpenCodeDataDirs,
		magpieSetting:       opts.MagpieSetting,
	}
	if m.magpieSetting == nil {
		m.magpieSetting = func() MagpieSetting { return MagpieSetting{} }
	}
	if opts.AllowNetworkFetch && m.getenv("MAGPIE_USAGE_DISABLE") != "1" {
		m.magpieGuess = kongproto.MagpieDefaultEndpoint
	}
	return m
}

// CachedLimits returns already-cached quota limits without performing network or CLI probes.
func (m *Manager) CachedLimits() []kongproto.ProviderAccountLimits {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []kongproto.ProviderAccountLimits
	for _, list := range [][]kongproto.ProviderAccountLimits{
		m.claude.lastLimits,
		m.grok.lastLimits,
		m.openCode.lastLimits,
		m.magpie.lastLimits,
	} {
		for _, a := range list {
			if a.Driver != "" {
				out = append(out, kongproto.CloneProviderAccountLimit(a))
			}
		}
	}
	return out
}

// Limits returns live quota limits for all configured providers on this host,
// and for the accounts its Magpie holds.
func (m *Manager) Limits(ctx context.Context, refresh bool) kongproto.LimitsSnapshot {
	now := m.now().UTC().Format(time.RFC3339Nano)
	probeCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	var (
		codexAccounts    []kongproto.ProviderAccountLimits
		claudeAccounts   []kongproto.ProviderAccountLimits
		cursorAccounts   []kongproto.ProviderAccountLimits
		grokAccounts     []kongproto.ProviderAccountLimits
		openCodeAccounts []kongproto.ProviderAccountLimits
		magpieAccounts   []kongproto.ProviderAccountLimits
		magpieErrors     []string
	)
	var wg sync.WaitGroup

	wg.Add(6)
	go func() {
		defer wg.Done()
		if m.codexLimitsProvider != nil {
			codexAccounts = m.codexLimitsProvider(probeCtx, refresh)
			needsFallback := false
			for _, acc := range codexAccounts {
				if acc.Driver == kongproto.ProviderCodex &&
					(acc.UnavailableReason == "probeFailed" || acc.UnavailableReason == "unavailable") &&
					len(acc.Windows) == 0 && !kongproto.HasDisplayableCredits(acc.Credits) {
					needsFallback = true
					break
				}
			}
			if needsFallback {
				codexAccounts = applyCodexRolloutFallback(codexAccounts, m.readFallbackCodexRolloutLimits(), m.now().UTC())
			}
		} else {
			codexAccounts = m.readFallbackCodexRolloutLimits()
		}
	}()
	go func() {
		defer wg.Done()
		claudeAccounts = m.probeClaudeLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		if m.cursorLimitsProbe != nil {
			cursorAccounts = m.cursorLimitsProbe(probeCtx, refresh)
		}
	}()
	go func() {
		defer wg.Done()
		grokAccounts = m.probeGrokLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		openCodeAccounts = m.probeOpenCodeGoLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		magpieAccounts, magpieErrors = m.probeMagpieLimits(probeCtx, refresh)
	}()
	wg.Wait()

	var accounts []kongproto.ProviderAccountLimits
	for _, list := range [][]kongproto.ProviderAccountLimits{
		codexAccounts, claudeAccounts, grokAccounts, cursorAccounts, openCodeAccounts, magpieAccounts,
	} {
		for _, a := range list {
			if a.Driver != "" {
				accounts = append(accounts, a)
			}
		}
	}
	return kongproto.LimitsSnapshot{
		HostID:       m.hostID,
		ReadAt:       now,
		Accounts:     kongproto.JoinAccountReadings(m.keepRecentReadings(accounts)),
		SourceErrors: magpieErrors,
	}
}

// lastGoodReadingTTL bounds how long a reading stands in for failing probes.
const lastGoodReadingTTL = 30 * time.Minute

// keepRecentReadings stops a passing probe failure from blanking an account:
// its last good reading stands in until that reading is too old to trust.
func (m *Manager) keepRecentReadings(accounts []kongproto.ProviderAccountLimits) []kongproto.ProviderAccountLimits {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := m.now().Add(-lastGoodReadingTTL)
	var usable []kongproto.ProviderAccountLimits
	for _, a := range m.recent {
		if at, err := time.Parse(time.RFC3339, a.CheckedAt); err == nil && at.After(cutoff) {
			usable = append(usable, a)
		}
	}
	out := keepLastGoodReadings(usable, accounts)
	m.recent = nil
	for _, a := range out {
		if a.UnavailableReason == "" {
			m.recent = append(m.recent, kongproto.CloneProviderAccountLimit(a))
		}
	}
	return out
}

// keepLastGoodReadings puts an account's last good reading in the place of a
// failed one.
func keepLastGoodReadings(prev, next []kongproto.ProviderAccountLimits) []kongproto.ProviderAccountLimits {
	if len(prev) == 0 {
		return next
	}
	out := slices.Clone(next)
	for i, cur := range out {
		if cur.UnavailableReason != kongproto.UnavailableReasonProbeFailed {
			continue
		}
		if cur.SourceID == "" && cur.Email == "" && cur.WorkspaceID == "" && cur.WorkspaceName == "" {
			continue
		}
		for _, p := range prev {
			if p.SourceID == cur.SourceID &&
				(cur.SourceID == "" || p.AccountKey == cur.AccountKey) &&
				p.Driver == cur.Driver &&
				p.Email == cur.Email &&
				p.WorkspaceID == cur.WorkspaceID &&
				p.WorkspaceName == cur.WorkspaceName &&
				p.UnavailableReason == "" &&
				(len(p.Windows) > 0 || kongproto.HasDisplayableCredits(p.Credits)) {
				out[i] = p
				break
			}
		}
	}
	return out
}

// ConsumeResetCredit redeems a rate-limit reset credit of an account that an
// agent on this host is signed in to.
func (m *Manager) ConsumeResetCredit(ctx context.Context, in kongproto.ConsumeResetCreditInput) (kongproto.ConsumeResetCreditResult, error) {
	m.redeemMu.Lock()
	defer m.redeemMu.Unlock()

	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		reqID = hex.EncodeToString(b[:])
	}
	switch in.Driver {
	case kongproto.ProviderCodex:
		if m.codexRedeemFunc == nil {
			return kongproto.ConsumeResetCreditResult{}, errors.New("Codex reset credit redemption is unavailable.")
		}
		outcome, err := m.codexRedeemFunc(ctx, reqID)
		if err != nil {
			return kongproto.ConsumeResetCreditResult{}, err
		}
		return kongproto.ConsumeResetCreditResult{Outcome: outcome}, nil
	case kongproto.ProviderClaude:
		return m.consumeClaudeResetCredit(ctx, in.CreditID, reqID)
	default:
		return kongproto.ConsumeResetCreditResult{}, fmt.Errorf("reset credits are not supported for %s", in.Driver)
	}
}

func (m *Manager) getenv(key string) string {
	if m.env != nil {
		return strings.TrimSpace(m.env[key])
	}
	return strings.TrimSpace(os.Getenv(key))
}

func (m *Manager) expandPath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	if s == "~" {
		return m.homeDir
	}
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, "~\\") {
		return filepath.Join(m.homeDir, s[2:])
	}
	return filepath.Clean(s)
}

func (m *Manager) openCodeDataDirs() []string {
	if m.openCodeDataDirsFn != nil {
		return m.openCodeDataDirsFn()
	}
	raw := strings.TrimSpace(m.getenv("OPENCODE_DATA_DIR"))
	if strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return nil
	}
	var candidates []string
	if raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if p := m.expandPath(part); p != "" {
				candidates = append(candidates, p)
			}
		}
	} else {
		dataHome := strings.TrimSpace(m.getenv("XDG_DATA_HOME"))
		if dataHome == "" || !filepath.IsAbs(dataHome) {
			dataHome = filepath.Join(m.homeDir, ".local", "share")
		} else {
			dataHome = filepath.Clean(dataHome)
		}
		candidates = append(candidates, filepath.Join(dataHome, "opencode"))
	}
	return candidates
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeISOUTC(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC().Format(time.RFC3339)
	}
	return ""
}

func optFloat64(raw any) *float64 {
	switch v := raw.(type) {
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			cp := v
			return &cp
		}
	case json.Number:
		if f, err := v.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return &f
		}
	}
	return nil
}

func strictInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, false
		}
		return int64(v), true
	case int64:
		if v < 0 {
			return 0, false
		}
		return v, true
	case json.Number:
		if n, err := v.Int64(); err == nil && n >= 0 {
			return n, true
		}
		if f, err := v.Float64(); err == nil && f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(f), true
		}
	}
	return 0, false
}
