package browser

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// renderFindBar draws the find-in-page bar over the top-right of the page.
func (c *Controller) renderFindBar(
	uc *ui.Context, key string, page *PageSurface, p kit.Palette, tx locales.Messages, touch bool, barW float32,
) {
	barH, btnSz, inputW, font := float32(34), float32(22), float32(132), kit.FontLabel
	if touch {
		barH, btnSz, inputW, font = 38, 28, 116, kit.FontBody
	}
	if barW > 0 {
		inputW = max(48, barW-btnSz*4-110)
	}
	viewLive := page.BrowserView != nil && !page.BrowserView.IsDestroyed()
	query := strings.TrimSpace(page.FindQuery)
	noMatches := query == "" || page.FindMatches == 0

	bar := ui.Row(uc.Key(key)).Absolute().Top(6).Right(6).Height(barH).Padding(0, 6, 0, 8).Gap(5).
		AlignItems(ui.Center).Radius(9).Background(p.SurfaceRaised).Border(1, p.BorderStrong)
	if barW > 0 {
		bar.Width(barW)
	}
	bar.Children(func() {
		kit.SearchIcon.StandardView(uc, p.Muted).Shrink(0)

		in := ui.TextInputBase(uc.Key(key+"-input"), &page.FindQuery).
			Width(inputW).Grow(1).MinWidth(48).FontSize(font).TextColor(p.Text).PlaceholderColor(p.Muted).
			Placeholder(tx.RpBrowserFindPlaceholder()).Label(tx.RpBrowserFindPlaceholder())
		in.Bind(&page.FindHandle)
		if page.FindPendingFocus {
			page.FindPendingFocus = false
			page.FindHandle.SelectAll(uc)
		}
		in.OnChange(func() {
			c.find(page, mygo.FindOptions{MatchCase: page.FindMatchCase})
			uc.Services().Invalidate()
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
				uc.Services().Invalidate()
				return true
			}
			return false
		})

		countText := ""
		if query != "" {
			if page.FindMatches > 0 {
				countText = tx.RpBrowserFindMatches(strconv.Itoa(page.FindActive), strconv.Itoa(page.FindMatches))
			} else if viewLive {
				countText = tx.RpBrowserFindNoMatches()
			}
		}
		if countText != "" {
			ui.Text(uc, countText).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
		}

		aaBtn := ui.ButtonBase(uc.Key(key+"-case")).Size(btnSz, btnSz).Radius(5).Center().KeepFocus().
			Label(tx.RpBrowserFindMatchCase()).Tooltip(tx.RpBrowserFindMatchCase())
		aaTone := p.Muted
		if page.FindMatchCase {
			aaBtn.Background(p.AccentContainer)
			aaTone = p.AccentOnContainer
		} else if aaBtn.Pressed() {
			aaBtn.Background(p.Pressed)
			aaTone = p.Text
		} else if aaBtn.Hovered() {
			aaBtn.Background(p.Hover)
			aaTone = p.Text
		}
		aaBtn.Children(func() {
			ui.Text(uc, "Aa").FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(aaTone).SingleLine()
		})
		aaBtn.OnClick(func() { c.toggleFindMatchCase(page) })

		navBtn := func(suffix string, icon kit.IconRef, tip string, disabled bool, fn func()) {
			btn := ui.ButtonBase(uc.Key(key+"-"+suffix)).Size(btnSz, btnSz).Radius(5).Center().KeepFocus().
				Label(tip).Tooltip(tip).Disabled(disabled)
			tone := p.Muted
			if disabled {
				tone = p.Tertiary
			} else if btn.Pressed() {
				btn.Background(p.Pressed)
				tone = p.Text
			} else if btn.Hovered() {
				btn.Background(p.Hover)
				tone = p.Text
			}
			btn.Children(func() { icon.ActionView(uc, tone) })
			btn.OnClick(fn)
		}
		navBtn("prev", kit.RDChevronUpIcon, tx.ShortcutActionClientFindPrevious(), noMatches, func() {
			c.find(page, mygo.FindOptions{FindNext: true, Backward: true, MatchCase: page.FindMatchCase})
			uc.Services().Invalidate()
		})
		navBtn("next", kit.RDChevronDownIcon, tx.ShortcutActionClientFindNext(), noMatches, func() {
			c.find(page, mygo.FindOptions{FindNext: true, MatchCase: page.FindMatchCase})
			uc.Services().Invalidate()
		})
		navBtn("close", kit.CloseIcon, tx.RpBrowserFindClose(), false, func() { c.CloseFind(page) })
	})
}

// renderLoadingLine draws a thin indeterminate progress line along the top of
// the page while a navigation loads.
func (c *Controller) renderLoadingLine(uc *ui.Context, key string, p kit.Palette, disableMotion bool) {
	ui.Box(uc.Key(key)).Absolute().Top(0).Left(0).Right(0).Height(2).Background(p.Border).Clip().Children(func() {
		bar := ui.Box(uc.Key(key + "-bar")).Absolute().Top(0).Height(2).WidthPercent(30).Radius(1).Background(p.Accent)
		if disableMotion {
			bar.LeftPercent(35)
			return
		}
		phase := float64(uc.Now().UnixMilli()%1200) / 1200
		eased := phase * phase * (3 - 2*phase)
		bar.LeftPercent(float32(eased * 70))
		uc.After(16 * time.Millisecond)
	})
}

// renderPageProblem says what went wrong with a page that still shows, over it.
// inset lifts it off the bottom of its parent.
func (c *Controller) renderPageProblem(uc *ui.Context, key string, tx locales.Messages, page *PageSurface, inset float32) {
	msg := page.errorText(tx)
	if msg == "" {
		page.dismissedErr = ""
		return
	}
	if msg == page.dismissedErr {
		return
	}
	kit.ProblemOver{
		Key: key, Message: msg, Detail: page.errorDetail(), Inset: inset,
		Action: tx.UpdatesActionRetry(), OnAction: func() {
			c.Reload(page)
			uc.Services().Invalidate()
		},
		Dismiss: tx.AgentDismissNotice(), OnDismiss: func() {
			page.dismissedErr = msg
			uc.Services().Invalidate()
		},
	}.Render(uc)
}
