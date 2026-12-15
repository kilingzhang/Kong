package approvals

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type reviewCardHost struct {
	ctrlMCPConfirmTestHost
	answers []string
	opened  []string
}

func (h *reviewCardHost) RespondRequest(_ string, reqID string, d agentproto.RequestDecision) {
	h.answers = append(h.answers, fmt.Sprintf("%s %s always=%v by %s", reqID, d.Action, d.AlwaysAllow, d.HandlerAttribution))
	if d.NeverAllow {
		h.answers = append(h.answers, reqID+" never")
	}
}
func (h *reviewCardHost) OpenBotReview(ruleID string)                     { h.opened = append(h.opened, "rule:"+ruleID) }
func (*reviewCardHost) FolderIcon() kit.IconRef                           { return kit.FileDocIcon }
func (*reviewCardHost) ToolFileIcon(string) kit.IconRef                   { return kit.FileDocIcon }
func (*reviewCardHost) PaneProjectRoot(string) string                     { return "" }
func (*reviewCardHost) TouchControlSize(_ *ui.Context, v float32) float32 { return v }

func reviewCardSamples() []agentproto.PendingRequest {
	return []agentproto.PendingRequest{
		{ID: "cmd", Kind: agentproto.PendingRequestCommandExecution, Cwd: "/Users/sam/site", Command: "git push origin main", Review: &agentproto.RequestReview{
			Title: "Push 3 commits to the main branch of the website", Why: "You asked for a draft of the page, and a push to main publishes it.",
			Warnings: []string{agentproto.BotReviewCannotUndo, agentproto.BotReviewSharesData}, Rule: "Push to the main branch of the website repository",
		}},
		{ID: "mail", Kind: agentproto.PendingRequestMcpElicitation, ServerName: "gmail", ToolName: "send_email", ToolArguments: `{"to":["finance@example.com"],"subject":"Receipt","body":"Here is the receipt for the conference pass."}`, Review: &agentproto.RequestReview{
			Title: "Email the receipt to finance", Why: "One of your rules asks for your OK before any email.",
			AskRuleID: "r1", AskRule: "send any email",
		}},
		{ID: "kong", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "kong-ctrlmcp", ToolNamespace: "kong-ctrlmcp", ToolName: "kong_api", ToolArguments: `{"method":"agent.project.delete","params":{"project_id":"proj-1"},"reason":"The folder is gone"}`, Review: &agentproto.RequestReview{
			Title: "Remove the project “Old site” from Kong", Why: "Nobody asked for this, and its sessions go with it.",
			ExpiresAtMs: time.Date(2026, 12, 15, 14, 30, 0, 0, time.Local).UnixMilli(),
		}},
		{ID: "files", Kind: agentproto.PendingRequestFileChange, Changes: []agentproto.FileChangeSummary{{Path: "/Users/sam/.zshrc", Kind: "update", Diff: "@@ -1 +1,2 @@\n export A=1\n+export PATH=/opt/bin:$PATH", Additions: 1}}, Review: &agentproto.RequestReview{
			Title: "Change your shell settings", Why: "The file is outside the folders this bot works in.", Warnings: []string{agentproto.BotReviewSecurity},
		}},
	}
}

func TestReviewCards(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, width := range []int{620, 390} {
			tx := locales.In(lang)
			host := &reviewCardHost{}
			ctrl := New(host)
			var st [4]DeckState
			reqs := reviewCardSamples()
			tt := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				ui.Column(c).Fill().Padding(16).Gap(14).Background(p.Canvas).Children(func() {
					for i, req := range reqs {
						ctrl.renderPendingRequestCard(c, reqRenderCtx{
							Theme: c.Theme(), Palette: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
							Deck: &st[i], Req: req, SessionID: "chat", DisableMotion: true,
						}, 1, false)
					}
				})
			}, width, 1080)
			tt.Frame()
			shot := func(name string) {
				dir := os.Getenv("KONG_RENDER_DIR")
				if dir == "" {
					return
				}
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("review-cards-%s-%d%s.png", lang, width, name)))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
			shot("")
			tt.SetDark(true)
			tt.Frame()
			tt.Advance(time.Second)
			shot("-dark")

			for _, want := range []string{
				reqs[0].Review.Title, reqs[0].Review.Why, "git push origin main",
				tx.BotsReviewCannotUndo(), tx.BotsReviewSharesData(), tx.BotsReviewAlwaysSaves(reqs[0].Review.Rule),
				"gmail · send_email", tx.BotsReviewStoppedByRule("send any email"),
				"kong_api", tx.BotsReviewClosesAt("14:30"), tx.BotsReviewSecurity(),
			} {
				if !tt.HasText(want) {
					t.Errorf("%s %d: missing %q in %v", lang, width, want, tt.Texts())
				}
			}
			for _, label := range []string{
				tx.BotsReviewSkip(), tx.BotsReviewManage(), tx.BotsReviewAlwaysAllow(), tx.AgentReqAllowOnce(),
				tx.BotsReviewNotNow(), tx.BotsReviewRuleEdit(), tx.BotsReviewDeny(), tx.BotsReviewAllow(),
			} {
				if err := tt.Click(label); err != nil {
					t.Fatalf("%s %d: %v", lang, width, err)
				}
			}
			want := []string{
				"cmd decline always=false by user", "cmd accept always=true by user", "cmd accept always=false by user",
				"mail decline always=false by user", "kong decline always=false by user", "mail accept always=false by user",
			}
			if fmt.Sprint(host.answers) != fmt.Sprint(want) {
				t.Errorf("%s %d: answers = %q", lang, width, host.answers)
			}
			if fmt.Sprint(host.opened) != "[rule: rule:r1]" {
				t.Errorf("%s %d: opened = %q", lang, width, host.opened)
			}
		}
	}
}

// TestReviewCardBelongsToTheDeck keeps a connected app's question to the bot
// with the other cards once Auto Review left it to the user.
func TestReviewCardBelongsToTheDeck(t *testing.T) {
	req := reviewCardSamples()[1]
	if IsDockedInteractiveRequest(req) || !IsReviewCard(req) {
		t.Fatal("a reviewed request must be a card of the deck")
	}
	req.Review = nil
	if !IsDockedInteractiveRequest(req) || IsReviewCard(req) {
		t.Fatal("an app's own question stays docked")
	}
}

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

// TestReviewCardAboutAComputer has the four answers of a computer bots may
// use only after the user said so.
func TestReviewCardAboutAComputer(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, width := range []int{620, 390} {
			tx := locales.In(lang)
			host := &reviewCardHost{}
			ctrl := New(host)
			var st DeckState
			req := agentproto.PendingRequest{ID: "exec", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "kong-ctrlmcp", ToolNamespace: "kong-ctrlmcp", ToolName: "remote_exec",
				ToolArguments: `{"host":"Sam's laptop","command":["df","-h"]}`,
				Review:        &agentproto.RequestReview{Title: tx.BotsComputerAsk("Sam's laptop"), Computer: &agentproto.ReviewComputer{ID: "laptop", Name: "Sam's laptop"}}}
			tt := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				ui.Column(c).Fill().Padding(16).Background(p.Canvas).Children(func() {
					ctrl.renderPendingRequestCard(c, reqRenderCtx{
						Theme: c.Theme(), Palette: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
						Deck: &st, Req: req, SessionID: "chat", DisableMotion: true,
					}, 1, false)
				})
			}, width, 360)
			tt.Frame()
			if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("review-computer-%s-%d.png", lang, width)))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
			if !tt.HasText(tx.BotsComputerAskNote()) || !tt.HasText(req.Review.Title) {
				t.Errorf("%s %d: %v", lang, width, tt.Texts())
			}
			for _, label := range []string{tx.BotsReviewDenyOnce(), tx.BotsReviewNever(), tx.BotsReviewAlwaysAllow(), tx.AgentReqAllowOnce()} {
				if err := tt.Click(label); err != nil {
					t.Fatalf("%s %d: %v", lang, width, err)
				}
			}
			want := []string{"exec decline always=false by user", "exec decline always=false by user", "exec never", "exec accept always=true by user", "exec accept always=false by user"}
			if !slices.Equal(host.answers, want) {
				t.Errorf("%s %d: answers = %q", lang, width, host.answers)
			}
		}
	}
}

// TestReviewCardAboutAWebsite says in words what a step in a page does.
func TestReviewCardAboutAWebsite(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, width := range []int{620, 390} {
			tx := locales.In(lang)
			ctrl := New(&reviewCardHost{})
			var st DeckState
			req := agentproto.PendingRequest{ID: "web", Kind: agentproto.PendingRequestDynamicToolCall, ServerName: "kong-ctrlmcp", ToolNamespace: "kong-ctrlmcp", ToolName: "browser",
				ToolArguments: `{"do":"click","element":"button \"Send message\"","page":"https://www.tidepool.shop/contact","sends_form_to":"https://www.tidepool.shop/contact","form":"Your name: Sam\nMessage: Do you ship to Shanghai?","text_around":"Your name Message Send message","reason":"Ask about shipping"}`,
				Review:        &agentproto.RequestReview{Title: "Send a message to the shop", Why: "Your rule asks first.", AskRule: "send a message through a website", AskRuleID: "r1", Warnings: []string{agentproto.BotReviewSharesData}}}
			tt := ui.NewTester(func(c *ui.Context) {
				p := kit.Colors(c.Theme().Dark)
				ui.Column(c).Fill().Padding(16).Background(p.Canvas).Children(func() {
					ctrl.renderPendingRequestCard(c, reqRenderCtx{
						Theme: c.Theme(), Palette: p, Tones: kit.AgentChatTones(0, c.Theme(), p), Tx: tx,
						Deck: &st, Req: req, SessionID: "chat", DisableMotion: true,
					}, 1, false)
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
			for _, want := range []string{"tidepool.shop", tx.BotsStepClick(`"Send message"`), tx.BotsStepForm(), "Message: Do you ship to Shanghai?", "https://www.tidepool.shop/contact"} {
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
