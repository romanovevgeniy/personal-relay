package tunnel

import (
	"context"
	"net"
	"testing"
)

func TestPublicIPPolicy(t *testing.T) {
	for _, ip := range []string{"0.0.0.0", "10.1.1.1", "127.0.0.1", "169.254.169.254", "172.16.0.1", "192.168.1.1", "100.64.0.1", "192.0.2.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "::", "::1", "fc00::1", "fe80::1", "ff02::1", "2001:db8::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1"} {
		if publicIP(net.ParseIP(ip)) {
			t.Errorf("allowed special IP %s", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !publicIP(net.ParseIP(ip)) {
			t.Errorf("rejected public IP %s", ip)
		}
	}
}

func TestResolveChecksAllAddressesAndPinsDial(t *testing.T) {
	for _, ips := range [][]net.IPAddr{{{IP: net.ParseIP("8.8.8.8")}, {IP: net.ParseIP("127.0.0.1")}}, nil} {
		dialed := false
		_, err := dialResolved(context.Background(), "api.anthropic.com:443", func(context.Context, string) ([]net.IPAddr, error) { return ips, nil }, func(context.Context, string, string) (net.Conn, error) { dialed = true; return nil, nil })
		if err == nil || dialed {
			t.Fatal("unsafe DNS reached dial")
		}
	}
	var dest string
	a, b := net.Pipe()
	defer b.Close()
	conn, err := dialResolved(context.Background(), "api.anthropic.com:443", func(_ context.Context, h string) ([]net.IPAddr, error) {
		if h != "api.anthropic.com" {
			t.Fatal(h)
		}
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	}, func(_ context.Context, network, address string) (net.Conn, error) { dest = address; return a, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if dest != "8.8.8.8:443" {
		t.Fatal("dial did not pin checked IP")
	}
}
