package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadModesAndDefaults(t *testing.T) {
	for _, mode := range []string{"api", "subscription", "both"} {
		t.Run(mode, func(t *testing.T) {
			env := map[string]string{"MODE": mode, "GATEWAY_TOKEN": strings.Repeat("a", 64), "TUNNEL_TOKEN": strings.Repeat("b", 64), "ANTHROPIC_API_KEY": "test-key"}
			if mode == "subscription" {
				delete(env, "ANTHROPIC_API_KEY")
				delete(env, "GATEWAY_TOKEN")
			}
			if mode == "api" {
				delete(env, "TUNNEL_TOKEN")
			}
			c, err := Load(func(k string) string { return env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if c.Mode != mode || c.MaxBodyBytes != 33554432 || c.MaxConcurrent != 8 || c.RequestTimeout != 30*time.Minute || c.HeaderTimeout != 5*time.Minute {
				t.Fatalf("wrong defaults: %+v", c)
			}
		})
	}
}

func TestRejectInvalidConfig(t *testing.T) {
	for k, v := range map[string]string{"MODE": "wrong", "GATEWAY_TOKEN": "short", "ANTHROPIC_API_KEY": "", "MAX_REQUEST_BYTES": "0", "MAX_CONCURRENT_REQUESTS": "-1", "REQUEST_TIMEOUT": "bad", "UPSTREAM_HEADER_TIMEOUT": "0s", "LISTEN_ADDR": "bad", "TUNNEL_TOKEN": "bad\nsecret"} {
		t.Run(k, func(t *testing.T) {
			env := map[string]string{"MODE": "both", "GATEWAY_TOKEN": strings.Repeat("a", 64), "TUNNEL_TOKEN": strings.Repeat("b", 64), "ANTHROPIC_API_KEY": "test-key"}
			env[k] = v
			_, err := Load(func(k string) string { return env[k] })
			if err == nil {
				t.Fatal("accepted invalid config")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatal("error leaks value")
			}
		})
	}
}
