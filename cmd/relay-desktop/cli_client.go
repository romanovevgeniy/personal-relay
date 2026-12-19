package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"

	"personal-relay/internal/desktop/ui"
)

var errStopped = errors.New("Relay is stopped")
var bootstrapURL = regexp.MustCompile(`url=http://(127\.0\.0\.1:[0-9]{1,5})/#([a-zA-Z0-9_-]{43})"`)

type cliClient struct {
	guide        *guide
	origin, csrf string
	http         *http.Client
}
type cliStatus = ui.PublicStatus

func (c *cliClient) request(ctx context.Context, path string, body, out any) error {
	method := http.MethodGet
	var input io.Reader
	if body != nil {
		method = http.MethodPost
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, input)
	if err != nil {
		return err
	}
	req.Header.Set("Origin", c.origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", c.csrf)
	res, err := c.http.Do(req)
	if err != nil {
		return errors.New("Relay connection lost; check status before retrying")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || res.StatusCode/100 != 2 {
		return fmt.Errorf("Relay rejected %s (HTTP %d)", path, res.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func (c *cliClient) status(ctx context.Context) (cliStatus, error) {
	var s cliStatus
	err := c.request(ctx, "/api/status", nil, &s)
	return s, err
}

func (c *cliClient) perform(ctx context.Context, action string, body any) (cliStatus, error) {
	if body == nil {
		body = struct{}{}
	}
	if err := c.request(ctx, "/api/"+action, body, nil); err != nil {
		return cliStatus{}, err
	}
	var phase string
	for {
		s, err := c.status(ctx)
		if err != nil {
			return s, err
		}
		if !s.Operation.Busy {
			if s.Operation.Error != "" && s.State != "trust-required" {
				if c.guide != nil && c.guide.english {
					switch s.Operation.Phase {
					case "connecting", "reconnecting":
						return s, errors.New("Check the SSH address, port and credentials, then try again.")
					case "building":
						return s, errors.New("Check Docker, internet access and available disk space.")
					case "installing":
						return s, errors.New("Check SSH access, Ubuntu 24.04 and the server’s internet connection.")
					case "saving":
						return s, errors.New("Check the system credential store or use in-memory storage.")
					default:
						return s, errors.New("Check Docker and the saved profile, then reconnect.")
					}
				}
				return s, errors.New(s.Operation.Error)
			}
			return s, nil
		}
		if s.Operation.Phase != phase {
			phase = s.Operation.Phase
			if c.guide != nil {
				c.guide.hint(c.guide.paint("36", "› ") + c.guide.phase(phase) + "…")
			} else {
				fmt.Fprintln(os.Stderr, phase+"…")
			}
		}
		select {
		case <-ctx.Done():
			return s, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func startBackend(root string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--backend", "--no-open", "--data-dir", filepath.Dir(root))
	detachCLI(cmd)
	if err = cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// Use the owner's private one-use files. Never send credentials to a server
// discovered solely by port, and never reconnect a session to a recycled port.
func openCLI(ctx context.Context, root string, start bool) (*cliClient, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	owner, err := acquireOwner(filepath.Dir(root))
	if err != nil {
		return nil, err
	}
	if owner.primary() {
		owner.Close()
		if !start {
			return nil, errStopped
		}
		if err = startBackend(root); err != nil {
			return nil, err
		}
	}
	grant := func() (string, string, error) {
		id, err := ipcID()
		if err != nil {
			return "", "", err
		}
		path := filepath.Join(owner.dir, "cli-"+id+".html")
		defer os.Remove(path)
		if err = owner.reopen(ctx, path); err != nil {
			return "", "", err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", "", err
		}
		match := bootstrapURL.FindSubmatch(b)
		if match == nil {
			return "", "", errors.New("invalid local session")
		}
		return string(match[1]), string(match[2]), nil
	}
	addr, token, err := grant()
	if err != nil {
		return nil, err
	}
	var used atomic.Bool
	tr := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		if target != addr || used.Swap(true) {
			return nil, errStopped
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}}
	jar, _ := cookiejar.New(nil)
	c := &cliClient{origin: "http://" + addr, http: &http.Client{Transport: tr, Jar: jar, Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var session struct{ CSRF string }
	if err = c.request(ctx, "/bootstrap", map[string]string{"token": token}, &session); err != nil {
		tr.CloseIdleConnections()
		return nil, err
	}
	// Confirm the lock owner still holds this address after pinning the socket.
	again, second, err := grant()
	if err != nil || again != addr || session.CSRF == "" {
		tr.CloseIdleConnections()
		return nil, errors.New("local owner changed")
	}
	if err = c.request(ctx, "/bootstrap", map[string]string{"token": second}, nil); err != nil {
		tr.CloseIdleConnections()
		return nil, err
	}
	c.csrf = session.CSRF
	return c, nil
}

func cliBrowser(root string) error {
	o, err := acquireOwner(filepath.Dir(root))
	if err != nil {
		return err
	}
	defer o.Close()
	if o.primary() {
		return errStopped
	}
	id, err := ipcID()
	if err != nil {
		return err
	}
	path := filepath.Join(o.dir, "browser-"+id+".html")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err = o.reopen(ctx, path); err != nil {
		return err
	}
	if err = openBrowser(path); err != nil {
		fmt.Printf("Open this one-use file in your local browser within two minutes: %s\n", path)
	}
	return nil
}
