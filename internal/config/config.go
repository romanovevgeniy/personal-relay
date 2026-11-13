package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Config contains only server-side settings; never log its value.
type Config struct {
	Mode, APIKey, GatewayToken, TunnelToken, ListenAddr, TunnelAddr string
	TunnelPolicy                                                    string
	MaxBodyBytes                                                    int64
	MaxConcurrent                                                   int
	RequestTimeout, HeaderTimeout                                   time.Duration
}

func (c Config) APIEnabled() bool    { return c.Mode == "api" || c.Mode == "both" }
func (c Config) TunnelEnabled() bool { return c.Mode == "subscription" || c.Mode == "both" }

func Load(getenv func(string) string) (Config, error) {
	c := Config{Mode: "api", ListenAddr: ":8080", TunnelAddr: ":8081", MaxBodyBytes: 33554432, MaxConcurrent: 8, RequestTimeout: 30 * time.Minute, HeaderTimeout: 5 * time.Minute}
	if v := getenv("MODE"); v != "" {
		c.Mode = v
	}
	if c.Mode != "api" && c.Mode != "subscription" && c.Mode != "both" {
		return c, fmt.Errorf("MODE must be api, subscription or both")
	}
	c.APIKey = getenv("ANTHROPIC_API_KEY")
	c.GatewayToken = getenv("GATEWAY_TOKEN")
	c.TunnelToken = getenv("TUNNEL_TOKEN")
	c.TunnelPolicy = getenv("TUNNEL_POLICY")
	if c.TunnelPolicy != "" && c.TunnelPolicy != "allowlist" && c.TunnelPolicy != "public-https" {
		return c, fmt.Errorf("TUNNEL_POLICY must be allowlist or public-https")
	}
	if c.APIEnabled() {
		if !safeSecret(c.APIKey, 1) {
			return c, fmt.Errorf("ANTHROPIC_API_KEY is missing or invalid")
		}
		if !validToken(c.GatewayToken) {
			return c, fmt.Errorf("GATEWAY_TOKEN must contain at least 64 hexadecimal characters")
		}
	}
	if c.TunnelEnabled() && !validToken(c.TunnelToken) {
		return c, fmt.Errorf("TUNNEL_TOKEN must contain at least 64 hexadecimal characters")
	}
	for name, dst := range map[string]*string{"LISTEN_ADDR": &c.ListenAddr, "TUNNEL_ADDR": &c.TunnelAddr} {
		if v := getenv(name); v != "" {
			*dst = v
		}
		if _, _, err := net.SplitHostPort(*dst); err != nil {
			return c, fmt.Errorf("%s must be host:port", name)
		}
	}
	if c.TunnelEnabled() && c.TunnelPolicy == "public-https" && getenv("RELAY_DEPLOYMENT") != "container" {
		host, _, _ := net.SplitHostPort(c.TunnelAddr)
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return c, fmt.Errorf("public-https requires a loopback tunnel listener")
		}
	}
	// Compose publishes fixed internal ports and reaches the process through
	// its container interface. Reject healthy-but-unreachable deployments.
	switch getenv("RELAY_DEPLOYMENT") {
	case "", "standalone":
	case "container":
		if c.APIEnabled() && c.ListenAddr != ":8080" {
			return c, fmt.Errorf("LISTEN_ADDR must be :8080 in container deployment")
		}
		if c.TunnelEnabled() && c.TunnelAddr != ":8081" {
			return c, fmt.Errorf("TUNNEL_ADDR must be :8081 in container deployment")
		}
	default:
		return c, fmt.Errorf("RELAY_DEPLOYMENT must be standalone or container")
	}
	if v := getenv("MAX_REQUEST_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 || n > 1<<30 {
			return c, fmt.Errorf("MAX_REQUEST_BYTES must be 1..1073741824")
		}
		c.MaxBodyBytes = n
	}
	if v := getenv("MAX_CONCURRENT_REQUESTS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1024 {
			return c, fmt.Errorf("MAX_CONCURRENT_REQUESTS must be 1..1024")
		}
		c.MaxConcurrent = n
	}
	for name, dst := range map[string]*time.Duration{"REQUEST_TIMEOUT": &c.RequestTimeout, "UPSTREAM_HEADER_TIMEOUT": &c.HeaderTimeout} {
		if v := getenv(name); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 || d > 24*time.Hour {
				return c, fmt.Errorf("%s must be positive and no more than 24h", name)
			}
			*dst = d
		}
	}
	return c, nil
}
func safeSecret(s string, min int) bool {
	return len(s) >= min && !strings.ContainsAny(s, "\r\n\x00") && strings.TrimSpace(s) == s
}
func validToken(s string) bool {
	if len(s) < 64 || len(s) > 256 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
