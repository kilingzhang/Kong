package approvals

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type reviewCardHost struct{ ctrlMCPConfirmTestHost }

func (*reviewCardHost) DeckState(string, bool) *DeckState                 { return &DeckState{} }
func (*reviewCardHost) FolderIcon() kit.IconRef                           { return kit.FileDocIcon }
func (*reviewCardHost) ToolFileIcon(string) kit.IconRef                   { return kit.FileDocIcon }
func (*reviewCardHost) PaneProjectRoot(string) string                     { return "" }
func (*reviewCardHost) TouchControlSize(_ *ui.Context, v float32) float32 { return v }

func TestReviewInputs(t *testing.T) {
	got, ok := reviewInputs(`{"to":["a@b.c"],"body":"Hi\nsubject: x","n":3,"o":{"k":"v"},"z":null}`)
	want := []reviewInput{{"to", `["a@b.c"]`}, {"body", "Hi\nsubject: x"}, {"n", "3"}, {"o", `{"k":"v"}`}, {"z", "null"}}
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("inputs = %+v, %v", got, ok)
	}
	for _, raw := range []string{"", "plain words", `["a"]`, `{"a":1`, `{"a":1} {"b":2}`} {
		if got, ok := reviewInputs(raw); ok {
			t.Errorf("%q gives %+v, want it shown as it is", raw, got)
		}
	}
}

// TestRequestDetailsOnAWebsite says in words what a step in a page does.
func TestRequestDetailsOnAWebsite(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, width := range []int{620, 390} {
			tx := locales.In(lang)
			ctrl := New(&reviewCardHost{})
			req := agentproto.PendingRequest{ID: "web", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "kong-ctrlmcp", ToolNamespace: "kong-ctrlmcp", ToolName: "browser",
				ToolArguments: `{"do":"click","element":"button \"Send message\"","page":"https://www.tidepool.shop/contact","sends_form_to":"https://www.tidepool.shop/contact","form":"Your name: Sam\nMessage: Do you ship to Shanghai?","text_around":"Your name Message Send message","reason":"Ask about shipping"}`,
				Review:        &agentproto.RequestReview{Title: "Send a message to the shop", Why: "Your rule asks first.", AskRule: "send a message through a website", AskRuleID: "r1", Warnings: []string{agentproto.BotReviewSharesData}}}
			tt := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				ui.Column(c).Fill().Padding(16).Background(p.Canvas).Children(func() {
					ctrl.RenderRequestDetails(c, DeckRenderArgs{
						Theme: c.Theme(), Palette: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx, BlockID: "b", SessionID: "chat", DisableMotion: true,
					}, req)
				})
			}, width, 420)
			tt.Frame()
			if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("review-website-%s-%d.png", lang, width)))
				if err != nil {
					t.Fatal(err)
				}
				_ = png.Encode(f, tt.Image())
				f.Close()
			}
			for _, want := range []string{"tidepool.shop", tx.BotsReviewSharesData(), tx.BotsStepClick(`"Send message"`), tx.BotsStepForm(), "Message: Do you ship to Shanghai?", "https://www.tidepool.shop/contact"} {
				if !tt.HasText(want) {
					t.Errorf("%s %d: %q is missing in %v", lang, width, want, tt.Texts())
				}
			}
			for _, raw := range []string{"sends_form_to", "text_around", tx.BotsStepSendsTo(), tx.BotsStepAround()} {
				if tt.HasText(raw) {
					t.Errorf("%s %d: %q shows", lang, width, raw)
				}
			}
		}
	}
}
