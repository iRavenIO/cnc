package main

import (
	"fmt"
	"os"
	"os/exec"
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

const mountUnit = `[Unit]
Description=cnc: %[1]s mounted at %[2]s (files download when opened)
After=network-online.target

[Service]
Type=notify
ExecStartPre=%[5]s -p %[4]s
ExecStart=%[6]s mount %[3]s %[4]s --vfs-cache-mode full --vfs-cache-max-age 720h --vfs-cache-max-size 20G --dir-cache-time 5m --poll-interval 1m
ExecStop=%[7]s -u %[4]s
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

// binPath finds a program for a unit file, which needs a full path.
func binPath(name, fallback string) string {
	if p, err := exec.LookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
	}
	return fallback
}

const syncTimer = `[Unit]
Description=cnc: sync every five minutes

[Timer]
OnBootSec=2m
OnUnitActiveSec=5m

[Install]
WantedBy=timers.target
`

func Setup(remote string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(os.Getenv("HOME"), ".config", "systemd", "user")
	os.MkdirAll(dir, 0o755)
	files := map[string]string{
		"cnc-mount-" + remote + ".service": fmt.Sprintf(mountUnit, unitText(remote), unitText(mountDir(remote)),
			unitArg(remote+":"), unitArg(mountDir(remote)), unitArg(binPath("mkdir", "/usr/bin/mkdir")),
			unitArg(binPath("rclone", "/usr/bin/rclone")), unitArg(binPath("fusermount3", "/usr/bin/fusermount3"))),
		"cnc-sync.service": fmt.Sprintf(syncService, unitArg(self)),
		"cnc-sync.timer":   syncTimer,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			return err
		}
		fmt.Println("wrote", filepath.Join(dir, name))
	}
	for _, args := range [][]string{
		{"--user", "daemon-reload"},
		{"--user", "enable", "--now", "cnc-mount-" + remote + ".service"},
		{"--user", "enable", "--now", "cnc-sync.timer"},
	} {
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	fmt.Printf("%s is mounted at %s and folders marked for sync are synced every 5 minutes.\n", remote, mountDir(remote))
	return nil
}
