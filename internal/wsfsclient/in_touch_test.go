//go:build !ios && !android

package wsfsclient

import (
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/kongproto"
)

func TestInTouchWithAHostThatWasHeard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New(Options{Attachment: kongproto.WorkspaceAttachment{AttachmentID: "a", CapabilityToken: "t"}})
		defer c.Close(false)
		is := func(want bool, when string) {
			t.Helper()
			if c.InTouch() != want {
				t.Errorf("%s: in touch %v", when, !want)
			}
		}
		is(true, "with a lease the host has just given")
		time.Sleep(time.Minute)
		is(false, "after a minute of silence")
		c.handleChangeEvent(kongproto.WSFSChangeEvent{Type: "ping"})
		is(true, "after a sign of life")
		c.down.Store(true)
		is(false, "after a request without an answer")
		c.Reuse(c.Attachment())
		is(true, "after the host lent the folder again")
		c.revoke()
		is(false, "after the host took the folder back")
	})
}
