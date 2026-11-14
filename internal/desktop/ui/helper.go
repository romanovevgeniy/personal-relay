package ui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"personal-relay/internal/desktop/profile"
	workerruntime "personal-relay/internal/desktop/runtime"
)

func helperArguments(args []string) (id, action, mode string, err error) {
	if (len(args) != 4 && len(args) != 6) || args[0] != "--terminal" || !profile.ValidID(args[1]) || (args[2] != "new" && args[2] != "resume") || (args[3] != "api" && args[3] != "subscription") {
		return "", "", "", errors.New("invalid terminal arguments")
	}
	if len(args) == 6 && (args[4] != "--profiles-root" || !filepath.IsAbs(args[5]) || strings.ContainsAny(args[5], "\x00\r\n")) {
		return "", "", "", errors.New("invalid profile root")
	}
	return args[1], args[2], args[3], nil
}

// TerminalProfileRoot applies the validated, non-secret profile root passed by the launcher.
func TerminalProfileRoot(args []string, defaultRoot string) (string, error) {
	if _, _, _, e := helperArguments(args); e != nil {
		return "", e
	}
	if len(args) == 6 {
		return filepath.Clean(args[5]), nil
	}
	return defaultRoot, nil
}

// RunTerminal executes only the validated saved worker; argv never carries credentials.
func RunTerminal(ctx context.Context, args []string, store *profile.Store) error {
	id, action, mode, err := helperArguments(args)
	if err != nil {
		return err
	}
	if store == nil {
		return errors.New("profile store unavailable")
	}
	p, err := store.Load(id)
	if err != nil {
		return errors.New("saved profile unavailable")
	}
	if !workerruntime.AllowedLaunchMode(p.Mode, mode) {
		return errors.New("launch mode unavailable")
	}
	if _, err := CheckDocker(ctx); err != nil {
		return err
	}
	m, err := workerruntime.New(workerruntime.Config{ID: p.ID, Project: p.Project, Image: p.Image})
	if err != nil {
		return errors.New("saved worker unavailable")
	}
	return m.Launch(ctx, p.SessionID, action, mode, true, os.Stdin, os.Stdout, os.Stderr)
}

// ProfileRoot provides a stable, per-user path for non-secret settings.
func ProfileRoot() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "personal-relay", "profiles"), nil
}

func startProcess(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
