package remotedesktop

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (r *Controller) pairRemoteDesktopPIN() {
	st := r.remoteDesktopState()
	if st.connMeta.pairingBusy || strings.TrimSpace(st.pin) == "" {
		return
	}
	st.connMeta.pairingBusy = true
	st.errText = ""
	gen := st.gen
	recordID := st.recordID
	fingerprint := st.connMeta.tlsFingerprint
	label := st.label
	pin := strings.TrimSpace(st.pin)
	endpoint := ""
	if conn, ok := r.host.HostConnSnapshot(recordID); ok {
		endpoint = strings.TrimSpace(conn.ActiveEndpoint)
	}
	if endpoint == "" {
		endpoint = strings.TrimSpace(r.desktopEndpointFor(r.remoteHostRecord(recordID)))
	}
	if endpoint == "" {
		for _, ep := range st.endpoints {
			if kongproto.EndpointCarriesEncryption(ep) {
				endpoint = strings.TrimSpace(ep)
				break
			}
		}
	}
	stateDir := r.host.StateDir()
	clientLabel := r.host.ClientLabelLookup()
	r.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		proof, err := gateway.PairingDeviceProof(kongproto.PairingProofExchange, pin)
		var pairedRec, rec kongproto.HostRecord
		if err == nil {
			pairedRec, err = kongrpc.ExchangePairingPIN(ctx, endpoint, fingerprint, pin, clientLabel(ctx), proof)
		}
		if err == nil {
			rec = r.remoteHostRecord(recordID)
			rec.Token = pairedRec.Token
			if rec.HostID == "" {
				rec.HostID = pairedRec.HostID
			}
			if rec.TLSFingerprint == "" {
				rec.TLSFingerprint = kit.FirstNonEmptyString(pairedRec.TLSFingerprint, fingerprint)
			}
			if len(rec.Endpoints) == 0 && endpoint != "" {
				rec.Endpoints = []string{endpoint}
			}
			if rec.Label == "" {
				rec.Label = kit.DisplayHostLabel(label)
			}
			r.persistRemoteDesktopPairedHost(rec)
		}
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.connMeta.pairingBusy = false
			if err != nil {
				st.errText = err.Error()
				return
			}
			st.pin = ""
			st.phase = remoteDesktopConnecting
			go r.remoteDesktopConnectAsync(gen, r.desktopEndpointFor(rec), rec, stateDir, clientLabel)
		})
	}()
}

func (r *Controller) pairRemoteDesktopCode() {
	st := r.remoteDesktopState()
	if st.connMeta.pairingBusy || strings.TrimSpace(st.code) == "" {
		return
	}
	bundle, err := kongrpc.ParsePairingCode(st.code)
	if err != nil {
		st.errText = err.Error()
		r.host.InvalidateAllWindows()
		return
	}
	st.connMeta.pairingBusy = true
	st.errText = ""
	gen := st.gen
	recordID := st.recordID
	stateDir := r.host.StateDir()
	clientLabel := r.host.ClientLabelLookup()
	r.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		proof, err := gateway.PairingDeviceProof(kongproto.PairingProofExchange, bundle.Token)
		var pairedRec, rec kongproto.HostRecord
		if err == nil {
			pairedRec, err = kongrpc.ExchangePairingBundle(ctx, bundle, clientLabel(ctx), proof)
		}
		if err == nil {
			rec = r.remoteHostRecord(recordID)
			rec.Token = pairedRec.Token
			if rec.HostID == "" {
				rec.HostID = pairedRec.HostID
			}
			if rec.TLSFingerprint == "" {
				rec.TLSFingerprint = pairedRec.TLSFingerprint
			}
			if len(rec.Endpoints) == 0 {
				rec.Endpoints = pairedRec.Endpoints
			}
			r.persistRemoteDesktopPairedHost(rec)
		}
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.connMeta.pairingBusy = false
			if err != nil {
				st.errText = err.Error()
				return
			}
			st.code = ""
			st.phase = remoteDesktopConnecting
			go r.remoteDesktopConnectAsync(gen, r.desktopEndpointFor(rec), rec, stateDir, clientLabel)
		})
	}()
}

func (r *Controller) remoteHostRecord(hostID string) kongproto.HostRecord {
	want := strings.TrimSpace(hostID)
	if ingress, ok := r.mobileIngressRemoteDesktopHost(); ok {
		if (want != "" && strings.EqualFold(strings.TrimSpace(ingress.HostID), want)) ||
			(want != "" && strings.EqualFold(strings.TrimSpace(ingress.ID), want)) {
			return ingress
		}
	}
	for _, rec := range r.host.RemoteHostsSnapshot() {
		if strings.EqualFold(strings.TrimSpace(rec.HostID), want) || strings.EqualFold(strings.TrimSpace(rec.ID), want) {
			return r.enrichRemoteDesktopHostRecord(rec)
		}
	}
	return r.enrichRemoteDesktopHostRecord(kongproto.HostRecord{HostID: hostID, ID: hostID})
}

func (r *Controller) renderRDPairingStage(c *ui.Context, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := r.remoteDesktopState()
	touch := kit.UsesTouchControls(c)
	inputH := kit.WorkspaceControlSize(c, 32)
	btnH := kit.WorkspaceControlSize(c, 32)
	inputR := float32(8)
	fontSize := float32(12.5)
	if touch {
		inputH = max(inputH, 40)
		btnH = max(btnH, 40)
		inputR = 9
		fontSize = 13.5
	}
	darkField := func(key string, value *string, label, placeholder string, minW float32) ui.Element {
		in := ui.TextInput(c.Key(key), value).Label(label).Placeholder(placeholder).
			Grow(1).MinWidth(minW).Height(inputH).Padding(0, 11).Radius(inputR).
			FontSize(fontSize).TextColor(ch.fgPrimary).
			Background(ui.RGBA(255, 255, 255, 0.07)).Border(1, ch.pillBorder)
		if in.Focused() {
			in.Border(1.25, ch.accent)
		}
		return in
	}
	ui.Box(c.Key("remote-desktop-pairing")).Grow(1).FillWidth().Center().Padding(20).Children(func() {
		ui.Column(c).MaxWidth(440).FillWidth().Padding(20, 22).Gap(12).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Start).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			// Place the non-input Close button first in modal focus order so
			// DialogBase's focus trap never bounces focus back into the PIN
			// TextInput and re-opens the iOS keyboard when the user dismisses it.
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, ch.accent).Shrink(0)
				ui.Text(c, tx.RemoteDesktopPairingTitle()).Grow(1).FontSize(14.5).FontWeight(600).TextColor(ch.fgPrimary)
				if closePanel != nil {
					cls := ui.ButtonBase(c.Key("rd-pairing-header-close")).Size(32, 32).Radius(16).Center().Shrink(0).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
					if cls.Hovered() || cls.Pressed() {
						cls.Background(ch.pillHover)
					}
					cls.Children(func() {
						kit.CloseIcon.StandardView(c, ch.fgPrimary)
					})
					cls.OnClick(closePanel)
				}
			})
			ui.Text(c, tx.RemoteDesktopPairingDetail()).FontSize(12.5).LineHeight(1.5).TextColor(ch.fgMuted)
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				darkField("remote-desktop-pin", &st.pin, tx.RemoteDesktopPairingPIN(), tx.RemoteDesktopPairingPINPlaceholder(), 160).
					OnSubmit(func() { r.pairRemoteDesktopPIN() })
				pinDisabled := st.connMeta.pairingBusy || strings.TrimSpace(st.pin) == ""
				pinBtn := ui.ButtonBase(c.Key("remote-desktop-pair-pin")).Height(btnH).Padding(0, 16).Radius(inputR).Center().Shrink(0).
					Background(ch.accent).Label(tx.RemoteDesktopPairButton()).Disabled(pinDisabled)
				if pinDisabled {
					pinBtn.Opacity(0.5)
				}
				pinBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopPairButton()).FontSize(12.5).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
				})
				pinBtn.OnClick(func() { r.pairRemoteDesktopPIN() })
			})
			ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
				darkField("remote-desktop-code", &st.code, tx.RemoteDesktopPairingCode(), tx.RemoteDesktopPairingCodePlaceholder(), 180).
					OnSubmit(func() { r.pairRemoteDesktopCode() })
				codeDisabled := st.connMeta.pairingBusy || strings.TrimSpace(st.code) == ""
				codeBtn := ui.ButtonBase(c.Key("remote-desktop-pair-code")).Height(btnH).Padding(0, 16).Radius(inputR).Center().Shrink(0).
					Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopPairButton()).Disabled(codeDisabled)
				codeFg := ch.fgPrimary
				if codeDisabled {
					codeFg = ch.fgFaint
				} else if codeBtn.Hovered() || codeBtn.Pressed() {
					codeBtn.Background(ch.pillHover)
				}
				codeBtn.Children(func() {
					ui.Text(c, tx.RemoteDesktopPairButton()).FontSize(12.5).FontWeight(500).TextColor(codeFg).SingleLine()
				})
				codeBtn.OnClick(func() { r.pairRemoteDesktopCode() })
			})
			if st.errText != "" {
				ui.Text(c, st.errText).FontSize(11.5).TextColor(ch.danger).Selectable()
			}
			if closePanel != nil || st != nil {
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
					r.renderRDNoticeModeSwitchButton(c, ch, tx, st)
					if closePanel != nil {
						btn := ui.ButtonBase(c.Key("rd-pairing-close")).Height(34).Padding(0, 16).Radius(8).Center().
							Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
						if btn.Hovered() || btn.Pressed() {
							btn.Background(ch.pillHover)
						}
						btn.Children(func() {
							ui.Text(c, tx.RemoteDesktopClose()).FontSize(12.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(closePanel)
					}
				})
			}
		})
	})
}
