//go:build !ios && !android

package main

import (
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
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
	a.shell().OpenFeedbackDialog(false, false)
	a.shell().Feedback.ErrKind = "send_failed"
	a.shell().Feedback.ErrDetail = "HTTP 502 Bad Gateway: upstream timeout"

	tt := ui.NewTesterWith(a.view, 1200, 820, ui.TesterOptions{Dark: true})
	tt.Frame()
	tt.Frame()

	hint := a.msg().FeedbackAttachmentsHint()
	if got := selectAndCopy(tt, hint, false); !strings.Contains(got, hint) {
		t.Fatalf("expected feedback attachment hint to be selectable/copyable, got %q (want %q)", got, hint)
	}

	fbErr := a.msg().FeedbackErrSendFailedFmt(a.shell().Feedback.ErrDetail)
	if got := selectAndCopy(tt, fbErr, true); got != fbErr {
		t.Fatalf("expected feedback error banner copy=%q, got %q", fbErr, got)
	}
	if err := tt.Click(a.msg().ServerCancel()); err != nil {
		t.Fatalf("close feedback dialog: %v", err)
	}
	tt.Frame()

	// 2. Agent daemon error banner is selectable & copyable.
	daemonErr := "daemon RPC disconnected: EOF on /tmp/kongd.sock"
	a.chatCtrl().State.ProviderStat.DaemonErr = daemonErr
	tt.Frame()
	tt.Frame()
	if got := selectAndCopy(tt, daemonErr, true); got != daemonErr {
		t.Fatalf("expected daemon error banner copy=%q, got %q", daemonErr, got)
	}
	a.chatCtrl().State.ProviderStat.DaemonErr = ""
	tt.Frame()

	// 3. Settings floating error banner is selectable & copyable.
	a.settings.Window.InWindowOpen = true
	a.settingsError = "dial unix /tmp/kongd.sock: connection refused"
	tt.Frame()
	tt.Frame()
	if got := selectAndCopy(tt, a.settingsError, true); got != a.settingsError {
		t.Fatalf("expected settings error banner copy=%q, got %q", a.settingsError, got)
	}
	a.settingsError = ""
	a.settings.Window.InWindowOpen = false
	tt.Frame()

	// 4. Expanded error toast body is selectable & copyable.
	toastBody := "ECONNRESET: TLS handshake failed while reaching relay"
	a.shell().QueueToast("error", a.msg().NotifStatusError(), toastBody)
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
	errDir := t.TempDir()
	secretPath := filepath.Join(errDir, "secret.key")
	if err := os.WriteFile(secretPath, []byte("secret-payload"), 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(secretPath, 0o600) }()
	blk.Kind = blockKindFilePreview
	a.explorer().OpenPreviewTarget(blk.ID, kit.FilePreviewTarget{Path: secretPath}, errDir)
	tt.Frame()
	tt.Frame()
	snap, ok := a.explorer().PreviewSnapshot(blk.ID)
	if !ok || snap.KindName != "error" || snap.ErrText == "" {
		t.Fatalf("expected unreadable file to open fileKindError card, got ok=%v snap=%+v", ok, snap)
	}
	if got := selectAndCopy(tt, snap.Path+"\n\n"+snap.ErrText, true); !strings.Contains(got, snap.ErrText) {
		t.Fatalf("expected file preview error card copy to contain %q, got %q", snap.ErrText, got)
	}
}
