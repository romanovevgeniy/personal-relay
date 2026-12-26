package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/term"
	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/ui"
)

var errBackToMenu = errors.New("back to menu")
var errMenuExit = errors.New("menu closed")

type guide struct {
	in             *bufio.Reader
	out            io.Writer
	english, color bool
}

func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

func (g *guide) text(ru, en string) string {
	if g == nil || g.english {
		return en
	}
	return ru
}
func (g *guide) paint(code, text string) string {
	if g == nil || !g.color {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}
func (g *guide) title(step, title string) {
	fmt.Fprintf(g.out, "\n  %s  %s\n", g.paint("1;36", step), g.paint("1", title))
}
func (g *guide) hint(s string) { fmt.Fprintln(g.out, "  "+s) }
func (g *guide) warn(s string) { g.hint(g.paint("33", "! ") + s) }
func (g *guide) ok(s string)   { g.hint(g.paint("1;32", "✓ ") + s) }
func (g *guide) field(label, def string, validate func(string) string) (string, error) {
	for {
		fmt.Fprintf(g.out, "  %s %s", g.paint("36", "›"), label)
		if def != "" {
			fmt.Fprint(g.out, g.paint("36", " ["+def+"]"))
		}
		fmt.Fprint(g.out, "  ")
		raw, err := g.in.ReadString('\n')
		if err != nil {
			return "", errMenuExit
		}
		s := strings.TrimSpace(raw)
		if s == "/q" {
			return "", errMenuExit
		}
		if s == "" {
			s = def
		}
		if strings.IndexFunc(s, unicode.IsControl) >= 0 {
			g.warn(g.text("Уберите управляющие символы.", "Remove control characters."))
			continue
		}
		if msg := validate(s); msg != "" {
			g.warn(msg)
			continue
		}
		return s, nil
	}
}
func (g *guide) choose(label string, def int, options ...string) (int, error) {
	fmt.Fprintln(g.out)
	for i, s := range options {
		fmt.Fprintf(g.out, "    %s  %s\n", g.paint("1;36", strconv.Itoa(i+1)), s)
	}
	d := ""
	if def > 0 {
		d = strconv.Itoa(def)
	}
	s, err := g.field(label, d, func(s string) string {
		n, e := strconv.Atoi(s)
		if e != nil || n < 1 || n > len(options) {
			return fmt.Sprintf(g.text("Введите номер от 1 до %d.", "Enter a number from 1 to %d."), len(options))
		}
		return ""
	})
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(s)
}
func (g *guide) confirm(ru, en string) error {
	if g == nil {
		return confirmCLI(en)
	}
	answer, err := g.field(g.text(ru, en)+g.text(" (да/нет)", " (yes/no)"), g.text("нет", "no"), func(s string) string {
		switch strings.ToLower(s) {
		case "да", "нет", "yes", "no":
			return ""
		}
		return g.text("Введите «да» или «нет».", "Type yes or no.")
	})
	if err != nil {
		return err
	}
	if strings.EqualFold(answer, "да") || strings.EqualFold(answer, "yes") {
		return nil
	}
	return errMenuExit
}

func (g *guide) language(root string, first bool) error {
	path := filepath.Join(filepath.Dir(root), "cli-language.json")
	var lang string
	if readPrivateJSON(path, &lang) == nil && (lang == "ru" || lang == "en") {
		g.english = lang == "en"
		if first {
			return nil
		}
	}
	def := 1
	if g.english {
		def = 2
	}
	n, err := g.choose("Язык / Language", def, "Русский", "English")
	if err != nil {
		return err
	}
	g.english = n == 2
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return privateJSON(path, g.text("ru", "en"))
}

func wizard(root string, initOnly bool) error {
	if !interactive() {
		return errors.New("open a terminal for the setup wizard; see relay-cli help")
	}
	_, plain := os.LookupEnv("NO_COLOR")
	g := &guide{in: bufio.NewReader(os.Stdin), out: os.Stderr, color: !plain && os.Getenv("TERM") != "dumb"}
	fmt.Fprintln(g.out, "\n  "+g.paint("1;36", "●───○───●")+"  "+g.paint("1", "relay")+"  CLI")
	if err := g.language(root, true); err != nil {
		return err
	}
	for {
		fmt.Fprintln(g.out)
		g.hint(g.paint("36", g.text("Компьютер  ── SSH ──  Ваш сервер  ──  Claude", "Computer  ── SSH ──  Your server  ──  Claude")))
		g.hint(g.text("Введите номер и нажмите Enter. В скобках — выбор по умолчанию.", "Enter a number and press Enter. Brackets show the default."))
		g.hint(g.text("Для выхода введите /q.", "Type /q to exit."))
		err := g.home(root, initOnly)
		if errors.Is(err, errBackToMenu) {
			initOnly = false
			continue
		}
		if err == nil || errors.Is(err, errMenuExit) {
			return err
		}
		g.warn(err.Error())
		n, e := g.choose(g.text("Что дальше?", "What next?"), 1, g.text("Вернуться в меню", "Back to menu"), g.text("Выйти", "Exit"))
		if e != nil || n == 2 {
			return e
		}
		initOnly = false
	}
}

func (g *guide) home(root string, initOnly bool) error {
	ctx := context.Background()
	status := cliStatus{State: "stopped"}
	c, err := openCLI(ctx, root, false)
	if err == nil {
		status, err = c.status(ctx)
		c.http.CloseIdleConnections()
		if err != nil {
			return err
		}
	} else if !errors.Is(err, errStopped) {
		return err
	}
	if status.Operation.Busy {
		g.title("…", g.phase(status.Operation.Phase))
		g.hint(g.text("Проверить ход работы: relay-cli status", "Check progress with relay-cli status"))
		return nil
	}
	if status.State == "ready" {
		return g.ready(root, status)
	}
	if status.State != "stopped" && status.State != "disconnected" {
		g.warn(g.text("Предыдущая настройка не завершена.", "A previous setup is still open."))
		if err = g.confirm("Отключиться и вернуться к выбору профиля?", "Disconnect and return to profiles?"); err != nil {
			return err
		}
		if err = cliCommand([]string{"disconnect"}, root); err != nil {
			return err
		}
	}
	profiles := ui.ListProfiles(root, profile.New(root, nil))
	var selected *profile.Settings
	for !initOnly {
		g.title("◆", g.text("С чего начнём?", "How would you like to start?"))
		if len(profiles) == 0 {
			g.hint(g.text("Для первого запуска нужны Docker или Podman, сервер Ubuntu 24.04 и доступ к Claude.", "You’ll need Docker or Podman, an Ubuntu 24.04 server and access to Claude."))
		}
		var options []string
		for _, p := range profiles {
			name := cliAlias(root, p.ID)
			if name == "" {
				name = p.ID
			}
			options = append(options, fmt.Sprintf("%s %s  ·  %q", g.text("Подключить", "Connect"), name, p.Host))
		}
		options = append(options, g.text("Настроить новый сервер", "Set up a new server"), "Русский / English", g.text("Выйти", "Exit"))
		n, e := g.choose(g.text("Ваш выбор", "Choose"), 1, options...)
		if e != nil {
			return e
		}
		if n <= len(profiles) {
			selected = &profiles[n-1]
			break
		}
		switch n - len(profiles) {
		case 1:
			initOnly = true
		case 2:
			if err = g.language(root, false); err != nil {
				return err
			}
		default:
			return nil
		}
	}
	g.step(1, g.text("Проверка компьютера", "Computer check"))
	g.hint(g.text("Docker или Podman нужен для запуска Claude Code в отдельном контейнере.", "Docker or Podman runs Claude Code in an isolated container."))
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	engine, arch, err := ui.CheckEngine(check)
	cancel()
	if err != nil {
		g.hint("https://docs.docker.com/get-started/get-docker/")
		return errors.New(g.text("Проверьте Docker или Podman через relay-cli doctor.", "Check Docker or Podman with relay-cli doctor."))
	}
	g.ok(engine + " · " + arch)
	if selected == nil {
		if _, err = ui.ServerBundle(); err != nil {
			return errors.New(g.text("Соберите полную версию: ", "Build the full app: ") + "bash scripts/build-desktop.sh --cli")
		}
	}
	var args []string
	if selected != nil {
		g.step(2, g.text("Сохранённый профиль", "Saved profile"))
		g.hint(fmt.Sprintf("%q  ·  %q", selected.Host, selected.Project))
		args = []string{selected.ID}
	} else {
		args, err = g.plan(profiles, root)
		if err != nil {
			return err
		}
	}
	g.step(3, g.text("Доступ к серверу", "Server access"))
	g.hint(g.text("При вводе пароля символы не видны. Это нормально.", "Passwords are hidden as you type. Press Enter when done."))
	if err = guidedSetup(ctx, root, args, selected == nil, g); err != nil {
		return err
	}
	if selected != nil {
		g.step(4, g.text("Проверка подключения", "Connection check"))
	}
	return g.home(root, false)
}

func (g *guide) ready(root string, s cliStatus) error {
	g.title("✓", g.text("Подключение готово", "Connected"))
	g.hint(g.text("Профиль", "Profile") + "  " + s.ID + "  ·  " + s.Mode)
	if s.ServerVersion != "" {
		g.hint(g.text("Сервер", "Server") + "    " + s.ServerVersion)
	}
	g.hint(g.text("Для входа запустите relay-cli browser во втором терминале.", "For sign-in, run relay-cli browser in a second terminal."))
	choices := []string{g.text("Начать диалог с Claude", "Start a Claude session"), g.text("Продолжить последний диалог", "Resume the last session"), g.text("Открыть защищённый браузер", "Open protected browser"), g.text("Отключиться", "Disconnect"), g.text("Оставить подключение и выйти", "Leave connected and exit")}
	choices = append(choices, "Русский / English")
	if s.CanUpdate {
		choices = append(choices, g.text("Обновить сервер до ", "Update server to ")+s.BundleVersion)
	}
	n, err := g.choose(g.text("Что дальше?", "What next?"), 5, choices...)
	if err != nil {
		return err
	}
	switch n {
	case 3:
		return cliCommand([]string{"browser"}, root)
	case 4:
		return cliCommand([]string{"disconnect"}, root)
	case 5:
		return nil
	case 6:
		if err := g.language(root, false); err != nil {
			return err
		}
		return g.ready(root, s)
	case 7:
		return cliCommand([]string{"server", "update"}, root)
	}
	args := []string{"claude"}
	if n == 2 {
		args = append(args, "--resume")
	}
	if s.Mode == "both" {
		choice, e := g.choose(g.text("Способ доступа", "Access"), 1, g.text("Подписка Claude", "Claude subscription"), "API")
		if e != nil {
			return e
		}
		if choice == 2 {
			args = append(args, "--mode", "api")
		}
	}
	return cliCommand(args, root)
}

var hostname = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validHost(s string) bool {
	if ip, err := netip.ParseAddr(s); err == nil {
		return !ip.IsUnspecified()
	}
	if len(s) > 253 || strings.Trim(s, ".0123456789") == "" {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if !hostname.MatchString(part) {
			return false
		}
	}
	return true
}

func localPath(value string) string {
	if strings.HasPrefix(value, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, value[2:])
		}
	}
	return value
}

func (g *guide) plan(profiles []profile.Settings, root string) ([]string, error) {
	g.step(2, g.text("Проект и сервер", "Project and server"))
	g.hint(g.text("Выберите папку проекта. Claude сможет изменять файлы в ней.", "Choose a project folder. Claude can edit files in it."))
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	host, user, port, name := "", "root", "22", ""
	modes := []string{g.text("Подписка Claude", "Claude subscription"), g.text("API-ключ Anthropic", "Anthropic API key"), g.text("Оба способа", "Both")}
	mode := 1
	for {
		dir, err = g.field(g.text("Папка проекта", "Project folder"), dir, func(s string) string {
			p := localPath(s)
			info, e := os.Stat(p)
			if e != nil || !info.IsDir() || strings.Contains(p, ",") {
				return g.text("Укажите существующую папку без запятых в пути.", "Enter an existing directory with no commas in the path.")
			}
			return ""
		})
		if err != nil {
			return nil, err
		}
		dir, err = filepath.Abs(localPath(dir))
		if err != nil {
			return nil, err
		}
		g.hint(g.text("Адрес указан в панели хостинга. Введите его без https:// и порта.", "Find the address in your hosting dashboard. Omit https:// and the port."))
		host, err = g.field(g.text("IP или домен", "IP or hostname"), host, func(s string) string {
			if !validHost(s) {
				return g.text("Например, 203.0.113.10 или vps.example.com.", "Example: 203.0.113.10 or vps.example.com.")
			}
			return ""
		})
		if err != nil {
			return nil, err
		}
		user, err = g.field(g.text("Пользователь SSH", "SSH user"), user, func(s string) string {
			if strings.ContainsAny(s, " @/") {
				return g.text("Введите только имя, например ubuntu.", "Enter only the username, for example ubuntu.")
			}
			return ""
		})
		if err != nil {
			return nil, err
		}
		port, err = g.field(g.text("Порт SSH", "SSH port"), port, func(s string) string {
			n, e := strconv.ParseUint(s, 10, 16)
			if e != nil || n < 1 || n > 65535 {
				return g.text("Введите число от 1 до 65535.", "Enter a number from 1 to 65535.")
			}
			return ""
		})
		if err != nil {
			return nil, err
		}
		port = strings.TrimLeft(port, "0")
		name, err = g.field(g.text("Имя профиля (можно пропустить)", "Profile name (optional)"), name, func(s string) string {
			if s == "" {
				return ""
			}
			if !profile.ValidID(s) || strings.HasPrefix(s, "p-") {
				return g.text("Используйте строчные латинские буквы, цифры и дефис. Например work.", "Use lowercase letters, digits and hyphens. Example: work.")
			}
			for _, p := range profiles {
				if p.ID == s || cliAlias(root, p.ID) == s {
					return g.text("Это имя уже занято.", "Name already taken.")
				}
			}
			return ""
		})
		if err != nil {
			return nil, err
		}
		g.hint(g.text("Подписка использует вход в Claude. API оплачивается отдельно.", "Subscription uses Claude sign-in. API usage is billed separately."))
		mode, err = g.choose(g.text("Доступ к Claude", "Claude access"), mode, modes...)
		if err != nil {
			return nil, err
		}
		g.title("◇", g.text("Проверьте настройки", "Review settings"))
		g.hint(fmt.Sprintf("%s@%s  ·  SSH %s", user, host, port))
		g.hint(g.text("Папка    ", "Folder   ") + dir)
		if name != "" {
			g.hint(g.text("Профиль  ", "Profile  ") + name)
		}
		g.hint(g.text("Доступ   ", "Access   ") + modes[mode-1])
		action, e := g.choose(g.text("Дальше", "Next"), 1, g.text("Перейти к входу", "Continue to sign-in"), g.text("Изменить настройки", "Edit settings"))
		if e != nil {
			return nil, e
		}
		if action == 1 {
			break
		}
	}
	return []string{"--host", host, "--user", user, "--port", port, "--project", dir, "--name", name, "--mode", []string{"subscription", "api", "both"}[mode-1]}, nil
}

func (g *guide) login(user string, install bool) (string, bool, bool, error) {
	g.hint(g.text("Используйте данные из панели хостинга, а не пароль от Claude.", "Use your hosting credentials, not your Claude password."))
	n, err := g.choose(g.text("Вход по SSH", "SSH login"), 1, g.text("Пароль сервера", "Server password"), g.text("Закрытый SSH-ключ из файла", "Private SSH key file"))
	if err != nil {
		return "", false, false, err
	}
	key := ""
	if n == 2 {
		key, err = g.field(g.text("Путь к ключу", "Key path"), "~/.ssh/id_ed25519", func(s string) string {
			if _, e := readCLISecret(localPath(s), 64<<10); e != nil {
				return g.text("Не удалось прочитать файл ключа.", "Cannot read the key file.")
			}
			return ""
		})
		if err != nil {
			return "", false, false, err
		}
		key = localPath(key)
	}
	sudo, save := false, false
	if user != "root" {
		n, err = g.choose(g.text("Для команды sudo нужен пароль?", "Does sudo require a password?"), 1, g.text("Нет", "No"), g.text("Да", "Yes"))
		if err != nil {
			return "", false, false, err
		}
		sudo = n == 2
	}
	if install {
		n, err = g.choose(g.text("Хранение данных доступа", "Credential storage"), 1, g.text("В памяти до завершения Relay", "In memory until Relay quits"), g.text("Сохранить в системном хранилище", "Save in the system credential store"))
		if err != nil {
			return "", false, false, err
		}
		save = n == 2
	}
	return key, sudo, save, nil
}

func (g *guide) step(step int, label string) {
	bar := g.paint("1;36", strings.Repeat("━", step*3)) + strings.Repeat("─", (4-step)*3)
	fmt.Fprintf(g.out, "\n  %s  %d/4  %s\n", bar, step, g.paint("1", label))
}

func (g *guide) phase(p string) string {
	switch p {
	case "connecting", "reconnecting":
		return g.text("Проверяем SSH", "Checking SSH")
	case "building":
		return g.text("Собираем локальный контейнер", "Building the local container")
	case "installing":
		return g.text("Устанавливаем Relay на сервер", "Installing Relay on the server")
	case "saving":
		return g.text("Сохраняем профиль", "Saving profile")
	case "starting-worker":
		return g.text("Запускаем окружение Claude", "Starting Claude’s workspace")
	case "attaching", "recovering":
		return g.text("Проверяем защищённое соединение", "Checking the secure connection")
	default:
		return g.text("Выполняем операцию", "Working")
	}
}
