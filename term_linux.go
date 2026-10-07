package main

import (
	"fmt"
	"os/exec"
	"syscall"
)

// openTerminal starts a new terminal window, detached from cnc.
func openTerminal(argv []string) error {
	launcher := "xdg-terminal-exec"
	if _, err := exec.LookPath(launcher); err != nil {
		launcher = ""
		for _, t := range []string{"foot", "alacritty", "kitty", "ghostty"} {
			if _, err := exec.LookPath(t); err == nil {
				launcher = t
				break
			}
		}
	}
	if launcher == "" {
		return fmt.Errorf("no terminal found")
	}
	args := argv
	if launcher == "foot" || launcher == "ghostty" || launcher == "alacritty" {
		args = append([]string{"-e"}, argv...)
	}
	cmd := exec.Command(launcher, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
