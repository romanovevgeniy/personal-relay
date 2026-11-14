package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"personal-relay/internal/desktop/profile"
	"personal-relay/internal/desktop/ui"
	"personal-relay/internal/desktop/web"
)

func main() {
	if e := run(os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, "Relay:", e)
		os.Exit(1)
	}
}
func run(args []string) error {
	root, e := ui.ProfileRoot()
	if e != nil {
		return e
	}
	if len(args) > 0 && args[0] == "--terminal" {
		if e = ui.AttachTerminal(); e != nil {
			return e
		}
		root, e = ui.TerminalProfileRoot(args, root)
		if e != nil {
			return e
		}
		return ui.RunTerminal(context.Background(), args, profile.New(root, nil))
	}
	flags := flag.NewFlagSet("relay-desktop", flag.ContinueOnError)
	dataDir := flags.String("data-dir", "", "папка данных")
	bootstrapFile := flags.String("bootstrap-file", "", "путь к временному файлу запуска")
	noOpen := flags.Bool("no-open", false, "не открывать браузер автоматически")
	if e = flags.Parse(args); e != nil {
		return e
	}
	if flags.NArg() != 0 {
		return errors.New("неизвестные параметры")
	}
	if *dataDir != "" {
		absolute, e := filepath.Abs(*dataDir)
		if e != nil {
			return e
		}
		root = filepath.Join(absolute, "profiles")
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return errors.New("не удалось открыть локальный интерфейс")
	}
	defer listener.Close()
	store := profile.New(root, nil)
	bundle, _ := ui.ServerBundle()
	done := make(chan struct{})
	var once sync.Once
	app := ui.NewApp(store, bundle, func() { once.Do(func() { close(done) }) })
	app.ProfilesRoot = root
	mux := http.NewServeMux()
	mux.Handle("/api/", app)
	mux.Handle("/browser", app)
	mux.Handle("/browser/", app)
	mux.Handle("/", web.Handler())
	secure, e := ui.New(listener.Addr().String(), mux)
	if e != nil {
		return e
	}
	path, cleanup, e := writeBootstrap(*bootstrapFile, listener.Addr().String(), secure.BootstrapToken())
	if e != nil {
		return e
	}
	defer cleanup()
	secure.OnBootstrap = cleanup
	srv := &http.Server{Handler: secure, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16 << 10}
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- srv.Serve(listener) }()
	if !*noOpen {
		if e = openBrowser(path); e != nil {
			return errors.New("не удалось открыть браузер")
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	select {
	case <-done:
	case <-sig:
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		e = app.Shutdown(ctx)
		cancel()
		if e != nil {
			return errors.New("не удалось закрыть соединение")
		}
	case e = <-serveErrors:
		if !errors.Is(e, http.ErrServerClosed) {
			return errors.New("локальный интерфейс остановился")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// The one-use fragment never appears in process arguments. A private transient
// file redirects the browser and is removed as soon as the fragment is exchanged.
func writeBootstrap(path, address, token string) (string, func(), error) {
	if !strings.HasPrefix(address, "127.0.0.1:") || token == "" {
		return "", nil, errors.New("неверный адрес приложения")
	}
	var dir string
	var e error
	if path == "" {
		dir, e = os.MkdirTemp("", "relay-open-")
		if e != nil {
			return "", nil, e
		}
		path = filepath.Join(dir, "open.html")
	}
	cleanup := func() {
		_ = os.Remove(path)
		if dir != "" {
			_ = os.Remove(dir)
		}
	}
	f, e := createPrivate(path)
	if e != nil {
		if dir != "" {
			_ = os.Remove(dir)
		}
		return "", nil, e
	}
	target := "http://" + address + "/#" + token
	_, e = fmt.Fprintf(f, "<!doctype html><meta charset=utf-8><meta name=referrer content=no-referrer><meta http-equiv=refresh content=\"0;url=%s\"><title>Открываем Relay</title>", html.EscapeString(target))
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		cleanup()
		return "", nil, e
	}
	return path, cleanup, nil
}
func openBrowser(path string) error {
	abs, e := filepath.Abs(path)
	if e != nil {
		return e
	}
	u := (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
