package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/remote"
	"personal-relay/internal/desktop/ui"
)

const cliHelp = `Relay CLI — shared Desktop profiles and local worker
Usage: relay-cli [--data-dir DIR] COMMAND

  setup                               Guided setup (Русский / English)
  init --host HOST [--project DIR] [--key FILE] [--mode subscription|api|both]
  connect [--key FILE] [--sudo] [ID]   Restore a saved deployment
  profile list | use ID | remove ID    Local profile management
  profile create [NAME] ...            Same options as init
  status [--json]                      Show connection and server release
  server install ...                   Same options as init
  server status | update | logs        Manage the connected server
  claude [--resume] [--mode api|subscription]
  browser                              Open the protected browser via Desktop
  disconnect | cancel | quit           Disconnect, stop an operation or exit
  update --source DIR                  Rebuild CLI in a trusted source checkout
  doctor | version                     Check Docker or Podman and bundled components

Use init --help or connect --help for options. Credentials are never CLI arguments.`

func runCLI(args []string, root string) error {
	err := cliCommand(args, root)
	if errors.Is(err, flag.ErrHelp) || errors.Is(err, errMenuExit) {
		return nil
	}
	return err
}

func cliCommand(args []string, root string) error {
	flags := flag.NewFlagSet("relay-cli", flag.ContinueOnError)
	version := flags.Bool("version", false, "show CLI version")
	dir := flags.String("data-dir", "", "Relay data directory")
	flags.Usage = func() { fmt.Println(cliHelp) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *dir != "" {
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		root = filepath.Join(abs, "profiles")
	}
	args = flags.Args()
	if *version {
		args = []string{"version"}
	}
	if len(args) == 0 && interactive() {
		return wizard(root, false)
	}
	if len(args) == 1 && (args[0] == "setup" || args[0] == "init" && interactive()) {
		return wizard(root, args[0] == "init")
	}
	if len(args) == 0 || args[0] == "help" {
		fmt.Println(cliHelp)
		return nil
	}
	ctx := context.Background()
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "profile":
		if len(rest) > 0 && rest[0] == "create" {
			opts := rest[1:]
			if len(opts) > 0 && !strings.HasPrefix(opts[0], "-") {
				opts = append([]string{"--name"}, opts...)
			}
			return setupCLI(ctx, root, opts, true)
		}
		return cliProfile(root, rest)
	case "server":
		if len(rest) == 0 {
			return errors.New("server install|status|update|logs")
		}
		cmd, rest = rest[0], rest[1:]
		switch cmd {
		case "install":
			return setupCLI(ctx, root, rest, true)
		case "status", "update", "logs":
		default:
			return errors.New("unknown server command")
		}
	case "init", "connect":
		return setupCLI(ctx, root, rest, cmd == "init")
	case "doctor", "version":
		if len(rest) != 0 {
			return errors.New("unexpected arguments")
		}
		fmt.Println("Relay CLI 0.1.0 · server", remote.ServerVersion)
		if cmd == "doctor" {
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			engine, arch, err := ui.CheckEngine(ctx)
			if err != nil {
				return err
			}
			fmt.Println(engine+":", arch)
			if _, err = ui.ServerBundle(); err != nil {
				return err
			}
			path, err := ui.WorkerContext(ctx)
			if err != nil {
				return err
			}
			defer os.RemoveAll(path)
			fmt.Println("Server and worker assets: OK")
		}
		return nil
	case "update":
		if len(rest) != 2 || rest[0] != "--source" || rest[1] == "" {
			return errors.New("update --source DIR rebuilds the client; use server update for the VPS")
		}
		src, err := filepath.Abs(rest[1])
		if err != nil {
			return err
		}
		if err = confirmCLI(fmt.Sprintf("Run scripts/build-desktop.sh from trusted checkout %q and replace its dist/relay-cli?", src)); err != nil {
			return err
		}
		build := exec.CommandContext(ctx, "bash", "scripts/build-desktop.sh", "--cli")
		build.Dir = src
		build.Stdout, build.Stderr = os.Stdout, os.Stderr
		return build.Run()
	case "status", "disconnect", "quit", "cancel", "claude", "browser":
	default:
		return errors.New("unknown command; see relay-cli help")
	}
	var resume, jsonOutput bool
	var mode string
	if cmd == "claude" {
		f := flag.NewFlagSet("claude", flag.ContinueOnError)
		f.BoolVar(&resume, "resume", false, "resume previous session")
		f.StringVar(&mode, "mode", "", "api or subscription")
		if err := f.Parse(rest); err != nil {
			return err
		}
		rest = f.Args()
	}
	if cmd == "status" && len(rest) == 1 && rest[0] == "--json" {
		jsonOutput = true
		rest = nil
	}
	if len(rest) > 0 {
		return errors.New("unexpected arguments")
	}
	c, err := openCLI(ctx, root, false)
	if errors.Is(err, errStopped) {
		if cmd == "status" {
			return printCLIStatus(cliStatus{State: "stopped"}, jsonOutput)
		}
		if cmd == "quit" || cmd == "disconnect" {
			return nil
		}
	}
	if err != nil {
		return err
	}
	defer c.http.CloseIdleConnections()
	s, err := c.status(ctx)
	if err != nil {
		return err
	}
	switch cmd {
	case "status":
		return printCLIStatus(s, jsonOutput)
	case "quit", "cancel":
		return c.request(ctx, "/api/"+cmd, struct{}{}, nil)
	case "disconnect":
		if s.State == "disconnected" {
			return nil
		}
		_, err = c.perform(ctx, cmd, nil)
		return err
	}
	if s.State != "ready" || s.Operation.Busy {
		return errors.New("a ready connection is required; run connect first")
	}
	switch cmd {
	case "update":
		if !s.CanUpdate {
			if s.ServerVersion == "" || s.BundleVersion == "" {
				return errors.New("version information unavailable")
			}
			fmt.Println("No newer bundled server")
			return nil
		}
		if err = confirmCLI(fmt.Sprintf("Update server %s to %s? Active requests may be interrupted.", s.ServerVersion, s.BundleVersion)); err != nil {
			return err
		}
		next, e := c.perform(ctx, "update", map[string]string{"id": s.ID, "version": s.ServerVersion})
		if e != nil {
			return e
		}
		return printCLIStatus(next, false)
	case "logs":
		var logs []string
		if err = c.request(ctx, "/api/server-logs", map[string]string{"id": s.ID}, &logs); err != nil {
			return err
		}
		for _, line := range logs {
			fmt.Println(line)
		}
		return nil
	case "browser":
		return cliBrowser(root)
	case "claude":
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("Claude requires an interactive terminal")
		}
		if mode == "" {
			mode = s.Mode
			if mode == "both" {
				mode = "subscription"
			}
		}
		action := "new"
		if resume {
			action = "resume"
		}
		next, e := c.perform(ctx, "prepare-terminal", map[string]string{"id": s.ID, "action": action, "mode": mode})
		if e != nil {
			return e
		}
		if next.ID != s.ID || next.State != "ready" {
			return errors.New("profile changed")
		}
		return ui.RunTerminal(ctx, []string{"--terminal", s.ID, action, mode}, profile.New(root, nil))
	}
	return nil
}

func printCLIStatus(s cliStatus, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(os.Stdout).Encode(s)
	}
	fmt.Println("State:", s.State)
	if s.ID != "" {
		fmt.Println("Profile:", s.ID, "·", s.Mode)
	}
	if s.ServerVersion != "" {
		fmt.Println("Server:", s.ServerVersion)
	}
	if s.CanUpdate {
		fmt.Println("Available:", s.BundleVersion)
	}
	if s.Operation.Busy {
		fmt.Println("Operation:", s.Operation.Phase)
	}
	if s.Operation.Error != "" {
		fmt.Println("Last error:", s.Operation.Error)
	}
	return nil
}

func cliProfile(root string, args []string) error {
	store := profile.New(root, nil)
	defaultFile := filepath.Join(filepath.Dir(root), "cli-default.json")
	var current string
	_ = readPrivateJSON(defaultFile, &current)
	if len(args) == 1 && args[0] == "list" {
		for _, p := range ui.ListProfiles(root, store) {
			mark := " "
			if p.ID == current {
				mark = "*"
			}
			fmt.Printf("%s %s  %s  %q  %q  %q\n", mark, p.ID, cliAlias(root, p.ID), p.Host, p.Project, p.Mode)
		}
		return nil
	}
	if len(args) != 2 || !profile.ValidID(args[1]) {
		return errors.New("profile list | create ... | use ID | remove ID")
	}
	id, err := selectProfile(root, args[1])
	if err != nil {
		return err
	}
	switch args[0] {
	case "use":
		return privateJSON(defaultFile, id)
	case "remove":
		owner, err := acquireOwner(filepath.Dir(root))
		if err != nil {
			return err
		}
		defer owner.Close()
		if !owner.primary() {
			return errors.New("quit Relay before removing a profile")
		}
		if err = confirmCLI("Remove local profile " + id + " and stored credentials? The VPS and Docker data will remain."); err != nil {
			return err
		}
		if err = store.Remove(id); err != nil {
			return err
		}
		if err = os.Remove(aliasPath(root, id)); err != nil && !os.IsNotExist(err) {
			return err
		}
		if current == id {
			return os.Remove(defaultFile)
		}
		return nil
	}
	return errors.New("unknown profile command")
}
