package explorer

import (
	"slices"
	"testing"

	"kong/locales"
)

func TestConfigView(t *testing.T) {
	_, h := newTestController()
	fp := h.reads("/p/a.json", `{"name":"Kong","token":"config-private","nested":{"value":1}}`)
	tx := locales.In("en")
	tt := h.tab(t, "fp-1", 800, 500)
	tt.wants("••••••", tx.FilePreviewStatusKeys(4), "value")
	tt.lacks("config-private")
	tt.click(tx.FilePreviewConfigReveal())
	tt.wants("config-private")
	tt.click(tx.FilePreviewConfigHide())
	tt.lacks("config-private")
	shows := func(text string) bool { return slices.Contains(tt.Texts(), text) }
	if tt.click("nested"); shows("value") {
		t.Fatalf("it did not close: open %v, texts %v", fp.richView.configUI.Expanded, tt.Texts())
	}
	if tt.click("nested"); !shows("value") {
		t.Fatal("it did not open again")
	}
}

func TestEnvViewCoversWhatIsSecret(t *testing.T) {
	_, h := newTestController()
	fp := h.reads("/p/.env", "# heading\nAPI_TOKEN=env-private # comment-private\nNAME=Kong")
	fp.git.Tracked = true
	tx := locales.In("en")
	tt := h.tab(t, "fp-1", 900, 500)
	tt.wants("••••••", "# heading", tx.FilePreviewStatusKeys(2), tx.FilePreviewEnvTracked())
	tt.lacks("env-private", "# comment-private")
	tt.set(func() { fp.richView.envUI.Reveal[1] = true })
	tt.wants("env-private", "# comment-private")
	tt.set(func() { clear(fp.richView.envUI.Reveal) })
	tt.lacks("env-private")
}
