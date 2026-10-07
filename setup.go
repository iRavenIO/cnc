package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func loginFile(name string) string { return filepath.Join(configDir(), "login-"+name) }

func saveLoginTime(name string) {
	os.MkdirAll(configDir(), 0o700)
	os.WriteFile(loginFile(name), []byte(time.Now().Format(time.RFC3339)), 0o600)
}

// LoginAge is how long ago a remote was linked; Apple's session lasts 30 days.
func LoginAge(name string) (time.Duration, bool) {
	data, err := os.ReadFile(loginFile(name))
	if err != nil {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	if err != nil {
		return 0, false
	}
	return time.Since(t), true
}

// ---------- cnc setup: the drive and the sync timer, as user services ----------
//
// Linux runs them under systemd (setup_linux.go), macOS under launchd
// (setup_darwin.go). Both just run cnc itself: `cnc mount` and `cnc sync`.

const mountUnit = `[Unit]
Description=cnc: %[1]s mounted at %[2]s (files download when opened)
After=network-online.target

[Service]
Type=notify
ExecStartPre=-%[5]s -uz %[4]s
ExecStart=%[6]s mount %[3]s
Restart=on-failure
RestartSec=30

[Install]
WantedBy=default.target
`

const syncService = `[Unit]
Description=cnc: two-way sync of the folders marked in cnc

[Service]
Type=oneshot
ExecStart=%[1]s sync
`

const syncTimer = `[Unit]
Description=cnc: sync every five minutes

[Timer]
OnBootSec=2m
OnUnitActiveSec=5m

[Install]
WantedBy=timers.target
`

// unitArg quotes one argument for a systemd unit line: spaces, quotes,
// backslashes and % (systemd's specifier sign) stay literal.
func unitArg(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "%", "%%")
	return `"` + s + `"`
}

// unitText is free text in a unit (Description): only % needs care.
func unitText(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// mountUnitText is the systemd unit that keeps a cloud mounted.
func mountUnitText(remote, self, unmount string) string {
	return fmt.Sprintf(mountUnit, unitText(remote), unitText(mountDir(remote)),
		unitArg(remote+":"), unitArg(mountDir(remote)), unitArg(unmount), unitArg(self))
}

// The launchd agents (macOS). The label names the agent for launchctl.
func mountLabel(remote string) string { return "io.cnc.mount." + remote }

const syncLabel = "io.cnc.sync"

// launchdPlist is a LaunchAgent that runs args. interval > 0 runs it every
// that many seconds (a timer); otherwise it is started at login and, when
// keepAlive is set, started again after it fails.
func launchdPlist(label string, args []string, interval int, keepAlive bool, logPath string) string {
	esc := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + esc(label) + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range args {
		b.WriteString("\t\t<string>" + esc(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	if interval > 0 {
		fmt.Fprintf(&b, "\t<key>StartInterval</key>\n\t<integer>%d</integer>\n", interval)
	} else {
		b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	}
	if keepAlive {
		b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
		b.WriteString("\t<key>ThrottleInterval</key>\n\t<integer>30</integer>\n")
	}
	b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PATH</key>\n\t\t<string>/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin:/opt/homebrew/bin</string>\n\t</dict>\n")
	if logPath != "" {
		b.WriteString("\t<key>StandardOutPath</key>\n\t<string>" + esc(logPath) + "</string>\n")
		b.WriteString("\t<key>StandardErrorPath</key>\n\t<string>" + esc(logPath) + "</string>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// Setup mounts a cloud and starts the sync timer, as services of this user.
func Setup(remote string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	return installServices(self, remote)
}
