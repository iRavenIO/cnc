package main

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

// Shift+T opens a terminal where the pane is: a shell in the folder on
// this computer (or in a mounted cloud), or an SSH session in that folder
// on an SFTP server.

// shellQuote wraps s for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// terminalCommand is what runs inside the new terminal window, or an
// error saying why there is no shell for this place.
func terminalCommand(rc *RC, l Location) ([]string, error) {
	if l.Local() {
		return []string{"sh", "-c", "cd " + shellQuote(l.Path) + " && exec \"${SHELL:-sh}\" -l"}, nil
	}
	var cfg map[string]string
	if err := rc.Call("config/get", map[string]any{"name": l.Remote}, &cfg); err != nil {
		return nil, err
	}
	if cfg["type"] == "sftp" {
		host := cfg["host"]
		if u := cfg["user"]; u != "" {
			host = u + "@" + host
		}
		args := []string{"ssh", "-t"}
		if p := cfg["port"]; p != "" && p != "22" {
			args = append(args, "-p", p)
		}
		dir := l.remote()
		if dir == "" {
			dir = "."
		}
		// "--" so a host that starts with "-" is never read as an option.
		return append(args, "--", host, "cd "+shellQuote(dir)+" 2>/dev/null; exec \"${SHELL:-sh}\" -l"), nil
	}
	if mounted(l.Remote) {
		return terminalCommand(rc, Location{"", l.MountPath()})
	}
	return nil, fmt.Errorf("%s has no shell; mount it with cnc setup %s to open a terminal in it", l.Remote, l.Remote)
}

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
