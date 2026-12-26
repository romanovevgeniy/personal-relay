package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// Run the real Desktop entrypoint in a disposable child so Kill cannot
// affect a developer's running instance, browser or profiles.
func TestDesktopCrashRecovery(t *testing.T) {
	if root := os.Getenv("RELAY_CRASH_TEST_ROOT"); root != "" {
		if err := run([]string{"--no-open", "--data-dir", root, "--bootstrap-file", os.Getenv("RELAY_CRASH_TEST_WINDOW")}); err != nil {
			t.Fatal(err)
		}
		return
	}
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	windowURL := regexp.MustCompile(`url=(http://127\.0\.0\.1:[0-9]+)/#([^"]+)"`)
	start := func(file string) (*exec.Cmd, string, string) {
		t.Helper()
		path := filepath.Join(root, file)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDesktopCrashRecovery$")
		cmd.Env = append(os.Environ(), "RELAY_CRASH_TEST_ROOT="+root, "RELAY_CRASH_TEST_WINDOW="+path)
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				cmd.Process.Kill()
				cmd.Wait()
			}
		})
		for {
			data, _ := os.ReadFile(path)
			if match := windowURL.FindSubmatch(data); match != nil {
				return cmd, string(match[1]), string(match[2])
			}
			select {
			case <-ctx.Done():
				t.Fatal("Desktop did not start")
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	first, firstOrigin, oldToken := start("first.html")
	// Keep the first grant unused, but prove that the first server was live.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, firstOrigin+"/api/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unexpected initial status: %d", resp.StatusCode)
	}
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := first.Wait(); err == nil {
		t.Fatal("expected abnormal exit")
	}
	_, origin, newToken := start("second.html")
	exchange := func(token string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"token": token})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", origin+"/bootstrap", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("bootstrap status %d, want %d", resp.StatusCode, want)
		}
	}
	exchange(oldToken, http.StatusForbidden)
	exchange(newToken, http.StatusOK)
	exchange(newToken, http.StatusForbidden)
}
