package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"
)

// ---------- cnc login: link a cloud through rclone, without the password
// ever touching a command line ----------

type configAnswer struct {
	State  string `json:"State"`
	Option *struct {
		Name       string `json:"Name"`
		Help       string `json:"Help"`
		IsPassword bool   `json:"IsPassword"`
		Default    any    `json:"Default"`
	} `json:"Option"`
	Error string `json:"Error"`
}

func Login(name string) error {
	rc, err := StartRC()
	if err != nil {
		return err
	}
	defer rc.Close()
	in := bufio.NewReader(os.Stdin)
	ask := func(prompt string, secret bool) string {
		fmt.Print(prompt)
		if secret {
			b, _ := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Println()
			return string(b)
		}
		s, _ := in.ReadString('\n')
		return strings.TrimSpace(s)
	}
	fmt.Println("Link iCloud Drive to cnc.")
	fmt.Println("Advanced Data Protection must be off and \"Access iCloud Data on the Web\" on.")
	fmt.Println("Your password goes straight to rclone, which uses Apple's web sign-in (SRP); cnc keeps no copy.")
	fmt.Println()
	appleID := ask("Apple ID (email): ", false)
	password := ask("Apple ID password: ", true)

	var ans configAnswer
	err = rc.Call("config/create", map[string]any{
		"name": name, "type": "iclouddrive",
		"parameters": map[string]any{"apple_id": appleID, "password": password},
		"opt":        map[string]any{"obscure": true, "nonInteractive": true},
	}, &ans)
	password = ""
	for err == nil && ans.State != "" {
		if ans.Error != "" {
			fmt.Println("Apple says:", ans.Error)
		}
		if ans.Option == nil {
			break
		}
		help := strings.TrimSpace(strings.SplitN(ans.Option.Help, "\n", 2)[0])
		reply := ask(help+": ", ans.Option.IsPassword)
		err = rc.Call("config/update", map[string]any{
			"name": name, "parameters": map[string]any{},
			"opt": map[string]any{"continue": true, "state": ans.State, "result": reply, "nonInteractive": true, "obscure": true},
		}, &ans)
	}
	if err != nil {
		return err
	}
	if ans.Error != "" {
		return fmt.Errorf("%s", ans.Error)
	}
	saveLoginTime(name)
	fmt.Printf("Linked as %q. Run `cnc setup` once to mount it at %s and start syncing.\n", name, mountDir(name))
	return nil
}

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
ExecStartPre=/usr/bin/mkdir -p %[2]s
ExecStart=/usr/bin/rclone mount %[1]s: %[2]s --vfs-cache-mode full --vfs-cache-max-age 720h --vfs-cache-max-size 20G --dir-cache-time 5m --poll-interval 1m
ExecStop=/usr/bin/fusermount3 -u %[2]s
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

func Setup(remote string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Join(os.Getenv("HOME"), ".config", "systemd", "user")
	os.MkdirAll(dir, 0o755)
	files := map[string]string{
		"cnc-mount-" + remote + ".service": fmt.Sprintf(mountUnit, remote, mountDir(remote)),
		"cnc-sync.service":                 fmt.Sprintf(syncService, self),
		"cnc-sync.timer":                   syncTimer,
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
