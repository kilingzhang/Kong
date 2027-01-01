package approvals

import (
	"math"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// form is what a server of tools wants from the user: to fill in some fields, to
// open a page, or only to agree.
func (cd card) form() {
	fields := cd.req.ElicitationFields
	box := ui.Column().Key("form-"+cd.req.ID).Focusable().Role(ui.RoleRegion).Label(cd.tx.AgentReqMcpTitle()).
		Style(cd.docked(), s.Padding(12, 14), s.Gap(10))
	line := func() { ui.Box().Style(s.Height(0.5), s.Width(s.Fill), s.Background(cd.tones.CardBorder)) }
	box.Children(func() {
		cd.formHead()
		if len(fields) > 0 {
			line()
			ui.ScrollView().ScrollbarAxes(false, true).ScrollbarStyle(kit.AgentReqScrollbarStyle(cd.tones)).
				Style(s.Width(s.Fill), s.MinWidth(0), live.Style(func() s.Attr { return s.MaxHeight(cd.formRoom()) })).
				Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Padding(2, 8, 4, 0), s.MinWidth(0)).Children(func() {
						for i, f := range fields {
							cd.formField(i, f)
						}
					})
				})
		}
		line()
		cd.formFoot(len(fields) > 0)
	})
	no := cd.decline
	if len(fields) > 0 {
		no = cd.cancel
	}
	cd.keys(box, cd.agree, no)
}

func (cd card) cancel() { cd.answer(agentproto.RequestDecision{Action: "cancel"}) }

// agree sends the form, once it is filled in as it should be.
func (cd card) agree() {
	if !cd.formReady() {
		return
	}
	d := agentproto.RequestDecision{Action: "accept"}
	if len(cd.req.ElicitationFields) > 0 {
		d.Answers = buildMcpFormAnswers(cd.req, cd.draft())
	}
	cd.allow(d)
}

func (cd card) formReady() bool { return isMcpFormValid(cd.tx, cd.req, cd.draft()) }

// beyondForm is how much of a window's height is taken by all but the fields of
// a form: the title bar, the rest of the card and the message box below it.
const beyondForm = 400

// formRoom is how high the fields may get before they scroll.
func (cd card) formRoom() float32 {
	if vp := cd.host.Viewport(); vp.DockedComposer && vp.IsCompactOrShort() {
		if vp.KeyboardOpen {
			return 132
		}
		return 180
	}
	if h := ui.Current().Size().Get().Height; h > 0 {
		return min(340, max(140, h-beyondForm))
	}
	return 340
}

func (cd card) formHead() {
	p, tones, req := cd.p, cd.tones, cd.req
	server := strings.TrimSpace(req.ServerName)
	ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinHeight(24), s.Gap(8), s.Align(s.Center), s.Wrap(true), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Gap(7), s.Align(s.Center), s.Grow(1), s.Shrink(1), s.MinWidth(120)).Children(func() {
				kit.ExtensionIcon.StandardView(p.Accent).Style(s.NoShrink(true))
				ui.Text(cd.tx.AgentReqMcpTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text),
					s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1))
				cd.translationState()
			})
			live.Show(func() bool { return cd.fromHelper() || server != "" || req.ForwardedToDispatcher || cd.queue() > 1 }, func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.NoShrink(true)).Children(func() {
					cd.helper()
					if server != "" {
						ui.Box().Style(s.Padding(2, 8), s.Radius(6), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder), s.NoShrink(true)).Children(func() {
							ui.Text(server).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true))
						})
					}
					if req.ForwardedToDispatcher {
						kit.AgentReqPillBadge(p.InfoContainer, p.Info.Alpha(0.28), p.InfoOnContainer, cd.tx.AgentReqForwardedDispatcher(), false)
					}
					cd.count()
				})
			})
		})
		if strings.TrimSpace(req.Reason) != "" {
			cd.reason(kit.FontBody)
		}
		if len(req.PushHooks) > 0 {
			cd.warning(cd.tx.AgentReqPushHooksWarningFmt(strings.Join(req.PushHooks, ", ")))
		}
		if address := strings.TrimSpace(req.ElicitationURL); address != "" {
			cd.page(address)
		}
	})
}

// page is the address of the page the server wants the user to open.
func (cd card) page(address string) {
	p, tones := cd.p, cd.tones
	ui.Row().Style(s.Width(s.Fill), s.Padding(6, 8, 6, 10), s.Gap(8), s.Radius(8), s.Background(p.SurfaceSubtle),
		s.BorderWidth(0.5), s.BorderColor(tones.CardBorder), s.Align(s.Center), s.MinWidth(0)).Children(func() {
		kit.GlobeIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
		ui.Text(address).Style(s.Font(cd.mono), s.FontSize(cd.host.ScaledCardMonoFont(kit.FontCaption)), s.TextColor(p.Text),
			s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
		open := ui.ButtonBase().Label(cd.tx.AgentReqOpenURL()).
			OnClick(func() { cd.host.OpenInternalBrowserURL(cd.blockID, cd.session(), address) }).
			Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(p.Canvas.Mix(p.Text, 0.04)), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder), cd.quiet()).
			Children(func() {
				ui.Text(cd.tx.AgentReqOpenURL()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
				kit.ExternalOpenIcon.StandardView(tones.Secondary).Style(s.NoShrink(true))
			})
		kit.ApplyInteractivePressScale(open, 0.96, 1, false)
	})
}

// formButton is one of the buttons under a form. A look with a ground of its
// own stays under the pointer's.
func (cd card) formButton(label string, side float32, ink s.Color, do, more func(), look ...s.Attr) ui.Element {
	btn := ui.ButtonBase().Label(label).OnClick(do).Group().
		Style(s.Height(touchSize(28)), s.Padding(0, side), s.Radius(8), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Style(look...)
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true))
		if more != nil {
			more()
		}
	})
	return btn
}

func (cd card) formFoot(fill bool) {
	live.From(live.Of(cd.busy), func(busy bool) {
		p, tones, tx := cd.p, cd.tones, cd.tx
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			if fill {
				no := cd.formButton(tx.AgentReqCancel(), 10, tones.Secondary, func() {
					kit.PlayTouchHapticLight()
					cd.cancel()
				}, cd.escapeKey, cd.quiet()).Disabled(busy)
				kit.ApplyTouchPressScale(no, 0.95, false)
			} else {
				no := ui.ButtonBase().Label(tx.AgentReqDecline()).Disabled(busy).Group().OnClick(func() {
					kit.PlayTouchHapticWarning()
					cd.decline()
				}).Style(s.Height(touchSize(28)), s.Padding(0, 10), s.Radius(8), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					kit.Hovered(s.Background(p.DangerContainer.Alpha(0.68))), s.Pressed(s.Background(p.DangerContainer))).Children(func() {
					ui.Text(tx.AgentReqDecline()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(tones.Secondary), s.SingleLine(true),
						s.GroupHover(s.TextColor(p.DangerOnContainer)), s.GroupPressed(s.TextColor(p.DangerOnContainer)))
					cd.escapeKey()
				})
				kit.ApplyTouchPressScale(no, 0.95, false)
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				if !fill && cd.req.AllowSessionScope {
					all := cd.formButton(tx.AgentReqAllowSession(), 10, p.Text, func() {
						kit.PlayTouchHapticSelection()
						cd.allow(agentproto.RequestDecision{Action: "acceptForSession"})
					}, nil, s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder),
						kit.Hovered(s.Background(cd.surf.RowHover)), s.Pressed(s.Background(p.Pressed))).Disabled(busy)
					kit.ApplyTouchPressScale(all, 0.96, false)
				}
				cd.formYes(fill, busy)
			})
		})
	})
}

// formYes is the button that sends the form, gray until it can.
func (cd card) formYes(fill, busy bool) {
	p, tones := cd.p, cd.tones
	label := cd.tx.AgentReqAllowOnce()
	if fill {
		label = cd.tx.AgentReqSubmit()
	}
	gray := p.Text.Alpha(0.07)
	if cd.dark {
		gray = s.RGB(255, 255, 255).Alpha(0.09)
	}
	ready := live.Of(func() bool { return !busy && cd.formReady() })
	btn := ui.ButtonBase().Label(label).Disabled(func() bool { return !ready() }).OnClick(func() {
		kit.PlayTouchHapticSuccess()
		cd.agree()
	}).Style(s.Height(touchSize(28)), s.Padding(0, 14), s.Radius(8), s.Gap(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(gray), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder.Alpha(0.6)),
		s.When(ready, s.Background(p.Accent), s.BorderWidth(0), s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.24), Inset: true}),
			kit.Hovered(s.Background(p.Accent.Alpha(0.92))), s.Pressed(s.Background(p.Accent.Alpha(0.84)))))
	kit.ApplyInteractivePressScale(btn, 0.96, 1, false)
	cd.isPrimary(btn)
	btn.Children(func() {
		live.From(ready, func(ready bool) {
			ink := tones.Tertiary
			if ready {
				ink = p.AccentOnSolid
			}
			ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(ink), s.SingleLine(true))
			kit.AgentRenderReturnKeycap(cd.dark, p, tones, ready)
		})
	})
}

func formatMcpNumber(v float64) string {
	if !math.IsNaN(v) && !math.IsInf(v, 0) && v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func formatMcpRangeFloatHint(tx locales.Messages, minPtr, maxPtr *float64) string {
	switch {
	case minPtr != nil && maxPtr != nil:
		return tx.AgentReqRangeMinMax(formatMcpNumber(*minPtr), formatMcpNumber(*maxPtr))
	case minPtr != nil:
		return tx.AgentReqRangeMin(formatMcpNumber(*minPtr))
	case maxPtr != nil:
		return tx.AgentReqRangeMax(formatMcpNumber(*maxPtr))
	default:
		return ""
	}
}

func formatMcpRangeIntHint(tx locales.Messages, minPtr, maxPtr *int) string {
	var minF, maxF *float64
	if minPtr != nil {
		v := float64(*minPtr)
		minF = &v
	}
	if maxPtr != nil {
		v := float64(*maxPtr)
		maxF = &v
	}
	return formatMcpRangeFloatHint(tx, minF, maxF)
}

func seedMcpFormDefaults(req agentproto.PendingRequest, draft DraftState) {
	if req.Kind != agentproto.PendingRequestMcpElicitation || len(req.ElicitationFields) == 0 {
		return
	}
	seedKey := "__mcp_seeded_" + req.ID
	if draft.otherSelected(seedKey) {
		return
	}
	draft.setOtherSelected(seedKey, true)
	for _, f := range req.ElicitationFields {
		if existing := draft.answersFor(f.Name); len(existing) > 0 {
			continue
		}
		if len(f.Default) > 0 {
			draft.setAnswers(f.Name, append([]string(nil), f.Default...))
		} else if f.Type == "boolean" {
			draft.setAnswers(f.Name, []string{"false"})
		}
	}
}

func validateMcpField(tx locales.Messages, f agentproto.ElicitationField, vals []string) (bool, string) {
	switch f.Type {
	case "boolean":
		if len(vals) > 0 {
			s := strings.TrimSpace(vals[0])
			if strings.EqualFold(s, "true") || strings.EqualFold(s, "false") || s == "1" || s == "0" {
				return true, ""
			}
		}
		return !f.Required, ""
	case "integer":
		raw := ""
		if len(vals) > 0 {
			raw = strings.TrimSpace(vals[0])
		}
		if raw == "" {
			return !f.Required, ""
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return false, tx.AgentReqInvalidNumber()
		}
		fv := float64(n)
		if (f.MinValue != nil && fv < *f.MinValue) || (f.MaxValue != nil && fv > *f.MaxValue) {
			return false, formatMcpRangeFloatHint(tx, f.MinValue, f.MaxValue)
		}
		return true, ""
	case "number":
		raw := ""
		if len(vals) > 0 {
			raw = strings.TrimSpace(vals[0])
		}
		if raw == "" {
			return !f.Required, ""
		}
		fv, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
			return false, tx.AgentReqInvalidNumber()
		}
		if (f.MinValue != nil && fv < *f.MinValue) || (f.MaxValue != nil && fv > *f.MaxValue) {
			return false, formatMcpRangeFloatHint(tx, f.MinValue, f.MaxValue)
		}
		return true, ""
	case "array":
		count := 0
		if len(f.Options) == 0 && len(vals) == 1 && strings.Contains(vals[0], ",") {
			for _, part := range strings.Split(vals[0], ",") {
				if strings.TrimSpace(part) != "" {
					count++
				}
			}
		} else {
			for _, v := range vals {
				if strings.TrimSpace(v) != "" {
					count++
				}
			}
		}
		if count == 0 {
			if f.Required || (f.MinItems != nil && *f.MinItems > 0) {
				return false, ""
			}
			return true, ""
		}
		if (f.MinItems != nil && count < *f.MinItems) || (f.MaxItems != nil && count > *f.MaxItems) {
			return false, formatMcpRangeIntHint(tx, f.MinItems, f.MaxItems)
		}
		return true, ""
	default:
		raw := ""
		if len(vals) > 0 {
			raw = vals[0]
			if !f.IsSecret {
				raw = strings.TrimSpace(raw)
			}
		}
		if raw == "" {
			return !f.Required, ""
		}
		ln := len([]rune(raw))
		if (f.MinLength != nil && ln < *f.MinLength) || (f.MaxLength != nil && ln > *f.MaxLength) {
			return false, formatMcpRangeIntHint(tx, f.MinLength, f.MaxLength)
		}
		return true, ""
	}
}

func isMcpFormValid(tx locales.Messages, req agentproto.PendingRequest, draft DraftState) bool {
	if len(req.ElicitationFields) == 0 {
		return true
	}
	seeded := draft.otherSelected("__mcp_seeded_" + req.ID)
	for _, f := range req.ElicitationFields {
		vals := draft.answersFor(f.Name)
		if len(vals) == 0 && !seeded {
			if len(f.Default) > 0 {
				vals = f.Default
			} else if f.Type == "boolean" {
				vals = []string{"false"}
			}
		}
		if ok, _ := validateMcpField(tx, f, vals); !ok {
			return false
		}
	}
	return true
}

func buildMcpFormAnswers(req agentproto.PendingRequest, draft DraftState) map[string][]string {
	out := make(map[string][]string, len(req.ElicitationFields))
	for _, f := range req.ElicitationFields {
		vals := draft.answersFor(f.Name)
		switch f.Type {
		case "boolean":
			if len(vals) == 0 {
				if len(f.Default) > 0 {
					vals = f.Default
				} else {
					vals = []string{"false"}
				}
			}
			s := strings.TrimSpace(vals[0])
			if strings.EqualFold(s, "true") || s == "1" {
				out[f.Name] = []string{"true"}
			} else {
				out[f.Name] = []string{"false"}
			}
		case "array":
			var items []string
			if len(f.Options) == 0 && len(vals) == 1 && strings.Contains(vals[0], ",") {
				for _, part := range strings.Split(vals[0], ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						items = append(items, trimmed)
					}
				}
			} else {
				for _, v := range vals {
					if strings.TrimSpace(v) != "" {
						items = append(items, v)
					}
				}
			}
			if len(items) > 0 || f.Required {
				if items == nil {
					items = []string{}
				}
				out[f.Name] = items
			}
		default:
			raw := ""
			if len(vals) > 0 {
				raw = vals[0]
				if !f.IsSecret {
					raw = strings.TrimSpace(raw)
				}
			}
			if raw != "" || f.Required {
				out[f.Name] = []string{raw}
			}
		}
	}
	return out
}
