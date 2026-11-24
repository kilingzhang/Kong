package sshaskpass

import "testing"

func TestClassifyPromptKnownHostsWindowsAndUnix(t *testing.T) {
	unixPrompt := ClassifyPrompt(`Offending ED25519 key in /Users/dev/.ssh/known_hosts:14`, "dev-mac")
	if unixPrompt.Kind != KindHostKeyChanged || unixPrompt.KnownHostsLine != "/Users/dev/.ssh/known_hosts:14" {
		t.Fatalf("unix known_hosts mismatch: %+v", unixPrompt)
	}
	winPrompt := ClassifyPrompt(`Offending ECDSA key in C:\Users\dev\.ssh\known_hosts:22`, "dev-win")
	if winPrompt.Kind != KindHostKeyChanged || winPrompt.KnownHostsLine != `C:\Users\dev\.ssh\known_hosts:22` {
		t.Fatalf("windows known_hosts mismatch: %+v", winPrompt)
	}
}
