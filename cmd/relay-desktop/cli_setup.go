package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/ui"
)

func confirmCLI(prompt string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("interactive terminal required for confirmation")
	}
	fmt.Fprint(os.Stderr, prompt, " [yes/no] ")
	var answer string
	if _, err := fmt.Scanln(&answer); err != nil || answer != "yes" {
		return errors.New("cancelled")
	}
	return nil
}

func hiddenCLI(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("use an interactive terminal to enter credentials")
	}
	fmt.Fprint(os.Stderr, "  › ", prompt, ": ")
	data, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if string(data) == "/q" {
		return "", errMenuExit
	}
	if err != nil || len(data) == 0 {
		return "", errors.New("credential required")
	}
	return string(data), nil
}

func readCLISecret(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("cannot open credential file")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return "", errors.New("invalid credential file")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return "", errors.New("invalid credential file")
	}
	return string(data), nil
}

func setupCLI(ctx context.Context, root string, args []string, install bool) error {
	return guidedSetup(ctx, root, args, install, nil)
}
func guidedSetup(ctx context.Context, root string, args []string, install bool, g *guide) error {
	command := "connect"
	if install {
		command = "init"
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	key := flags.String("key", "", "SSH private key file (otherwise prompt for password)")
	sudo := flags.Bool("sudo", false, "prompt for sudo password")
	var host, user, project, mode, apiFile, name string
	var port int
	var save bool
	if install {
		flags.StringVar(&name, "name", "", "optional local profile name")
		flags.StringVar(&host, "host", "", "SSH hostname or IP")
		flags.StringVar(&user, "user", "root", "SSH user")
		flags.IntVar(&port, "port", 22, "SSH port")
		flags.StringVar(&project, "project", ".", "project directory")
		flags.StringVar(&mode, "mode", "subscription", "subscription, api or both")
		flags.StringVar(&apiFile, "api-key-file", "", "Anthropic API key file")
		flags.BoolVar(&save, "save", false, "save credentials in the system vault")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	var id string
	if install {
		if flags.NArg() != 0 || host == "" || user == "" || port < 1 || port > 65535 || (mode != "subscription" && mode != "api" && mode != "both") || (mode == "subscription" && apiFile != "") {
			return errors.New("use init --host HOST [--project DIR] [--mode subscription|api|both]")
		}
		if name != "" {
			if !profile.ValidID(name) || strings.HasPrefix(name, "p-") {
				return errors.New("use lowercase letters, digits and hyphens; p- is reserved")
			}
			for _, p := range ui.ListProfiles(root, profile.New(root, nil)) {
				if p.ID == name || cliAlias(root, p.ID) == name {
					return errors.New("profile name already used")
				}
			}
		}
		abs, err := filepath.Abs(project)
		if err != nil {
			return err
		}
		st, err := os.Stat(abs)
		if err != nil || !st.IsDir() {
			return errors.New("project directory required")
		}
		project = abs
	} else {
		if flags.NArg() > 1 {
			return errors.New("connect [--key FILE] [ID]")
		}
		var err error
		id, err = selectProfile(root, flags.Arg(0))
		if err != nil {
			return err
		}
	}
	if g == nil {
		if _, err := ui.CheckDocker(ctx); err != nil {
			return err
		}
	}
	c, err := openCLI(ctx, root, true)
	if err != nil {
		return err
	}
	defer func() { c.http.CloseIdleConnections() }()
	c.guide = g
	s, err := c.status(ctx)
	if err != nil {
		return err
	}
	if s.Operation.Busy || s.State != "disconnected" {
		return errors.New("Relay is active; check status or quit first")
	}
	if install && !s.AssetsReady {
		return errors.New("run bash scripts/build-desktop.sh --cli to include installation assets")
	}
	if !install {
		s, err = c.perform(ctx, "reconnect", map[string]string{"id": id})
		if err != nil {
			return err
		}
	}
	for install || s.NeedsCredentials {
		if g != nil {
			if !install {
				p, e := profile.New(root, nil).Load(id)
				if e != nil {
					return e
				}
				user = p.User
			}
			*key, *sudo, save, err = g.login(user, install)
			if err != nil {
				return err
			}
		}
		body := map[string]any{"targetID": id}
		if install {
			if g == nil {
				fmt.Fprintf(os.Stderr, "Server %q, SSH user %q, project %q, mode %s\n", host, user, project, mode)
			}
			body["host"], body["user"], body["port"], body["project"], body["mode"], body["memoryOnly"] = host, user, port, project, mode, !save
			if mode != "subscription" {
				var api string
				if apiFile != "" {
					api, err = readCLISecret(apiFile, 4096)
				} else {
					api, err = hiddenCLI(g.text("API-ключ Anthropic", "Anthropic API key"))
				}
				if err != nil {
					return err
				}
				body["apiKey"] = strings.TrimSpace(api)
			}
		}
		if *key != "" {
			raw, e := readCLISecret(*key, 64<<10)
			if e != nil {
				return e
			}
			body["privateKey"] = raw
			var encrypted *ssh.PassphraseMissingError
			if _, e = ssh.ParsePrivateKey([]byte(raw)); errors.As(e, &encrypted) {
				body["passphrase"], err = hiddenCLI(g.text("Пароль SSH-ключа", "SSH key passphrase"))
			} else if e != nil {
				return errors.New(g.text("Нужен закрытый SSH-ключ, не файл .pub.", "Use a private SSH key, not the .pub file."))
			}
		} else {
			body["password"], err = hiddenCLI(g.text("Пароль сервера", "SSH password"))
		}
		if err != nil {
			return err
		}
		if *sudo {
			body["sudoPassword"], err = hiddenCLI(g.text("Пароль sudo", "sudo password"))
			if err != nil {
				return err
			}
		}
		// A user may spend longer than the HTTP idle timeout finding a key.
		if g != nil {
			c.http.CloseIdleConnections()
			fresh, e := openCLI(ctx, root, false)
			if e != nil {
				return e
			}
			c = fresh
			c.guide = g
		}
		s, err = c.perform(ctx, "connect", body)
		if err == nil {
			break
		}
		if g == nil || s.State != "disconnected" || s.Operation.Phase != "connecting" {
			return err
		}
		g.warn(err.Error())
		choice, e := g.choose(g.text("Повторить вход?", "Try again?"), 1, g.text("Ввести данные доступа заново", "Re-enter credentials"), g.text("Вернуться к выбору профиля", "Return to profiles"))
		if e != nil {
			return e
		}
		if choice == 2 {
			return errBackToMenu
		}
		if !install && !s.NeedsCredentials {
			return err
		}

	}
	if s.State == "trust-required" {
		if s.Changed {
			fmt.Fprintln(os.Stderr, g.text("Внимание! Ключ SSH изменился. Сначала выясните причину у хостинга.", "WARNING: the saved SSH host key has changed. Investigate before continuing."))
		}
		fmt.Fprintf(os.Stderr, "\n  %s\n  %s\n", g.text("Сверьте отпечаток SSH с панелью хостинга", "Compare this SSH fingerprint with your hosting console"), g.paint("1;36", s.Fingerprint))
		if err = g.confirm("Отпечаток совпадает?", "Does this match your hosting console?"); err != nil {
			return err
		}
		s, err = c.perform(ctx, "trust", map[string]string{"id": s.ID, "fingerprint": s.Fingerprint})
		if err != nil {
			return err
		}
	}
	if install && s.State == "connected" {
		if g != nil {
			g.step(4, g.text("Установка", "Installation"))
			g.hint(g.text("Первая сборка может занять несколько минут.", "The first build can take a few minutes."))
		}
		if err = g.confirm("Установить Relay и при необходимости Docker на сервер?", "Install Relay and, if needed, Docker on this server?"); err != nil {
			return err
		}
		s, err = c.perform(ctx, "install", map[string]string{"id": s.ID})
		if err != nil {
			return err
		}
	}
	if s.State != "ready" || (!install && s.ID != id) {
		return errors.New("Relay is not ready; check status")
	}
	if name != "" {
		if err = privateJSON(aliasPath(root, s.ID), name); err != nil {
			return fmt.Errorf("profile %s installed, could not save name: %w", s.ID, err)
		}
	}
	if g != nil {
		g.ok(g.text("Профиль готов", "Profile ready") + " · " + s.ID)
	} else {
		fmt.Println("Ready:", s.ID)
	}
	return nil
}

func selectProfile(root, id string) (string, error) {
	store := profile.New(root, nil)
	if id == "" {
		var selected string
		if readPrivateJSON(filepath.Join(filepath.Dir(root), "cli-default.json"), &selected) == nil {
			id = selected
		} else if list := ui.ListProfiles(root, store); len(list) == 1 {
			id = list[0].ID
		}
	}
	if id != "" && !strings.HasPrefix(id, "p-") {
		for _, p := range ui.ListProfiles(root, store) {
			if cliAlias(root, p.ID) == id {
				id = p.ID
				break
			}
		}
	}
	if _, err := store.Load(id); err != nil {
		return "", errors.New("specify a saved ID from profile list")
	}
	return id, nil
}

func aliasPath(root, id string) string {
	return filepath.Join(filepath.Dir(root), "cli-name-"+id+".json")
}
func cliAlias(root, id string) string {
	var name string
	if readPrivateJSON(aliasPath(root, id), &name) != nil || !profile.ValidID(name) {
		return ""
	}
	return name
}
