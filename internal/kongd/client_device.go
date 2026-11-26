package kongd

import (
	"context"

	"kong/internal/devicesvc"
)

func (c *Client) DeviceState(ctx context.Context) (devicesvc.ServiceState, error) {
	var out devicesvc.ServiceState
	_, err := c.Call(ctx, "device.state", nil, &out)
	return out, err
}

func (c *Client) DeviceConfigure(ctx context.Context, in devicesvc.ConfigureInput) (devicesvc.ServiceState, error) {
	var out devicesvc.ServiceState
	_, err := c.Call(ctx, "device.configure", in, &out)
	return out, err
}

func (c *Client) DeviceList(ctx context.Context, in devicesvc.ListInput) (devicesvc.ServiceState, error) {
	var out devicesvc.ServiceState
	_, err := c.Call(ctx, "device.list", in, &out)
	return out, err
}

func (c *Client) DeviceOpen(ctx context.Context, in devicesvc.OpenInput) (devicesvc.DeviceSession, error) {
	var out devicesvc.DeviceSession
	_, err := c.Call(ctx, "device.open", in, &out)
	return out, err
}

func (c *Client) DeviceClose(ctx context.Context, in devicesvc.CloseInput) error {
	_, err := c.Call(ctx, "device.close", in, nil)
	return err
}

func (c *Client) DeviceShutdown(ctx context.Context, in devicesvc.ShutdownInput) error {
	_, err := c.Call(ctx, "device.shutdown", in, nil)
	return err
}

func (c *Client) DeviceDetail(ctx context.Context, in devicesvc.DetailInput) (devicesvc.DeviceDetail, error) {
	var out devicesvc.DeviceDetail
	_, err := c.Call(ctx, "device.detail", in, &out)
	return out, err
}

func (c *Client) DeviceAction(ctx context.Context, in devicesvc.ActionInput) (devicesvc.DeviceDetail, error) {
	var out devicesvc.DeviceDetail
	_, err := c.Call(ctx, "device.action", in, &out)
	return out, err
}

func (c *Client) DeviceScreenshot(ctx context.Context, in devicesvc.ScreenshotInput) (devicesvc.ScreenshotOutput, error) {
	var out devicesvc.ScreenshotOutput
	_, err := c.Call(ctx, "device.screenshot", in, &out)
	return out, err
}

func (c *Client) DeviceHubTicket(ctx context.Context) (devicesvc.HubTicketOutput, error) {
	var out devicesvc.HubTicketOutput
	_, err := c.Call(ctx, "device.hub_ticket", nil, &out)
	return out, err
}

func (c *Client) DeviceTestSSHHost(ctx context.Context, cfg devicesvc.SSHHostConfig) (devicesvc.HostSummary, error) {
	var out devicesvc.HostSummary
	_, err := c.Call(ctx, "device.ssh_hosts.test", cfg, &out)
	return out, err
}

func (c *Client) DeviceSaveSSHHosts(ctx context.Context, hosts []devicesvc.SSHHostConfig) (devicesvc.ServiceState, error) {
	var out devicesvc.ServiceState
	_, err := c.Call(ctx, "device.ssh_hosts.save", devicesvc.SaveSSHHostsInput{Hosts: hosts}, &out)
	return out, err
}
