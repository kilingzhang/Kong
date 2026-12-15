package agentproto

import "testing"

func TestBrowserStepDetail(t *testing.T) {
	st, ok := ParseBrowserStep(`{"do":"click","page":"https://www.shop.example/contact","form":"Message: Hello"}`)
	if got := st.Detail(); !ok || got != "shop.example\nMessage: Hello" {
		t.Fatalf("a sent form reads %q", got)
	}
	for _, raw := range []string{"", "{}", `{"session":"s1"}`} {
		if _, ok := ParseBrowserStep(raw); ok {
			t.Fatalf("%q is no step of the browser", raw)
		}
	}
}
