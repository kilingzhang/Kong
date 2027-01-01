package settings

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// opened is what is known of the open request: what the list says until all of
// it is here. It reports false when nothing is.
func (v *deliveriesPen) opened() (sum deliverySummary, whole *agentproto.ScheduledTaskWebhookDelivery, ok bool) {
	dl := v.dl
	if d := dl.SelectedDelivery; d != nil && d.ID == dl.SelectedDeliveryID {
		whole, sum, ok = d, d.ScheduledTaskWebhookDeliverySummary, true
	}
	// The list may have been read again since.
	if i := slices.IndexFunc(dl.Deliveries, func(d deliverySummary) bool { return d.ID == dl.SelectedDeliveryID }); i >= 0 {
		sum, ok = dl.Deliveries[i], true
	}
	return sum, whole, ok
}

// one shows a request in full. back leads to the list, and is nil beside it.
func (v *deliveriesPen) one(c *ui.Context, back func()) {
	dl, tx := v.dl, v.tx
	sum, whole, ok := v.opened()
	if !ok {
		if back != nil {
			ui.Row(c.Key("one-head")).FillWidth().Height(46).Padding(0, 14, 0, 8).AlignItems(ui.Center).Shrink(0).Children(func() { v.backButton(c, back) })
		}
		if dl.SelectedDeliveryErr != "" {
			v.middle(c, v.errorMark(c), dl.SelectedDeliveryErr, "", nil)
		}
		return
	}
	head := ui.Row(c.Key("one-head")).FillWidth().Height(46).Padding(0, 12, 0, 20).Gap(8).AlignItems(ui.Center).Shrink(0)
	if back != nil {
		head.Padding(0, 12, 0, 8)
	}
	head.Children(func() {
		if back != nil {
			v.backButton(c, back)
		}
		v.resultMark(c, sum, 15)
		v.text(c, webhookDeliveryOutcomeLabel(tx, sum), kit.FontHeading, kit.WeightStrong, v.p.Text).Grow(1).MinWidth(0)
		v.iconButton(c, "sched-deliv-detail-delete", kit.WSTrashIcon, tx.SchedTaskDeliveryDeleteAction()).Disabled(dl.DeliveriesDeleting).OnClick(func() { v.remove(sum) })
	})
	ui.Scroll(c.Key("sched-task-delivery-detail-scroll")).TrackScroll(&dl.DeliveriesDetailScroll).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Padding(0, 20, 20, 20).Gap(16).Children(func() {
			v.result(c, sum)
			switch {
			case dl.SelectedDeliveryErr != "":
				ui.Text(c, dl.SelectedDeliveryErr).FontSize(kit.FontLabel).TextColor(v.p.Danger).Selectable()
			case whole == nil:
				v.loading(c, tx.SchedTaskDeliveryLoading())
			default:
				v.request(c, whole)
			}
		})
	})
}

func (v *deliveriesPen) backButton(c *ui.Context, back func()) {
	v.iconButton(c, "sched-deliv-back", kit.BackIcon, v.tx.SchedTaskDeliveryBack()).Disabled(v.dl.DeliveriesDeleting).OnClick(back)
}

// result says what came of a request, why, and what it was.
func (v *deliveriesPen) result(c *ui.Context, d deliverySummary) {
	tx := v.tx
	ui.Column(c.Key("result")).FillWidth().Gap(8).Children(func() {
		if text := webhookDeliveryExplained(tx, d); text != "" {
			ui.Text(c, text).FontSize(kit.FontBody).LineHeight(1.5).TextColor(v.p.Text).Selectable()
		}
		if d.Error != "" {
			tone, fill := v.secondary, v.p.Text.Alpha(.045)
			if webhookDeliveryKindOf(d) == deliveryFailed {
				tone, fill = v.p.Danger, v.p.Danger.Alpha(.08)
			}
			ui.Box(c.Key("why")).FillWidth().Padding(8, 11).Radius(8).Background(fill).Children(func() {
				ui.Text(c, d.Error).FontSize(kit.FontLabel).LineHeight(1.5).TextColor(tone).Selectable()
			})
		}
		at, signed := "", ""
		if t, ok := agentproto.ParseScheduledISO(d.ReceivedAt); ok {
			at = kit.ChatTime(tx, t, v.now) + t.Local().Format(":05")
		}
		if d.SignatureVerified {
			signed = tx.SchedTaskDeliverySigVerified()
		}
		ui.Text(c.Key("facts"), v.join(at, d.Method, d.ContentType, kit.FormatByteSize(int64(d.BodyBytes)), signed)).FontSize(kit.FontLabel).LineHeight(1.5).FontFeatures("tnum").TextColor(v.tertiary).Selectable()
	})
}

// request has what the request brought, and the prompt that was made of it.
func (v *deliveriesPen) request(c *ui.Context, d *agentproto.ScheduledTaskWebhookDelivery) {
	tx := v.tx
	if d.RenderedPrompt != "" {
		v.block(c, "prompt", tx.SchedTaskDeliveryPromptTitle(), d.RenderedPrompt, false)
	}
	if len(d.MissingFields) > 0 {
		ui.Row(c.Key("missing")).FillWidth().Margin(-8, 0, 0, 0).Gap(6).Children(func() {
			kit.StatusErrorIcon.DrawView(c, 12, v.p.Warning, sfsymbols.Medium, true).Shrink(0).Margin(2, 0, 0, 0)
			ui.Text(c, tx.SchedTaskDeliveryMissingFieldsFmt(strings.Join(d.MissingFields, ", "))).FontSize(kit.FontLabel).TextColor(v.secondary).Grow(1).MinWidth(0).Selectable()
		})
	}
	body, title := v.readable(c, d), tx.SchedTaskDeliveryBodyTitle()
	if d.BodyTruncated {
		title = tx.SchedTaskDeliveryBodyTruncatedTitle()
	}
	if body == "" {
		ui.Column(c.Key("no-body")).FillWidth().Gap(6).Children(func() {
			v.caption(c, title)
			v.text(c, tx.SchedTaskDeliveryEmptyBody(), kit.FontLabel, kit.WeightRegular, v.tertiary)
		})
	} else {
		v.block(c, "body", title, body, true)
	}
	if d.Query != "" {
		v.block(c, "query", tx.SchedTaskDeliveryQueryTitle(), d.Query, true)
	}
	if len(d.Headers) > 0 {
		v.headers(c, d.Headers)
	}
}

// readable is the body of a request, with JSON laid out in lines.
func (v *deliveriesPen) readable(c *ui.Context, d *agentproto.ScheduledTaskWebhookDelivery) string {
	type laidOut struct{ from, text string }
	kept := ui.Local(c.Root(), "sched-deliv-body", func() laidOut { return laidOut{} })
	if kept.from != d.Body {
		kept.from, kept.text = d.Body, d.Body
		var out bytes.Buffer
		if json.Indent(&out, []byte(d.Body), "", "  ") == nil {
			kept.text = out.String()
		}
	}
	return kept.text
}

// block is a longer text of a request, with a button to copy it.
func (v *deliveriesPen) block(c *ui.Context, key, title, text string, code bool) {
	ui.Column(c.Key(key)).FillWidth().Gap(4).Children(func() {
		ui.Row(c).FillWidth().Height(kit.TouchReach(c, 26)).AlignItems(ui.Center).Children(func() {
			v.caption(c, title).Grow(1).MinWidth(0)
			v.copyButton(c, "sched-deliv-copy-"+key, v.tx.SchedTaskWebhookCopyAction(), text).Margin(0, -8, 0, 0) // under the button that deletes
		})
		ui.Box(c).FillWidth().Padding(10, 12).Radius(8).Background(v.p.Text.Alpha(.035)).Children(func() {
			if !code {
				kit.MarkdownText(c, text, kit.MarkdownThemeOf(v.s.host, c, kit.MarkdownNotes, kit.FontBody)).FillWidth()
				return
			}
			ui.Text(c, text).FontSize(kit.FontLabel).LineHeight(1.6).Font(v.s.host.MonoFontFamily()).TextColor(v.p.Text).Selectable()
		})
	})
}

func (v *deliveriesPen) headers(c *ui.Context, headers map[string]string) {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	slices.Sort(names)
	all := make([]string, len(names))
	for i, name := range names {
		all[i] = name + ": " + headers[name]
	}
	ui.Column(c.Key("headers")).FillWidth().Gap(4).Children(func() {
		ui.Row(c).FillWidth().Height(kit.TouchReach(c, 26)).AlignItems(ui.Center).Children(func() {
			v.caption(c, v.tx.SchedTaskDeliveryHeadersTitle()).Grow(1).MinWidth(0)
			v.copyButton(c, "sched-deliv-copy-headers", v.tx.SchedTaskWebhookCopyAction(), strings.Join(all, "\n")).Margin(0, -8, 0, 0)
		})
		ui.Column(c).FillWidth().Padding(3, 12).Radius(8).Background(v.p.Text.Alpha(.035)).Children(func() {
			for i, name := range names {
				if i > 0 {
					v.line(c, "line-"+name)
				}
				row := ui.Row(c.Key("header-"+name)).FillWidth().Padding(6, 0).Gap(12).AlignItems(ui.Start)
				if !v.beside {
					row.Column().Gap(1)
				}
				row.Children(func() {
					label := v.text(c, name, kit.FontLabel, kit.WeightRegular, v.secondary).Font(v.s.host.MonoFontFamily()).Tooltip(name)
					value := ui.Text(c, headers[name]).FontSize(kit.FontLabel).Font(v.s.host.MonoFontFamily()).TextColor(v.p.Text).MinWidth(0).Selectable()
					if v.beside {
						label.Width(160).Shrink(0)
						value.Grow(1)
					}
				})
			}
		})
	})
}
