//go:build darwin && !ios

package serverui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"

	"kong/internal/kongproto"
	"kong/locales"
)

var (
	trayMu   sync.Mutex
	tray     *mygo.Tray
	trayOpts Options
)

func run(ctx context.Context, opts Options) error {
	// The server has no windows and must not appear in the Dock or the menu
	// bar's application menu.
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	mygo.App.SetMenu(nil)
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		if ctx != nil && ctx.Err() != nil {
			mygo.App.Quit()
			return
		}
		trayMu.Lock()
		trayOpts = opts
		trayMu.Unlock()
		markReady()
		if opts.OnReady != nil {
			opts.OnReady()
		}
	})
	return mygo.App.Run()
}

func quit() {
	mygo.App.Quit()
}

func showConfirm(_ context.Context, title, message string) (bool, error) {
	tx := locales.In(i18n.Locale())
	res, err := mygo.Dialog.Message(mygo.MessageOptions{
		Type:          mygo.MessageQuestion,
		Title:         title,
		Message:       message,
		Buttons:       []string{tx.RemoteHostConfirmCancel(), tx.RemoteHostConfirmAllow()},
		DefaultButton: 0,
		CancelButton:  0,
	})
	if err != nil {
		return false, err
	}
	return res.Button == 1, nil
}

func (i *Indicator) show(_ context.Context, summary kongproto.RemoteHostIndicatorSummary) error {
	trayMu.Lock()
	defer trayMu.Unlock()
	if tray == nil {
		icon, err := iconPNG()
		if err != nil {
			return kongproto.RemoteHostAPIError(kongproto.ErrCodeIndicatorUnavailable, "The sharing indicator could not be created.")
		}
		tx := locales.In(i18n.Locale())
		t, err := mygo.NewTray(mygo.TrayOptions{
			ID:             "kong-server-sharing",
			Icon:           icon,
			IconIsTemplate: true,
			Title:          "",
			ToolTip:        tx.RemoteHostTrayStatus(),
			Menu:           trayMenu(trayOpts, summary),
		})
		if err != nil {
			return kongproto.RemoteHostAPIError(kongproto.ErrCodeIndicatorUnavailable, "The sharing indicator could not be created.")
		}
		tray = t
	}
	i.mu.Lock()
	i.shown = true
	i.summary = summary
	i.mu.Unlock()
	updateTrayTitle(summary)
	tray.SetMenu(trayMenu(trayOpts, summary))
	return nil
}

func (i *Indicator) update(summary kongproto.RemoteHostIndicatorSummary) {
	trayMu.Lock()
	defer trayMu.Unlock()
	updateTrayTitle(summary)
	if tray != nil {
		tray.SetMenu(trayMenu(trayOpts, summary))
	}
}

func (i *Indicator) hide() {
	trayMu.Lock()
	defer trayMu.Unlock()
	if tray != nil {
		tray.Destroy()
		tray = nil
	}
}

func updateTrayTitle(summary kongproto.RemoteHostIndicatorSummary) {
	if tray == nil {
		return
	}
	tx := locales.In(i18n.Locale())
	switch {
	case len(summary.Controllers) > 0:
		tray.SetTitle(tx.RemoteHostTrayControlling())
	case len(summary.Viewers) > 0:
		tray.SetTitle(tx.RemoteHostTraySharing())
	default:
		tray.SetTitle("")
	}
}

func trayMenu(opts Options, summary kongproto.RemoteHostIndicatorSummary) *mygo.Menu {
	tx := locales.In(i18n.Locale())
	items := []*mygo.MenuItem{
		{Label: tx.RemoteHostTrayStatus(), Disabled: true},
	}
	if line := formatIndicatorParticipants(tx.RemoteHostTrayControlling(), summary.Controllers); line != "" {
		items = append(items, &mygo.MenuItem{Label: line, Disabled: true})
	}
	if line := formatIndicatorParticipants(tx.RemoteHostTraySharing(), summary.Viewers); line != "" {
		items = append(items, &mygo.MenuItem{Label: line, Disabled: true})
	}
	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{Label: tx.RemoteHostTrayStopAll(), Click: func(*mygo.MenuItem, *mygo.Window) {
			if opts.OnStopAll != nil {
				go opts.OnStopAll()
			}
		}},
		&mygo.MenuItem{Label: tx.RemoteHostTrayQuitServer(), Click: func(*mygo.MenuItem, *mygo.Window) {
			if opts.OnQuit != nil {
				mygo.RunOnMain(opts.OnQuit)
			}
		}},
	)
	return mygo.NewMenu(items)
}

func formatIndicatorParticipants(prefix string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return ""
	}
	return prefix + ": " + strings.Join(out, ", ")
}

// iconPNG draws a small template glyph: a display with a dot that reads as a
// sharing badge. macOS tints it for the current menu bar appearance.
func iconPNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	black := color.RGBA{0, 0, 0, 255}
	for x := 6; x < 26; x++ {
		for y := 7; y < 22; y++ {
			if x == 6 || x == 25 || y == 7 || y == 21 {
				img.Set(x, y, black)
			}
		}
	}
	for x := 12; x < 20; x++ {
		img.Set(x, 25, black)
	}
	for x := 14; x < 18; x++ {
		img.Set(x, 23, black)
		img.Set(x, 24, black)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
