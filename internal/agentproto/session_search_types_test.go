package agentproto

import "testing"

func TestSessionInSearchScope(t *testing.T) {
	settled := int64(1)
	archived := int64(2)
	active := Session{ID: "active"}
	settledSession := Session{ID: "settled", SettledAt: &settled}
	archivedSession := Session{ID: "archived", ArchivedAt: &archived}
	cases := []struct {
		name  string
		sess  Session
		scope SessionSearchScope
		want  bool
	}{
		{name: "active in active", sess: active, scope: SessionSearchScopeActive, want: true},
		{name: "settled excluded from active", sess: settledSession, scope: SessionSearchScopeActive, want: false},
		{name: "settled in unarchived", sess: settledSession, scope: SessionSearchScopeUnarchived, want: true},
		{name: "archived excluded from unarchived", sess: archivedSession, scope: SessionSearchScopeUnarchived, want: false},
		{name: "archived in all", sess: archivedSession, scope: SessionSearchScopeAll, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SessionInSearchScope(tc.sess, tc.scope); got != tc.want {
				t.Fatalf("SessionInSearchScope = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNextSessionSearchScope(t *testing.T) {
	scope := SessionSearchScopeActive
	for _, want := range []SessionSearchScope{SessionSearchScopeUnarchived, SessionSearchScopeAll, SessionSearchScopeActive} {
		scope = NextSessionSearchScope(scope)
		if scope != want {
			t.Fatalf("scope = %q, want %q", scope, want)
		}
	}
}
