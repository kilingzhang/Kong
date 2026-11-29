//go:build darwin && !ios

package meshconn

import "testing"

func TestParseMacOSScutilProxyOutput(t *testing.T) {
	sample := `<dictionary> {
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 0
}`
	got := parseMacOSScutilProxyOutput(sample)
	if len(got) != 1 || got[0] != "http://127.0.0.1:7890" {
		t.Fatalf("got %v, want [http://127.0.0.1:7890]", got)
	}

	disabled := `<dictionary> {
  HTTPEnable : 0
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 0
}`
	if got := parseMacOSScutilProxyOutput(disabled); len(got) != 0 {
		t.Fatalf("disabled proxies returned %v, want empty", got)
	}
}
