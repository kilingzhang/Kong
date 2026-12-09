package portfwd

import "testing"

func TestValidateBrowseTarget(t *testing.T) {
	for _, host := range []string{"example.com", "intranet-box", "printer.local", "app.localhost", "localhost", "127.0.0.1", "::1", "192.168.1.20", "10.0.0.8", "8.8.8.8", "xn--fiq228c.example"} {
		if err := ValidateBrowseTarget(host, 443); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	for _, host := range []string{"", "169.254.169.254", "::ffff:169.254.169.254", "fe80::1", "0.0.0.0", "::", "224.0.0.1", "255.255.255.255", "a b", "a/b", "user@host", "host:80"} {
		if err := ValidateBrowseTarget(host, 443); err == nil {
			t.Errorf("%q: accepted", host)
		}
	}
	if ValidateBrowseTarget("example.com", 0) == nil || ValidateBrowseTarget("example.com", 70000) == nil {
		t.Error("accepted a port out of range")
	}
}
