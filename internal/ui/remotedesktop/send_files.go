package remotedesktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// Files that go from this device to the computer on the screen.

const (
	// rdDroppedCopies starts the names of the folders that the picture copies
	// dropped files to (ViewIOS.swift).
	rdDroppedCopies = "kong-rd-drop-"
	rdFilesNewsFor  = 3500 * time.Millisecond
)

// rdSpot is a place of the computer's screen, as parts of it.
type rdSpot struct{ x, y float64 }

// sendFiles puts files of this device on the computer's desktop. Files that
// were dropped at a spot of its screen go on into the window there.
func (r *Controller) sendFiles(paths []string, at *rdSpot) {
	st := r.remoteDesktopState()
	if st.client == nil {
		return
	}
	tx := r.host.Tx()
	if len(paths) == 0 {
		r.toastFor(st, tx.RemoteDesktopFilesFailed(), rdFilesNewsFor)
		return
	}
	client, gen := st.client, st.gen
	by := kongrpc.DesktopSend{SessionID: st.sessionID, LeaseID: st.leaseID}
	name := kit.FirstDisplayHostLabelOr(tx.RemoteDesktopTitle(), st.label)
	r.toastFor(st, tx.RemoteDesktopFilesSending(len(paths)), 0)
	go func() {
		ctx := context.Background()
		saved, _ := client.SendToDesktop(ctx, paths, by)
		forgetDroppedCopies(paths)
		var drop kongproto.RemoteHostFileDrop
		if at != nil && len(saved) > 0 && by.LeaseID != "" {
			// An older computer cannot do it: the files are on its desktop.
			_ = client.Call(ctx, "remotehost.file.drop", kongproto.RemoteHostFileDropInput{
				SessionID: by.SessionID, LeaseID: by.LeaseID, Paths: saved, X: at.x, Y: at.y,
			}, &drop)
		}
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			r.toastFor(cur, filesSentText(tx, name, len(saved), len(paths), drop), rdFilesNewsFor)
		})
	}()
}

// filesSentText says where the files are now.
func filesSentText(tx locales.Messages, computer string, sent, of int, drop kongproto.RemoteHostFileDrop) string {
	switch {
	case sent == 0:
		return tx.RemoteDesktopFilesFailed()
	case sent < of:
		return tx.RemoteDesktopFilesSome(sent, of, computer)
	case drop.Taken && drop.App != "":
		return tx.RemoteDesktopFilesDropped(sent, drop.App)
	case drop.App != "":
		return tx.RemoteDesktopFilesNotTaken(drop.App, computer)
	}
	return tx.RemoteDesktopFilesOnDesktop(sent, computer)
}

// forgetDroppedCopies deletes the copies that a phone made of dropped files.
func forgetDroppedCopies(paths []string) {
	for _, path := range paths {
		for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if strings.HasPrefix(filepath.Base(dir), rdDroppedCopies) {
				_ = os.RemoveAll(dir)
				break
			}
		}
	}
}

// dropsIntoWindows reports whether files let go over the picture go into the
// window there.
func (r *Controller) dropsIntoWindows(st *remoteDesktopState) bool {
	return st.surface != nil && st.leaseID != "" && r.remoteIsMac(st)
}

// renderDropHint says where dragged files go. The windows stay in view, since
// one of them may be meant.
func (r *Controller) renderDropHint(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	words := live.Of(func() string {
		if r.dropsIntoWindows(st) {
			return tx.RemoteDesktopDropIntoWindow()
		}
		return tx.RemoteDesktopDropOnDesktop()
	})
	ui.Box().Key("rd-drop-overlay").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.BorderWidth(2), s.BorderColor(ch.accent)).IgnoreInput(true).Children(func() {
		ui.Row().Style(s.Position(s.Absolute), s.Top(12), s.Left(12), s.Right(12), s.Justify(s.Center)).Children(func() {
			ui.Row().Style(s.Padding(10, 16), s.Gap(8), s.Radius(14), s.Align(s.Center), s.Background(s.RGBA(17, 19, 27, 0.92)), s.BorderWidth(1), s.BorderColor(ch.accent.Alpha(0.65)), s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: 0, Color: s.RGBA(0, 0, 0, 0.45)})).Children(func() {
				kit.RDDropFileIcon.StandardView(ch.accent).Style(s.NoShrink(true))
				ui.Text(words).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgPrimary))
			})
		})
	})
}
