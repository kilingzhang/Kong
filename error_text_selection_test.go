//go:build !ios && !android

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestErrorAndFeedbackTextSelection(t *testing.T) {
	selectAndCopy := func(tt *ui.Tester, text string, selectAll bool) string {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("expected text %q in layout, found=%v rect=%+v", text, ok, r)
		}
		if selectAll {
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			tt.Key(ui.Cmd, ui.KeyA)
		} else {
			tt.Press(r.X+2, r.Y+r.H/2)
			tt.Move(r.X+r.W-2, r.Y+r.H/2)
			tt.Release(r.X+r.W-2, r.Y+r.H/2)
		}
		tt.Frame()
		tt.Key(ui.Cmd, ui.KeyC)
		return tt.Clipboard()
	}

	// 1. Feedback modal: attachment hint + error banner are selectable & copyable.
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, true)
	a.openFeedbackDialog(false, false)
	a.subsystems.feedback.errKind = "send_failed"
	a.subsystems.feedback.errDetail = "HTTP 502 Bad Gateway: upstream timeout"

	tt := ui.NewTesterWith(a.view, 1200, 820, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Frame()

	hint := a.msg().FeedbackAttachmentsHint()
	if got := selectAndCopy(tt, hint, false); !strings.Contains(got, hint) {
		t.Fatalf("expected feedback attachment hint to be selectable/copyable, got %q (want %q)", got, hint)
	}

	fbErr := a.feedbackErrorText(a.msg())
	if got := selectAndCopy(tt, fbErr, true); got != fbErr {
		t.Fatalf("expected feedback error banner copy=%q, got %q", fbErr, got)
	}
	a.closeFeedbackDialog()
	tt.Frame()

	// 2. Agent daemon error banner is selectable & copyable.
	daemonErr := "daemon RPC disconnected: EOF on /tmp/kongd.sock"
	a.agent.providerStat.daemonErr = daemonErr
	tt.Frame()
	tt.Frame()
	if got := selectAndCopy(tt, daemonErr, true); got != daemonErr {
		t.Fatalf("expected daemon error banner copy=%q, got %q", daemonErr, got)
	}
	a.agent.providerStat.daemonErr = ""
	tt.Frame()

	// 3. Settings floating error banner is selectable & copyable.
	a.settings.inWindowOpen = true
	a.settingsError = "dial unix /tmp/kongd.sock: connection refused"
	tt.Frame()
	tt.Frame()
	if got := selectAndCopy(tt, a.settingsError, true); got != a.settingsError {
		t.Fatalf("expected settings error banner copy=%q, got %q", a.settingsError, got)
	}
	a.settingsError = ""
	a.settings.inWindowOpen = false
	tt.Frame()

	// 4. Expanded error toast body is selectable & copyable.
	toastBody := "ECONNRESET: TLS handshake failed while reaching relay"
	a.queueToast("error", a.msg().NotifStatusError(), toastBody)
	tt.Frame()
	tt.Frame()
	toastTitleRect, ok := tt.Find(a.msg().NotifStatusError())
	if !ok {
		t.Fatalf("expected error toast title in layout, texts=%v", tt.Texts())
	}
	tt.ClickAt(toastTitleRect.X+toastTitleRect.W/2, toastTitleRect.Y+toastTitleRect.H/2)
	tt.Frame()
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if got := selectAndCopy(tt, toastBody, true); got != toastBody {
		t.Fatalf("expected expanded toast error body copy=%q, got %q", toastBody, got)
	}

	// 5. File preview error empty card is selectable & copyable.
	fpErr := "permission denied reading /etc/kong/secret.key"
	fp := a.ensureFilePreviewPane(blk.ID)
	fp.path = "/etc/kong/secret.key"
	fp.kind = fileKindError
	fp.errText = fpErr
	blk.Kind = blockKindFilePreview
	tt.Frame()
	tt.Frame()
	if got := selectAndCopy(tt, fp.path+"\n\n"+fpErr, true); !strings.Contains(got, fpErr) {
		t.Fatalf("expected file preview error card copy to contain %q, got %q", fpErr, got)
	}
}
