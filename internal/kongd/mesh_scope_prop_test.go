//go:build !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"kong/internal/applecloud"

	"pgregory.net/rapid"
)

// Oracle for this file: an Apple Account is a small integer. Each account owns
// two scope strings that no other account shares: the current CloudKit form
// and the legacy ubiquity form. Whether two observations belong to the same
// account is decided by comparing the integers, never by comparing strings the
// way the product code does.

type propScopeForm int

const (
	propScopeFormCurrent     propScopeForm = iota // status reports (current, legacy)
	propScopeFormCurrentOnly                      // status reports (current, "")
	propScopeFormLegacyOnly                       // pre-migration status reports (legacy, "")
)

func propAccountCurrentScope(account int) string { return fmt.Sprintf("ck-acct-%d", account) }
func propAccountLegacyScope(account int) string  { return fmt.Sprintf("ubiq-acct-%d", account) }

func propPadScope(t *rapid.T, scope, label string) string {
	pad := rapid.SampledFrom([]string{"", " ", "\t", "\n", "  "})
	return pad.Draw(t, label+"_lead") + scope + pad.Draw(t, label+"_trail")
}

// Domain: stored, current, legacy each range over 7 strings (empty, blank,
// three distinct tokens, two padded spellings of the first token): 7^3 = 343
// triples, all of them enumerated. The five laws below pin the function down
// completely for a non-empty stored scope: it is true exactly when the stored
// token is one of the two reported tokens.
func TestProof_AppleCloudScopeMatchLaws(t *testing.T) {
	domain := []string{"", " ", "a", "b", "c", " a ", "a\n"}
	token := strings.TrimSpace
	for _, stored := range domain {
		for _, cur := range domain {
			for _, leg := range domain {
				got := isSameAppleCloudAccount(stored, cur, leg)
				name := fmt.Sprintf("stored=%q current=%q legacy=%q", stored, cur, leg)
				if got != isSameAppleCloudAccount(token(stored), token(cur), token(leg)) {
					t.Fatalf("%s: result depends on surrounding whitespace", name)
				}
				if got != isSameAppleCloudAccount(stored, leg, cur) {
					t.Fatalf("%s: result depends on which slot carries the scope", name)
				}
				if token(stored) == "" {
					continue
				}
				if !isSameAppleCloudAccount(stored, stored, leg) || !isSameAppleCloudAccount(stored, cur, stored) {
					t.Fatalf("%s: a scope must match itself in either slot", name)
				}
				if token(cur) != token(stored) && token(leg) != token(stored) && got {
					t.Fatalf("%s: accepted a scope that neither reported form names", name)
				}
				if isSameAppleCloudAccount(stored, "", "") {
					t.Fatalf("%s: empty reported scopes must never match a stored scope", name)
				}
			}
		}
	}
}

// Security rule: for any two different accounts, in any of their scope forms
// and with any padding, the stored scope of one is never accepted against the
// reported scopes of the other. Regression rule (617a889e): the same account
// is accepted when the stored scope is its legacy form and the status reports
// the current form together with the legacy form.
func TestProp_AppleCloudScopeNeverAcceptsAnotherAccount(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		storedAccount := rapid.IntRange(1, 4).Draw(t, "stored_account")
		reportedAccount := rapid.IntRange(1, 4).Draw(t, "reported_account")
		storedIsLegacy := rapid.Bool().Draw(t, "stored_is_legacy")
		reportsLegacy := rapid.Bool().Draw(t, "reports_legacy")

		stored := propAccountCurrentScope(storedAccount)
		if storedIsLegacy {
			stored = propAccountLegacyScope(storedAccount)
		}
		current := propAccountCurrentScope(reportedAccount)
		legacy := ""
		if reportsLegacy {
			legacy = propAccountLegacyScope(reportedAccount)
		}
		got := isSameAppleCloudAccount(
			propPadScope(t, stored, "stored"),
			propPadScope(t, current, "current"),
			propPadScope(t, legacy, "legacy"),
		)
		switch {
		case storedAccount != reportedAccount:
			if got {
				t.Fatalf("account %d (stored %q) accepted as account %d (current %q, legacy %q)",
					storedAccount, stored, reportedAccount, current, legacy)
			}
		case !storedIsLegacy || reportsLegacy:
			if !got {
				t.Fatalf("account %d not recognised: stored %q, current %q, legacy %q",
					storedAccount, stored, current, legacy)
			}
		}
	})
}

type propMeshBackend struct {
	status    applecloud.AccountStatus
	statusErr error
	events    *[]string
}

func (b *propMeshBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	return b.status, b.statusErr
}

func (b *propMeshBackend) PutNodeCard(_ context.Context, entry applecloud.CloudNodeEntry) error {
	*b.events = append(*b.events, "put:"+entry.HostID)
	return nil
}

func (b *propMeshBackend) DeleteNodeCard(context.Context, string) error { return nil }

func (b *propMeshBackend) FetchNodeCards(context.Context, string, bool) ([]applecloud.CloudNodeEntry, error) {
	return nil, nil
}

// propRegistrarModel is what an observer who knows the true account identity
// expects the registrar to remember.
type propRegistrarModel struct {
	hasAccount       bool
	account          int
	heldLegacy       bool // the remembered scope string is the legacy form
	signedOutRevoked bool
	published        bool
	lastSig          string
}

type propRegistrarHarness struct {
	reg        *meshRegistrar
	backend    *propMeshBackend
	events     []string
	revokeFail bool
	model      propRegistrarModel
}

func newPropRegistrarHarness() *propRegistrarHarness {
	h := &propRegistrarHarness{}
	h.backend = &propMeshBackend{events: &h.events}
	h.reg = newMeshRegistrar(
		h.backend,
		"hostid:self",
		func(_ context.Context, scope string) (applecloud.CloudNodeEntry, string, error) {
			h.events = append(h.events, "build:"+scope)
			return applecloud.CloudNodeEntry{HostID: "hostid:self", NodeCardJSON: "{}"}, "sig:" + scope, nil
		},
		nil,
		func(_ context.Context, next string) error {
			h.events = append(h.events, "revoke:"+next)
			if h.revokeFail {
				return errors.New("revoke failed")
			}
			return nil
		},
	)
	// A frozen clock keeps the heartbeat republish out of the picture.
	frozen := time.Unix(1_700_000_000, 0)
	h.reg.now = func() time.Time { return frozen }
	return h
}

func (h *propRegistrarHarness) count(prefix string) int {
	n := 0
	for _, ev := range h.events {
		if strings.HasPrefix(ev, prefix) {
			n++
		}
	}
	return n
}

func (h *propRegistrarHarness) observeAvailable(t *rapid.T) {
	account := rapid.IntRange(1, 3).Draw(t, "account")
	form := propScopeForm(rapid.IntRange(0, 2).Draw(t, "form"))
	h.revokeFail = rapid.IntRange(0, 5).Draw(t, "revoke_fails") == 0

	status := applecloud.AccountStatus{State: "available"}
	switch form {
	case propScopeFormCurrent:
		status.AccountScope = propAccountCurrentScope(account)
		status.LegacyAccountScope = propAccountLegacyScope(account)
	case propScopeFormCurrentOnly:
		status.AccountScope = propAccountCurrentScope(account)
	case propScopeFormLegacyOnly:
		status.AccountScope = propAccountLegacyScope(account)
	}
	reported := status.AccountScope
	status.AccountScope = propPadScope(t, status.AccountScope, "scope")
	h.backend.status, h.backend.statusErr = status, nil

	m := h.model
	// The registrar can prove "same account" only when the remembered string
	// reappears in the status; every other case must fail closed.
	provablySame := m.hasAccount && m.account == account &&
		((!m.heldLegacy && form != propScopeFormLegacyOnly) ||
			(m.heldLegacy && form != propScopeFormCurrentOnly))
	wantRevoke := m.hasAccount && !provablySame
	if m.hasAccount && m.account != account && !wantRevoke {
		t.Fatalf("model bug: account switch must always demand a revoke")
	}

	h.events = h.events[:0]
	err, _ := h.reg.syncOnce(context.Background(), false)

	if got := h.count("revoke:"); wantRevoke != (got == 1) || got > 1 {
		t.Fatalf("held account=%d(legacy=%v, has=%v) observed account=%d form=%d: revoke calls=%d want revoke=%v (events %v)",
			m.account, m.heldLegacy, m.hasAccount, account, form, got, wantRevoke, h.events)
	}
	if wantRevoke && h.revokeFail {
		if err == nil {
			t.Fatalf("a failed revoke must surface as an error")
		}
		if h.count("build:") != 0 || h.count("put:") != 0 {
			t.Fatalf("published under the new account although revoking the old one failed: %v", h.events)
		}
		return // nothing may change: the next cycle has to revoke again
	}
	if err != nil {
		t.Fatalf("syncOnce: %v", err)
	}
	if wantRevoke {
		if h.events[0] != "revoke:"+reported {
			t.Fatalf("revoke must come first and name the new scope %q: %v", reported, h.events)
		}
		m.published, m.lastSig = false, ""
	}
	if h.count("build:"+reported) != 1 || h.count("build:") != 1 {
		t.Fatalf("node card must be built exactly once for the reported scope %q: %v", reported, h.events)
	}
	wantPut := !m.published || m.lastSig != "sig:"+reported
	if wantPut != (h.count("put:") == 1) {
		t.Fatalf("publish mismatch: want put=%v, events %v", wantPut, h.events)
	}
	h.model = propRegistrarModel{
		hasAccount: true, account: account, heldLegacy: form == propScopeFormLegacyOnly,
		published: true, lastSig: "sig:" + reported,
	}
}

func (h *propRegistrarHarness) observeSignedOut(t *rapid.T) {
	h.revokeFail = rapid.IntRange(0, 5).Draw(t, "revoke_fails") == 0
	h.backend.status, h.backend.statusErr = applecloud.AccountStatus{State: "signed_out"}, nil
	wantRevoke := !h.model.signedOutRevoked

	h.events = h.events[:0]
	err, _ := h.reg.syncOnce(context.Background(), false)

	if got := h.count("revoke:"); wantRevoke != (got == 1) || got > 1 {
		t.Fatalf("signed out: revoke calls=%d want revoke=%v (events %v)", got, wantRevoke, h.events)
	}
	if h.count("build:") != 0 || h.count("put:") != 0 {
		t.Fatalf("signed out: nothing may be published: %v", h.events)
	}
	if wantRevoke && h.revokeFail {
		if err == nil {
			t.Fatalf("a failed revoke must surface as an error")
		}
		return
	}
	if err != nil {
		t.Fatalf("syncOnce: %v", err)
	}
	if wantRevoke && h.events[0] != "revoke:" {
		t.Fatalf("sign-out revoke must carry an empty next scope: %v", h.events)
	}
	h.model = propRegistrarModel{signedOutRevoked: true}
}

func (h *propRegistrarHarness) observeUnusable(t *rapid.T) {
	kind := rapid.SampledFrom([]string{"temporarily_unavailable", "restricted", "not_provisioned", "error", "blank_scope"}).Draw(t, "kind")
	h.backend.status, h.backend.statusErr = applecloud.AccountStatus{State: kind}, nil
	switch kind {
	case "error":
		h.backend.statusErr = errors.New("status failed")
	case "blank_scope":
		h.backend.status = applecloud.AccountStatus{State: "available", AccountScope: "  "}
	}
	h.events = h.events[:0]
	err, retry := h.reg.syncOnce(context.Background(), false)
	if len(h.events) != 0 {
		t.Fatalf("status %q must not revoke, build or publish: %v", kind, h.events)
	}
	if wantErr := kind == "error" || kind == "blank_scope"; wantErr != (err != nil) {
		t.Fatalf("status %q: err=%v", kind, err)
	}
	if wantRetry := kind == "error" || kind == "blank_scope" || kind == "temporarily_unavailable"; wantRetry != retry {
		t.Fatalf("status %q: retry=%v", kind, retry)
	}
	// The model is left untouched: an outage must not make the registrar
	// forget which account it last published for.
}

// State machine over iCloud account observations. Rules: the paired-device
// credential is revoked exactly when the Apple Account really changed (or on
// the first sign-out), never when the same account merely changes scope form
// (617a889e), a failed revoke blocks publishing and is retried, and outages
// neither revoke nor forget the remembered account.
func TestProp_MeshRegistrarRevokesExactlyOnAccountChange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := newPropRegistrarHarness()
		t.Repeat(map[string]func(*rapid.T){
			"available": h.observeAvailable,
			"signedOut": h.observeSignedOut,
			"unusable":  h.observeUnusable,
		})
	})
}
