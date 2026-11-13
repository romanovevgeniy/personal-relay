package tunnel

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

var blockedPrefixes = func() []netip.Prefix {
	var p []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20"} {
		p = append(p, netip.MustParsePrefix(s))
	}
	return p
}()

func publicIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	// IPv6 global unicast only. This excludes NAT64, mapped/special and ULA ranges.
	if a.Is6() && !netip.MustParsePrefix("2000::/3").Contains(a) {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func dialPublic(ctx context.Context, dest string) (net.Conn, error) {
	d := &net.Dialer{}
	return dialResolvedPolicy(ctx, dest, "", net.DefaultResolver.LookupIPAddr, d.DialContext)
}

func dialPublicPolicy(ctx context.Context, dest, policy string) (net.Conn, error) {
	d := &net.Dialer{}
	return dialResolvedPolicy(ctx, dest, policy, net.DefaultResolver.LookupIPAddr, d.DialContext)
}
func dialResolved(ctx context.Context, dest string, resolve func(context.Context, string) ([]net.IPAddr, error), dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	return dialResolvedPolicy(ctx, dest, "", resolve, dial)
}

func dialResolvedPolicy(ctx context.Context, dest, policy string, resolve func(context.Context, string) ([]net.IPAddr, error), dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	allowed, ok := destinationPolicy(dest, policy)
	if !ok {
		return nil, errors.New("destination not allowed")
	}
	host, port, _ := net.SplitHostPort(allowed)
	ips, err := resolve(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, errors.New("DNS unavailable")
	}
	for _, ip := range ips {
		if ip.Zone != "" || !publicIP(ip.IP) {
			return nil, errors.New("non-public DNS answer")
		}
	}
	// Connect only to the IPs already checked, never to a hostname that could rebind.
	for i, ip := range ips {
		if ctx.Err() != nil {
			break
		}
		// Reserve a share of the remaining time for each checked address.
		// Dialing a numeric IP bypasses net.Dialer's hostname fallback.
		budget := 10 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget = time.Until(deadline) / time.Duration(len(ips)-i)
		}
		attempt, cancel := context.WithTimeout(ctx, budget)
		c, err := dial(attempt, "tcp", net.JoinHostPort(ip.IP.String(), port))
		cancel()
		if err == nil {
			return c, nil
		}
		if c != nil {
			c.Close()
		}
	}
	return nil, errors.New("connection unavailable")
}
