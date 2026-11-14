//go:build windows

package ui

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
)

func StartTerminal(executable, id, action, mode, profileRoot string) error {
	if _, _, _, err := helperArguments([]string{"--terminal", id, action, mode, "--profiles-root", profileRoot}); err != nil {
		return err
	}
	// A fixed encoded command reads non-secret values from its process environment.
	// This avoids interpreting any characters in the executable path as shell code.
	script := `& $env:RELAY_EXECUTABLE --terminal $env:RELAY_PROFILE $env:RELAY_ACTION $env:RELAY_MODE --profiles-root $env:RELAY_PROFILE_ROOT`
	units := utf16.Encode([]rune(script))
	raw := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(raw[i*2:], u)
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NoExit", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw))
	cmd.Env = append(os.Environ(), "RELAY_EXECUTABLE="+executable, "RELAY_PROFILE="+id, "RELAY_ACTION="+action, "RELAY_MODE="+mode, "RELAY_PROFILE_ROOT="+profileRoot)
	return startProcess(cmd)
}
func ChooseProject() (string, error) {
	script := `Add-Type -AssemblyName System.Windows.Forms; $d=New-Object System.Windows.Forms.FolderBrowserDialog; if($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.SelectedPath) } else { exit 1 }`
	b, e := exec.Command("powershell.exe", "-NoProfile", "-STA", "-Command", script).Output()
	if e != nil {
		return "", errors.New("folder selection cancelled or unavailable")
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), nil
}

// AttachTerminal reconnects a Windows GUI binary launched from cmd to its console.
func AttachTerminal() error {
	kernel := syscall.NewLazyDLL("kernel32.dll")
	attach := kernel.NewProc("AttachConsole")
	r, _, _ := attach.Call(uintptr(^uint32(0)))
	if r == 0 {
		window, _, _ := kernel.NewProc("GetConsoleWindow").Call()
		if window == 0 {
			return errors.New("terminal console unavailable")
		}
	}
	in, e := os.OpenFile("CONIN$", os.O_RDONLY, 0)
	if e != nil {
		return e
	}
	out, e := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if e != nil {
		in.Close()
		return e
	}
	set := kernel.NewProc("SetStdHandle")
	for _, entry := range []struct {
		which uint32
		h     uintptr
	}{{^uint32(9), in.Fd()}, {^uint32(10), out.Fd()}, {^uint32(11), out.Fd()}} {
		ok, _, _ := set.Call(uintptr(entry.which), entry.h)
		if ok == 0 {
			in.Close()
			out.Close()
			return errors.New("terminal handles unavailable")
		}
	}
	os.Stdin = in
	os.Stdout = out
	os.Stderr = out
	return nil
}
