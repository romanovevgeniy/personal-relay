//go:build !windows

package ui

import (
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// StartTerminal starts this application in an external terminal with validated,
// non-secret arguments. The terminal helper reads settings from the profile store.
func StartTerminal(executable, id, action, mode, profileRoot string) error {
	if _, _, _, err := helperArguments([]string{"--terminal", id, action, mode, "--profiles-root", profileRoot}); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		script := `on run argv
set cmd to quoted form of item 1 of argv & " --terminal " & quoted form of item 2 of argv & " " & quoted form of item 3 of argv & " " & quoted form of item 4 of argv & " --profiles-root " & quoted form of item 5 of argv
tell application "Terminal" to do script cmd
end run`
		return startProcess(exec.Command("osascript", "-e", script, executable, id, action, mode, profileRoot))
	}
	for _, terminal := range []struct {
		name string
		args []string
	}{{"gnome-terminal", []string{"--"}}, {"konsole", []string{"-e"}}, {"xterm", []string{"-e"}}, {"kitty", nil}} {
		path, err := exec.LookPath(terminal.name)
		if err != nil {
			continue
		}
		args := append(append([]string{}, terminal.args...), executable, "--terminal", id, action, mode, "--profiles-root", profileRoot)
		return startProcess(exec.Command(path, args...))
	}
	return errors.New("terminal unavailable")
}

// ChooseProject invokes a system folder dialog. Failure leaves the editable
// path field available, without reading project contents.
func ChooseProject() (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("osascript", "-e", `POSIX path of (choose folder with prompt "Выберите папку проекта")`)
	} else if p, e := exec.LookPath("zenity"); e == nil {
		cmd = exec.Command(p, "--file-selection", "--directory", "--title=Выберите папку проекта")
	} else if p, e := exec.LookPath("kdialog"); e == nil {
		cmd = exec.Command(p, "--getexistingdirectory")
	} else {
		return "", errors.New("folder chooser unavailable")
	}
	b, e := cmd.Output()
	if e != nil {
		return "", errors.New("folder selection cancelled or unavailable")
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), nil
}
