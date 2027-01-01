package devices

import (
	"context"
	"errors"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// AskUIState is what the app shows of asking a nearby device and of links
// (docs/specs/devices.md 2.3 and 3.4): the asks this device sent and the
// question on it, from the local server's asks event; on a phone, the ask
// it runs itself; the link being confirmed; and the devices it already told
// the user about.
type AskUIState struct {
	Asks kongproto.DevicesAsks
	// Phone is the ask a phone runs itself: a phone has no server.
	Phone       *kongproto.DevicesAskOutgoing
	phoneCancel context.CancelFunc
	// errs holds asks that failed before the server took them, and pending
	// the ones it has not answered yet, by device key.
	errs    map[string]string
	pending map[string]bool
	// hidden holds finished asks the user moved past.
	hidden    map[string]bool
	Answering bool
	notified  string
	Link      LinkConfirmState
	// known is the list of devices already shown, so a device that joins
	// shows one notice; shown holds the devices whose joining this device
	// showed in place.
	known     map[string]bool
	knownSelf string
	shown     map[string]bool
	// lookedAt is when a shown nearby list last started looking.
	lookedAt time.Time
}

// nearbyLookEvery is how often a shown nearby list looks again, so a device
// that opens Kong shows up without a click.
const nearbyLookEvery = 15 * time.Second

// keepLooking looks for nearby devices again while a list of them shows.
func (d *Controller) keepLooking() {
	st := &d.Ask
	if d.RemoteHosts.Disc.DiscoverLoading || time.Since(st.lookedAt) < nearbyLookEvery {
		return
	}
	st.lookedAt = time.Now()
	d.host.RunHubUIUpdate(d.DiscoverRemoteHostsAsync)
}

// RenderConnectPanel renders the Connect panel inline, for onboarding.
func (d *Controller) RenderConnectPanel(p kit.Palette) {
	d.renderConnectBody(p, connectOpts{inline: true})
}

// LinkConfirmState is the "Join {device}'s devices?" dialog for a link.
type LinkConfirmState struct {
	Open   bool
	Raw    string
	Name   string
	Saving bool
	Err    string
}

const (
	questionNoticeID = "devices-question"
	// askStartTimeout covers bringing up a link to a device seen nearby and
	// its first answer.
	askStartTimeout = 70 * time.Second
	// joinTimeout covers bringing up a link to a device first seen in a
	// link, and its answer.
	joinTimeout = 40 * time.Second
)

func (st *AskUIState) init() {
	if st.errs == nil {
		st.errs = map[string]string{}
		st.pending = map[string]bool{}
		st.hidden = map[string]bool{}
		st.shown = map[string]bool{}
	}
}

// ApplyDevicesAsks takes the local server's questions and asks.
func (d *Controller) ApplyDevicesAsks(serverID string, asks kongproto.DevicesAsks) {
	if kit.NormalizeServerID(serverID) != localServerID {
		return
	}
	st := &d.Ask
	st.init()
	st.Asks = asks
	for _, o := range asks.Asks {
		delete(st.pending, o.Device)
		if o.State == kongproto.AskAdded && !st.shown[o.Device] {
			st.shown[o.Device] = true
			d.host.RefreshDevicesAsync()
			d.host.SyncRemoteHostsFromLocalServer()
		}
	}
	tx := d.host.Tx()
	if q, ok := d.question(); ok {
		if st.notified != q.ID {
			st.notified = q.ID
			d.host.NotifyDevicesQuestion(questionNoticeID, questionTitle(tx, q), tx.DevicesQuestionNotice(kongproto.FormatAskNumber(q.Number)))
		}
	} else if st.notified != "" {
		st.notified = ""
		d.host.ClearDevicesNotice(questionNoticeID)
	}
	d.host.InvalidateAllWindows()
}

// question returns the question on this device, if any.
func (d *Controller) question() (kongproto.DevicesAskQuestion, bool) {
	if !d.host.IsDesktopPlatform() || len(d.Ask.Asks.Questions) == 0 {
		return kongproto.DevicesAskQuestion{}, false
	}
	return d.Ask.Asks.Questions[0], true
}

func questionTitle(tx locales.Messages, q kongproto.DevicesAskQuestion) string {
	name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), q.Name)
	if q.Joining {
		return tx.DevicesQuestionJoinTitle(name)
	}
	return tx.DevicesQuestionAddTitle(name)
}

// askFor returns the ask this device sent to the device with key that the
// user has not moved past.
func (d *Controller) askFor(key string) (kongproto.DevicesAskOutgoing, bool) {
	st := &d.Ask
	st.init()
	if msg, ok := st.errs[key]; ok {
		return kongproto.DevicesAskOutgoing{Device: key, State: kongproto.AskFailed, Error: msg}, true
	}
	if o := st.Phone; o != nil && o.Device == key && !st.hidden[o.ID] {
		return *o, true
	}
	for i := len(st.Asks.Asks) - 1; i >= 0; i-- {
		if o := st.Asks.Asks[i]; o.Device == key && !st.hidden[o.ID] {
			return o, true
		}
	}
	if st.pending[key] {
		return kongproto.DevicesAskOutgoing{Device: key, State: kongproto.AskWaiting}, true
	}
	return kongproto.DevicesAskOutgoing{}, false
}

// moveOnFromAsks hides the asks that ended, so a sheet opened again starts
// clean.
func (d *Controller) moveOnFromAsks() {
	st := &d.Ask
	st.init()
	for _, o := range st.Asks.Asks {
		if o.Done() {
			st.hidden[o.ID] = true
		}
	}
	if st.Phone != nil && st.Phone.Done() {
		st.Phone = nil
	}
	clear(st.errs)
}

// AskNearby asks a nearby device to add this one (docs/specs/devices.md
// 2.3): a computer through its own server, a phone by itself.
func (d *Controller) AskNearby(item kongproto.DiscoveredHost) {
	card := item.LinkCard()
	key := card.DeviceKey()
	if key == "" {
		return
	}
	st := &d.Ask
	st.init()
	delete(st.errs, key)
	if o, ok := d.askFor(key); ok && o.ID != "" {
		st.hidden[o.ID] = true
	}
	if !d.host.IsDesktopPlatform() {
		d.askFromPhone(card)
		return
	}
	if !d.host.HasControlBackendFor(localServerID) {
		st.errs[key] = d.host.Tx().SidebarNotConnected()
		d.host.InvalidateAllWindows()
		return
	}
	st.pending[key] = true
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), askStartTimeout)
		defer cancel()
		var out kongproto.DevicesAskOutgoing
		err := d.host.CallServerNode(ctx, localServerID, kongproto.DevicesAskStartMethod, kongproto.DevicesAskStartInput{Card: card}, &out)
		d.host.RunHubUIUpdate(func() {
			delete(st.pending, key)
			if err != nil {
				st.errs[key] = d.host.FormatAppError(err)
			} else if !st.hasAsk(out.ID) {
				st.Asks.Asks = append(st.Asks.Asks, out)
			}
			d.host.InvalidateAllWindows()
		})
	}()
}

func (st *AskUIState) hasAsk(id string) bool {
	for _, o := range st.Asks.Asks {
		if o.ID == id {
			return true
		}
	}
	return false
}

// askFromPhone runs an ask from this phone over its own link.
func (d *Controller) askFromPhone(card kongproto.NodeCard) {
	st := &d.Ask
	store := d.host.BootstrapStore()
	if store == nil {
		st.errs[card.DeviceKey()] = d.host.Tx().SidebarNotConnected()
		d.host.InvalidateAllWindows()
		return
	}
	if st.phoneCancel != nil {
		st.phoneCancel()
	}
	o := &kongproto.DevicesAskOutgoing{ID: "phone-" + card.DeviceKey() + "-" + time.Now().Format("150405.000"), Device: card.DeviceKey(), Name: card.Label, State: kongproto.AskWaiting}
	st.Phone = o
	ctx, cancel := context.WithTimeout(context.Background(), kongproto.AskTTL+time.Minute)
	st.phoneCancel = cancel
	name := d.host.RemoteClientLabelLookup()
	d.host.InvalidateAllWindows()
	go func() {
		defer cancel()
		gw, reply, err := gateway.AskFromPhone(ctx, store, card, name(ctx), func(number string, first kongproto.DevicesAskReply) {
			d.host.RunHubUIUpdate(func() {
				if st.Phone != o {
					return
				}
				o.Number, o.Joining = number, first.Joining
				if first.Name != "" {
					o.Name = first.Name
				}
				o.ExpiresAt = time.Now().Add(kongproto.AskTTL)
				d.host.InvalidateAllWindows()
			})
		})
		d.host.RunHubUIUpdate(func() {
			if st.Phone != o {
				return
			}
			switch {
			case errors.Is(err, context.Canceled):
				o.State = kongproto.AskCanceled
			case err != nil:
				o.State, o.Reason, o.Error = kongproto.AskFailed, kongproto.AskFailureReason(err), d.host.FormatAppError(err)
			default:
				o.State = reply.State
			}
			if o.State == kongproto.AskAdded {
				st.shown[o.Device] = true
				d.host.SwitchIngressGatewayAsync(gw.ID)
				d.host.RefreshDevicesAsync()
			}
			d.host.InvalidateAllWindows()
		})
	}()
}

// CancelAsk stops asking the device with key; the question there closes.
func (d *Controller) CancelAsk(key string) {
	st := &d.Ask
	st.init()
	o, ok := d.askFor(key)
	if !ok {
		return
	}
	if o.ID != "" {
		st.hidden[o.ID] = true
	}
	delete(st.pending, key)
	d.host.InvalidateAllWindows()
	if st.Phone != nil && st.Phone.ID == o.ID {
		if st.phoneCancel != nil {
			st.phoneCancel()
		}
		return
	}
	if o.ID == "" || o.Done() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = d.host.CallServerNode(ctx, localServerID, kongproto.DevicesAskCancelMethod, kongproto.DevicesAskIDInput{ID: o.ID}, nil)
	}()
}

// cancelWaitingAsks stops every ask still waiting, when the sheet that
// started them closes.
func (d *Controller) cancelWaitingAsks() {
	var keys []string
	for _, o := range d.Ask.Asks.Asks {
		if !o.Done() && !d.Ask.hidden[o.ID] {
			keys = append(keys, o.Device)
		}
	}
	if p := d.Ask.Phone; p != nil && !p.Done() {
		keys = append(keys, p.Device)
	}
	for _, k := range keys {
		d.CancelAsk(k)
	}
}

// AnswerQuestion adds the device that asks, or turns it away.
func (d *Controller) AnswerQuestion(q kongproto.DevicesAskQuestion, accept bool) {
	st := &d.Ask
	st.init()
	if st.Answering {
		return
	}
	st.Answering = true
	if accept {
		st.shown[q.Device] = true
	}
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var out kongproto.DevicesAsks
		err := d.host.CallServerNode(ctx, localServerID, kongproto.DevicesAskAnswerMethod,
			kongproto.DevicesAskAnswerInput{ID: q.ID, Number: q.Number, Accept: accept}, &out)
		d.host.RunHubUIUpdate(func() {
			st.Answering = false
			if err != nil {
				d.host.ActionBlockedToast(questionTitle(d.host.Tx(), q), d.host.FormatAppError(err))
			}
			// The asks event follows; drop the question now so the
			// dialog closes at once.
			if len(st.Asks.Questions) > 0 && st.Asks.Questions[0].ID == q.ID {
				st.Asks.Questions = st.Asks.Questions[1:]
			}
			if accept && err == nil {
				d.host.RefreshDevicesAsync()
				d.host.SyncRemoteHostsFromLocalServer()
			}
			d.host.InvalidateAllWindows()
		})
	}()
}

// NoteDevicesList shows one notice for each device that joined since the
// list was last seen (docs/specs/devices.md 2.3), except the ones this
// device showed in place.
func (d *Controller) NoteDevicesList(list kongproto.DevicesListOutput) {
	st := &d.Ask
	st.init()
	members := map[string]bool{}
	for _, e := range list.Devices {
		if !e.Removed && e.Key != list.Self {
			members[e.Key] = true
		}
	}
	if st.known == nil || st.knownSelf != list.Self || list.Self == "" {
		st.known, st.knownSelf = members, list.Self
		return
	}
	tx := d.host.Tx()
	for _, e := range list.Devices {
		if !members[e.Key] || st.known[e.Key] {
			continue
		}
		if st.shown[e.Key] {
			delete(st.shown, e.Key)
			continue
		}
		name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), e.Name)
		title := tx.DevicesJoinedNow(name)
		switch e.AddedVia {
		case kongproto.DeviceAddedICloud:
			title = tx.DevicesJoinedICloud(name)
		case kongproto.DeviceAddedTailscale:
			title = tx.DevicesJoinedTailscale(name)
		}
		d.host.ShowDevicesNotice("devices-joined-"+e.Key, title, "", tx.DevicesJoinedShow(), d.host.ShowDevicesSettings)
	}
	st.known = members
}

// JoinWithLink asks "Join {device}'s devices?" for a kong://join link,
// pasted, opened, or scanned.
func (d *Controller) JoinWithLink(raw string) {
	l, err := kongproto.ParseJoinLink(raw)
	if err != nil {
		d.host.ActionBlockedToast(d.host.Tx().DevicesJoinTitle(), d.host.Tx().DevicesJoinNoLink())
		return
	}
	d.Ask.Link = LinkConfirmState{Open: true, Raw: raw, Name: kit.FirstDisplayHostLabelOr(d.host.Tx().DevicesUnnamed(), l.Card.Label)}
	d.host.InvalidateAllWindows()
}

func (d *Controller) closeLinkConfirm() {
	d.Ask.Link = LinkConfirmState{}
	d.host.InvalidateAllWindows()
}

// confirmLinkJoin joins with the link: a phone as itself, a computer
// through its own server.
func (d *Controller) confirmLinkJoin() {
	st := &d.Ask.Link
	if st.Saving {
		return
	}
	raw := st.Raw
	desktop := d.host.IsDesktopPlatform()
	store := d.host.BootstrapStore()
	if !desktop && store == nil {
		d.host.SetPendingOpenURL(raw)
		d.closeLinkConfirm()
		return
	}
	if desktop && !d.host.HasControlBackendFor(localServerID) {
		st.Err = d.host.Tx().SidebarNotConnected()
		d.host.InvalidateAllWindows()
		return
	}
	st.Saving, st.Err = true, ""
	d.host.InvalidateAllWindows()
	name := d.host.RemoteClientLabelLookup()
	in := kongproto.DevicesJoinInput{Link: raw}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), joinTimeout)
		defer cancel()
		var gwID string
		var err error
		if desktop {
			var out kongproto.DevicesListOutput
			err = d.host.CallServerNode(ctx, localServerID, kongproto.DevicesJoinMethod, in, &out)
		} else {
			var gw gateway.BootstrapGateway
			gw, err = gateway.JoinFromPhone(ctx, store, in, name(ctx))
			gwID = gw.ID
		}
		d.host.RunHubUIUpdate(func() {
			st.Saving = false
			if err != nil {
				st.Err = d.host.FormatAppError(err)
				d.host.InvalidateAllWindows()
				return
			}
			d.closeLinkConfirm()
			if desktop {
				d.host.RefreshDevicesAsync()
				d.host.SyncRemoteHostsFromLocalServer()
			} else {
				d.host.SwitchIngressGatewayAsync(gwID)
			}
		})
	}()
}

// RenderAskDialogs renders the question on this device and the link
// confirmation, over whatever window shows them.
func (d *Controller) RenderAskDialogs(p kit.Palette) {
	live.View(func() {
		if q, ok := live.Pair(func() (kongproto.DevicesAskQuestion, bool) { return d.question() }); ok {
			d.renderQuestionDialog(p, q)
		}
	})
	live.Show(func() bool { return d.Ask.Link.Open }, func() {
		d.renderLinkConfirmDialog(p)
	})
}

// askDialog is the frame both dialogs share.
func (d *Controller) askDialog(key string, open *bool, onDismiss func(), body func(btnH float32)) {
	t := kit.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	scrimAlpha, shadowAlpha, borderAlpha := float32(.30), float32(.26), float32(.13)
	if t.Dark {
		scrimAlpha, shadowAlpha, borderAlpha = .58, .54, .18
	}
	kit.Dialog(live.Field(func() *bool { return open }), kit.DialogOpts{
		Key:   key,
		Width: 380, Radius: 14, Top: 20, Side: 20, Bottom: 18, Gap: 14,
		Ground: popupColor, Edge: s.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: s.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: s.Hex("#000000").Alpha(shadowAlpha)},
		Shut: onDismiss,
	}, func(_ ui.Element, _ kit.DialogRoom) {
		btnH := kit.WorkspaceControlSize(32)
		ui.Shortcut(0, ui.KeyEscape, onDismiss)
		body(btnH)
	})

}

// renderQuestionDialog asks the person at this device whether to add the
// device that asks, with the number both devices show.
func (d *Controller) renderQuestionDialog(p kit.Palette, q kongproto.DevicesAskQuestion) {
	tx := d.host.Tx()
	t := kit.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), q.Name)
	open := true
	notNow := func() { d.AnswerQuestion(q, false) }
	d.askDialog("devices-question-"+q.ID, &open, notNow, func(btnH float32) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(live.Of(func() string { return questionTitle(tx, q) })).Role(ui.RoleHeading).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			detail := tx.DevicesQuestionAddDetail()
			if q.Joining {
				detail = tx.DevicesQuestionJoinDetail(name)
			}
			ui.Text(detail).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		})
		ui.Column().Key("devices-question-number").Style(s.Width(s.Fill), s.Padding(14, 12), s.Radius(10), s.Background(trackColor), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.08)), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(kongproto.FormatAskNumber(q.Number)).Style(s.FontSize(kit.FontFigure), s.FontWeight(kit.WeightStrong), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(p.Text)).Selectable()
			ui.Text(tx.DevicesQuestionCheck(name)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.TextAlign(s.Center))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Grow(1))
			kit.SettingsButton("devices-question-not-now", p, tx.DevicesQuestionNotNow()).Style(s.Height(btnH)).
				Disabled(live.Of(func() bool { return d.Ask.Answering })).OnClick(notNow)
			label := tx.DevicesQuestionAdd()
			if q.Joining {
				label = tx.DevicesQuestionJoin()
			}
			kit.SettingsPrimaryButton("devices-question-accept", p, label).Style(s.Height(btnH)).
				Disabled(live.Of(func() bool { return d.Ask.Answering })).OnClick(func() { d.AnswerQuestion(q, true) })
		})
	})
}

// renderLinkConfirmDialog asks "Join {device}'s devices?" before a link
// joins.
func (d *Controller) renderLinkConfirmDialog(p kit.Palette) {
	tx := d.host.Tx()
	st := &d.Ask.Link
	d.askDialog("devices-link-confirm", &st.Open, d.closeLinkConfirm, func(btnH float32) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text(tx.DevicesLinkJoinTitle(st.Name)).Role(ui.RoleHeading).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			ui.Text(tx.DevicesLinkJoinDetail()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		})
		live.Show(func() bool { return st.Err != "" }, func() {
			live.View(func() {
				kit.ServerErrorRow("devices-link-err", p, tx, live.Read(func() string { return st.Err }), func() {
					st.Err = ""
					d.host.InvalidateAllWindows()
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Grow(1))
			kit.SettingsButton("devices-link-cancel", p, tx.ServerCancel()).Style(s.Height(btnH)).OnClick(d.closeLinkConfirm)
			label := live.Of(func() string {
				if st.Saving {
					return tx.DevicesJoinJoining()
				}
				return tx.DevicesJoinSubmit()
			})
			live.View(func() {
				kit.SettingsPrimaryButton("devices-link-join", p, live.Read(label)).Style(s.Height(btnH)).
					Disabled(live.Of(func() bool { return st.Saving })).OnClick(d.confirmLinkJoin)
			})
		})
	})
}
