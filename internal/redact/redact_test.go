package redact

import (
	"strings"
	"testing"
)

func TestSecretsRedactsCommonCredentials(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		absent string
	}{
		{name: "bearer", in: "Authorization: Bearer abcdefghijklmnop", absent: "abcdefghijklmnop"},
		{name: "openai", in: "Authorization: Bearer sk-test-secret-value", absent: "sk-test-secret-value"},
		{name: "github", in: "token ghp_abcdefghijklmnopqrstuvwx", absent: "ghp_abcdefghijklmnopqrstuvwx"},
		{name: "password", in: "password = hunter2", absent: "hunter2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Secrets(tc.in)
			if strings.Contains(got, tc.absent) {
				t.Fatalf("Secrets(%q) leaked %q: %q", tc.in, tc.absent, got)
			}
			if !strings.Contains(got, "<redacted>") {
				t.Fatalf("Secrets(%q) did not mark a redaction: %q", tc.in, got)
			}
		})
	}
}

func TestUserPathsReplacesHomeAndSecrets(t *testing.T) {
	got := UserPathsForHome("read /Users/example/Kong/client.log with token=abcdef", "/Users/example")
	if strings.Contains(got, "/Users/example") {
		t.Fatalf("home path leaked: %q", got)
	}
	if !strings.Contains(got, "~/Kong/client.log") {
		t.Fatalf("home path was not shortened: %q", got)
	}
	if strings.Contains(got, "abcdef") {
		t.Fatalf("secret leaked: %q", got)
	}
}

func TestUserPathsLeavesLongerSiblingNamesIntact(t *testing.T) {
	for _, in := range []string{"/Users/example.txt", "/Users/example:8080", "/Users/example-other/data"} {
		if got := UserPathsForHome("open "+in, "/Users/example"); got != "open "+in {
			t.Fatalf("UserPathsForHome(%q) = %q, want it untouched", in, got)
		}
	}
}
