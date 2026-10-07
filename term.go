package main

import (
	"fmt"
	"strings"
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

// macTerminal builds the command that opens argv in a new window of a
// Mac terminal app: Ghostty, iTerm or Terminal, the first one installed
// (have says whether an app is installed).
func macTerminal(have func(app string) bool, argv []string) []string {
	line := make([]string, len(argv))
	for i, a := range argv {
		line[i] = shellQuote(a)
	}
	cmdline := strings.Join(line, " ")
	// AppleScript strings: backslash and double quote are escaped.
	script := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(cmdline)
	switch {
	case have("Ghostty"):
		return append([]string{"open", "-na", "Ghostty", "--args", "-e"}, argv...)
	case have("iTerm"):
		return []string{"osascript",
			"-e", `tell application "iTerm"`,
			"-e", "activate",
			"-e", `create window with default profile command "` + script + `"`,
			"-e", "end tell"}
	}
	return []string{"osascript",
		"-e", `tell application "Terminal"`,
		"-e", "activate",
		"-e", `do script "` + script + `"`,
		"-e", "end tell"}
}
