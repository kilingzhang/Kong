package browser

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// renderFindBar draws the find-in-page bar over the top-right of the page.
func (c *Controller) renderFindBar(
	key string, page *PageSurface, p kit.Palette, tx locales.Messages, touch func() bool, barW func() float32,
) {
	barH, btnSz, font := live.Three(func() (float32, float32, float32) {
		barH, btnSz, font := float32(34), float32(22), kit.FontLabel
		if touch() {
			barH, btnSz, font = 38, 28, kit.FontBody
		}
		return barH, btnSz, font
	})
	inputW := live.Of(func() float32 {
		btnSz, inputW := float32(22), float32(132)
		if touch() {
			btnSz, inputW = 28, 116
		}
		if w := barW(); w > 0 {
			inputW = max(48, w-btnSz*4-110)
		}
		return inputW
	})
	viewLive := func() bool { return page.BrowserView != nil && !page.BrowserView.IsDestroyed() }
	query := live.Of(func() string { return strings.TrimSpace(page.FindQuery) })
	noMatches := live.Of(func() bool { return query() == "" || page.FindMatches == 0 })

	bar := ui.Row().Key(key).Style(s.Position(s.Absolute), s.Top(6), s.Right(6), s.Height(barH), s.Padding(0, 6, 0, 8), s.Gap(5), s.Align(s.Center), s.Radius(9), s.Background(p.SurfaceRaised), s.BorderWidth(1), s.BorderColor(p.BorderStrong))
	bar.Style(live.Style(func() s.Attr {
		if w := barW(); w > 0 {
			return s.Width(w)
		}
		return s.Of()
	}))
	bar.Children(func() {
		kit.SearchIcon.StandardView(p.Muted).Style(s.NoShrink(true))

		in := ui.TextInputBase(live.Field(func() *string { return &page.FindQuery }))
		in.
			Placeholder(tx.RpBrowserFindPlaceholder()).Key(key+"-input").
			Style(s.Width(inputW), s.Grow(1), s.MinWidth(48), s.FontSize(font), s.TextColor(p.Text), s.PlaceholderColor(p.Muted)).
			Label(tx.RpBrowserFindPlaceholder())
		kit.FocusWanted(in, &page.FindPendingFocus, func() string { return page.FindQuery })
		in.OnChange(func() {
			c.find(page, mygo.FindOptions{MatchCase: page.FindMatchCase})
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				c.CloseFind(page)
				return true
			case ui.KeyEnter:
				if k.Mods&ui.Shift != 0 {
					c.find(page, mygo.FindOptions{FindNext: true, Backward: true, MatchCase: page.FindMatchCase})
				} else {
					c.find(page, mygo.FindOptions{FindNext: true, MatchCase: page.FindMatchCase})
				}
				return true
			}
			return false
		})

		countText := live.Of(func() string {
			countText := ""
			if query() != "" {
				if page.FindMatches > 0 {
					countText = tx.RpBrowserFindMatches(strconv.Itoa(page.FindActive), strconv.Itoa(page.FindMatches))
				} else if viewLive() {
					countText = tx.RpBrowserFindNoMatches()
				}
			}
			return countText
		})
		live.Show(func() bool { return countText() != "" }, func() {
			ui.Text(countText).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
		})

		aaBtn := ui.ButtonBase().Key(key+"-case").Style(s.Width(btnSz), s.Height(btnSz), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).KeepFocus().
			Label(tx.RpBrowserFindMatchCase()).Tooltip(tx.RpBrowserFindMatchCase())
		aaBtnDown := kit.Down(aaBtn)
		aaBtnOver := kit.Over(aaBtn)
		aaTone := live.Of(func() s.Color {
			switch {
			case page.FindMatchCase:
				return p.AccentOnContainer
			case aaBtnDown():
				return p.Text
			case aaBtnOver():
				return p.Text
			}
			return p.Muted
		})
		aaBtn.Style(live.Style(func() s.Attr {
			switch {
			case page.FindMatchCase:
				return s.Background(p.AccentContainer)
			case aaBtnDown():
				return s.Background(p.Pressed)
			case aaBtnOver():
				return s.Background(p.Hover)
			}
			return s.Of()
		}))
		aaBtn.Children(func() {
			ui.Text("Aa").Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(aaTone), s.SingleLine(true))
		})
		aaBtn.OnClick(func() { c.toggleFindMatchCase(page) })

		navBtn := func(suffix string, icon kit.IconRef, tip string, disabled bool, fn func()) {
			btn := ui.ButtonBase().Key(key+"-"+suffix).Style(s.Width(btnSz), s.Height(btnSz), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).KeepFocus().
				Label(tip).Tooltip(tip).Disabled(disabled)
			btnDown := kit.Down(btn)
			btnOver := kit.Over(btn)
			tone := live.Of(func() s.Color {
				switch {
				case disabled:
					return p.Tertiary
				case btnDown():
					return p.Text
				case btnOver():
					return p.Text
				}
				return p.Muted
			})
			btn.Style(live.Style(func() s.Attr {
				switch {
				case disabled:
					return s.Of()
				case btnDown():
					return s.Background(p.Pressed)
				case btnOver():
					return s.Background(p.Hover)
				}
				return s.Of()
			}))
			btn.Children(func() { icon.ActionView(tone) })
			btn.OnClick(fn)
		}
		live.View(func() {
			navBtn("prev", kit.RDChevronUpIcon, tx.ShortcutActionClientFindPrevious(), live.Read(noMatches), func() {
				c.find(page, mygo.FindOptions{FindNext: true, Backward: true, MatchCase: page.FindMatchCase})
			})
			navBtn("next", kit.RDChevronDownIcon, tx.ShortcutActionClientFindNext(), live.Read(noMatches), func() {
				c.find(page, mygo.FindOptions{FindNext: true, MatchCase: page.FindMatchCase})
			})
		})
		navBtn("close", kit.CloseIcon, tx.RpBrowserFindClose(), false, func() { c.CloseFind(page) })
	})
}

// renderLoadingLine draws a thin indeterminate progress line along the top of
// the page while a navigation loads.
func (c *Controller) renderLoadingLine(key string, p kit.Palette, disableMotion bool) {
	uc := ui.Current()
	ui.Box().Key(key).Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(2), s.Background(p.Border), s.Overflow(s.Clip)).Children(func() {
		bar := ui.Box().Key(key+"-bar").Style(s.Position(s.Absolute), s.Top(0), s.Height(2), s.Width(s.Percent(30)), s.Radius(1), s.Background(p.Accent))
		if disableMotion {
			bar.Style(s.Left(s.Percent(35)))
			return
		}
		phase := live.Of(func() float64 { return float64(uc.Now().UnixMilli()%1200) / 1200 })
		eased := live.Of(func() float64 { return phase() * phase() * (3 - 2*phase()) })
		bar.Style(live.Style(func() s.Attr { return s.Left(s.Percent(float32(eased() * 70))) }))
		live.Again(16 * time.Millisecond)
	})
}

// renderPageProblem says what went wrong with a page that still shows, over it.
// inset lifts it off the bottom of its parent.
func (c *Controller) renderPageProblem(key string, tx locales.Messages, page *PageSurface, inset func() float32) {
	live.Else(&inset, 0)
	msg := live.Of(func() string { return page.errorText(tx) })
	live.Show(func() bool { return msg() == "" }, func() {
		live.Sync(func() {
			page.dismissedErr = ""
		})
	}, func() {
		if live.Read(func() bool { return msg() == page.dismissedErr }) {
			return
		}
		kit.ProblemOver{
			Key: key, Message: live.Read(msg), Detail: live.Read(func() string { return page.errorDetail() }), Inset: live.Read(inset),
			Action: tx.UpdatesActionRetry(), OnAction: func() {
				c.Reload(page)
			},
			Dismiss: tx.AgentDismissNotice(), OnDismiss: func() {
				page.dismissedErr = msg()
			},
		}.Render()
	})
}
