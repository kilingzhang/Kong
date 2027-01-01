package settings

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// openRequest is what is known of a request that is open: what the list says
// until all of it is here. It is there when anything is.
type openRequest struct {
	there bool
	sum   deliverySummary
	whole *agentproto.ScheduledTaskWebhookDelivery
	err   string
}

func (v *deliveriesPen) request(id string) openRequest {
	dl := v.dl
	r := openRequest{err: dl.SelectedDeliveryErr}
	if d := dl.SelectedDelivery; d != nil && d.ID == id {
		r.whole, r.sum, r.there = d, d.ScheduledTaskWebhookDeliverySummary, true
	}
	// The list may have been read again since.
	if i := slices.IndexFunc(dl.Deliveries, func(d deliverySummary) bool { return d.ID == id }); i >= 0 {
		r.sum, r.there = dl.Deliveries[i], true
	}
	return r
}

// one shows a request in full, on its way out as it was last. back leads to the
// list, and is nil beside it.
func (v *deliveriesPen) one(id string, back func()) {
	dl, now := v.dl, new(openRequest)
	live.Sync(func() {
		if dl.SelectedDeliveryID == id {
			*now = v.request(id)
		}
	})
	deleting := live.Of(func() bool { return dl.DeliveriesDeleting })
	head := func(right, left float32) ui.Element {
		return ui.Row().Key("one-head").Style(style.Width(style.Fill), style.Height(46), style.Padding(0, right, 0, left), style.Gap(8), style.NoShrink(true))
	}
	left := float32(20)
	goBack := func() {}
	if back != nil {
		left = 8
		goBack = func() {
			v.iconButton("sched-deliv-back", kit.BackIcon, v.tx.SchedTaskDeliveryBack()).Disabled(deleting).OnClick(back)
		}
	}
	live.Show(func() bool { return now.there }, func() {
		head(12, left).Children(func() {
			goBack()
			live.From(func() deliverySummary { return now.sum }, func(sum deliverySummary) {
				v.resultMark(webhookDeliveryKindOf(sum), 15)
				v.text(webhookDeliveryOutcomeLabel(v.tx, sum), kit.FontHeading, kit.WeightStrong, v.p.Text).Style(style.Grow(1), style.MinWidth(0))
			})
			v.iconButton("sched-deliv-detail-delete", kit.WSTrashIcon, v.tx.SchedTaskDeliveryDeleteAction()).Disabled(deleting).OnClick(func() { v.remove(id) })
		})
		ui.ScrollView().Key("sched-task-delivery-detail-scroll").TrackScroll(dl.DeliveriesDetailScroll).Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(0, 20, 20, 20), style.Gap(16)).Children(func() {
				live.From(func() deliverySummary { return now.sum }, v.result)
				live.From(func() openRequest { return openRequest{err: now.err, whole: now.whole} }, func(r openRequest) {
					switch {
					case r.err != "":
						ui.Text(r.err).Style(style.FontSize(kit.FontLabel), style.TextColor(v.p.Danger)).Selectable()
					case r.whole == nil:
						v.loading(v.tx.SchedTaskDeliveryLoading())
					default:
						v.contents(r.whole)
					}
				})
			})
		})
	}, func() {
		if back != nil {
			head(14, left).Children(goBack)
		}
		live.From(func() string { return now.err }, func(err string) {
			if err != "" {
				v.middle(v.errorMark, err, "", nil)
			}
		})
	})
}

// result says what came of a request, why, and what it was.
func (v *deliveriesPen) result(d deliverySummary) {
	tx := v.tx
	ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		if text := webhookDeliveryExplained(tx, d); text != "" {
			ui.Text(text).Style(style.FontSize(kit.FontBody), style.LineHeight(1.5), style.TextColor(v.p.Text)).Selectable()
		}
		if d.Error != "" {
			tone, fill := v.secondary, v.p.Text.Alpha(.045)
			if webhookDeliveryKindOf(d) == deliveryFailed {
				tone, fill = v.p.Danger, v.p.Danger.Alpha(.08)
			}
			ui.Box().Style(style.Width(style.Fill), style.Padding(8, 11), style.Radius(8), style.Background(fill)).Children(func() {
				ui.Text(d.Error).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.5), style.TextColor(tone)).Selectable()
			})
		}
		signed := ""
		if d.SignatureVerified {
			signed = tx.SchedTaskDeliverySigVerified()
		}
		ui.Text(live.Of(func() string {
			at := ""
			if t, ok := agentproto.ParseScheduledISO(d.ReceivedAt); ok {
				at = kit.ChatTime(tx, t, v.now()) + t.Local().Format(":05")
			}
			return v.join(at, d.Method, d.ContentType, kit.FormatByteSize(int64(d.BodyBytes)), signed)
		})).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.5), style.FontFeatures("tnum"), style.TextColor(v.tertiary)).Selectable()
	})
}

// contents are what the request brought, and the prompt that was made of it.
func (v *deliveriesPen) contents(d *agentproto.ScheduledTaskWebhookDelivery) {
	tx := v.tx
	if d.RenderedPrompt != "" {
		v.block("prompt", tx.SchedTaskDeliveryPromptTitle(), d.RenderedPrompt, false)
	}
	if len(d.MissingFields) > 0 {
		ui.Row().Style(style.Width(style.Fill), style.MarginTop(-8), style.Gap(6), style.Align(style.Start)).Children(func() {
			kit.StatusErrorIcon.DrawView(12, v.p.Warning, sfsymbols.Medium, true).Style(style.NoShrink(true), style.MarginTop(2))
			ui.Text(tx.SchedTaskDeliveryMissingFieldsFmt(strings.Join(d.MissingFields, ", "))).Style(style.FontSize(kit.FontLabel), style.TextColor(v.secondary), style.Grow(1), style.MinWidth(0)).Selectable()
		})
	}
	title := tx.SchedTaskDeliveryBodyTitle()
	if d.BodyTruncated {
		title = tx.SchedTaskDeliveryBodyTruncatedTitle()
	}
	if d.Body == "" {
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			v.caption(title)
			v.text(tx.SchedTaskDeliveryEmptyBody(), kit.FontLabel, kit.WeightRegular, v.tertiary)
		})
	} else {
		v.block("body", title, readableBody(d.Body), true)
	}
	if d.Query != "" {
		v.block("query", tx.SchedTaskDeliveryQueryTitle(), d.Query, true)
	}
	if len(d.Headers) > 0 {
		v.headers(d.Headers)
	}
}

// readableBody is the body of a request, with JSON laid out in lines.
func readableBody(body string) string {
	var out bytes.Buffer
	if json.Indent(&out, []byte(body), "", "  ") == nil {
		return out.String()
	}
	return body
}

// titled is a part of a request under its title, with a button to copy it.
func (v *deliveriesPen) titled(key, title, copied string, part func()) {
	ui.Column().Key(key).Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(kit.TouchReach(26))).Children(func() {
			v.caption(title).Style(style.Grow(1), style.MinWidth(0))
			v.copyButton("sched-deliv-copy-"+key, live.Just(copied)).Style(style.MarginRight(-8)) // under the button that deletes
		})
		part()
	})
}

// block is a longer text of a request.
func (v *deliveriesPen) block(key, title, text string, code bool) {
	v.titled(key, title, text, func() {
		ui.Box().Style(style.Width(style.Fill), style.Padding(10, 12), style.Radius(8), style.Background(v.p.Text.Alpha(.035))).Children(func() {
			if !code {
				kit.MarkdownText(text, kit.MarkdownThemeOf(v.s.host, kit.MarkdownNotes, kit.FontBody)).Style(style.Width(style.Fill))
				return
			}
			ui.Text(text).Style(style.FontSize(kit.FontLabel), style.LineHeight(1.6), style.Font(v.s.host.MonoFontFamily()), style.TextColor(v.p.Text)).Selectable()
		})
	})
}

func (v *deliveriesPen) headers(headers map[string]string) {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	slices.Sort(names)
	all := make([]string, len(names))
	for i, name := range names {
		all[i] = name + ": " + headers[name]
	}
	mono := style.Font(v.s.host.MonoFontFamily())
	v.titled("headers", v.tx.SchedTaskDeliveryHeadersTitle(), strings.Join(all, "\n"), func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(3, 12), style.Radius(8), style.Background(v.p.Text.Alpha(.035))).Children(func() {
			for i, name := range names {
				if i > 0 {
					v.line(windowLine)
				}
				row := ui.Row().Style(style.Width(style.Fill), style.Padding(6, 0), style.Gap(12), style.Align(style.Start))
				if !v.beside {
					row.Style(style.Direction(style.Vertical), style.Gap(1))
				}
				row.Children(func() {
					label := v.text(name, kit.FontLabel, kit.WeightRegular, v.secondary).Style(mono).Tooltip(name)
					value := ui.Text(headers[name]).Style(style.FontSize(kit.FontLabel), mono, style.TextColor(v.p.Text), style.MinWidth(0)).Selectable()
					if v.beside {
						label.Style(style.Width(160), style.NoShrink(true))
						value.Style(style.Grow(1))
					}
				})
			}
		})
	})
}
