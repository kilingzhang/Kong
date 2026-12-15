package agentproto

import (
	"strings"
	"testing"
)

func TestSecretFields(t *testing.T) {
	for in, want := range map[string]string{
		" linear_api_key ": "LINEAR_API_KEY", "PATH": "", "DYLD_INSERT_LIBRARIES": "", "KONG_HOST": "", "my key": "", "1ST": "", "": "",
	} {
		if got, err := NormalizeSecretName(in); got != want || (err != nil) != (want == "") {
			t.Errorf("name %q = %q, %v, want %q", in, got, err, want)
		}
	}
	if got, err := NormalizeSecretValue(" a  b\n"); got != "a  b" || err != nil {
		t.Errorf("value = %q, %v", got, err)
	}
	if got, err := NormalizeSecretDescription(" Your \n Linear  key "); got != "Your Linear key" || err != nil {
		t.Errorf("description = %q, %v", got, err)
	}
	if _, err := NormalizeSecretValue(strings.Repeat("x", maxSecretValueRunes+1)); err == nil {
		t.Error("a value has no limit")
	}
}
