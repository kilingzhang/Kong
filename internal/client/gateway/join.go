package gateway

import (
	"context"
	"errors"
	"slices"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

// JoinFromPhone joins the user's devices with a link, as this phone, and
// keeps every computer the answer names as a gateway. It returns the gateway
// of the device that answered (docs/specs/devices.md 2.3).
func JoinFromPhone(ctx context.Context, store *BootstrapGatewayStore, in kongproto.DevicesJoinInput, name string) (BootstrapGateway, error) {
	target, req, err := in.Resolve()
	if err != nil {
		return BootstrapGateway{}, err
	}
	self, ok := ClientNodeCard(name)
	if !ok {
		return BootstrapGateway{}, errors.New("this device isn't ready yet; try again in a moment")
	}
	if target.DeviceKey() == self.DeviceKey() {
		return BootstrapGateway{}, errors.New("this link is this device's own; open it on the other device")
	}
	req.Name = self.Label
	req.Kind = self.Platform
	req.Cards = []kongproto.NodeCard{self}
	res, err := kongrpc.JoinDevices(ctx, target, req, kongrpc.ClientLinkResolver)
	if err != nil {
		return BootstrapGateway{}, err
	}
	return keepJoinedGateways(store, target, res.Cards)
}

// AskFromPhone asks a nearby computer to add this phone and waits for its
// person to answer. onNumber is called with the number both devices show.
// It returns the final reply and, once the phone was added, the gateway of
// the computer that answered.
func AskFromPhone(ctx context.Context, store *BootstrapGatewayStore, target kongproto.NodeCard, name string, onNumber func(number string, first kongproto.DevicesAskReply)) (BootstrapGateway, kongproto.DevicesAskReply, error) {
	self, ok := ClientNodeCard(name)
	if !ok {
		return BootstrapGateway{}, kongproto.DevicesAskReply{}, errors.New("this device isn't ready yet; try again in a moment")
	}
	target = target.Normalized()
	if target.DeviceKey() == self.DeviceKey() {
		return BootstrapGateway{}, kongproto.DevicesAskReply{}, errors.New("that is this device")
	}
	req := kongproto.DevicesAskRequest{Name: self.Label, Kind: self.Platform, Cards: []kongproto.NodeCard{self}}
	reply, err := kongrpc.AskDevice(ctx, target, self.DeviceKey(), req, kongrpc.ClientLinkResolver, onNumber)
	if err != nil || reply.State != kongproto.AskAdded {
		return BootstrapGateway{}, reply, err
	}
	gw, err := keepJoinedGateways(store, target, reply.Cards)
	return gw, reply, err
}

// keepJoinedGateways keeps the computer that answered and the computers it
// named as gateways, and returns the one that answered.
func keepJoinedGateways(store *BootstrapGatewayStore, target kongproto.NodeCard, cards []kongproto.NodeCard) (BootstrapGateway, error) {
	var answered BootstrapGateway
	for _, card := range append([]kongproto.NodeCard{target}, cards...) {
		gw, ok := joinedBootstrapGateway(card)
		if !ok {
			continue
		}
		if store != nil {
			_ = store.Put(gw)
		}
		if card.DeviceKey() == target.DeviceKey() {
			answered = gw
		}
	}
	if answered.ID == "" {
		return BootstrapGateway{}, errors.New("the device that answered can't be reached from this one")
	}
	return answered, nil
}

// joinedBootstrapGateway is the gateway a computer named in a join answer is
// reached as. Phones and tablets are not gateways.
func joinedBootstrapGateway(card kongproto.NodeCard) (BootstrapGateway, bool) {
	card = card.Normalized()
	key := card.DeviceKey()
	if card.HostID == "" || key == "" || kongproto.IsPhoneDeviceKind(card.Platform) {
		return BootstrapGateway{}, false
	}
	return BootstrapGateway{
		ID:              card.HostID,
		HostID:          card.HostID,
		Label:           pathfmt.DisplayHostLabel(card.Label),
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(key)},
		IrohRelayURLs:   slices.Clone(card.Channels.P2P.RelayURLs),
		IrohDirectAddrs: slices.Clone(card.Channels.P2P.DirectAddrs),
		Card:            &card,
		Source:          "join",
	}, true
}
