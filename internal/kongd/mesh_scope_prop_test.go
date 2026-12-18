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
	hasAccount bool
	account    int
	heldLegacy bool // the remembered scope string is the legacy form
	published  bool
}

type propRegistrarHarness struct {
	reg     *meshRegistrar
	backend *propMeshBackend
	events  []string
	model   propRegistrarModel
}

func newPropRegistrarHarness() *propRegistrarHarness {
	h := &propRegistrarHarness{}
	h.backend = &propMeshBackend{events: &h.events}
	h.reg = newMeshRegistrar(
		h.backend,
		"hostid:self",
		func(context.Context) (applecloud.CloudNodeEntry, string, error) {
			h.events = append(h.events, "build")
			return applecloud.CloudNodeEntry{HostID: "hostid:self", NodeCardJSON: "{}"}, "sig", nil
		},
		nil,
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
	status.AccountScope = propPadScope(t, status.AccountScope, "scope")
	h.backend.status, h.backend.statusErr = status, nil

	m := h.model
	// The registrar can prove "same account" only when the remembered string
	// reappears in the status; every other case counts as another account.
	provablySame := m.hasAccount && m.account == account &&
		((!m.heldLegacy && form != propScopeFormLegacyOnly) ||
			(m.heldLegacy && form != propScopeFormCurrentOnly))
	if m.hasAccount && m.account != account && provablySame {
		t.Fatalf("model bug: an account switch can never look like the same account")
	}

	h.events = h.events[:0]
	if err, _ := h.reg.syncOnce(context.Background(), false); err != nil {
		t.Fatalf("syncOnce: %v", err)
	}
	if h.count("build") != 1 {
		t.Fatalf("node card must be built exactly once: %v", h.events)
	}
	wantPut := !m.published || !provablySame
	if wantPut != (h.count("put:") == 1) {
		t.Fatalf("held account=%d(legacy=%v, has=%v) observed account=%d form=%d: want put=%v, events %v",
			m.account, m.heldLegacy, m.hasAccount, account, form, wantPut, h.events)
	}
	h.model = propRegistrarModel{
		hasAccount: true, account: account, heldLegacy: form == propScopeFormLegacyOnly, published: true,
	}
}

func (h *propRegistrarHarness) observeSignedOut(t *rapid.T) {
	h.backend.status, h.backend.statusErr = applecloud.AccountStatus{State: "signed_out"}, nil
	h.events = h.events[:0]
	if err, _ := h.reg.syncOnce(context.Background(), false); err != nil {
		t.Fatalf("syncOnce: %v", err)
	}
	if len(h.events) != 0 {
		t.Fatalf("signed out: nothing may be built or published: %v", h.events)
	}
	h.model = propRegistrarModel{}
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
		t.Fatalf("status %q must not build or publish: %v", kind, h.events)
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

// State machine over iCloud account observations. Rules: the card is
// published again exactly when the Apple Account really changed (or after a
// sign-out), never when the same account merely changes scope form
// (617a889e), and outages neither publish nor forget the account.
func TestProp_MeshRegistrarRepublishesExactlyOnAccountChange(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		h := newPropRegistrarHarness()
		t.Repeat(map[string]func(*rapid.T){
			"available": h.observeAvailable,
			"signedOut": h.observeSignedOut,
			"unusable":  h.observeUnusable,
		})
	})
}
