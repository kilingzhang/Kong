package kongd

import "testing"

func TestStatusIncludesServerDomainAndActiveTurns(t *testing.T) {
	prev := ServerDomainHash
	ServerDomainHash = "domain-test-0123456789"
	t.Cleanup(func() { ServerDomainHash = prev })

	cfg, err := ResolveConfig(Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := srv.statusLocked(nil)
	if st.ServerDomain != "domain-test-0123456789" {
		t.Fatalf("server domain = %q, want the injected build domain", st.ServerDomain)
	}
	if st.ActiveTurns != 0 {
		t.Fatalf("active turns = %d, want 0 on a fresh server", st.ActiveTurns)
	}
}
