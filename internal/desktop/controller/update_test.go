package controller

import (
	"context"
	"errors"
	"testing"

	"personal-relay/internal/desktop/remote"
)

type updateClient struct {
	*checkpointRemote
	calls int
	fail  bool
}

func (u *updateClient) ServerRelease(context.Context, string) (string, error) {
	return remote.Legacy, nil
}
func (u *updateClient) Update(_ context.Context, d remote.Deployment, b []byte, expected string) (remote.Info, error) {
	u.calls++
	if u.fail || d.ID != "demo" || d.APIKey != "" || d.APIPort != 18080 || d.TunnelPort != 18081 || string(b) != "bundle" || expected != remote.Legacy {
		return remote.Info{}, errors.New("update rejected")
	}
	return remote.Info{APIPort: d.APIPort, TunnelPort: d.TunnelPort, Version: remote.ServerVersion}, nil
}
func TestUpdateExistingServer(t *testing.T) {
	for _, fail := range []bool{true, false} {
		u := &updateClient{checkpointRemote: &checkpointRemote{}, fail: fail}
		ctx := context.Background()
		c := New(nil, []byte("bundle"))
		c.client = u
		c.deployment = remote.Deployment{ID: "demo", Mode: "both", APIKey: "must stay local"}
		c.info = remote.Info{APIPort: 18080, TunnelPort: 18081, Version: installedRelease(ctx, u, "demo")}
		c.stage = "remote-ready"
		if c.UpdateServer(ctx, "demo", remote.Legacy) == nil {
			t.Fatal("disconnected update")
		}
		c.state = "ready"
		if !c.Status().CanUpdate || c.UpdateServer(ctx, "other", remote.Legacy) == nil || c.UpdateServer(ctx, "demo", "0.0.1") == nil || u.calls != 0 {
			t.Fatal("missing stale request guard")
		}
		err := c.UpdateServer(ctx, "demo", remote.Legacy)
		s := c.Status()
		if (err != nil) != fail || u.calls != 1 || s.CanUpdate || u.provisions != 0 {
			t.Fatalf("unexpected result %+v %v", s, err)
		}
		if fail && s.State != "disconnected" {
			t.Fatal("uncertain outcome should require reconnect")
		}
		if !fail && (s.State != "ready" || s.ServerVersion != remote.ServerVersion) {
			t.Fatalf("missing new version %+v", s)
		}
	}
}
