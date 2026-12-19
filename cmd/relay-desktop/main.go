package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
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

// Set by the standalone console build. Both entry points use the same owner.
var cliDefault string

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
	if len(args) > 0 && args[0] == "--backend" {
		args = args[1:]
	} else if cliDefault == "1" {
		return runCLI(args, root)
	} else if len(args) > 0 && args[0] == "cli" {
		return runCLI(args[1:], root)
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
	// Canonicalize the existing parent to make symlink aliases share one lock.
	dataRoot := filepath.Dir(root)
	if e = os.MkdirAll(dataRoot, 0700); e != nil {
		return e
	}
	dataRoot, e = filepath.EvalSymlinks(dataRoot)
	if e != nil {
		return e
	}
	dataRoot, e = filepath.Abs(dataRoot)
	if e != nil {
		return e
	}
	root = filepath.Join(dataRoot, "profiles")
	owner, e := acquireOwner(dataRoot)
	if e != nil {
		return errors.New("не удалось защитить папку приложения")
	}
	if !owner.primary() {
		path := *bootstrapFile
		if path == "" {
			id, err := ipcID()
			if err != nil {
				return err
			}
			path = filepath.Join(owner.dir, "window-"+id+".html")
		}
		path, e = filepath.Abs(path)
		if e != nil {
			return e
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		e = owner.reopen(ctx, path)
		cancel()
		if e == nil {
			if !*noOpen {
				return openBrowser(path)
			}
			return nil
		}
		// The old process may have exited during the request. Re-elect through the
		// OS lock, never through stale PID or port metadata.
		owner, e = acquireOwner(dataRoot)
		if e != nil || !owner.primary() {
			return errors.New("работающее приложение не ответило; повторите запуск")
		}
	}
	defer owner.Close()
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
	ownerCtx, stopOwner := context.WithCancel(context.Background())
	ownerDone := make(chan struct{})
	defer func() { stopOwner(); <-ownerDone; secure.CloseBootstraps() }()
	go func() {
		defer close(ownerDone)
		owner.serve(ownerCtx, func(path string) error {
			// Reserve the private file first. A failed O_EXCL must never register a
			// cleanup capable of deleting a pre-existing user file.
			f, e := createPrivate(path)
			if e != nil {
				return e
			}
			remove := func() { _ = os.Remove(path) }
			token, e := secure.IssueBootstrap(remove)
			if e == nil {
				browser := filepath.Dir(path) == owner.dir && strings.HasPrefix(filepath.Base(path), "browser-")
				e = writeWindow(f, listener.Addr().String(), token, browser)
			}
			if ce := f.Close(); e == nil {
				e = ce
			}
			if e != nil {
				remove()
			}
			return e
		})
	}()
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
	e = writeBootstrapContents(f, address, token)
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		cleanup()
		return "", nil, e
	}
	return path, cleanup, nil
}
func writeBootstrapContents(w io.Writer, address, token string) error {
	return writeWindow(w, address, token, false)
}
func writeWindow(w io.Writer, address, token string, browser bool) error {
	target := url.URL{Scheme: "http", Host: address, Path: "/", Fragment: token}
	if browser {
		target.RawQuery = "browser=1"
	}
	_, e := fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><meta name=referrer content=no-referrer><meta http-equiv=refresh content=\"0;url=%s\"><title>Открываем Relay</title>", html.EscapeString(target.String()))
	return e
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
