package kit

import (
	"testing"

	"kong/locales"
)

// Every text in the table of the Workflows that come with Kong is said in
// the app's language. That the table knows all their texts is checked where
// the Workflows can be read (internal/ui/workflows).
func TestTheWordsOfWorkflowsAreSaidInTheAppsLanguage(t *testing.T) {
	zh := locales.In("zh-Hans")
	for s, word := range flowWords {
		if got := word(zh); got == "" || got == s {
			t.Errorf("%q is not said in the app's language: %q", s, got)
		}
		if got := FlowWord(zh, s); got != word(zh) {
			t.Errorf("FlowWord(%q) = %q", s, got)
		}
	}
	if got := FlowWord(zh, "A name of the user's own"); got != "A name of the user's own" {
		t.Errorf("a text nobody at Kong wrote is shown as %q", got)
	}
}
