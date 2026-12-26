package usagesvc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

// The address of the Magpie is a setting like the others. Its key is kept by
// the server alone, and belongs to that one address.
func TestMagpieAddressAndKey(t *testing.T) {
	dir := t.TempDir()
	open := func() *Service {
		t.Helper()
		svc, err := New(Options{StateDir: dir, HomeDir: t.TempDir(), Env: map[string]string{}})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	update := func(patch kongproto.UsageSettingsPatch, endpoint, key string, changed bool) {
		t.Helper()
		got, did, err := svc.UpdateSettings(patch)
		if err != nil || did != changed || got.MagpieEndpoint != endpoint || svc.magpieKey != key {
			t.Fatalf("endpoint %q, key %q, changed %v, %v; want %q %q %v", got.MagpieEndpoint, svc.magpieKey, did, err, endpoint, key, changed)
		}
		if raw, _ := json.Marshal(got); strings.Contains(string(raw), "gk-") {
			t.Fatalf("the key was handed out: %s", raw)
		}
	}
	text := func(s string) *string { return &s }
	update(kongproto.UsageSettingsPatch{MagpieEndpoint: text("studio"), MagpieKey: text(" gk-1 ")}, "http://studio:3425", "gk-1", true)
	update(kongproto.UsageSettingsPatch{MagpieEndpoint: text("http://studio:3425/v1")}, "http://studio:3425", "gk-1", false)
	days := 30
	update(kongproto.UsageSettingsPatch{RetentionDays: &days}, "http://studio:3425", "gk-1", true)

	svc = open()
	if got := svc.Settings(); got.MagpieEndpoint != "http://studio:3425" || svc.magpieKey != "gk-1" {
		t.Fatalf("after a restart: %+v, key %q", got, svc.magpieKey)
	}
	if st, err := os.Stat(filepath.Join(dir, settingsFilename)); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("others can read the key: %v %v", st.Mode(), err)
	}
	for _, bad := range []kongproto.UsageSettingsPatch{{MagpieEndpoint: text("ftp://studio")}, {MagpieKey: text("two words")}} {
		if _, _, err := svc.UpdateSettings(bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
	update(kongproto.UsageSettingsPatch{MagpieKey: text("gk-2")}, "http://studio:3425", "gk-2", true)
	update(kongproto.UsageSettingsPatch{MagpieEndpoint: text("4000")}, "http://127.0.0.1:4000", "", true)
	update(kongproto.UsageSettingsPatch{MagpieKey: text("gk-3")}, "http://127.0.0.1:4000", "gk-3", true)
	update(kongproto.UsageSettingsPatch{MagpieEndpoint: text("")}, "", "", true)
}

// What was set counts from the next question on.
func TestMagpieIsAskedAtTheSetAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gk-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"name":"magpie","version":"0.2.0","calls":3}`)
	}))
	defer srv.Close()
	svc, err := New(Options{HomeDir: t.TempDir(), Env: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(want kongproto.MagpieState) {
		t.Helper()
		got, err := svc.MagpieUsage(context.Background(), kongproto.MagpieUsageInput{Hours: 24})
		if err != nil || got.State != want {
			t.Fatalf("%+v %v, want %s", got, err, want)
		}
	}
	ask(kongproto.MagpieMissing)
	key, endpoint := "gk-1", srv.URL+"/v1"
	for _, step := range []struct {
		patch kongproto.UsageSettingsPatch
		want  kongproto.MagpieState
	}{
		{kongproto.UsageSettingsPatch{MagpieEndpoint: &endpoint}, kongproto.MagpieLocked},
		{kongproto.UsageSettingsPatch{MagpieKey: &key}, kongproto.MagpieRunning},
		{kongproto.UsageSettingsPatch{MagpieEndpoint: new(string)}, kongproto.MagpieMissing},
	} {
		if _, _, err := svc.UpdateSettings(step.patch); err != nil {
			t.Fatal(err)
		}
		ask(step.want)
	}
}
