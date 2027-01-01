package chat

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// foot tells what the chat used so far, and can have the agent sum the chat up
// to make room. Where the agent's requests are known it has them by model.
func (d contextCard) foot() {
	ground := d.Tones.CardBg
	if d.T.Dark {
		ground = s.RGBA(0, 0, 0, .16)
	}
	bill := live.Memo(func() contextBill { return d.contextBill(d.use(), d.model.Get()) })
	round := s.Of()
	if d.sheet {
		round = s.Of(s.Radius(10), s.PaddingX(12))
	}
	ui.Column().Style(s.Width(s.Fill), s.Background(ground)).Children(func() {
		live.Show(func() bool { return len(bill().Models) == 0 }, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(10), round).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(d.sums)
				d.compact(false)
			})
		}, func() {
			ui.Column().Key("composer-ctx-footer-"+d.Blk.ID).Style(s.Width(s.Fill), s.Padding(10, 16, 12, 16), s.Gap(9), round).Children(func() {
				live.Show(func() bool { return len(bill().Models) > 1 }, func() { d.models(bill) })
				live.Show(d.Sv.IsCompacting, func() {
					d.label(d.Tx.AgentCompactingAction(), kit.FontLabel, d.Tones.Secondary).Style(s.FontWeight(kit.WeightMedium))
				}, func() {
					live.Show(func() bool { return bill().Sum.Total > 0 }, func() { d.costs(bill) }, d.kept)
				})
				d.compact(true)
			})
		})
	})
}

// kept says only how much the agent has in mind.
func (d contextCard) kept() {
	ui.Text(live.Of(func() string { return d.Tx.AgentContextTokensOnly(formatAgentTokenCount(d.use().Used)) })).
		Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(d.Tones.Secondary), s.SingleLine(true))
}

// sums is what the chat used, as its agent tells.
func (d contextCard) sums() {
	live.Show(d.Sv.IsCompacting, func() {
		d.label(d.Tx.AgentCompactingAction(), kit.FontLabel, d.Tones.Secondary).Style(s.FontWeight(kit.WeightMedium))
	}, func() {
		live.From(func() agentproto.TokenUsageSnapshot { return d.use().Usage }, func(use agentproto.TokenUsageSnapshot) {
			if use.TotalTokens <= 0 {
				d.kept()
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				d.label(d.Tx.AgentContextSessionTotal(), kit.FontCaption, d.Tones.Secondary).Style(s.FontWeight(kit.WeightMedium))
				d.label(d.Tx.AgentContextTokensOnly(formatAgentTokenCount(use.TotalTokens)), kit.FontCaption, d.P.Text).Style(s.FontWeight(kit.WeightStrong))
			})
			if use.InputTokens > 0 || use.CachedInputTokens > 0 || use.OutputTokens > 0 {
				d.label(d.Tx.AgentContextSessionBreakdown(formatAgentTokenCount(use.InputTokens), formatAgentTokenCount(use.CachedInputTokens), formatAgentTokenCount(use.OutputTokens)),
					kit.FontCaption, d.Tones.Tertiary)
			}
		})
	})
}

// compact is the button that has the agent sum the chat up.
func (d contextCard) compact(wide bool) {
	can := func() bool { return d.paneSupports(d.Blk, d.Pv, d.engine(), d.Host.SupportsManualCompactionForServer) }
	live.Show(can, func() {
		high, round := float32(28), float32(8)
		if d.sheet || kit.UsesTouchControls() {
			high, round = 38, 10
		}
		busy := live.Of(d.Sv.IsCompacting)
		label := live.Of(func() string {
			if busy() {
				return d.Tx.AgentCompactingAction()
			}
			return d.Tx.AgentCompactAction()
		})
		fill := func(ground, edge float32) s.Attr {
			return s.Of(s.Background(d.P.Accent.Alpha(ground)), s.BorderColor(d.P.Accent.Alpha(edge)))
		}
		btn := ui.ButtonBase().Key("composer-compact-btn-"+d.Blk.ID).Label(label).Disabled(busy).Style(
			s.Height(high), s.Padding(0, 12), s.Radius(round), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(.5), fill(.11, .28),
			s.Hover(fill(.16, .38)), s.Pressed(fill(.22, .45)), s.Disabled(s.Opacity(1), s.Background(d.Tones.CardBg), s.BorderColor(d.Tones.CardBorder)))
		if wide {
			btn.Style(s.Width(s.Fill))
		} else {
			btn.Style(s.NoShrink(true))
		}
		if !kit.MotionContextDisabled() && !kit.UsesTouchControls() {
			btn.Style(s.Pressed(s.Scale(.96)))
		}
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.TextColor(live.Of(func() s.Color {
				if busy() {
					return d.Tones.Tertiary
				}
				return d.P.Accent
			})))
		})
		btn.OnClick(func() {
			d.Pv.ReqDeck.ContextPopoverOpen = false
			d.agentCompactSession(d.sid())
		})
	})
}

// models choose whose use shows: that of all of them, or of one.
func (d contextCard) models(bill func() contextBill) {
	names := func() []string {
		names := []string{""}
		for _, m := range bill().Models {
			names = append(names, m.Model)
		}
		return names
	}
	ui.ScrollView().Key("composer-ctx-model-scroll-"+d.Blk.ID).Style(s.Width(s.Fill), s.Overflow(s.ScrollX)).ScrollbarAxes(false, false).Children(func() {
		ui.Row().Style(s.Gap(4)).Children(func() {
			ui.For(live.Of(names), func(name string) string { return name }, func(name string) { d.modelChip(name, bill) })
		})
	})
}

func (d contextCard) modelChip(name string, bill func() contextBill) {
	label, tip := d.Tx.AgentContextFilterAll(), d.Tx.AgentContextFilterAll()
	if name != "" {
		label, tip = contextModelName(name), name
	}
	is := live.Of(func() bool { return bill().Model == name })
	hovered, picked := d.surf().RowHover, s.Of(s.BorderWidth(.5), s.Background(d.ground), s.BorderColor(d.P.Text.Alpha(.14)), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, .05)}))
	if d.T.Dark {
		hovered, picked = s.RGBA(255, 255, 255, .055), s.Of(s.BorderWidth(.5), s.Background(s.RGBA(255, 255, 255, .13)), s.BorderColor(s.RGBA(255, 255, 255, .22)))
	}
	btn := ui.ButtonBase().Key("composer-ctx-model-"+d.Blk.ID+"-"+name).Label(label).Tooltip(tip).AccessSelected(is).Style(
		s.Height(22), s.Padding(0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Hover(s.Background(hovered)), s.Pressed(s.Background(d.P.Pressed)), kit.Holds(is, picked))
	lit := func() bool { return is() || btn.Hovering().Get() || btn.Pressing().Get() }
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.When(is, s.FontWeight(kit.WeightStrong)), s.SingleLine(true), s.TextColor(func() s.Color {
			if lit() {
				return d.P.Text
			}
			return d.Tones.Secondary
		}))
	})
	btn.OnClick(func() {
		if is() {
			d.model.Set("") // a second press shows all again
			return
		}
		d.model.Set(name)
	})
}

// costs are what was used: in all, its price, and how it divides.
func (d contextCard) costs(bill func() contextBill) {
	strong := func(text string, size float32, color s.Color) {
		d.label(text, size, color).Style(s.FontWeight(kit.WeightStrong), s.NoShrink(true))
	}
	type sum struct {
		contextCosts
		One bool
	}
	live.From(func() sum { now := bill(); return sum{now.Sum, now.Model != ""} }, func(now sum) {
		title := d.Tx.AgentContextSessionTotal()
		if now.One {
			title = d.Tx.AgentContextModelTotal()
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Row().Style(s.Gap(5), s.MinWidth(0)).Children(func() {
					d.label(title, kit.FontCaption, d.Tones.Secondary).Style(s.FontWeight(kit.WeightMedium), s.NoShrink(true))
					if now.Calls > 0 {
						d.label("·", kit.FontCaption, d.Tones.Tertiary).Style(s.NoShrink(true))
						d.label(d.Tx.AgentContextCallsFmt(strconv.Itoa(now.Calls)), kit.FontCaption, d.Tones.Tertiary).Style(s.NoShrink(true))
					}
				})
				ui.Row().Style(s.Gap(5), s.NoShrink(true)).Children(func() {
					strong(formatAgentTokenCount(now.Total), kit.FontLabel, d.P.Text)
					d.label("·", kit.FontCaption, d.Tones.Tertiary).Style(s.NoShrink(true))
					if cost, ok := wireinspector.FormatOptionalUSD(now.Cost, now.Priced); ok {
						strong(cost, kit.FontLabel, d.P.Text)
					} else {
						d.label(d.Tx.AgentContextCostUnpriced(), kit.FontCaption, d.Tones.Tertiary).Style(s.NoShrink(true))
					}
				})
			})
			ground, edge, line := d.ground, d.Tones.CardBorder, d.Tones.CardBorder
			if d.T.Dark {
				ground, edge, line = s.RGBA(0, 0, 0, .18), s.RGBA(255, 255, 255, .075), s.RGBA(255, 255, 255, .08)
			}
			part := func(grow float32, name string, count int64, after func()) {
				ui.Column().Style(s.Grow(grow), s.MinWidth(0), s.Padding(7, 10), s.Gap(2)).Children(func() {
					d.label(name, kit.FontCaption, d.Tones.Tertiary).Style(s.FontWeight(kit.WeightMedium))
					ui.Row().Style(s.Gap(5), s.Align(s.Baseline)).Children(func() {
						strong(formatAgentTokenCount(count), kit.FontLabel, d.P.Text)
						if after != nil {
							after()
						}
					})
				})
			}
			divider := func() { ui.Box().Style(s.Width(.5), s.Height(26), s.Background(line), s.NoShrink(true)) }
			ui.Row().Style(s.Width(s.Fill), s.Radius(8), s.Background(ground), s.BorderWidth(.5), s.BorderColor(edge)).Children(func() {
				part(1, d.Tx.AgentContextInput(), now.Input, nil)
				divider()
				part(1.35, d.Tx.AgentContextCached(), now.Cached, func() {
					if now.Input > 0 {
						strong(formatAgentContextCachePct(now.CacheRate), kit.FontCaption, wireinspector.CacheColor(now.CacheRate, d.P))
					}
				})
				divider()
				part(1, d.Tx.AgentContextOutput(), now.Output, nil)
			})
		})
	})
}
