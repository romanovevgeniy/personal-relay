package main

import (
	"golang.org/x/sys/windows"
	"os/exec"
	"syscall"
)

func detachCLI(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}
