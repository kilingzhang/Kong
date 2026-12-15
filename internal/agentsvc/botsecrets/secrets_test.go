//go:build !ios && !android

package botsecrets

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/sealedfile"
)

func ptr(s string) *string { return &s }

func TestSecrets(t *testing.T) {
	dir := t.TempDir()
	file := sealedfile.Open(filepath.Join(dir, "secrets.sealed"), sealedfile.NewKeys(dir))
	v := New(file, time.Now)
	if len(v.Known()) != 0 {
		t.Fatal("nothing was read yet")
	}
	value := "sk-test/abc+DEF==123"
	if s, err := v.Save(agentproto.BotSecretSaveInput{Name: "linear_api_key", Value: ptr(value + "\n"), Description: ptr("Linear")}); err != nil || s.Name != "LINEAR_API_KEY" {
		t.Fatalf("save = %+v, %v", s, err)
	}
	if _, err := v.Save(agentproto.BotSecretSaveInput{Name: "KEY_FILE", Value: ptr("-----BEGIN-----\nfirstlineofkey\nsecondlineofkey\n-----END-----")}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Save(agentproto.BotSecretSaveInput{Name: "EMPTY"}); err == nil {
		t.Fatal("a secret without a value was saved")
	}
	// A new start finds them again.
	v = New(file, time.Now)
	list, err := v.List()
	if err != nil || len(list) != 2 || list[1].Name != "LINEAR_API_KEY" || list[1].Description != "Linear" {
		t.Fatalf("secrets = %+v, %v", list, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "secrets.sealed")); bytes.Contains(raw, []byte(value)) {
		t.Fatal("the file shows the value")
	}

	u, missing, err := v.Use([]string{"linear_api_key", "KEY_FILE", "OTHER"})
	if err != nil || !slices.Equal(missing, []string{"OTHER"}) || len(u.Secrets) != 2 {
		t.Fatalf("use = %+v, %v, %v", u, missing, err)
	}
	if env := u.Env([]string{"PATH=/bin", "LINEAR_API_KEY=old"}); !slices.Contains(env, "LINEAR_API_KEY="+value) || slices.Contains(env, "LINEAR_API_KEY=old") || !slices.Contains(env, "PATH=/bin") {
		t.Fatalf("env = %q", env)
	}
	out := u.Scrub(strings.Join([]string{"a " + value + " b", base64.StdEncoding.EncodeToString([]byte(value)), "key=sk-test%2Fabc%2BDEF%3D%3D123&x", "  secondlineofkey"}, "\n"))
	for _, left := range []string{"sk-test", "abc", "secondline", base64.RawStdEncoding.EncodeToString([]byte(value))} {
		if strings.Contains(out, left) {
			t.Errorf("%q is left in %q", left, out)
		}
	}
	if !strings.Contains(out, "a [LINEAR_API_KEY] b") {
		t.Errorf("scrubbed = %q", out)
	}
	if err := v.Remove("LINEAR_API_KEY"); err != nil {
		t.Fatal(err)
	}
	if err := v.Remove("LINEAR_API_KEY"); !errors.Is(err, agentproto.ErrBotSecretNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	if u, missing, _ := v.Use([]string{"LINEAR_API_KEY"}); len(u.Secrets) != 0 || len(missing) != 1 {
		t.Fatalf("use = %+v, %v", u, missing)
	}
}
