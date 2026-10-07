package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// installServices writes the systemd user units: the mount of a cloud and
// the sync timer, and starts them.
func installServices(self, remote string) error {
	unmount, err := exec.LookPath("fusermount3")
	if err != nil {
		return fmt.Errorf("mounting needs fusermount3 and FUSE in the kernel (the only things cnc does not carry): install fuse3, e.g. pacman -S fuse3 or apt install fuse3")
	}
	if unmount, err = filepath.Abs(unmount); err != nil {
		return err
	}
	dir := filepath.Join(os.Getenv("HOME"), ".config", "systemd", "user")
	os.MkdirAll(dir, 0o755)
	files := map[string]string{
		"cnc-mount-" + remote + ".service": mountUnitText(remote, self, unmount),
		"cnc-sync.service":                 fmt.Sprintf(syncService, unitArg(self)),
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
		// enable --now leaves a running mount alone: restart it, so a
		// rewritten unit (a new cnc) takes over.
		{"--user", "restart", "cnc-mount-" + remote + ".service"},
	} {
		if out, err := exec.Command("systemctl", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	fmt.Printf("%s is mounted at %s and folders marked for sync are synced every 5 minutes.\n", remote, mountDir(remote))
	return nil
}

// pauseMount stops the mount's service for a moment; resume starts it
// again.
func pauseMount(remote string) (resume func(), err error) {
	unit := "cnc-mount-" + remote + ".service"
	if out, err := exec.Command("systemctl", "--user", "stop", unit).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return func() { exec.Command("systemctl", "--user", "start", unit).Run() }, nil
}
