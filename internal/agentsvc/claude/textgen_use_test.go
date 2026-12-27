//go:build !ios && !android

package claude

import (
	"testing"

	"kong/internal/agentproto"
)

func TestTextGenReportsWhatItUsed(t *testing.T) {
	out, err := parseClaudeTextGenOutput("talk", []byte(`{"type":"result","subtype":"success","result":"fine","num_turns":1,"usage":{"input_tokens":12,"cache_creation_input_tokens":300,"cache_read_input_tokens":4000,"output_tokens":25}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := (agentproto.ModelUse{Calls: 1, Tokens: 4337, Input: 4312, Cached: 4000, Output: 25}); out.Text != "fine" || out.Use != want {
		t.Fatalf("out = %+v, want use %+v", out, want)
	}
	if out, _ := parseClaudeTextGenOutput("talk", []byte("plain words")); out.Use != (agentproto.ModelUse{}) {
		t.Fatalf("use without a count: %+v", out.Use)
	}
}
