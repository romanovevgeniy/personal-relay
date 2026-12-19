package controller

import (
	"context"
	"errors"
	"time"

	"personal-relay/internal/desktop/remote"
)

type serverUpdater interface {
	ServerRelease(context.Context, string) (string, error)
	Update(context.Context, remote.Deployment, []byte, string) (remote.Info, error)
}

func installedRelease(ctx context.Context, client remoteClient, id string) string {
	updater, ok := client.(serverUpdater)
	if !ok {
		return ""
	}
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, _ := updater.ServerRelease(probe, id)
	return v
}

// UpdateServer keeps the SSH bridge and worker intact. New requests use the
// same loopback ports and tokens. Existing streams may be interrupted.
func (c *Controller) UpdateServer(ctx context.Context, id, expected string) error {
	if err := c.begin(); err != nil {
		return err
	}
	defer c.op.Unlock()
	c.mu.Lock()
	client, d, info := c.client, c.deployment, c.info
	ready := c.state == "ready" && c.stage == "remote-ready"
	c.mu.Unlock()
	updater, ok := client.(serverUpdater)
	if !ready || !ok || d.ID != id || expected != info.Version || !remote.CanUpdate(expected) || len(c.bundle) == 0 {
		return errors.New("server update unavailable")
	}
	d.APIPort, d.TunnelPort = info.APIPort, info.TunnelPort
	d.APIKey = ""
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	next, err := updater.Update(ctx, d, c.bundle, expected)
	if err != nil {
		// An interrupted SSH acknowledgement can leave the outcome unknown.
		// Reconnect to inspect the actual container before offering another update.
		c.invalidate(client)
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != client || c.state != "ready" {
		return errors.New("connection lost during update")
	}
	c.info = next
	return nil
}

func (c *Controller) ServerLogs(ctx context.Context, id string) ([]string, error) {
	if err := c.begin(); err != nil {
		return nil, err
	}
	defer c.op.Unlock()
	c.mu.Lock()
	reader, ok := c.client.(interface {
		ServerLogs(context.Context, string) ([]string, error)
	})
	ready := c.state == "ready" && c.deployment.ID == id
	c.mu.Unlock()
	if !ready || !ok {
		return nil, errors.New("server logs unavailable")
	}
	return reader.ServerLogs(ctx, id)
}
