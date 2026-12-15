package sealedfile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bots", "apps.sealed")
	type doc struct{ Token string }
	var got doc
	if err := Open(path, NewKeys(dir)).Load(&got); err != nil || got.Token != "" {
		t.Fatalf("a missing file: %v %+v", err, got)
	}
	if err := Open(path, NewKeys(dir)).Save(doc{Token: "very-secret"}); err != nil {
		t.Fatal(err)
	}
	if err := Open(path, NewKeys(dir)).Load(&got); err != nil || got.Token != "very-secret" {
		t.Fatalf("read back: %v %+v", err, got)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte("very-secret")) {
		t.Fatalf("the file shows its content: %v", err)
	}
	for _, p := range []string{path, filepath.Join(dir, "bots", keyFile)} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", p, st.Mode(), err)
		}
	}

	// A file under another name, with another key, or changed is not read.
	moved := filepath.Join(dir, "bots", "secrets.sealed")
	if err := os.WriteFile(moved, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Open(moved, NewKeys(dir)).Load(&got); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("another name: %v", err)
	}
	if err := Open(path, NewKeys(t.TempDir())).Load(&got); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("another key: %v", err)
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Open(path, NewKeys(dir)).Load(&got); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("a changed file: %v", err)
	}
}
